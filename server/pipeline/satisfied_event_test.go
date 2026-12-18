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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// #451 (INF's security review): the same tree is not enough. A workflow can
// run different steps by event and by branch, so a success on a pull request,
// a manual run or another branch does not prove a push on this branch.
func TestApplySatisfied_PriorMustShareEventAndBranch(t *testing.T) {
	for name, tc := range map[string]struct {
		event   model.WebhookEvent
		branch  string
		current model.WebhookEvent
		want    model.StatusValue
		result  string
	}{
		"push on main proves push on main": {model.EventPush, "main", model.EventPush, model.StatusSuccess, claimAccepted},
		"pull request":                     {model.EventPull, "main", model.EventPush, model.StatusPending, claimEventMismatch},
		"manual run":                       {model.EventManual, "main", model.EventPush, model.StatusPending, claimEventMismatch},
		"push on another branch":           {model.EventPush, "feature", model.EventPush, model.StatusPending, claimBranchMismatch},
		// push only, for now: a pull request is never satisfied, even by its twin
		"pull request proving pull request": {model.EventPull, "main", model.EventPull, model.StatusPending, claimEventNotPush},
	} {
		t.Run(name, func(t *testing.T) {
			f := seedClaims(t)
			prior := &model.Pipeline{RepoID: f.repo.ID, Commit: "c-old", Status: model.StatusSuccess, Event: tc.event, Branch: tc.branch}
			require.NoError(t, f.s.CreatePipeline(prior))
			require.NoError(t, f.s.WorkflowsCreate([]*model.Workflow{{PipelineID: prior.ID, PID: 1, Name: "ci", State: model.StatusSuccess}}))
			fg := &treeForge{MockForge: forge_mocks.NewMockForge(t), trees: map[string]string{"c-old": "T1", "c-new": "T1"}}
			pl := withWorkflows(&model.Pipeline{ID: 999, RepoID: f.repo.ID, Commit: "c-new", Event: tc.current, Branch: "main",
				SatisfiedClaims: map[string]int64{"ci": prior.Number}}, pendingItems("ci"))
			before := claimResults(tc.result)

			applySatisfied(context.Background(), fg, f.s, f.repo, f.user, pl)

			assert.Equal(t, tc.want, pl.Workflows[0].State)
			assert.InDelta(t, before+1, claimResults(tc.result), 0, tc.result)
		})
	}
}
