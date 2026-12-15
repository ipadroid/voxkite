package services

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestCoreLifecycleWS(t *testing.T) {
	p := &fakeCaptureProvider{}
	s := NewSpeechService(nil, NewAudioService(p))
	cli := &fakeSpeechClient{}
	s.clientFactory = func() (SpeechClient, error) { return cli, nil }
	failures := 0
	s.SetCallbacks(nil, nil, func(name string, ev TaskProgressEvent) {
		if name != EventTaskFailed || !ev.Terminal {
			return
		}
		failures++
		s.mu.Lock()
		active := s.activeRT != nil
		s.mu.Unlock()
		if active || !p.streams[0].stopped.Load() {
			t.Error("terminal emitted before release")
		}
	})
	ref, e := s.StartRealtime(RealtimeStartRequest{Model: "fake"})
	if e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	h := s.activeRT
	s.mu.Unlock()
	cli.sessions[0].events <- speech.Event{Type: speech.EventError, Payload: speech.ErrorPayload{Terminal: true, Error: speech.ErrorBody{Message: "fixture failure"}}}
	if err := cli.sessions[0].Close(); err != nil {
		t.Fatal(err)
	}
	<-h.eventDone
	if e = s.CancelRealtime(ref.SessionID); e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	retired := s.activeRT == nil
	s.mu.Unlock()
	stopped := p.streams[0].stopped.Load()

	if failures != 1 {
		t.Errorf("got %d terminal events, want 1", failures)
	}
	if !retired {
		t.Error("terminal ASR retained the active session")
	}
	if !stopped {
		t.Error("terminal ASR left the capture stream open")
	}
}

func TestCoreLifecycleDeviceLost(t *testing.T) {
	p := &fakeCaptureProvider{}
	s := NewSpeechService(nil, NewAudioService(p))
	cli := &fakeSpeechClient{}
	s.clientFactory = func() (SpeechClient, error) { return cli, nil }
	_, e := s.StartRealtime(RealtimeStartRequest{Model: "fake"})
	if e != nil {
		t.Fatal(e)
	}
	s.mu.Lock()
	h := s.activeRT
	s.mu.Unlock()
	p.streams[0].onStop()
	select {
	case <-h.eventDone:
	case <-time.After(2 * time.Second):
		if err := s.CancelRealtime(h.sessionID); err != nil {
			t.Fatal(err)
		}
		t.Fatal("reading a disconnected device did not retire the session")
	}
	s.mu.Lock()
	active := s.activeRT == h
	s.mu.Unlock()
	stopped := p.streams[0].stopped.Load()
	next, retryErr := s.StartRealtime(RealtimeStartRequest{Model: "fake"})

	if retryErr != nil {
		t.Errorf("retry after device disconnect: %v", retryErr)
	} else if err := s.CancelRealtime(next.SessionID); err != nil {
		t.Fatal(err)
	}
	if active || !stopped {
		t.Error("read error left the service busy")
	}
}

func TestCoreLifecycleMicTest(t *testing.T) {
	p := &fakeCaptureProvider{}
	a := NewAudioService(p)
	if _, err := a.StartMicTest(); err != nil {
		t.Fatal(err)
	}
	a.mu.Lock()
	done := a.micTestDone
	a.mu.Unlock()
	p.streams[0].onStop()
	<-done
	if err := a.StopMicTest(); err != nil {
		t.Fatal(err)
	}
	stopped := p.streams[0].stopped.Load()

	if !stopped {
		t.Error("mic test discarded its capture handle before stopping")
	}
}

func TestCoreLifecycleDiscovery(t *testing.T) {
	rt, srv := d07FakeRuntime(t, &d07FakeServer{}, os.Getpid(), nil, OwnershipManaged)
	path := filepath.Join(t.TempDir(), "mock.json")
	if err := os.WriteFile(path, []byte(`{"inference":"fixture","admin":"fixture"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, e := verifyVoxkiteIdentity(context.Background(), srv.URL, path); e != nil {
		t.Fatal(e)
	}
	if e := writeManagedState(rt.cfg.DataDir, ManagedRuntimeState{PID: os.Getpid(), Endpoint: srv.URL, TokenFile: path}); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	rt.monitorTick(ctx)
	if _, e := readManagedState(rt.cfg.DataDir); e != nil {
		t.Fatal("lost metadata on first tick")
	}

	rt.monitorTick(ctx)
	if found, err := discoverExistingDaemon(ctx, rt.cfg); found != nil || err == nil || !err.Retryable {
		t.Fatal("unknown identity must not be treated as permission to start")
	}
	if _, err := rt.startManagedLocked(ctx, false); err == nil {
		t.Fatal("starting a replacement on uncertain ownership must fail")
	}
	if found, err := discoverExistingDaemon(context.Background(), rt.cfg); found == nil || err != nil || found.ownership != OwnershipManaged || found.pid != os.Getpid() {
		t.Fatal("fresh probe must recover the same owner")
	}
	_, e := readManagedState(rt.cfg.DataDir)
	if _, err := verifyVoxkiteIdentity(context.Background(), srv.URL, path); err != nil {
		t.Fatal(err)
	}

	if e != nil {
		t.Error("lost ownership metadata due to expired check")
	}
}

func TestCoreLifecycleLateRefresh(t *testing.T) {
	entered := make(chan struct{})
	resume := make(chan struct{})
	done := make(chan struct{})
	mock := (&d07FakeServer{}).handler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			close(entered)
			<-resume
		}
		mock.ServeHTTP(w, r)
	}))
	defer srv.Close()
	c, e := NewRuntimeClient(srv.URL, TokenPair{Inference: "fixture", Admin: "fixture"})
	if e != nil {
		t.Fatal(e)
	}
	rt := &RuntimeService{client: c}
	go func() { defer close(done); _, _ = rt.refreshSnapshot(context.Background()) }()
	<-entered
	rt.mu.Lock()
	rt.client = nil
	rt.snapshot.ConnState = ConnDisconnected
	rt.snapshot.Epoch++
	rt.mu.Unlock()
	close(resume)
	<-done
	snap := rt.currentSnapshot()

	if snap.ConnState == ConnConnected || snap.Healthy {
		t.Error("old response replaced a disconnected snapshot")
	}
}

func TestCoreLifecycleFallback(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		reached := make(chan struct{})
		resume := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/text/rewrite" {
				w.WriteHeader(503)
				return
			}
			if r.URL.Path != "/v1/text/normalize" {
				t.Error("unexpected path")
				return
			}
			close(reached)
			<-resume
			if _, err := w.Write([]byte(`{"normalized_text":"meet at 4"}`)); err != nil {
				t.Error(err)
			}
		}))
		c, e := NewRuntimeClient(srv.URL, TokenPair{Inference: "fixture", Admin: "fixture"})
		if e != nil {
			t.Fatal(e)
		}
		s := NewRewriteService(&RuntimeService{client: c})
		done := make(chan struct{})
		var out ProcessTextResult
		var err error
		go func() {
			defer close(done)
			out, err = s.ProcessText(ProcessTextRequest{TaskID: "x", Text: "OrbitKite meet at 4", Mode: TextModeSmart, ProtectedTerms: []string{"OrbitKite"}})
		}()
		<-reached
		if cancel && !s.Cancel("x") {
			t.Error("test task disappeared")
		}
		close(resume)
		<-done
		srv.Close()

		var canceled *ServiceError
		if cancel && (!errors.As(err, &canceled) || canceled.Code != "CANCELLED") {
			t.Error("canceled fallback returned success")
		}
		if !cancel && (out.SelectedText != "OrbitKite meet at 4" || out.ActualMode != TextModeRaw || err != nil) {
			t.Error("fallback lost the explicitly protected term")
		}
	}
}

func TestCoreLifecycleHistory(t *testing.T) {
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	svc := NewPreferenceService(mgr, &fakePermissionChecker{})
	history := &preferenceHistoryAdapter{svc: svc}
	if err := history.AppendHistory(dictation.HistoryRecord{FinalText: "history disabled", DeliveryStatus: platform.DeliveryStatusDelivered}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetHistoryEnabled(true, false); err != nil {
		t.Fatal(err)
	}
	if items, err := svc.SearchHistory(""); err != nil || len(items) != 0 {
		t.Fatal("disabled history must not save an entry")
	}
	for _, status := range []platform.DeliveryStatus{platform.DeliveryStatusDelivered, platform.DeliveryStatusBlocked, platform.DeliveryStatusUnknown, platform.DeliveryStatusFailed} {
		if err := history.AppendHistory(dictation.HistoryRecord{FinalText: string(status), DeliveryStatus: status}); err != nil {
			t.Fatal(err)
		}
		items, err := svc.SearchHistory(string(status))
		if err != nil || len(items) != 1 || items[0].Status != string(status) {
			t.Errorf("history must preserve %s, got %+v, %v", status, items, err)
		}
	}
}

func TestCoreLifecycleFastDoesNotClaimLLM(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/text/normalize" {
			t.Errorf("unexpected route %s", r.URL.Path)
		}
		if _, err := w.Write([]byte(`{"normalized_text":"meeting"}`)); err != nil {
			t.Error(err)
		}
	}))
	defer srv.Close()
	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "fixture", Admin: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	svc := NewRewriteService(&RuntimeService{client: client})
	result, err := svc.ProcessText(ProcessTextRequest{Text: "OrbitKite meeting", Mode: TextModeFast, ProtectedTerms: []string{"OrbitKite"}})
	if err != nil || result.LLMInvoked || result.ActualMode != TextModeRaw || result.SelectedText != "OrbitKite meeting" {
		t.Errorf("unexpected Fast fallback: %+v, %v", result, err)
	}
}
