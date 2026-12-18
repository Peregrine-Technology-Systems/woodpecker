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

package config_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/services/config"
	"go.woodpecker-ci.org/woodpecker/v3/server/services/utils"
)

func signedClient(t *testing.T) *utils.Client {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	client, err := utils.NewHTTPClient(key, "loopback")
	require.NoError(t, err)
	return client
}

func netrcForge(t *testing.T) *mocks.MockForge {
	t.Helper()
	f := mocks.NewMockForge(t)
	f.On("Netrc", mock.Anything, mock.Anything).Return(&model.Netrc{Machine: "m"}, nil)
	return f
}

func fallbacks(reason string) float64 {
	return testutil.ToFloat64(config.FallbackTotal().WithLabelValues(reason))
}

var forgeFiles = []*forge_types.FileMeta{{Name: ".woodpecker/ci.yaml", Data: []byte("steps: []")}}

// #447: a config service that cannot be reached must not stop CI. The forge's
// files come back with the error, which the caller treats as "use the old
// config", and the fallback is counted so it can be alerted on.
func TestHTTP_UnreachableServiceFallsBackToTheForgeConfig(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	url := ts.URL
	ts.Close() // nothing listens any more

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	before := fallbacks(config.FallbackUnreachable)
	files, err := config.NewHTTP(url, signedClient(t)).Fetch(ctx, netrcForge(t), &model.User{}, &model.Repo{}, &model.Pipeline{}, forgeFiles, false)

	require.Error(t, err)
	assert.Equal(t, forgeFiles, files, "the forge's config runs when the service is down")
	assert.InDelta(t, before+1, fallbacks(config.FallbackUnreachable), 0)
}

// With no forge config to fall back on (an exclusive service), there is
// nothing to run, so the error stands.
func TestHTTP_UnreachableExclusiveServiceIsStillAnError(t *testing.T) {
	ts := httptest.NewServer(http.NotFoundHandler())
	url := ts.URL
	ts.Close()

	files, err := config.NewHTTP(url, signedClient(t)).Fetch(context.Background(), netrcForge(t), &model.User{}, &model.Repo{}, &model.Pipeline{}, nil, false)
	require.Error(t, err)
	assert.Nil(t, files)
}

func TestHTTP_BadStatusFallsBackAndIsCounted(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer ts.Close()

	before := fallbacks(config.FallbackBadStatus)
	files, err := config.NewHTTP(ts.URL, signedClient(t)).Fetch(context.Background(), netrcForge(t), &model.User{}, &model.Repo{}, &model.Pipeline{}, forgeFiles, false)
	require.Error(t, err)
	assert.Equal(t, forgeFiles, files)
	assert.InDelta(t, before+1, fallbacks(config.FallbackBadStatus), 0)
}

// The service names, per workflow, the earlier pipeline it says already
// tested this tree. The claims ride on the pipeline for the server to prove;
// a 204 or a response without them leaves none.
func TestHTTP_SatisfiedClaimsAreCarriedOnThePipeline(t *testing.T) {
	body := `{"configs":[{"name":"ci.yaml","data":"steps: []"}],"satisfied":{"ci":21759,"ci-bats":21760}}`
	for name, tc := range map[string]struct {
		status int
		body   string
		want   map[string]int64
	}{
		"claims":    {http.StatusOK, body, map[string]int64{"ci": 21759, "ci-bats": 21760}},
		"no claims": {http.StatusOK, `{"configs":[{"name":"ci.yaml","data":"x"}]}`, nil},
		"204":       {http.StatusNoContent, "", nil},
	} {
		t.Run(name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer ts.Close()
			pl := &model.Pipeline{}
			_, err := config.NewHTTP(ts.URL, signedClient(t)).Fetch(context.Background(), netrcForge(t), &model.User{}, &model.Repo{}, pl, forgeFiles, false)
			require.NoError(t, err)
			assert.Equal(t, tc.want, pl.SatisfiedClaims)
		})
	}
}

// The claims are the server's input, never part of the pipeline it sends out
// or returns over the API.
func TestPipeline_SatisfiedClaimsAreNotSerialized(t *testing.T) {
	data, err := json.Marshal(&model.Pipeline{SatisfiedClaims: map[string]int64{"ci": 21759}})
	require.NoError(t, err)
	assert.NotContains(t, string(data), "21759")
}

func TestFallbackTotal_EveryReasonPublishedFromBoot(t *testing.T) {
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	seen := map[string]bool{}
	for _, f := range families {
		if f.GetName() != "woodpecker_config_extension_fallback_total" {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				seen[l.GetValue()] = true
			}
		}
	}
	for _, reason := range []string{config.FallbackUnreachable, config.FallbackBadStatus} {
		assert.True(t, seen[reason], reason)
	}
}

// A forge that cannot give credentials stops the fetch before the service is
// asked, as before.
func TestHTTP_NetrcFailureIsAnError(t *testing.T) {
	f := mocks.NewMockForge(t)
	f.On("Netrc", mock.Anything, mock.Anything).Return(nil, fmt.Errorf("no token"))
	files, err := config.NewHTTP("http://127.0.0.1:1", signedClient(t)).Fetch(context.Background(), f, &model.User{}, &model.Repo{}, &model.Pipeline{}, forgeFiles, false)
	require.ErrorContains(t, err, "Netrc")
	assert.Nil(t, files)
}

// A 2xx other than 200 or 204 is not an answer the server can use: it falls
// back to the forge's config, counted, and its claims are ignored.
func TestHTTP_UnexpectedSuccessStatusFallsBack(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		fmt.Fprint(w, `{"configs":[{"name":"x","data":"y"}],"satisfied":{"ci":1}}`)
	}))
	defer ts.Close()

	before := fallbacks(config.FallbackBadStatus)
	pl := &model.Pipeline{}
	files, err := config.NewHTTP(ts.URL, signedClient(t)).Fetch(context.Background(), netrcForge(t), &model.User{}, &model.Repo{}, pl, forgeFiles, false)
	require.Error(t, err)
	assert.Equal(t, forgeFiles, files)
	assert.Nil(t, pl.SatisfiedClaims)
	assert.InDelta(t, before+1, fallbacks(config.FallbackBadStatus), 0)
}
