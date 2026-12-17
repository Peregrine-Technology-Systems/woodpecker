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

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

var refusedVariable = map[string]string{"DEPLOY_TAG": "v1", "BASH_ENV": "the-value"}

// #458: a scheduled run has nobody waiting for an answer, so the refusal is
// recorded on a run that people can see, and nothing is queued.
func TestCreate_ScheduledRunWithARefusedVariableIsAVisibleError(t *testing.T) {
	env := newCreateEnv(t, map[string]string{}, func(int64) map[string]int64 { return nil })
	pl := &model.Pipeline{Event: model.EventCron, Branch: "main", Ref: "refs/heads/main", Commit: "c-new", AdditionalVariables: refusedVariable}
	got, err := Create(context.Background(), env.s, env.repo, pl)
	require.NoError(t, err)

	stored, err := env.s.GetPipeline(got.ID)
	require.NoError(t, err)
	assert.Equal(t, model.StatusError, stored.Status)
	require.Len(t, stored.Errors, 1)
	assert.Contains(t, stored.Errors[0].Message, `"BASH_ENV"`)
	assert.NotContains(t, stored.Errors[0].Message, "the-value")
	assert.Empty(t, env.q.Info(context.Background()).Pending)
}

func TestRestart_RefusesAVariableAndStartsNothing(t *testing.T) {
	for name, tc := range map[string]struct{ given, recorded map[string]string }{
		"given to the restart":          {given: refusedVariable},
		"recorded on the run before it": {recorded: refusedVariable},
	} {
		t.Run(name, func(t *testing.T) {
			startable(t, nil)
			s := realRestartStore(t)
			user, repo, old := seedCancelled(t, s, restartYAML)
			old.AdditionalVariables = tc.recorded

			_, err := Restart(context.Background(), s, old, user, repo, tc.given)
			require.ErrorIs(t, err, &ErrBadRequest{}, "the caller gets a 400")
			assert.ErrorContains(t, err, `"BASH_ENV"`)
			_, err = s.GetPipelineNumber(repo, old.Number+1)
			assert.Error(t, err, "no run was created")
		})
	}
}

func TestRestart_OrdinaryVariablesStillRun(t *testing.T) {
	startable(t, nil)
	s := realRestartStore(t)
	user, repo, old := seedCancelled(t, s, restartYAML)
	old.AdditionalVariables = map[string]string{"DEPLOY_TAG": "v1"}
	got, err := Restart(context.Background(), s, old, user, repo, map[string]string{"RELEASE_NOW": "1", "deploy_task": "x"})
	require.NoError(t, err)
	assert.NotEqual(t, model.StatusError, got.Status)
}
