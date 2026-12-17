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
	"os"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
)

// Enabled reports whether the repo is listed. A list that cannot be read
// enables nobody: it must not stop the repos that were never on it, and a
// listed repo's own login then fails for want of a token.
func (i *Issuer) Enabled(repoID int64) bool {
	if i == nil || i.reposFile == "" {
		return false
	}
	raw, err := os.ReadFile(i.reposFile)
	if err != nil {
		log.Error().Err(err).Msg("workflow token: cannot read the repo list, so no workflow gets a token")
		return false
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line, _, _ = strings.Cut(line, "#")
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		id, err := strconv.ParseInt(line, 10, 64)
		if err != nil {
			log.Error().Str("line", line).Msg("workflow token: ignoring a line that is not a repo ID")
			continue
		}
		if id == repoID {
			return true
		}
	}
	return false
}
