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

	"github.com/google/go-github/v84/github"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge/common"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// CommitOnBranch reports whether the branch contains the commit ([pts] #460).
// It asks for the branch by its full ref. An answer GitHub does not clearly
// give is an error, never a yes.
func (c *client) CommitOnBranch(ctx context.Context, u *model.User, r *model.Repo, sha, branch string) (bool, error) {
	if sha == "" {
		return false, errors.New("no commit to look for")
	}
	gh, err := c.newServerClient(ctx, r.Owner, r.Name, common.UserToken(ctx, r, u))
	if err != nil {
		return false, err
	}
	comparison, _, err := gh.Repositories.CompareCommits(ctx, r.Owner, r.Name, "refs/heads/"+branch, sha, &github.ListOptions{PerPage: 1})
	if err != nil {
		return false, err
	}
	switch status := comparison.GetStatus(); status {
	case "identical", "behind":
		return true, nil
	case "ahead", "diverged":
		return false, nil
	default:
		return false, fmt.Errorf("unexpected comparison status %q", status)
	}
}
