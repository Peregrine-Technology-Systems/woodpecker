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
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	backend_types "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pubsub"
	"go.woodpecker-ci.org/woodpecker/v3/server/queue"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
)

// noWorkflowTree is a real store that cannot read a pipeline's workflows.
type noWorkflowTree struct{ store.Store }

func (noWorkflowTree) WorkflowGetTree(*model.Pipeline) ([]*model.Workflow, error) {
	return nil, errors.New("db")
}

// noPipelineUpdate is a real store that cannot update a pipeline.
type noPipelineUpdate struct{ store.Store }

func (noPipelineUpdate) UpdatePipeline(*model.Pipeline) error { return errors.New("db") }

// noActiveList is a real store that cannot list active pipelines.
type noActiveList struct{ store.Store }

func (noActiveList) GetActivePipelineList(*model.Repo) ([]*model.Pipeline, error) {
	return nil, errors.New("db")
}

// #447: an error reading either record is doubt, and doubt runs the workflow.
func TestApplySatisfied_UnreadableRecordsRunTheWorkflow(t *testing.T) {
	f := seedClaims(t)
	claim := func() *model.Pipeline {
		return withWorkflows(&model.Pipeline{ID: 999, RepoID: f.repo.ID, Commit: "c-new", Event: model.EventPush, Branch: "main",
			SatisfiedClaims: map[string]int64{"ci": f.proven.Number}}, pendingItems("ci"))
	}

	t.Run("workflows unreadable", func(t *testing.T) {
		fg := &treeForge{MockForge: forge_mocks.NewMockForge(t), trees: map[string]string{"c-old": "T1", "c-new": "T1"}}
		pl := claim()
		applySatisfied(context.Background(), fg, noWorkflowTree{f.s}, f.repo, f.user, pl)
		assert.Equal(t, model.StatusPending, pl.Workflows[0].State)
	})
	t.Run("earlier commit's tree unreadable", func(t *testing.T) {
		fg := &treeForge{MockForge: forge_mocks.NewMockForge(t), trees: map[string]string{"c-new": "T1"}}
		pl := claim()
		applySatisfied(context.Background(), fg, f.s, f.repo, f.user, pl)
		assert.Equal(t, model.StatusPending, pl.Workflows[0].State)
	})
}

func startEnv(t *testing.T) *forge_mocks.MockForge {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	prevQ, prevPS := server.Config.Services.Queue, server.Config.Services.Pubsub
	server.Config.Services.Queue, server.Config.Services.Pubsub = queue.NewMemoryQueue(ctx), pubsub.New()
	t.Cleanup(func() { server.Config.Services.Queue, server.Config.Services.Pubsub = prevQ, prevPS })
	fg := forge_mocks.NewMockForge(t)
	fg.On("Status", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	return fg
}

// A pipeline whose workflows are all satisfied but whose finish cannot be
// saved returns the error rather than claiming it finished.
func TestStart_AllSatisfiedButUnsavableIsAnError(t *testing.T) {
	fg := startEnv(t)
	f := seedClaims(t)
	items := pendingItems("ci")
	items[0].Workflow.State = model.StatusSuccess
	pl := withWorkflows(&model.Pipeline{ID: f.proven.ID, RepoID: f.repo.ID}, items)

	_, err := start(context.Background(), fg, noPipelineUpdate{f.s}, pl, f.user, f.repo, items)
	require.ErrorContains(t, err, "finish satisfied pipeline")
}

// start's other failures, unchanged by #447: a failed cancel of earlier
// pipelines is logged and the pipeline still starts; a workflow that cannot
// be encoded for the queue stops it.
func TestStart_CancelAndQueueFailures(t *testing.T) {
	fg := startEnv(t)
	f := seedClaims(t)
	f.repo.CancelPreviousPipelineEvents = []model.WebhookEvent{model.EventPush}

	items := pendingItems("ci")
	pl := withWorkflows(&model.Pipeline{ID: f.proven.ID, RepoID: f.repo.ID, Event: model.EventPush}, items)
	got, err := start(context.Background(), fg, noActiveList{f.s}, pl, f.user, f.repo, items)
	require.NoError(t, err)
	assert.Equal(t, pl, got)

	bad := pendingItems("ci")
	bad[0].Config = &backend_types.Config{Stages: []*backend_types.Stage{{Steps: []*backend_types.Step{
		{Name: "x", BackendOptions: map[string]any{"unencodable": make(chan int)}},
	}}}}
	_, err = start(context.Background(), fg, f.s, withWorkflows(&model.Pipeline{ID: f.proven.ID, RepoID: f.repo.ID}, bad), f.user, f.repo, bad)
	require.Error(t, err)
}
