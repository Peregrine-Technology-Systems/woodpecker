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
	"fmt"
	"strings"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge/common"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// [pts] #473: a workflow clones with an App installation token of its own.

const cloneTokenUser = "x-access-token"

// ParseCloneAlso reads which other repos of the same owner a repo's clone may
// read, such as a private submodule: "<owner>/<repo>:<other repo>", comma-separated.
func ParseCloneAlso(raw string) (map[string][]string, error) {
	also := map[string][]string{}
	for _, entry := range strings.Split(raw, ",") {
		if entry = strings.TrimSpace(entry); entry == "" {
			continue
		}
		repo, other, _ := strings.Cut(entry, ":")
		owner, name, _ := strings.Cut(repo, "/")
		if owner == "" || name == "" || other == "" || strings.ContainsAny(name+other, "/:") {
			return nil, fmt.Errorf("%q is not <owner>/<repo>:<other repo>", entry)
		}
		key := strings.ToLower(repo)
		also[key] = append(also[key], other)
	}
	return also, nil
}

// CloneLogin returns a login that can read the repo's contents and nothing
// else, for at most an hour, or nil if no App is configured. It is made anew
// each time, so that no two workflows share one.
func (c *client) CloneLogin(ctx context.Context, r *model.Repo) (*model.Netrc, error) {
	if c.appAuth == nil {
		return nil, nil
	}
	host, err := common.ExtractHostFromCloneURL(r.Clone)
	if err != nil {
		return nil, err
	}
	repos := append([]string{r.Name}, c.cloneAlso[strings.ToLower(r.Owner+"/"+r.Name)]...)
	token, err := c.appAuth.narrowToken(ctx, r.Owner, repos, map[string]string{"contents": "read", "metadata": "read"})
	if err != nil {
		return nil, err
	}
	return &model.Netrc{Machine: host, Login: cloneTokenUser, Password: token, Type: model.ForgeTypeGithub}, nil
}
