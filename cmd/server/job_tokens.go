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
	"context"
	"fmt"

	"github.com/urfave/cli/v3"

	"go.woodpecker-ci.org/woodpecker/v3/server/jobtoken"
)

// checkJobTokens reads a list the way the running server does ([pts] #476).
// An exit error, because main ends with 0 on an ordinary one.
func checkJobTokens(_ context.Context, c *cli.Command) error {
	if c.Args().Len() != 1 {
		return cli.Exit("give one file to check", 2)
	}
	repos, err := jobtoken.CheckFile(c.Args().First())
	if err != nil {
		return cli.Exit(err.Error(), 1)
	}
	_, err = fmt.Fprintf(c.Root().Writer, "valid, repos listed: %d\n", repos)
	return err
}
