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
	"errors"

	"github.com/urfave/cli/v3"
)

// formerGRPCSecret is what the server used when no gRPC secret was set.
const formerGRPCSecret = "secret"

// checkGRPCSecret reports an error unless the server has a gRPC secret of its
// own ([pts]).
func checkGRPCSecret(c *cli.Command) error {
	if s := c.String("grpc-secret"); s == "" || s == formerGRPCSecret {
		return errors.New("WOODPECKER_GRPC_SECRET or WOODPECKER_GRPC_SECRET_FILE must be set to a long random value")
	}
	return nil
}
