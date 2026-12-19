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
	"bytes"
	"context"
	"errors"
	"time"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/workflowtoken"
)

// proveRunTimeout bounds how long an agent waits for the forge's answers.
const proveRunTimeout = 20 * time.Second

// proveRun shows that the run's commit is on the branch and that the workflow
// file the server kept is the one on that branch now (#476). So neither a file
// that came with the run nor an old one that was changed since counts.
func (s *RPC) proveRun(c context.Context, fg forge.Forge, run workflowtoken.Run, branch string) error {
	ctx, cancel := context.WithTimeout(c, proveRunTimeout)
	defer cancel()
	checker, ok := fg.(branchChecker)
	if !ok {
		return errors.New("this forge cannot say what a branch contains")
	}
	user, err := s.store.GetUser(run.Repo.UserID)
	if err != nil {
		return err
	}
	forge.Refresh(ctx, fg, s.store, user)
	on, err := checker.CommitOnBranch(ctx, user, run.Repo, run.Pipeline.Commit, branch)
	if err != nil {
		return err
	}
	if !on {
		return errors.New("its commit is not on the branch")
	}
	kept, err := s.keptFile(run)
	if err != nil {
		return err
	}
	onBranch, err := fileOnBranch(ctx, fg, user, run, branch)
	if err != nil {
		return err
	}
	if !bytes.Equal(kept, onBranch) {
		return errors.New("its file is not the one on the branch")
	}
	return nil
}

// keptFile returns the workflow's file as the server recorded it for the run.
func (s *RPC) keptFile(run workflowtoken.Run) ([]byte, error) {
	if run.Repo.Config != "" {
		return nil, errors.New("the repo keeps its workflows in a place of its own")
	}
	files, err := s.store.ConfigsForPipeline(run.Pipeline.ID)
	if err != nil {
		return nil, err
	}
	var kept [][]byte
	for _, f := range files {
		if f.Name == run.Workflow.Name {
			kept = append(kept, f.Data)
		}
	}
	if len(kept) != 1 {
		return nil, errors.New("the server has no single file for it")
	}
	return kept[0], nil
}

func fileOnBranch(ctx context.Context, fg forge.Forge, user *model.User, run workflowtoken.Run, branch string) ([]byte, error) {
	head := *run.Pipeline
	head.Commit = "refs/heads/" + branch
	for _, ending := range []string{".yaml", ".yml"} {
		content, err := fg.File(ctx, user, run.Repo, &head, ".woodpecker/"+run.Workflow.Name+ending)
		if err == nil || !errors.Is(err, &forge_types.ErrConfigNotFound{}) {
			return content, err
		}
	}
	return nil, errors.New("the branch has no such file")
}
