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
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

func TestClaims_OfAPush(t *testing.T) {
	now := time.Unix(1000, 0)
	got, err := claims(pushRun(), "store", now, now.Add(time.Minute))
	require.NoError(t, err)
	assert.NotEmpty(t, got["jti"])
	delete(got, "jti")
	assert.Equal(t, map[string]any{
		"iss": "https://ci.example.com", "sub": "repo:42", "aud": "store",
		"iat": int64(1000), "nbf": int64(1000), "exp": int64(1060),
		"repo_id": "42", "repo": "org/app",
		"event": "push", "ref": "refs/heads/main", "branch": "main", "commit": "abc",
		"from_fork": "false", "caller_variables": "none",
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
			got, err := claims(r, "a", time.Now(), time.Now())
			require.NoError(t, err)
			assert.Equal(t, tc.wantRef, got["ref"])
			assert.Equal(t, tc.wantBranch, got["branch"])
		})
	}
}

func TestClaims_ForkAndEmptyValues(t *testing.T) {
	r := pushRun()
	r.Pipeline.FromFork = true
	r.Pipeline.Commit = ""
	got, err := claims(r, "a", time.Now(), time.Now())
	require.NoError(t, err)
	assert.Equal(t, "true", got["from_fork"])
	assert.NotContains(t, got, "commit", "a claim with no value is left out")
}

func variablesClaim(t *testing.T, given map[string]string, restart ...string) (any, error) {
	t.Helper()
	r := pushRun()
	r.Pipeline.AdditionalVariables, r.Pipeline.RestartVariables = given, restart
	got, err := claims(r, "a", time.Now(), time.Now())
	if err != nil {
		return nil, err
	}
	for _, value := range got {
		assert.NotContains(t, fmt.Sprint(value), "the-value", "no value is ever in the token")
	}
	return got["caller_variables"], nil
}

// A rule accepts an exact set of names, so each set has one text and no two
// sets share one.
func TestClaims_CallerVariablesAreTheSortedNames(t *testing.T) {
	const v = "the-value"
	for want, got := range map[string]func() (any, error){
		"none":  func() (any, error) { return variablesClaim(t, nil) },
		"A":     func() (any, error) { return variablesClaim(t, map[string]string{"A": v}) },
		"A,B,C": func() (any, error) { return variablesClaim(t, map[string]string{"C": v, "A": v}, "B", "A") },
		"B":     func() (any, error) { return variablesClaim(t, nil, "B") },
		"AB":    func() (any, error) { return variablesClaim(t, map[string]string{"AB": v}) },
		"A,B":   func() (any, error) { return variablesClaim(t, map[string]string{"A": v, "B": v}) },
		"NONE":  func() (any, error) { return variablesClaim(t, map[string]string{"NONE": v}) },
	} {
		for range 20 { // map order differs between runs
			text, err := got()
			require.NoError(t, err)
			assert.Equal(t, want, text)
		}
	}
}

func TestClaims_AnAmbiguousVariableNameIsAnError(t *testing.T) {
	for _, name := range []string{"none", "A,B", "", "BASH_ENV"} {
		_, err := variablesClaim(t, map[string]string{name: "the-value"})
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), "the-value")
		_, err = variablesClaim(t, nil, name)
		assert.Error(t, err, name)
	}
}

func TestClaims_CommitOnMainIsTrueOrAbsent(t *testing.T) {
	r := pushRun()
	got, err := claims(r, "a", time.Now(), time.Now())
	require.NoError(t, err)
	assert.NotContains(t, got, "commit_on_main")
	for _, answer := range []CommitOnMain{NotOnMain, OnMainUnknown} {
		r.CommitOnMain = answer
		got, err = claims(r, "a", time.Now(), time.Now())
		require.NoError(t, err)
		assert.NotContains(t, got, "commit_on_main", "never false: a rule that needs it refuses")
	}
	r.CommitOnMain = OnMain
	got, err = claims(r, "a", time.Now(), time.Now())
	require.NoError(t, err)
	assert.Equal(t, "true", got["commit_on_main"])
}
