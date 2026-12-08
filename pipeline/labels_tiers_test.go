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
