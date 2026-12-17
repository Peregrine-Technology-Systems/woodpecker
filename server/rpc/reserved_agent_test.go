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
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	return ts, rules
}

func TestNext_ReservedAgentTakesListedWork(t *testing.T) {
	for _, noSchedule := range []bool{true, false} {
		ts, _ := newReservedServer(t, noSchedule)
		_, _, payload := ts.push(t)
		got := ts.next(t)
		require.NotNil(t, got, "no schedule: %v", noSchedule)
		assert.Equal(t, string(payload), string(got.GetPayload()))
	}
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
	assert.Error(t, ts.rpc.checkReserved("builder", &model.Task{ID: "x", RepoID: ts.repo.ID}))
	assert.NoError(t, ts.rpc.checkReserved("docker", &model.Task{ID: "x"}), "not reserved, so nothing is read")
}
