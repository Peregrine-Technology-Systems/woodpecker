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

// Package reservedagent says which runs may use an agent that is reserved for
// listed repos ([pts] #463). No agent is reserved unless configured.
package reservedagent

import (
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/workflowtoken"
)

const (
	// EnvAgents lists the `backend` labels of the reserved agents, comma-separated.
	EnvAgents = "WOODPECKER_RESERVED_AGENTS"
	// EnvFile names the file with one rule per line:
	// <label> <repo id> <event> <full ref>.
	EnvFile = "WOODPECKER_RESERVED_AGENTS_FILE"
)

// Rules says who may use the reserved agents. Nil reserves none.
type Rules struct {
	agents []string
	file   string
}

// FromEnv reads which agents are reserved and where the rules are. The rules
// themselves are read at each pickup, so changing them needs no restart.
func FromEnv() *Rules {
	r := &Rules{file: os.Getenv(EnvFile)}
	for _, a := range strings.Split(os.Getenv(EnvAgents), ",") {
		if a = strings.TrimSpace(a); a != "" {
			r.agents = append(r.agents, a)
		}
	}
	return r
}

// Reserved reports whether the agent with this label is reserved.
func (r *Rules) Reserved(agent string) bool {
	return r != nil && slices.Contains(r.agents, agent)
}

// Check returns why the run may not use the agent, or nil if a rule allows it.
// Rules that cannot be read allow nobody. A restart is refused even when its
// repo, event and ref match, because it runs the configuration stored with
// the run it copies, not the one at the ref now; a new run reads that.
func (r *Rules) Check(agent string, p *model.Pipeline) error {
	if p.Parent != 0 {
		return fmt.Errorf("the agent %q does not take a restart; start a new run", agent)
	}
	if len(p.AdditionalVariables) > 0 || len(p.RestartVariables) > 0 {
		return fmt.Errorf("the agent %q does not take a run with added variables", agent)
	}
	raw, err := os.ReadFile(r.file)
	if err != nil {
		return fmt.Errorf("the rules for the agent %q cannot be read: %w", agent, err)
	}
	ref, _ := workflowtoken.RefAndBranch(p)
	want := []string{agent, strconv.FormatInt(p.RepoID, 10), string(p.Event), ref}
	for _, line := range strings.Split(string(raw), "\n") {
		line, _, _ = strings.Cut(line, "#")
		if slices.Equal(strings.Fields(line), want) {
			return nil
		}
	}
	return fmt.Errorf("no rule lets repo %d use the agent %q for the event %q on %q", p.RepoID, agent, p.Event, ref)
}
