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
	"maps"
	"slices"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// DepsVariable is what a step finds the token for the other repos it may read
// under. One token has one set of rights, so they can't share the main one.
const DepsVariable = Variable + "_DEPS"

// mainBranch is the one a tag's or a deployment's commit must be on.
const mainBranch = "main"

// Token is one token a workflow gets.
type Token struct {
	Variable    string
	Repos       []string
	Permissions map[string]string
}

// Plan is what a workflow gets. If ProveOn is set, the plan holds only once
// the run's commit and its workflow file are shown to be on that branch.
type Plan struct {
	Tokens  []Token
	ProveOn string
}

func readOnly() map[string]string {
	return map[string]string{"contents": "read", "issues": "read", "metadata": "read", "pull_requests": "read", "statuses": "read"}
}

// For decides by the server's record of the run, never by anything the run
// brought along. A fork's pull request gets nothing.
func (e *Entry) For(repo *model.Repo, p *model.Pipeline, workflow string) Plan {
	if p.FromFork {
		return Plan{}
	}
	own := Token{Variable: Variable, Repos: []string{repo.Name}, Permissions: readOnly()}
	plan := Plan{}
	branch := e.countsOn(repo, p)
	given := len(p.AdditionalVariables) > 0 || len(p.RestartVariables) > 0
	for _, j := range e.Jobs {
		if j.Workflow == workflow && branch != "" && (j.Variables || !given) {
			plan.ProveOn = branch
			maps.Copy(own.Permissions, j.Permissions)
		}
	}
	plan.Tokens = append(plan.Tokens, own)
	if len(e.Read) > 0 {
		plan.Tokens = append(plan.Tokens, Token{Variable: DepsVariable, Repos: e.Read, Permissions: map[string]string{"contents": "read", "metadata": "read"}})
	}
	return plan
}

// countsOn returns the listed branch the run is on, or "".
func (e *Entry) countsOn(repo *model.Repo, p *model.Pipeline) string {
	branch := ""
	switch p.Event {
	case model.EventPush, model.EventCron:
		if p.Ref == "refs/heads/"+p.Branch {
			branch = p.Branch
		}
	case model.EventManual:
		if p.Branch == repo.Branch {
			branch = p.Branch
		}
	case model.EventTag, model.EventRelease, model.EventDeploy:
		branch = mainBranch
	}
	if branch == "" || !slices.Contains(e.Branches, branch) {
		return ""
	}
	return branch
}
