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

	"go.woodpecker-ci.org/woodpecker/v3/server/forge/common"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// CommitTree returns the git tree of a commit ([pts] #447), which the server
// uses to prove a config extension's "satisfied" claim. A missing commit
// or a commit without a tree is an error, never an empty tree, so a caller
// proving a claim cannot match two unknowns.
func (c *client) CommitTree(ctx context.Context, u *model.User, r *model.Repo, sha string) (string, error) {
	gh, err := c.newServerClient(ctx, r.Owner, r.Name, common.UserToken(ctx, r, u))
	if err != nil {
		return "", err
	}
	commit, _, err := gh.Git.GetCommit(ctx, r.Owner, r.Name, sha)
	if err != nil {
		return "", err
	}
	tree := commit.GetTree().GetSHA()
	if tree == "" {
		return "", fmt.Errorf("commit %s has no tree", sha)
	}
	return tree, nil
}
