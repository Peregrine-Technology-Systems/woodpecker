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
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/queue"
)

// #447: a satisfied workflow is never queued, so it needs no agent, and the
// workflow that depends on it sees its success and is dispatched at once.
func TestQueuePipeline_SatisfiedWorkflowIsNotQueuedAndItsDependentRuns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	q := queue.NewMemoryQueue(ctx)
	prev := server.Config.Services.Queue
	server.Config.Services.Queue = q
	t.Cleanup(func() { server.Config.Services.Queue = prev })

	items := pendingItems("ci", "integration")
	items[0].Workflow.State = model.StatusSuccess // satisfied
	items[1].DependsOn = []string{"ci"}

	require.NoError(t, queuePipeline(ctx, &model.Repo{ID: 1}, false, items))

	info := q.Info(ctx)
	assert.Len(t, slicesConcat(info.Pending, info.WaitingOnDeps), 1, "only the dependent is queued")
	pollCtx, done := context.WithTimeout(ctx, 2*time.Second)
	defer done()
	task, err := q.Poll(pollCtx, 1, func(*model.Task) (bool, int) { return true, 1 })
	require.NoError(t, err)
	assert.Equal(t, fmt.Sprint(items[1].Workflow.ID), task.ID)
	assert.Equal(t, model.StatusSuccess, task.DepStatus[fmt.Sprint(items[0].Workflow.ID)])
	assert.True(t, task.ShouldRun())
}

func slicesConcat(a, b []*model.Task) []*model.Task {
	return append(append([]*model.Task{}, a...), b...)
}
