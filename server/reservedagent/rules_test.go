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

package reservedagent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

func fromFile(t *testing.T, content string) *Rules {
	t.Helper()
	file := filepath.Join(t.TempDir(), "rules")
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
	t.Setenv(EnvAgents, " builder, other ,")
	t.Setenv(EnvFile, file)
	return FromEnv()
}

func push() *model.Pipeline {
	return &model.Pipeline{RepoID: 9, Event: model.EventPush, Branch: "main", Ref: "refs/heads/main"}
}

func TestReserved(t *testing.T) {
	r := fromFile(t, "")
	assert.True(t, r.Reserved("builder"))
	assert.True(t, r.Reserved("other"))
	assert.False(t, r.Reserved("docker"))
	assert.False(t, r.Reserved(""), "an agent without the label")
	t.Setenv(EnvAgents, "")
	assert.False(t, FromEnv().Reserved(""))
	assert.False(t, (*Rules)(nil).Reserved("builder"), "off")
}

func TestCheck(t *testing.T) {
	r := fromFile(t, `
# who may use the builder
builder 9 push refs/heads/main   # config
builder 13 manual refs/heads/main
builder nine push refs/heads/x
builder 9 push
other 7 push refs/heads/main
`)
	assert.NoError(t, r.Check("builder", push()))
	assert.NoError(t, r.Check("builder", &model.Pipeline{RepoID: 13, Event: model.EventManual, Branch: "main", Ref: "main"}))
	for name, change := range map[string]func(p *model.Pipeline){
		"another repo":                func(p *model.Pipeline) { p.RepoID = 7 },
		"another listed repo's event": func(p *model.Pipeline) { p.RepoID = 13 },
		"another event":               func(p *model.Pipeline) { p.Event = model.EventPull },
		"another ref":                 func(p *model.Pipeline) { p.Ref = "refs/heads/x" },
		"a tag named like the branch": func(p *model.Pipeline) { p.Ref = "refs/tags/main" },
		"no ref":                      func(p *model.Pipeline) { p.Ref = "" },
		"an added variable":           func(p *model.Pipeline) { p.AdditionalVariables = map[string]string{"X": "1"} },
		"a variable from a restart":   func(p *model.Pipeline) { p.RestartVariables = []string{"X"} },
		"a malformed rule's ref":      func(p *model.Pipeline) { p.Ref = "refs/heads/x" },
	} {
		p := push()
		change(p)
		assert.Error(t, r.Check("builder", p), name)
	}
	assert.Error(t, r.Check("other", push()), "a rule is for one agent")
}

func TestCheck_WithoutAReadableFileNobodyMay(t *testing.T) {
	r := fromFile(t, "builder 9 push refs/heads/main")
	require.NoError(t, r.Check("builder", push()))
	require.NoError(t, os.Remove(r.file))
	assert.Error(t, r.Check("builder", push()), "read at each pickup")
	t.Setenv(EnvFile, "")
	assert.Error(t, FromEnv().Check("builder", push()))
}

func TestCheck_ARestartIsRefusedEvenWhenItsRunMatches(t *testing.T) {
	r := fromFile(t, "builder 9 push refs/heads/main")
	require.NoError(t, r.Check("builder", push()), "a new run with the same repo, event and ref")

	restart := push()
	restart.Parent = 41
	err := r.Check("builder", restart)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `the agent "builder" does not take a restart; start a new run`)
}
