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
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"go.woodpecker-ci.org/woodpecker/v3/server"
	"go.woodpecker-ci.org/woodpecker/v3/server/forge"
	forge_mocks "go.woodpecker-ci.org/woodpecker/v3/server/forge/mocks"
	forge_types "go.woodpecker-ci.org/woodpecker/v3/server/forge/types"
	"go.woodpecker-ci.org/woodpecker/v3/server/model"
	"go.woodpecker-ci.org/woodpecker/v3/server/pubsub"
	"go.woodpecker-ci.org/woodpecker/v3/server/queue"
	config_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/config/mocks"
	manager_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/mocks"
	registry_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/registry/mocks"
	secret_mocks "go.woodpecker-ci.org/woodpecker/v3/server/services/secret/mocks"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/store/datastore"
	store_mocks "go.woodpecker-ci.org/woodpecker/v3/server/store/mocks"
)

const restartYAML = "when:\n  - event: manual\nsteps:\n  - name: build\n    image: alpine\n    commands: [\"true\"]\n"

// restartEnv wires the services Restart reaches: a mock forge and manager,
// a config service that hands the stored files back, and a memory queue.
func restartEnv(t *testing.T, fetchErr error) (*forge_mocks.MockForge, *manager_mocks.MockManager) {
	t.Helper()
	return restartEnvFiles(t, nil, fetchErr)
}

// restartEnvFiles is restartEnv with a config service that returns files
// instead of the stored ones, when files is not nil.
func restartEnvFiles(t *testing.T, files []*forge_types.FileMeta, fetchErr error) (*forge_mocks.MockForge, *manager_mocks.MockManager) {
	t.Helper()
	fg := forge_mocks.NewMockForge(t)
	manager := manager_mocks.NewMockManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	prevM, prevQ, prevPS := server.Config.Services.Manager, server.Config.Services.Queue, server.Config.Services.Pubsub
	server.Config.Services.Manager, server.Config.Services.Queue, server.Config.Services.Pubsub = manager, queue.NewMemoryQueue(ctx), pubsub.New()
	t.Cleanup(func() {
		server.Config.Services.Manager, server.Config.Services.Queue, server.Config.Services.Pubsub = prevM, prevQ, prevPS
	})
	manager.On("ForgeFromRepo", mock.Anything).Return(fg, nil).Maybe()
	configs := config_mocks.NewMockService(t)
	configs.On("Fetch", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything, true).
		Return(func(_ context.Context, _ forge.Forge, _ *model.User, _ *model.Repo, _ *model.Pipeline, old []*forge_types.FileMeta, _ bool) ([]*forge_types.FileMeta, error) {
			if files != nil {
				return files, fetchErr
			}
			return old, fetchErr
		}).Maybe()
	manager.On("ConfigServiceFromRepo", mock.Anything).Return(configs).Maybe()
	return fg, manager
}

func realRestartStore(t *testing.T) store.Store {
	t.Helper()
	s, err := datastore.NewEngine(&store.Opts{Driver: "sqlite3", Config: filepath.Join(t.TempDir(), "wp.sqlite")})
	require.NoError(t, err)
	require.NoError(t, s.Migrate(context.Background(), true))
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// startable mocks what parsing and starting a restarted pipeline reach.
func startable(t *testing.T, files []*forge_types.FileMeta) {
	t.Helper()
	startableWith(t, files, nil)
}

// startableWith is startable with a config service that also returns fetchErr.
func startableWith(t *testing.T, files []*forge_types.FileMeta, fetchErr error) {
	t.Helper()
	fg, manager := restartEnvFiles(t, files, fetchErr)
	fg.On("Netrc", mock.Anything, mock.Anything).Return(&model.Netrc{}, nil).Maybe()
	fg.On("Name").Return("github").Maybe()
	fg.On("URL").Return("https://github.com").Maybe()
	fg.On("Status", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
	secrets := secret_mocks.NewMockService(t)
	secrets.On("SecretListPipeline", mock.Anything, mock.Anything).Return(nil, nil).Maybe()
	manager.On("SecretServiceFromRepo", mock.Anything).Return(secrets).Maybe()
	registries := registry_mocks.NewMockService(t)
	registries.On("RegistryListPipeline", mock.Anything, mock.Anything, mock.Anything).Return(nil, nil).Maybe()
	manager.On("RegistryServiceFromRepo", mock.Anything).Return(registries).Maybe()
	manager.On("EnvironmentService").Return(nil).Maybe()
}

// seedCancelled stores a cancelled pipeline, with its config linked when
// yaml is not empty.
func seedCancelled(t *testing.T, s store.Store, yaml string) (*model.User, *model.Repo, *model.Pipeline) {
	t.Helper()
	user := &model.User{Login: "owner", ForgeRemoteID: "1"}
	require.NoError(t, s.CreateUser(user))
	repo := &model.Repo{ForgeRemoteID: "1", Owner: "org", Name: "fork", FullName: "org/fork", IsActive: true, UserID: user.ID}
	require.NoError(t, s.CreateRepo(repo))
	old := &model.Pipeline{
		RepoID: repo.ID, Event: model.EventManual, Branch: "main", Status: model.StatusKilled, KillReason: "user_initiated",
		CancelInfo: &model.CancelInfo{CanceledByUser: "ops", KillHandlers: []int64{3}},
	}
	require.NoError(t, s.CreatePipeline(old))
	if yaml != "" {
		conf, err := s.ConfigPersist(&model.Config{RepoID: repo.ID, Name: ".woodpecker/build.yaml", Data: []byte(yaml)})
		require.NoError(t, err)
		require.NoError(t, s.PipelineConfigCreate(&model.PipelineConfig{ConfigID: conf.ID, PipelineID: old.ID}))
	}
	return user, repo, old
}

// #443, end to end on a real database: restarting a cancelled pipeline gives a
// new run that carries none of the old run's cancel, so it can end success.
func TestRestart_TheNewRunDoesNotInheritTheCancel(t *testing.T) {
	startable(t, nil)
	s := realRestartStore(t)
	user, repo, old := seedCancelled(t, s, restartYAML)

	got, err := Restart(context.Background(), s, old, user, repo, nil)
	require.NoError(t, err)
	stored, err := s.GetPipeline(got.ID)
	require.NoError(t, err)
	assert.NotEqual(t, old.ID, stored.ID)
	assert.Nil(t, stored.CancelInfo, "the new run has no cancel of its own")
	assert.Empty(t, stored.KillReason)
	assert.Equal(t, model.StatusSuccess, FinalPipelineStatus(&model.Pipeline{CancelInfo: stored.CancelInfo,
		Workflows: []*model.Workflow{{ID: 1, State: model.StatusSuccess}}}), "so a clean restart can end success")
	kept, err := s.GetPipeline(old.ID)
	require.NoError(t, err)
	assert.Equal(t, "ops", kept.CancelInfo.CanceledByUser, "the old run keeps its record")
}

// #456: a restart's variables are not part of the run's record, so the record
// keeps their names, for that restart alone, and never a value.
func TestRestart_RecordsTheNamesOfItsOwnVariables(t *testing.T) {
	startable(t, nil)
	s := realRestartStore(t)
	user, repo, old := seedCancelled(t, s, restartYAML)
	restart := func(from *model.Pipeline, variables map[string]string) *model.Pipeline {
		got, err := Restart(context.Background(), s, from, user, repo, variables)
		require.NoError(t, err)
		stored, err := s.GetPipeline(got.ID)
		require.NoError(t, err)
		return stored
	}

	first := restart(old, map[string]string{"B": "the-value", "A": "the-value"})
	assert.Equal(t, []string{"A", "B"}, first.RestartVariables)
	second := restart(first, map[string]string{"C": "1"})
	assert.Equal(t, []string{"C"}, second.RestartVariables, "only its own")
	assert.Empty(t, restart(second, nil).RestartVariables)
}

// #36: with no linked config, the files fetched from the forge are saved and
// linked to the new run.
func TestRestart_LinksRecoveredConfigs(t *testing.T) {
	startable(t, []*forge_types.FileMeta{{Name: ".woodpecker/build.yaml", Data: []byte(restartYAML)}})
	s := realRestartStore(t)
	user, repo, old := seedCancelled(t, s, "")

	got, err := Restart(context.Background(), s, old, user, repo, nil)
	require.NoError(t, err)
	linked, err := s.ConfigsForPipeline(got.ID)
	require.NoError(t, err)
	assert.Len(t, linked, 1)
}

// #447: a config service that is down hands back the stored config with its
// error. A restart then runs that config instead of failing.
func TestRestart_ConfigServiceDownRunsTheStoredConfig(t *testing.T) {
	startableWith(t, nil, errors.New("service down"))
	s := realRestartStore(t)
	user, repo, old := seedCancelled(t, s, restartYAML)

	got, err := Restart(context.Background(), s, old, user, repo, nil)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.NotEqual(t, old.ID, got.ID)
}

// noWorkflows is a real store that cannot save workflows.
type noWorkflows struct{ store.Store }

func (noWorkflows) WorkflowsCreate([]*model.Workflow) error { return errors.New("db") }

func TestRestart_ParseAndPrepareFailuresAreErrors(t *testing.T) {
	t.Run("unparsable config", func(t *testing.T) {
		startable(t, nil)
		s := realRestartStore(t)
		user, repo, old := seedCancelled(t, s, "steps: [")
		_, err := Restart(context.Background(), s, old, user, repo, nil)
		assert.ErrorContains(t, err, "failure to createPipelineItems")
	})
	t.Run("workflows not saved", func(t *testing.T) {
		startable(t, nil)
		s := realRestartStore(t)
		user, repo, old := seedCancelled(t, s, restartYAML)
		_, err := Restart(context.Background(), noWorkflows{s}, old, user, repo, nil)
		assert.ErrorContains(t, err, "failure to prepare pipeline")
	})
}

// Each early exit of Restart returns an error and starts nothing.
func TestRestart_FailuresStartNothing(t *testing.T) {
	repo := &model.Repo{ID: 1, FullName: "org/fork"}
	user := &model.User{ID: 1}
	old := func() *model.Pipeline { return &model.Pipeline{ID: 5, Number: 5, Status: model.StatusKilled} }
	conf := []*model.Config{{ID: 9, Name: "a.yaml", Data: []byte(restartYAML)}}

	t.Run("no forge", func(t *testing.T) {
		manager := manager_mocks.NewMockManager(t)
		prev := server.Config.Services.Manager
		server.Config.Services.Manager = manager
		t.Cleanup(func() { server.Config.Services.Manager = prev })
		manager.On("ForgeFromRepo", repo).Return(nil, errors.New("gone"))
		_, err := Restart(context.Background(), store_mocks.NewMockStore(t), old(), user, repo, nil)
		assert.ErrorContains(t, err, "failure to load forge")
	})
	t.Run("blocked", func(t *testing.T) {
		restartEnv(t, nil)
		pl := old()
		pl.Status = model.StatusBlocked
		_, err := Restart(context.Background(), store_mocks.NewMockStore(t), pl, user, repo, nil)
		assert.ErrorContains(t, err, "status blocked")
	})
	t.Run("configs unreadable", func(t *testing.T) {
		restartEnv(t, nil)
		s := store_mocks.NewMockStore(t)
		s.On("ConfigsForPipeline", int64(5)).Return(nil, errors.New("db"))
		_, err := Restart(context.Background(), s, old(), user, repo, nil)
		assert.ErrorContains(t, err, "failure to get pipeline config")
	})
	t.Run("fetch fails with nothing to fall back to", func(t *testing.T) {
		restartEnvFiles(t, []*forge_types.FileMeta{}, errors.New("service down"))
		s := store_mocks.NewMockStore(t)
		s.On("ConfigsForPipeline", int64(5)).Return(conf, nil)
		_, err := Restart(context.Background(), s, old(), user, repo, nil)
		assert.ErrorContains(t, err, "On fetching external pipeline config")
	})
	t.Run("save fails", func(t *testing.T) {
		restartEnv(t, nil)
		s := store_mocks.NewMockStore(t)
		s.On("ConfigsForPipeline", int64(5)).Return(conf, nil)
		s.On("CreatePipeline", mock.Anything).Return(errors.New("db"))
		_, err := Restart(context.Background(), s, old(), user, repo, nil)
		assert.ErrorContains(t, err, "failure to save pipeline")
	})
	t.Run("link fails", func(t *testing.T) {
		restartEnv(t, nil)
		s := store_mocks.NewMockStore(t)
		s.On("ConfigsForPipeline", int64(5)).Return(conf, nil)
		s.On("CreatePipeline", mock.Anything).Return(nil)
		s.On("PipelineConfigCreate", mock.Anything).Return(errors.New("db"))
		_, err := Restart(context.Background(), s, old(), user, repo, nil)
		assert.ErrorContains(t, err, "failure to persist pipeline config")
	})
	t.Run("recover fails", func(t *testing.T) {
		restartEnvFiles(t, []*forge_types.FileMeta{{Name: "a.yaml", Data: []byte(restartYAML)}}, nil)
		s := store_mocks.NewMockStore(t)
		s.On("ConfigsForPipeline", int64(5)).Return(nil, nil)
		s.On("CreatePipeline", mock.Anything).Return(nil)
		s.On("ConfigPersist", mock.Anything).Return(nil, errors.New("db"))
		_, err := Restart(context.Background(), s, old(), user, repo, nil)
		assert.ErrorContains(t, err, "failure to recover config")
	})
	t.Run("no definition anywhere", func(t *testing.T) {
		fg, _ := restartEnvFiles(t, []*forge_types.FileMeta{}, nil)
		fg.On("Status", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything).Return(nil).Maybe()
		s := store_mocks.NewMockStore(t)
		s.On("ConfigsForPipeline", int64(5)).Return(nil, nil)
		s.On("CreatePipeline", mock.Anything).Return(nil)
		s.On("UpdatePipeline", mock.Anything).Return(nil)
		got, err := Restart(context.Background(), s, old(), user, repo, nil)
		require.NoError(t, err)
		assert.Equal(t, model.StatusError, got.Status)
	})
	t.Run("no definition and the error status cannot be saved", func(t *testing.T) {
		restartEnvFiles(t, []*forge_types.FileMeta{}, nil)
		s := store_mocks.NewMockStore(t)
		s.On("ConfigsForPipeline", int64(5)).Return(nil, nil)
		s.On("CreatePipeline", mock.Anything).Return(nil)
		s.On("UpdatePipeline", mock.Anything).Return(errors.New("db"))
		_, err := Restart(context.Background(), s, old(), user, repo, nil)
		require.NoError(t, err)
	})
}
