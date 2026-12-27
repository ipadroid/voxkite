package dictation

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

type modeHotkeyCountingStub struct {
	events   chan platform.HotkeyEvent
	regCalls atomic.Int32
}

func (h *modeHotkeyCountingStub) Register(platform.HotkeyConfig) error {
	h.regCalls.Add(1)
	return nil
}
func (h *modeHotkeyCountingStub) Events() <-chan platform.HotkeyEvent { return h.events }
func (h *modeHotkeyCountingStub) Unregister() error                   { return nil }
func (h *modeHotkeyCountingStub) Close() error                        { return nil }

// 验证 ResolveFrozenTextMode 在可信无规则、仅 BundleID/AppName、无标识、安全 Role/Subrole 与不可编辑下的策略。
func TestD06Mode_ResolveFrozenTextModeBoundaries(t *testing.T) {
	trusted := d06TrustedTarget()
	onlyAppName := platform.TargetInfo{PID: 1, AppName: "Notes", Verified: true, IsEditable: true}
	onlyBundleID := platform.TargetInfo{PID: 1, BundleID: "com.apple.Notes", Verified: true, IsEditable: true}
	noIdentity := platform.TargetInfo{PID: 1, Verified: true, IsEditable: true}
	nonEditable := platform.TargetInfo{PID: 1, BundleID: "com.apple.Safari", AppName: "Safari", Verified: true, IsEditable: false}
	secureRole := platform.TargetInfo{PID: 1, BundleID: "com.apple.Safari", AppName: "Safari", ElementRole: "AXSecureTextField", Verified: true, IsEditable: true}
	secureSubrole := platform.TargetInfo{PID: 1, BundleID: "com.apple.Safari", AppName: "Safari", ElementSubrole: "AXSecureTextField", Verified: true, IsEditable: true}

	cases := []struct {
		name     string
		global   string
		target   platform.TargetInfo
		err      error
		resolved SessionProfile
		wantMode string
		wantFB   string
	}{
		{"trusted no_matching_profile inherits global rewrite", "rewrite", trusted, nil, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, "rewrite", ""},
		{"trusted no_matching_profile inherits global fast", "fast", trusted, nil, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, "fast", ""},
		{"trusted no_matching_profile inherits global raw", "raw", trusted, nil, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, "raw", ""},
		{"only AppName no_matching_profile inherits global rewrite", "rewrite", onlyAppName, nil, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, "rewrite", ""},
		{"only BundleID no_matching_profile inherits global rewrite", "rewrite", onlyBundleID, nil, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, "rewrite", ""},
		{"hit profile overrides global rewrite", "rewrite", trusted, nil, SessionProfile{Matched: true, TextMode: "raw"}, "raw", ""},
		{"no identity falls back to fast", "rewrite", noIdentity, nil, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, "fast", "unverified_target_fallback"},
		{"non-editable falls back to fast", "rewrite", nonEditable, nil, SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}, "fast", "unverified_target_fallback"},
		{"secure role falls back to fast", "rewrite", secureRole, nil, SessionProfile{Matched: true, TextMode: "rewrite"}, "fast", "secure_field_fallback"},
		{"secure subrole falls back to fast", "rewrite", secureSubrole, nil, SessionProfile{Matched: true, TextMode: "rewrite"}, "fast", "secure_field_fallback"},
		{"resolver empty fallback reason falls back to fast", "rewrite", trusted, nil, SessionProfile{Matched: false, FallbackReason: ""}, "fast", "unverified_target_fallback"},
		{"resolver error reason falls back to fast", "rewrite", trusted, nil, SessionProfile{Matched: false, FallbackReason: "profile_manager_unavailable"}, "fast", "profile_manager_unavailable"},
		{"capture error falls back to fast", "rewrite", trusted, platform.ErrTargetUnverified, SessionProfile{Matched: true, TextMode: "rewrite"}, "fast", "unverified_target_fallback"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mode, _, _, fb := ResolveFrozenTextMode(tc.global, tc.target, tc.err, tc.resolved, true)
			if mode != tc.wantMode || fb != tc.wantFB {
				t.Fatalf("got (mode=%q, fb=%q) want (mode=%q, fb=%q)", mode, fb, tc.wantMode, tc.wantFB)
			}
		})
	}
}

// 真实 Coordinator：全局 rewrite + 已装配 ProfileResolver 返回 no_matching_profile，
// 实时阶段传 fast、末尾调用 1 次 rewrite、正常投递；显式 raw/fast 不调 LLM；安全/无标识/复验失败均回退 fast 且不调 LLM。
func TestD06Mode_CoordinatorGlobalInheritanceAndFallbacks(t *testing.T) {
	t.Run("global rewrite with no_matching_profile runs rewrite once at end", func(t *testing.T) {
		speech := &d06Speech{detailed: true, rawText: "raw 123", selectedText: "123"}
		rewrite := &fakeRewriteRunner{}
		resolver := &d12Resolver{profile: SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}}
		deliverer := &d06Deliverer{}
		cfg := DefaultConfig()
		cfg.TextMode = "rewrite"
		coord := d12Coordinator(t, cfg, speech, rewrite, d12ValidFocus(), deliverer, resolver)

		snap := d06RunSession(t, coord)
		if speech.lastStartMode() != "fast" {
			t.Fatalf("rewrite realtime must stay fast, got %q", speech.lastStartMode())
		}
		if rewrite.calls.Load() != 1 {
			t.Fatalf("expected 1 LLM call at end, got %d", rewrite.calls.Load())
		}
		if snap.TextMode != "rewrite" || snap.ActualMode != "rewrite" || !strings.Contains(snap.SelectedText, "[LLM:rewrite]") {
			t.Fatalf("expected rewrite result, got %+v", snap)
		}
		if deliverer.calls.Load() != 1 {
			t.Fatalf("expected 1 delivery, got %d", deliverer.calls.Load())
		}
	})

	t.Run("global fast with no_matching_profile inherits fast with empty fallbackReason", func(t *testing.T) {
		speech := &d06Speech{detailed: true, rawText: "raw 123", selectedText: "123"}
		rewrite := &fakeRewriteRunner{}
		resolver := &d12Resolver{profile: SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}}
		cfg := DefaultConfig()
		cfg.TextMode = "fast"
		coord := d12Coordinator(t, cfg, speech, rewrite, d12ValidFocus(), &d06Deliverer{}, resolver)

		snap := d06RunSession(t, coord)
		if speech.lastStartMode() != "fast" || snap.TextMode != "fast" || snap.ActualMode != "fast" {
			t.Fatalf("expected fast mode, got start=%q snap=%+v", speech.lastStartMode(), snap)
		}
		if snap.FallbackReason != "" {
			t.Fatalf("normal global fast inheritance must have empty FallbackReason, got %q", snap.FallbackReason)
		}
		if rewrite.calls.Load() != 0 {
			t.Fatalf("fast must never call LLM, got %d", rewrite.calls.Load())
		}
	})

	t.Run("global raw with no_matching_profile stays raw and skips LLM", func(t *testing.T) {
		speech := &d06Speech{detailed: true, rawText: "raw 123", selectedText: "123"}
		rewrite := &fakeRewriteRunner{}
		resolver := &d12Resolver{profile: SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}}
		cfg := DefaultConfig()
		cfg.TextMode = "raw"
		coord := d12Coordinator(t, cfg, speech, rewrite, d12ValidFocus(), &d06Deliverer{}, resolver)

		snap := d06RunSession(t, coord)
		if speech.lastStartMode() != "raw" || snap.TextMode != "raw" || snap.SelectedText != "raw 123" {
			t.Fatalf("expected raw mode, got start=%q snap=%+v", speech.lastStartMode(), snap)
		}
		if rewrite.calls.Load() != 0 {
			t.Fatalf("raw must never call LLM, got %d", rewrite.calls.Load())
		}
	})

	t.Run("secure AXSecureTextField role and subrole freeze fast with zero LLM and zero delivery", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			target platform.TargetInfo
		}{
			{"role", platform.TargetInfo{PID: 42, BundleID: "com.test.app", AppName: "App", ElementRole: "AXSecureTextField", Verified: true, IsEditable: true}},
			{"subrole", platform.TargetInfo{PID: 42, BundleID: "com.test.app", AppName: "App", ElementSubrole: "AXSecureTextField", Verified: true, IsEditable: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				speech := &d06Speech{stopText: "secret"}
				rewrite := &fakeRewriteRunner{}
				resolver := &d12Resolver{profile: SessionProfile{Matched: true, TextMode: "rewrite"}}
				deliverer := &d06Deliverer{}
				focus := &d06Focus{captureInfo: tc.target, verifyRes: platform.TargetVerifyResult{Valid: true}}
				cfg := DefaultConfig()
				cfg.TextMode = "rewrite"
				coord := d12Coordinator(t, cfg, speech, rewrite, focus, deliverer, resolver)

				snap := d06RunSession(t, coord)
				if resolver.calls.Load() != 0 || rewrite.calls.Load() != 0 || deliverer.calls.Load() != 0 {
					t.Fatalf("secure field must block resolve/llm/deliver: resolver=%d rewrite=%d deliver=%d",
						resolver.calls.Load(), rewrite.calls.Load(), deliverer.calls.Load())
				}
				if snap.TextMode != "fast" || !snap.DeliveryResult.RetainedForCopy {
					t.Fatalf("expected fast + retained for copy, got %+v", snap)
				}
			})
		}
	})

	t.Run("unidentified target falls back to fast with zero LLM", func(t *testing.T) {
		speech := &d06Speech{stopText: "hello"}
		rewrite := &fakeRewriteRunner{}
		resolver := &d12Resolver{profile: SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}}
		focus := &d06Focus{
			captureInfo: platform.TargetInfo{PID: 42, Verified: true, IsEditable: true},
			verifyRes:   platform.TargetVerifyResult{Valid: true},
		}
		cfg := DefaultConfig()
		cfg.TextMode = "rewrite"
		coord := d12Coordinator(t, cfg, speech, rewrite, focus, &d06Deliverer{}, resolver)

		snap := d06RunSession(t, coord)
		if snap.TextMode != "fast" || rewrite.calls.Load() != 0 {
			t.Fatalf("unidentified target must fall back to fast with 0 LLM, mode=%q calls=%d", snap.TextMode, rewrite.calls.Load())
		}
	})

	t.Run("reverify failure under inherited global rewrite skips LLM and delivery", func(t *testing.T) {
		speech := &d06Speech{detailed: true, rawText: "raw 123", selectedText: "123"}
		rewrite := &fakeRewriteRunner{}
		resolver := &d12Resolver{profile: SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}}
		focus := d12ValidFocus()
		focus.verifyRes = platform.TargetVerifyResult{Valid: false, Blocked: true, Reason: "switched"}
		focus.verifyErr = platform.ErrTargetChanged
		deliverer := &d06Deliverer{}
		cfg := DefaultConfig()
		cfg.TextMode = "rewrite"
		coord := d12Coordinator(t, cfg, speech, rewrite, focus, deliverer, resolver)

		snap := d06RunSession(t, coord)
		if rewrite.calls.Load() != 0 || deliverer.calls.Load() != 0 || snap.ActualMode != "fast" || !snap.DeliveryResult.RetainedForCopy {
			t.Fatalf("reverify failure must skip LLM/deliver and report fast: snap=%+v rewrite=%d deliver=%d", snap, rewrite.calls.Load(), deliverer.calls.Load())
		}
	})
}

// SetDefaultTextMode 仅更新默认文字模式，不重注册热键、不覆盖其他配置、且不改变已冻结的活跃会话。
func TestD06Mode_SetDefaultTextModeDoesNotReregisterHotkeyOrBreakFrozenSession(t *testing.T) {
	hk := &modeHotkeyCountingStub{events: make(chan platform.HotkeyEvent, 4)}
	speech := &d06Speech{detailed: true, rawText: "raw 123", selectedText: "123"}
	rewrite := &fakeRewriteRunner{}
	resolver := &d12Resolver{profile: SessionProfile{Matched: false, FallbackReason: "no_matching_profile"}}
	cfg := DefaultConfig()
	cfg.TextMode = "fast"
	cfg.ShowHUD = false
	cfg.MaxRecordingDuration = 45 * time.Second
	cfg.Hotkey = platform.HotkeyConfig{PTTHotkey: "RightCommand", PTTEnabled: true}

	coord := NewCoordinator(Dependencies{
		Hotkey: hk, Speech: speech, Rewrite: rewrite, Focus: d12ValidFocus(), Deliverer: &d06Deliverer{},
	}, cfg)
	coord.SetProfileResolver(resolver)
	defer coord.Close()

	if err := coord.StartHotkeyLoop(); err != nil {
		t.Fatalf("StartHotkeyLoop: %v", err)
	}
	if hk.regCalls.Load() != 1 {
		t.Fatalf("expected 1 initial Register call, got %d", hk.regCalls.Load())
	}

	// 空闲时切换默认模式：不重注册热键，且保留其他配置项。
	coord.SetDefaultTextMode("rewrite")
	if hk.regCalls.Load() != 1 {
		t.Fatalf("SetDefaultTextMode must not re-register hotkey, regCalls=%d", hk.regCalls.Load())
	}
	if got := coord.StateSnapshot().TextMode; got != "rewrite" {
		t.Fatalf("idle snapshot TextMode=%q want rewrite", got)
	}
	if coord.HotkeyConfig() != cfg.Hotkey {
		t.Fatalf("HotkeyConfig mutated: %+v", coord.HotkeyConfig())
	}

	// 活跃会话冻结：在 rewrite 会话录音期间切换为 raw，本次会话仍完成 rewrite；下一次会话才用 raw。
	if err := coord.StartManual(); err != nil {
		t.Fatal(err)
	}
	waitForState(t, coord, StateRecording, 2*time.Second)

	coord.SetDefaultTextMode("raw")
	if hk.regCalls.Load() != 1 {
		t.Fatalf("SetDefaultTextMode during session must not re-register hotkey, regCalls=%d", hk.regCalls.Load())
	}

	if err := coord.StopManual(); err != nil {
		t.Fatal(err)
	}
	snap1 := waitForState(t, coord, StateCompleted, 2*time.Second)
	if snap1.TextMode != "rewrite" || rewrite.calls.Load() != 1 {
		t.Fatalf("active session must stay frozen at rewrite: snap=%+v rewrite=%d", snap1, rewrite.calls.Load())
	}

	coord.Dismiss()
	snap2 := d06RunSession(t, coord)
	if snap2.TextMode != "raw" || speech.lastStartMode() != "raw" || rewrite.calls.Load() != 1 {
		t.Fatalf("next session must use new default raw without LLM: snap=%+v start=%q rewrite=%d", snap2, speech.lastStartMode(), rewrite.calls.Load())
	}
}
