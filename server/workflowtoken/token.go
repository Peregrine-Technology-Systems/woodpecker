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

// Package workflowtoken signs a short-lived token (a JWT) for a workflow, so
// that another service can check which repo and run is asking ([pts] #456).
//
// It is off unless configured, and then on only for the repos listed in a
// file. The files are read at each pickup, so that listing a repo or replacing
// the key needs no server restart.

package workflowtoken

import (
	"crypto"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	backend "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc"
)

const (
	// EnvKeyFile names the PEM file (PKCS #8) with the Ed25519 private key.
	EnvKeyFile = "WOODPECKER_WORKFLOW_TOKEN_KEY_FILE"
	// EnvReposFile names the file that lists the repo IDs, one per line.
	EnvReposFile = "WOODPECKER_WORKFLOW_TOKEN_REPOS_FILE"
	// EnvAudiences lists the services to sign a token for, comma-separated.
	EnvAudiences = "WOODPECKER_WORKFLOW_TOKEN_AUDIENCES"

	variablePrefix = "CI_WORKFLOW_TOKEN_"
	// defaultTimeout is what the agent uses for a workflow without one.
	defaultTimeout = time.Hour
)

var notVariable = regexp.MustCompile(`[^A-Z0-9]+`)

// Issuer signs the tokens. A nil Issuer is off.
type Issuer struct {
	keyFile, reposFile string
	audiences          []string
}

// FromEnv reads where the key and the repo list are, and not their content, so
// a fault in either never stops the server.
func FromEnv() *Issuer {
	i := &Issuer{keyFile: os.Getenv(EnvKeyFile), reposFile: os.Getenv(EnvReposFile)}
	for _, a := range strings.Split(os.Getenv(EnvAudiences), ",") {
		if a = strings.TrimSpace(a); a != "" {
			i.audiences = append(i.audiences, a)
		}
	}
	return i
}

// Add signs one token per audience and gives them to every step of w, and to
// the agent's log masking. On an error w is unchanged.
func (i *Issuer) Add(w *rpc.Workflow, r Run) error {
	if w.Config == nil || r.Issuer == "" || len(i.audiences) == 0 {
		return errors.New("the workflow config, the server address or the audience is missing")
	}
	key, err := i.key()
	if err != nil {
		return err
	}
	life := time.Duration(w.Timeout) * time.Minute
	if life == 0 {
		life = defaultTimeout
	}
	now := time.Now()
	tokens := map[string]string{}
	for _, audience := range i.audiences {
		name := variablePrefix + notVariable.ReplaceAllString(strings.ToUpper(audience), "_")
		if _, ok := tokens[name]; ok {
			return fmt.Errorf("two audiences share the variable %s", name)
		}
		c, err := claims(r, audience, now, now.Add(life))
		if err != nil {
			return err
		}
		if tokens[name], err = jwt.NewWithClaims(jwt.SigningMethodEdDSA, c).SignedString(key); err != nil {
			return err
		}
	}
	for name, value := range tokens {
		w.Config.Secrets = append(w.Config.Secrets, &backend.Secret{Name: name, Value: value})
		setVariable(w.Config, name, value)
	}
	if r.CommitOnMain != "" {
		// For messages only. A verifier trusts the claim, not this.
		setVariable(w.Config, "CI_COMMIT_ON_MAIN", string(r.CommitOnMain))
	}
	return nil
}

func (i *Issuer) key() (crypto.PrivateKey, error) {
	info, err := os.Stat(i.keyFile)
	if err != nil {
		return nil, fmt.Errorf("cannot read the signing key: %w", err)
	}
	if mode := info.Mode().Perm(); mode&0o077 != 0 {
		return nil, fmt.Errorf("the signing key file is open to others on this host (mode %04o); it must be 0600 or stricter", mode)
	}
	raw, err := os.ReadFile(i.keyFile)
	if err != nil {
		return nil, fmt.Errorf("cannot read the signing key: %w", err)
	}
	key, err := jwt.ParseEdPrivateKeyFromPEM(raw)
	if err != nil {
		return nil, fmt.Errorf("the signing key is not an Ed25519 key in PEM: %w", err)
	}
	return key, nil
}

// setVariable sets a variable for every step.
func setVariable(c *backend.Config, name, value string) {
	for _, stage := range c.Stages {
		for _, step := range stage.Steps {
			if step.Environment == nil {
				step.Environment = map[string]string{}
			}
			step.Environment[name] = value
		}
	}
}
