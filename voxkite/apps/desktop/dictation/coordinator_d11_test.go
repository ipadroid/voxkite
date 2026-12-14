package dictation

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

type fakeRecoverableHotkey struct {
	mu          sync.Mutex
	events      chan platform.HotkeyEvent
	registerCnt int
	recoverCnt  int
	healthy     bool
	recoverErr  error
	registerErr error
	closed      bool
}

func newFakeRecoverableHotkey() *fakeRecoverableHotkey {
	return &fakeRecoverableHotkey{
		events:  make(chan platform.HotkeyEvent, 32),
		healthy: true,
	}
}

func (f *fakeRecoverableHotkey) Register(_ platform.HotkeyConfig) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.registerErr != nil {
		return f.registerErr
	}
	f.registerCnt++
	f.healthy = true
	return nil
}

func (f *fakeRecoverableHotkey) Events() <-chan platform.HotkeyEvent {
	return f.events
}

func (f *fakeRecoverableHotkey) Unregister() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.healthy = false
	return nil
}

func (f *fakeRecoverableHotkey) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.events)
	}
	return nil
}

func (f *fakeRecoverableHotkey) IsHealthy() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.healthy && !f.closed
}

func (f *fakeRecoverableHotkey) Recover() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.recoverErr != nil {
		return f.recoverErr
	}
	f.recoverCnt++
	f.healthy = true
	return nil
}

func (f *fakeRecoverableHotkey) SetHealthy(h bool) {
	f.mu.Lock()
	f.healthy = h
	f.mu.Unlock()
}

func (f *fakeRecoverableHotkey) Stats() (regCnt, recCnt int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.registerCnt, f.recoverCnt
}

type fakeHUD struct {
	mu      sync.Mutex
	shows   []platform.HudViewState
	hideCnt int
}

func (h *fakeHUD) Show(state platform.HudViewState) {
	h.mu.Lock()
	h.shows = append(h.shows, state)
	h.mu.Unlock()
}

func (h *fakeHUD) Hide() {
	h.mu.Lock()
	h.hideCnt++
	h.mu.Unlock()
}

func (h *fakeHUD) SetNonActivating() {}

func (h *fakeHUD) ShowCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.shows)
}

func TestCoordinator_ToggleDebouncePreventsDoubleTapGlitch(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "去抖测试文本"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, BundleID: "com.apple.Notes", AppName: "Notes", Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}
	hud := &fakeHUD{}

	cfg := DefaultConfig()
	cfg.ToggleDebounce = 80 * time.Millisecond

	c := NewCoordinator(Dependencies{
		Focus:     focus,
		Deliverer: deliverer,
		HUD:       hud,
		Speech:    speech,
	}, cfg)

	now := time.Now()
	// 第 1 次 Toggle 开启会话
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now})
	waitForState(t, c, StateRecording, time.Second)

	// 20ms 内发生机械抖动连击第 2 次 Toggle，应被去抖拦截，不误停录音
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(20 * time.Millisecond)})
	time.Sleep(25 * time.Millisecond)
	if snap := c.StateSnapshot(); snap.State != StateRecording {
		t.Fatalf("expected rapid double-tap Toggle to be debounced (stay Recording), got %s", snap.State)
	}

	// 超过去抖窗口（>80ms）后再次 Toggle，正常停止并投递
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(120 * time.Millisecond)})
	finalSnap := waitForState(t, c, StateCompleted, time.Second)
	if finalSnap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("expected delivered after valid second Toggle, got %+v", finalSnap.DeliveryResult)
	}
	if deliverer.deliverCalls.Load() != 1 {
		t.Fatalf("expected single delivery, got %d", deliverer.deliverCalls.Load())
	}
	if hud.ShowCount() == 0 {
		t.Fatalf("expected HUD.Show to be invoked")
	}
}

func TestCoordinator_SystemWakeCancelsActiveAndRecoversHotkey(t *testing.T) {
	hk := newFakeRecoverableHotkey()
	speech := &fakeSpeechRunner{stopText: "不应投递"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 101, BundleID: "com.apple.TextEdit", AppName: "TextEdit", Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	c := NewCoordinator(Dependencies{
		Hotkey:    hk,
		Focus:     focus,
		Deliverer: deliverer,
		Speech:    speech,
	}, DefaultConfig())
	if err := c.StartHotkeyLoop(); err != nil {
		t.Fatalf("StartHotkeyLoop failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	// 启动一轮 PTT 录音
	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: time.Now()}
	waitForState(t, c, StateRecording, time.Second)

	// 模拟休眠前按键未释放即休眠，随后系统唤醒并伴随探针失效
	hk.SetHealthy(false)
	if err := c.HandleSystemWake(); err != nil {
		t.Fatalf("HandleSystemWake failed: %v", err)
	}

	// 1. 活跃会话必须立即安全取消并调用 CancelRealtime（绝不残留后台录音或误投递）
	snap := waitForState(t, c, StateCancelled, time.Second)
	if snap.State != StateCancelled {
		t.Fatalf("expected StateCancelled on system wake, got %s", snap.State)
	}
	if deliverer.deliverCalls.Load() != 0 {
		t.Fatalf("expected zero deliveries after wake cancel, got %d", deliverer.deliverCalls.Load())
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		speech.mu.Lock()
		cc := speech.cancelCalls
		speech.mu.Unlock()
		if cc >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	speech.mu.Lock()
	cancelCalls := speech.cancelCalls
	speech.mu.Unlock()
	if cancelCalls == 0 {
		t.Fatalf("expected CancelRealtime to be called on system wake")
	}

	// 2. 热键探针应已自愈重建
	_, recCnt := hk.Stats()
	if recCnt != 1 || !hk.IsHealthy() {
		t.Fatalf("expected hotkey Recover to run and restore health, recCnt=%d healthy=%v", recCnt, hk.IsHealthy())
	}

	// 3. 唤醒后可立即开始新一轮正常听写
	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: time.Now()}
	waitForState(t, c, StateRecording, time.Second)
	hk.events <- platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption", Timestamp: time.Now()}
	doneSnap := waitForState(t, c, StateCompleted, time.Second)
	if doneSnap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("expected post-wake dictation to deliver cleanly, got %+v", doneSnap.DeliveryResult)
	}
}

func TestCoordinator_PermissionRevokeAndRegrantRecovery(t *testing.T) {
	hk := newFakeRecoverableHotkey()
	speech := &fakeSpeechRunner{stopText: "不会上屏"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 102, BundleID: "com.apple.Terminal", AppName: "Terminal", Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	c := NewCoordinator(Dependencies{
		Hotkey:    hk,
		Focus:     focus,
		Deliverer: deliverer,
		Speech:    speech,
	}, DefaultConfig())
	if err := c.StartHotkeyLoop(); err != nil {
		t.Fatalf("StartHotkeyLoop failed: %v", err)
	}
	defer func() { _ = c.Close() }()

	// 开始录音
	if err := c.StartManual(); err != nil {
		t.Fatalf("StartManual failed: %v", err)
	}
	waitForState(t, c, StateRecording, time.Second)

	// 模拟运行中麦克风权限被系统撤销
	hk.SetHealthy(false)
	if err := c.HandlePermissionChanged(false, true, true, "microphone permission revoked"); err != nil {
		t.Fatalf("HandlePermissionChanged(revoked) unexpected error: %v", err)
	}
	snap := waitForState(t, c, StateFailed, time.Second)
	if snap.Error == nil || snap.Error.Code != "PERMISSION_REVOKED" {
		t.Fatalf("expected PERMISSION_REVOKED error, got %+v", snap.Error)
	}
	if deliverer.deliverCalls.Load() != 0 {
		t.Fatalf("expected zero deliveries when permission revoked")
	}

	// 模拟权限重新授予，自动恢复热键监听
	hk.recoverErr = errors.New("not yet")
	err := c.HandlePermissionChanged(true, true, true, "")
	if err == nil {
		t.Fatalf("expected error when hotkey Recover fails")
	}

	hk.recoverErr = nil
	if err := c.HandlePermissionChanged(true, true, true, ""); err != nil {
		t.Fatalf("HandlePermissionChanged(regranted) failed: %v", err)
	}
	if !hk.IsHealthy() {
		t.Fatalf("expected hotkey probe healthy after permission re-grant")
	}

	// 权限恢复后新会话正常
	var done atomic.Bool
	go func() {
		_ = c.StartManual()
		waitForState(t, c, StateRecording, time.Second)
		_ = c.StopManual()
		done.Store(true)
	}()
	waitForState(t, c, StateCompleted, 2*time.Second)
	if !done.Load() {
		t.Fatalf("expected manual dictation flow to finish")
	}
	_ = context.Background()
}
