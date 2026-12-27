//go:build darwin && cgo

package platform

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMain：NSPanel 只能在主线程创建。测试进程无 App 主循环，故由主 goroutine
// （初始即在操作系统主线程上）锁定线程并持续泵 CFRunLoop，使主队列同步派发可达；
// 真实 App 由 Wails 主循环承担同样职责。
func TestMain(m *testing.M) {
	runtime.LockOSThread()
	done := make(chan int, 1)
	go func() { done <- m.Run() }()
	for {
		select {
		case code := <-done:
			os.Exit(code)
		default:
			pumpMainRunLoopOnce()
		}
	}
}

// 01：起始目标信任判定——密码/不可编辑/未验证/无 PID 一律阻断（禁止仅靠 PID+标题）。
func TestD06ExpectedTargetBlockReason(t *testing.T) {
	trusted := TargetInfo{PID: 100, BundleID: "com.apple.TextEdit", IsEditable: true, Verified: true}
	if got := expectedTargetBlockReason(trusted); got != "" {
		t.Fatalf("trusted blocked: %q", got)
	}
	cases := []struct {
		name   string
		target TargetInfo
	}{
		{"no pid", TargetInfo{PID: 0, IsEditable: true, Verified: true}},
		{"unverified", TargetInfo{PID: 1, IsEditable: true, Verified: false}},
		{"secure", TargetInfo{PID: 1, IsEditable: true, Verified: true, IsSecureField: true}},
		{"noneditable", TargetInfo{PID: 1, IsEditable: false, Verified: true}},
	}
	for _, tc := range cases {
		if got := expectedTargetBlockReason(tc.target); got == "" {
			t.Fatalf("%s: expected block reason, got empty", tc.name)
		}
	}
}

// 02：剪贴板无损判定——仅纯文本（或空）可无损备份；富文本/图片/文件一律拒绝写入。
func TestD06PasteboardTypesLossless(t *testing.T) {
	plain := []string{"public.utf8-plain-text"}
	if !pasteboardTypesLossless(plain) {
		t.Fatal("plain text should be lossless")
	}
	if !pasteboardTypesLossless(nil) {
		t.Fatal("empty clipboard should be lossless (nothing to restore)")
	}
	// 单条纯文本的别名组合（utf8 + NSStringPboardType）表面可备份，内容一致性由 backupLossless 复核。
	if !pasteboardTypesLossless([]string{"public.utf8-plain-text", "NSStringPboardType"}) {
		t.Fatal("single plain-text aliases should be lossless-surface")
	}
	for _, types := range [][]string{
		{"public.utf8-plain-text", "public.rtf"},
		{"public.utf8-plain-text", "public.utf16-plain-text", "public.png"},
		{"public.html"},
		{"public.png"},
		{"public.file-url"},
		{"com.apple.NSFilePromiseItemMetaData"},
	} {
		if pasteboardTypesLossless(types) {
			t.Fatalf("complex types %v must be rejected", types)
		}
	}
}

// 02：隔离剪贴板（唯一命名私有 NSPasteboard，绝不触碰用户真实剪贴板）条件恢复。
func TestD06IsolatedPasteboardConditionalRestore(t *testing.T) {
	h, err := newIsolatedPasteboardHandle()
	if err != nil {
		t.Fatalf("isolated pasteboard: %v", err)
	}
	defer h.release()

	if _, _, ok := h.writeStringVerified("user-before", h.changeCount()); !ok {
		t.Fatal("seed write failed")
	}
	backup, had, backupCount, lossless := h.backupLossless()
	if !lossless || !had || backup != "user-before" {
		t.Fatalf("backup lossless=%v had=%v backup=%q types=%v count=%d backupCount=%d cur=%d", lossless, had, backup, h.types(), backupCount, backupCount, h.changeCount())
	}
	afterWrite, _, ok := h.writeStringVerified("probe-text", backupCount)
	if !ok {
		t.Fatal("probe write not verified")
	}
	// 并发用户复制（模拟外部来源无条件写入）：恢复必须拒绝覆盖。
	if _, ok := h.writeStringUnconditional("user-new-copy"); !ok {
		t.Fatal("concurrent write failed")
	}
	if h.conditionalRestore(afterWrite, backup, had) {
		t.Fatal("conditional restore overwrote concurrent user copy")
	}
	if got, _, _ := h.readString(); got != "user-new-copy" {
		t.Fatalf("user copy not preserved, got %q", got)
	}
	// 仍拥有版本时恢复。
	afterWrite2, _, ok := h.writeStringVerified("probe-2", h.changeCount())
	if !ok {
		t.Fatal("second probe write failed")
	}
	if !h.conditionalRestore(afterWrite2, backup, had) {
		t.Fatal("conditional restore should succeed when still owner")
	}
	if got, _, _ := h.readString(); got != "user-before" {
		t.Fatalf("restored content=%q, want user-before", got)
	}
}

// 02：备份完成后、写入前若用户已复制新内容，版本校验必须拒绝写入且绝不清空其内容。
func TestD06IsolatedPasteboardVersionChangeBetweenBackupAndWrite(t *testing.T) {
	h, err := newIsolatedPasteboardHandle()
	if err != nil {
		t.Fatal(err)
	}
	defer h.release()
	if _, _, ok := h.writeStringVerified("user-before", h.changeCount()); !ok {
		t.Fatal("seed failed")
	}
	_, _, backupCount, lossless := h.backupLossless()
	if !lossless {
		t.Fatal("seed backup not lossless")
	}
	// 模拟用户在备份与写入之间复制了新内容。
	if _, ok := h.writeStringUnconditional("user-race-copy"); !ok {
		t.Fatal("race write failed")
	}
	if _, _, ok := h.writeStringVerified("probe", backupCount); ok {
		t.Fatal("version-changed write must be rejected")
	}
	if got, _, _ := h.readString(); got != "user-race-copy" {
		t.Fatalf("rejected write clobbered user copy, got %q", got)
	}
}

// 02：多条不同纯文本（别名内容不一致）不可无损备份，拒绝且内容不变。
func TestD06IsolatedPasteboardMultiplePlainTypesRejected(t *testing.T) {
	h, err := newIsolatedPasteboardHandle()
	if err != nil {
		t.Fatal(err)
	}
	defer h.release()
	if ok := h.setRawEntry("public.utf8-plain-text", "text-a"); !ok {
		t.Fatal("seed utf8 failed")
	}
	if ok := h.setRawEntry("public.utf16-plain-text", "text-b-different"); !ok {
		t.Fatal("seed utf16 failed")
	}
	if _, _, _, lossless := h.backupLossless(); lossless {
		t.Fatal("divergent plain-text aliases must not be lossless-backupable")
	}
	if got, _, _ := h.readString(); got != "text-a" {
		t.Fatalf("content changed after rejection, got %q", got)
	}
}

// 02：复杂格式不可无损备份时拒绝（backupLossless=false），且不改动原内容。
func TestD06IsolatedPasteboardRejectsComplex(t *testing.T) {
	h, err := newIsolatedPasteboardHandle()
	if err != nil {
		t.Fatal(err)
	}
	defer h.release()
	if ok := h.setRawEntry("public.rtf", "{\\rtf1 rich}"); !ok {
		t.Fatal("seed rtf failed")
	}
	if _, _, _, lossless := h.backupLossless(); lossless {
		t.Fatal("rtf clipboard must not be lossless-backupable")
	}
}

// 01：可编辑判定必须有可写文本证据（AXValue/SelectedText 可设置或 AXEditable），
// 不得仅凭 AXWebArea/AXTextField 等角色字符串放行普通网页/只读元素。
func TestD06CaptureEditableRequiresWritableEvidence(t *testing.T) {
	insp := &darwinFocusInspector{}
	info, err := insp.CaptureTarget()
	if err != nil {
		if errors.Is(err, ErrPermissionDenied) || errors.Is(err, ErrTargetUnverified) {
			t.Skipf("no capturable AX target in test env: %v", err)
		}
		t.Fatalf("capture: %v", err)
	}
	writable, hasElement := insp.capturedElementWritable()
	if !hasElement || info.IsSecureField {
		t.Skipf("no retained writable-check element (role=%s secure=%v)", info.ElementRole, info.IsSecureField)
	}
	if info.IsEditable != writable {
		t.Fatalf("editable=%v but writable evidence=%v (role=%s subrole=%s)",
			info.IsEditable, writable, info.ElementRole, info.ElementSubrole)
	}
}

// 01：真实 VerifyTarget——伪造的不可信起始目标（密码转普通、仅 PID 匹配等）一律阻断。
func TestD06VerifyTargetRejectsUntrustedExpected(t *testing.T) {
	adapter := NewPlatformAdapter()
	insp, ok := adapter.Focus.(*darwinFocusInspector)
	if !ok {
		t.Fatal("focus inspector type")
	}
	// 密码框起始：即便当前焦点已变普通，也必须仅保留结果。
	secure := TargetInfo{PID: 999999, IsEditable: true, Verified: true, IsSecureField: true}
	res, _ := insp.VerifyTarget(secure)
	if res.Valid || !res.Blocked {
		t.Fatalf("secure-at-capture must block, got %+v", res)
	}
	// 未验证起始（捕获失败）同样阻断，禁止退化为按 PID 寻焦。
	unverified := TargetInfo{PID: 999999, IsEditable: true, Verified: false}
	res, _ = insp.VerifyTarget(unverified)
	if res.Valid || !res.Blocked {
		t.Fatalf("unverified must block, got %+v", res)
	}
	// 无起始保留元素（从未成功捕获同一元素）时，可信字段也不能证明同一元素。
	neverCaptured := &darwinFocusInspector{}
	res, _ = neverCaptured.VerifyTarget(TargetInfo{PID: 999999, IsEditable: true, Verified: true})
	if res.Valid || !res.Blocked {
		t.Fatalf("without retained element must block, got %+v", res)
	}
}

func TestD06HudPreviewIsNotRecording(t *testing.T) {
	v := presentHUD(HudViewState{SessionID: "hud-preview", State: "recording", DurationMs: 5000, PreviewText: "sample"})
	if v.kind != "preview" || v.title != "样式预览 · 未使用麦克风" || v.clock != "" || v.preview != "" || v.copyText != "" {
		t.Fatalf("misleading microphone preview: %+v", v)
	}
}

func TestD06VoiceCommandDraftIsNotAnError(t *testing.T) {
	v := presentHUD(HudViewState{State: "draft", DeliveryStatus: DeliveryStatusBlocked, PreviewText: "保留正文"})
	if v.kind != "draft" || v.title != "已取消输入，可复制正文" || v.copyText != "保留正文" || v.preview != v.copyText {
		t.Fatalf("unusable cancellation draft: %+v", v)
	}
}

func TestD06HudPresentation(t *testing.T) {
	full := strings.Repeat("你好。", 150)
	for _, tc := range []struct {
		state, result, title string
		copyable             bool
	}{
		{"preparing", "", "准备麦克风…", false}, {"recording", "", "正在听…", false},
		{"finalizing", "", "正在转成文字…", false}, {"rewriting", "", "正在润色…", false},
		{"delivering", "", "正在输入…", false}, {"cancelled", "", "已取消", false},
		{"completed", "blocked", "没有输入到目标应用。文字已保留。", true}, {"failed", "unknown", "请确认是否已输入", true},
		{"completed", "delivered", "已输入", false}, {"failed", "", "语音输入失败", false},
	} {
		v := presentHUD(HudViewState{State: tc.state, PreviewText: full, DeliveryStatus: DeliveryStatus(tc.result), DurationMs: 62400, TextMode: "fast"})
		if v.title != tc.title || (v.copyText != "") != tc.copyable || (tc.copyable && v.copyText != full) {
			t.Fatalf("bad presentation for %s/%s", tc.state, tc.result)
		}
		if tc.state == "recording" && v.clock != "01:02" {
			t.Fatal(v.clock)
		}
	}
}

// 08：真实非激活 NSPanel HUD——Show 可见、不抢前台焦点、Hide 终态清理。
func TestD06RealHudPanelShowHide(t *testing.T) {
	adapter := NewPlatformAdapter()
	hud, ok := adapter.HUD.(*darwinHudWindow)
	if !ok {
		t.Fatal("hud type")
	}
	defer hud.CloseForTest()
	frontBefore := hud.frontmostPID()
	hud.Show(HudViewState{
		Visible: true, SessionID: "d06-hud-test", State: "recording",
		TextMode: "fast", Level: 0.5, DurationMs: 1200,
		PreviewText: "d06 hud preview",
	})
	// 面板经主队列异步呈现时允许短暂等待。
	deadline := time.Now().Add(2 * time.Second)
	for hud.isPanelVisible() != true && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !hud.isPanelVisible() {
		t.Fatal("real NSPanel HUD not visible after Show")
	}
	if frontBefore != 0 && hud.frontmostPID() != frontBefore {
		t.Fatalf("frontmost changed during HUD show: before=%d after=%d",
			frontBefore, hud.frontmostPID())
	}
	hud.Hide()
	deadline = time.Now().Add(2 * time.Second)
	for hud.isPanelVisible() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if hud.isPanelVisible() {
		t.Fatal("HUD still visible after Hide (terminal cleanup)")
	}
}

func TestD06MultipleItemsSameType(t *testing.T) {
	h, err := newIsolatedPasteboardHandle()
	if err != nil {
		t.Fatal(err)
	}
	defer h.release()
	if !h.seedTwoItems() {
		t.Fatal("expected two plain text items")
	}
	version := h.changeCount()
	if _, _, _, ok := h.backupLossless(); ok || h.changeCount() != version {
		t.Fatal("two separate items cannot be restored as a single string")
	}
}

func TestD06ClosedBindingRejectsLateCapture(t *testing.T) {
	base := &darwinFocusInspector{}
	focus, _, release := base.NewSessionBinding()
	release()
	if _, err := focus.CaptureTarget(); err != ErrTargetUnverified {
		t.Fatalf("late capture on a closed binding: %v", err)
	}
	if bound, _ := focus.(*darwinFocusInspector).capturedElementWritable(); bound {
		t.Fatal("closed binding retained a new element")
	}
}

func TestD06HUDSuccessDoesNotDismissNextRecording(t *testing.T) {
	h := &darwinHudWindow{}
	defer h.CloseForTest()
	h.ShowSuccess("first")
	if !h.isPanelVisible() {
		t.Fatal("missing confirmation")
	}
	deadline := time.Now().Add(2 * time.Second)
	for h.isPanelVisible() && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if h.isPanelVisible() {
		t.Fatal("confirmation remained visible")
	}
	h.ShowSuccess("second")
	h.Show(HudViewState{Visible: true, State: "recording", SessionID: "next"})
	time.Sleep(1200 * time.Millisecond)
	if !h.isPanelVisible() {
		t.Fatal("old timer dismissed new recording")
	}
}

func TestD06HUDExplainsBlockedInput(t *testing.T) {
	for _, tc := range []struct{ reason, title, text string }{
		{"开始捕获目标失败，已保留结果供手动复制", "未找到输入框", "你好你好。"},
		{"目标应用已切换", "输入位置已改变", "你好。"},
		{"未识别到有效语音内容", "没有听清", ""},
	} {
		v := presentHUD(HudViewState{State: "completed", DeliveryStatus: DeliveryStatusBlocked, ErrorMessage: tc.reason, PreviewText: tc.text})
		if v.title != tc.title || v.copyText != tc.text {
			t.Fatal(tc.title)
		}
	}
}
