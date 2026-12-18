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

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline/stepbuilder"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
)

// treeForge is a forge that names commit trees from a fixed table.
type treeForge struct {
	*forge_mocks.MockForge
	trees map[string]string
	err   error
}

func (f *treeForge) CommitTree(_ context.Context, _ *model.User, _ *model.Repo, sha string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	tree, ok := f.trees[sha]
	if !ok {
		return "", errors.New("unknown commit")
	}
	return tree, nil
}

type claimFixture struct {
	s         store.Store
	repo      *model.Repo
	user      *model.User
	proven    *model.Pipeline // success; ci success, bats failure
	failedRun *model.Pipeline // failure; ci success
}

// seedClaims stores two earlier runs of commit "c-old": one that succeeded
// (its ci workflow passed, its bats workflow failed) and one that failed
// overall although its ci workflow passed.
func seedClaims(t *testing.T) claimFixture {
	t.Helper()
	s := realRestartStore(t)
	user := &model.User{Login: "owner", ForgeRemoteID: "1"}
	require.NoError(t, s.CreateUser(user))
	repo := &model.Repo{ForgeRemoteID: "1", Owner: "org", Name: "fork", FullName: "org/fork", IsActive: true, UserID: user.ID}
	require.NoError(t, s.CreateRepo(repo))
	run := func(status, ci, bats model.StatusValue) *model.Pipeline {
		pl := &model.Pipeline{RepoID: repo.ID, Commit: "c-old", Status: status, Event: model.EventPush, Branch: "main"}
		require.NoError(t, s.CreatePipeline(pl))
		require.NoError(t, s.WorkflowsCreate([]*model.Workflow{
			{PipelineID: pl.ID, PID: 1, Name: "ci", State: ci},
			{PipelineID: pl.ID, PID: 2, Name: "bats", State: bats},
		}))
		return pl
	}
	return claimFixture{
		s: s, repo: repo, user: user,
		proven:    run(model.StatusSuccess, model.StatusSuccess, model.StatusFailure),
		failedRun: run(model.StatusFailure, model.StatusSuccess, model.StatusFailure),
	}
}

func pendingItems(names ...string) []*stepbuilder.Item {
	items := make([]*stepbuilder.Item, 0, len(names))
	for i, name := range names {
		items = append(items, &stepbuilder.Item{Workflow: &model.Workflow{
			ID: int64(100 + i), PID: i + 1, Name: name, State: model.StatusPending,
			Children: []*model.Step{{Name: "test", State: model.StatusPending}},
		}})
	}
	return items
}

// withWorkflows gives the pipeline its items' workflows, as
// setPipelineStepsOnPipeline does.
func withWorkflows(pl *model.Pipeline, items []*stepbuilder.Item) *model.Pipeline {
	for _, item := range items {
		pl.Workflows = append(pl.Workflows, item.Workflow)
	}
	return pl
}

func claimResults(result string) float64 {
	return testutil.ToFloat64(satisfiedClaimsTotal.WithLabelValues(result))
}

// #447: a claim is used only when the server can prove it from its own
// records and the forge's trees. Every other case runs the workflow.
func TestApplySatisfied_OnlyAProvenClaimSkipsTheWorkflow(t *testing.T) {
	f := seedClaims(t)
	sameTree := map[string]string{"c-old": "T1", "c-new": "T1"}

	for name, tc := range map[string]struct {
		claims map[string]int64
		trees  map[string]string
		err    error
		noTree bool
		want   model.StatusValue
		result string
	}{
		"proven":             {map[string]int64{"ci": f.proven.Number}, sameTree, nil, false, model.StatusSuccess, claimAccepted},
		"pipeline failed":    {map[string]int64{"ci": f.failedRun.Number}, sameTree, nil, false, model.StatusPending, claimPipelineNotSuccess},
		"no such pipeline":   {map[string]int64{"ci": 9999}, sameTree, nil, false, model.StatusPending, claimNoPipeline},
		"different tree":     {map[string]int64{"ci": f.proven.Number}, map[string]string{"c-old": "T1", "c-new": "T2"}, nil, false, model.StatusPending, claimTreeMismatch},
		"tree unreadable":    {map[string]int64{"ci": f.proven.Number}, nil, errors.New("forge down"), false, model.StatusPending, claimTreeUnreadable},
		"forge has no trees": {map[string]int64{"ci": f.proven.Number}, nil, nil, true, model.StatusPending, claimTreeUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			pl := &model.Pipeline{ID: 999, RepoID: f.repo.ID, Commit: "c-new", Event: model.EventPush, Branch: "main", SatisfiedClaims: tc.claims}
			items := pendingItems("ci")
			var fg any = &treeForge{MockForge: forge_mocks.NewMockForge(t), trees: tc.trees, err: tc.err}
			if tc.noTree {
				fg = forge_mocks.NewMockForge(t)
			}
			before := claimResults(tc.result)

			applySatisfied(context.Background(), fg.(forge.Forge), f.s, f.repo, f.user, withWorkflows(pl, items))

			assert.Equal(t, tc.want, items[0].Workflow.State)
			assert.InDelta(t, before+1, claimResults(tc.result), 0, tc.result)
		})
	}
}

// The bats workflow failed in the claimed pipeline, and a workflow the claimed
// pipeline never had cannot have passed there.
func TestApplySatisfied_TheClaimedWorkflowMustHavePassed(t *testing.T) {
	f := seedClaims(t)
	fg := &treeForge{MockForge: forge_mocks.NewMockForge(t), trees: map[string]string{"c-old": "T1", "c-new": "T1"}}
	pl := &model.Pipeline{ID: 999, RepoID: f.repo.ID, Commit: "c-new", Event: model.EventPush, Branch: "main",
		SatisfiedClaims: map[string]int64{"bats": f.proven.Number, "lint": f.proven.Number}}
	items := pendingItems("bats", "lint")
	before := claimResults(claimWorkflowNotSuccess)

	applySatisfied(context.Background(), fg, f.s, f.repo, f.user, withWorkflows(pl, items))

	for _, item := range items {
		assert.Equal(t, model.StatusPending, item.Workflow.State, item.Workflow.Name)
	}
	assert.InDelta(t, before+2, claimResults(claimWorkflowNotSuccess), 0)
}

// A service that claims every workflow gets only the ones it can prove.
func TestApplySatisfied_ClaimingEverythingRunsWhatIsNotProven(t *testing.T) {
	f := seedClaims(t)
	fg := &treeForge{MockForge: forge_mocks.NewMockForge(t), trees: map[string]string{"c-old": "T1", "c-new": "T1"}}
	claims := map[string]int64{}
	for _, name := range []string{"ci", "bats", "lint", "deploy"} {
		claims[name] = f.proven.Number
	}
	pl := &model.Pipeline{ID: 999, RepoID: f.repo.ID, Commit: "c-new", Event: model.EventPush, Branch: "main", SatisfiedClaims: claims}
	items := pendingItems("ci", "bats", "lint", "deploy")

	applySatisfied(context.Background(), fg, f.s, f.repo, f.user, withWorkflows(pl, items))

	got := map[string]model.StatusValue{}
	for _, item := range items {
		got[item.Workflow.Name] = item.Workflow.State
	}
	assert.Equal(t, map[string]model.StatusValue{
		"ci": model.StatusSuccess, "bats": model.StatusPending, "lint": model.StatusPending, "deploy": model.StatusPending,
	}, got)
}

// An accepted claim marks its steps skipped, and the pipeline says which run
// and which tree it relied on.
func TestApplySatisfied_RecordsWhatItReliedOn(t *testing.T) {
	f := seedClaims(t)
	fg := &treeForge{MockForge: forge_mocks.NewMockForge(t), trees: map[string]string{"c-old": "T1", "c-new": "T1"}}
	pl := &model.Pipeline{ID: 999, RepoID: f.repo.ID, Commit: "c-new", Event: model.EventPush, Branch: "main", SatisfiedClaims: map[string]int64{"ci": f.proven.Number}}
	items := pendingItems("ci")

	applySatisfied(context.Background(), fg, f.s, f.repo, f.user, withWorkflows(pl, items))

	w := items[0].Workflow
	assert.Equal(t, model.StatusSuccess, w.State)
	assert.NotZero(t, w.Started)
	assert.Equal(t, w.Started, w.Finished)
	assert.Equal(t, model.StatusSkipped, w.Children[0].State)
	require.Len(t, pl.Errors, 1)
	assert.True(t, pl.Errors[0].IsWarning)
	assert.Contains(t, pl.Errors[0].Message, "ci")
	assert.Contains(t, pl.Errors[0].Message, "T1")
	assert.Contains(t, pl.Errors[0].Message, "#1")
}

// Without claims nothing is looked up, and a blocked workflow (awaiting
// approval) is never satisfied.
func TestApplySatisfied_NoClaimsOrBlockedChangeNothing(t *testing.T) {
	f := seedClaims(t)
	fg := &treeForge{MockForge: forge_mocks.NewMockForge(t), err: errors.New("must not be asked")}

	items := pendingItems("ci")
	applySatisfied(context.Background(), fg, f.s, f.repo, f.user, withWorkflows(&model.Pipeline{ID: 999, Commit: "c-new", Event: model.EventPush, Branch: "main"}, items))
	assert.Equal(t, model.StatusPending, items[0].Workflow.State)

	items[0].Workflow.State = model.StatusBlocked
	before := claimResults(claimTreeUnreadable)
	applySatisfied(context.Background(), fg, f.s, f.repo, f.user,
		withWorkflows(&model.Pipeline{ID: 999, Commit: "c-new", Event: model.EventPush, Branch: "main", SatisfiedClaims: map[string]int64{"ci": f.proven.Number}}, items))
	assert.Equal(t, model.StatusBlocked, items[0].Workflow.State)
	assert.InDelta(t, before, claimResults(claimTreeUnreadable), 0, "a blocked workflow is not even checked")
}
