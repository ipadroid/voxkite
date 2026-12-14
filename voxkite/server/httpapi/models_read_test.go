package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestModelReadListAndScopes(t *testing.T) {
	c := &model.Catalog{Entries: []model.Entry{{ID: "a", Version: "1", Provider: "p", Task: "asr", Verification: model.VerificationVerified, Files: []model.FileEntry{{RelativePath: "secret-file"}}, SourceURL: "https://secret-url"}, {ID: "a", Version: "2", Provider: "p", Task: "vad", Verification: model.VerificationBlocked, Capabilities: []string{"x"}}}}
	h := ModelReadHandler(ModelReadOptions{Auth: resourceAuth, Catalog: c})
	for _, tc := range []struct {
		path, token string
		status      int
	}{{"/v1/models", "", 401}, {"/v1/models", "admin", 403}, {"/v1/models/a/status", "inference", 403}} {
		w := resourceRequest(h, "GET", tc.path, tc.token)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	w := resourceRequest(h, "GET", "/v1/models", "inference")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"models": []any{map[string]any{"id": "a", "version": "1", "provider": "p", "task": "asr", "verification": "verified", "capabilities": []any{}}, map[string]any{"id": "a", "version": "2", "provider": "p", "task": "vad", "verification": "blocked", "capabilities": []any{"x"}}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v", got)
	}
	w = resourceRequest(ModelReadHandler(ModelReadOptions{Auth: resourceAuth, Catalog: &model.Catalog{}}), "GET", "/v1/models", "inference")
	if w.Body.String() != `{"models":[]}` {
		t.Fatal(w.Body.String())
	}
}

func TestModelReadStatusAndPaths(t *testing.T) {
	calls := 0
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	h := ModelReadHandler(ModelReadOptions{Auth: resourceAuth, Catalog: &model.Catalog{Entries: []model.Entry{{ID: "a", Version: "1"}, {ID: "a", Version: "2"}}}, Status: func(_ context.Context, id string) (model.Status, error) {
		calls++
		if id != "a" {
			t.Fatal(id)
		}
		return model.Status{ModelID: "secret", State: model.StateReady, RefCount: 2, LoadedAt: now, LastErr: speech.NewError(speech.CodeUnavailable, "secret error"), Retryable: true}, nil
	}})
	for _, path := range []string{"/v1/models/missing/status", "/v1/models//status", "/v1/models/a/status/extra", "/v1/models/a%2Fb/status", "/v1/models/../status", "/v1/models/%2e%2e/status", "/v1/models/a/load"} {
		w := resourceRequest(h, "GET", path, "admin")
		if w.Code != 404 || !strings.Contains(w.Body.String(), "MODEL_NOT_FOUND") {
			t.Fatalf("%s %d %s", path, w.Code, w.Body.String())
		}
	}
	if calls != 0 {
		t.Fatal(calls)
	}
	w := resourceRequest(h, "POST", "/v1/models/a/status", "admin")
	if w.Code != 405 || w.Header().Get("Allow") != "GET" {
		t.Fatal(w.Code)
	}
	w = resourceRequest(h, "GET", "/v1/models/a/status", "admin")
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"id": "a", "state": "READY", "ref_count": float64(2), "loaded_at": "2026-01-02T03:04:05Z", "error_code": "UNAVAILABLE", "retryable": true}
	if calls != 1 || !reflect.DeepEqual(got, want) {
		t.Fatalf("calls %d got %#v", calls, got)
	}
}

func TestModelReadDependenciesAndErrors(t *testing.T) {
	c := &model.Catalog{Entries: []model.Entry{{ID: "a"}}}
	for _, tc := range []struct {
		opts        ModelReadOptions
		path, token string
		code        int
	}{{ModelReadOptions{Auth: resourceAuth}, "/v1/models", "inference", 503}, {ModelReadOptions{Auth: resourceAuth, Catalog: c}, "/v1/models/a/status", "admin", 503}, {ModelReadOptions{Auth: resourceAuth, Catalog: c}, "/v1/models/missing/status", "admin", 404}} {
		w := resourceRequest(ModelReadHandler(tc.opts), "GET", tc.path, tc.token)
		if w.Code != tc.code {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	for _, err := range []error{errors.New("secret"), speech.NewError(speech.Code("bad"), "secret")} {
		h := ModelReadHandler(ModelReadOptions{Auth: resourceAuth, Catalog: c, Status: func(context.Context, string) (model.Status, error) { return model.Status{}, err }})
		w := resourceRequest(h, "GET", "/v1/models/a/status", "admin")
		if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "secret") {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	h := ModelReadHandler(ModelReadOptions{Auth: resourceAuth, Catalog: c, Status: func(context.Context, string) (model.Status, error) {
		return model.Status{State: model.StateFailed, LastErr: errors.New("secret")}, nil
	}})
	w := resourceRequest(h, "GET", "/v1/models/a/status", "admin")
	if strings.Contains(w.Body.String(), "secret") || strings.Contains(w.Body.String(), "error_code") || strings.Contains(w.Body.String(), "last_used") {
		t.Fatal(w.Body.String())
	}
}

func TestModelReadStatusErrorsAndAuthorization(t *testing.T) {
	calls := 0
	c := &model.Catalog{Entries: []model.Entry{{ID: "a"}}}
	h := ModelReadHandler(ModelReadOptions{Auth: resourceAuth, Catalog: c, Status: func(context.Context, string) (model.Status, error) {
		calls++
		return model.Status{}, speech.NewError(speech.CodeCanceled, "private")
	}})
	for _, token := range []string{"", "inference"} {
		w := resourceRequest(h, "GET", "/v1/models/a/status", token)
		if w.Code != 401 && w.Code != 403 {
			t.Fatalf("unauthorized: %d", w.Code)
		}
	}
	if calls != 0 {
		t.Fatalf("unauthorized callback count %d", calls)
	}
	w := resourceRequest(h, "GET", "/v1/models/a/status", "admin")
	if w.Code != statusForCode(speech.CodeCanceled) || !strings.Contains(w.Body.String(), "CANCELED") || strings.Contains(w.Body.String(), "private") {
		t.Fatal(w.Code, w.Body.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("GET", "/v1/models/a/status", nil).WithContext(ctx)
	r.Header.Set("Authorization", "Bearer admin")
	recorder := httptest.NewRecorder()
	h.ServeHTTP(recorder, r)
	if recorder.Body.Len() != 0 {
		t.Fatal(recorder.Body.String())
	}
}
