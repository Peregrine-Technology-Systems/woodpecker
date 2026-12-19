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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppToken(t *testing.T) {
	rights := map[string]string{"contents": "write", "metadata": "read"}
	reply := strings.Replace(readOnlyToken, `"contents":"read"`, `"contents":"write"`, 1)
	c, asks := cloneServer(t, nil, reply)
	got, err := c.AppToken(t.Context(), "Org", []string{"app"}, rights)
	require.NoError(t, err)
	assert.Equal(t, "ghs_clone", got)
	assert.Equal(t, []tokenAsk{{Repositories: []string{"app"}, Permissions: rights}}, *asks)

	_, err = c.AppToken(t.Context(), "Org", []string{"app"}, map[string]string{"contents": "read", "metadata": "read"})
	assert.ErrorContains(t, err, "wider than asked")
	before := len(*asks)
	_, err = c.AppToken(t.Context(), "Org", nil, rights)
	assert.Error(t, err, "GitHub would take no repos for all repos")
	_, err = c.AppToken(t.Context(), "Org", []string{"app"}, nil)
	assert.Error(t, err, "and no permissions for all permissions")
	assert.Len(t, *asks, before)
	_, err = (&client{}).AppToken(t.Context(), "Org", []string{"app"}, rights)
	assert.ErrorContains(t, err, "no github app")
}

func TestCancelAppToken(t *testing.T) {
	status, seen := http.StatusNoContent, ""
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Method + " " + r.URL.Path + " " + r.Header.Get("Authorization")
		w.WriteHeader(status)
	}))
	defer api.Close()
	pemKey, _ := testRSAKeyPEM(t)
	c := &client{appAuth: newTestAppAuth(t, pemKey, api.URL+"/")}
	require.NoError(t, c.CancelAppToken(t.Context(), "tok"))
	assert.Equal(t, "DELETE /installation/token Bearer tok", seen)
	status = http.StatusUnauthorized
	require.NoError(t, c.CancelAppToken(t.Context(), "tok"), "it had already ended")
	status = http.StatusBadGateway
	err := c.CancelAppToken(t.Context(), "tok")
	assert.ErrorContains(t, err, "502")
	assert.NotContains(t, err.Error(), "tok ")
	api.Close()
	assert.Error(t, c.CancelAppToken(t.Context(), "tok"))
	c.appAuth.api = "::"
	assert.Error(t, c.CancelAppToken(t.Context(), "tok"))
	assert.Error(t, (&client{}).CancelAppToken(t.Context(), "tok"))
}
