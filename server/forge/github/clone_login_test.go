// Copyright 2026 Woodpecker Authors
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

type tokenAsk struct {
	Repositories []string          `json:"repositories"`
	Permissions  map[string]string `json:"permissions"`
}

const readOnlyToken = `{"token":"ghs_clone","expires_at":"2100-01-01T00:00:00Z","repository_selection":"selected","permissions":{"contents":"read","metadata":"read"}}`

// cloneServer answers the App API with the given replies, one per token
// request and the last one from then on, and records what was asked.
func cloneServer(t *testing.T, also map[string][]string, replies ...string) (*client, *[]tokenAsk) {
	t.Helper()
	asks := &[]tokenAsk{}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/installation") {
			fmt.Fprint(w, `{"id":7}`)
			return
		}
		var ask tokenAsk
		assert.NoError(t, json.NewDecoder(r.Body).Decode(&ask))
		*asks = append(*asks, ask)
		reply := replies[min(len(*asks), len(replies))-1]
		if !strings.HasPrefix(reply, "{") {
			var code int
			_, _ = fmt.Sscan(reply, &code)
			w.WriteHeader(code)
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, reply)
	}))
	t.Cleanup(api.Close)
	prev := cloneTokenRetryDelay
	cloneTokenRetryDelay = time.Millisecond
	t.Cleanup(func() { cloneTokenRetryDelay = prev })
	pemKey, _ := testRSAKeyPEM(t)
	return &client{appAuth: newTestAppAuth(t, pemKey, api.URL+"/"), cloneAlso: also}, asks
}

func cloneRepo() *model.Repo {
	return &model.Repo{Owner: "Org", Name: "app", FullName: "Org/app", Clone: "https://github.com/Org/app.git"}
}

func TestCloneLogin_AsksForReadingThisRepoOnly(t *testing.T) {
	c, asks := cloneServer(t, nil, readOnlyToken)
	got, err := c.CloneLogin(t.Context(), cloneRepo())
	require.NoError(t, err)
	assert.Equal(t, &model.Netrc{Machine: "github.com", Login: "x-access-token", Password: "ghs_clone", Type: model.ForgeTypeGithub}, got)
	assert.Equal(t, []tokenAsk{{
		Repositories: []string{"app"},
		Permissions:  map[string]string{"contents": "read", "metadata": "read"},
	}}, *asks)
}

func TestCloneLogin_IsNeverShared(t *testing.T) {
	c, asks := cloneServer(t, nil, readOnlyToken)
	for range 2 {
		_, err := c.CloneLogin(t.Context(), cloneRepo())
		require.NoError(t, err)
	}
	assert.Len(t, *asks, 2, "each workflow gets a token of its own")
	assert.Empty(t, c.appAuth.tokens, "and the server never uses one for itself")
}

func TestCloneLogin_ListedRepoMayAlsoBeRead(t *testing.T) {
	also, err := ParseCloneAlso(" org/app:lib , org/app:docs, org/other:secret ")
	require.NoError(t, err)
	c, asks := cloneServer(t, also, readOnlyToken)
	_, err = c.CloneLogin(t.Context(), cloneRepo())
	require.NoError(t, err)
	assert.Equal(t, []string{"app", "lib", "docs"}, (*asks)[0].Repositories)
}

func TestCloneLogin_RefusesATokenThatCanDoMore(t *testing.T) {
	for name, reply := range map[string]string{
		"it can push":        strings.Replace(readOnlyToken, `"contents":"read"`, `"contents":"write"`, 1),
		"it can do more":     strings.Replace(readOnlyToken, `"metadata":"read"`, `"metadata":"read","issues":"read"`, 1),
		"it covers all":      strings.Replace(readOnlyToken, "selected", "all", 1),
		"it does not say":    `{"token":"ghs_clone","expires_at":"2100-01-01T00:00:00Z"}`,
		"there is no token":  strings.Replace(readOnlyToken, "ghs_clone", "", 1),
		"it is not readable": `{`,
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := cloneServer(t, nil, reply)
			got, err := c.CloneLogin(t.Context(), cloneRepo())
			require.Error(t, err)
			assert.Nil(t, got)
			assert.NotContains(t, err.Error(), "ghs_clone")
		})
	}
}

func TestCloneLogin_RetriesOnlyWhatMayPass(t *testing.T) {
	for _, tt := range []struct {
		name    string
		replies []string
		asked   int
		ok      bool
	}{
		{"a short fault", []string{"502", "500", readOnlyToken}, 3, true},
		{"a lasting fault", []string{"502"}, 3, false},
		{"a refusal", []string{"422", readOnlyToken}, 1, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, asks := cloneServer(t, nil, tt.replies...)
			got, err := c.CloneLogin(t.Context(), cloneRepo())
			assert.Equal(t, tt.ok, err == nil)
			assert.Equal(t, tt.ok, got != nil)
			assert.Len(t, *asks, tt.asked)
		})
	}
}

func TestCloneLogin_Faults(t *testing.T) {
	c, _ := cloneServer(t, nil, readOnlyToken)
	_, err := c.CloneLogin(t.Context(), &model.Repo{Owner: "Org", Name: "app", Clone: "::"})
	assert.Error(t, err, "no host to log in to")

	pemKey, _ := testRSAKeyPEM(t)
	missing := newAppAPI(t, map[string]int64{})
	c = &client{appAuth: newTestAppAuth(t, pemKey, missing.apiBase())}
	_, err = c.CloneLogin(t.Context(), cloneRepo())
	assert.ErrorContains(t, err, "404", "the App is not installed there")

	missing.Close()
	_, err = c.CloneLogin(t.Context(), cloneRepo())
	assert.Error(t, err, "GitHub cannot be reached")
}

func TestCloneLogin_StopsWaitingWhenTheAgentIsGone(t *testing.T) {
	c, asks := cloneServer(t, nil, "502")
	cloneTokenRetryDelay = time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	_, err := c.CloneLogin(ctx, cloneRepo())
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Len(t, *asks, 1)
}

func TestNetrc_WithAnAppTheUsersLoginStaysHere(t *testing.T) {
	c, _ := cloneServer(t, nil, readOnlyToken)
	u := &model.User{AccessToken: "users-token"}
	got, err := c.Netrc(u, cloneRepo())
	require.NoError(t, err)
	assert.Equal(t, &model.Netrc{Machine: "github.com", Type: model.ForgeTypeGithub}, got)

	got, err = (&client{}).Netrc(u, cloneRepo())
	require.NoError(t, err)
	assert.Equal(t, "users-token", got.Login, "without an App nothing changes")
	got, err = (&client{}).CloneLogin(t.Context(), cloneRepo())
	require.NoError(t, err)
	assert.Nil(t, got)
}

func TestParseCloneAlso(t *testing.T) {
	got, err := ParseCloneAlso("")
	require.NoError(t, err)
	assert.Empty(t, got)
	for _, bad := range []string{"org/app", "app:lib", "org/app:", "org/app:other/lib", ":lib", "org/app:a:b", "/app:lib", "org/:lib"} {
		_, err := ParseCloneAlso(bad)
		assert.Error(t, err, bad)
	}
}
