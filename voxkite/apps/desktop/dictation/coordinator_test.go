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

type fakeSpeechRunner struct {
	mu           sync.Mutex
	startDelay   time.Duration
	startErr     error
	stopText     string
	stopErr      error
	startCalls   int
	stopCalls    int
	cancelCalls  int
	canceledIDs  []string
	nextBackend  int
	onStartBlock chan struct{}
}

func (f *fakeSpeechRunner) StartRealtime(ctx context.Context, _, _, _, _ string) (string, error) {
	if f.onStartBlock != nil {
		select {
		case <-f.onStartBlock:
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if f.startDelay > 0 {
		select {
		case <-time.After(f.startDelay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCalls++
	if f.startErr != nil {
		return "", f.startErr
	}
	f.nextBackend++
	return "backend-" + string(rune('0'+f.nextBackend)), nil
}

func (f *fakeSpeechRunner) StopRealtime(_ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopCalls++
	return f.stopText, f.stopErr
}

func (f *fakeSpeechRunner) CancelRealtime(id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancelCalls++
	f.canceledIDs = append(f.canceledIDs, id)
	return nil
}

type fakeRewriteRunner struct {
	calls atomic.Int32
}

func (f *fakeRewriteRunner) ProcessText(_ context.Context, text string, mode string, _ []string) (RewriteResult, error) {
	f.calls.Add(1)
	return RewriteResult{
		SelectedText: "[LLM:" + mode + "] " + text,
		ActualMode:   mode,
		LLMInvoked:   true,
	}, nil
}

type fakeFocusInspector struct {
	mu          sync.Mutex
	captureInfo platform.TargetInfo
	verifyRes   platform.TargetVerifyResult
	verifyErr   error
}

func (f *fakeFocusInspector) CaptureTarget() (platform.TargetInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.captureInfo, nil
}

func (f *fakeFocusInspector) VerifyTarget(_ platform.TargetInfo) (platform.TargetVerifyResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.verifyRes, f.verifyErr
}

type fakeTextDeliverer struct {
	focus         platform.FocusInspector
	deliverCalls  atomic.Int32
	lastDelivered string
}

func (f *fakeTextDeliverer) Deliver(target platform.TargetInfo, text string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	verify, err := f.focus.VerifyTarget(target)
	if err != nil || !verify.Valid || verify.Blocked {
		return platform.DeliveryResult{
			Status:          platform.DeliveryStatusBlocked,
			Method:          "none",
			Reason:          verify.Reason,
			RetainedForCopy: true,
		}
	}
	f.deliverCalls.Add(1)
	f.lastDelivered = text
	return platform.DeliveryResult{
		Status:            platform.DeliveryStatusDelivered,
		Method:            "paste",
		ClipboardRestored: true,
	}
}

type fakeVocabApplier struct{}

func (f *fakeVocabApplier) ApplyEnabledTerms(text string, _ string) (string, error) {
	if text == "hello vox kite" {
		return "hello Voxkite", nil
	}
	return text, nil
}

func (f *fakeVocabApplier) ProtectedTerms() []string { return []string{"Voxkite"} }

type fakeHistoryAppender struct {
	mu      sync.Mutex
	records []HistoryRecord
}

func (f *fakeHistoryAppender) AppendHistory(rec HistoryRecord) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.records = append(f.records, rec)
	return nil
}

func waitForState(t *testing.T, c *Coordinator, want State, timeout time.Duration) SessionSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap := c.StateSnapshot()
		if snap.State == want {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for state %s; current=%s", want, c.StateSnapshot().State)
	return SessionSnapshot{}
}

func TestCoordinator_PTTMutualExclusionAndDuplicateKeyDown(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "hello vox kite"}
	rewrite := &fakeRewriteRunner{}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, BundleID: "com.apple.TextEdit", AppName: "TextEdit", Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}
	history := &fakeHistoryAppender{}

	coord := NewCoordinator(Dependencies{
		Speech:    speech,
		Rewrite:   rewrite,
		Focus:     focus,
		Deliverer: deliverer,
		Vocab:     &fakeVocabApplier{},
		History:   history,
	}, DefaultConfig())
	defer coord.Close()

	// 1. PTT 按下启动
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
	waitForState(t, coord, StateRecording, time.Second)

	// 2. 重复 PTT KeyDown 幂等忽略，且不能开启第二个 session
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
	// 3. 互斥：录音期间按 Toggle 与 StartManual 均被拒绝/忽略
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle})
	if err := coord.StartManual(); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy during active PTT, got %v", err)
	}

	// 4. PTT 释放完成识别与上屏
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp})
	snap := waitForState(t, coord, StateCompleted, time.Second)

	if snap.SelectedText != "hello Voxkite" {
		t.Fatalf("expected dictionary applied text 'hello Voxkite', got %q", snap.SelectedText)
	}
	if deliverer.deliverCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 delivery, got %d", deliverer.deliverCalls.Load())
	}
	// 默认 Fast 必须零 LLM 调用
	if rewrite.calls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls in default Fast mode, got %d", rewrite.calls.Load())
	}
	if len(history.records) != 1 || history.records[0].FinalText != "hello Voxkite" {
		t.Fatalf("expected history recorded once, got %+v", history.records)
	}
}

func TestCoordinator_ReleaseDuringPreparingCancelsCleanly(t *testing.T) {
	gate := make(chan struct{})
	speech := &fakeSpeechRunner{onStartBlock: gate, stopText: "should not deliver"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	coord := NewCoordinator(Dependencies{
		Speech:    speech,
		Focus:     focus,
		Deliverer: deliverer,
	}, DefaultConfig())
	defer coord.Close()

	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
	waitForState(t, coord, StatePreparing, time.Second)

	// 准备阶段尚未完成即释放 PTT
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp})
	snap := waitForState(t, coord, StateCancelled, time.Second)
	close(gate)

	if snap.State != StateCancelled {
		t.Fatalf("expected Cancelled, got %s", snap.State)
	}
	if deliverer.deliverCalls.Load() != 0 {
		t.Fatalf("expected 0 deliveries when released during preparing")
	}
}

func TestCoordinator_EscCancelAndLateCallbacksDiscarded(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "late text"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	coord := NewCoordinator(Dependencies{
		Speech:    speech,
		Focus:     focus,
		Deliverer: deliverer,
	}, DefaultConfig())
	defer coord.Close()

	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle})
	recSnap := waitForState(t, coord, StateRecording, time.Second)

	// Esc 取消
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventEscape})
	cancelSnap := waitForState(t, coord, StateCancelled, time.Second)

	// 迟到回调（旧 sessionID + generation）必须被丢弃，不得复活状态
	coord.OnASRPartial(recSnap.SessionID, recSnap.Generation, "stale partial")
	coord.OnAudioLevel(recSnap.SessionID, recSnap.Generation, 0.9)

	after := coord.StateSnapshot()
	if after.State != StateCancelled || after.PartialText != cancelSnap.PartialText {
		t.Fatalf("late callback mutated cancelled state: %+v", after)
	}
	if deliverer.deliverCalls.Load() != 0 {
		t.Fatalf("expected 0 deliveries after Esc cancel")
	}
}

func TestCoordinator_MaxRecordingDurationSafetyTimeout(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "timeout flushed"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	cfg := DefaultConfig()
	cfg.MaxRecordingDuration = 60 * time.Millisecond

	coord := NewCoordinator(Dependencies{
		Speech:    speech,
		Focus:     focus,
		Deliverer: deliverer,
	}, cfg)
	defer coord.Close()

	// 模拟丢释放：只按 PTTDown 不按 PTTUp
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
	snap := waitForState(t, coord, StateCompleted, 2*time.Second)
	if snap.SelectedText != "timeout flushed" || deliverer.deliverCalls.Load() != 1 {
		t.Fatalf("expected safety timeout to finalize and deliver once, got snap=%+v calls=%d", snap, deliverer.deliverCalls.Load())
	}
}

func TestCoordinator_TargetSwitchAndSecureFieldBlocked(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "secret text"}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, BundleID: "com.apple.Notes", AppName: "Notes", Verified: true, IsEditable: true},
		verifyRes: platform.TargetVerifyResult{
			Valid:   false,
			Blocked: true,
			Reason:  "当前焦点位于密码输入框 (AXSecureTextField)，禁止自动投递",
		},
		verifyErr: platform.ErrTargetSecureField,
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	coord := NewCoordinator(Dependencies{
		Speech:    speech,
		Focus:     focus,
		Deliverer: deliverer,
	}, DefaultConfig())
	defer coord.Close()

	if err := coord.StartManual(); err != nil {
		t.Fatalf("StartManual failed: %v", err)
	}
	waitForState(t, coord, StateRecording, time.Second)
	if err := coord.StopManual(); err != nil {
		t.Fatalf("StopManual failed: %v", err)
	}
	snap := waitForState(t, coord, StateCompleted, time.Second)

	if deliverer.deliverCalls.Load() != 0 {
		t.Fatalf("expected 0 deliveries for secure field")
	}
	if snap.DeliveryResult.Status != platform.DeliveryStatusBlocked || !snap.DeliveryResult.RetainedForCopy {
		t.Fatalf("expected blocked + retainedForCopy, got %+v", snap.DeliveryResult)
	}
	if snap.SelectedText != "secret text" {
		t.Fatalf("expected text retained for manual copy, got %q", snap.SelectedText)
	}
}

func TestCoordinator_ExplicitSmartCallsLLMAndSingleDeliveryReservation(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "raw draft"}
	rewrite := &fakeRewriteRunner{}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 200, Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	cfg := DefaultConfig()
	cfg.TextMode = "smart"

	coord := NewCoordinator(Dependencies{
		Speech:    speech,
		Rewrite:   rewrite,
		Focus:     focus,
		Deliverer: deliverer,
	}, cfg)
	defer coord.Close()

	if err := coord.StartManual(); err != nil {
		t.Fatalf("StartManual failed: %v", err)
	}
	waitForState(t, coord, StateRecording, time.Second)

	// 并发调用 StopManual 多次，验证仅触发 1 次收尾与 1 次投递
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = coord.StopManual()
		}()
	}
	wg.Wait()

	snap := waitForState(t, coord, StateCompleted, 2*time.Second)
	if rewrite.calls.Load() != 1 {
		t.Fatalf("expected 1 LLM call in explicit smart mode, got %d", rewrite.calls.Load())
	}
	if deliverer.deliverCalls.Load() != 1 {
		t.Fatalf("expected single delivery reservation to permit at most 1 delivery, got %d", deliverer.deliverCalls.Load())
	}
	if snap.SelectedText != "[LLM:smart] raw draft" {
		t.Fatalf("unexpected rewritten text: %q", snap.SelectedText)
	}
}

type fastInputRunner struct {
	*fakeSpeechRunner
	stopped atomic.Bool
	ready   chan time.Time
}

func (f *fastInputRunner) BeginCapture(ctx context.Context, _ string) (context.Context, func(), error) {
	f.ready <- time.Now()
	return ctx, func() { f.stopped.Store(true) }, nil
}
func TestHotkeyColdBackend(t *testing.T) {
	runner := &fastInputRunner{fakeSpeechRunner: &fakeSpeechRunner{stopText: "hello", onStartBlock: make(chan struct{})}, ready: make(chan time.Time, 1)}
	c := NewCoordinator(Dependencies{Speech: runner}, DefaultConfig())
	defer c.Close()
	start := time.Now()
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
	select {
	case ready := <-runner.ready:
		t.Logf("simulated key to capture: %v", ready.Sub(start))
	case <-time.After(time.Second):
		t.Fatal("capture waiting for backend")
	}
	waitForState(t, c, StateRecording, time.Second)
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp})
	waitForState(t, c, StateFinalizing, time.Second)
	for limit := time.Now().Add(time.Second); !runner.stopped.Load(); {
		if time.Now().After(limit) {
			t.Fatal("did not stop capture while waiting for backend")
		}
		time.Sleep(time.Millisecond)
	}
	close(runner.onStartBlock)
	end := waitForState(t, c, StateCompleted, time.Second)
	if end.SelectedText != "hello" {
		t.Fatal(end)
	}
}

type releaseAwareRunner struct {
	*fakeSpeechRunner
	entered        chan struct{}
	gate           chan struct{}
	releasedBefore atomic.Bool
	stopped        atomic.Bool
	backendStarted atomic.Int32
	enterOnce      sync.Once
}

func (r *releaseAwareRunner) PrepareHotkeyBackend(ctx context.Context) context.Context {
	r.backendStarted.Add(1)
	return ctx
}

func (r *releaseAwareRunner) BeginCapture(ctx context.Context, device string) (context.Context, func(), error) {
	return r.BeginCaptureUntilRelease(ctx, device, nil)
}

func (r *releaseAwareRunner) BeginCaptureUntilRelease(ctx context.Context, _ string, released <-chan struct{}) (context.Context, func(), error) {
	r.enterOnce.Do(func() { close(r.entered) })
	if r.gate != nil {
		select {
		case <-r.gate:
		case <-ctx.Done():
			return ctx, nil, ctx.Err()
		}
	}
	if released != nil {
		select {
		case <-released:
			if r.releasedBefore.Load() {
				return ctx, nil, nil
			}
		default:
		}
	}
	return ctx, func() { r.stopped.Store(true) }, nil
}

func TestCoordinator_D06_ReleaseDuringEarlyCaptureFinalizesAndDelivers(t *testing.T) {
	runner := &releaseAwareRunner{
		fakeSpeechRunner: &fakeSpeechRunner{stopText: "captured before return"},
		entered:          make(chan struct{}),
		gate:             make(chan struct{}),
	}
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	var mu sync.Mutex
	var states []State
	c := NewCoordinator(Dependencies{
		Speech:    runner,
		Focus:     focus,
		Deliverer: deliverer,
		OnState: func(snap SessionSnapshot) {
			mu.Lock()
			states = append(states, snap.State)
			mu.Unlock()
		},
	}, DefaultConfig())
	defer c.Close()

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
	select {
	case <-runner.entered:
	case <-time.After(time.Second):
		t.Fatal("BeginCaptureUntilRelease not entered")
	}

	// OpenCapture 尚未返回时松开 PTT：不得取消，应标记收尾并在返回后立即停麦并投递
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp})
	close(runner.gate)

	end := waitForState(t, c, StateCompleted, 2*time.Second)
	if end.SelectedText != "captured before return" {
		t.Fatalf("unexpected text: %+v", end)
	}
	if !runner.stopped.Load() {
		t.Fatal("expected capture stop to be called immediately")
	}
	if deliverer.deliverCalls.Load() != 1 {
		t.Fatalf("expected 1 delivery, got %d", deliverer.deliverCalls.Load())
	}
	if runner.backendStarted.Load() != 1 {
		t.Fatalf("expected PrepareHotkeyBackend called once, got %d", runner.backendStarted.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	for _, st := range states {
		if st == StatePreparing || st == StateRecording {
			t.Fatalf("unexpected state %s emitted when released before BeginCapture returned: %v", st, states)
		}
	}
}

func TestCoordinator_D06_ReleaseBeforeOpenCaptureCancelsWithoutDelivery(t *testing.T) {
	runner := &releaseAwareRunner{
		fakeSpeechRunner: &fakeSpeechRunner{stopText: "should not deliver"},
		entered:          make(chan struct{}),
		gate:             make(chan struct{}),
	}
	runner.releasedBefore.Store(true)
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}

	c := NewCoordinator(Dependencies{
		Speech:    runner,
		Focus:     focus,
		Deliverer: deliverer,
	}, DefaultConfig())
	defer c.Close()

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
	select {
	case <-runner.entered:
	case <-time.After(time.Second):
		t.Fatal("BeginCaptureUntilRelease not entered")
	}
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp})
	close(runner.gate)

	end := waitForState(t, c, StateCancelled, 2*time.Second)
	if end.State != StateCancelled {
		t.Fatalf("expected StateCancelled, got %s", end.State)
	}
	if deliverer.deliverCalls.Load() != 0 {
		t.Fatalf("expected 0 deliveries, got %d", deliverer.deliverCalls.Load())
	}
}

func TestCoordinator_D06_HotkeyColdBackendStartsOnlyForHotkey(t *testing.T) {
	runner := &releaseAwareRunner{
		fakeSpeechRunner: &fakeSpeechRunner{stopText: "manual"},
		entered:          make(chan struct{}),
	}
	c := NewCoordinator(Dependencies{Speech: runner}, DefaultConfig())
	defer c.Close()

	if err := c.StartManual(); err != nil {
		t.Fatal(err)
	}
	waitForState(t, c, StateRecording, time.Second)
	if err := c.StopManual(); err != nil {
		t.Fatal(err)
	}
	waitForState(t, c, StateCompleted, time.Second)
	if runner.backendStarted.Load() != 0 {
		t.Fatalf("manual dictation must not trigger hotkey backend startup, got %d", runner.backendStarted.Load())
	}

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle})
	waitForState(t, c, StateRecording, time.Second)
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle})
	waitForState(t, c, StateCompleted, time.Second)
	if runner.backendStarted.Load() != 1 {
		t.Fatalf("toggle hotkey must trigger hotkey backend startup once, got %d", runner.backendStarted.Load())
	}
}

func TestCoordinator_D06_ColdBackendEscAndPermissionCleanup(t *testing.T) {
	for _, kind := range []string{"esc", "perm"} {
		t.Run(kind, func(t *testing.T) {
			runner := &releaseAwareRunner{
				fakeSpeechRunner: &fakeSpeechRunner{stopText: "blocked", onStartBlock: make(chan struct{})},
				entered:          make(chan struct{}),
			}
			deliverer := &fakeTextDeliverer{}
			c := NewCoordinator(Dependencies{Speech: runner, Deliverer: deliverer}, DefaultConfig())
			defer c.Close()

			c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
			waitForState(t, c, StateRecording, time.Second)
			c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp})
			waitForState(t, c, StateFinalizing, time.Second)

			if kind == "esc" {
				c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventEscape})
				waitForState(t, c, StateCancelled, time.Second)
			} else {
				_ = c.HandlePermissionChanged(false, true, true, "mic revoked")
				waitForState(t, c, StateFailed, time.Second)
			}
			close(runner.onStartBlock)
			if deliverer.deliverCalls.Load() != 0 {
				t.Fatalf("expected 0 deliveries on %s", kind)
			}
		})
	}
}
