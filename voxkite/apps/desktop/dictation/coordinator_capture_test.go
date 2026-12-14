package dictation

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

type captureFakeHotkey struct {
	mu          sync.Mutex
	registers   []platform.HotkeyConfig
	registerErr error
	events      chan platform.HotkeyEvent
}

func (f *captureFakeHotkey) Register(cfg platform.HotkeyConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.registers = append(f.registers, cfg)
	return f.registerErr
}

func (f *captureFakeHotkey) Events() <-chan platform.HotkeyEvent { return f.events }

func (f *captureFakeHotkey) Unregister() error { return nil }

func (f *captureFakeHotkey) Close() error { return nil }

func (f *captureFakeHotkey) registerCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.registers)
}

func TestCoordinator_ShortcutCaptureIsolatesGlobalTriggersAndTimesOut(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "不应识别"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, BundleID: "com.apple.TextEdit", AppName: "TextEdit", Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}
	coord := NewCoordinator(Dependencies{
		Focus:     focus,
		Deliverer: deliverer,
		Speech:    speech,
	}, DefaultConfig())
	defer coord.Close()
	coord.captureTimeout = 40 * time.Millisecond

	if err := coord.SetShortcutCapture(true); err != nil {
		t.Fatalf("SetShortcutCapture(true) failed: %v", err)
	}
	if !coord.ShortcutCapture() {
		t.Fatalf("expected shortcut capture active")
	}
	// 录入期间全局触发与手动启动均被隔离/拒绝。
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption"})
	if err := coord.StartManual(); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy entering session during capture, got %v", err)
	}
	if coord.StateSnapshot().State != StateIdle {
		t.Fatalf("capture must not start a session, got %s", coord.StateSnapshot().State)
	}
	// 看门超时后自动恢复（不落盘概念在内存态即可见）。
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && coord.ShortcutCapture() {
		time.Sleep(5 * time.Millisecond)
	}
	if coord.ShortcutCapture() {
		t.Fatalf("expected capture watchdog to clear shortcut capture")
	}
	if err := coord.SetShortcutCapture(false); err != nil {
		t.Fatalf("SetShortcutCapture(false) failed: %v", err)
	}
}

func TestCoordinator_ShortcutCaptureRejectedDuringActiveSession(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "hello"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	coord := NewCoordinator(Dependencies{
		Focus:     focus,
		Deliverer: &fakeTextDeliverer{focus: focus},
		Speech:    speech,
	}, DefaultConfig())
	defer coord.Close()

	if err := coord.StartManual(); err != nil {
		t.Fatalf("StartManual failed: %v", err)
	}
	waitForState(t, coord, StateRecording, time.Second)
	if err := coord.SetShortcutCapture(true); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy entering capture during active session, got %v", err)
	}
	if coord.ShortcutCapture() {
		t.Fatalf("capture must remain inactive during active session")
	}
	_ = coord.Cancel()
}

func TestCoordinator_UpdateConfigRegisterFailureKeepsOldConfig(t *testing.T) {
	hk := &captureFakeHotkey{events: make(chan platform.HotkeyEvent)}
	speech := &fakeSpeechRunner{stopText: "hello"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	coord := NewCoordinator(Dependencies{
		Hotkey:    hk,
		Focus:     focus,
		Deliverer: &fakeTextDeliverer{focus: focus},
		Speech:    speech,
	}, DefaultConfig())
	defer coord.Close()
	if err := coord.StartHotkeyLoop(); err != nil {
		t.Fatalf("StartHotkeyLoop failed: %v", err)
	}

	hk.mu.Lock()
	hk.registerErr = errors.New("input monitoring permission missing")
	hk.mu.Unlock()

	bad := DefaultConfig()
	bad.Hotkey.ToggleHotkey = "Ctrl+Shift+Space"
	if err := coord.UpdateConfig(bad); err == nil {
		t.Fatalf("expected register failure to be returned")
	}
	coord.mu.Lock()
	got := coord.cfg.Hotkey.ToggleHotkey
	coord.mu.Unlock()
	if got != "Option+Space" {
		t.Fatalf("failed register must keep old hotkey config, got %q", got)
	}
	if !coord.HotkeyLoopRunning() {
		t.Fatalf("expected hotkey loop still running after failed re-register")
	}
}
