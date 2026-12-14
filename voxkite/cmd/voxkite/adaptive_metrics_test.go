package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/runtime/worker"
	"github.com/ipadroid/voxkite/server/middleware"
)

// adaptiveMirrorRuntime is a runtime that answers the pull of the process
// level metrics of a worker.
type adaptiveMirrorRuntime struct {
	speech.Runtime
	// state is the state of the adaptive slicing state machine of the
	// worker. A nil value means that the worker holds no state machine.
	state *int
	// failure is the failure of the pull.
	failure error
}

// PullRuntimeMetrics answers the pull of the process level metrics.
func (r *adaptiveMirrorRuntime) PullRuntimeMetrics(context.Context) (protocol.RuntimeMetricsPayload, error) {
	if r.failure != nil {
		return protocol.RuntimeMetricsPayload{}, r.failure
	}
	return protocol.RuntimeMetricsPayload{AdaptiveState: r.state}, nil
}

// Close releases the runtime of the test.
func (r *adaptiveMirrorRuntime) Close() error { return nil }

// adaptiveMirrorAuth is the authenticator of the metrics endpoint of the
// tests.
func adaptiveMirrorAuth(_ context.Context, token string) (middleware.Scopes, error) {
	if token == "admin" {
		return middleware.NewScopes(middleware.ScopeAdmin), nil
	}
	return middleware.NewScopes(middleware.ScopeInference), nil
}

// newAdaptiveMirrorRuntime builds the runtime of the parent process in the
// worker mode and replaces its runtime by a runtime that answers the pull of
// the process level metrics.
func newAdaptiveMirrorRuntime(t *testing.T, runtime *adaptiveMirrorRuntime) *serveRuntime {
	t.Helper()
	env := environmentOptions{
		CatalogPath: filepath.Join("..", "..", "models", "catalog.json"),
		CacheDir:    t.TempDir(),
		ASRProvider: "mock",
		VADProvider: "mock",
	}
	r, err := newServeRuntime(serveRuntimeOptions{Mode: "worker", Environment: env})
	if err != nil {
		t.Fatalf("the runtime of the parent process cannot be created: %v", err)
	}
	if service, ok := r.Runtime.(*worker.ServiceRuntime); ok {
		t.Cleanup(func() {
			if err := service.Close(); err != nil {
				t.Errorf("the service of the worker did not close: %v", err)
			}
		})
	}
	r.Runtime = runtime
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("the runtime of the parent process did not close: %v", err)
		}
	})
	return r
}

// adaptiveMirrorMetrics asks the metrics endpoint of the parent process for
// its metrics.
func adaptiveMirrorMetrics(t *testing.T, r *serveRuntime) string {
	t.Helper()
	h := r.handler(context.Background(), adaptiveMirrorAuth, nil)
	request := httptest.NewRequest(http.MethodGet, "http://localhost:18080/metrics", nil)
	request.Header.Set("Authorization", "Bearer admin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, request)
	if w.Code != http.StatusOK {
		t.Fatalf("the metrics endpoint answered %d, want 200: %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

// TestTheWorkerModeMirrorsTheStateOfTheWorker checks that the metrics
// endpoint of the parent process holds the state of the adaptive slicing
// state machine of the worker.
func TestTheWorkerModeMirrorsTheStateOfTheWorker(t *testing.T) {
	state := 1
	r := newAdaptiveMirrorRuntime(t, &adaptiveMirrorRuntime{state: &state})

	body := adaptiveMirrorMetrics(t, r)
	if !strings.Contains(body, "voxkite_adaptive_state 1\n") {
		t.Fatalf("the metrics hold no state of the worker: %q", body)
	}
	// The mirror is not written into the registry of the parent process: a
	// registry cannot delete a series, so a stale state would stay there.
	for _, sample := range r.metrics.Snapshot() {
		if sample.Name == "voxkite_adaptive_state" {
			t.Fatal("the registry of the parent process holds the series of the worker")
		}
	}
}

// TestTheWorkerModeOmitsTheStateWhenThePullFails checks that the metrics
// endpoint of the parent process holds no state of the worker when the pull
// of the state failed.
func TestTheWorkerModeOmitsTheStateWhenThePullFails(t *testing.T) {
	state := 1
	r := newAdaptiveMirrorRuntime(t, &adaptiveMirrorRuntime{
		state:   &state,
		failure: speech.NewError(speech.CodeUnavailable, "worker: the worker was lost"),
	})

	body := adaptiveMirrorMetrics(t, r)
	if strings.Contains(body, "voxkite_adaptive_state") {
		t.Fatalf("the metrics hold the state of a worker that could not be pulled: %q", body)
	}
}

// TestTheWorkerModeOmitsTheStateOfThePreviousPull checks that a failed pull
// does not expose the state of the previous pull: the parent process must
// never expose an outdated state.
func TestTheWorkerModeOmitsTheStateOfThePreviousPull(t *testing.T) {
	state := 1
	runtime := &adaptiveMirrorRuntime{state: &state}
	r := newAdaptiveMirrorRuntime(t, runtime)

	body := adaptiveMirrorMetrics(t, r)
	if !strings.Contains(body, "voxkite_adaptive_state 1\n") {
		t.Fatalf("the metrics hold no state of the worker: %q", body)
	}

	// The worker is lost: the next pull fails.
	runtime.state = nil
	runtime.failure = speech.NewError(speech.CodeUnavailable, "worker: the worker was lost")

	body = adaptiveMirrorMetrics(t, r)
	if strings.Contains(body, "voxkite_adaptive_state") {
		t.Fatalf("the metrics hold the state of the previous pull: %q", body)
	}
}

// TestTheWorkerModeOmitsTheStateOfAWorkerWithoutAStateMachine checks that the
// metrics endpoint of the parent process holds no state when the worker holds
// no state machine.
func TestTheWorkerModeOmitsTheStateOfAWorkerWithoutAStateMachine(t *testing.T) {
	r := newAdaptiveMirrorRuntime(t, &adaptiveMirrorRuntime{})

	body := adaptiveMirrorMetrics(t, r)
	if strings.Contains(body, "voxkite_adaptive_state") {
		t.Fatalf("the metrics hold the state of a worker without a state machine: %q", body)
	}
}
