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

package config

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
)

// [pts] #447: why a config extension's answer was not used.
const (
	FallbackUnreachable = "unreachable" // no HTTP answer: refused, timed out
	FallbackBadStatus   = "bad_status"  // an answer other than 200 or 204
)

var fallbackTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Namespace: "woodpecker",
	Name:      "config_extension_fallback_total",
	Help:      "Pipelines whose config extension could not be used, by reason (#447).",
}, []string{"reason"})

// FallbackTotal is the counter, for tests and alerts.
func FallbackTotal() *prometheus.CounterVec { return fallbackTotal }

// A labelled counter publishes nothing until its first increment, so "never
// fell back" and "metric missing" would look the same. Publish both at 0.
func init() {
	for _, reason := range []string{FallbackUnreachable, FallbackBadStatus} {
		fallbackTotal.WithLabelValues(reason)
	}
}

// fallBack counts a fallback and returns the forge's config with the error, so
// the caller runs the full config. With no forge config (an exclusive
// service) there is nothing to fall back to, and the error stands alone.
func fallBack(reason string, oldConfigData []*types.FileMeta, err error) ([]*types.FileMeta, error) {
	fallbackTotal.WithLabelValues(reason).Inc()
	if len(oldConfigData) == 0 {
		return nil, err
	}
	return oldConfigData, err
}
