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
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline"
	"go.woodpecker-ci.org/woodpecker/v3/server/pubsub"
)

// #443, pipeline 666 replayed through the real Cancel and the real Done on a
// real database and queue: a user cancels while the last workflow runs, and
// its step finishes before the kill reaches it. The agent reports success.
// The pipeline must end killed, not success. A pipeline nobody cancelled,
// on the same store, still ends success.
func TestCancel_WhileTheLastWorkflowFinishesStillEndsKilled(t *testing.T) {
	wireRecordingForge(t)
	s := realStore(t)
	user := &model.User{Login: "owner", ForgeRemoteID: "1"}
	require.NoError(t, s.CreateUser(user))
	repo := &model.Repo{ForgeRemoteID: "1", Owner: "org", Name: "fork", FullName: "org/fork", IsActive: true, UserID: user.ID}
	require.NoError(t, s.CreateRepo(repo))
	agent := &model.Agent{Name: "a", OrgID: model.IDNotSet}
	require.NoError(t, s.AgentCreate(agent))

	q := newQueue(t, s)
	prevQ, prevPS := server.Config.Services.Queue, server.Config.Services.Pubsub
	server.Config.Services.Queue, server.Config.Services.Pubsub = q, pubsub.New()
	t.Cleanup(func() { server.Config.Services.Queue, server.Config.Services.Pubsub = prevQ, prevPS })
	r := newDoneRPC(q, s)
	ctx := agentCtx(agent.ID)
	now := time.Now().Unix()

	// One pipeline whose earlier workflow succeeded and whose last one runs.
	run := func() (*model.Pipeline, *model.Workflow) {
		pl := &model.Pipeline{RepoID: repo.ID, Status: model.StatusRunning, Started: now, Event: model.EventManual, Branch: "main"}
		require.NoError(t, s.CreatePipeline(pl))
		build := &model.Workflow{PipelineID: pl.ID, PID: 1, Name: "build", State: model.StatusSuccess, Started: now, Finished: now + 1}
		cleanup := &model.Workflow{PipelineID: pl.ID, PID: 2, Name: "cleanup", State: model.StatusRunning, AgentID: agent.ID, Started: now + 2, DependsOn: []string{"build"}}
		require.NoError(t, s.WorkflowsCreate([]*model.Workflow{build, cleanup}))
		require.NoError(t, q.PushAtOnce(context.Background(), []*model.Task{{ID: strconv.FormatInt(cleanup.ID, 10), PipelineID: pl.ID}}))
		require.Equal(t, strconv.FormatInt(cleanup.ID, 10), claim(t, q, agent.ID).ID)
		return pl, cleanup
	}

	cancelled, cleanup := run()
	require.NoError(t, pipeline.Cancel(context.Background(), nil, s, repo, user, cancelled, &model.CancelInfo{CanceledByUser: "ops"}, false))
	require.NoError(t, r.Done(ctx, strconv.FormatInt(cleanup.ID, 10), rpc.WorkflowState{Started: now + 2, Finished: now + 3}))

	got, err := s.GetPipeline(cancelled.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusKilled, got.Status, "the cancel is not overwritten by the last workflow's success")
	w, err := s.WorkflowLoad(cleanup.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusSuccess, w.State, "the workflow itself still says what it did")

	plain, last := run()
	require.NoError(t, r.Done(ctx, strconv.FormatInt(last.ID, 10), rpc.WorkflowState{Started: now + 2, Finished: now + 3}))
	got, err = s.GetPipeline(plain.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusSuccess, got.Status, "a pipeline nobody cancelled still ends success")
}
