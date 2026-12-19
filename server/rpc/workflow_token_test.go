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
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	backend "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/rpc/proto"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/logging"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pubsub"
	"go.woodpecker-ci.org/woodpecker/v3/server/queue"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/workflowtoken"
)

// #456: these read the workflow as an agent receives it, over a real database
// and queue, and check the token with nothing but the public key. If an
// upstream upgrade drops the signing, they fail.

type tokenServer struct {
	store   store.Store
	queue   queue.Queue
	rpc     *RPC
	repo    *model.Repo
	agent   *model.Agent
	pub     ed25519.PublicKey
	keyFile string
	repos   string
	event   model.WebhookEvent // of the pipelines push queues; a push if empty
	// what push adds to the task and the pipeline (#463)
	labels, variables map[string]string
	// the steps push queues, if not one plain step, and whether it's from a fork (#473)
	steps    []*backend.Step
	fromFork bool
	config   string // the workflow's file as the server keeps it, if any (#476)
}

func newTokenServer(t *testing.T) *tokenServer {
	t.Helper()
	ts := &tokenServer{store: realStore(t), keyFile: filepath.Join(t.TempDir(), "key"), repos: filepath.Join(t.TempDir(), "repos")}
	ts.queue = newQueue(t, ts.store)
	prevQ, prevPS := server.Config.Services.Queue, server.Config.Services.Pubsub
	server.Config.Services.Queue, server.Config.Services.Pubsub = ts.queue, pubsub.New()
	t.Cleanup(func() { server.Config.Services.Queue, server.Config.Services.Pubsub = prevQ, prevPS })

	user := &model.User{Login: "owner", ForgeRemoteID: "1"}
	require.NoError(t, ts.store.CreateUser(user))
	ts.repo = &model.Repo{ForgeRemoteID: "1", Owner: "org", Name: "app", FullName: "org/app", IsActive: true, UserID: user.ID}
	require.NoError(t, ts.store.CreateRepo(ts.repo))
	ts.agent = &model.Agent{Name: "a", OrgID: model.IDNotSet, LastWork: time.Now().Unix()}
	require.NoError(t, ts.store.AgentCreate(ts.agent))

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ts.keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600))
	require.NoError(t, os.WriteFile(ts.repos, []byte(strconv.FormatInt(ts.repo.ID, 10)), 0o600))
	ts.pub = pub

	t.Setenv(workflowtoken.EnvKeyFile, ts.keyFile)
	t.Setenv(workflowtoken.EnvReposFile, ts.repos)
	t.Setenv(workflowtoken.EnvAudiences, "secret-store")
	// The real constructor, so that losing the wiring fails here too.
	prevReg := prometheus.DefaultRegisterer
	prometheus.DefaultRegisterer = prometheus.NewRegistry()
	t.Cleanup(func() { prometheus.DefaultRegisterer = prevReg })
	ts.rpc = NewRPC(ts.queue, logging.New(), server.Config.Services.Pubsub, ts.store)
	prevHost := server.Config.Server.Host
	server.Config.Server.Host = "https://ci.example.com"
	t.Cleanup(func() { server.Config.Server.Host = prevHost })
	return ts
}

// push queues one workflow of a push to main and returns it with its payload.
func (ts *tokenServer) push(t *testing.T) (*model.Pipeline, *model.Workflow, []byte) {
	t.Helper()
	event := ts.event
	if event == "" {
		event = model.EventPush
	}
	pl := &model.Pipeline{RepoID: ts.repo.ID, Status: model.StatusPending, Event: event, Branch: "main", Ref: "refs/heads/main", Commit: "abc", AdditionalVariables: ts.variables, FromFork: ts.fromFork}
	require.NoError(t, ts.store.CreatePipeline(pl))
	step := &model.Step{PipelineID: pl.ID, PPID: 1, PID: 2, UUID: "s" + strconv.FormatInt(pl.ID, 10), Name: "s", State: model.StatusPending, Failure: model.FailureFail}
	wf := &model.Workflow{PipelineID: pl.ID, PID: 1, Name: "deploy", State: model.StatusPending, Children: []*model.Step{step}}
	require.NoError(t, ts.store.WorkflowsCreate([]*model.Workflow{wf}))
	id := strconv.FormatInt(wf.ID, 10)
	if ts.config != "" {
		file, err := ts.store.ConfigPersist(&model.Config{RepoID: ts.repo.ID, Name: "deploy", Data: []byte(ts.config)})
		require.NoError(t, err)
		require.NoError(t, ts.store.PipelineConfigCreate(&model.PipelineConfig{ConfigID: file.ID, PipelineID: pl.ID}))
	}
	steps := ts.steps
	if steps == nil {
		steps = []*backend.Step{{Name: "s", Environment: map[string]string{"X": "1"}}}
	}
	config := &backend.Config{Stages: []*backend.Stage{{Steps: steps}}}
	data, err := json.Marshal(rpc.Workflow{ID: id, Config: config, Timeout: 30})
	require.NoError(t, err)
	task := &model.Task{ID: id, PipelineID: pl.ID, RepoID: ts.repo.ID, Data: data, Labels: maps.Clone(ts.labels)}
	require.NoError(t, task.ApplyLabelsFromRepo(ts.repo))
	require.NoError(t, ts.queue.PushAtOnce(context.Background(), []*model.Task{task}))
	payload, err := json.Marshal(config)
	require.NoError(t, err)
	return pl, wf, payload
}

// next is what an agent gets over gRPC, or nil if it gets nothing in time.
func (ts *tokenServer) next(t *testing.T) *proto.Workflow {
	t.Helper()
	ctx, cancel := context.WithTimeout(nextTestCtx(t, ts.agent.ID), time.Second)
	defer cancel()
	res, err := NewWoodpeckerServer(ts.rpc).Next(ctx, &proto.NextRequest{Filter: &proto.Filter{Labels: map[string]string{"repo": "*"}}})
	if err != nil {
		require.ErrorIs(t, err, context.DeadlineExceeded)
	}
	return res.GetWorkflow()
}

func TestNext_AgentReceivesAVerifiableToken(t *testing.T) {
	ts := newTokenServer(t)
	pl, wf, _ := ts.push(t)
	got := ts.next(t)
	require.NotNil(t, got)
	config := new(backend.Config)
	require.NoError(t, json.Unmarshal(got.GetPayload(), config))
	raw := config.Stages[0].Steps[0].Environment["CI_WORKFLOW_TOKEN_SECRET_STORE"]
	require.NotEmpty(t, raw)

	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return ts.pub, nil }, jwt.WithValidMethods([]string{"EdDSA"}))
	require.NoError(t, err)
	assert.NotEmpty(t, claims["jti"])
	exp, _ := claims["exp"].(float64)
	assert.InDelta(t, time.Now().Add(30*time.Minute).Unix(), int64(exp), 10)
	for _, k := range []string{"jti", "exp", "iat", "nbf"} {
		require.Contains(t, claims, k)
		delete(claims, k)
	}
	assert.Equal(t, jwt.MapClaims{
		"iss": "https://ci.example.com", "sub": "repo:" + strconv.FormatInt(ts.repo.ID, 10), "aud": "secret-store",
		"repo_id": strconv.FormatInt(ts.repo.ID, 10), "repo": "org/app",
		"event": "push", "ref": "refs/heads/main", "branch": "main", "commit": "abc",
		"from_fork": "false", "caller_variables": "none",
		"pipeline": strconv.FormatInt(pl.Number, 10), "workflow_id": strconv.FormatInt(wf.ID, 10), "workflow": "deploy",
	}, claims)

	require.Len(t, config.Secrets, 1, "the agent masks what it finds here")
	assert.Equal(t, raw, config.Secrets[0].Value)

	rows, err := ts.store.TaskList()
	require.NoError(t, err)
	for _, r := range rows {
		assert.NotContains(t, string(r.Data), raw, "the token is never stored")
	}
}

// ENG's condition on #456: a signing fault must not touch any other repo.
func TestNext_UnlistedRepoIsUnchangedEvenWithABrokenKey(t *testing.T) {
	ts := newTokenServer(t)
	require.NoError(t, os.WriteFile(ts.repos, []byte("999\n"), 0o600))
	require.NoError(t, os.WriteFile(ts.keyFile, []byte("broken"), 0o600))
	_, _, payload := ts.push(t)
	got := ts.next(t)
	require.NotNil(t, got)
	assert.Equal(t, string(payload), string(got.GetPayload()))
}

func TestNext_ListedRepoFailsLoudlyWhenItsTokenCannotBeSigned(t *testing.T) {
	rec := wireRecordingForge(t)
	ts := newTokenServer(t)
	require.NoError(t, os.WriteFile(ts.keyFile, []byte("broken"), 0o600))
	pl, wf, _ := ts.push(t)

	assert.Nil(t, ts.next(t), "the workflow must not run without its token")

	gotWf, err := ts.store.WorkflowLoad(wf.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusFailure, gotWf.State, "failed, not skipped")
	assert.Contains(t, gotWf.Error, "workflow token")
	gotPl, err := ts.store.GetPipeline(pl.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusFailure, gotPl.Status)
	assert.NotZero(t, gotPl.Started, "its duration is measured from a real start")
	posts := rec.posts["deploy"]
	require.NotEmpty(t, posts)
	assert.Equal(t, model.StatusFailure, posts[len(posts)-1], "the commit status says so")
	assert.Empty(t, ts.queue.Info(context.Background()).Running, "nothing is left holding the agent")
}

// A task that names a repo its pipeline does not belong to gets no token.
func TestNext_TaskForAnotherReposPipelineIsRefused(t *testing.T) {
	ts := newTokenServer(t)
	_, wf, _ := ts.push(t)
	task := &model.Task{ID: strconv.FormatInt(wf.ID, 10), RepoID: ts.repo.ID + 1}
	require.NoError(t, os.WriteFile(ts.repos, []byte(strconv.FormatInt(task.RepoID, 10)), 0o600))
	assert.ErrorContains(t, ts.rpc.addWorkflowToken(t.Context(), task, &rpc.Workflow{}), "belongs to repo")
}

func TestAddWorkflowToken_UnreadableRecordsAreErrors(t *testing.T) {
	ts := newTokenServer(t)
	assert.Error(t, ts.rpc.addWorkflowToken(t.Context(), &model.Task{ID: "x", RepoID: ts.repo.ID}, &rpc.Workflow{}))
	assert.Error(t, ts.rpc.addWorkflowToken(t.Context(), &model.Task{ID: "12345", RepoID: ts.repo.ID}, &rpc.Workflow{}))

	orphan := &model.Workflow{PipelineID: 777, PID: 1, Name: "w"}
	require.NoError(t, ts.store.WorkflowsCreate([]*model.Workflow{orphan}))
	assert.Error(t, ts.rpc.addWorkflowToken(t.Context(), &model.Task{ID: strconv.FormatInt(orphan.ID, 10), RepoID: ts.repo.ID}, &rpc.Workflow{}))
}

// Nothing can be recorded for a workflow the server does not know, but it must
// not stop the agent from getting other work.
func TestFailUnsigned_UnknownWorkflowOnlyLogs(t *testing.T) {
	ts := newTokenServer(t)
	assert.NotPanics(t, func() {
		ts.rpc.failUnsigned(nextTestCtx(t, ts.agent.ID), &model.Task{ID: "12345"}, assert.AnError)
	})
}
