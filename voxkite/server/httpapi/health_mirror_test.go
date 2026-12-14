package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// mirrorAuth is the authenticator of the metrics endpoint of the tests.
func mirrorAuth(_ context.Context, token string) (middleware.Scopes, error) {
	if token == "admin" {
		return middleware.NewScopes(middleware.ScopeAdmin), nil
	}
	return nil, speech.ErrUnauthenticated
}

// TestTheMetricsEndpointWritesTheMirrorAfterTheRegistry checks that the
// series of the worker are written after the series of the parent process.
func TestTheMetricsEndpointWritesTheMirrorAfterTheRegistry(t *testing.T) {
	registry := observability.NewRegistry()
	registry.Counter("voxkite_test_existing_total").Inc()
	mirror := observability.NewRegistry()
	mirror.Gauge("voxkite_adaptive_state").Set(1)

	h := HealthHandler(HealthOptions{
		Auth:    mirrorAuth,
		Metrics: registry,
		Mirror:  func(context.Context) *observability.Registry { return mirror },
	})
	w := healthRequest(h, http.MethodGet, "/metrics", "admin", context.Background())
	if w.Code != http.StatusOK {
		t.Fatalf("the metrics endpoint answered %d, want 200", w.Code)
	}
	body := w.Body.String()
	existing := strings.Index(body, "voxkite_test_existing_total 1")
	mirrored := strings.Index(body, "voxkite_adaptive_state 1")
	if existing < 0 {
		t.Fatalf("the metrics of the parent process are missing: %q", body)
	}
	if mirrored < 0 {
		t.Fatalf("the metrics hold no state of the worker: %q", body)
	}
	if mirrored < existing {
		t.Fatalf("the mirror is written before the series of the parent process: %q", body)
	}
	// The mirror is not written into the registry of the parent process: a
	// registry cannot delete a series, so a stale state would stay there.
	for _, sample := range registry.Snapshot() {
		if sample.Name == "voxkite_adaptive_state" {
			t.Fatalf("the registry of the parent process holds the series %q", sample.Name)
		}
	}
}

// TestTheMetricsEndpointOmitsTheMirrorOfAFailedPull checks that a pull that
// failed leaves the series of the worker out of the metrics.
func TestTheMetricsEndpointOmitsTheMirrorOfAFailedPull(t *testing.T) {
	registry := observability.NewRegistry()
	registry.Counter("voxkite_test_existing_total").Inc()

	h := HealthHandler(HealthOptions{
		Auth:    mirrorAuth,
		Metrics: registry,
		Mirror:  func(context.Context) *observability.Registry { return nil },
	})
	w := healthRequest(h, http.MethodGet, "/metrics", "admin", context.Background())
	if w.Code != http.StatusOK {
		t.Fatalf("the metrics endpoint answered %d, want 200", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "voxkite_test_existing_total 1\n") {
		t.Fatalf("the metrics of the parent process are missing: %q", body)
	}
	if strings.Contains(body, "voxkite_adaptive_state") {
		t.Fatalf("the metrics hold the state of a worker that could not be pulled: %q", body)
	}
}

// TestTheMetricsEndpointDoesNotWaitForASilentWorker checks that a worker that
// does not answer never holds the metrics endpoint of the parent process.
func TestTheMetricsEndpointDoesNotWaitForASilentWorker(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	registry := observability.NewRegistry()
	registry.Counter("voxkite_test_existing_total").Inc()
	h := HealthHandler(HealthOptions{
		Auth:    mirrorAuth,
		Metrics: registry,
		Mirror: func(context.Context) *observability.Registry {
			// The worker is silent.
			<-release
			return nil
		},
	})

	start := time.Now()
	w := healthRequest(h, http.MethodGet, "/metrics", "admin", context.Background())
	elapsed := time.Since(start)
	if w.Code != http.StatusOK {
		t.Fatalf("the metrics endpoint answered %d, want 200", w.Code)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("the metrics endpoint took %v, want less than 3s", elapsed)
	}
	body := w.Body.String()
	if !strings.Contains(body, "voxkite_test_existing_total 1\n") {
		t.Fatalf("the metrics of the parent process are missing: %q", body)
	}
	if strings.Contains(body, "voxkite_adaptive_state") {
		t.Fatalf("the metrics hold the state of a silent worker: %q", body)
	}
}

func TestMirrorSingleFlightTimeoutAndRecovery(t *testing.T) {
	local := observability.NewRegistry()
	local.Counter("voxkite_test_local_total").Inc()
	remote := observability.NewRegistry()
	remote.Counter("voxkite_test_remote_total").Inc()
	entered := make(chan context.Context, 10)
	release := make(chan struct{})
	h := HealthHandler(HealthOptions{Auth: mirrorAuth, Metrics: local, Mirror: func(ctx context.Context) *observability.Registry {
		entered <- ctx
		<-release
		return remote
	}})
	first := make(chan string, 1)
	go func() {
		first <- healthRequest(h, http.MethodGet, "/metrics", "admin", context.Background()).Body.String()
	}()
	ctx := <-entered
	deadline, ok := ctx.Deadline()
	if !ok || time.Until(deadline) > MetricsMirrorTimeout || time.Until(deadline) <= 0 {
		t.Errorf("mirror deadline = %v, present %v", deadline, ok)
	}
	start := time.Now()
	for i := 0; i < 10; i++ {
		body := healthRequest(h, http.MethodGet, "/metrics", "admin", context.Background()).Body.String()
		if !strings.Contains(body, "voxkite_test_local_total 1") || strings.Contains(body, "voxkite_test_remote_total") {
			t.Errorf("unexpected body: %q", body)
		}
	}
	if time.Since(start) > 500*time.Millisecond {
		t.Error("concurrent requests waited for mirror")
	}
	body := <-first
	if strings.Contains(body, "voxkite_test_remote_total") {
		t.Errorf("timed out mirror exposed: %q", body)
	}
	select {
	case <-ctx.Done():
	default:
		t.Error("mirror context not canceled after timeout")
	}
	body = healthRequest(h, http.MethodGet, "/metrics", "admin", context.Background()).Body.String()
	if strings.Contains(body, "voxkite_test_remote_total") {
		t.Errorf("stale mirror exposed: %q", body)
	}
	select {
	case <-entered:
		t.Error("overlapping mirror pull")
	default:
	}
	close(release)
	// Wait until the original callback has returned and its slot is released.
	limit := time.After(2 * time.Second)
	for {
		select {
		case <-limit:
			t.Fatal("mirror slot was not released")
		default:
		}
		body = healthRequest(h, http.MethodGet, "/metrics", "admin", context.Background()).Body.String()
		if strings.Contains(body, "voxkite_test_remote_total 1") {
			break
		}
		time.Sleep(time.Millisecond)
	}
}

func TestMirrorReceivesRequestCancellation(t *testing.T) {
	entered := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	h := HealthHandler(HealthOptions{Auth: mirrorAuth, Metrics: observability.NewRegistry(), Mirror: func(ctx context.Context) *observability.Registry {
		entered <- ctx
		<-release
		return nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { healthRequest(h, http.MethodGet, "/metrics", "admin", ctx); close(done) }()
	mirrorCtx := <-entered
	cancel()
	select {
	case <-mirrorCtx.Done():
	case <-time.After(time.Second):
		t.Error("cancellation not passed to mirror")
	}
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Error("request did not return on cancellation")
	}
}
