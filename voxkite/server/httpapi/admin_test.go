package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestAdminWrappedBodyAndShutdown(t *testing.T) {
	lifecycle, cancel := context.WithCancel(context.Background())
	defer cancel()
	unloads := 0
	h := middleware.LimitBody(128)(ModelAdminHandler(ModelAdminOptions{
		Auth:      resourceAuth,
		Catalog:   &model.Catalog{Entries: []model.Entry{{ID: "a"}}},
		Lifecycle: lifecycle,
		Unload: func(context.Context, string) error {
			unloads++
			return nil
		},
	}))
	w := resourceRequest(h, http.MethodPost, "/v1/models/a/unload", "admin")
	if w.Code != http.StatusAccepted || unloads != 1 {
		t.Fatalf("wrapped empty body: status %d, unload calls %d", w.Code, unloads)
	}
	cancel()
	w = resourceRequest(h, http.MethodPost, "/v1/models/a/unload", "admin")
	if w.Code != http.StatusServiceUnavailable || unloads != 1 {
		t.Fatalf("after shutdown: status %d, unload calls %d", w.Code, unloads)
	}
}

func TestAdminOperationAndSlot(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	h := ModelAdminHandler(ModelAdminOptions{Auth: resourceAuth, Catalog: &model.Catalog{Entries: []model.Entry{{ID: "a"}}}, Load: func(ctx context.Context, _ model.Entry) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}})
	if w := resourceRequest(h, "POST", "/v1/models/a/load", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	w := resourceRequest(h, "POST", "/v1/models/a/load", "admin")
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	var op struct {
		ID string `json:"operation_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || len(op.ID) != 32 {
		t.Fatal(op, err)
	}
	<-started
	if w := resourceRequest(h, "POST", "/v1/models/a/load", "admin"); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := resourceRequest(h, "GET", "/v1/operations/"+op.ID, "admin"); w.Code != 200 || !strings.Contains(w.Body.String(), `"running"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	close(release)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		w = resourceRequest(h, "GET", "/v1/operations/"+op.ID, "admin")
		if strings.Contains(w.Body.String(), `"completed"`) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal(w.Body.String())
}

func TestAdminRefusalsAndUnloadCapacity(t *testing.T) {
	c := &model.Catalog{Entries: []model.Entry{{ID: "a"}}}
	h := ModelAdminHandler(ModelAdminOptions{Auth: resourceAuth, Catalog: c, MaxOperations: 1, Unload: func(context.Context, string) error { return speech.ErrModelNotReady }})
	for i := 0; i < 2; i++ {
		w := resourceRequest(h, "POST", "/v1/models/a/unload", "admin")
		if w.Code != 409 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := resourceRequest(h, "POST", "/v1/models/a/download", "admin"); w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	c2 := &model.Catalog{Entries: []model.Entry{{ID: "a", Version: "1"}, {ID: "a", Version: "2"}}}
	h = ModelAdminHandler(ModelAdminOptions{Auth: resourceAuth, Catalog: c2})
	if w := resourceRequest(h, "POST", "/v1/models/a/load", "admin"); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, p := range []string{"/v1/models/a%2Fb/load", "/v1/operations/ABC", "/v1/models/a/load/extra"} {
		if w := resourceRequest(h, "POST", p, "admin"); w.Code != 404 {
			t.Fatal(p, w.Code)
		}
	}
	if w := resourceRequest(h, "GET", "/v1/models/a/load", "admin"); w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "POST" {
		t.Fatal(w.Code)
	}
}

func TestAdminLifecycleCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	h := ModelAdminHandler(ModelAdminOptions{Auth: resourceAuth, Catalog: &model.Catalog{Entries: []model.Entry{{ID: "a"}}}, Lifecycle: ctx, Load: func(ctx context.Context, _ model.Entry) error { close(started); <-ctx.Done(); return ctx.Err() }})
	w := resourceRequest(h, "POST", "/v1/models/a/load", "admin")
	var op struct {
		ID string `json:"operation_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		w = resourceRequest(h, "GET", "/v1/operations/"+op.ID, "admin")
		if strings.Contains(w.Body.String(), `"canceled"`) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal(w.Body.String())
}

func TestAdminValidationAndFailures(t *testing.T) {
	c := &model.Catalog{Entries: []model.Entry{{ID: "a"}}}
	h := ModelAdminHandler(ModelAdminOptions{Auth: resourceAuth, Catalog: c, MaxOperations: 1, Load: func(context.Context, model.Entry) error {
		return speech.NewError(speech.CodeUnavailable, "secret /path")
	}})
	for _, tc := range []struct {
		method, path, token string
		status              int
	}{
		{"POST", "/v1/models/a/load?x=1", "admin", 400},
		{"POST", "/v1/models/a/load", "inference", 403},
		{"POST", "/v1/models/no/load", "admin", 404},
		{"POST", "/v1/models/a/unload", "admin", 422},
		{"GET", "/v1/operations/00000000000000000000000000000000", "admin", 404},
	} {
		w := resourceRequest(h, tc.method, tc.path, tc.token)
		if w.Code != tc.status {
			t.Fatalf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
	req := httptest.NewRequest("POST", "/v1/models/a/load", strings.NewReader("x"))
	req.ContentLength = -1
	req.Header.Set("Authorization", "Bearer admin")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatal(w.Code)
	}
	w = resourceRequest(h, "POST", "/v1/models/a/load", "admin")
	var op struct {
		ID string `json:"operation_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || w.Code != 202 {
		t.Fatal(w.Code, err)
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		w = resourceRequest(h, "GET", "/v1/operations/"+op.ID, "admin")
		if strings.Contains(w.Body.String(), `"failed"`) {
			if !strings.Contains(w.Body.String(), `"UNAVAILABLE"`) || strings.Contains(w.Body.String(), "secret") {
				t.Fatal(w.Body.String())
			}
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !strings.Contains(w.Body.String(), `"failed"`) {
		t.Fatal(w.Body.String())
	}
	w = resourceRequest(h, "POST", "/v1/models/a/load", "admin")
	if w.Code != 429 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestAdminCancelDownload(t *testing.T) {
	catalog, err := model.Load("../../models/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	lifecycle, stop := context.WithCancel(context.Background())
	defer stop()
	started := make(chan struct{}, 2)
	h := ModelAdminHandler(ModelAdminOptions{Auth: resourceAuth, Lifecycle: lifecycle, Catalog: catalog, Download: func(ctx context.Context, e model.Entry) error {
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}, Load: func(context.Context, model.Entry) error { return nil }})
	start := func(action string) string {
		w := resourceRequest(h, "POST", "/v1/models/silero-vad/"+action, "admin")
		var body struct {
			ID string `json:"operation_id"`
		}
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.ID) != 32 {
			t.Fatal(w.Code, w.Body.String())
		}
		return "/v1/operations/" + body.ID
	}
	path := start("download")
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("download never started")
	}
	if w := resourceRequest(h, "DELETE", path, ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	for i := 0; i < 2; i++ {
		w := resourceRequest(h, "DELETE", path, "admin")
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"canceled"`) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := resourceRequest(h, "DELETE", start("load"), "admin"); w.Code != 409 {
		t.Fatalf("accepted non-download: %d", w.Code)
	}
}

func TestAdminOppositeLLMOperationsDoNotOverlap(t *testing.T) {
	for _, first := range []string{"load", "unload"} {
		t.Run(first, func(t *testing.T) {
			started, release := make(chan struct{}), make(chan struct{})
			defer close(release)
			block := func(action string) error {
				if action != first {
					return speech.ErrUnsupported
				}
				close(started)
				<-release
				return nil
			}
			h := ModelAdminHandler(ModelAdminOptions{
				Auth:    resourceAuth,
				Catalog: &model.Catalog{Entries: []model.Entry{{ID: "a", Task: "llm"}, {ID: "b", Task: "llm"}}},
				Load:    func(context.Context, model.Entry) error { return block("load") },
				Unload:  func(context.Context, string) error { return block("unload") },
			})
			done := make(chan int, 1)
			go func() { done <- resourceRequest(h, "POST", "/v1/models/a/"+first, "admin").Code }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("first transition never started")
			}
			second := "load"
			if first == "load" {
				second = "unload"
			}
			for _, id := range []string{"a", "b"} {
				w := resourceRequest(h, "POST", "/v1/models/"+id+"/"+second, "admin")
				if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "MODEL_NOT_READY") {
					t.Fatalf("%s %s during %s: %d %s", second, id, first, w.Code, w.Body.String())
				}
			}
			release <- struct{}{}
			if code := <-done; code != http.StatusAccepted {
				t.Fatalf("first %s: %d", first, code)
			}
		})
	}
}
