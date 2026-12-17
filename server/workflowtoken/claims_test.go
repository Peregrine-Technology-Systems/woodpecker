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

package workflowtoken

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

func TestClaims_OfAPush(t *testing.T) {
	now := time.Unix(1000, 0)
	got := claims(pushRun(), "store", now, now.Add(time.Minute))
	assert.NotEmpty(t, got["jti"])
	delete(got, "jti")
	assert.Equal(t, map[string]any{
		"iss": "https://ci.example.com", "sub": "repo:42", "aud": "store",
		"iat": int64(1000), "nbf": int64(1000), "exp": int64(1060),
		"repo_id": "42", "repo": "org/app",
		"event": "push", "ref": "refs/heads/main", "branch": "main", "commit": "abc",
		"from_fork": "false", "caller_variables": "false",
		"pipeline": "7", "workflow_id": "99", "workflow": "deploy",
	}, map[string]any(got))
}

// The ref and branch are sent only where the server knows them to be true.
func TestClaims_RefAndBranchByEvent(t *testing.T) {
	for _, tc := range []struct {
		name                string
		event               model.WebhookEvent
		ref, branch         string
		wantRef, wantBranch any
	}{
		{"push", model.EventPush, "refs/heads/x", "x", "refs/heads/x", "x"},
		{"cron", model.EventCron, "refs/heads/main", "main", "refs/heads/main", "main"},
		{"manual has a bare ref", model.EventManual, "main", "main", "refs/heads/main", "main"},
		{"manual on a branch named like a ref", model.EventManual, "refs/heads/main", "refs/heads/main", "refs/heads/refs/heads/main", "refs/heads/main"},
		{"manual without a branch", model.EventManual, "", "", nil, nil},
		{"pull request names its target", model.EventPull, "refs/pull/3/merge", "main", "refs/pull/3/merge", "main"},
		{"pull request closed", model.EventPullClosed, "refs/pull/3/head", "main", "refs/pull/3/head", "main"},
		{"pull request metadata", model.EventPullMetadata, "refs/pull/3/head", "main", "refs/pull/3/head", "main"},
		{"tag", model.EventTag, "refs/tags/v1", "main", "refs/tags/v1", nil},
		{"release", model.EventRelease, "refs/tags/v1", "main", "refs/tags/v1", nil},
		{"deployment", model.EventDeploy, "refs/heads/main", "main", nil, nil},
		{"a ref that is not full", model.EventPush, "main", "main", nil, "main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := pushRun()
			r.Pipeline.Event, r.Pipeline.Ref, r.Pipeline.Branch = tc.event, tc.ref, tc.branch
			got := claims(r, "a", time.Now(), time.Now())
			assert.Equal(t, tc.wantRef, got["ref"])
			assert.Equal(t, tc.wantBranch, got["branch"])
		})
	}
}

func TestClaims_ForkVariablesAndEmptyValues(t *testing.T) {
	r := pushRun()
	r.Pipeline.FromFork = true
	r.Pipeline.Commit = ""
	r.Pipeline.AdditionalVariables = map[string]string{"A": "1"}
	got := claims(r, "a", time.Now(), time.Now())
	assert.Equal(t, "true", got["from_fork"])
	assert.Equal(t, "true", got["caller_variables"])
	assert.NotContains(t, got, "commit", "a claim with no value is left out")

	r = pushRun()
	r.Pipeline.RestartVariables = true
	assert.Equal(t, "true", claims(r, "a", time.Now(), time.Now())["caller_variables"])
}
