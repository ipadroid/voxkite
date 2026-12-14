package dictation

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

// d06bFocus 可控焦点替身，可阻塞捕获以模拟慢速 CaptureTarget。
type d06bFocus struct {
	captureInfo platform.TargetInfo
	captureErr  error
	verifyRes   platform.TargetVerifyResult
	gate        chan struct{}
	entered     chan struct{}
	enterOnce   sync.Once
	captureHits atomic.Int32
}

func (f *d06bFocus) CaptureTarget() (platform.TargetInfo, error) {
	f.captureHits.Add(1)
	if f.entered != nil {
		f.enterOnce.Do(func() { close(f.entered) })
	}
	if f.gate != nil {
		<-f.gate
	}
	return f.captureInfo, f.captureErr
}

func (f *d06bFocus) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return f.verifyRes, nil
}

type d06bDeliverer struct {
	focus *d06bFocus
	calls atomic.Int32
}

func (d *d06bDeliverer) Deliver(target platform.TargetInfo, _ string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	d.calls.Add(1)
	if d.focus != nil {
		verify, _ := d.focus.VerifyTarget(target)
		if !verify.Valid || verify.Blocked {
			return platform.DeliveryResult{
				Status: platform.DeliveryStatusBlocked, Method: "none",
				Reason: verify.Reason, RetainedForCopy: true,
			}
		}
	}
	return platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "ax_insert"}
}

// d06bFactory 模拟 platform 私有可选会话绑定工厂：每次新建独立 Focus+Deliverer+释放函数。
// 同时满足 FocusInspector 接口以便作为 deps.Focus 传入（旧 Coordinator 会忽略工厂方法）。
type d06bFactory struct {
	mu        sync.Mutex
	makeFocus func(idx int) *d06bFocus
	created   []*d06bFocus
	deliver   []*d06bDeliverer
	releases  atomic.Int32
}

func (f *d06bFactory) CaptureTarget() (platform.TargetInfo, error) {
	return d06TrustedTarget(), nil
}

func (f *d06bFactory) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: true}, nil
}

func (f *d06bFactory) NewSessionBinding() (platform.FocusInspector, platform.TextDeliverer, func()) {
	f.mu.Lock()
	idx := len(f.created)
	focus := f.makeFocus(idx)
	del := &d06bDeliverer{focus: focus}
	f.created = append(f.created, focus)
	f.deliver = append(f.deliver, del)
	f.mu.Unlock()
	release := func() { f.releases.Add(1) }
	return focus, del, release
}

func (f *d06bFactory) counts() (int, int32) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.created), f.releases.Load()
}

func d06bTrustedFocus() *d06bFocus {
	return &d06bFocus{
		captureInfo: d06TrustedTarget(),
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
}

// 1：每个听写会话必须拿到独立绑定与配套 Deliverer，且终态释放恰一次；
// 同 PID 第二次捕获不得覆盖第一次会话的绑定（旧共享单槽位会互相覆盖）。

func TestD06B_SessionUsesIndependentBindingAndReleases(t *testing.T) {
	factory := &d06bFactory{makeFocus: func(int) *d06bFocus { return d06bTrustedFocus() }}
	baseDeliverer := &d06bDeliverer{}
	coord := NewCoordinator(Dependencies{
		Speech: &d06Speech{stopText: "hello"},
		Focus:  factory, Deliverer: baseDeliverer,
	}, DefaultConfig())
	defer coord.Close()

	_ = d06RunSession(t, coord)
	created, releases := factory.counts()
	if created != 1 {
		t.Fatalf("factory bindings=%d, want 1 per session", created)
	}
	if baseDeliverer.calls.Load() != 0 {
		t.Fatal("会话未使用工厂配套 Deliverer（仍走共享投递器）")
	}
	if factory.deliver[0].calls.Load() != 1 {
		t.Fatalf("配套 Deliverer calls=%d, want 1", factory.deliver[0].calls.Load())
	}
	if releases != 1 {
		t.Fatalf("终态绑定释放次数=%d, want 1", releases)
	}

	_ = d06RunSession(t, coord)
	created, releases = factory.counts()
	if created != 2 || releases != 2 {
		t.Fatalf("second session bindings=%d releases=%d, want 2/2", created, releases)
	}
	if factory.created[0] == factory.created[1] {
		t.Fatal("两次会话共用同一 Focus 实例")
	}
	if factory.created[0].captureHits.Load() != 1 || factory.created[1].captureHits.Load() != 1 {
		t.Fatalf("capture hits per binding = %d/%d, want 1/1（共享槽位被覆盖）",
			factory.created[0].captureHits.Load(), factory.created[1].captureHits.Load())
	}
}

// 1：慢捕获期间取消 → 迟到返回必须安全释放且不投递；随后新会话独立绑定可正常完成。
func TestD06B_SlowCaptureCancelReleasesAndNextSessionWorks(t *testing.T) {
	gate := make(chan struct{})
	entered := make(chan struct{})
	factory := &d06bFactory{makeFocus: func(idx int) *d06bFocus {
		if idx == 0 {
			f := d06bTrustedFocus()
			f.gate = gate
			f.entered = entered
			return f
		}
		return d06bTrustedFocus()
	}}
	baseDeliverer := &d06bDeliverer{}
	coord := NewCoordinator(Dependencies{
		Speech: &d06Speech{stopText: "hello again"},
		Focus:  factory, Deliverer: baseDeliverer,
	}, DefaultConfig())
	defer coord.Close()

	if err := coord.StartManual(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("capture not entered")
	}
	if err := coord.Cancel(); err != nil {
		t.Fatal(err)
	}
	waitForState(t, coord, StateCancelled, 2*time.Second)
	close(gate) // 慢捕获迟到返回

	// 迟到 capture 路径必须释放绑定（恰一次），且不得投递。
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, releases := factory.counts()
		if releases >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("迟到捕获未释放绑定")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if _, releases := factory.counts(); releases != 1 {
		t.Fatalf("迟到释放次数=%d, want 恰 1", releases)
	}
	if factory.deliver[0].calls.Load() != 0 {
		t.Fatal("已取消会话迟到投递")
	}

	// 新会话用第二套独立绑定正常完成。
	snap := d06RunSession(t, coord)
	if snap.DeliveryResult.Status != platform.DeliveryStatusDelivered {
		t.Fatalf("新会话投递状态=%q, want delivered (%+v)", snap.DeliveryResult.Status, snap.DeliveryResult)
	}
	created, _ := factory.counts()
	if created != 2 || factory.deliver[1].calls.Load() != 1 || baseDeliverer.calls.Load() != 0 {
		t.Fatalf("created=%d second calls=%d base=%d", created, factory.deliver[1].calls.Load(), baseDeliverer.calls.Load())
	}
	deadline = time.Now().Add(2 * time.Second)
	for {
		_, releases := factory.counts()
		if releases == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("终态释放次数=%d, want 2", releases)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 3：过期快照不得复活/覆盖 HUD；终态后同 generation 的迟到记录帧必须被忽略。
func TestD06B_StaleSnapshotDoesNotReviveHUD(t *testing.T) {
	hud := &fakeHUD{}
	cfg := DefaultConfig()
	cfg.ShowHUD = true
	coord := NewCoordinator(Dependencies{
		Speech: &d06Speech{stopText: "x"}, HUD: hud,
	}, cfg)
	defer coord.Close()

	rec := SessionSnapshot{SessionID: "s1", Generation: 1, State: StateRecording, TextMode: "fast"}
	coord.emitState(rec)
	if hud.ShowCount() != 1 {
		t.Fatalf("recording shows=%d, want 1", hud.ShowCount())
	}
	term := rec
	term.State = StateCompleted
	term.DeliveryResult = platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "ax_insert"}
	coord.emitState(term)
	if hud.ShowCount() != 1 {
		t.Fatalf("terminal delivered must hide not show, shows=%d", hud.ShowCount())
	}
	hud.mu.Lock()
	hidesAfterTerm := hud.hideCnt
	hud.mu.Unlock()
	if hidesAfterTerm == 0 {
		t.Fatal("terminal did not hide HUD")
	}
	// 迟到录音帧与同代终态重复帧：均不得再次 Show。
	coord.emitState(rec)
	coord.emitState(term)
	if hud.ShowCount() != 1 {
		t.Fatalf("stale snapshot revived HUD, shows=%d", hud.ShowCount())
	}
	// 新 generation 正常显示。
	rec2 := rec
	rec2.SessionID = "s2"
	rec2.Generation = 2
	coord.emitState(rec2)
	if hud.ShowCount() != 2 {
		t.Fatalf("new generation shows=%d, want 2", hud.ShowCount())
	}
}

// 3（race 探针）：UpdateConfig 与 HUD 同步/电平回调并发执行。
// 修复前 syncNativeHUD 无锁读 c.cfg 与 UpdateConfig 写形成数据竞态，-race 下报告。
func TestD06B_ConcurrentUpdateConfigAndHUDSync(t *testing.T) {
	hud := &fakeHUD{}
	coord := NewCoordinator(Dependencies{
		Speech: &d06Speech{stopText: "x"}, HUD: hud,
		Focus:     &d06Focus{captureInfo: d06TrustedTarget(), verifyRes: platform.TargetVerifyResult{Valid: true}},
		Deliverer: &d06Deliverer{},
	}, DefaultConfig())
	defer coord.Close()

	if err := coord.StartManual(); err != nil {
		t.Fatal(err)
	}
	snap := waitForState(t, coord, StateRecording, 2*time.Second)

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				cfg := DefaultConfig()
				cfg.ShowHUD = id%2 == 0
				_ = coord.UpdateConfig(cfg)
				coord.OnAudioLevel(snap.SessionID, snap.Generation, 0.5)
				coord.emitState(coord.StateSnapshot())
			}
		}(i)
	}
	time.Sleep(300 * time.Millisecond)
	close(stop)
	wg.Wait()
	_ = coord.Cancel()
}
