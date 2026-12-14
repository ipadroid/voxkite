package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func healthRequest(h http.Handler, method, path, token string, ctx context.Context) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if ctx != nil {
		r = r.WithContext(ctx)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestHealthProbes(t *testing.T) {
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "private-context")
	calls := 0
	ready := false
	h := HealthHandler(HealthOptions{Ready: func(got context.Context) bool {
		calls++
		if got.Value(key{}) != "private-context" {
			t.Error("request context was not passed")
		}
		return ready
	}})
	for _, tc := range []struct {
		path   string
		status int
		code   string
	}{
		{"/healthz", 200, ""}, {"/readyz", 503, "UNAVAILABLE"},
	} {
		w := healthRequest(h, "GET", tc.path, "", ctx)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) || strings.Contains(w.Body.String(), "private-context") {
			t.Fatalf("%s: %d %q", tc.path, w.Code, w.Body.String())
		}
		if tc.status == 200 && w.Body.Len() != 0 {
			t.Fatalf("%s: nonempty body %q", tc.path, w.Body.String())
		}
	}
	if calls != 1 {
		t.Fatalf("ready calls = %d", calls)
	}
	nilReady := healthRequest(HealthHandler(HealthOptions{}), "GET", "/readyz", "", ctx)
	failedReady := healthRequest(h, "GET", "/readyz", "", ctx)
	var nilBody, failedBody struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(nilReady.Body.Bytes(), &nilBody); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(failedReady.Body.Bytes(), &failedBody); err != nil {
		t.Fatal(err)
	}
	if nilReady.Code != 503 || nilBody != failedBody {
		t.Fatalf("nil and false readiness responses differ: %q %q", nilReady.Body.String(), failedReady.Body.String())
	}
	ready = true
	w := healthRequest(h, "GET", "/readyz", "", ctx)
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatalf("ready: %d %q", w.Code, w.Body.String())
	}
}

func TestHealthRouting(t *testing.T) {
	h := HealthHandler(HealthOptions{})
	for _, path := range []string{"/healthz", "/readyz", "/metrics"} {
		for _, method := range []string{"POST", "HEAD", "OPTIONS"} {
			w := healthRequest(h, method, path, "", nil)
			if w.Code != 405 || w.Header().Get("Allow") != "GET" || !strings.Contains(w.Body.String(), "INVALID_ARGUMENT") {
				t.Errorf("%s %s: %d %q %q", method, path, w.Code, w.Header().Get("Allow"), w.Body.String())
			}
		}
	}
	for _, path := range []string{"/", "/healthz/", "/metrics/extra"} {
		w := healthRequest(h, "POST", path, "", nil)
		if w.Code != 404 || !strings.Contains(w.Body.String(), "MODEL_NOT_FOUND") {
			t.Errorf("%s: %d %q", path, w.Code, w.Body.String())
		}
	}
}

func TestHealthMetricsAuthorization(t *testing.T) {
	registry := observability.NewRegistry()
	registry.Gauge("voxkite_queue_depth").Set(3)
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		switch token {
		case "admin":
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		case "inference":
			return middleware.NewScopes(middleware.ScopeInference), nil
		default:
			return nil, speech.ErrUnauthenticated
		}
	}
	for _, tc := range []struct {
		name, token string
		auth        middleware.Authenticator
		reg         *observability.Registry
		status      int
		code        string
	}{
		{"nil auth", "admin", nil, registry, 401, "UNAUTHENTICATED"},
		{"missing", "", auth, registry, 401, "UNAUTHENTICATED"},
		{"invalid", "bad", auth, registry, 401, "UNAUTHENTICATED"},
		{"inference", "inference", auth, registry, 403, "FORBIDDEN"},
		{"missing registry unauthorized", "", auth, nil, 401, "UNAUTHENTICATED"},
		{"missing registry admin", "admin", auth, nil, 503, "UNAVAILABLE"},
		{"admin", "admin", auth, registry, 200, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := healthRequest(HealthHandler(HealthOptions{Auth: tc.auth, Metrics: tc.reg}), "GET", "/metrics", tc.token, nil)
			body := w.Body.String()
			if w.Code != tc.status || !strings.Contains(body, tc.code) {
				t.Fatalf("got %d %q", w.Code, body)
			}
			if tc.status == 200 {
				if !strings.Contains(w.Header().Get("Content-Type"), "text/plain; version=0.0.4") || !strings.Contains(body, "voxkite_queue_depth 3\n") {
					t.Fatalf("metrics: %q %q", w.Header().Get("Content-Type"), body)
				}
			} else if strings.Contains(body, "voxkite_queue_depth") || strings.Contains(body, "# HELP") {
				t.Fatalf("metrics leaked: %q", body)
			}
		})
	}
}
