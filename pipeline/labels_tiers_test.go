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
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func tier(t string) map[string]string { return map[string]string{LabelFilterTier: t} }

// #449: the scaler's hm2 class is live, and a pipeline routed to it was refused.
func TestValidateLabelCombination_HM2IsKnown(t *testing.T) {
	t.Setenv(EnvExtraTiers, "")
	assert.NoError(t, ValidateLabelCombination(tier("hm2")))
}

// #449: a new class is server config, not a fork release. The env adds tiers;
// it never takes a built-in one away.
func TestValidateLabelCombination_ExtraTiersComeFromTheEnv(t *testing.T) {
	t.Setenv(EnvExtraTiers, "")
	require.Error(t, ValidateLabelCombination(tier("std2")), "unknown without the env")

	t.Setenv(EnvExtraTiers, " std2 ,, hc8 ,")
	assert.NoError(t, ValidateLabelCombination(tier("std2")))
	assert.NoError(t, ValidateLabelCombination(tier("hc8")))
	assert.Error(t, ValidateLabelCombination(tier("rel2")), "only what the env lists")
	for _, builtIn := range KnownTiers {
		assert.NoError(t, ValidateLabelCombination(tier(builtIn)), "built-in %q stays accepted", builtIn)
	}

	err := ValidateLabelCombination(tier("rel2"))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "std2", "the refusal lists the extras it accepts")
	assert.Contains(t, err.Error(), "hc8")
	assert.NotContains(t, err.Error(), ", ,", "empty entries are dropped")
}

func TestAcceptedTiers_NoDuplicates(t *testing.T) {
	t.Setenv(EnvExtraTiers, "spot,hm2,std2,std2")
	assert.Equal(t, append(append([]string{}, KnownTiers...), "std2"), AcceptedTiers())
}

// ENG's guard on #449: a malformed WOODPECKER_EXTRA_TIERS value is refused at
// boot, loudly, rather than quietly adding a tier no agent will ever serve.
// A well-formed list is returned so the server can log it.
func TestCheckExtraTiers(t *testing.T) {
	for _, tc := range []struct {
		env     string
		want    []string
		wantErr string
	}{
		{"", nil, ""},
		{" std2 , hc8 ,,", []string{"std2", "hc8"}, ""},
		{"rel-2", []string{"rel-2"}, ""},
		{"hm2", nil, ""}, // already built in: nothing extra
		{"std 2", nil, `"std 2"`},
		{"Std2", nil, `"Std2"`},
		{"std2;hc8", nil, `"std2;hc8"`},
		{"-std2", nil, `"-std2"`},
	} {
		t.Run(tc.env, func(t *testing.T) {
			t.Setenv(EnvExtraTiers, tc.env)
			got, err := CheckExtraTiers()
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Contains(t, err.Error(), EnvExtraTiers)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

// At runtime a malformed entry is never accepted, so even a server started
// without the boot check cannot route to it.
func TestAcceptedTiers_SkipsMalformedEntries(t *testing.T) {
	t.Setenv(EnvExtraTiers, "std2,bad tier,Up")
	accepted := AcceptedTiers()
	assert.Contains(t, accepted, "std2")
	assert.NotContains(t, accepted, "bad tier")
	assert.NotContains(t, accepted, "Up")
}
