package llamacpp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type controlTestProcess struct {
	mu      sync.Mutex
	baseURL string
	stops   int
}

func (p *controlTestProcess) BaseURL() string { return p.baseURL }

func (p *controlTestProcess) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stops++
	return nil
}

func (p *controlTestProcess) stopCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stops
}

type controlTestStarter struct {
	mu      sync.Mutex
	baseURL string
	starts  int
	entered chan struct{}
	hold    chan struct{}
}

func (s *controlTestStarter) Start(ctx context.Context, spec llmruntime.ProcessSpec) (llmruntime.Process, error) {
	s.mu.Lock()
	s.starts++
	entered, hold := s.entered, s.hold
	s.mu.Unlock()
	if entered != nil {
		select {
		case entered <- struct{}{}:
		default:
		}
	}
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &controlTestProcess{baseURL: s.baseURL}, nil
}

func (s *controlTestStarter) startCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

func newControlTestSupervisor(t *testing.T, starter llmruntime.ProcessStarter, idle time.Duration) *llmruntime.Supervisor {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, llmruntime.ServerEntrypoint), []byte("#!/bin/sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	modelPath := filepath.Join(dir, "model.gguf")
	if err := os.WriteFile(modelPath, []byte("model"), 0o600); err != nil {
		t.Fatal(err)
	}
	sup, err := llmruntime.NewSupervisor(llmruntime.SupervisorOptions{
		InstallDir: dir,
		ModelPath:  modelPath,
		Starter:    starter,
		IdleUnload: idle,
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	t.Cleanup(func() { _ = sup.Close() })
	return sup
}

func newControlTestRewriter(sup *llmruntime.Supervisor, model string) *Rewriter {
	return &Rewriter{
		opts:       Options{Mode: ModeManaged, Model: model, Timeout: 5 * time.Second},
		server:     &managedServer{supervisor: sup},
		ownsServer: true,
		client:     &http.Client{Timeout: 5 * time.Second},
	}
}

func TestRewriterManagedStatusUnloadBusyAndReuse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer("ok")))
	}))
	defer server.Close()
	starter := &controlTestStarter{baseURL: server.URL}
	sup := newControlTestSupervisor(t, starter, time.Hour)
	r := newControlTestRewriter(sup, "m")
	defer func() { _ = r.Close() }()

	if state, ref, loadedAt, lastUsed := r.ManagedStatus("m"); state != "ABSENT" || ref != 0 || !loadedAt.IsZero() || !lastUsed.IsZero() {
		t.Fatalf("initial ManagedStatus = (%q, %d, %v, %v)", state, ref, loadedAt, lastUsed)
	}
	if r.ManagedCapable("other") || !r.ManagedCapable("m") {
		t.Fatal("ManagedCapable did not match the owned model id")
	}

	result, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
	if err != nil || result.Text != "ok" {
		t.Fatalf("Rewrite = %+v, %v", result, err)
	}
	state, ref, loadedAt, lastUsed := r.ManagedStatus("m")
	if state != "READY" || ref != 0 || loadedAt.IsZero() || lastUsed.IsZero() {
		t.Fatalf("resident ManagedStatus = (%q, %d, %v, %v)", state, ref, loadedAt, lastUsed)
	}
	if other, _, _, _ := r.ManagedStatus("other"); other != "ABSENT" {
		t.Fatalf("ManagedStatus(other) = %q, want ABSENT", other)
	}
	if err := r.UnloadManaged(context.Background(), "other"); err != nil {
		t.Fatalf("UnloadManaged(other): %v", err)
	}
	if !sup.Running() || starter.startCount() != 1 {
		t.Fatal("unloading another model touched the managed server")
	}

	if err := r.UnloadManaged(context.Background(), "m"); err != nil {
		t.Fatalf("UnloadManaged(m): %v", err)
	}
	if state, ref, loadedAt, lastUsed := r.ManagedStatus("m"); state != "ABSENT" || ref != 0 || !loadedAt.IsZero() || !lastUsed.IsZero() {
		t.Fatalf("unloaded ManagedStatus = (%q, %d, %v, %v)", state, ref, loadedAt, lastUsed)
	}
	if sup.Running() {
		t.Fatal("UnloadManaged left the managed process running")
	}
	if got, _, _, _ := r.ManagedStatus("m"); got != "ABSENT" {
		t.Fatalf("ManagedStatus after unload = %q, want ABSENT", got)
	}

	if result, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart}); err != nil || result.Text != "ok" {
		t.Fatalf("Rewrite after unload = %+v, %v", result, err)
	}
	if state, _, _, _ := r.ManagedStatus("m"); state != "READY" {
		t.Fatalf("status after reuse = %q, want READY", state)
	}
	if starter.startCount() != 2 {
		t.Fatalf("starts after reuse = %d, want 2", starter.startCount())
	}
}

func TestRewriterManagedUnloadRejectsBusyRequest(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer("ok")))
	}))
	defer server.Close()
	starter := &controlTestStarter{baseURL: server.URL}
	sup := newControlTestSupervisor(t, starter, time.Hour)
	r := newControlTestRewriter(sup, "m")
	defer func() { _ = r.Close() }()

	done := make(chan error, 1)
	go func() {
		_, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart})
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("rewrite did not reach the server")
	}
	state, ref, _, _ := r.ManagedStatus("m")
	if state != "READY" || ref != 1 {
		t.Fatalf("busy ManagedStatus = (%q, %d), want READY/1", state, ref)
	}
	if err := r.UnloadManaged(context.Background(), "m"); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("UnloadManaged while busy = %v, want MODEL_NOT_READY", err)
	}
	if !sup.Running() {
		t.Fatal("busy UnloadManaged stopped the server")
	}
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Rewrite: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Rewrite did not finish")
	}
	if _, ref, _, _ := r.ManagedStatus("m"); ref != 0 {
		t.Fatalf("refCount after release = %d, want 0", ref)
	}
	if err := r.UnloadManaged(context.Background(), "m"); err != nil {
		t.Fatalf("UnloadManaged after release: %v", err)
	}
}

func TestRewriterManagedStatusFollowsAutoIdleUnload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer("ok")))
	}))
	defer server.Close()
	starter := &controlTestStarter{baseURL: server.URL}
	sup := newControlTestSupervisor(t, starter, 60*time.Millisecond)
	r := newControlTestRewriter(sup, "m")
	defer func() { _ = r.Close() }()

	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart}); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if state, _, _, _ := r.ManagedStatus("m"); state == "ABSENT" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state, ref, loadedAt, lastUsed := r.ManagedStatus("m"); state == "READY" || ref != 0 || !loadedAt.IsZero() || !lastUsed.IsZero() {
		t.Fatalf("ManagedStatus after idle unload = (%q, %d, %v, %v)", state, ref, loadedAt, lastUsed)
	}
	if starter.startCount() != 1 {
		t.Fatalf("status query restarted the server: starts=%d", starter.startCount())
	}
	if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "原文", Mode: speech.ModeSmart}); err != nil {
		t.Fatalf("Rewrite after idle unload: %v", err)
	}
	if starter.startCount() != 2 {
		t.Fatalf("starts after idle reuse = %d, want 2", starter.startCount())
	}
}

func TestExternalAndInjectedServersAreNotManaged(t *testing.T) {
	var requests int
	var mu sync.Mutex
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests++
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer("ok")))
	}))
	defer server.Close()
	external, err := New(Options{Endpoint: server.URL, Model: "m"})
	if err != nil {
		t.Fatalf("New external: %v", err)
	}
	if external.ManagedCapable("m") {
		t.Fatal("external rewriter claimed a managed server")
	}
	if state, ref, loadedAt, lastUsed := external.ManagedStatus("m"); state != "ABSENT" || ref != 0 || !loadedAt.IsZero() || !lastUsed.IsZero() {
		t.Fatalf("external ManagedStatus = (%q, %d, %v, %v)", state, ref, loadedAt, lastUsed)
	}
	if err := external.UnloadManaged(context.Background(), "m"); err != nil {
		t.Fatalf("external UnloadManaged: %v", err)
	}
	mu.Lock()
	got := requests
	mu.Unlock()
	if got != 0 {
		t.Fatalf("external UnloadManaged made %d requests, want 0", got)
	}

	fake := &fakeServer{baseURL: server.URL}
	injected, err := New(Options{Mode: ModeManaged, Model: "m", Server: fake})
	if err != nil {
		t.Fatalf("New injected: %v", err)
	}
	if injected.ManagedCapable("m") {
		t.Fatal("injected server was reported as managed")
	}
	if state, _, _, _ := injected.ManagedStatus("m"); state != "ABSENT" {
		t.Fatalf("injected ManagedStatus = %q, want ABSENT", state)
	}
	if err := injected.UnloadManaged(context.Background(), "m"); err != nil {
		t.Fatalf("injected UnloadManaged: %v", err)
	}
	if fake.closed != 0 || fake.acquired != 0 {
		t.Fatalf("injected server was touched: acquired=%d closed=%d", fake.acquired, fake.closed)
	}
}

func TestChatServiceStatusTracksManagedProcessLiveness(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer("ok")))
	}))
	defer server.Close()
	starter := &controlTestStarter{baseURL: server.URL}
	sup := newControlTestSupervisor(t, starter, 60*time.Millisecond)
	managed := &managedServer{supervisor: sup}
	svc, err := NewChatService(ChatOptions{
		ResolveModel: func(context.Context, string) (string, error) { return "/models/m.gguf", nil },
	})
	if err != nil {
		t.Fatalf("NewChatService: %v", err)
	}
	svc.newServer = func(Options) (Server, error) { return managed, nil }
	defer func() { _ = svc.Close() }()

	if state, _, _, _ := svc.Status("m"); state != "ABSENT" {
		t.Fatalf("initial Status = %q, want ABSENT", state)
	}
	if err := svc.Load(context.Background(), "m"); err != nil {
		t.Fatalf("Load: %v", err)
	}
	state, ref, loadedAt, lastUsed := svc.Status("m")
	if state != "READY" || ref != 0 || loadedAt.IsZero() || lastUsed.IsZero() {
		t.Fatalf("loaded Status = (%q, %d, %v, %v)", state, ref, loadedAt, lastUsed)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if state, _, _, _ := svc.Status("m"); state == "ABSENT" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if state, ref, loadedAt, lastUsed := svc.Status("m"); state == "READY" || ref != 0 || !loadedAt.IsZero() || !lastUsed.IsZero() {
		t.Fatalf("idle Status = (%q, %d, %v, %v), want ABSENT", state, ref, loadedAt, lastUsed)
	}
	if starter.startCount() != 1 {
		t.Fatalf("Status restarted the managed server: starts=%d", starter.startCount())
	}
	if err := svc.Load(context.Background(), "m"); err != nil {
		t.Fatalf("Load after idle unload: %v", err)
	}
	if state, _, _, _ := svc.Status("m"); state != "READY" {
		t.Fatalf("Status after reuse = %q, want READY", state)
	}
	if starter.startCount() != 2 {
		t.Fatalf("starts after reuse = %d, want 2", starter.startCount())
	}
	if err := svc.Unload(context.Background(), "m"); err != nil {
		t.Fatalf("Unload: %v", err)
	}
	if state, _, _, _ := svc.Status("m"); state != "ABSENT" {
		t.Fatalf("Status after unload = %q, want ABSENT", state)
	}
}

func TestChatServiceStatusDoesNotBlockDuringManagedStartup(t *testing.T) {
	starter := &controlTestStarter{baseURL: "http://127.0.0.1:9999", entered: make(chan struct{}, 1), hold: make(chan struct{})}
	var release sync.Once
	unblock := func() { release.Do(func() { close(starter.hold) }) }
	defer unblock()
	sup := newControlTestSupervisor(t, starter, time.Hour)
	managed := &managedServer{supervisor: sup}
	svc, err := NewChatService(ChatOptions{
		ResolveModel: func(context.Context, string) (string, error) { return "/models/m.gguf", nil },
	})
	if err != nil {
		t.Fatalf("NewChatService: %v", err)
	}
	svc.newServer = func(Options) (Server, error) { return managed, nil }
	defer func() { _ = svc.Close() }()

	loaded := make(chan error, 1)
	go func() { loaded <- svc.Load(context.Background(), "m") }()
	select {
	case <-starter.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("managed server did not start")
	}

	result := make(chan string, 1)
	go func() {
		state, _, _, _ := svc.Status("m")
		result <- state
	}()
	select {
	case state := <-result:
		if state != "ABSENT" {
			t.Fatalf("status during startup = %q, want ABSENT", state)
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatal("Status blocked on a starting managed server")
	}
	unblock()
	select {
	case err := <-loaded:
		if err != nil {
			t.Fatalf("Load after startup: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Load did not finish")
	}
	if state, _, _, _ := svc.Status("m"); state != "READY" {
		t.Fatalf("status after startup = %q, want READY", state)
	}
}
