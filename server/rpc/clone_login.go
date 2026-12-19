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

	"github.com/rs/zerolog/log"

	backend "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

const (
	netrcMachine  = "CI_NETRC_MACHINE"
	netrcUsername = "CI_NETRC_USERNAME"
	netrcPassword = "CI_NETRC_PASSWORD"
)

// cloneLoginForge is a forge that can make a login for one workflow's clone.
type cloneLoginForge interface {
	CloneLogin(context.Context, *model.Repo) (*model.Netrc, error)
}

// addCloneLogin gives the steps that clone a login made now, in place of
// whatever was there when the workflow was queued (#473). A workflow may wait
// for longer than such a login lasts. A fork's pull request gets none.
func (s *RPC) addCloneLogin(c context.Context, task *model.Task, w *rpc.Workflow) error {
	steps := stepsWithLogin(w.Config)
	if len(steps) == 0 {
		return nil
	}
	run, err := s.loadRun(task)
	if err != nil {
		return err
	}
	fg, err := server.Config.Services.Manager.ForgeFromRepo(run.Repo)
	if err != nil {
		return err
	}
	maker, ok := fg.(cloneLoginForge)
	if !ok {
		return nil
	}
	if run.Pipeline.FromFork {
		removeLogin(steps)
		return nil
	}
	login, err := maker.CloneLogin(c, run.Repo)
	if err != nil || login == nil {
		return err
	}
	removeLogin(steps)
	for _, step := range steps {
		if step.Type == backend.StepTypeClone || step.Type == backend.StepTypePlugin {
			step.Environment[netrcMachine] = login.Machine
			step.Environment[netrcUsername] = login.Login
			step.Environment[netrcPassword] = login.Password
		}
	}
	if canceller, ok := fg.(tokenCanceller); ok {
		s.handed.add(task.ID, canceller, login.Password)
	}
	// The agent masks what it finds here.
	w.Config.Secrets = append(w.Config.Secrets, &backend.Secret{Name: netrcPassword, Value: login.Password})
	return nil
}

func stepsWithLogin(config *backend.Config) (steps []*backend.Step) {
	if config == nil {
		return nil
	}
	for _, stage := range config.Stages {
		for _, step := range stage.Steps {
			if step.Environment[netrcMachine] != "" {
				steps = append(steps, step)
			}
		}
	}
	return steps
}

func removeLogin(steps []*backend.Step) {
	for _, step := range steps {
		delete(step.Environment, netrcMachine)
		delete(step.Environment, netrcUsername)
		delete(step.Environment, netrcPassword)
	}
}

func (s *RPC) failWithoutCloneLogin(c context.Context, task *model.Task, cause error) {
	log.Error().Err(cause).Str("workflow_id", task.ID).Int64("repo_id", task.RepoID).Msg("clone login: cannot get one, so the workflow fails")
	s.failBeforeStart(c, task, "the server could not get a token to clone this repo; the server log says why")
}
