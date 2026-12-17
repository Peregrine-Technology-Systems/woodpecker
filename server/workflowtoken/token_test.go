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
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	backend "go.woodpecker-ci.org/woodpecker/v3/pipeline/backend/types"
	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

func writeFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "f")
	require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	return p
}

func pemKey(t *testing.T, key any) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func testIssuer(t *testing.T) (*Issuer, ed25519.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	return &Issuer{
		keyFile:   writeFile(t, pemKey(t, priv)),
		reposFile: writeFile(t, "42\n"), audiences: []string{"secret-store", "minter"},
	}, pub
}

func parse(t *testing.T, raw string, pub ed25519.PublicKey, aud string) jwt.MapClaims {
	t.Helper()
	claims := jwt.MapClaims{}
	_, err := jwt.ParseWithClaims(raw, claims, func(*jwt.Token) (any, error) { return pub, nil },
		jwt.WithValidMethods([]string{"EdDSA"}), jwt.WithAudience(aud), jwt.WithExpirationRequired())
	require.NoError(t, err)
	return claims
}

func pushRun() Run {
	return Run{
		Issuer: "https://ci.example.com",
		Repo:   &model.Repo{ID: 42, FullName: "org/app"},
		Pipeline: &model.Pipeline{
			Number: 7, Event: model.EventPush, Branch: "main", Ref: "refs/heads/main", Commit: "abc",
		},
		Workflow: &model.Workflow{ID: 99, Name: "deploy"},
	}
}

func work() *rpc.Workflow {
	return &rpc.Workflow{ID: "99", Timeout: 30, Config: &backend.Config{Stages: []*backend.Stage{
		{Steps: []*backend.Step{{Name: "clone"}, {Name: "a", Environment: map[string]string{"X": "1"}}}},
		{Steps: []*backend.Step{{Name: "b", Environment: map[string]string{"CI_WORKFLOW_TOKEN_MINTER": "forged"}}}},
	}}}
}

func TestAdd_EveryStepGetsOneMaskedTokenPerAudience(t *testing.T) {
	i, pub := testIssuer(t)
	w := work()
	before := time.Now().Unix()
	require.NoError(t, i.Add(w, pushRun()))

	for _, stage := range w.Config.Stages {
		for _, step := range stage.Steps {
			store := parse(t, step.Environment["CI_WORKFLOW_TOKEN_SECRET_STORE"], pub, "secret-store")
			minter := parse(t, step.Environment["CI_WORKFLOW_TOKEN_MINTER"], pub, "minter")
			assert.Equal(t, "secret-store", store["aud"], "one audience, as a plain string")
			assert.Equal(t, "minter", minter["aud"])
			exp, _ := store["exp"].(float64)
			assert.InDelta(t, before+30*60, int64(exp), 5, "lasts as long as the workflow may run")
		}
	}
	assert.Equal(t, "1", w.Config.Stages[0].Steps[1].Environment["X"], "other variables are kept")

	masked := []string{}
	for _, s := range w.Config.Secrets {
		masked = append(masked, s.Value)
	}
	env := w.Config.Stages[0].Steps[0].Environment
	assert.ElementsMatch(t, []string{env["CI_WORKFLOW_TOKEN_SECRET_STORE"], env["CI_WORKFLOW_TOKEN_MINTER"]}, masked)
}

func TestAdd_NoTimeoutLastsTheAgentsDefaultHour(t *testing.T) {
	i, pub := testIssuer(t)
	w := work()
	w.Timeout = 0
	require.NoError(t, i.Add(w, pushRun()))
	c := parse(t, w.Config.Stages[0].Steps[0].Environment["CI_WORKFLOW_TOKEN_MINTER"], pub, "minter")
	exp, _ := c["exp"].(float64)
	iat, _ := c["iat"].(float64)
	assert.InDelta(t, 3600, exp-iat, 1)
}

// A workflow that cannot have its token is left untouched, so the caller can
// fail it knowing nothing half-signed went out.
func TestAdd_AnyFaultIsAnErrorAndChangesNothing(t *testing.T) {
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	for name, breakIt := range map[string]func(*Issuer){
		"no key file set":  func(i *Issuer) { i.keyFile = "" },
		"key file missing": func(i *Issuer) { i.keyFile = filepath.Join(t.TempDir(), "none") },
		"key is not PEM":   func(i *Issuer) { i.keyFile = writeFile(t, "nonsense") },
		"key is not PKCS8": func(i *Issuer) {
			i.keyFile = writeFile(t, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")})))
		},
		"key is RSA":             func(i *Issuer) { i.keyFile = writeFile(t, pemKey(t, rsaKey)) },
		"no audience":            func(i *Issuer) { i.audiences = nil },
		"key readable by others": func(i *Issuer) { require.NoError(t, os.Chmod(i.keyFile, 0o604)) },
		"key readable by group":  func(i *Issuer) { require.NoError(t, os.Chmod(i.keyFile, 0o640)) },
		"key is a directory": func(i *Issuer) {
			i.keyFile = t.TempDir()
			require.NoError(t, os.Chmod(i.keyFile, 0o700))
		},
		"an ambiguous variable": nil,
		"audiences collide":     func(i *Issuer) { i.audiences = []string{"a-b", "a.b"} },
	} {
		t.Run(name, func(t *testing.T) {
			i, _ := testIssuer(t)
			run := pushRun()
			if breakIt == nil {
				run.Pipeline.AdditionalVariables = map[string]string{"none": "1"}
			} else {
				breakIt(i)
			}
			w := work()
			require.Error(t, i.Add(w, run))
			assert.Equal(t, work(), w)
		})
	}
	t.Run("no issuer", func(t *testing.T) {
		i, _ := testIssuer(t)
		r := pushRun()
		r.Issuer = ""
		require.Error(t, i.Add(work(), r))
	})
	t.Run("no config", func(t *testing.T) {
		i, _ := testIssuer(t)
		require.Error(t, i.Add(&rpc.Workflow{}, pushRun()))
	})
}

func TestEnabled_OnlyTheListedReposReadFreshEachTime(t *testing.T) {
	i, _ := testIssuer(t)
	require.NoError(t, os.WriteFile(i.reposFile, []byte("# trial\n42 # app\n\nnot-a-number\n 7\n"), 0o600))
	assert.True(t, i.Enabled(42))
	assert.True(t, i.Enabled(7), "a bad line does not switch off the lines after it")
	assert.False(t, i.Enabled(4))
	assert.False(t, i.Enabled(0))

	require.NoError(t, os.WriteFile(i.reposFile, []byte("7\n"), 0o600))
	assert.False(t, i.Enabled(42), "removing a repo needs no restart")

	require.NoError(t, os.Remove(i.reposFile))
	assert.False(t, i.Enabled(7))
	assert.False(t, (&Issuer{}).Enabled(7), "off unless configured")
	var none *Issuer
	assert.False(t, none.Enabled(7))
}

func TestFromEnv(t *testing.T) {
	t.Setenv(EnvKeyFile, "/k")
	t.Setenv(EnvReposFile, "/r")
	t.Setenv(EnvAudiences, " secret-store, ,minter ")
	assert.Equal(t, &Issuer{keyFile: "/k", reposFile: "/r", audiences: []string{"secret-store", "minter"}}, FromEnv())
}
