package services

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

type stubServiceFocus struct{}

func (s *stubServiceFocus) CaptureTarget() (platform.TargetInfo, error) {
	return platform.TargetInfo{PID: 1, BundleID: "com.test.app", AppName: "TestApp", Verified: true, IsEditable: true}, nil
}

func (s *stubServiceFocus) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: true}, nil
}

type stubServiceDeliverer struct{}

func (s *stubServiceDeliverer) Deliver(_ platform.TargetInfo, _ string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	return platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "paste"}
}

func TestDictationService_ConfigHotkeyAndPreview(t *testing.T) {
	dir := t.TempDir()
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	rtSvc := NewRuntimeService(RuntimeConfig{})
	rwSvc := NewRewriteService(rtSvc)
	audioSvc := NewAudioService(nil)
	speechSvc := NewSpeechService(rtSvc, audioSvc)

	svc := NewDictationService(speechSvc, rwSvc, prefSvc, platform.Adapter{
		Focus:     &stubServiceFocus{},
		Deliverer: &stubServiceDeliverer{},
	})
	defer svc.Close()

	var mu sync.Mutex
	var events []dictation.SessionSnapshot
	svc.SetEmitFunc(func(eventName string, payload any) {
		if eventName != EventDictationState {
			return
		}
		if snap, ok := payload.(dictation.SessionSnapshot); ok {
			mu.Lock()
			events = append(events, snap)
			mu.Unlock()
		}
	})

	// 1. 默认配置为 Fast
	cfg := svc.GetConfig()
	if cfg.TextMode != "fast" {
		t.Fatalf("expected default textMode 'fast', got %q", cfg.TextMode)
	}

	// 2. 热键冲突拦截
	_, err = svc.UpdateHotkey(HotkeyUpdateRequest{
		PTTHotkey:     "Option+Space",
		ToggleHotkey:  "Option+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
		ShowHUD:       true,
	})
	if err == nil {
		t.Fatalf("expected HOTKEY_CONFLICT error for identical hotkeys")
	}

	// 3. 合法热键更新持久化
	res, err := svc.UpdateHotkey(HotkeyUpdateRequest{
		PTTHotkey:     "RightOption",
		ToggleHotkey:  "Ctrl+Shift+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
		ShowHUD:       true,
	})
	if err != nil {
		t.Fatalf("UpdateHotkey failed: %v", err)
	}
	if !res.Saved || res.Config.ToggleHotkey != "Ctrl+Shift+Space" {
		t.Fatalf("unexpected UpdateHotkey result: %+v", res)
	}

	// 4. HUD 预览推送 dictation.state 事件
	prev := svc.PreviewHUD("failed")
	if prev.State != dictation.StateFailed || !prev.DeliveryResult.RetainedForCopy {
		t.Fatalf("unexpected failed preview snapshot: %+v", prev)
	}
	svc.HideHUDPreview()

	mu.Lock()
	evCount := len(events)
	mu.Unlock()
	if evCount < 2 {
		t.Fatalf("expected at least 2 dictation.state events, got %d", evCount)
	}

	// 5. 无结果时 CopyLastResult 返回 NOT_FOUND
	if _, err := svc.CopyLastResult(); err == nil {
		t.Fatalf("expected error when no last result exists")
	}
}

func TestDictationService_StartRealtimeUsesValidCorePurpose(t *testing.T) {
	dir := t.TempDir()
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	rtSvc := NewRuntimeService(RuntimeConfig{})
	rwSvc := NewRewriteService(rtSvc)
	audioSvc := NewAudioService(nil)
	speechSvc := NewSpeechService(rtSvc, audioSvc)

	svc := NewDictationService(speechSvc, rwSvc, prefSvc, platform.Adapter{
		Focus:     &stubServiceFocus{},
		Deliverer: &stubServiceDeliverer{},
	})
	defer svc.Close()

	// 未连接 Daemon 时应报错，但绝不能是 Core 拒绝的 "unknown purpose" 参数错误。
	adapter := &speechServiceAdapter{svc: svc}
	_, err = adapter.StartRealtime(context.Background(), "", "", "auto", "fast")
	if err != nil && strings.Contains(err.Error(), "unknown purpose") {
		t.Fatalf("StartRealtime passed invalid purpose to Core: %v", err)
	}
}

type failingRegisterHotkey struct {
	mu          sync.Mutex
	registerErr error
	events      chan platform.HotkeyEvent
}

func (f *failingRegisterHotkey) Register(platform.HotkeyConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.registerErr
}
func (f *failingRegisterHotkey) Events() <-chan platform.HotkeyEvent { return f.events }
func (f *failingRegisterHotkey) Unregister() error                   { return nil }
func (f *failingRegisterHotkey) Close() error                        { return nil }
func (f *failingRegisterHotkey) setErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registerErr = err
}

func TestDictationService_SetShortcutCaptureDoesNotPersist(t *testing.T) {
	dir := t.TempDir()
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	svc := NewDictationService(NewSpeechService(NewRuntimeService(RuntimeConfig{}), NewAudioService(nil)), NewRewriteService(NewRuntimeService(RuntimeConfig{})), prefSvc, platform.Adapter{
		Focus:     &stubServiceFocus{},
		Deliverer: &stubServiceDeliverer{},
	})
	defer svc.Close()
	before := svc.GetConfig().Hotkey
	if err := svc.SetShortcutCapture(true); err != nil {
		t.Fatalf("SetShortcutCapture(true) failed: %v", err)
	}
	if err := svc.SetShortcutCapture(false); err != nil {
		t.Fatalf("SetShortcutCapture(false) failed: %v", err)
	}
	after := svc.GetConfig().Hotkey
	if after != before {
		t.Fatalf("shortcut capture must not persist hotkey change: before=%+v after=%+v", before, after)
	}
	if p, err := prefSvc.GetPreferences(); err != nil || p.Dictation.PTTHotkey != before.PTTHotkey || p.Dictation.ToggleHotkey != before.ToggleHotkey {
		t.Fatalf("shortcut capture must not change persisted preferences: %+v err=%v", p.Dictation, err)
	}
}

func TestDictationService_UpdateHotkeyRegisterFailureRestoresOld(t *testing.T) {
	dir := t.TempDir()
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	hk := &failingRegisterHotkey{events: make(chan platform.HotkeyEvent)}
	svc := NewDictationService(NewSpeechService(NewRuntimeService(RuntimeConfig{}), NewAudioService(nil)), NewRewriteService(NewRuntimeService(RuntimeConfig{})), prefSvc, platform.Adapter{
		Hotkey:    hk,
		Focus:     &stubServiceFocus{},
		Deliverer: &stubServiceDeliverer{},
	})
	defer svc.Close()
	if err := svc.StartHotkeyListener(); err != nil {
		t.Fatalf("StartHotkeyListener failed: %v", err)
	}
	old := svc.GetConfig().Hotkey
	hk.setErr(errors.New("input monitoring permission missing"))

	res, err := svc.UpdateHotkey(HotkeyUpdateRequest{
		PTTHotkey:     old.PTTHotkey,
		ToggleHotkey:  "Ctrl+Shift+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
		ShowHUD:       true,
	})
	if err != nil {
		t.Fatalf("UpdateHotkey register failure should return warning result, got err: %v", err)
	}
	if res.Saved || res.Active {
		t.Fatalf("failed registration must not report saved/active: %+v", res)
	}
	if res.Config.ToggleHotkey != old.ToggleHotkey {
		t.Fatalf("failed registration must restore old key in result, got %+v want old %+v", res.Config, old)
	}
	if got := svc.GetConfig().Hotkey.ToggleHotkey; got != old.ToggleHotkey {
		t.Fatalf("failed registration must restore persisted old key, got %q want %q", got, old.ToggleHotkey)
	}
	if strings.TrimSpace(res.Warning) == "" {
		t.Fatalf("expected warning describing failed registration")
	}
}

func TestHUDStylePersists(t *testing.T) {
	dir := t.TempDir()
	m, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	s := NewDictationService(nil, nil, NewPreferenceService(m, nil), platform.Adapter{})
	defer s.Close()
	if s.GetConfig().HUDStyle != "capsule" {
		t.Fatal("default")
	}
	before := m.GetPreferences()
	for _, style := range []string{"ink", "frost", "blue", "capsule"} {
		if err := s.SetHUDStyle(style); err != nil {
			t.Fatal(err)
		}
		restored, err := preferences.NewManager(dir)
		if err != nil || restored.GetPreferences().Dictation.HUDStyle != style {
			t.Fatal(style, err)
		}
		if _, err := m.SavePreferences(before); err != nil || m.GetPreferences().Dictation.HUDStyle != style {
			t.Fatal("stale settings", err)
		}
	}
	if s.SetHUDStyle("invalid") == nil || s.GetConfig().HUDStyle != "capsule" {
		t.Fatal("invalid style")
	}
}

type d06HotkeyStub struct {
	events chan platform.HotkeyEvent
}

func (h *d06HotkeyStub) Register(platform.HotkeyConfig) error { return nil }
func (h *d06HotkeyStub) Events() <-chan platform.HotkeyEvent  { return h.events }
func (h *d06HotkeyStub) Unregister() error                    { return nil }
func (h *d06HotkeyStub) Close() error                         { return nil }

type d06DelivererStub struct {
	calls atomic.Int32
	mu    sync.Mutex
	texts []string
}

func (d *d06DelivererStub) Deliver(_ platform.TargetInfo, text string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	d.calls.Add(1)
	d.mu.Lock()
	d.texts = append(d.texts, text)
	d.mu.Unlock()
	return platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "ax"}
}

func TestD06_HotkeyColdBackend_EndToEndWithSimulatedMicAndBackend(t *testing.T) {
	baseCap := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	openGate := make(chan struct{})
	openEntered := make(chan struct{})
	var openOnce sync.Once
	cap := &hookedCaptureProvider{
		fakeCaptureProvider: baseCap,
		onOpen: func(st *fakeCaptureStream) {
			st.emit(make([]byte, 640))
			st.emit(make([]byte, 320))
			openOnce.Do(func() { close(openEntered) })
			<-openGate
		},
	}

	rtSvc := NewRuntimeService(RuntimeConfig{})
	speechSvc := NewSpeechService(rtSvc, NewAudioService(cap))
	speechClient := &fakeSpeechClient{}
	speechSvc.clientFactory = func() (SpeechClient, error) { return speechClient, nil }

	hk := &d06HotkeyStub{events: make(chan platform.HotkeyEvent, 4)}
	del := &d06DelivererStub{}
	svc := NewDictationService(speechSvc, nil, nil, platform.Adapter{
		Hotkey:    hk,
		Focus:     &stubServiceFocus{},
		Deliverer: del,
	})
	defer svc.Close()

	backendGate := make(chan struct{})
	backendEntered := make(chan struct{})
	var backendOnce sync.Once
	var backendReady atomic.Bool
	svc.startup = &dictationStartupCoordinator{
		isReady: func() bool { return backendReady.Load() },
		connect: func(external bool) (RuntimeSnapshot, error) {
			if external {
				t.Error("expected ConnectOrStart(false)")
			}
			backendOnce.Do(func() { close(backendEntered) })
			<-backendGate
			rtSvc.mu.Lock()
			rtSvc.snapshot.Capabilities.ASR.Status = CapabilityAvailable
			rtSvc.snapshot.Capabilities.ASR.ModelID = "sensevoice-int8"
			rtSvc.mu.Unlock()
			backendReady.Store(true)
			return RuntimeSnapshot{Healthy: true}, nil
		},
		timeout: 2 * time.Second,
	}

	var mu sync.Mutex
	var states []dictation.State
	done := make(chan dictation.SessionSnapshot, 1)
	svc.SetEmitFunc(func(eventName string, payload any) {
		if eventName != EventDictationState {
			return
		}
		if snap, ok := payload.(dictation.SessionSnapshot); ok {
			mu.Lock()
			states = append(states, snap.State)
			mu.Unlock()
			if snap.State == dictation.StateCompleted || snap.State == dictation.StateFailed || snap.State == dictation.StateCancelled {
				select {
				case done <- snap:
				default:
				}
			}
		}
	})

	if err := svc.StartHotkeyListener(); err != nil {
		t.Fatal(err)
	}

	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown}
	<-openEntered
	<-backendEntered

	// 在 OpenCapture 与 ConnectOrStart(false) 均未返回时松开 PTT
	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp}
	close(openGate)
	close(backendGate)

	select {
	case snap := <-done:
		if snap.State != dictation.StateCompleted {
			t.Fatalf("expected Completed, got %+v", snap)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for dictation completion")
	}

	if del.calls.Load() != 1 {
		t.Fatalf("expected 1 delivery, got %d", del.calls.Load())
	}
	if len(speechClient.sessions) != 1 {
		t.Fatalf("expected 1 speech session, got %d", len(speechClient.sessions))
	}
	sess := speechClient.sessions[0]
	sess.mu.Lock()
	fed := sess.fedBytes
	finished := sess.finished
	sess.mu.Unlock()
	if fed != 640+320 || !finished {
		t.Fatalf("expected 960 bytes and finished=true, got fed=%d finished=%v", fed, finished)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, st := range states {
		if st == dictation.StatePreparing {
			t.Fatalf("cold start must not emit StatePreparing: %v", states)
		}
	}
}

func TestD06_HotkeyColdBackend_EscDuringColdStartCleansUp(t *testing.T) {
	cap := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	rtSvc := NewRuntimeService(RuntimeConfig{})
	speechSvc := NewSpeechService(rtSvc, NewAudioService(cap))
	speechClient := &fakeSpeechClient{}
	speechSvc.clientFactory = func() (SpeechClient, error) { return speechClient, nil }

	hk := &d06HotkeyStub{events: make(chan platform.HotkeyEvent, 4)}
	del := &d06DelivererStub{}
	svc := NewDictationService(speechSvc, nil, nil, platform.Adapter{
		Hotkey:    hk,
		Focus:     &stubServiceFocus{},
		Deliverer: del,
	})
	defer svc.Close()

	backendGate := make(chan struct{})
	defer close(backendGate)
	svc.startup = &dictationStartupCoordinator{
		isReady: func() bool { return false },
		connect: func(bool) (RuntimeSnapshot, error) {
			<-backendGate
			return RuntimeSnapshot{}, nil
		},
		timeout: 5 * time.Second,
	}

	done := make(chan dictation.SessionSnapshot, 1)
	svc.SetEmitFunc(func(eventName string, payload any) {
		if eventName != EventDictationState {
			return
		}
		if snap, ok := payload.(dictation.SessionSnapshot); ok && snap.State == dictation.StateCancelled {
			select {
			case done <- snap:
			default:
			}
		}
	})

	if err := svc.StartHotkeyListener(); err != nil {
		t.Fatal(err)
	}

	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown}
	deadline := time.Now().Add(time.Second)
	for svc.GetState().State != dictation.StateRecording {
		if time.Now().After(deadline) {
			t.Fatalf("never entered Recording: %+v", svc.GetState())
		}
		time.Sleep(5 * time.Millisecond)
	}

	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp}
	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventEscape}

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Esc did not cancel immediately while backend startup blocked")
	}
	if !cap.streams[0].stopped.Load() {
		t.Fatal("expected capture stream stopped on Esc")
	}
	if del.calls.Load() != 0 {
		t.Fatalf("expected 0 deliveries on Esc, got %d", del.calls.Load())
	}
}

func TestD06_HotkeyColdBackend_ReleaseEmptyDuringBackendWaitDoesNotCreateSession(t *testing.T) {
	cap := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	rtSvc := NewRuntimeService(RuntimeConfig{})
	speechSvc := NewSpeechService(rtSvc, NewAudioService(cap))
	speechClient := &fakeSpeechClient{}
	speechSvc.clientFactory = func() (SpeechClient, error) { return speechClient, nil }

	hk := &d06HotkeyStub{events: make(chan platform.HotkeyEvent, 4)}
	del := &d06DelivererStub{}
	svc := NewDictationService(speechSvc, nil, nil, platform.Adapter{
		Hotkey:    hk,
		Focus:     &stubServiceFocus{},
		Deliverer: del,
	})
	defer svc.Close()

	backendGate := make(chan struct{})
	backendEntered := make(chan struct{})
	var backendOnce sync.Once
	svc.startup = &dictationStartupCoordinator{
		isReady: func() bool { return false },
		connect: func(bool) (RuntimeSnapshot, error) {
			backendOnce.Do(func() { close(backendEntered) })
			<-backendGate
			rtSvc.mu.Lock()
			rtSvc.snapshot.Capabilities.ASR.Status = CapabilityAvailable
			rtSvc.snapshot.Capabilities.ASR.ModelID = "sensevoice-int8"
			rtSvc.mu.Unlock()
			return RuntimeSnapshot{Healthy: true}, nil
		},
		timeout: 2 * time.Second,
	}

	done := make(chan dictation.SessionSnapshot, 1)
	svc.SetEmitFunc(func(eventName string, payload any) {
		if eventName != EventDictationState {
			return
		}
		if snap, ok := payload.(dictation.SessionSnapshot); ok && snap.State == dictation.StateCompleted {
			select {
			case done <- snap:
			default:
			}
		}
	})

	if err := svc.StartHotkeyListener(); err != nil {
		t.Fatal(err)
	}

	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown}
	<-backendEntered
	deadline := time.Now().Add(time.Second)
	for svc.GetState().State != dictation.StateRecording {
		if time.Now().After(deadline) {
			t.Fatalf("never entered Recording: %+v", svc.GetState())
		}
		time.Sleep(5 * time.Millisecond)
	}

	// 等待后台启动期间松手且无音频帧
	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp}
	deadline = time.Now().Add(time.Second)
	for !cap.streams[0].stopped.Load() {
		if time.Now().After(deadline) {
			t.Fatal("stream did not stop on release")
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(backendGate)

	select {
	case snap := <-done:
		if snap.State != dictation.StateCompleted || snap.DeliveryResult.Status != platform.DeliveryStatusBlocked {
			t.Fatalf("expected Completed+Blocked for empty audio, got %+v", snap)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for empty completion")
	}

	if len(speechClient.sessions) != 0 {
		t.Fatalf("expected 0 speech sessions when released empty during backend wait, got %d", len(speechClient.sessions))
	}
	if del.calls.Load() != 0 {
		t.Fatalf("expected 0 deliveries, got %d", del.calls.Load())
	}
}
