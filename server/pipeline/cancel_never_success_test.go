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

	"go.woodpecker-ci.org/woodpecker/v3/server/model"
)

// #443: a cancel that lands as the last workflow finishes leaves every
// workflow success. The recorded cancel must still decide the final status.
func TestFinalPipelineStatus_RecordedCancelNeverEndsSuccess(t *testing.T) {
	done := func(ci *model.CancelInfo, states ...model.StatusValue) *model.Pipeline {
		pl := &model.Pipeline{CancelInfo: ci}
		for i, s := range states {
			pl.Workflows = append(pl.Workflows, &model.Workflow{ID: int64(i + 1), State: s})
		}
		return pl
	}
	ok := model.StatusSuccess

	assert.Equal(t, model.StatusKilled, FinalPipelineStatus(done(&model.CancelInfo{CanceledByUser: "ops"}, ok, ok, ok)), "user cancel")
	assert.Equal(t, model.StatusKilled, FinalPipelineStatus(done(&model.CancelInfo{CanceledByStep: "s"}, ok)), "step cancel")
	assert.Equal(t, model.StatusKilled, FinalPipelineStatus(done(&model.CancelInfo{}, ok)), "system cancel")
	assert.Equal(t, model.StatusSuperseded, FinalPipelineStatus(done(&model.CancelInfo{SupersededBy: 7}, ok, ok)), "supersede")
	assert.Equal(t, model.StatusKilled, FinalPipelineStatus(done(&model.CancelInfo{CanceledByUser: "ops", KillHandlers: []int64{2}}, ok, ok)),
		"every workflow, the handler included, succeeded")

	// Unchanged: a failure still shows, a running pipeline is still running,
	// and a pipeline nobody cancelled still ends success.
	assert.Equal(t, model.StatusFailure, FinalPipelineStatus(done(&model.CancelInfo{CanceledByUser: "ops"}, ok, model.StatusFailure)))
	assert.Equal(t, model.StatusRunning, FinalPipelineStatus(done(&model.CancelInfo{CanceledByUser: "ops"}, ok, model.StatusRunning)))
	assert.Equal(t, model.StatusSuccess, FinalPipelineStatus(done(nil, ok, ok)))
}

// A restarted pipeline is a new run: it must not inherit the old run's cancel,
// or a clean restart of a cancelled pipeline would end killed.
func TestCreateNewOutOfOld_DropsTheOldCancel(t *testing.T) {
	old := &model.Pipeline{
		ID: 5, Status: model.StatusKilled, KillReason: "user_initiated",
		CancelInfo: &model.CancelInfo{CanceledByUser: "ops", KillHandlers: []int64{9}},
	}
	got := createNewOutOfOld(old)
	assert.Nil(t, got.CancelInfo)
	assert.Empty(t, got.KillReason)
	assert.NotNil(t, old.CancelInfo, "the old run keeps its record")
}
