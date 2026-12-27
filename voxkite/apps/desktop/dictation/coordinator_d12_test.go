package dictation

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

// d12Resolver 是 D12 会话 Profile 解析替身：可随测试中途变更以验证冻结语义。
type d12Resolver struct {
	mu      sync.Mutex
	profile SessionProfile
	calls   atomic.Int32
}

func (r *d12Resolver) ResolveProfile(_ platform.TargetInfo) SessionProfile {
	r.calls.Add(1)
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.profile
}

func (r *d12Resolver) set(p SessionProfile) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.profile = p
}

func d12Coordinator(t *testing.T, cfg Config, speech *d06Speech, rewrite *fakeRewriteRunner, focus *d06Focus, deliverer *d06Deliverer, resolver *d12Resolver) *Coordinator {
	t.Helper()
	coord := NewCoordinator(Dependencies{
		Speech: speech, Rewrite: rewrite, Focus: focus, Deliverer: deliverer,
	}, cfg)
	if resolver != nil {
		coord.SetProfileResolver(resolver)
	}
	t.Cleanup(func() { _ = coord.Close() })
	return coord
}

func d12ValidFocus() *d06Focus {
	return &d06Focus{captureInfo: d06TrustedTarget(), verifyRes: platform.TargetVerifyResult{Valid: true}}
}

// 纯函数：冻结策略共用逻辑（执行与预览共用同一函数）。
func TestD12ResolveFrozenTextMode(t *testing.T) {
	trusted := d06TrustedTarget()
	untrusted := d06TrustedTarget()
	untrusted.Verified = false
	secure := d06TrustedTarget()
	secure.IsSecureField = true

	cases := []struct {
		name     string
		global   string
		target   platform.TargetInfo
		resolved SessionProfile
		hasRes   bool
		wantMode string
	}{
		{"no resolver keeps global smart", "smart", trusted, SessionProfile{}, false, "smart"},
		{"hit raw overrides global smart", "smart", trusted, SessionProfile{Matched: true, TextMode: "raw"}, true, "raw"},
		{"hit smart explicit kept", "fast", trusted, SessionProfile{Matched: true, TextMode: "smart"}, true, "smart"},
		{"miss with no_matching_profile inherits global smart", "smart", trusted, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, true, "smart"},
		{"miss with no_matching_profile inherits global rewrite", "rewrite", trusted, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, true, "rewrite"},
		{"miss without no_matching_profile forces fast", "rewrite", trusted, SessionProfile{Matched: false, FallbackReason: "profile_manager_unavailable"}, true, "fast"},
		{"untrusted forces fast even if resolver says smart", "smart", untrusted, SessionProfile{Matched: true, TextMode: "smart"}, true, "fast"},
		{"secure forces fast", "rewrite", secure, SessionProfile{Matched: true, TextMode: "rewrite"}, true, "fast"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, _, _, _ := ResolveFrozenTextMode(tc.global, tc.target, nil, tc.resolved, tc.hasRes)
			if mode != tc.wantMode {
				t.Fatalf("mode=%q want %q", mode, tc.wantMode)
			}
		})
	}
	// 捕获错误同样不可信。
	mode, _, _, _ := ResolveFrozenTextMode("smart", trusted, platform.ErrTargetUnverified, SessionProfile{Matched: true, TextMode: "smart"}, true)
	if mode != "fast" {
		t.Fatalf("capture error must freeze fast, got %q", mode)
	}
}

// 命中 Raw 覆盖全局 Smart：实时传 raw、仅原文、不调用 LLM。
func TestD12ProfileHitRawOverridesGlobalSmart(t *testing.T) {
	speech := &d06Speech{detailed: true, rawText: "raw 123。", selectedText: "123."}
	rewrite := &fakeRewriteRunner{}
	resolver := &d12Resolver{profile: SessionProfile{Matched: true, TextMode: "raw"}}
	cfg := DefaultConfig()
	cfg.TextMode = "smart"
	coord := d12Coordinator(t, cfg, speech, rewrite, d12ValidFocus(), &d06Deliverer{}, resolver)

	snap := d06RunSession(t, coord)
	if got := speech.lastStartMode(); got != "raw" {
		t.Fatalf("frozen raw must start realtime raw, got %q", got)
	}
	if snap.TextMode != "raw" || snap.SelectedText != "raw 123。" || snap.RawText != "raw 123。" {
		t.Fatalf("raw session mismatch: mode=%q selected=%q raw=%q", snap.TextMode, snap.SelectedText, snap.RawText)
	}
	if rewrite.calls.Load() != 0 {
		t.Fatalf("hit raw must never call LLM, calls=%d", rewrite.calls.Load())
	}
	if resolver.calls.Load() == 0 {
		t.Fatal("trusted capture must resolve profile")
	}
}

// 可信且已识别应用明确 no_matching_profile：正常继承全局模式（如全局 Smart 则末尾调用一次 LLM）。
func TestD12ProfileMissInheritsGlobalMode(t *testing.T) {
	speech := &d06Speech{detailed: true, rawText: "raw 123。", selectedText: "123."}
	rewrite := &fakeRewriteRunner{}
	resolver := &d12Resolver{profile: SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}}
	cfg := DefaultConfig()
	cfg.TextMode = "smart"
	coord := d12Coordinator(t, cfg, speech, rewrite, d12ValidFocus(), &d06Deliverer{}, resolver)

	snap := d06RunSession(t, coord)
	if got := speech.lastStartMode(); got != "fast" {
		t.Fatalf("smart realtime must stay fast, got %q", got)
	}
	if snap.TextMode != "smart" || snap.ActualMode != "smart" || !strings.Contains(snap.SelectedText, "[LLM:smart]") {
		t.Fatalf("no_matching_profile must inherit global smart: mode=%q actual=%q selected=%q", snap.TextMode, snap.ActualMode, snap.SelectedText)
	}
	if rewrite.calls.Load() != 1 {
		t.Fatalf("inherited smart must call LLM once, calls=%d", rewrite.calls.Load())
	}
}

// 不可信捕获（错误/密码）：不解析 Profile（解析次数为 0）、冻结 Fast、不调用 LLM、仅保留结果。
func TestD12ProfileUntrustedCaptureNeverResolvesOrCallsLLM(t *testing.T) {
	cases := []struct {
		name  string
		focus *d06Focus
	}{
		{
			name: "capture error",
			focus: &d06Focus{
				captureInfo: platform.TargetInfo{PID: 4242, Verified: false},
				captureErr:  platform.ErrTargetUnverified,
				verifyRes:   platform.TargetVerifyResult{Valid: true},
			},
		},
		{
			name: "secure field",
			focus: &d06Focus{
				captureInfo: platform.TargetInfo{PID: 4242, Verified: true, IsSecureField: true, IsEditable: true},
				verifyRes:   platform.TargetVerifyResult{Valid: true},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			speech := &d06Speech{stopText: "保留文本"}
			rewrite := &fakeRewriteRunner{}
			resolver := &d12Resolver{profile: SessionProfile{Matched: true, TextMode: "smart"}}
			cfg := DefaultConfig()
			cfg.TextMode = "smart"
			deliverer := &d06Deliverer{}
			coord := d12Coordinator(t, cfg, speech, rewrite, tc.focus, deliverer, resolver)

			snap := d06RunSession(t, coord)
			if resolver.calls.Load() != 0 {
				t.Fatalf("untrusted capture must not resolve profile, calls=%d", resolver.calls.Load())
			}
			if snap.TextMode != "fast" {
				t.Fatalf("untrusted must freeze fast, got %q", snap.TextMode)
			}
			if rewrite.calls.Load() != 0 {
				t.Fatalf("untrusted must not call LLM, calls=%d", rewrite.calls.Load())
			}
			if deliverer.calls.Load() != 0 || !snap.DeliveryResult.RetainedForCopy {
				t.Fatalf("untrusted must retain only: deliverer=%d snap=%+v", deliverer.calls.Load(), snap.DeliveryResult)
			}
		})
	}
}

// 命中 Smart（显式策略保留）：允许 LLM，实时阶段仍 fast，最终阶段才润色。
func TestD12ProfileHitSmartExplicitStillUsesLLM(t *testing.T) {
	speech := &d06Speech{detailed: true, rawText: "raw 123。", selectedText: "123."}
	rewrite := &fakeRewriteRunner{}
	resolver := &d12Resolver{profile: SessionProfile{Matched: true, TextMode: "smart"}}
	cfg := DefaultConfig()
	cfg.TextMode = "fast"
	coord := d12Coordinator(t, cfg, speech, rewrite, d12ValidFocus(), &d06Deliverer{}, resolver)

	snap := d06RunSession(t, coord)
	if got := speech.lastStartMode(); got != "fast" {
		t.Fatalf("smart realtime must stay fast, got %q", got)
	}
	if rewrite.calls.Load() != 1 || !strings.Contains(snap.SelectedText, "[LLM:smart]") {
		t.Fatalf("hit smart must call LLM once: calls=%d selected=%q", rewrite.calls.Load(), snap.SelectedText)
	}
	if snap.TextMode != "smart" || snap.RawText != "raw 123。" {
		t.Fatalf("snapshot must show frozen smart + raw retained: %+v", snap)
	}
}

// 会话内偏好变化不影响已冻结策略：捕获时 Smart，录音中全局与解析器都改 Raw，执行仍走 Smart。
func TestD12ProfileFrozenAgainstMidSessionPreferenceChange(t *testing.T) {
	speech := &d06Speech{detailed: true, rawText: "raw 123。", selectedText: "123."}
	rewrite := &fakeRewriteRunner{}
	resolver := &d12Resolver{profile: SessionProfile{Matched: true, TextMode: "smart"}}
	cfg := DefaultConfig()
	cfg.TextMode = "smart"
	coord := d12Coordinator(t, cfg, speech, rewrite, d12ValidFocus(), &d06Deliverer{}, resolver)

	if err := coord.StartManual(); err != nil {
		t.Fatal(err)
	}
	waitForState(t, coord, StateRecording, 2*time.Second)
	// 会话中途：外部偏好与解析结果都变化，但本次会话必须保持捕获冻结的 Smart。
	resolver.set(SessionProfile{Matched: true, TextMode: "raw"})
	changed := DefaultConfig()
	changed.TextMode = "raw"
	if err := coord.UpdateConfig(changed); err != nil {
		t.Fatalf("UpdateConfig: %v", err)
	}
	if err := coord.StopManual(); err != nil {
		t.Fatal(err)
	}
	snap := waitForState(t, coord, StateCompleted, 2*time.Second)
	if rewrite.calls.Load() != 1 || !strings.Contains(snap.SelectedText, "[LLM:smart]") {
		t.Fatalf("frozen smart must survive mid-session change: calls=%d selected=%q mode=%q", rewrite.calls.Load(), snap.SelectedText, snap.TextMode)
	}
	if snap.TextMode != "smart" {
		t.Fatalf("snapshot mode must remain frozen smart, got %q", snap.TextMode)
	}
}

// 复验失败（切换应用/目标变化）：不调用 LLM、不投递、仅保留 Fast 结果；原文保留。
func TestD12ProfileReverifyFailureSkipsLLMAndDelivery(t *testing.T) {
	speech := &d06Speech{detailed: true, rawText: "raw 123。", selectedText: "123."}
	rewrite := &fakeRewriteRunner{}
	resolver := &d12Resolver{profile: SessionProfile{Matched: true, TextMode: "smart"}}
	focus := d12ValidFocus()
	focus.verifyRes = platform.TargetVerifyResult{Valid: false, Blocked: true, Reason: "目标已切换"}
	focus.verifyErr = platform.ErrTargetChanged
	cfg := DefaultConfig()
	cfg.TextMode = "fast"
	deliverer := &d06Deliverer{} // 无内部复验替身：Coordinator 自身必须拦截投递
	coord := d12Coordinator(t, cfg, speech, rewrite, focus, deliverer, resolver)

	snap := d06RunSession(t, coord)
	if rewrite.calls.Load() != 0 {
		t.Fatalf("reverify failure must skip LLM, calls=%d", rewrite.calls.Load())
	}
	if deliverer.calls.Load() != 0 {
		t.Fatalf("reverify failure must not deliver, calls=%d", deliverer.calls.Load())
	}
	if !snap.DeliveryResult.RetainedForCopy || snap.SelectedText != "123." || snap.RawText != "raw 123。" {
		t.Fatalf("must retain fast result + raw: selected=%q raw=%q delivery=%+v", snap.SelectedText, snap.RawText, snap.DeliveryResult)
	}
	if snap.ActualMode != "fast" {
		t.Fatalf("reverify failure actual mode must be fast, got %q", snap.ActualMode)
	}
}

// 切换应用（捕获 TextEdit Raw，投递复验已指向另一应用）：Raw 原文保留且不投递。
func TestD12ProfileAppSwitchRetainsRawOnly(t *testing.T) {
	speech := &d06Speech{detailed: true, rawText: "raw 123。", selectedText: "123."}
	rewrite := &fakeRewriteRunner{}
	resolver := &d12Resolver{profile: SessionProfile{Matched: true, TextMode: "raw"}}
	focus := d12ValidFocus()
	focus.verifyRes = platform.TargetVerifyResult{Valid: false, Blocked: true, Reason: "前台应用已切换"}
	focus.verifyErr = platform.ErrTargetChanged
	cfg := DefaultConfig()
	cfg.TextMode = "smart"
	deliverer := &d06Deliverer{focus: focus}
	coord := d12Coordinator(t, cfg, speech, rewrite, focus, deliverer, resolver)

	snap := d06RunSession(t, coord)
	if snap.SelectedText != "raw 123。" || rewrite.calls.Load() != 0 {
		t.Fatalf("app switch raw mismatch: selected=%q rewrite=%d", snap.SelectedText, rewrite.calls.Load())
	}
	if !snap.DeliveryResult.RetainedForCopy {
		t.Fatalf("app switch must retain for copy: %+v", snap.DeliveryResult)
	}
}
