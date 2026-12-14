//go:build darwin && cgo

package platform

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework ApplicationServices -framework Foundation

#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

// 状态码须与下方 Go 常量 selectionStatus* 一一对应：
// 0=OK 1=UNVERIFIED 2=SECURE 3=EMPTY 4=TOO_LONG 5=CHANGED 6=WINDOW_MISMATCH
typedef struct {
	int status;
	int pid;
	char *bundleID;
	char *appName;
	char *windowTitle;
	char *role;
	char *subrole;
	int isSecure;
	int isEditable;
	int secureVerdict; // -1=不可验证 0=安全 1=密码/受保护（与 Go selectionSecurity* 对应）
	char *text;
} VoxkiteSelSnapshot;

static char *voxkite_sel_copy_cstr(NSString *s) {
	if (!s) return NULL;
	const char *utf8 = [s UTF8String];
	if (!utf8) return NULL;
	return strdup(utf8);
}

static char *voxkite_sel_copy_cfstring(CFTypeRef ref) {
	if (!ref || CFGetTypeID(ref) != CFStringGetTypeID()) return NULL;
	NSString *ns = (__bridge NSString *)ref;
	return voxkite_sel_copy_cstr(ns);
}

static void voxkite_sel_free_snapshot(VoxkiteSelSnapshot *snap) {
	if (!snap) return;
	if (snap->bundleID) free(snap->bundleID);
	if (snap->appName) free(snap->appName);
	if (snap->windowTitle) free(snap->windowTitle);
	if (snap->role) free(snap->role);
	if (snap->subrole) free(snap->subrole);
	if (snap->text) free(snap->text);
	memset(snap, 0, sizeof(VoxkiteSelSnapshot));
}

// 可选属性“不支持/无值”类错误视为属性不存在（与真正的 AX 错误区分）。
static int voxkite_sel_attr_absent_ok(AXError err) {
	return err == kAXErrorAttributeUnsupported || err == kAXErrorNoValue || err == kAXErrorParameterizedAttributeUnsupported;
}

// 三态密码/受保护判定：1=密码或受保护内容，-1=不可验证（角色读取失败/真正 AX 错误），0=安全。
// 角色为必需属性：读取失败或非字符串一律不可验证（不得误放行）；子角色与 AXProtectedContent
// 为可选属性，仅“不支持/无值”视为不存在，其余 AX 错误同样不可验证。调用方 free role/subrole 副本。
static int voxkite_sel_element_secure(AXUIElementRef el, char **roleOut, char **subroleOut) {
	*roleOut = NULL;
	*subroleOut = NULL;
	CFTypeRef roleRef = NULL;
	AXError roleErr = AXUIElementCopyAttributeValue(el, kAXRoleAttribute, &roleRef);
	if (roleErr != kAXErrorSuccess || !roleRef || CFGetTypeID(roleRef) != CFStringGetTypeID()) {
		if (roleRef) CFRelease(roleRef);
		return -1;
	}
	*roleOut = voxkite_sel_copy_cfstring(roleRef);
	CFRelease(roleRef);
	if (!*roleOut) return -1;
	if (strcmp(*roleOut, "AXSecureTextField") == 0) return 1;

	CFTypeRef subroleRef = NULL;
	AXError subroleErr = AXUIElementCopyAttributeValue(el, kAXSubroleAttribute, &subroleRef);
	if (subroleErr == kAXErrorSuccess && subroleRef) {
		*subroleOut = voxkite_sel_copy_cfstring(subroleRef);
		CFRelease(subroleRef);
		if (!*subroleOut) return -1;
		if (strcmp(*subroleOut, "AXSecureTextField") == 0) return 1;
	} else {
		if (subroleRef) CFRelease(subroleRef);
		if (!voxkite_sel_attr_absent_ok(subroleErr)) return -1;
	}

	CFTypeRef protRef = NULL;
	AXError protErr = AXUIElementCopyAttributeValue(el, CFSTR("AXProtectedContent"), &protRef);
	if (protErr == kAXErrorSuccess && protRef) {
		if (CFGetTypeID(protRef) != CFBooleanGetTypeID()) {
			CFRelease(protRef);
			return -1;
		}
		int protected = CFBooleanGetValue((CFBooleanRef)protRef) ? 1 : 0;
		CFRelease(protRef);
		if (protected) return 1;
	} else {
		if (protRef) CFRelease(protRef);
		if (!voxkite_sel_attr_absent_ok(protErr)) return -1;
	}
	return 0;
}

// 读取元素 AXSelectedText：成功返回 retain 的 NSString（调用方 CFRelease），失败返回 nil 并写 errOut。
static NSString *voxkite_sel_copy_selected_text(AXUIElementRef el, AXError *errOut) {
	CFTypeRef val = NULL;
	AXError err = AXUIElementCopyAttributeValue(el, kAXSelectedTextAttribute, &val);
	if (errOut) *errOut = err;
	if (err != kAXErrorSuccess || !val) {
		if (val) CFRelease(val);
		return nil;
	}
	if (CFGetTypeID(val) != CFStringGetTypeID()) {
		CFRelease(val);
		if (errOut) *errOut = kAXErrorAttributeUnsupported;
		return nil;
	}
	NSString *ns = (__bridge NSString *)val;
	CFRetain((__bridge CFTypeRef)ns);
	CFRelease(val);
	return ns;
}

static int voxkite_sel_element_editable_evidence(AXUIElementRef el) {
	Boolean settable = false;
	if (AXUIElementIsAttributeSettable(el, kAXValueAttribute, &settable) == kAXErrorSuccess && settable) return 1;
	if (AXUIElementIsAttributeSettable(el, kAXSelectedTextAttribute, &settable) == kAXErrorSuccess && settable) return 1;
	CFTypeRef editableRef = NULL;
	if (AXUIElementCopyAttributeValue(el, CFSTR("AXEditable"), &editableRef) == kAXErrorSuccess && editableRef) {
		int out = (CFGetTypeID(editableRef) == CFBooleanGetTypeID() && CFBooleanGetValue((CFBooleanRef)editableRef)) ? 1 : 0;
		CFRelease(editableRef);
		return out;
	}
	return 0;
}

// 一次可信划词读取：前台应用（非自身）→ 焦点窗口/焦点元素 → 同窗口归属 →
// 密码拦截 → AXSelectedText 首读 → 同窗同元素复核后二次读取比对。
// 全程不发键、不读写剪贴板。
static void voxkite_sel_read_snapshot(VoxkiteSelSnapshot *snap, int ownPid, int maxBytes) {
	if (!snap) return;
	memset(snap, 0, sizeof(VoxkiteSelSnapshot));
	snap->status = 1;
	@autoreleasepool {
		if (!AXIsProcessTrusted()) return;
		NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
		if (!front) return;
		snap->pid = (int)[front processIdentifier];
		snap->bundleID = voxkite_sel_copy_cstr([front bundleIdentifier]);
		snap->appName = voxkite_sel_copy_cstr([front localizedName]);
		if (snap->pid <= 0) return;
		if (snap->pid == ownPid) {
			// 自身窗口：选区归属不可信（页面按钮点击后主窗口在前），由 Go 侧映射为 OWN_WINDOW。
			snap->status = 0;
			return;
		}

		AXUIElementRef appEl = AXUIElementCreateApplication((pid_t)snap->pid);
		if (!appEl) return;

		CFTypeRef winRef = NULL;
		if (AXUIElementCopyAttributeValue(appEl, kAXFocusedWindowAttribute, &winRef) == kAXErrorSuccess && winRef) {
			CFTypeRef titleRef = NULL;
			if (AXUIElementCopyAttributeValue((AXUIElementRef)winRef, kAXTitleAttribute, &titleRef) == kAXErrorSuccess && titleRef) {
				snap->windowTitle = voxkite_sel_copy_cfstring(titleRef);
				CFRelease(titleRef);
			}
		}

		CFTypeRef focusedRef = NULL;
		AXError err = AXUIElementCopyAttributeValue(appEl, kAXFocusedUIElementAttribute, &focusedRef);
		if (err != kAXErrorSuccess || !focusedRef) {
			AXUIElementSetAttributeValue(appEl, CFSTR("AXManualAccessibility"), kCFBooleanTrue);
			AXUIElementSetAttributeValue(appEl, CFSTR("AXEnhancedUserInterface"), kCFBooleanTrue);
			err = AXUIElementCopyAttributeValue(appEl, kAXFocusedUIElementAttribute, &focusedRef);
		}
		if (err != kAXErrorSuccess || !focusedRef) {
			if (focusedRef) CFRelease(focusedRef);
			if (winRef) CFRelease(winRef);
			CFRelease(appEl);
			return;
		}
		AXUIElementRef el = (AXUIElementRef)focusedRef;

		char *role = NULL;
		char *subrole = NULL;
		int verdict = voxkite_sel_element_secure(el, &role, &subrole);
		snap->role = role;
		snap->subrole = subrole;
		snap->secureVerdict = verdict;
		if (verdict > 0) {
			snap->isSecure = 1;
			snap->status = 2;
			CFRelease(focusedRef);
			if (winRef) CFRelease(winRef);
			CFRelease(appEl);
			return;
		}
		if (verdict < 0) {
			// 角色不可验证：绝不读文本、绝不放行。
			snap->status = 1;
			CFRelease(focusedRef);
			if (winRef) CFRelease(winRef);
			CFRelease(appEl);
			return;
		}

		// 同窗口归属：元素必须隶属于前台应用当前焦点窗口。
		if (!winRef) {
			snap->status = 6;
			CFRelease(focusedRef);
			CFRelease(appEl);
			return;
		}
		CFTypeRef elWin = NULL;
		if (AXUIElementCopyAttributeValue(el, kAXWindowAttribute, &elWin) != kAXErrorSuccess || !elWin || !CFEqual(elWin, winRef)) {
			if (elWin) CFRelease(elWin);
			snap->status = 6;
			CFRelease(focusedRef);
			CFRelease(winRef);
			CFRelease(appEl);
			return;
		}
		CFRelease(elWin);

		snap->isEditable = voxkite_sel_element_editable_evidence(el);

		AXError readErr = kAXErrorSuccess;
		NSString *text1 = voxkite_sel_copy_selected_text(el, &readErr);
		if (!text1) {
			snap->status = 1;
			CFRelease(focusedRef);
			CFRelease(winRef);
			CFRelease(appEl);
			return;
		}
		NSUInteger byteLen = [text1 lengthOfBytesUsingEncoding:NSUTF8StringEncoding];
		if (maxBytes > 0 && byteLen > (NSUInteger)maxBytes) {
			snap->status = 4;
			CFRelease((__bridge CFTypeRef)text1);
			CFRelease(focusedRef);
			CFRelease(winRef);
			CFRelease(appEl);
			return;
		}
		if ([text1 length] == 0) {
			snap->status = 3;
			CFRelease((__bridge CFTypeRef)text1);
			CFRelease(focusedRef);
			CFRelease(winRef);
			CFRelease(appEl);
			return;
		}

		// 前后复核：信任仍在、前台仍同一应用、焦点仍同一元素与窗口、仍非密码、二次文本一致。
		int changed = 0;
		NSString *text2 = nil;
		if (!AXIsProcessTrusted()) changed = 1;
		NSRunningApplication *front2 = [[NSWorkspace sharedWorkspace] frontmostApplication];
		if (!changed && (!front2 || (int)[front2 processIdentifier] != snap->pid)) changed = 1;
		CFTypeRef win2 = NULL;
		if (!changed) {
			if (AXUIElementCopyAttributeValue(appEl, kAXFocusedWindowAttribute, &win2) != kAXErrorSuccess || !win2 || !CFEqual(win2, winRef)) changed = 1;
		}
		CFTypeRef foc2 = NULL;
		if (!changed) {
			if (AXUIElementCopyAttributeValue(appEl, kAXFocusedUIElementAttribute, &foc2) != kAXErrorSuccess || !foc2 || !CFEqual(foc2, (CFTypeRef)el)) changed = 1;
		}
		if (!changed) {
			char *role2 = NULL;
			char *subrole2 = NULL;
			int verdict2 = voxkite_sel_element_secure(el, &role2, &subrole2);
			if (role2) free(role2);
			if (subrole2) free(subrole2);
			if (verdict2 > 0) {
				snap->secureVerdict = 1;
				snap->isSecure = 1;
				snap->status = 2;
				changed = 2;
			} else if (verdict2 < 0) {
				snap->secureVerdict = -1;
				changed = 3;
			}
		}
		if (!changed) {
			AXError readErr2 = kAXErrorSuccess;
			text2 = voxkite_sel_copy_selected_text(el, &readErr2);
			if (!text2 || ![text2 isEqualToString:text1]) changed = 1;
		}
		if (win2) CFRelease(win2);
		if (foc2) CFRelease(foc2);
		if (changed == 2) {
			if (text2) CFRelease((__bridge CFTypeRef)text2);
			CFRelease((__bridge CFTypeRef)text1);
			CFRelease(focusedRef);
			CFRelease(winRef);
			CFRelease(appEl);
			return;
		}
		if (changed == 3) {
			// 复验时角色不可验证：与首读同样拒绝（状态不再是已读文本的变化，而是不可验证）。
			if (text2) CFRelease((__bridge CFTypeRef)text2);
			CFRelease((__bridge CFTypeRef)text1);
			snap->status = 1;
			CFRelease(focusedRef);
			CFRelease(winRef);
			CFRelease(appEl);
			return;
		}
		if (changed) {
			if (text2) CFRelease((__bridge CFTypeRef)text2);
			CFRelease((__bridge CFTypeRef)text1);
			snap->status = 5;
			CFRelease(focusedRef);
			CFRelease(winRef);
			CFRelease(appEl);
			return;
		}
		snap->text = voxkite_sel_copy_cstr(text1);
		snap->status = 0;
		CFRelease((__bridge CFTypeRef)text2);
		CFRelease((__bridge CFTypeRef)text1);
		CFRelease(focusedRef);
		CFRelease(winRef);
		CFRelease(appEl);
	}
}
*/
import "C"

import (
	"errors"
	"os"
	"time"
)

// 选区读取状态码（与 C 侧 voxkite_sel_read_snapshot 一一对应）。
const (
	selectionStatusOK = iota
	selectionStatusUnverified
	selectionStatusSecure
	selectionStatusEmpty
	selectionStatusTooLong
	selectionStatusChanged
	selectionStatusWindowMismatch
)

// 划词选区读取的平台错误（服务层据此映射为明确的用户错误码）。
var (
	ErrSelectionSecureField = errors.New("检测到密码框或受保护输入字段，已禁止划词朗读")
	ErrSelectionEmpty       = errors.New("未检测到选中的文本，请先选中文字后再试")
	ErrSelectionTooLong     = errors.New("选中文本过长，请分段选取后朗读")
	ErrSelectionUnverified  = errors.New("无法可信验证当前选区（未授予辅助功能权限、目标不可验证或元素不属于焦点窗口），已拒绝朗读")
	ErrSelectionChanged     = errors.New("选区目标在读取期间发生变化，已拒绝朗读，请重新选中后重试")
	ErrSelectionOwnWindow   = errors.New("当前前台窗口是 Voxkite 自身，请先在其他应用中选中文本，再通过托盘菜单朗读")
)

// 角色/受保护属性三态判定（与 C 侧 voxkite_sel_element_secure 对应）。
const (
	selectionSecurityUnverifiable = -1
	selectionSecuritySafe         = 0
	selectionSecuritySecure       = 1
)

// AX 可选属性“不存在”类错误码（与 ApplicationServices 头文件一致）：
// 仅这三类可视为可选属性缺失，其余 AX 错误一律不可验证。
const (
	axErrorAttributeUnsupported              = -25205
	axErrorNoValue                           = -25212
	axErrorParameterizedAttributeUnsupported = -25213
)

// selectionVerdictError 将三态判定映射为平台错误（安全判定优先于状态码结果）。
func selectionVerdictError(verdict int) error {
	switch verdict {
	case selectionSecuritySecure:
		return ErrSelectionSecureField
	case selectionSecurityUnverifiable:
		return ErrSelectionUnverified
	default:
		return nil
	}
}

// selectionSnapshot 是 C 快照的 Go 镜像（纯映射逻辑可隔离测试，不触真实选区）。
type selectionSnapshot struct {
	status        int
	pid           int
	bundleID      string
	appName       string
	windowTitle   string
	role          string
	subrole       string
	isSecure      bool
	isEditable    bool
	secureVerdict int
	text          string
}

func (s selectionSnapshot) target() TargetInfo {
	return TargetInfo{
		PID:            s.pid,
		BundleID:       s.bundleID,
		AppName:        s.appName,
		WindowTitle:    s.windowTitle,
		ElementRole:    s.role,
		ElementSubrole: s.subrole,
		IsEditable:     s.isEditable,
		IsSecureField:  s.isSecure || s.secureVerdict == selectionSecuritySecure,
		Verified:       s.status == selectionStatusOK && s.secureVerdict == selectionSecuritySafe,
		CapturedAt:     time.Now(),
	}
}

// selectionErrorForStatus 将状态码与 PID 归属映射为平台错误；自身窗口优先判定。
func selectionErrorForStatus(status, pid, ownPID int) error {
	if pid > 0 && ownPID > 0 && pid == ownPID {
		return ErrSelectionOwnWindow
	}
	switch status {
	case selectionStatusOK:
		if pid <= 0 {
			return ErrSelectionUnverified
		}
		return nil
	case selectionStatusSecure:
		return ErrSelectionSecureField
	case selectionStatusEmpty:
		return ErrSelectionEmpty
	case selectionStatusTooLong:
		return ErrSelectionTooLong
	case selectionStatusChanged:
		return ErrSelectionChanged
	default:
		return ErrSelectionUnverified
	}
}

// SelectionReader 读取前台应用的可信 AX 选区（AXSelectedText，前后复核）。
// 不发送复制快捷键、不读写用户剪贴板；不可靠时以明确错误拒绝。
type SelectionReader struct {
	ownPID int
}

// NewSelectionReader 构造选区读取器（自身 PID 用于拒绝主窗口选区）。
func NewSelectionReader() *SelectionReader {
	return &SelectionReader{ownPID: os.Getpid()}
}

// ReadSelectedText 在当前前台应用中可信读取选区文本；maxBytes 为字节上限（<=0 时按 20KiB 安全上限）。
func (r *SelectionReader) ReadSelectedText(maxBytes int) (string, TargetInfo, error) {
	ownPID := os.Getpid()
	if r != nil && r.ownPID > 0 {
		ownPID = r.ownPID
	}
	if maxBytes <= 0 {
		maxBytes = 20 * 1024 // 与 services.DefaultMaxTTSTextBytes 对齐的平台侧兜底上限。
	}
	var snap C.VoxkiteSelSnapshot
	C.voxkite_sel_read_snapshot(&snap, C.int(ownPID), C.int(maxBytes))
	defer C.voxkite_sel_free_snapshot(&snap)

	gs := selectionSnapshot{
		status:        int(snap.status),
		pid:           int(snap.pid),
		bundleID:      C.GoString(snap.bundleID),
		appName:       C.GoString(snap.appName),
		windowTitle:   C.GoString(snap.windowTitle),
		role:          C.GoString(snap.role),
		subrole:       C.GoString(snap.subrole),
		isSecure:      snap.isSecure != 0,
		isEditable:    snap.isEditable != 0,
		secureVerdict: int(snap.secureVerdict),
		text:          C.GoString(snap.text),
	}
	target := gs.target()
	if err := selectionErrorForStatus(gs.status, gs.pid, ownPID); err != nil {
		return "", target, err
	}
	// 安全判定兜底：即便状态码与判定不一致，密码/不可验证角色也绝不放行文本。
	if err := selectionVerdictError(gs.secureVerdict); err != nil {
		return "", target, err
	}
	return gs.text, target, nil
}
