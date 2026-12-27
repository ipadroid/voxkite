package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/llamacpp"
	"github.com/ipadroid/voxkite/server/middleware"
)

const llmAdminResidencyModelID = "qwen3.5-0.8b-q4-k-m"

type llmAdminResidencyFixture struct {
	runtime   *serveRuntime
	llmID     string
	modelPath string
}

func newLLMAdminResidencyFixture(t *testing.T, chatIdle time.Duration) *llmAdminResidencyFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	writeFakeLlamaServer(t)

	content := []byte("fake gguf payload")
	sum := sha256.Sum256(content)
	shaHex := hex.EncodeToString(sum[:])
	entries := []model.Entry{
		{
			ID:           llmAdminResidencyModelID,
			Task:         "llm",
			Version:      "1.0.0",
			Verification: model.VerificationUnverified,
			Files:        []model.FileEntry{{RelativePath: "model.gguf", Size: int64(len(content)), SHA256: shaHex}},
		},
		{
			ID:           "other-model",
			Task:         "asr",
			Version:      "1.0.0",
			Verification: model.VerificationVerified,
			Files:        []model.FileEntry{{RelativePath: "model.bin", Size: 1}},
		},
	}

	root := t.TempDir()
	store, err := model.NewStore(model.StoreOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	llmEntry := entries[0]
	dir := filepath.Join(root, llmEntry.ID, llmEntry.Version)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model.gguf"), content, 0600); err != nil {
		t.Fatal(err)
	}
	writeDemoInstalledMarker(t, root, llmEntry)

	cfg := config.Default()
	cfg.Runtime.Mode = "embedded"
	cfg.Models.AllowUnverified = false
	if chatIdle > 0 {
		cfg.Text.Cleanup.IdleUnload = config.Duration(chatIdle)
	}
	r := &serveRuntime{
		config:  cfg,
		catalog: &model.Catalog{Entries: entries},
		store:   store,
		ready:   func() bool { return true },
		load:    func(context.Context, model.Entry) error { return speech.ErrUnsupported },
		unload:  func(context.Context, string) error { return speech.ErrUnsupported },
		status:  func(context.Context, string) (model.Status, error) { return model.Status{}, speech.ErrUnsupported },
	}
	r.buildChatLLM()
	if r.chatLLM == nil {
		t.Fatal("chatLLM was not built for the installed runtime")
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("close runtime: %v", err)
		}
	})
	return &llmAdminResidencyFixture{
		runtime:   r,
		llmID:     llmEntry.ID,
		modelPath: filepath.Join(dir, "model.gguf"),
	}
}

type llmAdminResidencyDo func(method, path string) *httptest.ResponseRecorder

func newLLMAdminResidencyDo(t *testing.T, r *serveRuntime) llmAdminResidencyDo {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	h := r.handler(ctx, func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeAdmin, middleware.ScopeInference), nil
	}, nil)
	return func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "http://localhost:18080"+path, nil)
		req.Header.Set("Authorization", "Bearer test")
		w := httptest.NewRecorder()
		h.ServeHTTP(&uploadDeadlineRecorder{ResponseRecorder: w}, req)
		return w
	}
}

type llmAdminResidencyStatus struct {
	ID       string     `json:"id"`
	State    string     `json:"state"`
	RefCount int        `json:"ref_count"`
	LoadedAt *time.Time `json:"loaded_at"`
	LastUsed *time.Time `json:"last_used"`
}

func getLLMAdminResidencyStatus(t *testing.T, doReq llmAdminResidencyDo, id string) llmAdminResidencyStatus {
	t.Helper()
	w := doReq(http.MethodGet, "/v1/models/"+id+"/status")
	if w.Code != http.StatusOK {
		t.Fatalf("GET status %s: code=%d body=%s", id, w.Code, w.Body.String())
	}
	var st llmAdminResidencyStatus
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatalf("decode status: %v body=%s", err, w.Body.String())
	}
	return st
}

func waitLLMAdminResidencyOperation(t *testing.T, doReq llmAdminResidencyDo, body []byte) {
	t.Helper()
	var op struct {
		ID string `json:"operation_id"`
	}
	if err := json.Unmarshal(body, &op); err != nil || op.ID == "" {
		t.Fatalf("decode operation_id: %v body=%s", err, body)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := doReq(http.MethodGet, "/v1/operations/"+op.ID)
		if w.Code != http.StatusOK {
			t.Fatalf("poll operation: code=%d body=%s", w.Code, w.Body.String())
		}
		var st struct {
			State     string `json:"state"`
			ErrorCode string `json:"error_code"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &st)
		if st.State == "completed" {
			return
		}
		if st.State == "failed" {
			t.Fatalf("operation failed: %s", w.Body.String())
		}
		if time.Now().After(deadline) {
			t.Fatalf("operation timed out: %s", w.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func postLLMAdminResidencyWait(t *testing.T, doReq llmAdminResidencyDo, path string) {
	t.Helper()
	w := doReq(http.MethodPost, path)
	if w.Code != http.StatusAccepted {
		t.Fatalf("POST %s: code=%d body=%s", path, w.Code, w.Body.String())
	}
	waitLLMAdminResidencyOperation(t, doReq, w.Body.Bytes())
}

func newLLMAdminResidencyCleanup(t *testing.T, modelID, modelPath string, idle time.Duration) *llamacpp.Rewriter {
	t.Helper()
	dir, err := demoRuntimeDir()
	if err != nil {
		t.Fatalf("demoRuntimeDir: %v", err)
	}
	cleanup, err := llamacpp.New(llamacpp.Options{
		Mode:       llamacpp.ModeManaged,
		Model:      modelID,
		ModelPath:  modelPath,
		RuntimeDir: dir,
		Threads:    4,
		CtxSize:    2048,
		IdleUnload: idle,
		Timeout:    10 * time.Second,
	})
	if err != nil {
		t.Fatalf("llamacpp.New: %v", err)
	}
	return cleanup
}

type llmAdminResidencyCleanupStub struct {
	mu          sync.Mutex
	modelID     string
	state       string
	ref         int
	loadedAt    time.Time
	lastUsed    time.Time
	unloadErr   error
	unloadCalls int
}

func (s *llmAdminResidencyCleanupStub) Rewrite(context.Context, rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	return rewrite.RewriteResult{}, nil
}

func (s *llmAdminResidencyCleanupStub) Close() error { return nil }

func (s *llmAdminResidencyCleanupStub) ManagedStatus(modelID string) (string, int, time.Time, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if modelID != s.modelID {
		return "ABSENT", 0, time.Time{}, time.Time{}
	}
	return s.state, s.ref, s.loadedAt, s.lastUsed
}

func (s *llmAdminResidencyCleanupStub) UnloadManaged(ctx context.Context, modelID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if modelID != s.modelID {
		return nil
	}
	s.unloadCalls++
	if s.unloadErr != nil {
		return s.unloadErr
	}
	s.state = "ABSENT"
	s.ref = 0
	s.loadedAt = time.Time{}
	s.lastUsed = time.Time{}
	return nil
}

func TestServeLLMCleanupResidencyStatusUnloadAndReuse(t *testing.T) {
	f := newLLMAdminResidencyFixture(t, 0)
	cleanup := newLLMAdminResidencyCleanup(t, f.llmID, f.modelPath, time.Hour)
	f.runtime.rewriter = cleanup
	f.runtime.wireLLMModelControl()
	doReq := newLLMAdminResidencyDo(t, f.runtime)

	if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "ABSENT" || st.RefCount != 0 || st.LoadedAt != nil || st.LastUsed != nil {
		t.Fatalf("initial status = %+v, want ABSENT", st)
	}
	if state, _, _, _ := f.runtime.chatLLM.Status(f.llmID); state != "ABSENT" {
		t.Fatalf("status query changed chat state to %q", state)
	}
	if state, _, _, _ := cleanup.ManagedStatus(f.llmID); state != "ABSENT" {
		t.Fatalf("status query changed cleanup state to %q", state)
	}

	result, err := cleanup.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err != nil || result.Text != "整理后的文本" {
		t.Fatalf("cleanup Rewrite = %+v, %v", result, err)
	}
	st := getLLMAdminResidencyStatus(t, doReq, f.llmID)
	if st.State != "READY" || st.RefCount != 0 || st.LoadedAt == nil || st.LastUsed == nil {
		t.Fatalf("cleanup resident status = %+v, want READY with timestamps", st)
	}
	if state, _, _, _ := f.runtime.chatLLM.Status(f.llmID); state != "ABSENT" {
		t.Fatalf("chat service status = %q, want ABSENT", state)
	}
	firstLoadedAt := *st.LoadedAt

	postLLMAdminResidencyWait(t, doReq, "/v1/models/"+f.llmID+"/load")
	if state, _, _, _ := f.runtime.chatLLM.Status(f.llmID); state != "ABSENT" {
		t.Fatalf("manual load started a second chat process: state=%q", state)
	}
	st = getLLMAdminResidencyStatus(t, doReq, f.llmID)
	if st.State != "READY" || st.LoadedAt == nil || !st.LoadedAt.Equal(firstLoadedAt) {
		t.Fatalf("status after reuse load = %+v, want same resident process", st)
	}

	postLLMAdminResidencyWait(t, doReq, "/v1/models/"+f.llmID+"/unload")
	st = getLLMAdminResidencyStatus(t, doReq, f.llmID)
	if st.State != "ABSENT" || st.RefCount != 0 || st.LoadedAt != nil || st.LastUsed != nil {
		t.Fatalf("status after unload = %+v, want ABSENT", st)
	}
	if state, _, _, _ := cleanup.ManagedStatus(f.llmID); state != "ABSENT" {
		t.Fatalf("cleanup status after unload = %q, want ABSENT", state)
	}

	result, err = cleanup.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err != nil || result.Text != "整理后的文本" {
		t.Fatalf("cleanup Rewrite after unload = %+v, %v", result, err)
	}
	st = getLLMAdminResidencyStatus(t, doReq, f.llmID)
	if st.State != "READY" || st.LoadedAt == nil {
		t.Fatalf("status after rewrite reuse = %+v, want READY", st)
	}
}

func TestServeLLMCleanupResidencyAutoIdleUnload(t *testing.T) {
	f := newLLMAdminResidencyFixture(t, 0)
	cleanup := newLLMAdminResidencyCleanup(t, f.llmID, f.modelPath, 80*time.Millisecond)
	f.runtime.rewriter = cleanup
	f.runtime.wireLLMModelControl()
	doReq := newLLMAdminResidencyDo(t, f.runtime)

	if _, err := cleanup.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart}); err != nil {
		t.Fatalf("cleanup Rewrite: %v", err)
	}
	if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "READY" || st.LoadedAt == nil {
		t.Fatalf("status after Rewrite = %+v, want READY", st)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		st := getLLMAdminResidencyStatus(t, doReq, f.llmID)
		if st.State == "ABSENT" {
			if st.RefCount != 0 || st.LoadedAt != nil || st.LastUsed != nil {
				t.Fatalf("idle status = %+v, want empty ABSENT", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("cleanup status stayed %q after idle timeout", st.State)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if state, _, _, _ := f.runtime.chatLLM.Status(f.llmID); state != "ABSENT" {
		t.Fatalf("chat service started during cleanup idle transition: %q", state)
	}
	time.Sleep(120 * time.Millisecond)
	if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "ABSENT" {
		t.Fatalf("idle status query restarted the cleanup process: %+v", st)
	}
	if _, err := cleanup.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart}); err != nil {
		t.Fatalf("cleanup Rewrite after auto idle unload: %v", err)
	}
	if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "READY" || st.LoadedAt == nil {
		t.Fatalf("status after auto idle reuse = %+v, want READY", st)
	}
}

func TestServeLLMIndependentChatFallbackAndExternalCleanup(t *testing.T) {
	t.Run("chat with external cleanup", func(t *testing.T) {
		f := newLLMAdminResidencyFixture(t, 0)
		external, err := llamacpp.New(llamacpp.Options{Endpoint: "http://127.0.0.1:1", Model: f.llmID})
		if err != nil {
			t.Fatalf("external llamacpp.New: %v", err)
		}
		f.runtime.rewriter = external
		f.runtime.wireLLMModelControl()
		doReq := newLLMAdminResidencyDo(t, f.runtime)

		if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "ABSENT" {
			t.Fatalf("initial status = %+v, want ABSENT", st)
		}
		postLLMAdminResidencyWait(t, doReq, "/v1/models/"+f.llmID+"/load")
		if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "READY" || st.LoadedAt == nil {
			t.Fatalf("chat loaded status = %+v, want READY", st)
		}
		postLLMAdminResidencyWait(t, doReq, "/v1/models/"+f.llmID+"/unload")
		if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "ABSENT" {
			t.Fatalf("chat unloaded status = %+v, want ABSENT", st)
		}
	})

	t.Run("uninstalled runtime preserves unavailable", func(t *testing.T) {
		f := newLLMAdminResidencyFixture(t, 0)
		external, err := llamacpp.New(llamacpp.Options{Endpoint: "http://127.0.0.1:1", Model: f.llmID})
		if err != nil {
			t.Fatalf("external llamacpp.New: %v", err)
		}
		if err := f.runtime.chatLLM.Close(); err != nil {
			t.Fatalf("Close chatLLM: %v", err)
		}
		f.runtime.chatLLM = nil
		f.runtime.rewriter = external
		f.runtime.wireLLMModelControl()
		doReq := newLLMAdminResidencyDo(t, f.runtime)
		if w := doReq(http.MethodGet, "/v1/models/"+f.llmID+"/status"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
			t.Fatalf("missing runtime status: code=%d body=%s", w.Code, w.Body.String())
		}
		if w := doReq(http.MethodPost, "/v1/models/"+f.llmID+"/unload"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
			t.Fatalf("missing runtime unload: code=%d body=%s", w.Code, w.Body.String())
		}
	})

	t.Run("non llm falls back", func(t *testing.T) {
		f := newLLMAdminResidencyFixture(t, 0)
		var mu sync.Mutex
		var statusID, unloadID string
		now := time.Now().UTC().Truncate(time.Second)
		f.runtime.status = func(ctx context.Context, id string) (model.Status, error) {
			mu.Lock()
			statusID = id
			mu.Unlock()
			return model.Status{ModelID: id, State: model.StateReady, RefCount: 3, LoadedAt: now, LastUsed: now}, nil
		}
		f.runtime.unload = func(ctx context.Context, id string) error {
			mu.Lock()
			unloadID = id
			mu.Unlock()
			return nil
		}
		f.runtime.wireLLMModelControl()
		doReq := newLLMAdminResidencyDo(t, f.runtime)

		st := getLLMAdminResidencyStatus(t, doReq, "other-model")
		if st.State != "READY" || st.RefCount != 3 {
			t.Fatalf("fallback status = %+v, want READY ref 3", st)
		}
		mu.Lock()
		gotStatus := statusID
		mu.Unlock()
		if gotStatus != "other-model" {
			t.Fatalf("fallback status id = %q", gotStatus)
		}
		postLLMAdminResidencyWait(t, doReq, "/v1/models/other-model/unload")
		mu.Lock()
		gotUnload := unloadID
		mu.Unlock()
		if gotUnload != "other-model" {
			t.Fatalf("fallback unload id = %q", gotUnload)
		}
	})
}

func TestServeLLMMergesChatAndCleanupResidency(t *testing.T) {
	f := newLLMAdminResidencyFixture(t, 0)
	stub := &llmAdminResidencyCleanupStub{modelID: f.llmID, state: "ABSENT"}
	f.runtime.rewriter = stub
	f.runtime.wireLLMModelControl()
	doReq := newLLMAdminResidencyDo(t, f.runtime)

	postLLMAdminResidencyWait(t, doReq, "/v1/models/"+f.llmID+"/load")
	chatState, chatRef, chatLoadedAt, chatLastUsed := f.runtime.chatLLM.Status(f.llmID)
	if chatState != "READY" || chatRef != 0 || chatLoadedAt.IsZero() || chatLastUsed.IsZero() {
		t.Fatalf("chat status = (%q, %d, %v, %v)", chatState, chatRef, chatLoadedAt, chatLastUsed)
	}
	stub.mu.Lock()
	stub.loadedAt = chatLoadedAt.Add(-time.Hour)
	stub.lastUsed = chatLastUsed.Add(time.Hour)
	stub.state = "READY"
	stub.ref = 2
	cleanupLoadedAt := stub.loadedAt
	cleanupLastUsed := stub.lastUsed
	stub.mu.Unlock()

	st := getLLMAdminResidencyStatus(t, doReq, f.llmID)
	if st.State != "READY" || st.RefCount != 2 || st.LoadedAt == nil || !st.LoadedAt.Equal(cleanupLoadedAt) || st.LastUsed == nil || !st.LastUsed.Equal(cleanupLastUsed) {
		t.Fatalf("merged status = %+v, want READY ref 2 loaded %v last %v", st, cleanupLoadedAt, cleanupLastUsed)
	}

	if w := doReq(http.MethodPost, "/v1/models/"+f.llmID+"/unload"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "MODEL_NOT_READY") {
		t.Fatalf("busy unload: code=%d body=%s, want 409 MODEL_NOT_READY", w.Code, w.Body.String())
	}
	stub.mu.Lock()
	stubCalls := stub.unloadCalls
	stub.mu.Unlock()
	if stubCalls != 0 {
		t.Fatalf("busy unload called cleanup UnloadManaged %d times", stubCalls)
	}
	if state, _, _, _ := f.runtime.chatLLM.Status(f.llmID); state != "READY" {
		t.Fatalf("busy cleanup unload changed chat state to %q", state)
	}

	stub.mu.Lock()
	stub.ref = 0
	stub.mu.Unlock()
	postLLMAdminResidencyWait(t, doReq, "/v1/models/"+f.llmID+"/unload")
	stub.mu.Lock()
	stubCalls = stub.unloadCalls
	stub.mu.Unlock()
	if stubCalls != 1 {
		t.Fatalf("idle unload called cleanup UnloadManaged %d times, want 1", stubCalls)
	}
	if state, _, _, _ := f.runtime.chatLLM.Status(f.llmID); state != "ABSENT" {
		t.Fatalf("chat status after unload = %q, want ABSENT", state)
	}
	if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "ABSENT" || st.RefCount != 0 || st.LoadedAt != nil || st.LastUsed != nil {
		t.Fatalf("status after unload = %+v, want ABSENT", st)
	}
}

func TestServeLLMChatStatusAfterIdleUnload(t *testing.T) {
	f := newLLMAdminResidencyFixture(t, 80*time.Millisecond)
	f.runtime.wireLLMModelControl()
	doReq := newLLMAdminResidencyDo(t, f.runtime)

	postLLMAdminResidencyWait(t, doReq, "/v1/models/"+f.llmID+"/load")
	if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "READY" || st.LoadedAt == nil {
		t.Fatalf("loaded chat status = %+v, want READY", st)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		st := getLLMAdminResidencyStatus(t, doReq, f.llmID)
		if st.State == "ABSENT" {
			if st.RefCount != 0 || st.LoadedAt != nil || st.LastUsed != nil {
				t.Fatalf("idle chat status = %+v, want empty ABSENT", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("chat status stayed %q after idle timeout", st.State)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if state, _, _, _ := f.runtime.chatLLM.Status(f.llmID); state != "ABSENT" {
		t.Fatalf("chat service status after idle unload = %q, want ABSENT", state)
	}
	time.Sleep(120 * time.Millisecond)
	if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "ABSENT" {
		t.Fatalf("status query restarted idle chat process: %+v", st)
	}
	postLLMAdminResidencyWait(t, doReq, "/v1/models/"+f.llmID+"/load")
	if st := getLLMAdminResidencyStatus(t, doReq, f.llmID); st.State != "READY" || st.LoadedAt == nil {
		t.Fatalf("chat status after reload = %+v, want READY", st)
	}
}

func TestServeLLMLoadReuseKeepsModelAdmission(t *testing.T) {
	f := newLLMAdminResidencyFixture(t, 0)
	now := time.Now().UTC()
	stub := &llmAdminResidencyCleanupStub{modelID: f.llmID, state: "READY", loadedAt: now, lastUsed: now}
	f.runtime.rewriter = stub
	f.runtime.wireLLMModelControl()
	doReq := newLLMAdminResidencyDo(t, f.runtime)

	if err := os.Remove(f.modelPath); err != nil {
		t.Fatalf("remove model file: %v", err)
	}
	w := doReq(http.MethodPost, "/v1/models/"+f.llmID+"/load")
	if w.Code != http.StatusAccepted {
		t.Fatalf("load: code=%d body=%s", w.Code, w.Body.String())
	}
	var op struct {
		ID string `json:"operation_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.ID == "" {
		t.Fatalf("decode operation_id: %v body=%s", err, w.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		opResp := doReq(http.MethodGet, "/v1/operations/"+op.ID)
		if opResp.Code != http.StatusOK {
			t.Fatalf("poll operation: code=%d body=%s", opResp.Code, opResp.Body.String())
		}
		var st struct {
			State     string `json:"state"`
			ErrorCode string `json:"error_code"`
		}
		_ = json.Unmarshal(opResp.Body.Bytes(), &st)
		if st.State == "failed" {
			if st.ErrorCode == "" {
				t.Fatalf("failed operation without error_code: %s", opResp.Body.String())
			}
			break
		}
		if st.State == "completed" {
			t.Fatalf("load bypassed model admission: %s", opResp.Body.String())
		}
		if time.Now().After(deadline) {
			t.Fatalf("load operation timed out: %s", opResp.Body.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state, _, _, _ := f.runtime.chatLLM.Status(f.llmID); state != "ABSENT" {
		t.Fatalf("failed admission load started chat service: %q", state)
	}
}
