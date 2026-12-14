package httpapi

import (
	"bytes"
	"context"
	"net/http"
	"time"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// MetricsMirrorTimeout bounds the pull of the mirror of the metrics.
//
// The bound belongs to the wire contract: the pull of the metrics of a
// worker must not hold the metrics endpoint of the parent process longer
// than one second (ADR 0001-BW).
const MetricsMirrorTimeout = time.Second

// MetricsMirror returns the registry that mirrors the metrics of a worker.
//
// The mirror holds the series of the worker that the parent process exposes
// on its own metrics endpoint. A nil registry means that the worker holds no
// series to mirror or that the pull failed: the endpoint omits the series of
// the mirror then and never exposes an outdated value (ADR 0001-BW).
type MetricsMirror func(context.Context) *observability.Registry

// HealthOptions configures the process probes and metrics endpoint.
type HealthOptions struct {
	Ready   func(context.Context) bool
	Metrics *observability.Registry
	// Mirror mirrors the metrics of a worker on the metrics endpoint. It
	// is nil when the process holds no worker.
	Mirror MetricsMirror
	Auth   middleware.Authenticator
}

// pullMirror pulls the mirror of the metrics of a worker.
//
// The pull of a worker that holds no series returns a nil registry, and so
// does a pull that failed: the endpoint omits the series of the mirror then.
func (o HealthOptions) pullMirror(ctx context.Context) *observability.Registry {
	if o.Mirror == nil {
		return nil
	}
	return o.Mirror(ctx)
}

// HealthHandler serves the liveness, readiness and administrative metrics endpoints.
func HealthHandler(opts HealthOptions) http.Handler {
	mirrorSlot := make(chan struct{}, 1)
	metrics := middleware.RequireScopes(opts.Auth, middleware.ScopeAdmin)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if opts.Metrics == nil {
			writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
			return
		}
		var buf bytes.Buffer
		if err := opts.Metrics.WritePrometheus(&buf); err != nil {
			writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
			return
		}
		// The mirror of the metrics of a worker is pulled while the
		// series of the parent process are already written: a worker
		// that does not answer never delays them, and the pull is
		// bounded by MetricsMirrorTimeout.
		if opts.Mirror != nil {
			select {
			case mirrorSlot <- struct{}{}:
				ctx, cancel := context.WithTimeout(r.Context(), MetricsMirrorTimeout)
				mirror := make(chan *observability.Registry, 1)
				go func() {
					defer func() { <-mirrorSlot }()
					mirror <- opts.pullMirror(ctx)
				}()
				select {
				case registry := <-mirror:
					if ctx.Err() == nil && registry != nil {
						var mirrored bytes.Buffer
						if err := registry.WritePrometheus(&mirrored); err == nil && ctx.Err() == nil {
							buf.Write(mirrored.Bytes())
						}
					}
				case <-ctx.Done():
				}
				cancel()
			default:
				// A previous pull is still running; serve local metrics.
			}
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		if _, err := w.Write(buf.Bytes()); err != nil {
			return
		}
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz", "/readyz", "/metrics":
		default:
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "no such endpoint")
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		switch r.URL.Path {
		case "/healthz":
			w.WriteHeader(http.StatusOK)
		case "/readyz":
			if opts.Ready == nil || !opts.Ready(r.Context()) {
				writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
				return
			}
			w.WriteHeader(http.StatusOK)
		case "/metrics":
			metrics.ServeHTTP(w, r)
		}
	})
}
