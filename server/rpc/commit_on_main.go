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
	"errors"
	"time"

	"github.com/rs/zerolog/log"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/workflowtoken"
)

// mainBranch is fixed, not the repo's default branch: releases are cut from
// main also where the default branch is another one.
const mainBranch = "main"

// commitOnMainTimeout bounds how long an agent waits for the forge's answer.
var commitOnMainTimeout = 5 * time.Second

// branchChecker is implemented by a forge that can say whether a branch
// contains a commit (the GitHub forge does).
type branchChecker interface {
	CommitOnBranch(ctx context.Context, u *model.User, r *model.Repo, sha, branch string) (bool, error)
}

// commitOnMain reports whether the forge shows the run's commit to be on main
// ([pts] #460). It asks only for a tag, a release or a deployment, whose ref
// does not say which branch the commit is on. Only a clear yes puts the claim
// in the token; the workflow runs in any case.
func (s *RPC) commitOnMain(c context.Context, run workflowtoken.Run) workflowtoken.CommitOnMain {
	switch run.Pipeline.Event {
	case model.EventTag, model.EventRelease, model.EventDeploy:
	default:
		return ""
	}
	on, err := s.askCommitOnMain(c, run)
	if err == nil && on {
		return workflowtoken.OnMain
	}
	log.Warn().Err(err).Str("repo", run.Repo.FullName).Int64("pipeline", run.Pipeline.Number).Str("commit", run.Pipeline.Commit).
		Msg("workflow token: the commit is not shown to be on main, so the token does not say it is")
	if err != nil {
		return workflowtoken.OnMainUnknown
	}
	return workflowtoken.NotOnMain
}

func (s *RPC) askCommitOnMain(c context.Context, run workflowtoken.Run) (bool, error) {
	return s.askCommitOnBranch(c, run, mainBranch)
}

// askCommitOnBranch asks the forge whether the branch contains the run's
// commit, waiting at most commitOnMainTimeout.
func (s *RPC) askCommitOnBranch(c context.Context, run workflowtoken.Run, branch string) (bool, error) {
	ctx, cancel := context.WithTimeout(c, commitOnMainTimeout)
	defer cancel()
	fg, err := server.Config.Services.Manager.ForgeFromRepo(run.Repo)
	if err != nil {
		return false, err
	}
	checker, ok := fg.(branchChecker)
	if !ok {
		return false, errors.New("this forge cannot say what a branch contains")
	}
	user, err := s.store.GetUser(run.Repo.UserID)
	if err != nil {
		return false, err
	}
	forge.Refresh(ctx, fg, s.store, user)
	return checker.CommitOnBranch(ctx, user, run.Repo, run.Pipeline.Commit, branch)
}
