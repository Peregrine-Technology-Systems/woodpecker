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
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentJSON_ASystemAgentHasAnEmptyToken(t *testing.T) {
	agent := &Agent{ID: 7, Name: "host", OwnerID: IDNotSet, OrgID: IDNotSet, Token: "made-up", Capacity: 2, NoSchedule: true}

	for name, v := range map[string]any{"pointer": agent, "value": *agent, "list": []*Agent{agent}} {
		t.Run(name, func(t *testing.T) {
			out, err := json.Marshal(v)
			require.NoError(t, err)
			assert.NotContains(t, string(out), "made-up")
			assert.Contains(t, string(out), `"token":""`, "the field stays, so clients keep parsing")
		})
	}
	assert.Equal(t, "made-up", agent.Token, "the agent itself is unchanged")
}

func TestAgentJSON_EveryOtherFieldIsKept(t *testing.T) {
	agent := Agent{
		ID: 7, Created: 1, Updated: 2, Name: "host", OwnerID: IDNotSet, LastContact: 3, LastWork: 4, Platform: "linux/amd64",
		Backend: "local", Capacity: 2, Version: "v1", NoSchedule: true, CustomLabels: map[string]string{"a": "b"}, OrgID: IDNotSet,
	}
	out, err := json.Marshal(agent)
	require.NoError(t, err)

	var back Agent
	require.NoError(t, json.Unmarshal(out, &back))
	assert.Equal(t, agent, back)
}

// An agent with a token of its own: its creator reads the token here.
func TestAgentJSON_AnOwnedAgentShowsItsToken(t *testing.T) {
	out, err := json.Marshal(&Agent{ID: 8, OwnerID: 1, Token: "its-own"})
	require.NoError(t, err)
	assert.Contains(t, string(out), `"token":"its-own"`)
}
