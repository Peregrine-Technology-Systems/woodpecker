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

	"github.com/rs/zerolog/log"

	pipelineConsts "go.woodpecker-ci.org/woodpecker/v3/pipeline"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/queue"
	"go.woodpecker-ci.org/woodpecker/v3/server/workflowtoken"
)

// onlyAskedFor narrows a reserved agent's filter to the work that asks for it
// by name, so that it neither takes nor refuses anything else (#463).
func (s *RPC) onlyAskedFor(agent string, filter queue.FilterFn) queue.FilterFn {
	if !s.reserved.Reserved(agent) {
		return filter
	}
	return func(task *model.Task) (bool, int) {
		if task.Labels[pipelineConsts.LabelFilterBackend] != agent {
			return false, 0
		}
		return filter(task)
	}
}

// checkReserved returns why the task may not run on the agent, or nil. It goes
// by the server's record of the run, never by what the workflow says. Once a
// rule lets the run in, the forge must also show its commit on the repo's
// default branch; anything but a clear yes is a refusal.
func (s *RPC) checkReserved(c context.Context, agent string, task *model.Task) error {
	if !s.reserved.Reserved(agent) {
		return nil
	}
	run, err := s.loadRun(task)
	if err != nil {
		return err
	}
	if err := s.reserved.Check(agent, run.Pipeline); err != nil {
		return err
	}
	return s.onDefaultBranch(c, run)
}

func (s *RPC) onDefaultBranch(c context.Context, run workflowtoken.Run) error {
	branch := run.Repo.Branch
	if branch == "" {
		return fmt.Errorf("repo %d has no default branch on record", run.Repo.ID)
	}
	on, err := s.askCommitOnBranch(c, run, branch)
	if err != nil {
		return fmt.Errorf("cannot tell whether commit %q is on the default branch %q: %w", run.Pipeline.Commit, branch, err)
	}
	if !on {
		return fmt.Errorf("commit %q is not on the default branch %q", run.Pipeline.Commit, branch)
	}
	return nil
}

func (s *RPC) refuseReserved(c context.Context, agent string, task *model.Task, cause error) {
	log.Warn().Err(cause).Str("workflow_id", task.ID).Int64("repo_id", task.RepoID).Msg("reserved agent: the workflow is refused")
	s.failBeforeStart(c, task, fmt.Sprintf("this workflow may not use the agent %q; the server log says why", agent))
}
