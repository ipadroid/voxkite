package worker

import (
	"context"
	"encoding/json"
	"maps"
	"time"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// MetricsPullTimeout bounds the pull of the process level metrics of a
// worker.
//
// The pull of the metrics must never hold the metrics endpoint of the parent
// process longer than this timeout.
const MetricsPullTimeout = time.Second

// AdaptiveStateMetric is the name of the gauge that holds the state of the
// adaptive slicing state machine.
//
// The name is the one of the embedded mode, so the parent process exposes the
// series of the worker under the same name and with the same labels. The
// name is frozen by the wire contract and by the scheduler; keep it in sync
// with internal/workerhost.
const AdaptiveStateMetric = "voxkite_adaptive_state"

// MetricsPuller pulls the process level metrics of a worker.
//
// The pull is a control command of the wire contract: the parent process
// pulls the metrics of the worker, the worker never pushes them.
type MetricsPuller interface {
	// PullRuntimeMetrics returns the process level metrics of the worker
	// of the current generation.
	//
	// The pull fails when no worker is connected, when the worker does
	// not answer in time, when the worker answers with an error and when
	// the answer belongs to another generation.
	PullRuntimeMetrics(ctx context.Context) (protocol.RuntimeMetricsPayload, error)
}

// MetricsPuller is implemented by the runtime and by the service.
var (
	_ MetricsPuller = (*Runtime)(nil)
	_ MetricsPuller = (*ServiceRuntime)(nil)
)

// PullRuntimeMetrics asks the worker of the connection for its process level
// metrics.
//
// The answer of the worker must carry the generation of the connection: an
// answer of another generation belongs to an older worker and is dropped.
//
// The pull is bounded by the deadline of the context and by
// MetricsPullTimeout.
func (r *Runtime) PullRuntimeMetrics(ctx context.Context) (protocol.RuntimeMetricsPayload, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, MetricsPullTimeout)
	defer cancel()

	client, generation, err := r.ready()
	if err != nil {
		return protocol.RuntimeMetricsPayload{}, err
	}
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeMetrics, nil)
	if err != nil {
		return protocol.RuntimeMetricsPayload{}, err
	}
	env.RequestID = client.NextRequestID()
	env.Generation = generation

	reply, err := client.Call(ctx, env)
	if err != nil {
		return protocol.RuntimeMetricsPayload{}, err
	}
	if reply.Type != protocol.TypeResponse {
		return protocol.RuntimeMetricsPayload{}, speech.NewError(speech.CodeInternal,
			"worker: the worker answered the runtime metrics with %q", reply.Type)
	}
	if reply.Generation != generation {
		return protocol.RuntimeMetricsPayload{}, speech.NewError(speech.CodeUnavailable,
			"worker: the runtime metrics carry the generation %d, want %d", reply.Generation, generation)
	}
	var response protocol.ResponsePayload
	if err := reply.DecodePayload(&response); err != nil {
		return protocol.RuntimeMetricsPayload{}, speech.WrapError(speech.CodeInvalidArgument, err,
			"worker: the answer of the runtime metrics is malformed")
	}
	var payload protocol.RuntimeMetricsPayload
	if len(response.Result) > 0 {
		if err := json.Unmarshal(response.Result, &payload); err != nil {
			return protocol.RuntimeMetricsPayload{}, speech.WrapError(speech.CodeInvalidArgument, err,
				"worker: the result of the runtime metrics is malformed")
		}
	}
	return payload, nil
}

// PullRuntimeMetrics asks the worker of the current generation for its
// process level metrics.
//
// The pull of the current generation is the only one that counts: the
// answer of an older worker is dropped, so the parent process never exposes
// the state of a worker that it lost.
func (s *ServiceRuntime) PullRuntimeMetrics(ctx context.Context) (protocol.RuntimeMetricsPayload, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, MetricsPullTimeout)
	defer cancel()

	current, err := s.get(ctx)
	if err != nil {
		return protocol.RuntimeMetricsPayload{}, err
	}
	s.mu.Lock()
	client, generation, ok := s.metricsConnection(current)
	if err := ctx.Err(); err != nil {
		s.mu.Unlock()
		return protocol.RuntimeMetricsPayload{}, contextError(err)
	}
	if !ok {
		s.mu.Unlock()
		return protocol.RuntimeMetricsPayload{}, speech.NewError(speech.CodeUnavailable, "worker: metrics connection is unavailable")
	}
	if s.metricsRuntime == current && s.metricsClient == client && s.metricsGeneration == generation && time.Now().Before(s.metricsExpires) {
		payload := cloneMetrics(s.metricsPayload)
		s.mu.Unlock()
		return payload, nil
	}
	if s.metricsInFlight {
		s.mu.Unlock()
		return protocol.RuntimeMetricsPayload{}, speech.NewError(speech.CodeUnavailable, "worker: metrics pull already in progress")
	}
	s.metricsInFlight = true
	s.mu.Unlock()

	payload, err := current.PullRuntimeMetrics(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metricsInFlight = false
	if err != nil {
		return protocol.RuntimeMetricsPayload{}, err
	}
	if err := ctx.Err(); err != nil {
		return protocol.RuntimeMetricsPayload{}, contextError(err)
	}
	latestClient, latestGeneration, ok := s.metricsConnection(current)
	if !ok || latestClient != client || latestGeneration != generation {
		return protocol.RuntimeMetricsPayload{}, speech.NewError(speech.CodeUnavailable, "worker: metrics connection changed during pull")
	}
	s.metricsRuntime, s.metricsClient, s.metricsGeneration = current, client, generation
	s.metricsPayload = cloneMetrics(payload)
	s.metricsExpires = time.Now().Add(time.Second)
	return cloneMetrics(payload), nil
}

// metricsConnection checks the service and connection while s.mu is held.
func (s *ServiceRuntime) metricsConnection(current *Runtime) (*Client, uint64, bool) {
	state, generation := s.snapshot()
	if s.closed || !s.started || state != StateReady || s.current != current || s.generation != generation {
		return nil, 0, false
	}
	client, runtimeGeneration, err := current.ready()
	if err != nil || runtimeGeneration != generation || client.Err() != nil {
		return nil, 0, false
	}
	select {
	case <-client.Done():
		return nil, 0, false
	default:
	}
	return client, generation, true
}

func cloneMetrics(payload protocol.RuntimeMetricsPayload) protocol.RuntimeMetricsPayload {
	if payload.AdaptiveState != nil {
		state := *payload.AdaptiveState
		payload.AdaptiveState = &state
	}
	if payload.AudioBudget != nil {
		budget := *payload.AudioBudget
		budget.ByCategory = maps.Clone(budget.ByCategory)
		payload.AudioBudget = &budget
	}
	return payload
}

// AdaptiveStateRegistry returns a registry that holds only the gauge of the
// adaptive slicing state machine.
//
// The registry is a mirror of the series of the worker: the parent process
// must not write the series of the worker into its own registry, because a
// registry cannot delete a series and the parent process would expose a
// stale state after a failed pull.
func AdaptiveStateRegistry(state int) *observability.Registry {
	registry := &observability.Registry{}
	registry.Gauge(AdaptiveStateMetric).Set(float64(state))
	return registry
}
