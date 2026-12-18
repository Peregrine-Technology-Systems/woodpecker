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
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// #447: the server proves a "satisfied" claim by the commits' git trees, read
// from GitHub's git-commit endpoint.
func TestCommitTree(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v3/repos/octocat/Hello-World/git/commits/c-ok":
			fmt.Fprint(w, `{"sha":"c-ok","tree":{"sha":"T-abc"}}`)
		case "/api/v3/repos/octocat/Hello-World/git/commits/c-notree":
			fmt.Fprint(w, `{"sha":"c-notree"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	c, err := New(1, Opts{URL: ts.URL, SkipVerify: true})
	require.NoError(t, err)

	resolver, ok := c.(interface {
		CommitTree(ctx context.Context, u *model.User, r *model.Repo, sha string) (string, error)
	})
	require.True(t, ok, "the GitHub forge resolves trees")

	tree, err := resolver.CommitTree(t.Context(), fakeUser, fakeRepo, "c-ok")
	require.NoError(t, err)
	assert.Equal(t, "T-abc", tree)

	_, err = resolver.CommitTree(t.Context(), fakeUser, fakeRepo, "c-missing")
	assert.Error(t, err, "an unknown commit is an error, never an empty tree")

	_, err = resolver.CommitTree(t.Context(), fakeUser, fakeRepo, "c-notree")
	assert.Error(t, err, "a commit with no tree is an error")
}

// With App auth configured but failing, the tree is unreadable, and the
// caller is told so rather than handed an empty tree.
func TestCommitTree_AppAuthFailureIsAnError(t *testing.T) {
	pemKey, _ := testRSAKeyPEM(t)
	api := newAppAPI(t, nil) // every installation lookup 404s
	c := &client{API: defaultAPI, url: defaultURL, appAuth: newTestAppAuth(t, pemKey, api.apiBase())}

	tree, err := c.CommitTree(t.Context(), fakeUser, fakeRepo, "c-ok")
	require.Error(t, err)
	assert.Empty(t, tree)
}
