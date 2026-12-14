package dictation

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

// d06Focus 是 D06 回修专用可控焦点替身，可表达捕获失败/密码/不可编辑等起始不可信状态。
type d06Focus struct {
	captureInfo platform.TargetInfo
	captureErr  error
	verifyRes   platform.TargetVerifyResult
	verifyErr   error
}

func (f *d06Focus) CaptureTarget() (platform.TargetInfo, error) {
	return f.captureInfo, f.captureErr
}

func (f *d06Focus) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return f.verifyRes, f.verifyErr
}

// d06Speech 记录 Coordinator 传给实时会话的模式，并可经可选详细接口返回真实原文与选中文本。
type d06Speech struct {
	mu           sync.Mutex
	startMode    string
	stopText     string
	detailed     bool
	rawText      string
	selectedText string
	startCalls   int
}

func (s *d06Speech) StartRealtime(_ context.Context, _, _, _, mode string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startCalls++
	s.startMode = mode
	return "d06-backend", nil
}

func (s *d06Speech) StopRealtime(string) (string, error) {
	if s.detailed {
		_, selected, _ := s.StopRealtimeDetailed("")
		return selected, nil
	}
	return s.stopText, nil
}

// StopRealtimeDetailed 模拟 services 适配层的详细结果通路（可选接口）。
func (s *d06Speech) StopRealtimeDetailed(string) (string, string, error) {
	if !s.detailed {
		return s.stopText, s.stopText, nil
	}
	return s.rawText, s.selectedText, nil
}

func (s *d06Speech) CancelRealtime(string) error { return nil }

func (s *d06Speech) lastStartMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startMode
}

// d06Deliverer 记录是否被 Coordinator 真正调用；起始目标不可信时必须一次都不调用。
type d06Deliverer struct {
	focus platform.FocusInspector
	calls atomic.Int32
	last  string
}

func (d *d06Deliverer) Deliver(target platform.TargetInfo, text string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	d.calls.Add(1)
	d.last = text
	if d.focus != nil {
		verify, err := d.focus.VerifyTarget(target)
		if err != nil || !verify.Valid || verify.Blocked {
			return platform.DeliveryResult{
				Status: platform.DeliveryStatusBlocked, Method: "none",
				Reason: verify.Reason, RetainedForCopy: true,
			}
		}
	}
	return platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "ax_insert"}
}

func d06TrustedTarget() platform.TargetInfo {
	return platform.TargetInfo{
		PID: 4242, BundleID: "com.apple.TextEdit", AppName: "TextEdit",
		ElementRole: "AXTextArea", IsEditable: true, Verified: true,
	}
}

func d06RunSession(t *testing.T, coord *Coordinator) SessionSnapshot {
	t.Helper()
	if err := coord.StartManual(); err != nil {
		t.Fatalf("StartManual: %v", err)
	}
	waitForState(t, coord, StateRecording, 2*time.Second)
	if err := coord.StopManual(); err != nil {
		t.Fatalf("StopManual: %v", err)
	}
	return waitForState(t, coord, StateCompleted, 2*time.Second)
}

// 01：开始捕获失败时仅保留结果，绝不调用投递器（不得退化到仅靠 PID/标题投递）。
func TestD06_CaptureFailureRetainsOnly(t *testing.T) {
	focus := &d06Focus{
		captureInfo: platform.TargetInfo{PID: 4242, Verified: false, Reason: "目标不可验证"},
		captureErr:  platform.ErrTargetUnverified,
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &d06Deliverer{}
	coord := NewCoordinator(Dependencies{
		Speech: &d06Speech{stopText: "保留文本"}, Focus: focus, Deliverer: deliverer,
	}, DefaultConfig())
	defer coord.Close()

	snap := d06RunSession(t, coord)
	if deliverer.calls.Load() != 0 {
		t.Fatalf("捕获失败仍调用了投递器 %d 次", deliverer.calls.Load())
	}
	if snap.SelectedText != "保留文本" || !snap.DeliveryResult.RetainedForCopy ||
		snap.DeliveryResult.Status != platform.DeliveryStatusBlocked {
		t.Fatalf("期望文本保留且投递 blocked，got %+v", snap.DeliveryResult)
	}
}

// 01：起始为密码框、不可编辑时仅保留结果。
func TestD06_SecureOrNonEditableAtCaptureRetainsOnly(t *testing.T) {
	cases := []struct {
		name   string
		target platform.TargetInfo
	}{
		{"secure", platform.TargetInfo{PID: 1, Verified: true, IsSecureField: true, IsEditable: false}},
		{"noneditable", platform.TargetInfo{PID: 1, Verified: true, IsEditable: false}},
		{"unverified", platform.TargetInfo{PID: 1, Verified: false, IsEditable: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			focus := &d06Focus{captureInfo: tc.target, verifyRes: platform.TargetVerifyResult{Valid: true}}
			deliverer := &d06Deliverer{}
			coord := NewCoordinator(Dependencies{
				Speech: &d06Speech{stopText: "retained"}, Focus: focus, Deliverer: deliverer,
			}, DefaultConfig())
			defer coord.Close()
			snap := d06RunSession(t, coord)
			if deliverer.calls.Load() != 0 {
				t.Fatalf("起始目标不可信(%s)仍调用投递器", tc.name)
			}
			if !snap.DeliveryResult.RetainedForCopy {
				t.Fatalf("期望保留供复制，got %+v", snap.DeliveryResult)
			}
		})
	}
}

// 07：Raw 请求必须传 raw 给实时会话，最终仅取真正 RawText，不跑词典/LLM。
func TestD06_RawModePassesRawAndUsesRawText(t *testing.T) {
	speech := &d06Speech{detailed: true, rawText: "raw 123。", selectedText: "123."}
	rewrite := &fakeRewriteRunner{}
	deliverer := &d06Deliverer{}
	cfg := DefaultConfig()
	cfg.TextMode = "raw"
	coord := NewCoordinator(Dependencies{
		Speech: speech, Rewrite: rewrite,
		Focus:     &d06Focus{captureInfo: d06TrustedTarget(), verifyRes: platform.TargetVerifyResult{Valid: true}},
		Deliverer: deliverer, Vocab: &fakeVocabApplier{},
	}, cfg)
	defer coord.Close()

	snap := d06RunSession(t, coord)
	if got := speech.lastStartMode(); got != "raw" {
		t.Fatalf("Raw 模式实时会话 mode=%q, want raw", got)
	}
	if snap.RawText != "raw 123。" || snap.SelectedText != "raw 123。" {
		t.Fatalf("Raw 应仅取 RawText，raw=%q selected=%q", snap.RawText, snap.SelectedText)
	}
	if rewrite.calls.Load() != 0 {
		t.Fatalf("Raw 不得调用 LLM，calls=%d", rewrite.calls.Load())
	}
}

// 07：Fast 保留选中文本语义，同时快照保留真正原文可供复制核对。
func TestD06_FastKeepsSelectedAndRetainsRaw(t *testing.T) {
	speech := &d06Speech{detailed: true, rawText: "raw 123。", selectedText: "123."}
	cfg := DefaultConfig()
	cfg.TextMode = "fast"
	coord := NewCoordinator(Dependencies{
		Speech:    speech,
		Focus:     &d06Focus{captureInfo: d06TrustedTarget(), verifyRes: platform.TargetVerifyResult{Valid: true}},
		Deliverer: &d06Deliverer{},
	}, cfg)
	defer coord.Close()

	snap := d06RunSession(t, coord)
	if got := speech.lastStartMode(); got != "fast" {
		t.Fatalf("Fast 实时会话 mode=%q, want fast", got)
	}
	if snap.SelectedText != "123." {
		t.Fatalf("Fast 应保留选中文本语义，selected=%q", snap.SelectedText)
	}
	if snap.RawText != "raw 123。" {
		t.Fatalf("快照应保留真正原文，raw=%q", snap.RawText)
	}
}

// d06BlockingRewrite 阻塞在 ctx.Done 上，直到会话 context 被取消（验证取消贯穿，不靠 15s 超时假装）。
type d06BlockingRewrite struct {
	calls   atomic.Int32
	started chan struct{}
	done    chan struct{}
	once    sync.Once
}

func (r *d06BlockingRewrite) ProcessText(ctx context.Context, text string, mode string, _ []string) (RewriteResult, error) {
	if r.calls.Add(1) > 1 {
		return RewriteResult{SelectedText: text, ActualMode: mode}, nil
	}
	r.once.Do(func() { close(r.started) })
	select {
	case <-ctx.Done():
		close(r.done)
		return RewriteResult{}, ctx.Err()
	case <-time.After(5 * time.Second):
		return RewriteResult{}, errors.New("rewrite ctx not cancelled")
	}
}

// 11：取消听写必须沿会话 context 中止润色请求，且无迟到投递，下一会话可用。
func TestD06_CancelPropagatesToRewriteContext(t *testing.T) {
	rw := &d06BlockingRewrite{started: make(chan struct{}), done: make(chan struct{})}
	deliverer := &d06Deliverer{}
	cfg := DefaultConfig()
	cfg.TextMode = "smart"
	coord := NewCoordinator(Dependencies{
		Speech:    &d06Speech{stopText: "draft"},
		Rewrite:   rw,
		Focus:     &d06Focus{captureInfo: d06TrustedTarget(), verifyRes: platform.TargetVerifyResult{Valid: true}},
		Deliverer: deliverer,
	}, cfg)
	defer coord.Close()

	if err := coord.StartManual(); err != nil {
		t.Fatal(err)
	}
	waitForState(t, coord, StateRecording, 2*time.Second)
	if err := coord.StopManual(); err != nil {
		t.Fatal(err)
	}
	waitForState(t, coord, StateRewriting, 2*time.Second)
	<-rw.started
	if err := coord.Cancel(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-rw.done:
	case <-time.After(2 * time.Second):
		t.Fatal("取消未传递到润色请求 context（仍在等待超时）")
	}
	if deliverer.calls.Load() != 0 {
		t.Fatal("取消后发生了迟到投递")
	}
	// 下一会话仍可用。
	if err := coord.StartManual(); err != nil {
		t.Fatalf("取消后下一会话不可用: %v", err)
	}
	waitForState(t, coord, StateRecording, 2*time.Second)
	_ = coord.Cancel()
}

// 08（Coordinator 侧）：ShowHUD 关闭时不调用 Show；成功终态清理 HUD（Hide）。
func TestD06_HUDSwitchOffAndTerminalCleanup(t *testing.T) {
	t.Run("switch off never shows", func(t *testing.T) {
		hud := &fakeHUD{}
		cfg := DefaultConfig()
		cfg.ShowHUD = false
		coord := NewCoordinator(Dependencies{
			Speech: &d06Speech{stopText: "x"}, HUD: hud,
			Focus:     &d06Focus{captureInfo: d06TrustedTarget(), verifyRes: platform.TargetVerifyResult{Valid: true}},
			Deliverer: &d06Deliverer{},
		}, cfg)
		defer coord.Close()
		_ = d06RunSession(t, coord)
		if hud.ShowCount() != 0 {
			t.Fatalf("ShowHUD=false 仍 Show %d 次", hud.ShowCount())
		}
	})
	t.Run("delivered terminal hides panel", func(t *testing.T) {
		hud := &fakeHUD{}
		cfg := DefaultConfig()
		cfg.ShowHUD = true
		coord := NewCoordinator(Dependencies{
			Speech: &d06Speech{stopText: "x"}, HUD: hud,
			Focus:     &d06Focus{captureInfo: d06TrustedTarget(), verifyRes: platform.TargetVerifyResult{Valid: true}},
			Deliverer: &d06Deliverer{},
		}, cfg)
		defer coord.Close()
		_ = d06RunSession(t, coord)
		if hud.ShowCount() == 0 {
			t.Fatal("开启时录音会话应 Show HUD")
		}
		hud.mu.Lock()
		hideCnt := hud.hideCnt
		hud.mu.Unlock()
		if hideCnt == 0 {
			t.Fatal("成功终态未清理（Hide）原生 HUD")
		}
	})
}

// 08：投递受阻终态应在原生 HUD 预览文本中带保留文本（主窗隐藏时也能看到可复制内容）。
func TestD06_BlockedTerminalShowsRetainedTextInHUD(t *testing.T) {
	hud := &fakeHUD{}
	cfg := DefaultConfig()
	cfg.ShowHUD = true
	blockFocus := &d06Focus{captureInfo: d06TrustedTarget(), verifyRes: platform.TargetVerifyResult{
		Valid: false, Blocked: true, Reason: "目标已切换",
	}, verifyErr: platform.ErrTargetChanged}
	coord := NewCoordinator(Dependencies{
		Speech:    &d06Speech{stopText: "保留下来手动复制"},
		HUD:       hud,
		Focus:     blockFocus,
		Deliverer: &d06Deliverer{focus: blockFocus},
	}, cfg)
	defer coord.Close()
	_ = d06RunSession(t, coord)

	hud.mu.Lock()
	shows := append([]platform.HudViewState(nil), hud.shows...)
	hud.mu.Unlock()
	found := false
	for _, s := range shows {
		if strings.Contains(s.PreviewText, "保留下来手动复制") {
			found = true
		}
	}
	if !found {
		t.Fatalf("受阻终态 HUD 预览未带保留文本，shows=%+v", shows)
	}
}

type actionHUD struct {
	*fakeHUD
	cancel func(string)
}

func (h *actionHUD) SetCancelHandler(f func(string)) { h.cancel = f }

func TestD06HUDSessionActions(t *testing.T) {
	hud := &actionHUD{fakeHUD: &fakeHUD{}}
	cfg := DefaultConfig()
	cfg.ShowHUD = true
	coord := NewCoordinator(Dependencies{Speech: &d06Speech{}, HUD: hud, Focus: &d06Focus{captureInfo: d06TrustedTarget()}}, cfg)
	defer coord.Close()
	if err := coord.StartManual(); err != nil {
		t.Fatal(err)
	}
	first := waitForState(t, coord, StateRecording, time.Second)
	hud.cancel(first.SessionID)
	waitForState(t, coord, StateCancelled, time.Second)
	if err := coord.StartManual(); err != nil {
		t.Fatal(err)
	}
	next := waitForState(t, coord, StateRecording, time.Second)
	hud.cancel(first.SessionID)
	coord.OnAudioLevel(first.SessionID, first.Generation, .9)
	coord.OnASRPartial(first.SessionID, first.Generation, "old")
	if s := coord.StateSnapshot(); s.State != StateRecording || s.Level != 0 || s.PartialText != "" {
		t.Fatal("stale action or frame reached new session")
	}
	coord.OnAudioLevel(next.SessionID, next.Generation, .35)
	coord.OnASRPartial(next.SessionID, next.Generation, "current")
	hud.mu.Lock()
	last := hud.shows[len(hud.shows)-1]
	hud.mu.Unlock()
	if last.Level != .35 || last.PreviewText != "current" {
		t.Fatal("live frame missing")
	}
}
