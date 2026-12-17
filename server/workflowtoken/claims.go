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

package workflowtoken

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

const noVariables = "none"

// Run is the workflow a token speaks for, read from the server's own records.
type Run struct {
	Issuer       string // the server's own address
	Repo         *model.Repo
	Pipeline     *model.Pipeline
	Workflow     *model.Workflow
	CommitOnMain CommitOnMain
}

// CommitOnMain is the forge's answer to whether main contains the commit. It
// is empty for a run where the forge was not asked.
type CommitOnMain string

const (
	OnMain        CommitOnMain = "true"
	NotOnMain     CommitOnMain = "false"
	OnMainUnknown CommitOnMain = "unknown"
)

// claims says who the run is. Every custom claim is a string, because
// verifiers copy them into access records that take only strings. A claim with
// no value is left out, so a rule that needs it refuses instead of matching
// an empty one.
func claims(r Run, audience string, from, until time.Time) (jwt.MapClaims, error) {
	variables, err := callerVariables(r.Pipeline)
	if err != nil {
		return nil, err
	}
	repoID := strconv.FormatInt(r.Repo.ID, 10)
	ref, branch := refAndBranch(r.Pipeline)
	c := jwt.MapClaims{
		"iss": r.Issuer, "aud": audience, "jti": uuid.NewString(),
		// The repo alone: a verifier keeps a lasting record per subject.
		"sub": "repo:" + repoID,
		"iat": from.Unix(), "nbf": from.Unix(), "exp": until.Unix(),
	}
	for name, value := range map[string]string{
		"repo_id":          repoID,
		"repo":             r.Repo.FullName,
		"event":            string(r.Pipeline.Event),
		"ref":              ref,
		"branch":           branch,
		"commit":           r.Pipeline.Commit,
		"from_fork":        strconv.FormatBool(r.Pipeline.FromFork),
		"caller_variables": variables,
		"pipeline":         strconv.FormatInt(r.Pipeline.Number, 10),
		"workflow_id":      strconv.FormatInt(r.Workflow.ID, 10),
		"workflow":         r.Workflow.Name,
	} {
		if value != "" {
			c[name] = value
		}
	}
	if r.CommitOnMain == OnMain {
		c["commit_on_main"] = "true"
	}
	return c, nil
}

// callerVariables returns the names of the variables the caller gave the run,
// sorted and joined with a comma, or "none". A verifier accepts an exact text,
// so a name that could make two sets read the same is an error.
func callerVariables(p *model.Pipeline) (string, error) {
	given := maps.Clone(p.AdditionalVariables)
	if given == nil {
		given = map[string]string{}
	}
	for _, name := range p.RestartVariables {
		given[name] = ""
	}
	if len(given) == 0 {
		return noVariables, nil
	}
	if _, ok := given[noVariables]; ok {
		return "", fmt.Errorf("a variable named %q would read as no variables", noVariables)
	}
	// Plain names only, so never one with a comma in it.
	if err := model.CheckVariableNames(given); err != nil {
		return "", err
	}
	return strings.Join(slices.Sorted(maps.Keys(given)), ","), nil
}

// refAndBranch returns the full ref and the branch, each empty where the
// server's record of it is not reliable. On a pull request the branch is the
// target, so a rule on the branch must check the event too.
func refAndBranch(p *model.Pipeline) (ref, branch string) {
	if strings.HasPrefix(p.Ref, "refs/") {
		ref = p.Ref
	}
	switch p.Event {
	case model.EventManual:
		// Recorded as the bare branch name. Always prefixed, so that a branch
		// named like a ref cannot pass for that ref.
		if ref = ""; p.Branch != "" {
			ref = "refs/heads/" + p.Branch
		}
		return ref, p.Branch
	case model.EventPush, model.EventCron, model.EventPull, model.EventPullClosed, model.EventPullMetadata:
		return ref, p.Branch
	case model.EventTag, model.EventRelease:
		return ref, "" // a tag is not on one branch
	default:
		// A deployment names a branch, a tag or a commit, and is recorded as a
		// branch in each case.
		return "", ""
	}
}
