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

package grpc

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	prometheus_auto "github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcMetadata "google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"go.woodpecker-ci.org/woodpecker/v3/rpc"
	"go.woodpecker-ci.org/woodpecker/v3/rpc/proto"
	"go.woodpecker-ci.org/woodpecker/v3/server/logging"
	"go.woodpecker-ci.org/woodpecker/v3/server/pipeline"
	"go.woodpecker-ci.org/woodpecker/v3/server/pubsub"
	"go.woodpecker-ci.org/woodpecker/v3/server/queue"
	"go.woodpecker-ci.org/woodpecker/v3/server/reservedagent"
	"go.woodpecker-ci.org/woodpecker/v3/server/store"
	"go.woodpecker-ci.org/woodpecker/v3/server/workflowtoken"
	"go.woodpecker-ci.org/woodpecker/v3/version"
)

// WoodpeckerServer is a grpc server implementation.
type WoodpeckerServer struct {
	proto.UnimplementedWoodpeckerServer
	// peer is a pointer (not a value) so the single NewRPC() instance is shared
	// rather than copied — required since RPC now carries a sync.Mutex guarding
	// the #275 self-heal budget; copying it would split the lock and the map.
	peer *RPC
}

// NewRPC creates the business logic peer for both gRPC and WebSocket transports.
func NewRPC(queue queue.Queue, logger logging.Log, pubsub *pubsub.Publisher, store store.Store) *RPC {
	pipelineTime := prometheus_auto.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "woodpecker",
		Name:      "pipeline_time",
		Help:      "Pipeline time.",
	}, []string{"repo", "branch", "status", "pipeline"})
	pipelineCount := prometheus_auto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "woodpecker",
		Name:      "pipeline_count",
		Help:      "Pipeline count.",
	}, []string{"repo", "branch", "status", "pipeline"})
	// #31: Counts agent RPC updates rejected because the step is already in a
	// terminal state server-side. Spike correlates with server-side state
	// divergence (e.g. boot-time orphans not yet caught by ReconcileOrphaned).
	// Steady-state should be near zero; non-zero rate is an alarm.
	rpcUpdateRejectedTotal := prometheus_auto.NewCounter(prometheus.CounterOpts{
		Namespace: "woodpecker",
		Name:      "rpc_update_to_terminal_step_total",
		Help:      "Agent RPC step-status updates rejected because the step is already in a terminal state server-side (#31). Indicator of agent ↔ server state divergence.",
	})
	// ci_* aliases (#226) — dual-emit so Grafana dashboards can query either prefix.
	ciPipelineTime := prometheus_auto.NewGaugeVec(prometheus.GaugeOpts{
		Namespace: "ci",
		Name:      "pipeline_time",
		Help:      "Pipeline time (ci_* alias for woodpecker_pipeline_time, #226).",
	}, []string{"repo", "branch", "status", "pipeline"})
	ciPipelineCount := prometheus_auto.NewCounterVec(prometheus.CounterOpts{
		Namespace: "ci",
		Name:      "pipeline_count",
		Help:      "Pipeline count (ci_* alias for woodpecker_pipeline_count, #226).",
	}, []string{"repo", "branch", "status", "pipeline"})
	ciRPCUpdateRejectedTotal := prometheus_auto.NewCounter(prometheus.CounterOpts{
		Namespace: "ci",
		Name:      "rpc_update_to_terminal_step_total",
		Help:      "Agent RPC step-status updates rejected because the step is already in a terminal state server-side (ci_* alias for woodpecker_rpc_update_to_terminal_step_total, #226).",
	})
	return &RPC{
		store:                    store,
		queue:                    queue,
		pubsub:                   pubsub,
		logger:                   logger,
		pipelineTime:             pipelineTime,
		pipelineCount:            pipelineCount,
		rpcUpdateRejectedTotal:   rpcUpdateRejectedTotal,
		ciPipelineTime:           ciPipelineTime,
		ciPipelineCount:          ciPipelineCount,
		ciRPCUpdateRejectedTotal: ciRPCUpdateRejectedTotal,
		deployPatterns:           loadDeployPatterns(),
		noScheduleOverrideLabel:  loadNoScheduleOverrideLabel(),
		preemptRequeues:          make(map[int64]int),     // #275 self-heal budget
		workflowTokens:           workflowtoken.FromEnv(), // #456, off unless configured
		reserved:                 reservedagent.FromEnv(), // #463, none unless configured
	}
}

// NewWoodpeckerServer wraps an existing RPC peer as a gRPC server.
// Use NewRPC() first to create the shared peer, then pass it here.
func NewWoodpeckerServer(peer *RPC) proto.WoodpeckerServer {
	return &WoodpeckerServer{peer: peer}
}

// loadDeployPatterns reads WOODPECKER_DEPLOY_PATTERNS env var.
// Default: deploy,version-bump,sync-back. Set to empty to disable.
func loadDeployPatterns() []string {
	raw := os.Getenv("WOODPECKER_DEPLOY_PATTERNS")
	if raw == "" {
		return []string{"deploy", "version-bump", "sync-back"}
	}
	if raw == "none" {
		return nil
	}
	var patterns []string
	for _, p := range strings.Split(raw, ",") {
		p = strings.TrimSpace(p)
		if p != "" {
			patterns = append(patterns, p)
		}
	}
	if len(patterns) > 0 {
		log.Info().Msgf("Deploy auto-routing patterns: %v", patterns)
	}
	return patterns
}

// loadNoScheduleOverrideLabel reads WOODPECKER_NO_SCHEDULE_OVERRIDE_LABEL env var.
// Default: "backend". This is the task label key that, when it exactly matches an
// agent's own custom label of the same key, lets a task bypass that agent's
// NoSchedule cordon (#305) -- e.g. a task requiring `backend: local-d3ci42` can
// still dispatch to an agent named that, even while NoSchedule=true blocks every
// other (untargeted) task. Set to empty to disable the override entirely (restore
// the pre-#305 behavior: NoSchedule blocks unconditionally).
func loadNoScheduleOverrideLabel() string {
	if raw, ok := os.LookupEnv("WOODPECKER_NO_SCHEDULE_OVERRIDE_LABEL"); ok {
		return strings.TrimSpace(raw)
	}
	return "backend"
}

// Version returns the server- & grpc-version.
func (s *WoodpeckerServer) Version(_ context.Context, _ *proto.Empty) (*proto.VersionResponse, error) {
	return &proto.VersionResponse{
		GrpcVersion:   proto.Version,
		ServerVersion: version.String(),
	}, nil
}

// Next blocks until it provides the next workflow to execute from the queue.
func (s *WoodpeckerServer) Next(c context.Context, req *proto.NextRequest) (*proto.NextResponse, error) {
	filter := rpc.Filter{
		Labels: req.GetFilter().GetLabels(),
	}

	res := new(proto.NextResponse)
	pipeline, err := s.peer.Next(c, filter)
	if err != nil || pipeline == nil {
		return res, err
	}

	res.Workflow = new(proto.Workflow)
	res.Workflow.Id = pipeline.ID
	res.Workflow.Timeout = pipeline.Timeout
	res.Workflow.Payload, err = json.Marshal(pipeline.Config)

	return res, err
}

// Init let agent signals to server the workflow is initialized.
func (s *WoodpeckerServer) Init(c context.Context, req *proto.InitRequest) (*proto.Empty, error) {
	state := rpc.WorkflowState{
		Started:  req.GetState().GetStarted(),
		Finished: req.GetState().GetFinished(),
		Error:    req.GetState().GetError(),
	}
	res := new(proto.Empty)
	err := s.peer.Init(c, req.GetId(), state)
	return res, err
}

// Update let agent updates the step state at the server.
func (s *WoodpeckerServer) Update(c context.Context, req *proto.UpdateRequest) (*proto.Empty, error) {
	state := rpc.StepState{
		StepUUID: req.GetState().GetStepUuid(),
		Started:  req.GetState().GetStarted(),
		Finished: req.GetState().GetFinished(),
		Exited:   req.GetState().GetExited(),
		Error:    req.GetState().GetError(),
		ExitCode: int(req.GetState().GetExitCode()),
		Canceled: req.GetState().GetCanceled(),
	}
	res := new(proto.Empty)
	err := s.peer.Update(c, req.GetId(), state)
	// #31: translate the terminal-step rejection into a gRPC FailedPrecondition
	// so the agent can react (stop sending updates for abandoned work) rather
	// than treating it like a generic unknown error and retrying. Other errors
	// pass through unchanged (they are typically transient store errors).
	if err != nil && errors.Is(err, pipeline.ErrStepUpdateRejectedTerminal) {
		setStepStateTrailer(c, err)
		return res, status.Error(codes.FailedPrecondition, err.Error())
	}
	return res, err
}

// setStepStateTrailer forwards a terminal rejection's step state in the
// response trailer, so a gRPC agent can tell work the server abandoned (killed,
// canceled) from a final result it already recorded, as a WS agent can (#397).
func setStepStateTrailer(c context.Context, err error) {
	var terr *pipeline.StepTerminalError
	if !errors.As(err, &terr) {
		return
	}
	if serr := grpc.SetTrailer(c, grpcMetadata.Pairs(rpc.StepStateMetadataKey, string(terr.State))); serr != nil {
		log.Warn().Err(serr).Msg("grpc update: could not attach the step state to a terminal rejection")
	}
}

// Done let agent signal to server the workflow has stopped.
func (s *WoodpeckerServer) Done(c context.Context, req *proto.DoneRequest) (*proto.Empty, error) {
	state := rpc.WorkflowState{
		Started:  req.GetState().GetStarted(),
		Finished: req.GetState().GetFinished(),
		Error:    req.GetState().GetError(),
		Canceled: req.GetState().GetCanceled(),
	}
	res := new(proto.Empty)
	err := s.peer.Done(c, req.GetId(), state)
	return res, err
}

// Wait blocks until the workflow is complete.
// Also signals via err if workflow got canceled.
func (s *WoodpeckerServer) Wait(c context.Context, req *proto.WaitRequest) (*proto.WaitResponse, error) {
	res := new(proto.WaitResponse)
	canceled, err := s.peer.Wait(c, req.GetId())
	res.Canceled = canceled
	return res, err
}

// Extend extends the workflow deadline.
func (s *WoodpeckerServer) Extend(c context.Context, req *proto.ExtendRequest) (*proto.Empty, error) {
	res := new(proto.Empty)
	err := s.peer.Extend(c, req.GetId())
	return res, err
}

func (s *WoodpeckerServer) Log(c context.Context, req *proto.LogRequest) (*proto.Empty, error) {
	var (
		entries  []*rpc.LogEntry
		stepUUID string
	)

	write := func() error {
		if len(entries) > 0 {
			if err := s.peer.Log(c, stepUUID, entries); err != nil {
				log.Error().Err(err).Msg("could not write log entries")
				return err
			}
		}
		return nil
	}

	for _, reqEntry := range req.GetLogEntries() {
		entry := &rpc.LogEntry{
			Data:     reqEntry.GetData(),
			Line:     int(reqEntry.GetLine()),
			Time:     reqEntry.GetTime(),
			StepUUID: reqEntry.GetStepUuid(),
			Type:     int(reqEntry.GetType()),
		}
		if entry.StepUUID != stepUUID {
			_ = write()
			stepUUID = entry.StepUUID
			entries = entries[:0]
		}
		entries = append(entries, entry)
	}

	res := new(proto.Empty)
	err := write()
	return res, err
}

// RegisterAgent register our agent to the server.
func (s *WoodpeckerServer) RegisterAgent(c context.Context, req *proto.RegisterAgentRequest) (*proto.RegisterAgentResponse, error) {
	res := new(proto.RegisterAgentResponse)
	agentInfo := req.GetInfo()
	agentID, err := s.peer.RegisterAgent(c, rpc.AgentInfo{
		Version:      agentInfo.GetVersion(),
		Platform:     agentInfo.GetPlatform(),
		Backend:      agentInfo.GetBackend(),
		Capacity:     int(agentInfo.GetCapacity()),
		CustomLabels: agentInfo.GetCustomLabels(),
	})
	res.AgentId = agentID
	return res, err
}

// UnregisterAgent unregister our agent from the server.
func (s *WoodpeckerServer) UnregisterAgent(ctx context.Context, _ *proto.Empty) (*proto.Empty, error) {
	err := s.peer.UnregisterAgent(ctx)
	return new(proto.Empty), err
}

// ReportHealth reports health status of the agent to the server.
func (s *WoodpeckerServer) ReportHealth(c context.Context, req *proto.ReportHealthRequest) (*proto.Empty, error) {
	res := new(proto.Empty)
	err := s.peer.ReportHealth(c, req.GetStatus())
	return res, err
}
