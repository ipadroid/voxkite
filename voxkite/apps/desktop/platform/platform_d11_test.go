//go:build darwin && cgo

package platform

import (
	"errors"
	"testing"
	"time"
)

func TestDarwinPermissionProbe(t *testing.T) {
	probe := ProbePermissions()
	t.Logf("darwin permissions: accessibility=%v inputMonitoring=%v", probe.Accessibility, probe.InputMonitoring)
}

func TestDarwinHotkeyHealthAndRecover(t *testing.T) {
	adapter := NewPlatformAdapter()
	rec, ok := adapter.Hotkey.(RecoverableHotkeyProvider)
	if !ok {
		t.Fatalf("expected darwin hotkey provider to implement RecoverableHotkeyProvider")
	}

	// 未注册前健康状态应为 false
	if rec.IsHealthy() {
		t.Fatalf("expected IsHealthy=false before Register")
	}

	err := rec.Register(HotkeyConfig{
		PTTHotkey:     "RightOption",
		ToggleHotkey:  "Option+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
	})
	if errors.Is(err, ErrPermissionDenied) {
		t.Logf("CGEventTap permission denied (expected in unprivileged terminal): %v", err)
		_ = rec.Recover()
		_ = rec.Close()
		return
	}
	if err != nil {
		t.Fatalf("Register failed: %v", err)
	}
	defer func() { _ = rec.Close() }()

	if !rec.IsHealthy() {
		t.Fatalf("expected IsHealthy=true after Register")
	}

	// 模拟系统唤醒或权限恢复后重建 EventTap
	if err := rec.Recover(); err != nil {
		t.Fatalf("Recover failed: %v", err)
	}
	if !rec.IsHealthy() {
		t.Fatalf("expected IsHealthy=true after Recover")
	}
}

func TestDarwinPasteboardConditionalRestoreTiming(t *testing.T) {
	// 连续多轮写入与条件恢复，验证无状态串扰且每次 changeCount 递增
	for i := 0; i < 5; i++ {
		res := ProbePasteboardConditionalRestore(i%2 == 1)
		if res.ChangeAfterWrite <= res.ChangeBefore {
			t.Fatalf("round %d: expected changeCount to increment", i)
		}
		if i%2 == 0 && !res.Restored {
			t.Fatalf("round %d: expected normal conditional restore=true", i)
		}
		if i%2 == 1 && (res.Restored || !res.PreservedUserContent) {
			t.Fatalf("round %d: expected concurrent copy to be preserved, got %+v", i, res)
		}
	}

	// 验证 darwinTextDeliverer 默认恢复延迟为 250ms（兼容 Electron/Chromium 跨进程异步读取剪贴板）
	d := &darwinTextDeliverer{focus: &darwinFocusInspector{}}
	if got := d.effectiveRestoreDelay(); got != 250*time.Millisecond {
		t.Fatalf("unexpected effectiveRestoreDelay: got %v, want %v", got, 250*time.Millisecond)
	}
	// 验证显式配置的短延迟仍生效（供测试或特定场景覆盖）
	dCustom := &darwinTextDeliverer{focus: &darwinFocusInspector{}, restoreDelay: 15 * time.Millisecond}
	if got := dCustom.effectiveRestoreDelay(); got != 15*time.Millisecond {
		t.Fatalf("unexpected custom effectiveRestoreDelay: got %v, want %v", got, 15*time.Millisecond)
	}
}

func TestShouldPreferPasteDelivery(t *testing.T) {
	cases := []struct {
		name   string
		target TargetInfo
		want   bool
	}{
		{
			name:   "AXWebArea role",
			target: TargetInfo{BundleID: "com.example.App", ElementRole: "AXWebArea"},
			want:   true,
		},
		{
			name:   "AXGroup role",
			target: TargetInfo{BundleID: "com.example.App", ElementRole: "AXGroup"},
			want:   true,
		},
		{
			name:   "AXStaticText role",
			target: TargetInfo{BundleID: "com.example.App", ElementRole: "AXStaticText"},
			want:   true,
		},
		{
			name:   "ContentEditable subrole",
			target: TargetInfo{BundleID: "com.example.App", ElementRole: "AXTextArea", ElementSubrole: "AXContentEditable"},
			want:   true,
		},
		{
			name:   "Web subrole",
			target: TargetInfo{BundleID: "com.example.App", ElementRole: "AXTextArea", ElementSubrole: "AXWebInput"},
			want:   true,
		},
		{
			name:   "Chrome",
			target: TargetInfo{BundleID: "com.google.Chrome", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "VS Code",
			target: TargetInfo{BundleID: "com.microsoft.VSCode", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "T3 Code",
			target: TargetInfo{BundleID: "com.t3.code", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "ToDesktop Electron app",
			target: TargetInfo{BundleID: "com.todesktop.230313mzl4w4u92", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "Generic Electron app",
			target: TargetInfo{BundleID: "com.electron.myapp", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "Terminal",
			target: TargetInfo{BundleID: "com.apple.Terminal", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "iTerm2",
			target: TargetInfo{BundleID: "com.googlecode.iterm2", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "Warp",
			target: TargetInfo{BundleID: "dev.warp.Warp-Stable", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "Ghostty",
			target: TargetInfo{BundleID: "com.mitchellh.ghostty", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "WeChat",
			target: TargetInfo{BundleID: "com.tencent.xinWeChat", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "Feishu",
			target: TargetInfo{BundleID: "com.bytedance.feishu", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "Slack",
			target: TargetInfo{BundleID: "com.tinyspeck.slackmacgap", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "Claude Desktop",
			target: TargetInfo{BundleID: "com.anthropic.claudefordesktop", ElementRole: "AXTextArea"},
			want:   true,
		},
		{
			name:   "Native TextEdit AXTextArea",
			target: TargetInfo{BundleID: "com.apple.TextEdit", ElementRole: "AXTextArea"},
			want:   false,
		},
		{
			name:   "Empty target",
			target: TargetInfo{},
			want:   false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldPreferPasteDelivery(tc.target); got != tc.want {
				t.Fatalf("shouldPreferPasteDelivery(%+v) = %v, want %v", tc.target, got, tc.want)
			}
		})
	}
}

type stubFocusInspector struct {
	verifyResult TargetVerifyResult
	verifyErr    error
}

func (s *stubFocusInspector) CaptureTarget() (TargetInfo, error) {
	return s.verifyResult.Current, s.verifyErr
}

func (s *stubFocusInspector) VerifyTarget(_ TargetInfo) (TargetVerifyResult, error) {
	return s.verifyResult, s.verifyErr
}

func TestDarwinTextDelivererSafetyGuards(t *testing.T) {
	// 1. 空文本应被拦截且不保留剪贴板复制标志
	d := &darwinTextDeliverer{
		focus:        &stubFocusInspector{},
		restoreDelay: 5 * time.Millisecond,
	}
	resEmpty := d.Deliver(TargetInfo{PID: 123, BundleID: "com.apple.TextEdit"}, "   ", DeliveryStrategyAuto)
	if resEmpty.Status != DeliveryStatusBlocked || resEmpty.Method != "none" || resEmpty.RetainedForCopy {
		t.Fatalf("unexpected empty text result: %+v", resEmpty)
	}

	// 2. 密码框或校验失败应被拦截并保留文本供手动复制
	dBlocked := &darwinTextDeliverer{
		focus: &stubFocusInspector{
			verifyResult: TargetVerifyResult{
				Valid:   true,
				Blocked: true,
				Reason:  "密码输入框禁止自动投递",
				Current: TargetInfo{PID: 123, BundleID: "com.apple.TextEdit", IsSecureField: true},
			},
		},
		restoreDelay: 5 * time.Millisecond,
	}
	resBlocked := dBlocked.Deliver(TargetInfo{PID: 123, BundleID: "com.apple.TextEdit"}, "hello", DeliveryStrategyAuto)
	if resBlocked.Status != DeliveryStatusBlocked || resBlocked.Method != "none" || !resBlocked.RetainedForCopy {
		t.Fatalf("unexpected blocked result: %+v", resBlocked)
	}

	// 3. D06 同元素要求：无起始绑定元素（替身焦点）时不得按 PID 寻焦插入，
	// ax_only 一样只能阻断保留（不触发粘贴），与旧"无效 PID 返回 unknown"语义相比更保守。
	dAXOnly := &darwinTextDeliverer{
		focus: &stubFocusInspector{
			verifyResult: TargetVerifyResult{
				Valid:   true,
				Blocked: false,
				Current: TargetInfo{PID: 999999, BundleID: "com.google.Chrome", ElementRole: "AXWebArea"},
			},
		},
		restoreDelay: 5 * time.Millisecond,
	}
	resAXOnly := dAXOnly.Deliver(TargetInfo{PID: 999999, BundleID: "com.google.Chrome"}, "hello", DeliveryStrategyAXOnly)
	if resAXOnly.Status != DeliveryStatusBlocked || resAXOnly.Method != "none" || !resAXOnly.RetainedForCopy {
		t.Fatalf("unexpected ax_only result: %+v", resAXOnly)
	}
}

func TestEditorDeliveryRegression(t *testing.T) {
	for _, id := range []string{"md.obsidian", "com.t3tools.t3code", "com.google.Chrome", "com.apple.Safari", "org.mozilla.firefox", "com.microsoft.edgemac"} {
		if !shouldPreferPasteDelivery(TargetInfo{BundleID: id, ElementRole: "AXTextArea"}) {
			t.Errorf("unsafe AX success path %s", id)
		}
	}
	for _, s := range []string{"hello\n", "\t", "\x1b", "", "\x00"} {
		if safeUnicodeInput(s) {
			t.Fatalf("accepted %q", s)
		}
	}
	if !safeUnicodeInput("你好，Obsidian 👋") {
		t.Fatal("rejected speech")
	}
	if hudSignal(0) != 0 || hudSignal(.02) < .45 || hudSignal(.1) <= hudSignal(.02) || hudSignal(1) > 1 {
		t.Fatal("waveform range")
	}
}
