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

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v3"
)

func TestCheckJobTokens(t *testing.T) {
	file := t.TempDir() + "/list.json"
	for name, tt := range map[string]struct {
		content string
		args    []string
		code    int
	}{
		"a valid list":  {`{"repos": {"org/app": {}}}`, []string{file}, 0},
		"a mistake":     {`{"repos": {"org/app": {"typo": 1}}}`, []string{file}, 1},
		"no such file":  {``, []string{file + ".gone"}, 1},
		"no file given": {``, nil, 2},
		"two files":     {``, []string{file, file}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			require.NoError(t, os.WriteFile(file, []byte(tt.content), 0o600))
			var out bytes.Buffer
			app := genApp()
			app.Writer, app.ExitErrHandler = &out, func(context.Context, *cli.Command, error) {}
			err := app.Run(t.Context(), append([]string{"woodpecker-server", "check-job-tokens"}, tt.args...))
			if tt.code == 0 {
				require.NoError(t, err)
				assert.Equal(t, "valid, repos listed: 1\n", out.String())
				return
			}
			var exit cli.ExitCoder
			require.True(t, errors.As(err, &exit), "main would end with 0: %v", err)
			assert.Equal(t, tt.code, exit.ExitCode())
		})
	}
}
