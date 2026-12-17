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
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	backend "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	manager_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/mocks"
)

// branchForge is a forge that can say whether a commit is on a branch.
type branchForge struct {
	*forge_mocks.MockForge
	answer func(ctx context.Context) (bool, error)
	asked  []string
}

func (f *branchForge) CommitOnBranch(ctx context.Context, _ *model.User, r *model.Repo, sha, branch string) (bool, error) {
	f.asked = append(f.asked, r.FullName+" "+sha+" "+branch)
	return f.answer(ctx)
}

func wireForge(t *testing.T, f forge.Forge, err error) {
	t.Helper()
	m := manager_mocks.NewMockManager(t)
	m.On("ForgeFromRepo", mock.Anything).Return(f, err).Maybe()
	prev := server.Config.Services.Manager
	server.Config.Services.Manager = m
	t.Cleanup(func() { server.Config.Services.Manager = prev })
}

func onMain(context.Context) (bool, error) { return true, nil }

// claimOf runs a pipeline of the given event and reads the claim as its agent
// receives it, and what the step is told. The workflow must run whatever the
// forge says.
func claimOf(t *testing.T, ts *tokenServer, event model.WebhookEvent) (claim string, present bool, told string) {
	t.Helper()
	ts.event = event
	ts.push(t)
	got := ts.next(t)
	require.NotNil(t, got, "the workflow runs")
	config := new(backend.Config)
	require.NoError(t, json.Unmarshal(got.GetPayload(), config))
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(config.Stages[0].Steps[0].Environment["CI_WORKFLOW_TOKEN_SECRET_STORE"], claims,
		func(*jwt.Token) (any, error) { return ts.pub, nil }, jwt.WithValidMethods([]string{"EdDSA"}))
	require.NoError(t, err)
	for _, secret := range config.Secrets {
		assert.Greater(t, len(secret.Value), 50, "only tokens are masked in logs, not the answer")
	}
	told = config.Stages[0].Steps[0].Environment["CI_COMMIT_ON_MAIN"]
	value, ok := claims["commit_on_main"]
	if !ok {
		return "", false, told
	}
	text, isText := value.(string)
	require.True(t, isText, "a string, like every custom claim")
	return text, true, told
}

func TestNext_CommitOnMain_OnlyWhereTheRefProvesNothing(t *testing.T) {
	for event, want := range map[model.WebhookEvent]bool{
		model.EventTag: true, model.EventRelease: true, model.EventDeploy: true,
		model.EventPush: false, model.EventManual: false, model.EventCron: false, model.EventPull: false,
	} {
		t.Run(string(event), func(t *testing.T) {
			ts := newTokenServer(t)
			f := &branchForge{MockForge: forge_mocks.NewMockForge(t), answer: onMain}
			wireForge(t, f, nil)
			value, present, told := claimOf(t, ts, event)
			assert.Equal(t, want, present)
			if want {
				assert.Equal(t, "true", value)
				assert.Equal(t, "true", told)
				assert.Equal(t, []string{"org/app abc main"}, f.asked, "the commit in the token, against main")
			} else {
				assert.Empty(t, f.asked)
				assert.Empty(t, told)
			}
		})
	}
}

func TestNext_CommitOnMain_IsLeftOutWhenNotProven(t *testing.T) {
	prevWait := commitOnMainTimeout
	commitOnMainTimeout = 50 * time.Millisecond
	t.Cleanup(func() { commitOnMainTimeout = prevWait })

	// The step is told which it was, so that a deploy refused because the forge
	// did not answer is not mistaken for a fault in the release.
	told := map[string]string{"not on main": "false", "the forge fails": "unknown", "the forge is slow": "unknown"}
	for name, answer := range map[string]func(context.Context) (bool, error){
		"not on main":     func(context.Context) (bool, error) { return false, nil },
		"the forge fails": func(context.Context) (bool, error) { return true, errors.New("502") },
		"the forge is slow": func(ctx context.Context) (bool, error) {
			deadline, ok := ctx.Deadline()
			assert.True(t, ok && time.Until(deadline) <= commitOnMainTimeout, "the agent does not wait longer than the limit")
			<-ctx.Done()
			return false, ctx.Err()
		},
	} {
		t.Run(name, func(t *testing.T) {
			ts := newTokenServer(t)
			wireForge(t, &branchForge{MockForge: forge_mocks.NewMockForge(t), answer: answer}, nil)
			_, present, got := claimOf(t, ts, model.EventTag)
			assert.False(t, present)
			assert.Equal(t, told[name], got)
		})
	}
	t.Run("a forge that cannot say", func(t *testing.T) {
		ts := newTokenServer(t)
		wireForge(t, forge_mocks.NewMockForge(t), nil)
		_, present, got := claimOf(t, ts, model.EventTag)
		assert.False(t, present)
		assert.Equal(t, "unknown", got)
	})
	t.Run("no forge", func(t *testing.T) {
		ts := newTokenServer(t)
		wireForge(t, nil, errors.New("no forge"))
		_, present, got := claimOf(t, ts, model.EventTag)
		assert.False(t, present)
		assert.Equal(t, "unknown", got)
	})
	t.Run("no owner to ask as", func(t *testing.T) {
		ts := newTokenServer(t)
		wireForge(t, &branchForge{MockForge: forge_mocks.NewMockForge(t), answer: onMain}, nil)
		ts.repo.UserID = 999
		require.NoError(t, ts.store.UpdateRepo(ts.repo))
		_, present, got := claimOf(t, ts, model.EventTag)
		assert.False(t, present)
		assert.Equal(t, "unknown", got)
	})
}

// A repo that gets no token costs no forge call.
func TestNext_CommitOnMain_UnlistedRepoIsNotLookedUp(t *testing.T) {
	ts := newTokenServer(t)
	f := &branchForge{MockForge: forge_mocks.NewMockForge(t), answer: onMain}
	wireForge(t, f, nil)
	ts.rpc.workflowTokens = nil
	ts.event = model.EventTag
	ts.push(t)
	require.NotNil(t, ts.next(t))
	assert.Empty(t, f.asked)
}
