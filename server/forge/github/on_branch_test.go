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

package github

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// #460: whether a commit is on a branch, from GitHub's compare endpoint. Seen
// from the branch, a commit on it is "identical" (its head) or "behind".
func TestCommitOnBranch(t *testing.T) {
	asked := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked++
		const prefix = "/api/v3/repos/octocat/Hello-World/compare/refs%2Fheads%2Fmain..."
		for _, status := range []string{"identical", "behind", "ahead", "diverged", ""} {
			if r.URL.EscapedPath() == prefix+"c-"+status {
				fmt.Fprintf(w, `{"status":%q}`, status)
				return
			}
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()
	c, err := New(1, Opts{URL: ts.URL, SkipVerify: true})
	require.NoError(t, err)
	gh, ok := c.(*client)
	require.True(t, ok)

	for sha, want := range map[string]bool{"c-identical": true, "c-behind": true, "c-ahead": false, "c-diverged": false} {
		on, err := gh.CommitOnBranch(t.Context(), fakeUser, fakeRepo, sha, "main")
		require.NoError(t, err, sha)
		assert.Equal(t, want, on, sha)
	}
	for _, tc := range []struct{ sha, branch string }{
		{"c-missing", "main"},
		{"c-behind", "no-such-branch"},
		{"c-", "main"}, // an answer with no status
	} {
		on, err := gh.CommitOnBranch(t.Context(), fakeUser, fakeRepo, tc.sha, tc.branch)
		assert.Error(t, err, "%v", tc)
		assert.False(t, on)
	}

	asked = 0
	on, err := gh.CommitOnBranch(t.Context(), fakeUser, fakeRepo, "", "main")
	assert.Error(t, err, "no commit is not the branch's head")
	assert.False(t, on)
	assert.Zero(t, asked)
}

func TestCommitOnBranch_AppAuthFailureIsAnError(t *testing.T) {
	pemKey, _ := testRSAKeyPEM(t)
	api := newAppAPI(t, nil) // every installation lookup 404s
	c := &client{API: defaultAPI, url: defaultURL, appAuth: newTestAppAuth(t, pemKey, api.apiBase())}
	on, err := c.CommitOnBranch(t.Context(), fakeUser, fakeRepo, "c-ok", "main")
	require.Error(t, err)
	assert.False(t, on)
}
