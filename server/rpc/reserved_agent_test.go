// Copyright 2026 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package grpc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/reservedagent"
)

// #463: these ask for work as an agent does, over a real database and queue.
// If an upstream upgrade drops the check, they fail.

// newReservedServer has one agent, reserved for pushes to main of its repo.
func newReservedServer(t *testing.T, noSchedule bool) (*tokenServer, string) {
	t.Helper()
	rules := filepath.Join(t.TempDir(), "rules")
	t.Setenv(reservedagent.EnvAgents, "builder")
	t.Setenv(reservedagent.EnvFile, rules)
	ts := newTokenServer(t)
	require.NoError(t, os.WriteFile(ts.repos, nil, 0o600)) // no tokens here
	require.NoError(t, os.WriteFile(rules, fmt.Appendf(nil, "builder %d push refs/heads/main", ts.repo.ID), 0o600))
	ts.agent.NoSchedule = noSchedule
	ts.agent.CustomLabels = map[string]string{"backend": "builder"}
	require.NoError(t, ts.store.AgentUpdate(ts.agent))
	ts.labels = map[string]string{"backend": "builder"}
	ts.repo.Branch = "main"
	require.NoError(t, ts.store.UpdateRepo(ts.repo))
	return ts, rules
}

// wireBranchForge makes the forge answer whether a commit is on a branch, and
// take the status a refused workflow posts.
func wireBranchForge(t *testing.T, answer func(ctx context.Context) (bool, error)) *branchForge {
	t.Helper()
	f := &branchForge{MockForge: forge_mocks.NewMockForge(t), answer: answer}
	f.On("Status", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	wireForge(t, f, nil)
	return f
}

func TestNext_ReservedAgentTakesListedWork(t *testing.T) {
	for _, noSchedule := range []bool{true, false} {
		f := wireBranchForge(t, onMain)
		ts, _ := newReservedServer(t, noSchedule)
		_, _, payload := ts.push(t)
		got := ts.next(t)
		require.NotNil(t, got, "no schedule: %v", noSchedule)
		assert.Equal(t, string(payload), string(got.GetPayload()))
		assert.Equal(t, []string{"org/app abc main"}, f.asked, "the commit, on the repo's default branch")
	}
}

// The forge is asked only once a rule matches, and only a clear yes lets the
// run through.
func TestNext_ReservedAgentRefusesACommitNotShownOnTheDefaultBranch(t *testing.T) {
	prev := commitOnMainTimeout
	commitOnMainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { commitOnMainTimeout = prev })
	for name, c := range map[string]struct {
		answer func(ctx context.Context) (bool, error)
		change func(ts *tokenServer)
	}{
		"the compare says not on the branch": {answer: func(context.Context) (bool, error) { return false, nil }},
		"the forge errs":                     {answer: func(context.Context) (bool, error) { return false, errors.New("502") }},
		"the forge does not answer in time": {answer: func(ctx context.Context) (bool, error) {
			<-ctx.Done()
			return true, ctx.Err()
		}},
		"no default branch on record": {answer: onMain, change: func(ts *tokenServer) {
			ts.repo.Branch = ""
			require.NoError(t, ts.store.UpdateRepo(ts.repo))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := wireBranchForge(t, c.answer)
			ts, _ := newReservedServer(t, true)
			if c.change != nil {
				c.change(ts)
			}
			_, wf, _ := ts.push(t)
			assert.Nil(t, ts.next(t))
			got, err := ts.store.WorkflowLoad(wf.ID)
			require.NoError(t, err)
			assert.Equal(t, model.StatusFailure, got.State, "refused at once, not left waiting")
			assert.Contains(t, got.Error, `"builder"`)
			if c.change == nil {
				assert.Len(t, f.asked, 1)
			}
		})
	}
	t.Run("a forge that cannot say", func(t *testing.T) {
		wireRecordingForge(t)
		ts, _ := newReservedServer(t, true)
		_, wf, _ := ts.push(t)
		assert.Nil(t, ts.next(t))
		got, err := ts.store.WorkflowLoad(wf.ID)
		require.NoError(t, err)
		assert.Equal(t, model.StatusFailure, got.State)
	})
	t.Run("a run no rule lets in is refused without asking", func(t *testing.T) {
		f := wireBranchForge(t, onMain)
		ts, _ := newReservedServer(t, true)
		ts.event = model.EventPull
		ts.push(t)
		assert.Nil(t, ts.next(t))
		assert.Empty(t, f.asked)
	})
}

func TestNext_ReservedAgentRefusesOtherWork(t *testing.T) {
	for name, change := range map[string]func(ts *tokenServer, rules string){
		"another event": func(ts *tokenServer, _ string) { ts.event = model.EventPull },
		"another repo": func(ts *tokenServer, rules string) {
			require.NoError(t, os.WriteFile(rules, []byte("builder 999 push refs/heads/main"), 0o600))
		},
		"no rules file":   func(_ *tokenServer, rules string) { require.NoError(t, os.Remove(rules)) },
		"added variables": func(ts *tokenServer, _ string) { ts.variables = map[string]string{"X": "1"} },
	} {
		for _, noSchedule := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, no schedule %v", name, noSchedule), func(t *testing.T) {
				wireRecordingForge(t)
				ts, rules := newReservedServer(t, noSchedule)
				change(ts, rules)
				_, wf, _ := ts.push(t)
				assert.Nil(t, ts.next(t))

				got, err := ts.store.WorkflowLoad(wf.ID)
				require.NoError(t, err)
				assert.Equal(t, model.StatusFailure, got.State, "refused at once, not left waiting")
				assert.Contains(t, got.Error, `"builder"`)
				assert.Empty(t, ts.queue.Info(context.Background()).Running)
			})
		}
	}
}

// Work that did not ask for the agent is left for another one, also when the
// agent's "no schedule" mark is gone and its other labels would match.
func TestNext_ReservedAgentLeavesWorkThatDidNotAskForIt(t *testing.T) {
	for _, noSchedule := range []bool{true, false} {
		ts, _ := newReservedServer(t, noSchedule)
		ts.labels = nil
		_, wf, _ := ts.push(t)
		assert.Nil(t, ts.next(t), "no schedule: %v", noSchedule)
		got, err := ts.store.WorkflowLoad(wf.ID)
		require.NoError(t, err)
		assert.Equal(t, model.StatusPending, got.State)
	}
}

func TestNext_WithNothingReservedTheAgentTakesAnyWork(t *testing.T) {
	ts, _ := newReservedServer(t, false)
	ts.rpc.reserved = nil
	ts.labels, ts.event = nil, model.EventPull
	_, _, payload := ts.push(t)
	got := ts.next(t)
	require.NotNil(t, got)
	assert.Equal(t, string(payload), string(got.GetPayload()))
}

func TestCheckReserved_UnreadableRecordIsARefusal(t *testing.T) {
	ts, _ := newReservedServer(t, true)
	ctx := context.Background()
	assert.Error(t, ts.rpc.checkReserved(ctx, "builder", &model.Task{ID: "x", RepoID: ts.repo.ID}))
	assert.NoError(t, ts.rpc.checkReserved(ctx, "docker", &model.Task{ID: "x"}), "not reserved, so nothing is read")
}
