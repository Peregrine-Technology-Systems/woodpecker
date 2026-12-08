// Copyright 2022 Woodpecker Authors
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
	"context"
	"encoding/json"
	"fmt"
	"maps"

	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline/stepbuilder"
)

func queuePipeline(ctx context.Context, repo *model.Repo, isTagEvent bool, pipelineItems []*stepbuilder.Item) error {
	// [pts] #293 — queuePipeline is the single chokepoint every queueable
	// pipeline passes through (Create, Restart, Approve, and any future path
	// all funnel here via start()). Rewriting the tier HERE — not only in
	// Create() — guarantees no path can enqueue a deploy-class workflow onto a
	// spot agent. Create() still rewrites before validatePipelineLabels to keep
	// the repair-before-validate property (#266); this call is idempotent with it.
	rewritePipelineTier(pipelineItems, isTagEvent)

	var tasks []*model.Task
	for _, item := range pipelineItems {
		// [pts] #447: a satisfied workflow is already success and never runs.
		if item.Workflow.State == model.StatusSkipped || item.Workflow.State == model.StatusSuccess {
			continue
		}
		task := &model.Task{
			ID:         fmt.Sprint(item.Workflow.ID),
			PID:        item.Workflow.PID,
			Name:       item.Workflow.Name,
			Labels:     make(map[string]string),
			PipelineID: item.Workflow.PipelineID,
			RepoID:     repo.ID,
		}
		maps.Copy(task.Labels, item.Labels)
		err := task.ApplyLabelsFromRepo(repo)
		if err != nil {
			return err
		}
		task.Dependencies = getTaskDependencies(item.DependsOn, pipelineItems)
		task.RunOn = item.RunsOn
		task.DepStatus = satisfiedDepStatus(item.DependsOn, pipelineItems)

		task.Data, err = json.Marshal(rpc.Workflow{
			ID:      fmt.Sprint(item.Workflow.ID),
			Config:  item.Config,
			Timeout: repo.Timeout,
		})
		if err != nil {
			return err
		}

		tasks = append(tasks, task)
	}
	return server.Config.Services.Queue.PushAtOnce(ctx, tasks)
}

// satisfiedDepStatus starts a task's dependency status with the success of
// each dependency that was satisfied without running ([pts] #447), which is
// never queued and so would never report.
func satisfiedDepStatus(dependsOn []string, items []*stepbuilder.Item) map[string]model.StatusValue {
	status := make(map[string]model.StatusValue)
	for _, dep := range dependsOn {
		for _, item := range items {
			if item.Workflow.Name == dep && item.Workflow.State == model.StatusSuccess {
				status[fmt.Sprint(item.Workflow.ID)] = model.StatusSuccess
			}
		}
	}
	return status
}

func getTaskDependencies(dependsOn []string, items []*stepbuilder.Item) (taskIDs []string) {
	for _, dep := range dependsOn {
		for _, pipelineItem := range items {
			if pipelineItem.Workflow.Name == dep {
				taskIDs = append(taskIDs, fmt.Sprint(pipelineItem.Workflow.ID))
			}
		}
	}
	return taskIDs
}
