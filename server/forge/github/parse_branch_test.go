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
	"testing"

	"github.com/google/go-github/v84/github"
	"github.com/stretchr/testify/assert"
)

func pushTo(ref, baseRef string) *github.PushEvent {
	return &github.PushEvent{
		Ref:        github.Ptr(ref),
		BaseRef:    github.Ptr(baseRef),
		Repo:       &github.PushEventRepository{FullName: github.Ptr("octocat/hello")},
		HeadCommit: &github.HeadCommit{ID: github.Ptr("bbb")},
	}
}

// #453: only the leading refs/heads/ is the prefix. A branch whose own name
// contains "refs/heads/" must keep it, or two different branches get one
// name and the #451 same-branch check treats them as the same branch.
func Test_parsePushHook_branchStripsOnlyThePrefix(t *testing.T) {
	_, nested, _, _ := parsePushHook(pushTo("refs/heads/a/refs/heads/x", ""))
	_, plain, _, _ := parsePushHook(pushTo("refs/heads/a/x", ""))

	assert.Equal(t, "a/refs/heads/x", nested.Branch)
	assert.Equal(t, "a/x", plain.Branch)
	assert.NotEqual(t, nested.Branch, plain.Branch)
}

func Test_parsePushHook_tagBaseBranchStripsOnlyThePrefix(t *testing.T) {
	_, pipeline, _, _ := parsePushHook(pushTo("refs/tags/v1", "refs/heads/a/refs/heads/x"))

	assert.Equal(t, "a/refs/heads/x", pipeline.Branch)
}
