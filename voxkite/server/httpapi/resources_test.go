package httpapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/server/middleware"
)

func resourceAuth(_ context.Context, token string) (middleware.Scopes, error) {
	if token == "admin" {
		return middleware.NewScopes(middleware.ScopeAdmin), nil
	}
	return middleware.NewScopes(middleware.ScopeInference), nil
}
func resourceRequest(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestResourcesProjection(t *testing.T) {
	reg := observability.NewRegistry()
	reg.Counter("voxkite_test_counter", observability.Label{Key: "kind", Value: "test"}).Add(2)
	reg.Gauge("voxkite_test_gauge").Set(0)
	h := reg.Histogram("voxkite_test_histogram")
	h.Observe(.01)
	h.Observe(.2)
	snapshot := resource.Snapshot{TotalBytes: 100, UsedBytes: 30, FreeBytes: 70, ByCategory: map[resource.Category]int64{resource.CategoryRing: 30}, BySession: map[string]int64{"secret-session": 30}, UncappedBytes: 4, GlobalBytes: 5, ActiveLeases: 2, Rejected: 3}
	handler := ResourcesHandler(ResourcesOptions{Auth: resourceAuth, BudgetSnapshot: func() resource.Snapshot { return snapshot }, Metrics: reg})
	w := resourceRequest(handler, "GET", "/v1/system/resources", "admin")
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret-session") || strings.Contains(w.Body.String(), "by_session") {
		t.Fatal("session data leaked")
	}
	var got struct {
		AudioBudget map[string]any   `json:"audio_budget"`
		Metrics     []map[string]any `json:"metrics"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"total_bytes": float64(100), "used_bytes": float64(30), "free_bytes": float64(70), "by_category": map[string]any{"ring": float64(30)}, "uncapped_bytes": float64(4), "global_bytes": float64(5), "active_leases": float64(2), "rejected": float64(3)}
	if !reflect.DeepEqual(got.AudioBudget, want) {
		t.Fatalf("budget = %#v", got.AudioBudget)
	}
	samples := reg.Snapshot()
	if len(got.Metrics) != len(samples) {
		t.Fatalf("metrics count %d", len(got.Metrics))
	}
	for i, s := range samples {
		m := got.Metrics[i]
		labels := map[string]any{}
		for _, l := range s.Labels {
			labels[l.Key] = l.Value
		}
		if m["name"] != s.Name || m["type"] != s.Type || !reflect.DeepEqual(m["labels"], labels) {
			t.Fatalf("metric = %#v", m)
		}
		if s.Type == "histogram" {
			b, ok := m["buckets"].([]any)
			if !ok || len(b) != len(s.Buckets) || m["count"] != float64(s.Count) || m["sum"] != s.Sum {
				t.Fatalf("histogram = %#v", m)
			}
			for j, bucket := range s.Buckets {
				if !reflect.DeepEqual(b[j], map[string]any{"upper_bound": bucket.UpperBound, "cumulative_count": float64(bucket.CumulativeCount)}) {
					t.Fatalf("bucket = %#v", b[j])
				}
			}
			if _, ok := m["value"]; ok {
				t.Fatal("histogram value")
			}
		} else if m["value"] != s.Value {
			t.Fatalf("value = %#v", m)
		}
	}
}
func TestResourcesEmptyAndErrors(t *testing.T) {
	calls := 0
	snapshot := func() resource.Snapshot { calls++; return resource.Snapshot{} }
	handler := ResourcesHandler(ResourcesOptions{Auth: resourceAuth, BudgetSnapshot: snapshot})
	for _, tc := range []struct {
		method, path, token string
		status              int
		code                string
	}{
		{"GET", "/wrong", "admin", 404, "MODEL_NOT_FOUND"}, {"POST", "/v1/system/resources", "admin", 405, "INVALID_ARGUMENT"}, {"GET", "/v1/system/resources", "", 401, "UNAUTHENTICATED"}, {"GET", "/v1/system/resources", "inference", 403, "FORBIDDEN"},
	} {
		w := resourceRequest(handler, tc.method, tc.path, tc.token)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
		if tc.status == 405 && w.Header().Get("Allow") != "GET" {
			t.Fatal("missing Allow")
		}
		if calls != 0 {
			t.Fatal("snapshot called before authorization")
		}
	}
	w := resourceRequest(handler, "GET", "/v1/system/resources", "admin")
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	budget := got["audio_budget"].(map[string]any)
	if !reflect.DeepEqual(budget["by_category"], map[string]any{}) || !reflect.DeepEqual(got["metrics"], []any{}) {
		t.Fatalf("empty response %#v", got)
	}
	missing := ResourcesHandler(ResourcesOptions{Auth: resourceAuth})
	w = resourceRequest(missing, "GET", "/v1/system/resources", "admin")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
		t.Fatalf("missing budget: %d %s", w.Code, w.Body.String())
	}
	emptyReg := ResourcesHandler(ResourcesOptions{Auth: resourceAuth, BudgetSnapshot: snapshot, Metrics: &observability.Registry{}})
	w = resourceRequest(emptyReg, "GET", "/v1/system/resources", "admin")
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || !reflect.DeepEqual(got["metrics"], []any{}) {
		t.Fatalf("empty registry: %s", w.Body.String())
	}
}
func TestResourcesEncodingFailure(t *testing.T) {
	reg := observability.NewRegistry()
	h := reg.Histogram("voxkite_test_overflow")
	h.Observe(math.MaxFloat64)
	h.Observe(math.MaxFloat64)
	handler := ResourcesHandler(ResourcesOptions{Auth: resourceAuth, BudgetSnapshot: func() resource.Snapshot { return resource.Snapshot{} }, Metrics: reg})
	w := resourceRequest(handler, "GET", "/v1/system/resources", "admin")
	if w.Code != 500 || !strings.Contains(w.Body.String(), "INTERNAL") || strings.Contains(w.Body.String(), "audio_budget") || strings.Contains(w.Body.String(), "+Inf") {
		t.Fatalf("encoding failure: %d %s", w.Code, w.Body.String())
	}
}
