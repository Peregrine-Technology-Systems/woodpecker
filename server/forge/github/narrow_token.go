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
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"time"
)

const appTokenAttempts = 3

var appTokenRetryDelay = time.Second

// narrowToken asks for a token for the given repos of one owner with exactly
// the given permissions.
func (a *appAuth) narrowToken(ctx context.Context, owner string, repos []string, permissions map[string]string) (string, error) {
	if len(repos) == 0 || len(permissions) == 0 {
		return "", errors.New("github app token without repos or permissions would not be narrow")
	}
	a.mu.Lock()
	id, err := a.resolveInstallationIDLocked(ctx, owner, repos[0])
	a.mu.Unlock()
	if err != nil {
		return "", err
	}
	ask, err := json.Marshal(map[string]any{"repositories": repos, "permissions": permissions})
	if err != nil {
		return "", err
	}
	url := fmt.Sprintf("%sapp/installations/%d/access_tokens", a.api, id)
	for attempt := 1; ; attempt++ {
		body, status, err := a.appJWTRequest(ctx, http.MethodPost, url, bytes.NewReader(ask))
		if err == nil && status == http.StatusCreated {
			return narrowTokenFrom(body, permissions)
		}
		if err == nil {
			err = fmt.Errorf("github app token request for %v returned %d", repos, status)
		}
		// GitHub refusing is an answer; not answering may pass.
		refused := status != 0 && status < http.StatusInternalServerError
		if refused || attempt == appTokenAttempts {
			return "", err
		}
		select {
		case <-ctx.Done():
			return "", errors.Join(err, ctx.Err())
		case <-time.After(appTokenRetryDelay):
		}
	}
}

// narrowTokenFrom takes the token only if GitHub says it is as narrow as asked.
func narrowTokenFrom(body []byte, asked map[string]string) (string, error) {
	var got struct {
		Token       string            `json:"token"`
		Selection   string            `json:"repository_selection"`
		Permissions map[string]string `json:"permissions"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		return "", errors.New("github app token response is not readable")
	}
	if got.Token == "" {
		return "", errors.New("github app token response contained no token")
	}
	if got.Selection != "selected" || !maps.Equal(got.Permissions, asked) {
		return "", fmt.Errorf("github app token is wider than asked: repositories %q, permissions %v", got.Selection, got.Permissions)
	}
	return got.Token, nil
}
