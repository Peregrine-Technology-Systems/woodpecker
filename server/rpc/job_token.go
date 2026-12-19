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
	"fmt"

	"github.com/rs/zerolog/log"

	backend "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/jobtoken"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// tokenSource says in every step of a listed repo that the server decides
// about its tokens, also when there is none.
const tokenSource = jobtoken.Variable + "_FROM"

// appTokenForge is a forge that can make and end a token with given rights.
type appTokenForge interface {
	tokenCanceller
	AppToken(ctx context.Context, owner string, repos []string, permissions map[string]string) (string, error)
}

// addJobTokens gives a listed repo's workflow the tokens the list allows it
// (#476). Who the run belongs to comes from the server's own record. Any error
// means that the workflow must not run: it would lack a token it counts on.
func (s *RPC) addJobTokens(c context.Context, task *model.Task, w *rpc.Workflow) error {
	if !jobtoken.Enabled() {
		return nil
	}
	run, err := s.loadRun(task)
	if err != nil {
		return err
	}
	entry, err := jobtoken.Lookup(run.Repo.FullName)
	if err != nil || entry == nil {
		return err
	}
	if w.Config == nil {
		return errors.New("the workflow config is missing")
	}
	fg, err := server.Config.Services.Manager.ForgeFromRepo(run.Repo)
	if err != nil {
		return err
	}
	maker, ok := fg.(appTokenForge)
	if !ok {
		return errors.New("this forge cannot make tokens")
	}
	plan := entry.For(run.Repo, run.Pipeline, run.Workflow.Name)
	if plan.ProveOn != "" {
		if err := s.proveRun(c, fg, run, plan.ProveOn); err != nil {
			return fmt.Errorf("%s is not shown to be from %s: %w", run.Workflow.Name, plan.ProveOn, err)
		}
	}
	setInEveryStep(w.Config, tokenSource, "server")
	for _, t := range plan.Tokens {
		token, err := maker.AppToken(c, run.Repo.Owner, t.Repos, t.Permissions)
		if err != nil {
			return fmt.Errorf("%s: %w", t.Variable, err)
		}
		s.handed.add(task.ID, maker, token)
		setInEveryStep(w.Config, t.Variable, token)
		// The agent masks what it finds here.
		w.Config.Secrets = append(w.Config.Secrets, &backend.Secret{Name: t.Variable, Value: token})
	}
	return nil
}

func setInEveryStep(config *backend.Config, name, value string) {
	for _, stage := range config.Stages {
		for _, step := range stage.Steps {
			if step.Environment == nil {
				step.Environment = map[string]string{}
			}
			step.Environment[name] = value
		}
	}
}

func (s *RPC) failWithoutJobTokens(c context.Context, task *model.Task, cause error) {
	log.Error().Err(cause).Str("workflow_id", task.ID).Int64("repo_id", task.RepoID).Msg("job tokens: the workflow cannot get them, so it fails")
	s.failBeforeStart(c, task, "the server could not give this workflow its GitHub token; the server log says why")
}
