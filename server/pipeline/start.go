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

	"github.com/rs/zerolog/log"

	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline/stepbuilder"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
)

// start a pipeline, make sure it was stored persistent in the store before.
func start(ctx context.Context, forge forge.Forge, store store.Store, activePipeline *model.Pipeline, user *model.User, repo *model.Repo, pipelineItems []*stepbuilder.Item) (*model.Pipeline, error) {
	// call to cancel previous pipelines if needed
	if err := cancelPreviousPipelines(ctx, forge, store, activePipeline, repo, user); err != nil {
		// should be not breaking
		log.Error().Err(err).Msg("failed to cancel previous pipelines")
	}

	publishPipeline(ctx, forge, activePipeline, repo, user)

	if err := queuePipeline(ctx, repo, activePipeline.Event == model.EventTag, pipelineItems); err != nil {
		log.Error().Err(err).Msg("queuePipeline")
		return nil, err
	}

	// [pts] #447: with every workflow satisfied nothing was queued, so nothing
	// would ever finish the pipeline. Finish it now.
	if allSatisfied(activePipeline.Workflows) {
		return finishSatisfied(ctx, forge, store, activePipeline, repo, user)
	}

	return activePipeline, nil
}

// prepareStart persists the workflows so the rest of Create() has stable
// state to act on. It deliberately does NOT call publishPipeline here —
// publishPipeline triggers forge.Status (synchronous network call) which
// must run AFTER updatePipelinePending in Create() so a slow forge can't
// strand the pipeline at status=created (#30). publishPipeline runs once
// later, inside start().
func prepareStart(ctx context.Context, forge forge.Forge, store store.Store, activePipeline *model.Pipeline, user *model.User, repo *model.Repo) error {
	// [pts] #447: workflows the config service claimed as already run on this
	// tree, and that the server proved, are stored as success and never queued.
	applySatisfied(ctx, forge, store, repo, user, activePipeline)
	if err := store.WorkflowsCreate(activePipeline.Workflows); err != nil {
		log.Error().Err(err).Str("repo", repo.FullName).Msgf("error persisting steps for %s#%d", repo.FullName, activePipeline.Number)
		return err
	}
	return nil
}

func publishPipeline(ctx context.Context, forge forge.Forge, pipeline *model.Pipeline, repo *model.Repo, repoUser *model.User) {
	publishToTopic(pipeline, repo)
	updatePipelineStatus(ctx, forge, pipeline, repo, repoUser)
}
