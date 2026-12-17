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
// by the server's record of the run, never by what the workflow says.
func (s *RPC) checkReserved(agent string, task *model.Task) error {
	if !s.reserved.Reserved(agent) {
		return nil
	}
	run, err := s.loadRun(task)
	if err != nil {
		return err
	}
	return s.reserved.Check(agent, run.Pipeline)
}

func (s *RPC) refuseReserved(c context.Context, agent string, task *model.Task, cause error) {
	log.Warn().Err(cause).Str("workflow_id", task.ID).Int64("repo_id", task.RepoID).Msg("reserved agent: the workflow is refused")
	s.failBeforeStart(c, task, fmt.Sprintf("this workflow may not use the agent %q; the server log says why", agent))
}
