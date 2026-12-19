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

package jobtoken

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// Entry says what the workflows of one listed repo get.
type Entry struct {
	// Branches are the ones a run must be on to get more than reading.
	Branches []string `json:"branches"`
	// Read lists other repos of the same owner that every workflow may read.
	Read []string `json:"read"`
	Jobs []Job    `json:"jobs"`
}

// Job gives one workflow more than reading, in its own repo only.
type Job struct {
	Workflow    string            `json:"workflow"`
	Permissions map[string]string `json:"permissions"`
	// Variables says that a run counts also if it was given variables.
	Variables bool   `json:"variables"`
	Reason    string `json:"reason"`
}

var (
	fullName = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)
	name     = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

	// mayWrite is closed: with any other right a workflow could vouch for
	// itself, change its repo's rules, or change what GitHub itself runs.
	mayWrite = []string{"contents", "deployments", "issues", "pull_requests"}
)

func (e *Entry) check(repo string) error {
	if !fullName.MatchString(repo) || e == nil {
		return errors.New("not <owner>/<repo> with an entry")
	}
	for _, r := range e.Read {
		if !name.MatchString(r) {
			return fmt.Errorf("%q is not a repo name", r)
		}
	}
	if len(e.Jobs) > 0 && (len(e.Branches) == 0 || slices.Contains(e.Branches, "")) {
		return errors.New("jobs need the branches they count on")
	}
	seen := map[string]bool{}
	for _, j := range e.Jobs {
		if err := j.check(); err != nil {
			return fmt.Errorf("workflow %q: %w", j.Workflow, err)
		}
		if seen[j.Workflow] {
			return fmt.Errorf("workflow %q is listed twice", j.Workflow)
		}
		seen[j.Workflow] = true
	}
	return nil
}

func (j Job) check() error {
	switch {
	case !name.MatchString(j.Workflow):
		return errors.New("not a workflow name")
	case j.Reason == "":
		return errors.New("no reason is given")
	case len(j.Permissions) == 0:
		return errors.New("no permissions are given")
	}
	for right, level := range j.Permissions {
		if level != "read" && (level != "write" || !slices.Contains(mayWrite, right)) {
			return fmt.Errorf("%s: %s cannot be given to a workflow", right, level)
		}
	}
	return nil
}
