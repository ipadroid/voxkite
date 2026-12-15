package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
)

func TestAdminActualDownloadCancelAndRetry(t *testing.T) {
	data := []byte(strings.Repeat("Voxkite", 65536))
	stop := make(chan struct{})
	released := make(chan struct{})
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		if _, err := w.Write(data[:65536]); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(released)
			return
		case <-stop:
			_, _ = w.Write(data[65536:])
		}
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	e := model.Entry{ID: "speech", Version: "v1", Task: "asr", SourceURL: server.URL, Verification: model.VerificationVerified,
		Archive: &model.Archive{URL: server.URL, Size: int64(len(data)), SHA256: digest},
		Files:   []model.FileEntry{{RelativePath: "model.onnx", Size: int64(len(data)), SHA256: digest}}}
	d, err := model.NewDownloader(model.DownloadOptions{Store: store, Client: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.com"}, Auth: resourceAuth, Lifecycle: ctx, ModelAdmin: ModelAdminOptions{Catalog: &model.Catalog{Entries: []model.Entry{e}}, Store: store, Download: d.Pull}})
	start := func() string {
		w := resourceRequest(h, "POST", "/v1/models/speech/download", "admin")
		var ref struct {
			ID string `json:"operation_id"`
		}
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &ref) != nil || ref.ID == "" {
			t.Fatalf("submit %d: %s", w.Code, w.Body.String())
		}
		return ref.ID
	}
	await := func(id, want string) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
			w := resourceRequest(h, "GET", "/v1/operations/"+id, "admin")
			var s struct {
				State string `json:"state"`
				Done  int64  `json:"bytes_done"`
				Total int64  `json:"bytes_total"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &s); err != nil {
				t.Fatal(err)
			}
			if s.State == want && (want != "running" || s.Done == 65536 && s.Total == int64(len(data))) {
				return
			}
			if s.State == "failed" {
				t.Fatalf("failed: %s", w.Body.String())
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("never reached %s", want)
	}
	op := start()
	await(op, "running")
	if second := start(); second != op {
		t.Fatal("duplicate operation")
	}
	url := "/v1/operations/" + op + "/cancel"
	if w := resourceRequest(h, "POST", url, "inference"); w.Code != 403 {
		t.Fatal("privilege", w.Code)
	}
	if w := resourceRequest(h, "POST", url, "admin"); w.Code != 202 {
		t.Fatal("cancel", w.Code)
	}
	await(op, "canceled")
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("body request still active")
	}
	if store.Exists(e) {
		t.Fatal("canceled transfer was installed")
	}
	close(stop)
	retry := start()
	if retry == op {
		t.Fatal("retry must not reuse terminal ID")
	}
	await(retry, "completed")
	if err := store.Verify(ctx, e); err != nil {
		t.Fatal(err)
	}
	if w := resourceRequest(h, "POST", "/v1/operations/"+retry+"/cancel", "admin"); w.Code != 409 {
		t.Fatal("late cancel", w.Code)
	}
	await(retry, "completed")
}

func TestAdminSpeechKitMissingComponentsAndInventory(t *testing.T) {
	// Run through the public router and genuine downloader + store. A failed
	// second component must not erase or re-fetch the first on retry.
	files := map[string]string{"/vad": "vad-weights", "/license": "license", "/asr": "asr-weights"}
	var vad, license, asr atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/vad":
			vad.Add(1)
		case "/license":
			license.Add(1)
		case "/asr":
			if asr.Add(1) == 1 {
				w.WriteHeader(503)
				return
			}
		default:
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(files[r.URL.Path]))
	}))
	defer server.Close()
	entry := func(id, task string) model.Entry {
		payload := files["/"+task]
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
		return model.Entry{ID: id, Task: task, Version: "1", SourceURL: server.URL, Verification: model.VerificationVerified,
			Archive: &model.Archive{URL: server.URL + "/" + task, Size: int64(len(payload)), SHA256: digest},
			Files:   []model.FileEntry{{RelativePath: "model.onnx", Size: int64(len(payload)), SHA256: digest}}}
	}
	v, a := entry("silero-vad", "vad"), entry("sensevoice-int8", "asr")
	v.Archive.Companions = []model.Companion{{RelativePath: "LICENSE", URL: server.URL + "/license"}}
	v.Files = append(v.Files, model.FileEntry{RelativePath: "LICENSE", Size: 7, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("license")))})
	s, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	d, err := model.NewDownloader(model.DownloadOptions{Store: s, Client: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	catalog := &model.Catalog{Entries: []model.Entry{v, a}}
	h := ServiceHandler(ServiceOptions{AllowedHosts: []string{"example.com"}, Auth: resourceAuth, ModelAdmin: ModelAdminOptions{Store: s, Catalog: catalog, Download: d.Pull}})
	inv := func() modelInventory {
		t.Helper()
		w := resourceRequest(h, "GET", "/v1/model-inventory", "admin")
		var out modelInventory
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("inventory %d %s", w.Code, w.Body.String())
		}
		return out
	}
	kit := "/v1/model-downloads/dictation-basic"
	if w := resourceRequest(h, "POST", kit, "inference"); w.Code != 403 {
		t.Fatal("non-admin", w.Code)
	}
	if w := resourceRequest(h, "GET", "/v1/model-inventory", "inference"); w.Code != 403 {
		t.Fatal("inventory access", w.Code)
	}
	if got := inv().Items[v.ID]; got.Installed || got.Transfer != 18 {
		t.Fatalf("VAD inventory %+v", got)
	}
	run := func(want string, expected int64) {
		t.Helper()
		w := resourceRequest(h, "POST", kit, "admin")
		var ref struct {
			ID string `json:"operation_id"`
		}
		if w.Code != 202 || json.Unmarshal(w.Body.Bytes(), &ref) != nil {
			t.Fatalf("submit %d %s", w.Code, w.Body.String())
		}
		for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
			w = resourceRequest(h, "GET", "/v1/operations/"+ref.ID, "admin")
			var op struct {
				State string `json:"state"`
				downloadProgress
			}
			if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil {
				t.Fatal(err)
			}
			if op.State == want {
				if op.Total != expected || want == "completed" && op.Done != expected {
					t.Fatalf("wrong total: %+v", op)
				}
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("expected %s got %s", want, w.Body.String())
	}
	run("failed", 29)
	if !inv().Items[v.ID].Installed || inv().Items[a.ID].Installed {
		t.Fatal("partial kit was not preserved correctly")
	}
	run("completed", 11)
	if !inv().Items[a.ID].Installed || vad.Load() != 1 || license.Load() != 1 || asr.Load() != 2 {
		t.Fatal("successful components fetched again")
	}
	if err := os.Truncate(filepath.Join(s.Dir(v.ID, v.Version), "model.onnx"), 0); err != nil {
		t.Fatal(err)
	}
	if inv().Items[v.ID].Installed {
		t.Fatal("marker alone cannot prove installation")
	}
}
