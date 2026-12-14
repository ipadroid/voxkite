package dictation

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

// d14Observer 记录 Coordinator 交给学习侧的投递上下文（不做任何文本学习）。
type d14Observer struct {
	mu        sync.Mutex
	enabled   bool
	delivered []DeliveredDeliveryContext
	cancels   atomic.Int32
	epoch     atomic.Uint64
}

func (o *d14Observer) DeliveryLearningEnabled() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.enabled
}

func (o *d14Observer) DeliveryLearningEpoch() uint64 { return o.epoch.Load() }

func (o *d14Observer) ObserveDeliveredDelivery(ctx DeliveredDeliveryContext) {
	o.mu.Lock()
	o.delivered = append(o.delivered, ctx)
	o.mu.Unlock()
	if ctx.Reader != nil {
		ctx.Reader.Release()
	}
}

func (o *d14Observer) CancelDeliveryObservation() {
	o.cancels.Add(1)
	o.epoch.Add(1) // 模拟真实服务：取消推进代次，旧交接不得顶替。
}

func (o *d14Observer) deliveredCount() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.delivered)
}

func (o *d14Observer) last() (DeliveredDeliveryContext, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.delivered) == 0 {
		return DeliveredDeliveryContext{}, false
	}
	return o.delivered[len(o.delivered)-1], true
}

type d14Reader struct {
	releases atomic.Int32
	reads    atomic.Int32
}

func (r *d14Reader) InsertedRangeState() platform.InsertedRangeSnapshot {
	r.reads.Add(1)
	return platform.InsertedRangeSnapshot{Verified: false, Reason: "test-double"}
}

func (r *d14Reader) ReadRange(_, _, _, _, _ int) platform.InsertedRangeSnapshot {
	r.reads.Add(1)
	return platform.InsertedRangeSnapshot{Verified: false, Reason: "test-double"}
}

func (r *d14Reader) Release() { r.releases.Add(1) }

type d14Focus struct {
	target        platform.TargetInfo
	retainCalls   atomic.Int32
	readers       atomic.Pointer[d14Reader]
	windowMissing bool
	preLoc        int
	preLen        int
	preNum        int
}

func (f *d14Focus) CaptureTarget() (platform.TargetInfo, error) { return f.target, nil }

func (f *d14Focus) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: true}, nil
}

func (f *d14Focus) RetainInsertedRangeReader(platform.TargetInfo) (platform.InsertedRangeReader, platform.InsertedRangeSnapshot, bool) {
	f.retainCalls.Add(1)
	if f.windowMissing {
		return nil, platform.InsertedRangeSnapshot{}, false
	}
	r := &d14Reader{}
	f.readers.Store(r)
	pre := platform.InsertedRangeSnapshot{
		Current: f.target, Verified: true,
		SelectionLocation: f.preLoc, SelectionLength: f.preLen, NumberOfCharacters: f.preNum,
	}
	return r, pre, true
}

type d14Deliverer struct {
	status    platform.DeliveryStatus
	calls     atomic.Int32
	gate      chan struct{}
	entered   chan struct{}
	enterOnce sync.Once
}

func (d *d14Deliverer) Deliver(_ platform.TargetInfo, _ string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	d.calls.Add(1)
	if d.gate != nil {
		d.enterOnce.Do(func() {
			if d.entered != nil {
				d.entered <- struct{}{}
			}
		})
		<-d.gate
	}
	res := platform.DeliveryResult{Status: d.status, Method: "paste"}
	if d.status != platform.DeliveryStatusDelivered {
		res.Reason = "test status"
		res.RetainedForCopy = true
	}
	return res
}

type d14SpeechRunner struct {
	mu   sync.Mutex
	text string
}

func (s *d14SpeechRunner) StartRealtime(_ context.Context, _, _, _, _ string) (string, error) {
	return "backend-d14", nil
}

func (s *d14SpeechRunner) StopRealtime(_ string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text, nil
}

func (s *d14SpeechRunner) CancelRealtime(_ string) error { return nil }

func d14TrustedTarget() platform.TargetInfo {
	return platform.TargetInfo{
		PID: 1001, BundleID: "com.apple.Notes", AppName: "Notes",
		IsEditable: true, Verified: true,
	}
}

func newD14Coordinator(text string, status platform.DeliveryStatus, enabled bool) (*Coordinator, *d14Focus, *d14Observer, *d14Deliverer) {
	focus := &d14Focus{target: d14TrustedTarget()}
	deliverer := &d14Deliverer{status: status}
	observer := &d14Observer{enabled: enabled}
	coord := NewCoordinator(Dependencies{
		Focus:     focus,
		Deliverer: deliverer,
		Speech:    &d14SpeechRunner{text: text},
	}, DefaultConfig())
	coord.SetLearningObserver(observer)
	return coord, focus, observer, deliverer
}

func d14RunToTerminal(t *testing.T, coord *Coordinator) SessionSnapshot {
	t.Helper()
	if err := coord.StartManual(); err != nil {
		t.Fatalf("StartManual: %v", err)
	}
	waitForState(t, coord, StateRecording, 2*time.Second)
	if err := coord.StopManual(); err != nil {
		t.Fatalf("StopManual: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap := coord.StateSnapshot()
		if snap.State == StateCompleted || snap.State == StateFailed || snap.State == StateCancelled {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("session did not terminate")
	return SessionSnapshot{}
}

func TestD14_CoordinatorHandsOffOnlyDelivered(t *testing.T) {
	coord, focus, observer, _ := newD14Coordinator("hello voxkite world", platform.DeliveryStatusDelivered, true)
	defer coord.Close()
	snap := d14RunToTerminal(t, coord)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("delivery=%q want delivered", snap.DeliveryResult.Status)
	}
	if got := focus.retainCalls.Load(); got != 1 {
		t.Fatalf("retainCalls=%d want 1", got)
	}
	ctx, ok := observer.last()
	if !ok {
		t.Fatal("observer never received delivered context")
	}
	if ctx.SessionID != snap.SessionID || ctx.DeliveredText != "hello voxkite world" {
		t.Fatalf("handed ctx unexpected: %+v", ctx)
	}
	if !ctx.PreDelivery.Verified || ctx.PreDelivery.Text != "" {
		t.Fatalf("pre-delivery metadata must be verified and text-free: %+v", ctx.PreDelivery)
	}
	if ctx.Epoch != observer.DeliveryLearningEpoch() {
		t.Fatalf("ctx epoch=%d want current observer epoch %d", ctx.Epoch, observer.DeliveryLearningEpoch())
	}
	reader := focus.readers.Load()
	if reader == nil || reader.releases.Load() != 1 {
		t.Fatalf("reader releases=%v want 恰 1（由观察者释放）", reader)
	}
	if reader.reads.Load() != 0 {
		t.Fatalf("coordinator must not read ranges itself, reads=%d", reader.reads.Load())
	}
}

func TestD14_CoordinatorGatesByEnabledStatusAndSensitivity(t *testing.T) {
	cases := []struct {
		name          string
		text          string
		status        platform.DeliveryStatus
		enabled       bool
		retains       int32
		windowMissing bool
	}{
		{name: "disabled", text: "hello world", status: platform.DeliveryStatusDelivered, enabled: false, retains: 0},
		{name: "failed", text: "hello world", status: platform.DeliveryStatusFailed, enabled: true, retains: 1},
		{name: "unknown", text: "hello world", status: platform.DeliveryStatusUnknown, enabled: true, retains: 1},
		{name: "blocked_retained", text: "hello world", status: platform.DeliveryStatusBlocked, enabled: true, retains: 1},
		{name: "sensitive", text: "token is sk-abcdefgh123456 ok", status: platform.DeliveryStatusDelivered, enabled: true, retains: 0},
		{name: "window_missing", text: "hello world", status: platform.DeliveryStatusDelivered, enabled: true, retains: 1, windowMissing: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			coord, focus, observer, _ := newD14Coordinator(tc.text, tc.status, tc.enabled)
			focus.windowMissing = tc.windowMissing
			defer coord.Close()
			snap := d14RunToTerminal(t, coord)
			if snap.DeliveryResult.Status != tc.status {
				t.Fatalf("delivery=%q want %q", snap.DeliveryResult.Status, tc.status)
			}
			if got := focus.retainCalls.Load(); got != tc.retains {
				t.Fatalf("retainCalls=%d want %d", got, tc.retains)
			}
			if tc.status == platform.DeliveryStatusDelivered && tc.enabled && tc.retains == 1 && !tc.windowMissing {
				if observer.deliveredCount() != 1 {
					t.Fatalf("delivered must hand off once")
				}
				return
			}
			if observer.deliveredCount() != 0 {
				t.Fatalf("non-learning case must not hand off, got %d", observer.deliveredCount())
			}
			if r := focus.readers.Load(); r != nil {
				if got := r.releases.Load(); got != 1 {
					t.Fatalf("reader releases=%d want 恰 1", got)
				}
				if r.reads.Load() != 0 {
					t.Fatalf("reader must not be read, reads=%d", r.reads.Load())
				}
			}
		})
	}
}

func TestD14_CancelNewSessionAndCloseNotifyObserver(t *testing.T) {
	coord, focus, observer, _ := newD14Coordinator("hello world", platform.DeliveryStatusDelivered, true)
	snap := d14RunToTerminal(t, coord)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("delivery=%q", snap.DeliveryResult.Status)
	}
	if observer.deliveredCount() != 1 {
		t.Fatalf("expected one handoff")
	}
	// 新会话开始必须取消上一观察。
	if err := coord.StartManual(); err != nil {
		t.Fatalf("second StartManual: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && observer.cancels.Load() < 1 {
		time.Sleep(5 * time.Millisecond)
	}
	if observer.cancels.Load() < 1 {
		t.Fatal("new session did not cancel previous observation")
	}
	_ = coord.Cancel()
	before := observer.cancels.Load()
	_ = coord.Close()
	if observer.cancels.Load() <= before {
		t.Fatal("Close did not cancel observation")
	}
	_ = focus
}

func TestD14_SlowDeliverCarriesEpochCapturedBeforeDeliver(t *testing.T) {
	coord, focus, observer, deliverer := newD14Coordinator("hello world", platform.DeliveryStatusDelivered, true)
	defer coord.Close()
	deliverer.gate = make(chan struct{})
	deliverer.entered = make(chan struct{}, 1)
	if err := coord.StartManual(); err != nil {
		t.Fatalf("StartManual: %v", err)
	}
	waitForState(t, coord, StateRecording, 2*time.Second)
	if err := coord.StopManual(); err != nil {
		t.Fatalf("StopManual: %v", err)
	}
	select {
	case <-deliverer.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("gated deliverer never entered")
	}
	epochAtRetain := observer.DeliveryLearningEpoch()
	// 投递阻塞期间发生取消（推进代次，如关闭再开/清空/新会话的服务侧等价动作）。
	observer.CancelDeliveryObservation()
	close(deliverer.gate)
	snap := waitForState(t, coord, StateCompleted, 2*time.Second)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("delivery=%q want delivered", snap.DeliveryResult.Status)
	}
	ctx, ok := observer.last()
	if !ok {
		t.Fatal("expected handoff carrying pre-delivery epoch")
	}
	if ctx.Epoch != epochAtRetain {
		t.Fatalf("ctx.Epoch=%d want epoch captured before Deliver %d", ctx.Epoch, epochAtRetain)
	}
	if observer.DeliveryLearningEpoch() <= ctx.Epoch {
		t.Fatal("observer epoch should have advanced past the stale handoff epoch")
	}
	_ = focus
}

func TestD14_CancelDuringRecordingNeverRetains(t *testing.T) {
	coord, focus, observer, _ := newD14Coordinator("hello world", platform.DeliveryStatusDelivered, true)
	defer coord.Close()
	if err := coord.StartManual(); err != nil {
		t.Fatalf("StartManual: %v", err)
	}
	waitForState(t, coord, StateRecording, 2*time.Second)
	_ = coord.Cancel()
	waitForState(t, coord, StateCancelled, 2*time.Second)
	if got := focus.retainCalls.Load(); got != 0 {
		t.Fatalf("cancelled session retainCalls=%d want 0", got)
	}
	if observer.deliveredCount() != 0 {
		t.Fatal("cancelled session must not hand off")
	}
}
