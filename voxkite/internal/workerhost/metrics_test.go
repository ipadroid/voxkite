package workerhost

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// adaptiveStateOf decodes the payload of the answer of the runtime metrics.
func adaptiveStateOf(t *testing.T, env protocol.Envelope) protocol.RuntimeMetricsPayload {
	t.Helper()
	var response protocol.ResponsePayload
	if err := env.DecodePayload(&response); err != nil {
		t.Fatalf("the answer of the runtime metrics cannot be decoded: %v", err)
	}
	if len(response.Result) == 0 {
		t.Fatal("the answer of the runtime metrics carries no result")
	}
	var payload protocol.RuntimeMetricsPayload
	if err := json.Unmarshal(response.Result, &payload); err != nil {
		t.Fatalf("the result of the runtime metrics cannot be decoded: %v", err)
	}
	return payload
}

// TestTheHostAnswersTheStateOfTheAdaptiveMachine checks that the runtime
// metrics command of the peer carries the state of the adaptive slicing state
// machine of the worker.
func TestTheHostAnswersTheStateOfTheAdaptiveMachine(t *testing.T) {
	metrics := observability.NewRegistry()
	metrics.Gauge(AdaptiveStateMetric).Set(2)
	h, _ := newTestHost(t, Options{Metrics: metrics})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 5)

	peer.sendCommand(t, "req-metrics", protocol.CmdRuntimeMetrics, nil, 5)
	env := peer.nextEnvelopeWithRequestID(t, "req-metrics")
	if env.Type != protocol.TypeResponse {
		t.Fatalf("the host answered the runtime metrics with %q, want %q", env.Type, protocol.TypeResponse)
	}
	if env.Generation != 5 {
		t.Fatalf("the answer carries the generation %d, want 5", env.Generation)
	}
	payload := adaptiveStateOf(t, env)
	if payload.AdaptiveState == nil {
		t.Fatal("the answer carries no state of the state machine")
	}
	if *payload.AdaptiveState != 2 {
		t.Fatalf("the answer carries the state %d, want 2", *payload.AdaptiveState)
	}
}

// TestTheHostOmitsTheStateWithoutAStateMachine checks that the answer of the
// runtime metrics omits the state of a worker that holds no state machine.
func TestTheHostOmitsTheStateWithoutAStateMachine(t *testing.T) {
	for _, tc := range []struct {
		name    string
		metrics *observability.Registry
	}{
		{"no registry", nil},
		{"no gauge", observability.NewRegistry()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newTestHost(t, Options{Metrics: tc.metrics})
			peer := startTestHost(t, h)
			peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

			peer.sendCommand(t, "req-metrics", protocol.CmdRuntimeMetrics, nil, 0)
			env := peer.nextEnvelopeWithRequestID(t, "req-metrics")
			if env.Type != protocol.TypeResponse {
				t.Fatalf("the host answered the runtime metrics with %q, want %q", env.Type, protocol.TypeResponse)
			}
			payload := adaptiveStateOf(t, env)
			if payload.AdaptiveState != nil {
				t.Fatalf("the answer carries the state %d, want no state", *payload.AdaptiveState)
			}
		})
	}
}

// TestTheRuntimeMetricsIsAControlCommand checks that the runtime metrics
// command is answered while a decoding of a session runs and that it does not
// take the heavy slot of the runtime.
func TestTheRuntimeMetricsIsAControlCommand(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		// The creation of the session blocks in the runtime: the heavy
		// slot of the connection is busy.
		<-release
		return newFakeSession(), nil
	}
	metrics := observability.NewRegistry()
	metrics.Gauge(AdaptiveStateMetric).Set(1)
	h, _ := newTestHost(t, Options{Runtime: rt, Metrics: metrics})
	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)

	// The heavy work of the session keeps the runtime busy.
	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: "fake-model"}, 0)

	start := time.Now()
	peer.sendCommand(t, "req-metrics", protocol.CmdRuntimeMetrics, nil, 0)
	env := peer.nextEnvelopeWithRequestID(t, "req-metrics")
	elapsed := time.Since(start)
	if env.Type != protocol.TypeResponse {
		t.Fatalf("the host answered the runtime metrics with %q, want %q", env.Type, protocol.TypeResponse)
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("the host answered the runtime metrics after %v, want less than 500ms", elapsed)
	}
	payload := adaptiveStateOf(t, env)
	if payload.AdaptiveState == nil || *payload.AdaptiveState != 1 {
		t.Fatalf("the answer carries the state %v, want 1", payload.AdaptiveState)
	}
	stats := h.Stats()
	if stats.ControlCommands != 1 {
		t.Fatalf("the host counted %d control commands, want 1", stats.ControlCommands)
	}
	if stats.HeavyCommands != 1 {
		t.Fatalf("the host counted %d heavy commands, want 1", stats.HeavyCommands)
	}
}
