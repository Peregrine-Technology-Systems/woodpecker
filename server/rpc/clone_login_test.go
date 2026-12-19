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
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	backend "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	manager_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/mocks"
)

// #473: these read the workflow as an agent receives it.

type cloneForge struct {
	*forge_mocks.MockForge
	login *model.Netrc
	err   error
	asked []string
	ended chan string
}

func (f *cloneForge) CancelAppToken(_ context.Context, token string) error {
	f.ended <- token
	return nil
}

func TestDone_CancelsTheCloneLogin(t *testing.T) {
	f := &cloneForge{login: freshLogin, ended: make(chan string, 1)}
	ts := newCloneServer(t, f)
	ts.steps = privateSteps()
	_, wf, _ := ts.push(t)
	received(t, ts)
	id, ctx := strconv.FormatInt(wf.ID, 10), nextTestCtx(t, ts.agent.ID)
	require.NoError(t, ts.rpc.Init(ctx, id, rpc.WorkflowState{Started: 1}))
	require.NoError(t, ts.rpc.Done(ctx, id, rpc.WorkflowState{Started: 1, Finished: 2}))
	select {
	case token := <-f.ended:
		assert.Equal(t, "fresh", token)
	case <-time.After(time.Second):
		t.Error("the login was not cancelled")
	}
}

func (f *cloneForge) CloneLogin(_ context.Context, r *model.Repo) (*model.Netrc, error) {
	f.asked = append(f.asked, r.FullName)
	return f.login, f.err
}

func newCloneServer(t *testing.T, f *cloneForge) *tokenServer {
	t.Helper()
	f.MockForge = forge_mocks.NewMockForge(t)
	f.On("Status", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	m := manager_mocks.NewMockManager(t)
	m.On("ForgeFromRepo", mock.Anything).Return(f, nil).Maybe()
	prev := server.Config.Services.Manager
	server.Config.Services.Manager = m
	t.Cleanup(func() { server.Config.Services.Manager = prev })
	ts := newTokenServer(t)
	ts.rpc.workflowTokens = nil
	return ts
}

func privateSteps() []*backend.Step {
	login := func() map[string]string {
		return map[string]string{"CI_NETRC_MACHINE": "github.com", "CI_NETRC_USERNAME": "old", "CI_NETRC_PASSWORD": "old", "X": "1"}
	}
	return []*backend.Step{
		{Name: "clone", Type: backend.StepTypeClone, Environment: login()},
		{Name: "git-plugin", Type: backend.StepTypePlugin, Environment: login()},
		{Name: "asks-for-it", Type: backend.StepTypeCommands, Environment: login()},
		{Name: "test", Type: backend.StepTypeCommands, Environment: map[string]string{"X": "1"}},
	}
}

func received(t *testing.T, ts *tokenServer) (*backend.Config, string) {
	t.Helper()
	got := ts.next(t)
	require.NotNil(t, got)
	config := new(backend.Config)
	require.NoError(t, json.Unmarshal(got.GetPayload(), config))
	return config, string(got.GetPayload())
}

var freshLogin = &model.Netrc{Machine: "github.com", Login: "x-access-token", Password: "fresh"}

func TestNext_CloneStepGetsAFreshLogin(t *testing.T) {
	f := &cloneForge{login: freshLogin}
	ts := newCloneServer(t, f)
	ts.steps = privateSteps()
	ts.push(t)
	config, payload := received(t, ts)

	steps := config.Stages[0].Steps
	for _, s := range steps[:2] {
		assert.Equal(t, map[string]string{"CI_NETRC_MACHINE": "github.com", "CI_NETRC_USERNAME": "x-access-token", "CI_NETRC_PASSWORD": "fresh", "X": "1"}, s.Environment, s.Name)
	}
	for _, s := range steps[2:] {
		assert.Equal(t, map[string]string{"X": "1"}, s.Environment, s.Name)
	}
	assert.NotContains(t, payload, `"old"`, "a login from when the workflow was queued is gone")
	assert.Equal(t, []string{"org/app"}, f.asked, "the repo comes from the server's record, and it's asked once")
	require.Len(t, config.Secrets, 1, "the agent masks what it finds here")
	assert.Equal(t, "fresh", config.Secrets[0].Value)
	rows, err := ts.store.TaskList()
	require.NoError(t, err)
	for _, r := range rows {
		assert.NotContains(t, string(r.Data), "fresh", "it is never stored")
	}
}

func TestNext_ForkPullRequestGetsNoLogin(t *testing.T) {
	f := &cloneForge{login: freshLogin}
	ts := newCloneServer(t, f)
	ts.steps, ts.event, ts.fromFork = privateSteps(), model.EventPull, true
	ts.push(t)
	config, payload := received(t, ts)
	assert.Empty(t, f.asked)
	assert.NotContains(t, payload, "CI_NETRC")
	assert.Empty(t, config.Secrets)
}

func TestNext_WithoutALoginTheWorkflowFails(t *testing.T) {
	ts := newCloneServer(t, &cloneForge{err: errors.New("no token")})
	ts.steps = privateSteps()
	_, wf, _ := ts.push(t)
	assert.Nil(t, ts.next(t), "it must not run with the old login")
	got, err := ts.store.WorkflowLoad(wf.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusFailure, got.State)
	assert.Contains(t, got.Error, "clone")
}

func TestNext_NothingChangesWithoutNeed(t *testing.T) {
	t.Run("a workflow without a login", func(t *testing.T) {
		f := &cloneForge{login: freshLogin}
		ts := newCloneServer(t, f)
		_, _, payload := ts.push(t)
		_, got := received(t, ts)
		assert.Equal(t, string(payload), got)
		assert.Empty(t, f.asked)
	})
	t.Run("no App is configured", func(t *testing.T) {
		ts := newCloneServer(t, &cloneForge{})
		ts.steps = privateSteps()
		_, _, payload := ts.push(t)
		_, got := received(t, ts)
		assert.Equal(t, string(payload), got)
	})
	t.Run("another forge", func(t *testing.T) {
		ts := newCloneServer(t, &cloneForge{login: freshLogin})
		m := manager_mocks.NewMockManager(t)
		m.On("ForgeFromRepo", mock.Anything).Return(forge_mocks.NewMockForge(t), nil)
		server.Config.Services.Manager = m
		ts.steps = privateSteps()
		_, _, payload := ts.push(t)
		_, got := received(t, ts)
		assert.Equal(t, string(payload), got)
	})
}

func TestAddCloneLogin_UnreadableRecordsAreErrors(t *testing.T) {
	f := &cloneForge{login: freshLogin}
	ts := newCloneServer(t, f)
	w := &rpc.Workflow{Config: &backend.Config{Stages: []*backend.Stage{{Steps: privateSteps()}}}}
	assert.NoError(t, ts.rpc.addCloneLogin(t.Context(), &model.Task{ID: "x"}, &rpc.Workflow{}), "nothing to clone")
	assert.Error(t, ts.rpc.addCloneLogin(t.Context(), &model.Task{ID: "x", RepoID: ts.repo.ID}, w))

	_, wf, _ := ts.push(t)
	m := manager_mocks.NewMockManager(t)
	m.On("ForgeFromRepo", mock.Anything).Return(nil, errors.New("gone"))
	server.Config.Services.Manager = m
	task := &model.Task{ID: strconv.FormatInt(wf.ID, 10), RepoID: ts.repo.ID}
	assert.ErrorContains(t, ts.rpc.addCloneLogin(t.Context(), task, w), "gone")
	assert.Empty(t, f.asked)
}
