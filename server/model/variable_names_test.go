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

package model

import (
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCheckVariableNames_Refused(t *testing.T) {
	for _, name := range []string{
		"BASH_ENV", "ENV", "PATH", "SHELLOPTS", "BASHOPTS", "PS4",
		"LD_PRELOAD", "LD_LIBRARY_PATH", "DYLD_INSERT_LIBRARIES",
		"GIT_SSH_COMMAND", "GIT_", "PYTHONPATH", "PYTHONSTARTUP",
		"NODE_OPTIONS", "NODE_PATH", "RUBYOPT", "RUBYLIB", "PERL5OPT", "PERL5LIB", "PERL5DB",
		"CI_REPO", "CI_COMMIT_BRANCH", "CI_ANYTHING",
		// Not plain names. An environment entry is name=value, so the first
		// of these would set another variable.
		"A=B", "", "1A", "A B", "A-B", "A,B", "A\n", "A\x00", "BASH_FUNC_x%%", "É",
	} {
		t.Run(name, func(t *testing.T) {
			err := CheckVariableNames(map[string]string{"DEPLOY_TAG": "v1", name: "the-value"})
			assert.ErrorIs(t, err, ErrVariableName)
			assert.ErrorContains(t, err, strconv.Quote(name))
			assert.NotContains(t, err.Error(), "the-value", "a value may be a secret")
			assert.NotContains(t, err.Error(), "DEPLOY_TAG", "only the refused one is named")
		})
	}
}

func TestCheckVariableNames_Allowed(t *testing.T) {
	assert.NoError(t, CheckVariableNames(nil))
	for _, name := range []string{
		"DEPLOY_TAG", "RELEASE_NOW", "ROLL_MODE", "PTS_BUILD_TARGET", "deploy_task", "_x", "A1",
		// Near misses of the refused names.
		"ENVIRONMENT", "MY_PATH", "PATHS", "BASH_ENV_FILE", "CI", "CIRCLE", "GITHUB_REF", "GIT", "LDAP_HOST", "PYTHO", "NODE_OPTIONS_X",
	} {
		assert.NoError(t, CheckVariableNames(map[string]string{name: "1"}), name)
	}
}

func TestCheckVariableNames_NamesEveryRefusedOneInOrder(t *testing.T) {
	err := CheckVariableNames(map[string]string{"PATH": "", "BASH_ENV": "", "OK": "", "CI_X": ""})
	assert.ErrorContains(t, err, `"BASH_ENV", "CI_X", "PATH"`)
}

func TestCronValidate_RefusesAVariableName(t *testing.T) {
	c := &Cron{Name: "n", Schedule: "@daily", Variables: map[string]string{"PATH": "x"}}
	assert.ErrorIs(t, c.Validate(), ErrVariableName)
	c.Variables = map[string]string{"DEPLOY_TAG": "x"}
	assert.NoError(t, c.Validate())
}

func TestCronValidate_NameAndSchedule(t *testing.T) {
	assert.Equal(t, "crons", Cron{}.TableName())
	for want, c := range map[string]Cron{
		"name is required":     {Schedule: "@daily"},
		"schedule is required": {Name: "n"},
		"can't parse schedule": {Name: "n", Schedule: "nonsense"},
	} {
		assert.ErrorContains(t, c.Validate(), want)
	}
}
