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
	"fmt"
	"strconv"
	"time"

	"github.com/rs/zerolog/log"

	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/workflowtoken"
)

// addWorkflowToken signs the workflow's tokens if its repo is listed (#456).
// What the token says comes from the database, never from the task's config,
// which carries values a repo can set.
func (s *RPC) addWorkflowToken(c context.Context, task *model.Task, w *rpc.Workflow) error {
	if !s.workflowTokens.Enabled(task.RepoID) {
		return nil
	}
	run, err := s.loadRun(task)
	if err != nil {
		return err
	}
	run.CommitOnMain = s.commitOnMain(c, run)
	return s.workflowTokens.Add(w, run)
}

// loadRun reads the run a task belongs to from the server's own records.
func (s *RPC) loadRun(task *model.Task) (run workflowtoken.Run, err error) {
	id, err := strconv.ParseInt(task.ID, 10, 64)
	if err != nil {
		return run, err
	}
	// The address is read here because it is configured after NewRPC runs.
	run.Issuer = server.Config.Server.Host
	if run.Workflow, err = s.store.WorkflowLoad(id); err != nil {
		return run, err
	}
	if run.Pipeline, err = s.store.GetPipeline(run.Workflow.PipelineID); err != nil {
		return run, err
	}
	if run.Pipeline.RepoID != task.RepoID {
		return run, fmt.Errorf("workflow %d belongs to repo %d, not %d", id, run.Pipeline.RepoID, task.RepoID)
	}
	run.Repo, err = s.store.GetRepo(task.RepoID)
	return run, err
}

// failUnsigned ends a workflow whose token could not be signed.
func (s *RPC) failUnsigned(c context.Context, task *model.Task, cause error) {
	log.Error().Err(cause).Str("workflow_id", task.ID).Int64("repo_id", task.RepoID).Msg("workflow token: cannot sign, so the workflow fails")
	s.failBeforeStart(c, task, "the server could not sign a workflow token for this workflow; the server log says why")
}

// failBeforeStart fails a workflow that no agent was given. It is started
// first, because a workflow that never started ends skipped, not failed.
func (s *RPC) failBeforeStart(c context.Context, task *model.Task, reason string) {
	now := time.Now().Unix()
	if err := s.Init(c, task.ID, rpc.WorkflowState{Started: now}); err != nil {
		log.Error().Err(err).Str("workflow_id", task.ID).Msg("cannot start the workflow to fail it")
	}
	if err := s.Done(c, task.ID, rpc.WorkflowState{Started: now, Finished: now, Error: reason}); err != nil {
		log.Error().Err(err).Str("workflow_id", task.ID).Msg("cannot fail the workflow")
	}
}
