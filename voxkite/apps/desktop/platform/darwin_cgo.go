//go:build darwin && cgo

package platform

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework WebKit -framework ApplicationServices -framework CoreGraphics -framework Foundation

#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import <CoreGraphics/CoreGraphics.h>
#import <dispatch/dispatch.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

static int vkFrontPID(void) { @autoreleasepool { return NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier; } }
int vkLocalEditor(const char *, const char *, const char *);
extern void voxkiteGoEventTapCallback(uintptr_t handle, int kind, int keyCode, uint64_t flags);

static CGEventRef voxkiteCGEventTapBridge(CGEventTapProxy proxy, CGEventType type, CGEventRef event, void *userInfo) {
	if (type == kCGEventTapDisabledByTimeout || type == kCGEventTapDisabledByUserInput) {
		// 通知 Go 侧探针，触发自动重启用或重建，避免休眠/负载超时后热键永久僵死
		voxkiteGoEventTapCallback((uintptr_t)userInfo, 4, (int)type, 0);
		return event;
	}
	int kind = 0;
	if (type == kCGEventKeyDown) {
		if (CGEventGetIntegerValueField(event, kCGKeyboardEventAutorepeat) != 0) {
			return event;
		}
		kind = 1;
	} else if (type == kCGEventKeyUp) {
		kind = 2;
	} else if (type == kCGEventFlagsChanged) {
		kind = 3;
	} else {
		return event;
	}
	int keyCode = (int)CGEventGetIntegerValueField(event, kCGKeyboardEventKeycode);
	uint64_t flags = (uint64_t)CGEventGetFlags(event);
	voxkiteGoEventTapCallback((uintptr_t)userInfo, kind, keyCode, flags);
	return event;
}

typedef struct {
	CFMachPortRef tap;
	CFRunLoopSourceRef source;
	CFRunLoopRef runLoop;
} VoxkiteTapHandle;

static int voxkite_create_event_tap(uintptr_t handleID, VoxkiteTapHandle *out) {
	if (!out) return 0;
	memset(out, 0, sizeof(VoxkiteTapHandle));
	CGEventMask mask = CGEventMaskBit(kCGEventKeyDown) |
	                   CGEventMaskBit(kCGEventKeyUp) |
	                   CGEventMaskBit(kCGEventFlagsChanged);
	CFMachPortRef tap = CGEventTapCreate(
		kCGHIDEventTap,
		kCGHeadInsertEventTap,
		kCGEventTapOptionListenOnly,
		mask,
		voxkiteCGEventTapBridge,
		(void *)handleID
	);
	if (!tap) {
		return 0;
	}
	CFRunLoopSourceRef src = CFMachPortCreateRunLoopSource(kCFAllocatorDefault, tap, 0);
	if (!src) {
		CFRelease(tap);
		return 0;
	}
	CFRunLoopRef rl = CFRunLoopGetCurrent();
	CFRunLoopAddSource(rl, src, kCFRunLoopCommonModes);
	CGEventTapEnable(tap, true);
	out->tap = tap;
	out->source = src;
	out->runLoop = rl;
	CFRetain(rl);
	return 1;
}

static void voxkite_run_event_loop(void) {
	CFRunLoopRun();
}

static int voxkite_is_event_tap_enabled(VoxkiteTapHandle *h) {
	if (!h || !h->tap) return 0;
	return CGEventTapIsEnabled(h->tap) ? 1 : 0;
}

static int voxkite_reenable_event_tap(VoxkiteTapHandle *h) {
	if (!h || !h->tap) return 0;
	CGEventTapEnable(h->tap, true);
	return CGEventTapIsEnabled(h->tap) ? 1 : 0;
}

static void voxkite_probe_permissions(int *outAX, int *outListen) {
	if (outAX) {
		*outAX = AXIsProcessTrusted() ? 1 : 0;
	}
	if (outListen) {
		if (@available(macOS 10.15, *)) {
			*outListen = CGPreflightListenEventAccess() ? 1 : 0;
		} else {
			*outListen = (*outAX);
		}
	}
}

static void voxkite_stop_event_tap(VoxkiteTapHandle *h) {
	if (!h) return;
	if (h->tap) {
		CGEventTapEnable(h->tap, false);
		CFMachPortInvalidate(h->tap);
	}
	if (h->runLoop && h->source) {
		CFRunLoopRemoveSource(h->runLoop, h->source, kCFRunLoopCommonModes);
	}
	if (h->runLoop) {
		CFRunLoopStop(h->runLoop);
		CFRelease(h->runLoop);
		h->runLoop = NULL;
	}
	if (h->source) {
		CFRelease(h->source);
		h->source = NULL;
	}
	if (h->tap) {
		CFRelease(h->tap);
		h->tap = NULL;
	}
}

typedef struct {
	int pid;
	char *bundleID;
	char *appName;
	char *windowTitle;
	char *role;
	char *subrole;
	int axTrusted;
	int hasFocusedElement;
	int isEditable;
	int isSecure;
	int axError;
	void *focusedEl; // 已 retain 的 AXUIElementRef（调用方负责 release，转移所有权后置 nil）
	void *windowEl;  // 已 retain 的 AX 窗口元素（同上）
} VoxkiteFocusSnapshot;

static char *voxkite_copy_cstr(NSString *s) {
	if (!s) return NULL;
	const char *utf8 = [s UTF8String];
	if (!utf8) return NULL;
	return strdup(utf8);
}

static char *voxkite_copy_cfstring(CFTypeRef ref) {
	if (!ref || CFGetTypeID(ref) != CFStringGetTypeID()) {
		return NULL;
	}
	NSString *ns = (__bridge NSString *)ref;
	return voxkite_copy_cstr(ns);
}

static void voxkite_free_focus_snapshot(VoxkiteFocusSnapshot *snap) {
	if (!snap) return;
	if (snap->bundleID) free(snap->bundleID);
	if (snap->appName) free(snap->appName);
	if (snap->windowTitle) free(snap->windowTitle);
	if (snap->role) free(snap->role);
	if (snap->subrole) free(snap->subrole);
	if (snap->focusedEl) CFRelease((CFTypeRef)snap->focusedEl);
	if (snap->windowEl) CFRelease((CFTypeRef)snap->windowEl);
	memset(snap, 0, sizeof(VoxkiteFocusSnapshot));
}

static void voxkite_release_ref(void *ref) {
	if (ref) CFRelease((CFTypeRef)ref);
}

static int voxkite_refs_equal(void *a, void *b) {
	if (!a || !b) return 0;
	return CFEqual((CFTypeRef)a, (CFTypeRef)b) ? 1 : 0;
}

// 可写文本证据：AXValue 或 AXSelectedText 可设置，或 AXEditable 为真。
// 不得仅凭角色字符串（AXWebArea/AXTextField 等）放行，普通网页/只读元素返回 0。
static int voxkite_element_writable_text(void *elementRef) {
	if (!elementRef) return 0;
	AXUIElementRef el = (AXUIElementRef)elementRef;
	Boolean settable = false;
	if (AXUIElementIsAttributeSettable(el, kAXValueAttribute, &settable) == kAXErrorSuccess && settable) {
		return 1;
	}
	if (AXUIElementIsAttributeSettable(el, kAXSelectedTextAttribute, &settable) == kAXErrorSuccess && settable) {
		return 1;
	}
	CFTypeRef editableRef = NULL;
	if (AXUIElementCopyAttributeValue(el, CFSTR("AXEditable"), &editableRef) == kAXErrorSuccess && editableRef) {
		int out = (CFGetTypeID(editableRef) == CFBooleanGetTypeID() && CFBooleanGetValue((CFBooleanRef)editableRef)) ? 1 : 0;
		CFRelease(editableRef);
		return out;
	}
	return 0;
}

static int voxkite_range_element_secure(AXUIElementRef el);

// A lazy Chromium accessibility tree can expose a container instead of the editor.
static int vkFocusPending(AXUIElementRef element) {
    if (!element) return 1;
    CFTypeRef role = NULL;
    AXUIElementCopyAttributeValue(element, kAXRoleAttribute, &role);
    if (!role) return 1;
    BOOL pending = CFEqual(role, kAXWindowRole) || CFEqual(role, kAXApplicationRole) ||
        ((CFEqual(role, CFSTR("AXWebArea")) || CFEqual(role, kAXGroupRole)) &&
         !voxkite_element_writable_text((void *)element));
    CFRelease(role);
    return pending;
}

static void voxkite_capture_focus(VoxkiteFocusSnapshot *snap) {
	if (!snap) return;
	memset(snap, 0, sizeof(VoxkiteFocusSnapshot));
	@autoreleasepool {
		NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
		if (!front) {
			snap->axError = -1;
			return;
		}
		snap->pid = (int)[front processIdentifier];
		snap->bundleID = voxkite_copy_cstr([front bundleIdentifier]);
		snap->appName = voxkite_copy_cstr([front localizedName]);
		snap->axTrusted = AXIsProcessTrusted() ? 1 : 0;
		if (!snap->axTrusted) {
			snap->axError = kAXErrorAPIDisabled;
			return;
		}

		AXUIElementRef appEl = AXUIElementCreateApplication((pid_t)snap->pid);
		if (!appEl) {
			snap->axError = kAXErrorFailure;
			return;
		}

		CFTypeRef winRef = NULL;
		if (AXUIElementCopyAttributeValue(appEl, kAXFocusedWindowAttribute, &winRef) == kAXErrorSuccess && winRef) {
			CFTypeRef titleRef = NULL;
			if (AXUIElementCopyAttributeValue((AXUIElementRef)winRef, kAXTitleAttribute, &titleRef) == kAXErrorSuccess && titleRef) {
				snap->windowTitle = voxkite_copy_cfstring(titleRef);
				CFRelease(titleRef);
			}
			// 额外 retain 一份窗口元素供同窗口绑定；与下方 CFRelease 配平，引用存入快照。
			CFRetain(winRef);
			snap->windowEl = (void *)winRef;
			CFRelease(winRef);
		}

		CFTypeRef focusedRef = NULL;
		AXError err = AXUIElementCopyAttributeValue(appEl, kAXFocusedUIElementAttribute, &focusedRef);
		if (err != kAXErrorSuccess || vkFocusPending((AXUIElementRef)focusedRef)) {
            AXUIElementSetAttributeValue(appEl, CFSTR("AXManualAccessibility"), kCFBooleanTrue);
            AXUIElementSetAttributeValue(appEl, CFSTR("AXEnhancedUserInterface"), kCFBooleanTrue);
            for (int i = 0; i < 4; i++) {
                if (focusedRef) CFRelease(focusedRef);
                focusedRef = NULL;
                if (i) usleep(20000);
                err = AXUIElementCopyAttributeValue(appEl, kAXFocusedUIElementAttribute, &focusedRef);
                if (err == kAXErrorSuccess && !vkFocusPending((AXUIElementRef)focusedRef)) break;
            }
        }
        if (err != kAXErrorSuccess || !focusedRef) {
            // 兜底：通过系统全局 AX 节点获取当前焦点元素，并核验归属 PID 一致
			AXUIElementRef sysWide = AXUIElementCreateSystemWide();
			if (sysWide) {
				CFTypeRef sysFocused = NULL;
				AXError sysErr = AXUIElementCopyAttributeValue(sysWide, kAXFocusedUIElementAttribute, &sysFocused);
				if (sysErr == kAXErrorSuccess && sysFocused) {
					pid_t fPid = 0;
					if (AXUIElementGetPid((AXUIElementRef)sysFocused, &fPid) == kAXErrorSuccess && (int)fPid == snap->pid) {
						focusedRef = sysFocused;
						err = kAXErrorSuccess;
					} else {
						CFRelease(sysFocused);
					}
				}
				CFRelease(sysWide);
			}
		}
		if (err != kAXErrorSuccess || !focusedRef) {
			snap->axError = (int)err;
			CFRelease(appEl);
			return;
		}

		snap->hasFocusedElement = 1;
		AXUIElementRef focusedEl = (AXUIElementRef)focusedRef;

		CFTypeRef roleRef = NULL;
		if (AXUIElementCopyAttributeValue(focusedEl, kAXRoleAttribute, &roleRef) == kAXErrorSuccess && roleRef) {
			snap->role = voxkite_copy_cfstring(roleRef);
			CFRelease(roleRef);
		}
		CFTypeRef subroleRef = NULL;
		if (AXUIElementCopyAttributeValue(focusedEl, kAXSubroleAttribute, &subroleRef) == kAXErrorSuccess && subroleRef) {
			snap->subrole = voxkite_copy_cfstring(subroleRef);
			CFRelease(subroleRef);
		}

		if ((snap->role && strcmp(snap->role, "AXSecureTextField") == 0) ||
		    (snap->subrole && strcmp(snap->subrole, "AXSecureTextField") == 0)) {
			snap->isSecure = 1;
		}

		int protection = voxkite_range_element_secure(focusedEl);
        if (protection == 1) snap->isSecure = 1;
        if (protection == 0 && voxkite_element_writable_text((void *)focusedEl)) {
			snap->isEditable = 1;
		}

		// 额外 retain 一份焦点元素供同元素绑定；与下方 CFRelease 配平，引用存入快照。
		CFRetain(focusedRef);
		snap->focusedEl = (void *)focusedRef;
		CFRelease(focusedRef);
		CFRelease(appEl);
	}
}

// 复核元素是否仍为其所属应用的当前焦点元素且非密码、可写后，将文本插入该保留元素本身。
// 返回 1=成功，0=不可执行（非同一元素/密码/不可写），-1=设置属性失败。
static int voxkite_ax_insert_into_element(void *elementRef, const char *utf8Text) {
	if (!elementRef || !utf8Text || !AXIsProcessTrusted()) {
		return 0;
	}
	@autoreleasepool {
		AXUIElementRef el = (AXUIElementRef)elementRef;
		pid_t pid = 0;
		if (AXUIElementGetPid(el, &pid) != kAXErrorSuccess || pid <= 0) {
			return 0;
		}
		AXUIElementRef appEl = AXUIElementCreateApplication(pid);
		if (!appEl) return 0;
		CFTypeRef focusedRef = NULL;
		if (AXUIElementCopyAttributeValue(appEl, kAXFocusedUIElementAttribute, &focusedRef) != kAXErrorSuccess || !focusedRef) {
			CFRelease(appEl);
			return 0;
		}
		int same = CFEqual((CFTypeRef)el, focusedRef) ? 1 : 0;
		CFRelease(focusedRef);
		if (!same) {
			CFRelease(appEl);
			return 0;
		}
		// 同一元素上再次复核密码属性与可写性。
		CFTypeRef roleRef = NULL;
		char *role = NULL;
		if (AXUIElementCopyAttributeValue(el, kAXRoleAttribute, &roleRef) == kAXErrorSuccess && roleRef) {
			role = voxkite_copy_cfstring(roleRef);
			CFRelease(roleRef);
		}
		CFTypeRef subroleRef = NULL;
		char *subrole = NULL;
		if (AXUIElementCopyAttributeValue(el, kAXSubroleAttribute, &subroleRef) == kAXErrorSuccess && subroleRef) {
			subrole = voxkite_copy_cfstring(subroleRef);
			CFRelease(subroleRef);
		}
		int isSecure = (role && strcmp(role, "AXSecureTextField") == 0) ||
		               (subrole && strcmp(subrole, "AXSecureTextField") == 0);
		if (role) free(role);
		if (subrole) free(subrole);
		if (isSecure) {
			CFRelease(appEl);
			return 0;
		}
		Boolean settable = false;
		if (AXUIElementIsAttributeSettable(el, kAXSelectedTextAttribute, &settable) != kAXErrorSuccess || !settable) {
			CFRelease(appEl);
			return 0;
		}
		NSString *nsText = [NSString stringWithUTF8String:utf8Text];
		if (!nsText) {
			CFRelease(appEl);
			return 0;
		}
		AXError setErr = AXUIElementSetAttributeValue(el, kAXSelectedTextAttribute, (__bridge CFStringRef)nsText);
		CFRelease(appEl);
		return (setErr == kAXErrorSuccess) ? 1 : -1;
	}
}

// 读取保留元素的 AXValue 中 needle 的出现次数：0=未出现，-1=不可读。
static int voxkite_element_occurrences(void *elementRef, const char *needle) {
	if (!elementRef || !needle || !AXIsProcessTrusted()) {
		return -1;
	}
	@autoreleasepool {
		AXUIElementRef el = (AXUIElementRef)elementRef;
		CFTypeRef valRef = NULL;
		if (AXUIElementCopyAttributeValue(el, kAXValueAttribute, &valRef) != kAXErrorSuccess || !valRef) {
			return -1;
		}
		int out = -1;
		if (CFGetTypeID(valRef) == CFStringGetTypeID()) {
			NSString *val = (__bridge NSString *)valRef;
			NSString *ndl = [NSString stringWithUTF8String:needle];
			if (ndl.length) {
                out=0;
                NSRange search=NSMakeRange(0,val.length);
                while (search.length) {
                    NSRange hit=[val rangeOfString:ndl options:NSLiteralSearch range:search];
                    if (hit.location==NSNotFound) break;
                    out++;
                    search=NSMakeRange(NSMaxRange(hit),val.length-NSMaxRange(hit));
                }
            }
		}
		CFRelease(valRef);
		return out;
	}
}

// ---- D14 刚插入范围受限读取（仅 AXSelectedTextRange / AXNumberOfCharacters / AXStringForRange）----

static void *voxkite_retain_ref(void *ref) {
	if (!ref) return NULL;
	CFRetain((CFTypeRef)ref);
	return ref;
}

// 保留元素所属窗口的额外一份 retain（Copy 返回的引用所有权转移给调用方，恰一次 release）。
static void *voxkite_retain_element_window(void *elementRef) {
	if (!elementRef) return NULL;
	CFTypeRef winRef = NULL;
	if (AXUIElementCopyAttributeValue((AXUIElementRef)elementRef, kAXWindowAttribute, &winRef) != kAXErrorSuccess || !winRef) {
		if (winRef) CFRelease(winRef);
		return NULL;
	}
	return (void *)winRef;
}

// 三态敏感判定（与划词读取一致）：1=密码/受保护，0=安全，-1=不可验证。
static int voxkite_range_element_secure(AXUIElementRef el) {
	CFTypeRef roleRef = NULL;
	if (AXUIElementCopyAttributeValue(el, kAXRoleAttribute, &roleRef) != kAXErrorSuccess || !roleRef || CFGetTypeID(roleRef) != CFStringGetTypeID()) {
		if (roleRef) CFRelease(roleRef);
		return -1;
	}
	char *role = voxkite_copy_cfstring(roleRef);
	CFRelease(roleRef);
	if (!role) return -1;
	int secure = strcmp(role, "AXSecureTextField") == 0;
	free(role);
	if (secure) return 1;

	CFTypeRef subroleRef = NULL;
	AXError subErr = AXUIElementCopyAttributeValue(el, kAXSubroleAttribute, &subroleRef);
	if (subErr == kAXErrorSuccess && subroleRef) {
		if (CFGetTypeID(subroleRef) != CFStringGetTypeID()) {
			CFRelease(subroleRef);
			return -1;
		}
		char *sub = voxkite_copy_cfstring(subroleRef);
		CFRelease(subroleRef);
		if (!sub) return -1;
		int s = strcmp(sub, "AXSecureTextField") == 0;
		free(sub);
		if (s) return 1;
	} else {
		if (subroleRef) CFRelease(subroleRef);
		if (subErr != kAXErrorAttributeUnsupported && subErr != kAXErrorNoValue && subErr != kAXErrorParameterizedAttributeUnsupported) return -1;
	}

	CFTypeRef protRef = NULL;
	AXError protErr = AXUIElementCopyAttributeValue(el, CFSTR("AXProtectedContent"), &protRef);
	if (protErr == kAXErrorSuccess && protRef) {
		if (CFGetTypeID(protRef) != CFBooleanGetTypeID()) {
			CFRelease(protRef);
			return -1;
		}
		int prot = CFBooleanGetValue((CFBooleanRef)protRef) ? 1 : 0;
		CFRelease(protRef);
		if (prot) return 1;
	} else {
		if (protRef) CFRelease(protRef);
		if (protErr != kAXErrorAttributeUnsupported && protErr != kAXErrorNoValue && protErr != kAXErrorParameterizedAttributeUnsupported) return -1;
	}
	return 0;
}

// 复核保留引用仍为前台同应用的当前焦点元素与同一窗口、非敏感且可写。
// 返回 1=通过，2=敏感，0=不可验证/已变化。
static int voxkite_verify_retained_focus(void *elementRef, void *windowRef, int expectedPid, const char *expectedBundle) {
	// 无原始窗口引用直接拒绝，禁止以当前窗口替代原窗口完成核对。
	if (!elementRef || !windowRef || !AXIsProcessTrusted()) return 0;
	@autoreleasepool {
		AXUIElementRef el = (AXUIElementRef)elementRef;
		NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
		if (!front || expectedPid <= 0 || (int)[front processIdentifier] != expectedPid) return 0;
		if (expectedBundle && expectedBundle[0]) {
			NSString *bundle = [front bundleIdentifier];
			if (!bundle || strcmp([bundle UTF8String], expectedBundle) != 0) return 0;
		}
		int verdict = voxkite_range_element_secure(el);
		if (verdict > 0) return 2;
		if (verdict < 0) return 0;
		if (!voxkite_element_writable_text(elementRef)) return 0;

		AXUIElementRef appEl = AXUIElementCreateApplication((pid_t)expectedPid);
		if (!appEl) return 0;
		CFTypeRef focusedRef = NULL;
		AXError err = AXUIElementCopyAttributeValue(appEl, kAXFocusedUIElementAttribute, &focusedRef);
		if (err != kAXErrorSuccess || !focusedRef || !CFEqual((CFTypeRef)el, focusedRef)) {
			if (focusedRef) CFRelease(focusedRef);
			CFRelease(appEl);
			return 0;
		}
		CFRelease(focusedRef);

		CFTypeRef winRef = NULL;
		int windowOK = 0;
		if (AXUIElementCopyAttributeValue(appEl, kAXFocusedWindowAttribute, &winRef) == kAXErrorSuccess && winRef) {
			windowOK = CFEqual((CFTypeRef)windowRef, winRef) ? 1 : 0;
			CFRelease(winRef);
		}
		CFRelease(appEl);
		return windowOK ? 1 : 0;
	}
}

static int voxkite_range_read_sel_count(AXUIElementRef el, int *outLoc, int *outLen, int *outNum) {
	CFTypeRef rangeRef = NULL;
	if (AXUIElementCopyAttributeValue(el, kAXSelectedTextRangeAttribute, &rangeRef) != kAXErrorSuccess || !rangeRef) {
		if (rangeRef) CFRelease(rangeRef);
		return 0;
	}
	if (CFGetTypeID(rangeRef) != AXValueGetTypeID() || AXValueGetType(rangeRef) != kAXValueCFRangeType) {
		CFRelease(rangeRef);
		return 0;
	}
	CFRange range;
	if (!AXValueGetValue(rangeRef, kAXValueCFRangeType, &range)) {
		CFRelease(rangeRef);
		return 0;
	}
	CFRelease(rangeRef);

	CFTypeRef numRef = NULL;
	if (AXUIElementCopyAttributeValue(el, kAXNumberOfCharactersAttribute, &numRef) != kAXErrorSuccess || !numRef) {
		if (numRef) CFRelease(numRef);
		return 0;
	}
	if (CFGetTypeID(numRef) != CFNumberGetTypeID()) {
		CFRelease(numRef);
		return 0;
	}
	int num = 0;
	if (!CFNumberGetValue((CFNumberRef)numRef, kCFNumberIntType, &num)) {
		CFRelease(numRef);
		return 0;
	}
	CFRelease(numRef);
	if (num < 0) return 0;
	// 位置/长度溢出与越界检查：loc、len 非负且 loc+len 不溢出 int、不超过总数。
	if (range.location < 0 || range.length < 0) return 0;
	if (range.location > 0x7fffffff || range.length > 0x7fffffff - range.location) return 0;
	if (range.location + range.length > num) return 0;
	*outLoc = (int)range.location;
	*outLen = (int)range.length;
	*outNum = num;
	return 1;
}

typedef struct {
	int status; // 0=OK 1=UNVERIFIED 2=SECURE 3=RANGE_INVALID 4=UNSUPPORTED 5=CHANGED_DURING_READ
	int selLoc;
	int selLen;
	int numChars;
	char *text; // 仅请求范围文本（doRead 时），调用方 free
} VoxkiteRangeSnapshot;

static void voxkite_free_range_snapshot(VoxkiteRangeSnapshot *snap) {
	if (!snap) return;
	if (snap->text) free(snap->text);
	memset(snap, 0, sizeof(VoxkiteRangeSnapshot));
}

// 受限读取：前后复核同元素/同窗口/非敏感/可写；doRead 时仅以 AXStringForRange
// 读取 [loc, loc+len)（UTF-16 单位），文本长度必须与请求一致（代理对切分即拒绝），
// 且读取期间选区与总字数不得变化。绝不读取 AXValue 或请求范围之外的文本。
// hasExpect 时在 AXStringForRange 之前再次核对期望选区与总数，不符直接拒绝（不读正文）。
static void voxkite_read_inserted_range(void *elementRef, void *windowRef, int expectedPid, const char *expectedBundle, int loc, int len, int doRead, int expSelLoc, int expSelLen, int expNum, int hasExpect, VoxkiteRangeSnapshot *out) {
	if (!out) return;
	memset(out, 0, sizeof(VoxkiteRangeSnapshot));
	out->status = 1;
	if (!elementRef) return;
	@autoreleasepool {
		int v = voxkite_verify_retained_focus(elementRef, windowRef, expectedPid, expectedBundle);
		if (v == 2) { out->status = 2; return; }
		if (v != 1) return;
		AXUIElementRef el = (AXUIElementRef)elementRef;
		int selLoc = 0, selLen = 0, num = 0;
		if (!voxkite_range_read_sel_count(el, &selLoc, &selLen, &num)) {
			out->status = 4;
			return;
		}
		out->selLoc = selLoc;
		out->selLen = selLen;
		out->numChars = num;
		if (!doRead) {
			int v2 = voxkite_verify_retained_focus(elementRef, windowRef, expectedPid, expectedBundle);
			if (v2 == 2) { out->status = 2; return; }
			if (v2 != 1) return;
			out->status = 0;
			return;
		}
		if (hasExpect && (selLoc != expSelLoc || selLen != expSelLen || num != expNum)) {
			out->status = 5;
			return;
		}
		if (loc < 0 || len < 0 || loc > num || len > num - loc) {
			out->status = 3;
			return;
		}
		CFRange range = { (CFIndex)loc, (CFIndex)len };
		AXValueRef rangeVal = AXValueCreate(kAXValueCFRangeType, &range);
		if (!rangeVal) { out->status = 4; return; }
		CFTypeRef strRef = NULL;
		AXError err = AXUIElementCopyParameterizedAttributeValue(el, kAXStringForRangeParameterizedAttribute, rangeVal, &strRef);
		CFRelease(rangeVal);
		if (err != kAXErrorSuccess || !strRef || CFGetTypeID(strRef) != CFStringGetTypeID()) {
			if (strRef) CFRelease(strRef);
			out->status = 4;
			return;
		}
		NSString *ns = (__bridge NSString *)strRef;
		if ([ns length] != (NSUInteger)len) {
			CFRelease(strRef);
			out->status = 3;
			return;
		}
		const char *utf8 = [ns UTF8String];
		if (!utf8) {
			CFRelease(strRef);
			out->status = 4;
			return;
		}
		out->text = strdup(utf8);
		CFRelease(strRef);
		if (!out->text) { out->status = 4; return; }

		int v2 = voxkite_verify_retained_focus(elementRef, windowRef, expectedPid, expectedBundle);
		if (v2 == 2) {
			out->status = 2;
			free(out->text);
			out->text = NULL;
			return;
		}
		if (v2 != 1) {
			free(out->text);
			out->text = NULL;
			return;
		}
		int loc2 = 0, len2 = 0, num2 = 0;
		if (!voxkite_range_read_sel_count(el, &loc2, &len2, &num2) || loc2 != selLoc || len2 != selLen || num2 != num) {
			out->status = 5;
			free(out->text);
			out->text = NULL;
			return;
		}
		out->status = 0;
	}
}

// ---- 参数化剪贴板：生产走系统通用剪贴板，测试走唯一命名隔离剪贴板（不触碰用户真实剪贴板）----

static void *voxkite_pb_general_handle(void) {
	NSPasteboard *pb = [NSPasteboard generalPasteboard];
	CFRetain((__bridge CFTypeRef)pb);
	return (__bridge void *)pb;
}

static void *voxkite_pb_create_isolated(void) {
	NSPasteboard *pb = [NSPasteboard pasteboardWithUniqueName];
	if (!pb) return NULL;
	return (void *)CFBridgingRetain(pb);
}

static void voxkite_pb_release_handle(void *handle, int clearFirst) {
	if (!handle) return;
	NSPasteboard *pb = (__bridge NSPasteboard *)handle;
	if (clearFirst) {
		@autoreleasepool {
			[pb clearContents];
		}
	}
	CFRelease((__bridge CFTypeRef)pb);
}

static NSInteger voxkite_pb_change_count_for(void *handle) {
	if (!handle) return -1;
	@autoreleasepool {
		return [(__bridge NSPasteboard *)handle changeCount];
	}
}

static int voxkite_pb_single_or_empty(void *handle) {
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		NSArray *items = [pb pasteboardItems];
		if (items == nil || items.count > 1) return 0;
		if (items.count == 0) return pb.types.count == 0;
		NSString *value = [pb stringForType:NSPasteboardTypeString];
		return value && value.UTF8String && strlen(value.UTF8String) == [value lengthOfBytesUsingEncoding:NSUTF8StringEncoding];
	}
}

// 以换行拼接类型名返回（调用方 free）。
static char *voxkite_pb_types_for(void *handle) {
	if (!handle) return NULL;
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		NSArray<NSPasteboardType> *types = [pb types];
		NSMutableString *joined = [NSMutableString string];
		for (NSPasteboardType t in types) {
			if ([joined length] > 0) [joined appendString:@"\n"];
			[joined appendString:t];
		}
		return voxkite_copy_cstr(joined);
	}
}

static char *voxkite_pb_read_string_for(void *handle, NSInteger *outChangeCount) {
	if (!handle) return NULL;
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		if (outChangeCount) *outChangeCount = [pb changeCount];
		NSString *str = [pb stringForType:NSPasteboardTypeString];
		if (!str) return NULL;
		return voxkite_copy_cstr(str);
	}
}

// 写入并回读校验由 Go 层完成；此处返回写入后 changeCount，ok 出参表示 setString 成功。
static NSInteger voxkite_pb_write_string_for(void *handle, const char *utf8Text, int *outOk) {
	if (outOk) *outOk = 0;
	if (!handle) return -1;
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		[pb clearContents];
		NSString *nsText = utf8Text ? [NSString stringWithUTF8String:utf8Text] : nil;
		BOOL ok = nsText ? [pb setString:nsText forType:NSPasteboardTypeString] : NO;
		if (outOk) *outOk = ok ? 1 : 0;
		return [pb changeCount];
	}
}

// 仅当版本仍等于 expected 时才 clear+写入；版本已变化则绝不清空别人的内容。
// 返回 1=已写入，0=版本已变化（未触碰），-1=写入失败。
static int voxkite_pb_write_if_version(void *handle, NSInteger expected, const char *utf8Text, NSInteger *outCount) {
	if (outCount) *outCount = -1;
	if (!handle) return -1;
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		if ([pb changeCount] != expected) {
			if (outCount) *outCount = [pb changeCount];
			return 0;
		}
		[pb clearContents];
		NSString *nsText = utf8Text ? [NSString stringWithUTF8String:utf8Text] : nil;
		BOOL ok = nsText ? [pb setString:nsText forType:NSPasteboardTypeString] : NO;
		if (outCount) *outCount = [pb changeCount];
		return ok ? 1 : -1;
	}
}

static char *voxkite_pb_read_string_for_type(void *handle, const char *typeName, NSInteger *outChangeCount) {
	if (!handle || !typeName) return NULL;
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		if (outChangeCount) *outChangeCount = [pb changeCount];
		NSString *t = [NSString stringWithUTF8String:typeName];
		if (!t) return NULL;
		NSString *str = [pb stringForType:t];
		if (!str) return NULL;
		return voxkite_copy_cstr(str);
	}
}

static int voxkite_pb_conditional_restore_for(void *handle, NSInteger expected, const char *backupUTF8, int hadBackup) {
	if (!handle) return 0;
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		if ([pb changeCount] != expected) {
			return 0;
		}
		[pb clearContents];
		if (hadBackup && backupUTF8) {
			NSString *nsText = [NSString stringWithUTF8String:backupUTF8];
			if (!nsText || ![pb setString:nsText forType:NSPasteboardTypeString]) {
				return -1;
			}
		}
		return 1;
	}
}

static int voxkite_pb_seed_two_items(void *handle) {
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		NSPasteboardItem *first = [NSPasteboardItem new];
		NSPasteboardItem *second = [NSPasteboardItem new];
		[first setString:@"one" forType:NSPasteboardTypeString];
		[second setString:@"two" forType:NSPasteboardTypeString];
		[pb clearContents];
		return [pb writeObjects:@[first, second]] && pb.pasteboardItems.count == 2;
	}
}

static int voxkite_pb_set_raw_entry(void *handle, const char *typeName, const char *value) {
	if (!handle || !typeName || !value) return 0;
	@autoreleasepool {
		NSPasteboard *pb = (__bridge NSPasteboard *)handle;
		NSString *t = [NSString stringWithUTF8String:typeName];
		NSString *v = [NSString stringWithUTF8String:value];
		if (!t || !v) return 0;
		return [pb setString:v forType:t] ? 1 : 0;
	}
}

// 发送一次 Cmd+V 粘贴事件（使用独立私有事件源，避免物理键盘残留 Option/Shift/Control 修饰键干扰；键码 55 = Left Cmd，键码 9 = 'v'）。
// Send Unicode to the bound process only. Never synthesize Return/Tab.
static int vkTypeRune(int pid, unsigned int scalar) {
    @autoreleasepool {
        if (NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier != pid) return 0;
        UniChar units[2];
        int n = CFStringGetSurrogatePairForLongCharacter(scalar, units) ? 2 : 1;
        if (n == 1) units[0] = (UniChar)scalar;
        CGEventRef down = CGEventCreateKeyboardEvent(NULL, 0, true);
        CGEventRef up = CGEventCreateKeyboardEvent(NULL, 0, false);
        if (down && up) {
            CGEventSetFlags(down, 0);
            CGEventSetFlags(up, 0);
            CGEventKeyboardSetUnicodeString(down, n, units);
            CGEventKeyboardSetUnicodeString(up, n, units);
            CGEventPostToPid(pid, down);
            CGEventPostToPid(pid, up);
        }
        int ok = down && up;
        if (down) CFRelease(down);
        if (up) CFRelease(up);
        return ok;
    }
}

static int voxkite_send_cmd_v(void) {
	CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStatePrivate);
	if (!src) return 0;

	CGEventRef cmdDown = CGEventCreateKeyboardEvent(src, (CGKeyCode)55, true);
	CGEventRef vDown = CGEventCreateKeyboardEvent(src, (CGKeyCode)9, true);
	CGEventRef vUp = CGEventCreateKeyboardEvent(src, (CGKeyCode)9, false);
	CGEventRef cmdUp = CGEventCreateKeyboardEvent(src, (CGKeyCode)55, false);
	if (!cmdDown || !vDown || !vUp || !cmdUp) {
		if (cmdDown) CFRelease(cmdDown);
		if (vDown) CFRelease(vDown);
		if (vUp) CFRelease(vUp);
		if (cmdUp) CFRelease(cmdUp);
		CFRelease(src);
		return 0;
	}

	CGEventSetFlags(cmdDown, kCGEventFlagMaskCommand);
	CGEventSetFlags(vDown, kCGEventFlagMaskCommand);
	CGEventSetFlags(vUp, kCGEventFlagMaskCommand);
	CGEventSetFlags(cmdUp, 0);

	CGEventPost(kCGHIDEventTap, cmdDown);
	usleep(8000);
	CGEventPost(kCGHIDEventTap, vDown);
	usleep(12000);
	CGEventPost(kCGHIDEventTap, vUp);
	usleep(8000);
	CGEventPost(kCGHIDEventTap, cmdUp);

	CFRelease(cmdDown);
	CFRelease(vDown);
	CFRelease(vUp);
	CFRelease(cmdUp);
	CFRelease(src);
	return 1;
}

typedef struct {
	int nonActivating;
	int floatingLevel;
	int canJoinAllSpaces;
	int frontmostPIDBefore;
	int frontmostPIDAfter;
} VoxkitePanelProbeResult;

static VoxkitePanelProbeResult voxkite_probe_nonactivating_panel(void) {
	__block VoxkitePanelProbeResult res;
	memset(&res, 0, sizeof(res));
	void (^work)(void) = ^{
		@autoreleasepool {
			NSRunningApplication *beforeApp = [[NSWorkspace sharedWorkspace] frontmostApplication];
			res.frontmostPIDBefore = beforeApp ? (int)[beforeApp processIdentifier] : 0;

			NSWindowStyleMask mask = NSWindowStyleMaskBorderless | NSWindowStyleMaskNonactivatingPanel;
			NSPanel *panel = [[NSPanel alloc] initWithContentRect:NSMakeRect(-2000, -2000, 120, 40)
													  styleMask:mask
														backing:NSBackingStoreBuffered
														  defer:YES];
			[panel setLevel:NSFloatingWindowLevel];
			[panel setFloatingPanel:YES];
			[panel setBecomesKeyOnlyIfNeeded:YES];
			[panel setCollectionBehavior:NSWindowCollectionBehaviorCanJoinAllSpaces | NSWindowCollectionBehaviorFullScreenAuxiliary];
			[panel orderFrontRegardless];

			res.nonActivating = (([panel styleMask] & NSWindowStyleMaskNonactivatingPanel) != 0) ? 1 : 0;
			res.floatingLevel = ([panel level] == NSFloatingWindowLevel) ? 1 : 0;
			res.canJoinAllSpaces = (([panel collectionBehavior] & NSWindowCollectionBehaviorCanJoinAllSpaces) != 0) ? 1 : 0;

			NSRunningApplication *afterApp = [[NSWorkspace sharedWorkspace] frontmostApplication];
			res.frontmostPIDAfter = afterApp ? (int)[afterApp processIdentifier] : 0;
			[panel orderOut:nil];
			[panel close];
		}
	};
	if ([NSThread isMainThread]) {
		work();
	} else {
		dispatch_sync(dispatch_get_main_queue(), work);
	}
	return res;
}
*/
import "C"

import (
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"
)

// NewPlatformAdapter 创建 macOS 原生平台适配器。
func NewPlatformAdapter() Adapter {
	focus := &darwinFocusInspector{}
	return Adapter{
		Hotkey:    newDarwinHotkeyProvider(),
		Focus:     focus,
		Deliverer: &darwinTextDeliverer{focus: focus},
		HUD:       &darwinHudWindow{},
	}
}

// ---------- HotkeyProvider (CGEventTap) ----------

var (
	tapMu       sync.RWMutex
	tapSeq      atomic.Uintptr
	tapRegistry = make(map[uintptr]*darwinHotkeyProvider)
)

//export voxkiteGoEventTapCallback
func voxkiteGoEventTapCallback(handle C.uintptr_t, kind C.int, keyCode C.int, flags C.uint64_t) {
	tapMu.RLock()
	p := tapRegistry[uintptr(handle)]
	tapMu.RUnlock()
	if p == nil {
		return
	}
	p.handleCGEvent(int(kind), int(keyCode), uint64(flags))
}

type darwinHotkeyProvider struct {
	mu           sync.Mutex
	events       chan HotkeyEvent
	closed       bool
	registered   bool
	hasConfig    bool
	cfg          HotkeyConfig
	pttSpec      HotkeySpec
	toggleSpec   HotkeySpec
	pttDown      bool
	toggleDown   bool
	lastToggleAt time.Time
	handleID     uintptr
	tapHandle    *C.VoxkiteTapHandle
	loopDone     chan struct{}
}

func newDarwinHotkeyProvider() *darwinHotkeyProvider {
	return &darwinHotkeyProvider{
		events: make(chan HotkeyEvent, 32),
	}
}

func (p *darwinHotkeyProvider) Events() <-chan HotkeyEvent {
	return p.events
}

func (p *darwinHotkeyProvider) Register(cfg HotkeyConfig) error {
	var pttSpec, toggleSpec HotkeySpec
	var err error
	if cfg.PTTEnabled {
		pttSpec, err = ParseHotkeySpec(cfg.PTTHotkey)
		if err != nil {
			return err
		}
	}
	if cfg.ToggleEnabled {
		toggleSpec, err = ParseHotkeySpec(cfg.ToggleHotkey)
		if err != nil {
			return err
		}
	}

	if err := p.Unregister(); err != nil {
		return err
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return fmt.Errorf("hotkey provider closed")
	}
	id := uintptr(tapSeq.Add(1))
	p.handleID = id
	p.cfg = cfg
	p.hasConfig = true
	p.pttSpec = pttSpec
	p.toggleSpec = toggleSpec
	p.pttDown = false
	p.toggleDown = false
	p.lastToggleAt = time.Time{}
	loopDone := make(chan struct{})
	p.loopDone = loopDone
	p.mu.Unlock()

	tapMu.Lock()
	tapRegistry[id] = p
	tapMu.Unlock()

	ready := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(loopDone)

		var th C.VoxkiteTapHandle
		ok := C.voxkite_create_event_tap(C.uintptr_t(id), &th)
		if ok == 0 {
			ready <- fmt.Errorf("%w: 无法创建 CGEventTap（请授予输入监控与辅助功能权限）", ErrPermissionDenied)
			return
		}

		p.mu.Lock()
		p.tapHandle = &th
		p.registered = true
		p.mu.Unlock()

		ready <- nil
		C.voxkite_run_event_loop()

		p.mu.Lock()
		p.registered = false
		p.tapHandle = nil
		p.mu.Unlock()
	}()

	if err := <-ready; err != nil {
		tapMu.Lock()
		delete(tapRegistry, id)
		tapMu.Unlock()
		<-loopDone
		return err
	}
	return nil
}

func (p *darwinHotkeyProvider) Unregister() error {
	p.mu.Lock()
	id := p.handleID
	th := p.tapHandle
	done := p.loopDone
	p.tapHandle = nil
	p.loopDone = nil
	p.registered = false
	p.pttDown = false
	p.toggleDown = false
	p.lastToggleAt = time.Time{}
	p.mu.Unlock()

	if id != 0 {
		tapMu.Lock()
		delete(tapRegistry, id)
		tapMu.Unlock()
	}
	if th != nil {
		C.voxkite_stop_event_tap(th)
	}
	if done != nil {
		<-done
	}
	return nil
}

func (p *darwinHotkeyProvider) Close() error {
	_ = p.Unregister()
	p.mu.Lock()
	if !p.closed {
		p.closed = true
		close(p.events)
	}
	p.mu.Unlock()
	return nil
}

// IsHealthy 检查当前 CGEventTap 是否处于已注册且启用的健康状态。
func (p *darwinHotkeyProvider) IsHealthy() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || !p.registered || p.tapHandle == nil {
		return false
	}
	return C.voxkite_is_event_tap_enabled(p.tapHandle) == 1
}

// Recover 在系统休眠唤醒或权限恢复后重建 CGEventTap 并清理粘滞按键状态。
func (p *darwinHotkeyProvider) Recover() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return fmt.Errorf("hotkey provider closed")
	}
	if !p.hasConfig {
		p.mu.Unlock()
		return nil
	}
	cfg := p.cfg
	p.mu.Unlock()
	return p.Register(cfg)
}

func (p *darwinHotkeyProvider) handleCGEvent(kind int, keyCode int, flags uint64) {
	p.mu.Lock()
	if p.closed || !p.registered {
		p.mu.Unlock()
		return
	}
	th := p.tapHandle
	cfg := p.cfg
	pttSpec := p.pttSpec
	toggleSpec := p.toggleSpec
	wasPTTDown := p.pttDown
	wasToggleDown := p.toggleDown
	p.mu.Unlock()

	const (
		evKeyDown      = 1
		evKeyUp        = 2
		evFlagsChanged = 3
		evTapDisabled  = 4
		keyCodeEsc     = 53
	)

	if kind == evTapDisabled {
		if th != nil && C.voxkite_reenable_event_tap(th) == 0 {
			// 重启用失败，异步尝试完整重建探针
			go func() {
				_ = p.Recover()
			}()
		}
		return
	}

	if kind == evKeyDown && keyCode == keyCodeEsc {
		p.emit(HotkeyEvent{Kind: HotkeyEventEscape, Binding: "Esc", Timestamp: time.Now()})
		return
	}

	if cfg.PTTEnabled {
		if pttSpec.IsSingleMod && kind == evFlagsChanged {
			targetCode, modMask := modifierSpecToMac(pttSpec.ModifierOnly)
			if keyCode == targetCode {
				isDown := (flags & modMask) != 0
				if isDown && !wasPTTDown {
					p.setPTTDown(true)
					p.emit(HotkeyEvent{Kind: HotkeyEventPTTDown, Binding: cfg.PTTHotkey, Timestamp: time.Now()})
				} else if !isDown && wasPTTDown {
					p.setPTTDown(false)
					p.emit(HotkeyEvent{Kind: HotkeyEventPTTUp, Binding: cfg.PTTHotkey, Timestamp: time.Now()})
				}
				return
			}
		} else if !pttSpec.IsSingleMod {
			if matchCombo(pttSpec, keyCode, flags) {
				if kind == evKeyDown && !wasPTTDown {
					p.setPTTDown(true)
					p.emit(HotkeyEvent{Kind: HotkeyEventPTTDown, Binding: cfg.PTTHotkey, Timestamp: time.Now()})
					return
				}
			}
			if kind == evKeyUp && wasPTTDown && keyCode == keyNameToMacCode(pttSpec.Key) {
				p.setPTTDown(false)
				p.emit(HotkeyEvent{Kind: HotkeyEventPTTUp, Binding: cfg.PTTHotkey, Timestamp: time.Now()})
				return
			}
		}
	}

	if cfg.ToggleEnabled {
		if toggleSpec.IsSingleMod {
			if kind == evFlagsChanged {
				targetCode, modMask := modifierSpecToMac(toggleSpec.ModifierOnly)
				if keyCode == targetCode {
					isDown := (flags & modMask) != 0
					if isDown && !wasToggleDown {
						p.setToggleDown(true)
						p.emit(HotkeyEvent{Kind: HotkeyEventToggle, Binding: cfg.ToggleHotkey, Timestamp: time.Now()})
					} else if !isDown && wasToggleDown {
						p.setToggleDown(false)
					}
					return
				}
			}
		} else if kind == evKeyDown {
			if matchCombo(toggleSpec, keyCode, flags) {
				const hardwareToggleDebounce = 35 * time.Millisecond
				now := time.Now()
				p.mu.Lock()
				if !p.lastToggleAt.IsZero() && now.Sub(p.lastToggleAt) < hardwareToggleDebounce {
					p.mu.Unlock()
					return
				}
				p.lastToggleAt = now
				p.mu.Unlock()
				p.emit(HotkeyEvent{Kind: HotkeyEventToggle, Binding: cfg.ToggleHotkey, Timestamp: now})
			}
		}
	}
}

func (p *darwinHotkeyProvider) setPTTDown(down bool) {
	p.mu.Lock()
	p.pttDown = down
	p.mu.Unlock()
}

func (p *darwinHotkeyProvider) setToggleDown(down bool) {
	p.mu.Lock()
	p.toggleDown = down
	p.mu.Unlock()
}

func (p *darwinHotkeyProvider) emit(ev HotkeyEvent) {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		return
	}
	select {
	case p.events <- ev:
	default:
	}
}

func modifierSpecToMac(name string) (int, uint64) {
	const (
		maskShift   uint64 = 0x00020000
		maskControl uint64 = 0x00040000
		maskOption  uint64 = 0x00080000
		maskCommand uint64 = 0x00100000
		maskFn      uint64 = 0x00800000
	)
	switch name {
	case "RightOption":
		return 61, maskOption
	case "LeftOption":
		return 58, maskOption
	case "RightCommand":
		return 54, maskCommand
	case "LeftCommand":
		return 55, maskCommand
	case "RightControl":
		return 62, maskControl
	case "LeftControl":
		return 59, maskControl
	case "Fn":
		return 63, maskFn
	default:
		return -1, 0
	}
}

func matchCombo(spec HotkeySpec, keyCode int, flags uint64) bool {
	if spec.IsSingleMod || keyCode != keyNameToMacCode(spec.Key) {
		return false
	}
	const (
		maskShift   uint64 = 0x00020000
		maskControl uint64 = 0x00040000
		maskOption  uint64 = 0x00080000
		maskCommand uint64 = 0x00100000
		maskFn      uint64 = 0x00800000
	)
	var required uint64
	for _, m := range spec.Modifiers {
		switch m {
		case "Option":
			required |= maskOption
		case "Cmd":
			required |= maskCommand
		case "Ctrl":
			required |= maskControl
		case "Shift":
			required |= maskShift
		default:
			return false
		}
	}
	// 精确匹配已配置的修饰键集合，携带额外修饰键（含 Fn）不得误触发。
	const significant = maskShift | maskControl | maskOption | maskCommand | maskFn
	return flags&significant == required
}

func keyNameToMacCode(key string) int {
	codes := map[string]int{
		"A": 0, "S": 1, "D": 2, "F": 3, "H": 4, "G": 5, "Z": 6, "X": 7,
		"C": 8, "V": 9, "B": 11, "Q": 12, "W": 13, "E": 14, "R": 15,
		"Y": 16, "T": 17, "1": 18, "2": 19, "3": 20, "4": 21, "6": 22,
		"5": 23, "9": 25, "7": 26, "8": 28, "0": 29, "O": 31, "U": 32,
		"I": 34, "P": 35, "Return": 36, "L": 37, "J": 38, "K": 40,
		"N": 45, "M": 46, "Tab": 48, "Space": 49, "Backspace": 51, "Esc": 53,
		"F1": 122, "F2": 120, "F3": 99, "F4": 118, "F5": 96, "F6": 97,
		"F7": 98, "F8": 100, "F9": 101, "F10": 109, "F11": 103, "F12": 111,
	}
	if code, ok := codes[key]; ok {
		return code
	}
	return -1
}

// ---------- FocusInspector (NSWorkspace + AXUIElement) ----------

// darwinFocusInspector 私有保留“开始捕获”的 AX 元素与窗口引用（不公开指针）：
// 单会话互斥下仅保存一份绑定，投递后或下一次捕获时由本类型 retain/release 配平。
type darwinFocusInspector struct {
	sessionBinding bool
	localID        string
	closed         bool // 一次性会话绑定关闭后，迟到的捕获不得再持有 AX 引用。
	mu             sync.Mutex
	element        unsafe.Pointer // retained AXUIElementRef，无绑定时为 nil
	window         unsafe.Pointer // retained AX 窗口元素，无绑定时为 nil
}

func (f *darwinFocusInspector) releaseCapturedLocked() {
	f.localID = ""
	if f.element != nil {
		C.voxkite_release_ref(f.element)
		f.element = nil
	}
	if f.window != nil {
		C.voxkite_release_ref(f.window)
		f.window = nil
	}
}

// NewSessionBinding 为一次听写创建独立的私有绑定与配套 Deliverer（Coordinator 可选工厂）：
// 新实例各自持有 retain 的 AX 元素，共享基座检查器（profile/learning 共用）上的并发捕获
// 不会覆盖听写会话绑定。构造仅分配对象，不做捕获，可在 Coordinator 锁内安全调用。
func (f *darwinFocusInspector) NewSessionBinding() (FocusInspector, TextDeliverer, func()) {
	insp := &darwinFocusInspector{sessionBinding: true}
	deliverer := &darwinTextDeliverer{focus: insp}
	release := func() {
		insp.mu.Lock()
		insp.closed = true
		insp.releaseCapturedLocked()
		insp.mu.Unlock()
	}
	return insp, deliverer, release
}

// capturedElementWritable 返回 (是否有保留元素, 该元素是否有可写文本证据)。
func (f *darwinFocusInspector) capturedElementWritable() (bool, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.element == nil {
		return false, false
	}
	return true, C.voxkite_element_writable_text(f.element) == 1
}

// releaseCapturedTarget 释放起始绑定（投递尝试结束后调用，防止跨会话复用）。
func (f *darwinFocusInspector) releaseCapturedTarget() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.releaseCapturedLocked()
}

func focusSnapshotTargetInfo(snap *C.VoxkiteFocusSnapshot) TargetInfo {
	return TargetInfo{
		PID:            int(snap.pid),
		BundleID:       C.GoString(snap.bundleID),
		AppName:        C.GoString(snap.appName),
		WindowTitle:    C.GoString(snap.windowTitle),
		ElementRole:    C.GoString(snap.role),
		ElementSubrole: C.GoString(snap.subrole),
		IsEditable:     snap.isEditable == 1,
		IsSecureField:  snap.isSecure == 1,
		CapturedAt:     time.Now(),
	}
}

var editorGeneration atomic.Uint64

func localEditor(op, id, text string) int {
	a, b, c := C.CString(op), C.CString(id), C.CString(text)
	defer C.free(unsafe.Pointer(a))
	defer C.free(unsafe.Pointer(b))
	defer C.free(unsafe.Pointer(c))
	return int(C.vkLocalEditor(a, b, c))
}

func (f *darwinFocusInspector) CaptureTarget() (TargetInfo, error) {
	if f.sessionBinding && int(C.vkFrontPID()) == os.Getpid() {
		id := strconv.FormatUint(editorGeneration.Add(1), 10)
		if localEditor("start", id, "") != 1 {
			return TargetInfo{}, ErrTargetUnverified
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.closed {
			return TargetInfo{}, ErrTargetUnverified
		}
		f.releaseCapturedLocked()
		f.localID = id
		return TargetInfo{Verified: true, IsEditable: true, PID: os.Getpid(), BundleID: "com.voxkite.desktop", AppName: "Voxkite", ElementRole: "AXTextArea", CapturedAt: time.Now()}, nil
	}
	var snap C.VoxkiteFocusSnapshot
	C.voxkite_capture_focus(&snap)
	defer C.voxkite_free_focus_snapshot(&snap)

	info := focusSnapshotTargetInfo(&snap)
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return TargetInfo{}, ErrTargetUnverified
	}

	// 转移所有权：快照中仅保留的引用归检查器持有，free 不得再释放。
	element := snap.focusedEl
	window := snap.windowEl
	snap.focusedEl = nil
	snap.windowEl = nil
	f.releaseCapturedLocked()
	if snap.hasFocusedElement == 1 && snap.isSecure == 0 && element != nil {
		// 仅安全元素进入绑定；密码元素立即释放，绝不保留其引用。
		f.element = element
		f.window = window
	} else {
		if element != nil {
			C.voxkite_release_ref(element)
		}
		if window != nil {
			C.voxkite_release_ref(window)
		}
	}
	f.mu.Unlock()

	if info.PID <= 0 {
		info.Verified = false
		info.Reason = "未检测到前台活动应用"
		return info, ErrTargetUnverified
	}
	if snap.axTrusted == 0 {
		info.Verified = false
		info.Reason = "未授予辅助功能 (Accessibility) 权限，目标焦点不可验证"
		return info, ErrPermissionDenied
	}
	if snap.hasFocusedElement == 0 {
		info.Verified = false
		info.Reason = fmt.Sprintf("目标应用未暴露可验证的辅助焦点元素 (axError=%d)", int(snap.axError))
		return info, ErrTargetUnverified
	}
	if info.IsSecureField {
		info.Verified = true
		info.Reason = "检测到密码输入域 (AXSecureTextField)"
		return info, nil
	}

	info.Verified = true
	return info, nil
}

// expectedTargetBlockReason 判定起始目标是否可信（禁止仅靠 PID/标题放行投递）。
func expectedTargetBlockReason(expected TargetInfo) string {
	if expected.PID <= 0 {
		return "起始目标无有效 PID，已保留结果供手动复制"
	}
	if !expected.Verified {
		if strings.TrimSpace(expected.Reason) != "" {
			return expected.Reason
		}
		return "起始目标不可验证，已保留结果供手动复制"
	}
	if expected.IsSecureField {
		return "起始目标为密码输入框，已保留结果供手动复制"
	}
	if !expected.IsEditable {
		return "起始目标不可编辑，已保留结果供手动复制"
	}
	return ""
}

func (f *darwinFocusInspector) VerifyTarget(expected TargetInfo) (TargetVerifyResult, error) {
	// 起始不可信（捕获失败/密码/不可编辑/未验证）直接阻断：不重新寻焦、不放宽。
	if reason := expectedTargetBlockReason(expected); reason != "" {
		err := ErrTargetUnverified
		if expected.IsSecureField {
			err = ErrTargetSecureField
		}
		return TargetVerifyResult{
			Valid:   false,
			Blocked: true,
			Reason:  reason,
			Current: expected,
		}, err
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if f.localID != "" {
		id := f.localID
		f.mu.Unlock()
		valid := expected.PID == os.Getpid() && localEditor("verify", id, "") == 1
		f.mu.Lock()
		if !valid || f.localID != id {
			return TargetVerifyResult{Blocked: true, Reason: "输入位置已切换"}, ErrTargetChanged
		}
		return TargetVerifyResult{Valid: true, Current: expected}, nil
	}
	if f.element == nil {
		return TargetVerifyResult{
			Valid:   false,
			Blocked: true,
			Reason:  "无起始绑定元素，无法证明当前焦点与开始时为同一控件，已保留结果供手动复制",
			Current: expected,
		}, ErrTargetUnverified
	}

	// 新鲜捕获当前焦点（不覆盖起始绑定），并与保留引用逐一比对。
	var snap C.VoxkiteFocusSnapshot
	C.voxkite_capture_focus(&snap)
	defer C.voxkite_free_focus_snapshot(&snap)
	current := focusSnapshotTargetInfo(&snap)
	if snap.hasFocusedElement == 1 {
		current.Verified = true
	}
	blocked := func(reason string, err error) (TargetVerifyResult, error) {
		return TargetVerifyResult{Valid: false, Blocked: true, Reason: reason, Current: current}, err
	}
	if snap.axTrusted == 0 {
		return blocked("未授予辅助功能权限，无法复核目标", ErrPermissionDenied)
	}
	if snap.hasFocusedElement == 0 {
		return blocked("当前无可验证焦点元素，已拦截自动投递", ErrTargetUnverified)
	}
	if current.IsSecureField {
		return blocked("当前焦点位于密码输入框 (AXSecureTextField)，禁止自动投递", ErrTargetSecureField)
	}
	if !current.IsEditable {
		return blocked("当前焦点元素不可编辑，已拦截自动投递", ErrTargetUnverified)
	}
	if current.PID != expected.PID {
		return blocked(fmt.Sprintf("前台应用已切换（%s -> %s），已拦截自动投递", expected.AppName, current.AppName), ErrTargetChanged)
	}
	if expected.BundleID != "" && current.BundleID != "" && current.BundleID != expected.BundleID {
		return blocked("前台应用 BundleID 已变化，已拦截自动投递", ErrTargetChanged)
	}
	if C.voxkite_refs_equal(f.element, snap.focusedEl) != 1 {
		return blocked("当前焦点元素与开始捕获的元素不一致（可能已切换控件），已拦截自动投递", ErrTargetChanged)
	}
	if f.window != nil {
		if snap.windowEl == nil || C.voxkite_refs_equal(f.window, snap.windowEl) != 1 {
			return blocked("当前窗口与开始窗口不一致，已拦截自动投递", ErrTargetChanged)
		}
	}
	return TargetVerifyResult{
		Valid:   true,
		Blocked: false,
		Current: current,
	}, nil
}

// insertIntoCapturedElement 将文本插入起始保留的同一元素（内部再次核对焦点/密码/可写）。
func (f *darwinFocusInspector) insertIntoCapturedElement(text string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.element == nil {
		return 0
	}
	cText := C.CString(text)
	defer C.free(unsafe.Pointer(cText))
	return int(C.voxkite_ax_insert_into_element(f.element, cText))
}

func (f *darwinFocusInspector) occurrences(text string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.element == nil {
		return -1
	}
	cText := C.CString(text)
	defer C.free(unsafe.Pointer(cText))
	return int(C.voxkite_element_occurrences(f.element, cText))
}

// ---------- D14 刚插入范围独立保留读取器 ----------

// darwinInsertedRangeReader 持有一份独立 retain 的元素/窗口引用，与会话检查器
// 的释放互不影响；Release 恰一次释放两份引用。
type darwinInsertedRangeReader struct {
	mu       sync.Mutex
	element  unsafe.Pointer
	window   unsafe.Pointer
	expected TargetInfo
	released bool
}

// RetainInsertedRangeReader 在 Deliver 释放会话绑定之前，为本次投递创建独立短期引用，
// 并从同一保留绑定读取投递前选区元数据（零正文）。无原始窗口引用直接拒绝，禁止以当前窗口替代。
// 目标为密码框、未验证、不可编辑或元素已释放时拒绝创建（调用方据此跳过学习）。
func (f *darwinFocusInspector) RetainInsertedRangeReader(target TargetInfo) (InsertedRangeReader, InsertedRangeSnapshot, bool) {
	if target.IsSecureField ||
		strings.EqualFold(strings.TrimSpace(target.ElementRole), "AXSecureTextField") ||
		strings.EqualFold(strings.TrimSpace(target.ElementSubrole), "AXSecureTextField") {
		return nil, InsertedRangeSnapshot{}, false
	}
	f.mu.Lock()
	if f.closed || f.element == nil {
		f.mu.Unlock()
		return nil, InsertedRangeSnapshot{}, false
	}
	C.voxkite_retain_ref(f.element)
	var window unsafe.Pointer
	if f.window != nil {
		window = f.window
		C.voxkite_retain_ref(window)
	} else {
		window = C.voxkite_retain_element_window(f.element)
	}
	element := f.element
	f.mu.Unlock()
	if window == nil {
		C.voxkite_release_ref(element)
		return nil, InsertedRangeSnapshot{}, false
	}
	reader := &darwinInsertedRangeReader{element: element, window: window, expected: target}
	pre := reader.InsertedRangeState()
	if !pre.Verified || pre.Text != "" {
		reader.Release()
		return nil, InsertedRangeSnapshot{}, false
	}
	return reader, pre, true
}

func (r *darwinInsertedRangeReader) Release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.released {
		return
	}
	r.released = true
	if r.element != nil {
		C.voxkite_release_ref(r.element)
		r.element = nil
	}
	if r.window != nil {
		C.voxkite_release_ref(r.window)
		r.window = nil
	}
}

func (r *darwinInsertedRangeReader) InsertedRangeState() InsertedRangeSnapshot {
	return r.readRange(-1, 0, false, 0, 0, 0, false)
}

func (r *darwinInsertedRangeReader) ReadRange(location, length, expectSelLoc, expectSelLen, expectNumChars int) InsertedRangeSnapshot {
	return r.readRange(location, length, true, expectSelLoc, expectSelLen, expectNumChars, true)
}

func (r *darwinInsertedRangeReader) readRange(location, length int, doRead bool, expectSelLoc, expectSelLen, expectNumChars int, hasExpect bool) InsertedRangeSnapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.released || r.element == nil {
		return InsertedRangeSnapshot{Verified: false, Reason: "released"}
	}
	cBundle := C.CString(r.expected.BundleID)
	defer C.free(unsafe.Pointer(cBundle))
	doReadInt := C.int(0)
	if doRead {
		doReadInt = 1
	}
	hasExpectInt := C.int(0)
	if hasExpect {
		hasExpectInt = 1
	}
	var snap C.VoxkiteRangeSnapshot
	C.voxkite_read_inserted_range(r.element, r.window, C.int(r.expected.PID), cBundle, C.int(location), C.int(length), doReadInt, C.int(expectSelLoc), C.int(expectSelLen), C.int(expectNumChars), hasExpectInt, &snap)
	defer C.voxkite_free_range_snapshot(&snap)

	out := InsertedRangeSnapshot{
		SelectionLocation:  int(snap.selLoc),
		SelectionLength:    int(snap.selLen),
		NumberOfCharacters: int(snap.numChars),
		Current:            r.expected,
	}
	switch int(snap.status) {
	case 0:
		out.Verified = true
		out.Current.IsSecureField = false
		out.Current.Verified = true
		out.Current.IsEditable = true
		out.Current.CapturedAt = time.Now()
		if snap.text != nil {
			out.Text = C.GoString(snap.text)
		}
	case 2:
		out.Reason = "secure_field"
		out.Current.IsSecureField = true
		out.Current.Verified = true
	default:
		out.Verified = false
		switch int(snap.status) {
		case 3:
			out.Reason = "range_invalid"
		case 4:
			out.Reason = "range_unsupported"
		case 5:
			out.Reason = "changed_during_read"
		default:
			out.Reason = "unverified_target"
		}
	}
	return out
}

// ---------- TextDeliverer (AX 插入 / 条件剪贴板粘贴回退) ----------

// 等待目标应用跨进程读取剪贴板的默认延迟；Electron/Chromium/浏览器通常需要 120-250ms。
const defaultPasteRestoreDelay = 250 * time.Millisecond

// 已知在 AX kAXSelectedTextAttribute 插入时容易返回成功但实际未写入内容的应用 Bundle ID 特征（小写）。
var preferPasteBundlePatterns = []string{
	"md.obsidian", "com.apple.safari", "org.mozilla.firefox", "com.microsoft.edgemac", "com.brave.browser", "company.thebrowser.browser",
	"com.google.chrome",
	"com.microsoft.vscode",
	"com.todesktop.",
	"com.electron.",
	"com.t3",
	"com.apple.terminal",
	"com.googlecode.iterm2",
	"dev.warp.warp-stable",
	"com.mitchellh.ghostty",
	"com.tencent.xinwechat",
	"com.bytedance.feishu",
	"com.tinyspeck.slackmacgap",
	"com.anthropic.claudefordesktop",
}

// shouldPreferPasteDelivery 判断目标元素或应用是否应跳过 AX 插入并优先走条件剪贴板粘贴回退，
// 以规避 Electron / Chromium / WebView / 终端应用在 AXUIElementSetAttributeValue 返回假成功导致丢字的问题。
func shouldPreferPasteDelivery(target TargetInfo) bool {
	role := strings.TrimSpace(target.ElementRole)
	if strings.EqualFold(role, "AXWebArea") ||
		strings.EqualFold(role, "AXGroup") ||
		strings.EqualFold(role, "AXStaticText") {
		return true
	}

	subrole := strings.ToLower(strings.TrimSpace(target.ElementSubrole))
	if strings.Contains(subrole, "web") || strings.Contains(subrole, "contenteditable") {
		return true
	}

	bundle := strings.ToLower(strings.TrimSpace(target.BundleID))
	if bundle != "" {
		for _, pattern := range preferPasteBundlePatterns {
			if strings.Contains(bundle, pattern) {
				return true
			}
		}
	}
	return false
}

// pasteboardTypesLossless 判定剪贴板类型表面是否可无损备份：空或全部为纯文本别名时为真。
// 注意单条纯文本也会上报 utf8 与 NSStringPboardType 两个别名，故需由 backupLossless
// 再逐别名读取比对内容：别名内容不一致即多条不同文本，只备份一条会丢数据，必须拒绝。
func pasteboardTypesLossless(types []string) bool {
	for _, t := range types {
		switch strings.TrimSpace(t) {
		case "public.utf8-plain-text", "NSStringPboardType", "public.utf16-plain-text":
			continue
		default:
			return false
		}
	}
	return true
}

// readStringForType 读取指定剪贴板类型的字符串内容与版本（内部）。
func (h *pasteboardHandle) readStringForType(typeName string) (string, int64, bool) {
	if h == nil || h.ptr == nil {
		return "", -1, false
	}
	cType := C.CString(typeName)
	defer C.free(unsafe.Pointer(cType))
	var count C.NSInteger
	cStr := C.voxkite_pb_read_string_for_type(h.ptr, cType, &count)
	if cStr == nil {
		return "", int64(count), false
	}
	defer C.free(unsafe.Pointer(cStr))
	return C.GoString(cStr), int64(count), true
}

// pasteboardHandle 封装系统通用或隔离命名剪贴板句柄（引用由本类型 release 配平）。
type pasteboardHandle struct {
	ptr      unsafe.Pointer
	isolated bool
}

func generalPasteboardHandle() *pasteboardHandle {
	return &pasteboardHandle{ptr: C.voxkite_pb_general_handle()}
}

func newIsolatedPasteboardHandle() (*pasteboardHandle, error) {
	ptr := C.voxkite_pb_create_isolated()
	if ptr == nil {
		return nil, fmt.Errorf("create isolated pasteboard failed")
	}
	return &pasteboardHandle{ptr: ptr, isolated: true}, nil
}

func (h *pasteboardHandle) release() {
	if h == nil || h.ptr == nil {
		return
	}
	clearFirst := C.int(0)
	if h.isolated {
		clearFirst = 1
	}
	C.voxkite_pb_release_handle(h.ptr, clearFirst)
	h.ptr = nil
}

func (h *pasteboardHandle) types() []string {
	if h == nil || h.ptr == nil {
		return nil
	}
	joined := C.voxkite_pb_types_for(h.ptr)
	if joined == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(joined))
	s := C.GoString(joined)
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	out := parts[:0]
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (h *pasteboardHandle) changeCount() int64 {
	if h == nil || h.ptr == nil {
		return -1
	}
	return int64(C.voxkite_pb_change_count_for(h.ptr))
}

func (h *pasteboardHandle) readString() (string, int64, bool) {
	if h == nil || h.ptr == nil {
		return "", -1, false
	}
	var count C.NSInteger
	cStr := C.voxkite_pb_read_string_for(h.ptr, &count)
	if cStr == nil {
		return "", int64(count), false
	}
	defer C.free(unsafe.Pointer(cStr))
	return C.GoString(cStr), int64(count), true
}

// backupLossless 在类型可无损备份时返回纯文本备份及版本；复杂格式、备份期间版本变化、
// 或有纯文本类型却读不到内容（有类型读取失败）时返回 lossless=false，调用方必须拒绝写入。
func (h *pasteboardHandle) backupLossless() (backup string, had bool, count int64, lossless bool) {
	if h == nil || h.ptr == nil {
		return "", false, -1, false
	}
	countBefore := h.changeCount()
	if C.voxkite_pb_single_or_empty(h.ptr) != 1 {
		return "", false, countBefore, false
	}
	types := h.types()
	if !pasteboardTypesLossless(types) {
		return "", false, countBefore, false
	}
	text, countAfterRead, hadText := h.readString()
	if countAfterRead != countBefore {
		return "", false, countBefore, false
	}
	if len(types) > 0 && !hadText {
		return "", false, countBefore, false
	}
	if hadText {
		// 逐纯文本别名比对：任一别名内容不同/不可读即多条不同文本，备份一条会丢其他内容。
		seen := map[string]bool{}
		for _, ty := range types {
			ty = strings.TrimSpace(ty)
			if seen[ty] {
				continue
			}
			seen[ty] = true
			other, otherCount, otherHad := h.readStringForType(ty)
			if !otherHad || other != text || otherCount != countBefore {
				return "", false, countBefore, false
			}
		}
	}
	return text, hadText, countBefore, h.changeCount() == countBefore
}

// writeStringVerified 仅当剪贴板版本仍等于 expected（备份时版本）时才清空并写入，
// 版本已变化绝不触碰；写入后回读校验内容与版本一致，全部通过才报告成功。
// 返回 wrote=false 表示根本未写入（版本变化/句柄无效），调用方不得据此恢复备份。
func (h *pasteboardHandle) writeStringVerified(text string, expectedCount int64) (count int64, wrote bool, ok bool) {
	if h == nil || h.ptr == nil {
		return -1, false, false
	}
	cText := C.CString(text)
	defer C.free(unsafe.Pointer(cText))
	var afterWrite C.NSInteger
	res := C.voxkite_pb_write_if_version(h.ptr, C.NSInteger(expectedCount), cText, &afterWrite)
	if res == 0 {
		return int64(afterWrite), false, false
	}
	if res != 1 {
		return int64(afterWrite), true, false
	}
	readback, readCount, had := h.readString()
	return int64(afterWrite), true, had && readback == text && readCount == int64(afterWrite)
}

// writeStringUnconditional 无条件写入并回读校验：仅供隔离剪贴板测试模拟外部用户复制，
// 生产投递路径禁止使用（会绕过版本保护）。
func (h *pasteboardHandle) writeStringUnconditional(text string) (int64, bool) {
	if h == nil || h.ptr == nil {
		return -1, false
	}
	cText := C.CString(text)
	defer C.free(unsafe.Pointer(cText))
	var ok C.int
	afterWrite := C.voxkite_pb_write_string_for(h.ptr, cText, &ok)
	if ok != 1 {
		return int64(afterWrite), false
	}
	readback, readCount, had := h.readString()
	return int64(afterWrite), had && readback == text && readCount == int64(afterWrite)
}

// conditionalRestore 仅当仍拥有 expected 版本时恢复备份，绝不覆盖并发用户内容。
func (h *pasteboardHandle) conditionalRestore(expected int64, backup string, had bool) bool {
	if h == nil || h.ptr == nil {
		return false
	}
	var backupC *C.char
	if had {
		backupC = C.CString(backup)
		defer C.free(unsafe.Pointer(backupC))
	}
	hadInt := C.int(0)
	if had {
		hadInt = 1
	}
	return C.voxkite_pb_conditional_restore_for(h.ptr, C.NSInteger(expected), backupC, hadInt) == 1
}

func (h *pasteboardHandle) seedTwoItems() bool {
	return h.isolated && h.ptr != nil && C.voxkite_pb_seed_two_items(h.ptr) == 1
}

func (h *pasteboardHandle) setRawEntry(typeName string, value string) bool {
	if h == nil || h.ptr == nil {
		return false
	}
	cType := C.CString(typeName)
	defer C.free(unsafe.Pointer(cType))
	cValue := C.CString(value)
	defer C.free(unsafe.Pointer(cValue))
	return C.voxkite_pb_set_raw_entry(h.ptr, cType, cValue) == 1
}

type darwinTextDeliverer struct {
	mu           sync.Mutex
	focus        FocusInspector
	restoreDelay time.Duration
}

func (d *darwinTextDeliverer) effectiveRestoreDelay() time.Duration {
	if d.restoreDelay > 0 {
		return d.restoreDelay
	}
	return defaultPasteRestoreDelay
}

func safeUnicodeInput(text string) bool {
	return text != "" && utf8.ValidString(text) && utf8.RuneCountInString(text) <= 512 && strings.IndexFunc(text, unicode.IsControl) < 0
}

// Only a newly observed occurrence in the same verified editor confirms delivery.
func (d *darwinTextDeliverer) confirmInput(insp *darwinFocusInspector, target TargetInfo, text, method string, before int) DeliveryResult {
	result := DeliveryResult{Status: DeliveryStatusUnknown, Method: method, RetainedForCopy: true, Reason: "无法确认是否已输入，请检查输入框，避免重复粘贴"}
	if before < 0 {
		return result
	}
	for _, delay := range []time.Duration{0, 40 * time.Millisecond, 100 * time.Millisecond, 160 * time.Millisecond} {
		time.Sleep(delay)
		v, err := d.focus.VerifyTarget(target)
		if err != nil || !v.Valid || v.Blocked {
			break
		}
		if insp.occurrences(text) > before {
			return DeliveryResult{Status: DeliveryStatusDelivered, Method: method}
		}
	}
	return result
}

func (d *darwinTextDeliverer) typeUnicode(insp *darwinFocusInspector, target TargetInfo, text string, before int) DeliveryResult {
	sent := false
	for _, r := range text {
		v, e := d.focus.VerifyTarget(target)
		if e != nil || !v.Valid || v.Blocked || C.vkTypeRune(C.int(target.PID), C.uint(r)) == 0 {
			if sent {
				return DeliveryResult{Status: DeliveryStatusUnknown, Method: "unicode", RetainedForCopy: true, Reason: "输入中断，请检查已输入的部分"}
			}
			return DeliveryResult{Status: DeliveryStatusBlocked, Method: "none", RetainedForCopy: true, Reason: "输入位置已切换"}
		}
		sent = true
	}
	return d.confirmInput(insp, target, text, "unicode", before)
}

func (d *darwinTextDeliverer) Deliver(target TargetInfo, text string, strategy DeliveryStrategy) DeliveryResult {
	d.mu.Lock()
	defer d.mu.Unlock()
	if strings.TrimSpace(text) == "" {
		return DeliveryResult{
			Status:          DeliveryStatusBlocked,
			Method:          "none",
			Reason:          "识别文本为空，无需投递",
			RetainedForCopy: false,
		}
	}

	// 本次投递尝试（成功/受阻/未知）结束后释放起始元素绑定，禁止跨会话复用同一引用。
	insp, hasInsp := d.focus.(*darwinFocusInspector)
	if hasInsp {
		defer insp.releaseCapturedTarget()
	}

	// 投递前强制复核同一元素、同一窗口、可编辑与非敏感属性
	verify, err := d.focus.VerifyTarget(target)
	if err != nil || !verify.Valid || verify.Blocked {
		reason := verify.Reason
		if reason == "" && err != nil {
			reason = err.Error()
		}
		return DeliveryResult{
			Status:          DeliveryStatusBlocked,
			Method:          "none",
			Reason:          reason,
			RetainedForCopy: true,
		}
	}

	if hasInsp && target.PID == os.Getpid() {
		insp.mu.Lock()
		id := insp.localID
		insp.mu.Unlock()
		if id != "" {
			switch localEditor("insert", id, text) {
			case 1:
				return DeliveryResult{Status: DeliveryStatusDelivered, Method: "local_editor"}
			case 0:
				return DeliveryResult{Status: DeliveryStatusBlocked, Reason: "输入位置已切换", RetainedForCopy: true}
			default:
				return DeliveryResult{Status: DeliveryStatusUnknown, Reason: "无法确认是否已输入", RetainedForCopy: true}
			}
		}
	}
	if strategy == "" {
		strategy = DeliveryStrategyAuto
	}

	// 1. 若策略允许且目标不属于已知 AX 假成功应用/元素，在起始保留的同一元素上执行一次原生插入。
	before := -1
	if hasInsp {
		before = insp.occurrences(text)
	}
	skipAXInsert := strategy == DeliveryStrategyAuto && shouldPreferPasteDelivery(verify.Current)
	if (strategy == DeliveryStrategyAuto && !skipAXInsert) || strategy == DeliveryStrategyAXOnly {
		if !hasInsp {
			return DeliveryResult{
				Status:          DeliveryStatusBlocked,
				Method:          "none",
				Reason:          "无法证明起始绑定元素，已保留结果供手动复制",
				RetainedForCopy: true,
			}
		}
		axRes := insp.insertIntoCapturedElement(text)
		if axRes == 1 {
			return d.confirmInput(insp, target, text, "ax_insert", before)
		}
		if axRes == -1 || strategy == DeliveryStrategyAXOnly {
			return DeliveryResult{
				Status:          DeliveryStatusUnknown,
				Method:          "ax_insert",
				Reason:          "原生辅助文本插入结果未知或不可写，已保留结果供手动复制（不自动重试）",
				RetainedForCopy: true,
			}
		}
		// axRes==0 表示同一元素当前不可写：Auto 策略可进入粘贴回退，但粘贴前仍要复核同一元素。
	}

	// 2. 条件剪贴板粘贴回退：仅当现有内容可无损备份（纯文本/空）时才写剪贴板；
	// 复杂格式直接拒绝，不触碰用户剪贴板。
	pb := generalPasteboardHandle()
	defer pb.release()
	backup, hadBackup, backupCount, lossless := pb.backupLossless()
	if !lossless {
		// Rich clipboard stays untouched. Limit direct typing to verified text controls.
		if hasInsp && strategy == DeliveryStrategyAuto && skipAXInsert && safeUnicodeInput(text) &&
			(target.ElementRole == "AXTextArea" || target.ElementRole == "AXTextField") {
			return d.typeUnicode(insp, target, text, before)
		}
		return DeliveryResult{
			Status:          DeliveryStatusBlocked,
			Method:          "none",
			Reason:          "当前剪贴板包含富文本/图片/文件等不可无损备份内容，已拒绝自动粘贴并保留文本供手动复制",
			RetainedForCopy: true,
		}
	}
	afterWriteCount, wrote, writeOK := pb.writeStringVerified(text, backupCount)
	if !writeOK {
		// 仅当确实写入过（写失败清了内容）才条件恢复；版本变化未写入时绝不触碰用户新复制。
		restored := false
		if wrote {
			restored = pb.conditionalRestore(afterWriteCount, backup, hadBackup)
		}
		return DeliveryResult{
			Status:            DeliveryStatusFailed,
			Method:            "paste",
			Reason:            "写入临时粘贴内容失败或回读校验不一致，已尝试条件恢复",
			ClipboardRestored: restored,
			RetainedForCopy:   true,
		}
	}

	// 发送粘贴前：同时复核同一元素与剪贴板版本仍为本会话写入的版本。
	verifyBeforePaste, verr := d.focus.VerifyTarget(target)
	if verr != nil || !verifyBeforePaste.Valid || verifyBeforePaste.Blocked {
		restored := pb.conditionalRestore(afterWriteCount, backup, hadBackup)
		reason := verifyBeforePaste.Reason
		if reason == "" && verr != nil {
			reason = verr.Error()
		}
		return DeliveryResult{
			Status:            DeliveryStatusBlocked,
			Method:            "none",
			Reason:            reason,
			ClipboardRestored: restored,
			RetainedForCopy:   true,
		}
	}
	if pb.changeCount() != afterWriteCount {
		// 版本已被并发改写：不恢复、不覆盖、不发送粘贴。
		return DeliveryResult{
			Status:          DeliveryStatusBlocked,
			Method:          "none",
			Reason:          "写入粘贴内容后剪贴板版本已变化，已放弃自动粘贴并保留文本供手动复制",
			RetainedForCopy: true,
		}
	}

	if C.voxkite_send_cmd_v() == 0 {
		restored := pb.conditionalRestore(afterWriteCount, backup, hadBackup)
		return DeliveryResult{
			Status:            DeliveryStatusFailed,
			Method:            "paste",
			Reason:            "发送粘贴按键事件失败",
			ClipboardRestored: restored,
			RetainedForCopy:   true,
		}
	}

	// 等待目标应用消费剪贴板，然后仅在仍拥有写入版本时条件恢复备份。
	time.Sleep(d.effectiveRestoreDelay())
	restored := pb.conditionalRestore(afterWriteCount, backup, hadBackup)

	if hasInsp {
		result := d.confirmInput(insp, target, text, "paste", before)
		result.ClipboardRestored = restored
		return result
	}
	return DeliveryResult{Status: DeliveryStatusUnknown, Method: "paste", ClipboardRestored: restored, RetainedForCopy: true, Reason: "无法确认是否已输入"}
}

// HudWindow 的真实 NSPanel 实现见 hud_darwin.go。

// ---------- 原生能力实测探针（供 D06 实机验收测试调用） ----------

// PasteboardProbeResult 描述 NSPasteboard.changeCount 条件恢复实测结果。
type PasteboardProbeResult struct {
	ChangeBefore         int64
	ChangeAfterWrite     int64
	ChangeAfterRestore   int64
	Restored             bool
	PreservedUserContent bool
}

// ProbePasteboardConditionalRestore 实测剪贴板写入、changeCount 递增及条件恢复（含外部修改不覆盖路径）。
func ProbePasteboardConditionalRestore(simulateConcurrentUserCopy bool) PasteboardProbeResult {
	pb, err := newIsolatedPasteboardHandle()
	if err != nil {
		return PasteboardProbeResult{}
	}
	defer pb.release()
	before, ok := pb.writeStringUnconditional("original")
	if !ok {
		return PasteboardProbeResult{}
	}
	after, _, ok := pb.writeStringVerified("__voxkite_probe_text__", before)
	if !ok {
		return PasteboardProbeResult{}
	}
	if simulateConcurrentUserCopy {
		if _, ok := pb.writeStringUnconditional("__user_new_copy__"); !ok {
			return PasteboardProbeResult{}
		}
	}
	restored := pb.conditionalRestore(after, "original", true)
	text, count, read := pb.readString()
	return PasteboardProbeResult{ChangeBefore: before, ChangeAfterWrite: after, ChangeAfterRestore: count, Restored: restored && read && text == "original", PreservedUserContent: simulateConcurrentUserCopy && read && text == "__user_new_copy__"}
}

// PanelProbeResult 描述 NSPanel 非抢焦点实测结果。
type PanelProbeResult struct {
	NonActivating      bool
	FloatingLevel      bool
	CanJoinAllSpaces   bool
	FrontmostPIDBefore int
	FrontmostPIDAfter  int
}

// ProbePermissions 探测当前进程的辅助功能与输入监听授权状态。
func ProbePermissions() PermissionProbe {
	var ax, listen C.int
	C.voxkite_probe_permissions(&ax, &listen)
	return PermissionProbe{
		Accessibility:   ax == 1,
		InputMonitoring: listen == 1,
	}
}

// ProbeNonActivatingPanel 实测 NSPanel 非抢焦点属性与前台应用焦点不变。
func ProbeNonActivatingPanel() PanelProbeResult {
	raw := C.voxkite_probe_nonactivating_panel()
	return PanelProbeResult{
		NonActivating:      raw.nonActivating == 1,
		FloatingLevel:      raw.floatingLevel == 1,
		CanJoinAllSpaces:   raw.canJoinAllSpaces == 1,
		FrontmostPIDBefore: int(raw.frontmostPIDBefore),
		FrontmostPIDAfter:  int(raw.frontmostPIDAfter),
	}
}
