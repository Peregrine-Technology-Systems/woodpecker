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
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	backend "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/jobtoken"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	manager_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/workflowtoken"
)

// #476: these read the workflow as an agent receives it, over a real database
// and queue.

type appForge struct {
	*forge_mocks.MockForge
	mu        sync.Mutex
	asked     []string // "<first repo> <its right to contents>"
	cancelled []string
	failAfter int  // tokens made before GitHub refuses; 0 is never
	onBranch  bool // what GitHub says of the run's commit
	branchErr error
	files     map[string]string // "<ref> <path>" -> content
	checked   []string
}

func (f *appForge) AppToken(_ context.Context, owner string, repos []string, p map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAfter > 0 && len(f.asked) == f.failAfter {
		return "", errors.New("refused")
	}
	f.asked = append(f.asked, owner+"/"+repos[0]+" contents="+p["contents"])
	return "tok" + strconv.Itoa(len(f.asked)), nil
}

func (f *appForge) CancelAppToken(_ context.Context, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelled = append(f.cancelled, token)
	return errors.New("cancelling may fail without harm")
}

func (f *appForge) CommitOnBranch(_ context.Context, _ *model.User, _ *model.Repo, sha, branch string) (bool, error) {
	f.checked = append(f.checked, sha+" on "+branch)
	return f.onBranch, f.branchErr
}

func (f *appForge) File(_ context.Context, _ *model.User, _ *model.Repo, p *model.Pipeline, name string) ([]byte, error) {
	if content, ok := f.files[p.Commit+" "+name]; ok {
		if content == "ERR" {
			return nil, errors.New("github is down")
		}
		return []byte(content), nil
	}
	return nil, &forge_types.ErrConfigNotFound{Configs: []string{name}}
}

func (f *appForge) ended() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.cancelled...)
}

const jobList = `{"repos": {"org/app": {"branches": ["main"], "read": ["lib"], "jobs": [
  {"workflow": "deploy", "permissions": {"contents": "write"}, "reason": "release"}]}}}`

// newJobServer queues the workflow "deploy" of org/app for pushes to main.
func newJobServer(t *testing.T, list string) (*tokenServer, *appForge) {
	t.Helper()
	f := &appForge{MockForge: forge_mocks.NewMockForge(t), onBranch: true, files: map[string]string{"refs/heads/main .woodpecker/deploy.yaml": "steps"}}
	f.On("Status", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	m := manager_mocks.NewMockManager(t)
	m.On("ForgeFromRepo", mock.Anything).Return(f, nil).Maybe()
	prev := server.Config.Services.Manager
	server.Config.Services.Manager = m
	t.Cleanup(func() { server.Config.Services.Manager = prev })
	ts := newTokenServer(t)
	ts.rpc.workflowTokens = nil
	ts.config = "steps"
	useJobList(t, list)
	return ts, f
}

func useJobList(t *testing.T, list string) {
	t.Helper()
	file := t.TempDir() + "/list.json"
	require.NoError(t, os.WriteFile(file, []byte(list), 0o600))
	t.Setenv(jobtoken.EnvFile, file)
}

func environment(c *backend.Config) map[string]string { return c.Stages[0].Steps[0].Environment }

func TestNext_AListedJobGetsItsTokens(t *testing.T) {
	ts, f := newJobServer(t, jobList)
	ts.push(t)
	config, _ := received(t, ts)
	assert.Equal(t, map[string]string{
		"X": "1", "CI_GITHUB_TOKEN_FROM": "server",
		"CI_GITHUB_TOKEN": "tok1", "CI_GITHUB_TOKEN_DEPS": "tok2",
	}, environment(config))
	assert.Equal(t, []string{"org/app contents=write", "org/lib contents=read"}, f.asked)
	assert.Equal(t, []string{"abc on main"}, f.checked, "the run's own commit")
	masked := []string{}
	for _, s := range config.Secrets {
		masked = append(masked, s.Value)
	}
	assert.ElementsMatch(t, []string{"tok1", "tok2"}, masked)
	rows, err := ts.store.TaskList()
	require.NoError(t, err)
	for _, r := range rows {
		assert.NotContains(t, string(r.Data), "tok", "they are never stored")
	}
	assert.Empty(t, f.ended())
}

func TestNext_AJobThatCannotBeProvedFails(t *testing.T) {
	for name, change := range map[string]func(*tokenServer, *appForge){
		"its commit is not on the branch":    func(_ *tokenServer, f *appForge) { f.onBranch = false },
		"GitHub does not say":                func(_ *tokenServer, f *appForge) { f.branchErr = errors.New("down") },
		"its file is not the branch's":       func(ts *tokenServer, _ *appForge) { ts.config = "other steps" },
		"the server kept no file":            func(ts *tokenServer, _ *appForge) { ts.config = "" },
		"the branch has no such file":        func(_ *tokenServer, f *appForge) { f.files = nil },
		"GitHub does not give the file":      func(_ *tokenServer, f *appForge) { f.files["refs/heads/main .woodpecker/deploy.yaml"] = "ERR" },
		"only the run's own commit has it":   func(_ *tokenServer, f *appForge) { f.files = map[string]string{"abc .woodpecker/deploy.yaml": "steps"} },
		"the repo keeps its files elsewhere": func(ts *tokenServer, _ *appForge) { ts.repo.Config = "ci/" },
		"GitHub refuses the first token":     func(_ *tokenServer, f *appForge) { f.asked, f.failAfter = []string{"x"}, 1 },
	} {
		t.Run(name, func(t *testing.T) {
			ts, f := newJobServer(t, jobList)
			change(ts, f)
			require.NoError(t, ts.store.UpdateRepo(ts.repo))
			_, wf, _ := ts.push(t)
			assert.Nil(t, ts.next(t), "it must not run with less, or with a token of its own")
			got, err := ts.store.WorkflowLoad(wf.ID)
			require.NoError(t, err)
			assert.Equal(t, model.StatusFailure, got.State)
			assert.Contains(t, got.Error, "GitHub token")
		})
	}
}

func TestKeptFile_TwoOfOneNameAreNone(t *testing.T) {
	ts, _ := newJobServer(t, jobList)
	pl, wf, _ := ts.push(t)
	second, err := ts.store.ConfigPersist(&model.Config{RepoID: ts.repo.ID, Name: "deploy", Data: []byte("other")})
	require.NoError(t, err)
	require.NoError(t, ts.store.PipelineConfigCreate(&model.PipelineConfig{ConfigID: second.ID, PipelineID: pl.ID}))
	_, err = ts.rpc.keptFile(workflowtoken.Run{Repo: ts.repo, Pipeline: pl, Workflow: wf})
	assert.ErrorContains(t, err, "no single file")
}

func TestNext_TheOtherFileEndingWorksToo(t *testing.T) {
	ts, f := newJobServer(t, jobList)
	f.files = map[string]string{"refs/heads/main .woodpecker/deploy.yml": "steps"}
	ts.push(t)
	config, _ := received(t, ts)
	assert.NotEmpty(t, environment(config)["CI_GITHUB_TOKEN"])
}

func TestNext_TokensMadeBeforeARefusalAreCancelled(t *testing.T) {
	ts, f := newJobServer(t, jobList)
	f.failAfter = 1
	ts.push(t)
	assert.Nil(t, ts.next(t))
	assert.Eventually(t, func() bool { return len(f.ended()) == 1 }, time.Second, 5*time.Millisecond)
}

func TestNext_AnOrdinaryJobOnlyReads(t *testing.T) {
	ts, f := newJobServer(t, `{"repos": {"Org/App": {}}}`)
	ts.push(t)
	config, _ := received(t, ts)
	assert.Equal(t, map[string]string{"X": "1", "CI_GITHUB_TOKEN_FROM": "server", "CI_GITHUB_TOKEN": "tok1"}, environment(config))
	assert.Equal(t, []string{"org/app contents=read"}, f.asked)
	assert.Empty(t, f.checked, "there is nothing to prove")
}

func TestNext_AForkIsToldThatThereIsNone(t *testing.T) {
	ts, f := newJobServer(t, jobList)
	ts.event, ts.fromFork = model.EventPull, true
	ts.push(t)
	config, _ := received(t, ts)
	assert.Equal(t, map[string]string{"X": "1", "CI_GITHUB_TOKEN_FROM": "server"}, environment(config))
	assert.Empty(t, f.asked)
}

func TestNext_WithoutTheListNothingChanges(t *testing.T) {
	for name, set := range map[string]func(*testing.T){
		"off":        func(t *testing.T) { t.Setenv(jobtoken.EnvFile, "") },
		"not listed": func(t *testing.T) { useJobList(t, `{"repos": {"org/other": {}}}`) },
	} {
		t.Run(name, func(t *testing.T) {
			ts, f := newJobServer(t, jobList)
			set(t)
			_, _, payload := ts.push(t)
			_, got := received(t, ts)
			assert.Equal(t, string(payload), got)
			assert.Empty(t, f.asked)
		})
	}
}

func TestNext_ABrokenListStopsEveryRepo(t *testing.T) {
	ts, _ := newJobServer(t, `{"repos": {"org/other": {"typo": 1}}}`)
	_, wf, _ := ts.push(t)
	assert.Nil(t, ts.next(t))
	got, err := ts.store.WorkflowLoad(wf.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusFailure, got.State)
}

func TestDone_CancelsTheTokens(t *testing.T) {
	ts, f := newJobServer(t, jobList)
	_, wf, _ := ts.push(t)
	received(t, ts)
	id, ctx := strconv.FormatInt(wf.ID, 10), nextTestCtx(t, ts.agent.ID)
	require.NoError(t, ts.rpc.Init(ctx, id, rpc.WorkflowState{Started: 1}))
	assert.Empty(t, f.ended(), "not while it runs")
	require.NoError(t, ts.rpc.Done(ctx, id, rpc.WorkflowState{Started: 1, Finished: 2}))
	assert.Eventually(t, func() bool { return len(f.ended()) == 2 }, time.Second, 5*time.Millisecond)
	assert.ElementsMatch(t, []string{"tok1", "tok2"}, f.ended())
}

func TestNext_AnotherTryEndsTheEarlierTokens(t *testing.T) {
	ts, f := newJobServer(t, jobList)
	_, wf, _ := ts.push(t)
	ts.rpc.handed.add(strconv.FormatInt(wf.ID, 10), f, "earlier")
	received(t, ts)
	assert.Eventually(t, func() bool { return len(f.ended()) == 1 }, time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"earlier"}, f.ended())
}

func TestHandedTokens(t *testing.T) {
	f := &appForge{}
	h := &handedTokens{}
	h.add("1", f, "old")
	h.byWorkflow["1"].at = time.Now().Add(-2 * time.Hour)
	h.add("2", f, "a")
	h.add("2", f, "b")
	assert.NotContains(t, h.byWorkflow, "1", "one that has run out is forgotten")
	h.cancel("2")
	h.cancel("2")
	h.cancel("never handed out")
	assert.Eventually(t, func() bool { return len(f.ended()) == 2 }, time.Second, 5*time.Millisecond)
	assert.ElementsMatch(t, []string{"a", "b"}, f.ended())
	assert.Empty(t, h.byWorkflow)
}

func TestAddJobTokens_Faults(t *testing.T) {
	ts, _ := newJobServer(t, jobList)
	w := &rpc.Workflow{Config: &backend.Config{}}
	assert.Error(t, ts.rpc.addJobTokens(t.Context(), &model.Task{ID: "x", RepoID: ts.repo.ID}, w), "no such workflow")

	_, wf, _ := ts.push(t)
	task := &model.Task{ID: strconv.FormatInt(wf.ID, 10), RepoID: ts.repo.ID}
	m := manager_mocks.NewMockManager(t)
	server.Config.Services.Manager = m
	m.On("ForgeFromRepo", mock.Anything).Return(nil, errors.New("gone")).Once()
	assert.ErrorContains(t, ts.rpc.addJobTokens(t.Context(), task, w), "gone")
	m.On("ForgeFromRepo", mock.Anything).Return(forge_mocks.NewMockForge(t), nil)
	assert.ErrorContains(t, ts.rpc.addJobTokens(t.Context(), task, w), "this forge")
	assert.ErrorContains(t, ts.rpc.addJobTokens(t.Context(), task, &rpc.Workflow{}), "config")
}

func TestProveRun_Faults(t *testing.T) {
	ts, f := newJobServer(t, jobList)
	pl, wf, _ := ts.push(t)
	run := workflowtoken.Run{Repo: ts.repo, Pipeline: pl, Workflow: wf}
	require.NoError(t, ts.rpc.proveRun(t.Context(), f, run, "main"))
	assert.ErrorContains(t, ts.rpc.proveRun(t.Context(), forge_mocks.NewMockForge(t), run, "main"), "this forge")
	nobody := *ts.repo
	nobody.UserID = 999
	run.Repo = &nobody
	assert.Error(t, ts.rpc.proveRun(t.Context(), f, run, "main"), "the repo belongs to nobody")
}
