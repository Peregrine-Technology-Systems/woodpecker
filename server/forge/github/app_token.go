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
	"errors"
	"fmt"
	"net/http"
)

// [pts] #476: tokens the server hands to a workflow.

// AppToken returns a token for the given repos of one owner with exactly the
// given permissions, for at most an hour.
func (c *client) AppToken(ctx context.Context, owner string, repos []string, permissions map[string]string) (string, error) {
	if c.appAuth == nil {
		return "", errors.New("no github app is configured")
	}
	return c.appAuth.narrowToken(ctx, owner, repos, permissions)
}

// CancelAppToken ends a token before its time.
func (c *client) CancelAppToken(ctx context.Context, token string) error {
	if c.appAuth == nil {
		return errors.New("no github app is configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.appAuth.api+"installation/token", http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.appAuth.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// 401 is a token that has already ended.
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusUnauthorized {
		return fmt.Errorf("github app token cancellation returned %d", resp.StatusCode)
	}
	return nil
}
