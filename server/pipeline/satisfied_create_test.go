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

package pipeline

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pubsub"
	"go.woodpecker-ci.org/woodpecker/v3/server/queue"
	"go.woodpecker-ci.org/woodpecker/v3/server/services/config"
	manager_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/mocks"
	registry_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/registry/mocks"
	secret_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/secret/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/services/utils"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
)

const (
	ciYAML          = "when:\n  - event: push\nsteps:\n  - name: test\n    image: alpine\n    commands: [\"true\"]\n"
	integrationYAML = "when:\n  - event: push\ndepends_on: [ci]\nsteps:\n  - name: test\n    image: alpine\n    commands: [\"true\"]\n"
)

// statusLog records the commit statuses the server posts, per workflow.
type statusLog struct {
	sync.Mutex
	got map[string]model.StatusValue
}

func (l *statusLog) record(args mock.Arguments) {
	l.Lock()
	defer l.Unlock()
	w := args.Get(4).(*model.Workflow)
	l.got[w.Name] = w.State
}

func (l *statusLog) of(name string) model.StatusValue {
	l.Lock()
	defer l.Unlock()
	return l.got[name]
}

// fakeService is a signed config extension that serves the two workflows and
// claims the given ones satisfied by an earlier pipeline number.
func fakeService(t *testing.T, claims map[string]int64) string {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.NotEmpty(t, r.Header.Get("Signature"), "the server signs its request")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"configs": []map[string]string{
				{"name": ".woodpecker/ci.yaml", "data": ciYAML},
				{"name": ".woodpecker/integration.yaml", "data": integrationYAML},
			},
			"satisfied": claims,
		})
	}))
	t.Cleanup(ts.Close)
	return ts.URL
}

type createEnv struct {
	s        store.Store
	q        queue.Queue
	repo     *model.Repo
	statuses *statusLog
	prior    *model.Pipeline
}

// newCreateEnv wires Create to a real store and queue, a forge whose commits
// c-old and c-new have the trees given, and the fake config service.
func newCreateEnv(t *testing.T, trees map[string]string, claimsFor func(prior int64) map[string]int64) createEnv {
	t.Helper()
	s := realRestartStore(t)
	user := &model.User{Login: "owner", ForgeRemoteID: "1"}
	require.NoError(t, s.CreateUser(user))
	repo := &model.Repo{ForgeRemoteID: "1", Owner: "org", Name: "fork", FullName: "org/fork", IsActive: true, UserID: user.ID, Config: ".woodpecker"}
	require.NoError(t, s.CreateRepo(repo))
	prior := &model.Pipeline{RepoID: repo.ID, Commit: "c-old", Status: model.StatusSuccess, Event: model.EventPush, Branch: "main"}
	require.NoError(t, s.CreatePipeline(prior))
	require.NoError(t, s.WorkflowsCreate([]*model.Workflow{
		{PipelineID: prior.ID, PID: 1, Name: "ci", State: model.StatusSuccess},
		{PipelineID: prior.ID, PID: 2, Name: "integration", State: model.StatusSuccess},
	}))

	statuses := &statusLog{got: map[string]model.StatusValue{}}
	mf := forge_mocks.NewMockForge(t)
	mf.On("Netrc", mock.Anything, mock.Anything).Return(&model.Netrc{Machine: "m"}, nil)
	mf.On("Name").Return("github").Maybe()
	mf.On("URL").Return("https://github.com").Maybe()
	mf.On("Status", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).
		Run(statuses.record).Return(nil).Maybe()
	fg := &treeForge{MockForge: mf, trees: trees}

	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	client, err := utils.NewHTTPClient(key, "loopback")
	require.NoError(t, err)

	manager := manager_mocks.NewMockManager(t)
	manager.On("ForgeFromRepo", mock.Anything).Return(fg, nil)
	manager.On("ConfigServiceFromRepo", mock.Anything).Return(config.NewHTTP(fakeService(t, claimsFor(prior.Number)), client))
	secrets := secret_mocks.NewMockService(t)
	secrets.On("SecretListPipeline", mock.Anything, mock.Anything).Return(nil, nil).Maybe()
	manager.On("SecretServiceFromRepo", mock.Anything).Return(secrets).Maybe()
	registries := registry_mocks.NewMockService(t)
	registries.On("RegistryListPipeline", mock.Anything, mock.Anything, mock.Anything).Return(nil, nil).Maybe()
	manager.On("RegistryServiceFromRepo", mock.Anything).Return(registries).Maybe()
	manager.On("EnvironmentService").Return(nil).Maybe()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	q := queue.NewMemoryQueue(ctx)
	prevM, prevQ, prevPS := server.Config.Services.Manager, server.Config.Services.Queue, server.Config.Services.Pubsub
	server.Config.Services.Manager, server.Config.Services.Queue, server.Config.Services.Pubsub = manager, q, pubsub.New()
	t.Cleanup(func() {
		server.Config.Services.Manager, server.Config.Services.Queue, server.Config.Services.Pubsub = prevM, prevQ, prevPS
	})
	return createEnv{s: s, q: q, repo: repo, statuses: statuses, prior: prior}
}

func (e createEnv) create(t *testing.T) *model.Pipeline {
	t.Helper()
	pl, err := Create(context.Background(), e.s, e.repo, &model.Pipeline{Event: model.EventPush, Commit: "c-new", Branch: "main", Ref: "refs/heads/main"})
	require.NoError(t, err)
	stored, err := e.s.GetPipeline(pl.ID)
	require.NoError(t, err)
	stored.Workflows, err = e.s.WorkflowGetTree(stored)
	require.NoError(t, err)
	return stored
}

func (e createEnv) queued(t *testing.T) map[string]*model.Task {
	t.Helper()
	info := e.q.Info(context.Background())
	out := map[string]*model.Task{}
	for _, task := range slicesConcat(info.Pending, info.WaitingOnDeps) {
		out[task.Name] = task
	}
	return out
}

func states(pl *model.Pipeline) map[string]model.StatusValue {
	out := map[string]model.StatusValue{}
	for _, w := range pl.Workflows {
		out[w.Name] = w.State
	}
	return out
}

// #447, end to end through Create: a proven claim is never queued, posts a
// success status, and its dependent is queued ready to run.
func TestCreate_ProvenClaimIsNotQueuedAndItsDependentRuns(t *testing.T) {
	e := newCreateEnv(t, map[string]string{"c-old": "T1", "c-new": "T1"},
		func(prior int64) map[string]int64 { return map[string]int64{"ci": prior} })

	pl := e.create(t)

	assert.Equal(t, map[string]model.StatusValue{"ci": model.StatusSuccess, "integration": model.StatusPending}, states(pl))
	queued := e.queued(t)
	require.Len(t, queued, 1, "only integration needs an agent")
	ci := fmt.Sprint(pl.Workflows[0].ID)
	if pl.Workflows[0].Name != "ci" {
		ci = fmt.Sprint(pl.Workflows[1].ID)
	}
	assert.Equal(t, model.StatusSuccess, queued["integration"].DepStatus[ci])
	assert.Equal(t, model.StatusSuccess, e.statuses.of("ci"), "the satisfied workflow's commit status is success")
	assert.NotEmpty(t, pl.Errors, "the pipeline records what it relied on")
}

// When every workflow is satisfied nothing is queued, and the pipeline ends
// success at once instead of waiting forever.
func TestCreate_AllSatisfiedEndsSuccessAtOnce(t *testing.T) {
	e := newCreateEnv(t, map[string]string{"c-old": "T1", "c-new": "T1"},
		func(prior int64) map[string]int64 { return map[string]int64{"ci": prior, "integration": prior} })

	pl := e.create(t)

	assert.Empty(t, e.queued(t))
	assert.Equal(t, model.StatusSuccess, pl.Status)
	assert.NotZero(t, pl.Finished)
}

// Disarm, through Create: a claim on a different tree changes nothing, and
// both workflows are queued.
func TestCreate_ClaimOnAnotherTreeRunsEverything(t *testing.T) {
	e := newCreateEnv(t, map[string]string{"c-old": "T1", "c-new": "T2"},
		func(prior int64) map[string]int64 { return map[string]int64{"ci": prior, "integration": prior} })

	pl := e.create(t)

	assert.Equal(t, map[string]model.StatusValue{"ci": model.StatusPending, "integration": model.StatusPending}, states(pl))
	assert.Len(t, e.queued(t), 2)
}
