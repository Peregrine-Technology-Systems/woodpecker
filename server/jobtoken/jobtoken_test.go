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

package jobtoken

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

const good = `{"_comment": "why", "repos": {
  "org/app": {
    "branches": ["main", "development"],
    "read": ["lib"],
    "jobs": [
      {"workflow": "promote", "permissions": {"contents": "write", "pull_requests": "write"}, "reason": "release"},
      {"workflow": "note", "variables": true, "permissions": {"issues": "write"}, "reason": "writes the report"}
    ]
  },
  "org/plain": {}
}}`

func useList(t *testing.T, content string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "list.json")
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
	t.Setenv(EnvFile, file)
}

func TestLookup(t *testing.T) {
	t.Setenv(EnvFile, "")
	e, err := Lookup("org/app")
	require.NoError(t, err)
	assert.Nil(t, e, "off")
	assert.False(t, Enabled())

	useList(t, good)
	assert.True(t, Enabled())
	e, err = Lookup("Org/App")
	require.NoError(t, err)
	require.NotNil(t, e)
	assert.Equal(t, []string{"lib"}, e.Read)
	e, err = Lookup("org/other")
	require.NoError(t, err)
	assert.Nil(t, e, "not listed")

	require.NoError(t, os.Remove(os.Getenv(EnvFile)))
	_, err = Lookup("org/other")
	assert.ErrorContains(t, err, "cannot be read", "also for a repo that isn't listed")
}

func TestLookup_AMistakeIsAnErrorForEveryRepo(t *testing.T) {
	job := func(j string) string {
		return `{"repos": {"org/app": {"branches": ["main"], "jobs": [` + j + `]}}}`
	}
	for name, list := range map[string]string{
		"not JSON":               `{`,
		"empty":                  ``,
		"no repos":               `{}`,
		"something after it":     good + `{}`,
		"an unknown field":       `{"repos": {"org/app": {"branch": ["main"]}}}`,
		"not a full name":        `{"repos": {"app": {}}}`,
		"no entry":               `{"repos": {"org/app": null}}`,
		"a repo twice":           `{"repos": {"org/app": {}, "Org/app": {}}}`,
		"a path to read":         `{"repos": {"org/app": {"read": ["other/lib"]}}}`,
		"jobs without branches":  `{"repos": {"org/app": {"jobs": [{"workflow": "w", "permissions": {"contents": "write"}, "reason": "r"}]}}}`,
		"an empty branch":        `{"repos": {"org/app": {"branches": [""], "jobs": [{"workflow": "w", "permissions": {"contents": "write"}, "reason": "r"}]}}}`,
		"no workflow":            job(`{"permissions": {"contents": "write"}, "reason": "r"}`),
		"a pattern":              job(`{"workflow": "*", "permissions": {"contents": "write"}, "reason": "r"}`),
		"no reason":              job(`{"workflow": "w", "permissions": {"contents": "write"}}`),
		"no permissions":         job(`{"workflow": "w", "reason": "r"}`),
		"an unknown level":       job(`{"workflow": "w", "permissions": {"contents": "admin"}, "reason": "r"}`),
		"writing check results":  job(`{"workflow": "w", "permissions": {"statuses": "write"}, "reason": "r"}`),
		"writing checks":         job(`{"workflow": "w", "permissions": {"checks": "write"}, "reason": "r"}`),
		"steering GitHub's jobs": job(`{"workflow": "w", "permissions": {"actions": "write"}, "reason": "r"}`),
		"changing settings":      job(`{"workflow": "w", "permissions": {"administration": "write"}, "reason": "r"}`),
		"changing secrets":       job(`{"workflow": "w", "permissions": {"secrets": "write"}, "reason": "r"}`),
		"changing GitHub's jobs": job(`{"workflow": "w", "permissions": {"workflows": "write"}, "reason": "r"}`),
		"another repo":           job(`{"workflow": "w", "repository": "x", "permissions": {"contents": "read"}, "reason": "r"}`),
		"a job twice":            job(`{"workflow": "w", "permissions": {"contents": "write"}, "reason": "r"}, {"workflow": "w", "permissions": {"issues": "write"}, "reason": "r"}`),
	} {
		t.Run(name, func(t *testing.T) {
			useList(t, list)
			e, err := Lookup("org/not-listed")
			assert.ErrorContains(t, err, "not valid")
			assert.Nil(t, e)
		})
	}
}

func plan(t *testing.T, workflow string, change func(*model.Pipeline)) Plan {
	t.Helper()
	useList(t, good)
	e, err := Lookup("org/app")
	require.NoError(t, err)
	p := &model.Pipeline{Event: model.EventPush, Branch: "development", Ref: "refs/heads/development"}
	if change != nil {
		change(p)
	}
	return e.For(&model.Repo{Name: "app", Branch: "main"}, p, workflow)
}

var (
	reads = Token{Variable: "CI_GITHUB_TOKEN", Repos: []string{"app"}, Permissions: map[string]string{"contents": "read", "issues": "read", "metadata": "read", "pull_requests": "read", "statuses": "read"}}
	deps  = Token{Variable: "CI_GITHUB_TOKEN_DEPS", Repos: []string{"lib"}, Permissions: map[string]string{"contents": "read", "metadata": "read"}}
)

func TestFor_ReadingUnlessEverythingFits(t *testing.T) {
	onlyReading := Plan{Tokens: []Token{reads, deps}}
	assert.Equal(t, onlyReading, plan(t, "ci", nil), "a workflow that isn't listed")
	assert.Equal(t, onlyReading, plan(t, "Promote", nil), "the name is exact")
	for name, change := range map[string]func(*model.Pipeline){
		"another branch":                  func(p *model.Pipeline) { p.Branch, p.Ref = "feat/x", "refs/heads/feat/x" },
		"a branch that isn't listed":      func(p *model.Pipeline) { p.Branch, p.Ref = "staging", "refs/heads/staging" },
		"a ref that isn't the branch":     func(p *model.Pipeline) { p.Ref = "refs/heads/feat/x" },
		"a tag named like it":             func(p *model.Pipeline) { p.Ref = "refs/tags/development" },
		"a pull request to it":            func(p *model.Pipeline) { p.Event, p.Ref = model.EventPull, "refs/pull/1/head" },
		"a pull request with its ref":     func(p *model.Pipeline) { p.Event = model.EventPull },
		"a closed pull request":           func(p *model.Pipeline) { p.Event = model.EventPullClosed },
		"by hand, not the default branch": func(p *model.Pipeline) { p.Event, p.Ref = model.EventManual, "development" },
		"no branch at all":                func(p *model.Pipeline) { p.Branch, p.Ref = "", "refs/heads/" },
		"an unknown event":                func(p *model.Pipeline) { p.Event = "other" },
	} {
		assert.Equal(t, onlyReading, plan(t, "promote", change), name)
	}
}

func TestFor_AForkGetsNothing(t *testing.T) {
	for _, event := range []model.WebhookEvent{model.EventPull, model.EventPush, model.EventTag} {
		assert.Empty(t, plan(t, "promote", func(p *model.Pipeline) { p.Event, p.FromFork = event, true }))
	}
}

func TestFor_AListedWorkflowGetsMoreAndMustBeProved(t *testing.T) {
	writes := reads
	writes.Permissions = map[string]string{"contents": "write", "issues": "read", "metadata": "read", "pull_requests": "write", "statuses": "read"}
	for name, tt := range map[string]struct {
		change func(*model.Pipeline)
		on     string
	}{
		"a push":                      {nil, "development"},
		"a schedule":                  {func(p *model.Pipeline) { p.Event = model.EventCron }, "development"},
		"by hand, the default branch": {func(p *model.Pipeline) { p.Event, p.Branch, p.Ref = model.EventManual, "main", "main" }, "main"},
		"a tag":                       {func(p *model.Pipeline) { p.Event, p.Branch, p.Ref = model.EventTag, "", "refs/tags/v1" }, "main"},
		"a deployment":                {func(p *model.Pipeline) { p.Event, p.Branch, p.Ref = model.EventDeploy, "v1", "v1" }, "main"},
	} {
		assert.Equal(t, Plan{ProveOn: tt.on, Tokens: []Token{writes, deps}}, plan(t, "promote", tt.change), name)
	}
}

func TestFor_ATagNeedsMainOnTheList(t *testing.T) {
	e := &Entry{Branches: []string{"development"}, Jobs: []Job{{Workflow: "w", Permissions: map[string]string{"contents": "write"}}}}
	assert.Empty(t, e.For(&model.Repo{Name: "app"}, &model.Pipeline{Event: model.EventTag}, "w").ProveOn)
}

func TestCheckFile(t *testing.T) {
	useList(t, good)
	file := os.Getenv(EnvFile)
	t.Setenv(EnvFile, "")
	n, err := CheckFile(file)
	require.NoError(t, err)
	assert.Equal(t, 2, n)

	useList(t, `{"repos": {"org/app": {"typo": 1}}}`)
	_, err = CheckFile(os.Getenv(EnvFile))
	assert.ErrorContains(t, err, "not valid")
	_, err = CheckFile("")
	assert.Error(t, err)
}

func TestFor_VariablesGivenToTheRun(t *testing.T) {
	onlyReading := Plan{Tokens: []Token{reads, deps}}
	for name, change := range map[string]func(*model.Pipeline){
		"by hand or by a schedule": func(p *model.Pipeline) { p.AdditionalVariables = map[string]string{"VERSION": "1"} },
		"by an earlier restart":    func(p *model.Pipeline) { p.RestartVariables = []string{"VERSION"} },
	} {
		assert.Equal(t, onlyReading, plan(t, "promote", change), name)
		assert.Equal(t, "development", plan(t, "note", change).ProveOn, "%s, and the list allows them", name)
	}
}
