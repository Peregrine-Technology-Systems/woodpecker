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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
)

// #418 and #425: a server restarts while an agent runs a workflow. Real
// database, real fifo, real persistent wrapper: only what the database keeps
// crosses the restart. The agent that held the workflow must still be its
// holder afterwards, and an agent that came back under a new id must not be.

func restartedWhileRunning(t *testing.T) (s store.Store, after *RPC, holder, other context.Context, wf *model.Workflow) {
	t.Helper()
	s = realStore(t)
	repo := &model.Repo{ForgeRemoteID: "1", Owner: "org", Name: "infra", FullName: "org/infra", IsActive: true}
	require.NoError(t, s.CreateRepo(repo))
	ids := [2]int64{}
	for i := range ids {
		a := &model.Agent{Name: "build-host", OwnerID: model.IDNotSet, OrgID: model.IDNotSet, Token: "t"}
		require.NoError(t, s.AgentCreate(a))
		ids[i] = a.ID
	}
	pl, wf := runningPipeline(t, s, repo, ids[0])

	before := newQueue(t, s)
	require.NoError(t, before.PushAtOnce(context.Background(), []*model.Task{{ID: strconv.FormatInt(wf.ID, 10), PipelineID: pl.ID}}))
	claim(t, before, ids[0])

	// --- restart ---
	after = NewRPCForTesting(newQueue(t, s), s)
	return s, after, asAgent(strconv.FormatInt(ids[0], 10)), asAgent(strconv.FormatInt(ids[1], 10)), wf
}

func TestRestart_TheAgentStillHoldsItsWorkflow(t *testing.T) {
	s, after, holder, _, wf := restartedWhileRunning(t)
	id := strconv.FormatInt(wf.ID, 10)

	require.NoError(t, after.Extend(holder, id), "the first renewal after the restart")
	step, err := s.StepByUUID("step-" + strconv.FormatInt(wf.PipelineID, 10))
	require.NoError(t, err)
	workflow, err := s.WorkflowByStep(step)
	require.NoError(t, err)
	assert.Equal(t, wf.ID, workflow.ID, "a log line or step update resolves to the held workflow")
	agent, err := after.getAgentFromContext(holder)
	require.NoError(t, err)
	assert.NoError(t, after.checkWorkflowOwner(agent, workflow, true), "held in the queue, not only recorded on the workflow")
}

func TestRestart_ANewAgentIDDoesNotHoldTheOldWorkflow(t *testing.T) {
	s, after, _, other, wf := restartedWhileRunning(t)
	id := strconv.FormatInt(wf.ID, 10)

	assert.ErrorIs(t, after.Extend(other, id), ErrAgentNotWorkflowOwner)
	assert.ErrorIs(t, after.Done(other, id, rpc.WorkflowState{Finished: 2}), ErrAgentNotWorkflowOwner)
	got, err := s.WorkflowLoad(wf.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusRunning, got.State, "a refused report changes nothing")
}
