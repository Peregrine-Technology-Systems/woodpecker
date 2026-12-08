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
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/rs/zerolog/log"

	pipeline_errors "go.woodpecker-ci.org/woodpecker/v3/pipeline/errors"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/plugin"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
)

const (
	claimAccepted           = "accepted"
	claimNoPipeline         = "no_pipeline"
	claimPipelineNotSuccess = "pipeline_not_success"
	claimWorkflowNotSuccess = "workflow_not_success"
	claimTreeMismatch       = "tree_mismatch"
	claimTreeUnreadable     = "tree_unreadable"
	claimEventMismatch      = "event_mismatch"
	claimBranchMismatch     = "branch_mismatch"
	claimEventNotPush       = "event_not_push"
)

var satisfiedClaimsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "woodpecker",
	Name:      "satisfied_claims_total",
	Help:      "Config-service claims that a workflow already ran on this tree, by result (#447).",
}, []string{"result"})

// A labelled counter publishes nothing until its first increment. Publish
// every result at 0 from boot, so "no claims" and "metric missing" differ.
func init() {
	for _, result := range []string{claimAccepted, claimNoPipeline, claimPipelineNotSuccess,
		claimWorkflowNotSuccess, claimTreeMismatch, claimTreeUnreadable,
		claimEventNotPush, claimEventMismatch, claimBranchMismatch} {
		satisfiedClaimsTotal.WithLabelValues(result)
	}
}

// commitTreeResolver is implemented by a forge that can name a commit's git
// tree (the GitHub forge does). A forge without it never has a workflow
// satisfied, because no claim can be proven.
type commitTreeResolver interface {
	CommitTree(ctx context.Context, u *model.User, r *model.Repo, sha string) (string, error)
}

// claimCheck holds what proving one pipeline's claims needs.
type claimCheck struct {
	ctx   context.Context
	forge forge.Forge
	store store.Store
	repo  *model.Repo
	user  *model.User
	pl    *model.Pipeline
}

// applySatisfied marks each pending workflow the config service claimed as
// already run, but only when the server proves the claim ([pts] #447; ENG
// ruling on infra#9346): this is a push, and the named pipeline of this repo
// was a push to the same branch that succeeded (#451), its workflow of the
// same name succeeded, and its commit has this commit's git tree. Any doubt
// leaves the workflow to run.
//
// It works on the pipeline's workflows, which are the same objects the queue
// later reads from the pipeline items.
func applySatisfied(ctx context.Context, fg forge.Forge, s store.Store, repo *model.Repo, user *model.User, pl *model.Pipeline) {
	if len(pl.SatisfiedClaims) == 0 {
		return
	}
	c := claimCheck{ctx: ctx, forge: fg, store: s, repo: repo, user: user, pl: pl}
	for _, w := range pl.Workflows {
		number, claimed := pl.SatisfiedClaims[w.Name]
		if !claimed || w.State != model.StatusPending {
			continue
		}
		tree, result := c.prove(w.Name, number)
		satisfiedClaimsTotal.WithLabelValues(result).Inc()
		log.Info().Str("repo", repo.FullName).Int64("pipeline", pl.Number).Str("workflow", w.Name).
			Int64("claimed_pipeline", number).Str("result", result).Msg("satisfied claim (#447)")
		if result == claimAccepted {
			markSatisfied(pl, w, number, tree)
		}
	}
}

// prove checks one claim and returns the shared tree, or why it does not hold.
func (c claimCheck) prove(workflow string, number int64) (string, string) {
	prior, err := c.store.GetPipelineNumber(c.repo, number)
	if err != nil || prior == nil || prior.ID == c.pl.ID {
		return "", claimNoPipeline
	}
	if prior.Status != model.StatusSuccess {
		return "", claimPipelineNotSuccess
	}
	// [pts] #451: a workflow can run different steps by event and branch, so
	// only a push on the same branch proves a push. Other events are never
	// satisfied for now.
	if c.pl.Event != model.EventPush {
		return "", claimEventNotPush
	}
	if prior.Event != c.pl.Event {
		return "", claimEventMismatch
	}
	if prior.Branch != c.pl.Branch {
		return "", claimBranchMismatch
	}
	if !workflowPassed(c.store, prior, workflow) {
		return "", claimWorkflowNotSuccess
	}
	return c.sameTree(prior.Commit)
}

func workflowPassed(s store.Store, prior *model.Pipeline, name string) bool {
	workflows, err := s.WorkflowGetTree(prior)
	if err != nil {
		return false
	}
	for _, w := range workflows {
		if w.Name == name {
			return w.State == model.StatusSuccess
		}
	}
	return false
}

// sameTree reads both commits' trees from the forge.
func (c claimCheck) sameTree(priorCommit string) (string, string) {
	resolver, ok := c.forge.(commitTreeResolver)
	if !ok {
		return "", claimTreeUnreadable
	}
	now, err := resolver.CommitTree(c.ctx, c.user, c.repo, c.pl.Commit)
	if err != nil || now == "" {
		return "", claimTreeUnreadable
	}
	then, err := resolver.CommitTree(c.ctx, c.user, c.repo, priorCommit)
	if err != nil || then == "" {
		return "", claimTreeUnreadable
	}
	if now != then {
		return "", claimTreeMismatch
	}
	return now, claimAccepted
}

// markSatisfied records a proven claim: the workflow ends success without
// running, its steps are skipped, and the pipeline says what it relied on.
func markSatisfied(pl *model.Pipeline, w *model.Workflow, number int64, tree string) {
	now := time.Now().Unix()
	w.State = model.StatusSuccess
	w.Started, w.Finished = now, now
	for _, step := range w.Children {
		step.State = model.StatusSkipped
	}
	pl.Errors = append(pl.Errors, &pipeline_errors.PipelineError{
		Type:      pipeline_errors.PipelineErrorTypeGeneric,
		IsWarning: true,
		Message:   fmt.Sprintf("workflow %q was not run: pipeline #%d already passed it on the same tree (%s)", w.Name, number, tree),
	})
}

// allSatisfied reports whether no workflow needs to run and at least one was
// satisfied. A pipeline of skipped workflows alone is left as before.
func allSatisfied(workflows []*model.Workflow) bool {
	satisfied := false
	for _, w := range workflows {
		switch w.State {
		case model.StatusSuccess:
			satisfied = true
		case model.StatusSkipped:
		default:
			return false
		}
	}
	return satisfied
}

// finishSatisfied ends a pipeline whose workflows were all satisfied.
func finishSatisfied(ctx context.Context, fg forge.Forge, s store.Store, pl *model.Pipeline, repo *model.Repo, user *model.User) (*model.Pipeline, error) {
	done, err := UpdateStatusToDone(s, *pl, FinalPipelineStatus(pl), time.Now().Unix())
	if err != nil {
		return nil, fmt.Errorf("finish satisfied pipeline: %w", err)
	}
	publishPipeline(ctx, fg, done, repo, user)
	EmitEvent(plugin.EventPipelineCompleted, repo, done, "")
	return done, nil
}
