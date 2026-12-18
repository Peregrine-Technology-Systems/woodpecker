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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/urfave/cli/v3"
)

// The server needs a gRPC secret of its own, and stops before it opens
// anything without one. A start that gets past the check ends at the next one,
// because these set no server address.
func TestRun_NeedsItsOwnGRPCSecret(t *testing.T) {
	t.Setenv("WOODPECKER_HOST", "")
	start := func(secret string) error {
		// As an argument: the flags are shared, and read the environment once.
		return (&cli.Command{Flags: flags, Action: run}).Run(t.Context(), []string{"server", "--grpc-secret", secret})
	}
	for _, secret := range []string{"", " ", "secret", " secret\n"} {
		assert.ErrorContains(t, start(secret), "WOODPECKER_GRPC_SECRET", "%q", secret)
	}
	assert.ErrorContains(t, start("a-value-of-its-own"), "WOODPECKER_HOST")
}
