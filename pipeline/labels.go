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

package pipeline

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

// [pts] #255/#261 — queue-acceptance label validation.
//
// Three orthogonal routing dimensions, each with exactly one job:
//
//	platform  — OS / arch family (linux, …).            "Can it run here?"
//	backend   — execution ENVIRONMENT.                  "What/where does it execute?"
//	tier      — Peregrine scaling/scheduling class.     "What VM class do I want?"
//
// `backend` is FREE-FORM and the validator never gates its values. It ranges from
// the engine (`local`, `docker`) through environment flavors (`local-stripped`)
// to a SPECIFIC HOST via the `local-<host>` convention. Because Woodpecker matches
// labels by exact string, `backend: local` (generic native fleet) and
// `backend: local-d3ci42` (the co-located server box) are distinct buckets:
// generic `local` work can't land on the box, and `local-d3ci42` targets only it.
// This is how a workflow pins to a specific host now that the whole fleet honestly
// advertises `backend: local` (post peregrine-infrastructure#1357).
//
// `tier`, by contrast, is a closed set of scaling classes — a value outside it is
// a typo or a dead convention (notably `tier: local`, which conflated host-identity
// with scaling class and is intentionally rejected; the host pin lives on `backend`).
// This is the ONLY dimension the validator governs. A `backend`+`tier` combination
// is always legal: `backend: local + tier: spot` ("native step on a spot VM") is
// the common case, NOT an error.

// ErrIncompatibleLabels is returned by ValidateLabelCombination when a task's
// labels can never be satisfied by any agent. Callers surface it as a blocking
// pipeline error (status errored).
var ErrIncompatibleLabels = errors.New("incompatible label combination")

// KnownTiers is the set of legal `tier` values — the scaling/scheduling classes
// the scaler provisions. A `tier` outside this set (e.g. the dead `tier: local`)
// is a misconfiguration and rejected at submit. These are the built-in classes;
// a newer scaler class is added through EnvExtraTiers in the server's config,
// without a fork release ([pts] #449). NOTE: a specific host is NOT a tier; pin
// to a host via `backend: local-<host>` instead.
var KnownTiers = []string{"spot", "ondemand", "n2", "integration-test", "hm2"}

// ValidateLabelCombination rejects task label sets no agent can satisfy.
//
// Sole rule (#255/#261): if `tier` is set (non-empty), it must be one of
// AcceptedTiers (KnownTiers plus EnvExtraTiers, #449). `backend` and `platform` are free-form constraints and are not
// gated — backend in particular is deliberately extensible (engine → flavor →
// `local-<host>` host pin). Empty-valued and internal (org-id, repo, …) labels
// are ignored. A nil/empty map is valid.
func ValidateLabelCombination(labels map[string]string) error {
	tier := strings.TrimSpace(labels[LabelFilterTier])

	if tier == "" {
		return nil
	}
	if accepted := AcceptedTiers(); !slices.Contains(accepted, tier) {
		return fmt.Errorf("%w: unknown tier=%q (valid tiers: %s). A specific host is not a tier — pin to it via backend=local-<host>",
			ErrIncompatibleLabels, tier, strings.Join(accepted, ", "))
	}

	return nil
}

// EnvExtraTiers names further tiers to accept, comma-separated ([pts] #449).
// A new scaler class then needs a server config change, not a fork release.
// It only adds: the built-in KnownTiers are always accepted, so a mistyped
// value can widen the set but never refuse `spot`.
const EnvExtraTiers = "WOODPECKER_EXTRA_TIERS"

// tierName is the shape of a tier: lower-case letters, digits and inner
// hyphens, as the scaler names its classes. Anything else in
// EnvExtraTiers is a typo, never a tier an agent serves.
var tierName = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// extraTiers splits EnvExtraTiers into trimmed, non-empty entries.
func extraTiers() []string {
	var out []string
	for _, extra := range strings.Split(os.Getenv(EnvExtraTiers), ",") {
		if extra = strings.TrimSpace(extra); extra != "" {
			out = append(out, extra)
		}
	}
	return out
}

// AcceptedTiers returns KnownTiers followed by the well-formed tiers from
// EnvExtraTiers, without duplicates. It is read on every call, as
// DeployPatterns is. A malformed entry is skipped here; CheckExtraTiers
// refuses it at boot.
func AcceptedTiers() []string {
	accepted := slices.Clone(KnownTiers)
	for _, extra := range extraTiers() {
		if tierName.MatchString(extra) && !slices.Contains(accepted, extra) {
			accepted = append(accepted, extra)
		}
	}
	return accepted
}

// CheckExtraTiers validates EnvExtraTiers for the server to run at boot
// ([pts] #449, ENG's guard). It returns the tiers it adds beyond KnownTiers,
// for the boot log, or an error naming the first malformed entry, so a typo
// stops the server loudly instead of quietly adding a tier no agent serves.
func CheckExtraTiers() ([]string, error) {
	var added []string
	for _, extra := range extraTiers() {
		if !tierName.MatchString(extra) {
			return nil, fmt.Errorf("%s: %q is not a tier name (lower-case letters, digits and inner hyphens)", EnvExtraTiers, extra)
		}
		if !slices.Contains(KnownTiers, extra) && !slices.Contains(added, extra) {
			added = append(added, extra)
		}
	}
	return added, nil
}
