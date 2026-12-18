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

package model

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ErrVariableName is returned for a run given a variable it may not have.
var ErrVariableName = errors.New("variable name not allowed")

// plainName excludes, among others, a name with a "=" in it. An environment
// entry is name=value, so such a name would set a different variable.
var plainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*\z`)

// These change what a shell or a language runtime runs before the step's own
// commands do ([pts] #458). The list is a stopgap and cannot be complete.
var (
	reservedNames = []string{
		"BASH_ENV", "BASHOPTS", "ENV", "PATH", "PS4", "SHELLOPTS",
		"NODE_OPTIONS", "NODE_PATH", "PERL5DB", "PERL5LIB", "PERL5OPT", "RUBYLIB", "RUBYOPT",
	}
	reservedPrefixes = []string{
		"CI_", // the server's own
		"DYLD_", "GIT_", "LD_", "PYTHON",
	}
)

// CheckVariableNames refuses variables that a caller may not give a run. The
// error names each refused variable and never shows a value.
func CheckVariableNames(variables map[string]string) error {
	var refused []string
	for name := range variables {
		if !plainName.MatchString(name) || isReserved(name) {
			refused = append(refused, strconv.Quote(name))
		}
	}
	if len(refused) == 0 {
		return nil
	}
	slices.Sort(refused)
	return fmt.Errorf("%w: %s", ErrVariableName, strings.Join(refused, ", "))
}

func isReserved(name string) bool {
	return slices.Contains(reservedNames, name) ||
		slices.ContainsFunc(reservedPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}
