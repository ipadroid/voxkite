package services

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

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
