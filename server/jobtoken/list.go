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

// Package jobtoken decides which GitHub tokens a workflow gets ([pts] #476).
// It only reads the list and the server's own record of a run.
package jobtoken

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
)

// EnvFile names the list. Without it the feature is off.
const EnvFile = "WOODPECKER_JOB_TOKENS_FILE"

// Variable is what a step finds its own repo's token under.
const Variable = "CI_GITHUB_TOKEN"

// Enabled reports whether there is a list at all.
func Enabled() bool { return os.Getenv(EnvFile) != "" }

// CheckFile says whether a file is a valid list, and how many repos it holds.
func CheckFile(file string) (int, error) {
	list, err := read(file)
	return len(list), err
}

// Lookup returns the entry of a repo, or nil if it isn't listed. A list that
// can't be read or has any mistake is an error for every repo, because nobody
// can tell then which repos it was meant to hold.
func Lookup(repo string) (*Entry, error) {
	if !Enabled() {
		return nil, nil
	}
	list, err := read(os.Getenv(EnvFile))
	return list[strings.ToLower(repo)], err
}

func read(file string) (map[string]*Entry, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("the job token list cannot be read: %w", err)
	}
	list, err := parse(raw)
	if err != nil {
		return nil, fmt.Errorf("the job token list is not valid: %w", err)
	}
	return list, nil
}

func parse(raw []byte) (map[string]*Entry, error) {
	var list struct {
		Comment string            `json:"_comment"`
		Repos   map[string]*Entry `json:"repos"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&list); err != nil {
		return nil, err
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("there is something after the list")
	}
	if list.Repos == nil {
		return nil, errors.New(`"repos" is missing`)
	}
	for _, repo := range slices.Sorted(maps.Keys(list.Repos)) {
		if err := list.Repos[repo].check(repo); err != nil {
			return nil, fmt.Errorf("%s: %w", repo, err)
		}
	}
	repos := map[string]*Entry{}
	for repo, e := range list.Repos {
		repos[strings.ToLower(repo)] = e
	}
	if len(repos) != len(list.Repos) {
		return nil, errors.New("a repo is listed twice")
	}
	return repos, nil
}
