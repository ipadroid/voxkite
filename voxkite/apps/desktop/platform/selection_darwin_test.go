//go:build darwin && cgo

package platform

import (
	"os"
	"testing"
)

// D12 回修隔离测试：仅验证纯映射逻辑，不读取真实选区、不触碰真实剪贴板、不发键。
func TestSelectionSnapshotMappingIsolated(t *testing.T) {
	reader := NewSelectionReader()
	if reader.ownPID != os.Getpid() {
		t.Fatalf("ownPID=%d want %d", reader.ownPID, os.Getpid())
	}

	okSnap := selectionSnapshot{
		status: selectionStatusOK, pid: 4242, bundleID: "com.apple.TextEdit", appName: "TextEdit",
		windowTitle: "doc", role: "AXTextArea", text: "选中文本",
	}
	if err := selectionErrorForStatus(okSnap.status, okSnap.pid, reader.ownPID); err != nil {
		t.Fatalf("ok status must map to nil error, got %v", err)
	}
	target := okSnap.target()
	if !target.Verified || target.PID != 4242 || target.BundleID != "com.apple.TextEdit" || target.IsSecureField {
		t.Fatalf("ok target mismatch: %+v", target)
	}
	if okSnap.text != "选中文本" {
		t.Fatalf("text mismatch: %q", okSnap.text)
	}

	cases := []struct {
		name string
		snap selectionSnapshot
		want error
	}{
		{"own window", selectionSnapshot{status: selectionStatusOK, pid: reader.ownPID}, ErrSelectionOwnWindow},
		{"secure", selectionSnapshot{status: selectionStatusSecure, pid: 1, isSecure: true}, ErrSelectionSecureField},
		{"empty", selectionSnapshot{status: selectionStatusEmpty, pid: 1}, ErrSelectionEmpty},
		{"too long", selectionSnapshot{status: selectionStatusTooLong, pid: 1}, ErrSelectionTooLong},
		{"changed", selectionSnapshot{status: selectionStatusChanged, pid: 1}, ErrSelectionChanged},
		{"untrusted", selectionSnapshot{status: selectionStatusUnverified, pid: 1}, ErrSelectionUnverified},
		{"window mismatch", selectionSnapshot{status: selectionStatusWindowMismatch, pid: 1}, ErrSelectionUnverified},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectionErrorForStatus(tc.snap.status, tc.snap.pid, reader.ownPID); got != tc.want {
				t.Fatalf("status=%d pid=%d got err=%v want %v", tc.snap.status, tc.snap.pid, got, tc.want)
			}
			if tg := tc.snap.target(); tg.Verified && tc.want != ErrSelectionOwnWindow {
				// 非 OK 状态的目标不得宣称已验证（own window 状态本身由 pid 判定）。
				if tc.snap.status != selectionStatusOK {
					t.Fatalf("non-ok snapshot target verified=true: %+v", tg)
				}
			}
		})
	}

	secureTarget := selectionSnapshot{status: selectionStatusSecure, pid: 9, bundleID: "com.bank.app", isSecure: true}.target()
	if !secureTarget.IsSecureField || secureTarget.Verified {
		t.Fatalf("secure target must be marked secure+unverified: %+v", secureTarget)
	}
}

// D12 第二轮 4：角色/受保护属性三态判定——密码或受保护内容必须拒绝，
// 不可验证角色必须拒绝（不得误放行），普通可读文本角色放行。
func TestSelectionSecurityVerdictMapping(t *testing.T) {
	cases := []struct {
		name    string
		verdict int
		snap    selectionSnapshot
		wantErr error
	}{
		{
			name: "secure role", verdict: selectionSecuritySecure,
			snap:    selectionSnapshot{status: selectionStatusSecure, pid: 7, role: "AXSecureTextField", secureVerdict: selectionSecuritySecure},
			wantErr: ErrSelectionSecureField,
		},
		{
			name: "protected content", verdict: selectionSecuritySecure,
			snap:    selectionSnapshot{status: selectionStatusSecure, pid: 7, role: "AXTextArea", secureVerdict: selectionSecuritySecure},
			wantErr: ErrSelectionSecureField,
		},
		{
			name: "unverifiable role read failure", verdict: selectionSecurityUnverifiable,
			snap:    selectionSnapshot{status: selectionStatusUnverified, pid: 7, secureVerdict: selectionSecurityUnverifiable},
			wantErr: ErrSelectionUnverified,
		},
		{
			name: "safe ordinary text", verdict: selectionSecuritySafe,
			snap:    selectionSnapshot{status: selectionStatusOK, pid: 7, role: "AXTextArea", secureVerdict: selectionSecuritySafe, text: "普通文本"},
			wantErr: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := selectionVerdictError(tc.verdict); got != tc.wantErr {
				t.Fatalf("verdict=%d got err=%v want %v", tc.verdict, got, tc.wantErr)
			}
			target := tc.snap.target()
			if tc.wantErr == ErrSelectionSecureField && (!target.IsSecureField || target.Verified) {
				t.Fatalf("secure verdict target must be secure+unverified: %+v", target)
			}
			if tc.wantErr == ErrSelectionUnverified && target.Verified {
				t.Fatalf("unverifiable verdict target must not be verified: %+v", target)
			}
			if tc.wantErr == nil && !target.Verified {
				t.Fatalf("safe verdict with OK status must be verified: %+v", target)
			}
		})
	}

	// 即使状态误标 OK，不可验证/密码判定也必须覆盖（target 不得宣称 verified）。
	blocked := selectionSnapshot{status: selectionStatusOK, pid: 7, secureVerdict: selectionSecurityUnverifiable}.target()
	if blocked.Verified {
		t.Fatalf("unverifiable verdict must override OK status in target: %+v", blocked)
	}
	secureBlocked := selectionSnapshot{status: selectionStatusOK, pid: 7, secureVerdict: selectionSecuritySecure}.target()
	if secureBlocked.Verified || !secureBlocked.IsSecureField {
		t.Fatalf("secure verdict must override OK status in target: %+v", secureBlocked)
	}

	// AX 错误码区分：可选属性不支持/无值与真正错误不同（C 侧据此分流，Go 侧常量须与系统头文件一致）。
	if axErrorAttributeUnsupported != -25205 {
		t.Fatalf("axErrorAttributeUnsupported=%d want -25205", axErrorAttributeUnsupported)
	}
	if axErrorNoValue != -25212 {
		t.Fatalf("axErrorNoValue=%d want -25212", axErrorNoValue)
	}
}
