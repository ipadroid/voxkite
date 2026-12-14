//go:build darwin

package preferences

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework AVFoundation -framework Foundation -framework ApplicationServices -framework CoreGraphics

#import <AVFoundation/AVFoundation.h>
#import <ApplicationServices/ApplicationServices.h>
#import <CoreGraphics/CoreGraphics.h>

// 返回麦克风 TCC 授权状态：0=not_determined, 1=restricted, 2=denied, 3=authorized
static int voxkite_mic_auth_status(void) {
	AVAuthorizationStatus status = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
	switch (status) {
		case AVAuthorizationStatusNotDetermined:
			return 0;
		case AVAuthorizationStatusRestricted:
			return 1;
		case AVAuthorizationStatusDenied:
			return 2;
		case AVAuthorizationStatusAuthorized:
			return 3;
		default:
			return -1;
	}
}

static int voxkite_ax_is_trusted(void) {
	return AXIsProcessTrusted() ? 1 : 0;
}

static int voxkite_listen_event_access(void) {
	return CGPreflightListenEventAccess() ? 1 : 0;
}

// 触发系统麦克风权限弹窗（仅在未决定状态时弹窗并将 App 注册进 TCC 列表）
static void voxkite_request_mic_access(void) {
	AVAuthorizationStatus status = [AVCaptureDevice authorizationStatusForMediaType:AVMediaTypeAudio];
	if (status == AVAuthorizationStatusNotDetermined) {
		[AVCaptureDevice requestAccessForMediaType:AVMediaTypeAudio completionHandler:^(BOOL granted) {
			(void)granted;
		}];
	}
}

// 触发系统辅助功能授权提示并将 App 自动注册进「隐私与安全性 -> 辅助功能」列表
static void voxkite_prompt_ax_trust(void) {
	NSDictionary *opts = @{ (__bridge id)kAXTrustedCheckOptionPrompt : @YES };
	AXIsProcessTrustedWithOptions((__bridge CFDictionaryRef)opts);
}

// 触发系统输入监听授权提示并将 App 自动注册进「隐私与安全性 -> 输入监听」列表
static void voxkite_request_listen_event_access(void) {
	CGRequestListenEventAccess();
}
*/
import "C"

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// 受控的系统设置白名单 URL，严禁打开任意外部或未授权 URI。
var allowedSettingsURLs = map[PermissionKind]string{
	PermissionMicrophone:      "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone",
	PermissionAccessibility:   "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility",
	PermissionInputMonitoring: "x-apple.systempreferences:com.apple.preference.security?Privacy_ListenEvent",
}

// DarwinPermissionChecker 实现 macOS 原生 TCC 权限实时探针与受控系统设置跳转。
type DarwinPermissionChecker struct {
	openCmd   func(url string) error
	promptCmd func(kind PermissionKind)
}

// NewPermissionChecker 创建当前平台的原生权限检查器。
func NewPermissionChecker() PermissionChecker {
	return &DarwinPermissionChecker{
		openCmd: func(url string) error {
			return exec.Command("open", url).Start()
		},
		promptCmd: triggerDarwinPermissionPrompt,
	}
}

func triggerDarwinPermissionPrompt(kind PermissionKind) {
	switch kind {
	case PermissionMicrophone:
		C.voxkite_request_mic_access()
	case PermissionAccessibility:
		C.voxkite_prompt_ax_trust()
	case PermissionInputMonitoring:
		C.voxkite_request_listen_event_access()
	}
}

// CheckMicrophone 检测 macOS 麦克风授权状态。
func (c *DarwinPermissionChecker) CheckMicrophone() PermissionStatus {
	raw := int(C.voxkite_mic_auth_status())
	state := StateUnknown
	canPrompt := false
	switch raw {
	case 0:
		state = StateNotDetermined
		canPrompt = true
	case 1:
		state = StateRestricted
	case 2:
		state = StateDenied
	case 3:
		state = StateGranted
	}
	return PermissionStatus{
		Kind:        PermissionMicrophone,
		State:       state,
		Granted:     state == StateGranted,
		CanPrompt:   canPrompt,
		Description: "用于实时语音识别与系统语音输入录音；仅在用户主动录音时采集音频。",
		SettingsURL: allowedSettingsURLs[PermissionMicrophone],
	}
}

// CheckAccessibility 检测 macOS 辅助功能（Accessibility）授权状态。
func (c *DarwinPermissionChecker) CheckAccessibility() PermissionStatus {
	trusted := int(C.voxkite_ax_is_trusted()) == 1
	state := StateDenied
	if trusted {
		state = StateGranted
	}
	return PermissionStatus{
		Kind:        PermissionAccessibility,
		State:       state,
		Granted:     trusted,
		CanPrompt:   !trusted,
		Description: "用于识别当前聚焦应用类型、安全输入字段（如密码框）拦截及跨应用文本投递。",
		SettingsURL: allowedSettingsURLs[PermissionAccessibility],
	}
}

// CheckInputMonitoring 检测 macOS 输入监听（Input Monitoring）授权状态。
func (c *DarwinPermissionChecker) CheckInputMonitoring() PermissionStatus {
	granted := int(C.voxkite_listen_event_access()) == 1
	state := StateDenied
	if granted {
		state = StateGranted
	}
	return PermissionStatus{
		Kind:        PermissionInputMonitoring,
		State:       state,
		Granted:     granted,
		CanPrompt:   !granted,
		Description: "用于监听全局按住说话（PTT）与切换式（Toggle）热键事件。",
		SettingsURL: allowedSettingsURLs[PermissionInputMonitoring],
	}
}

// CheckAll 汇总三项系统权限状态。
func (c *DarwinPermissionChecker) CheckAll() PermissionSummary {
	return PermissionSummary{
		Microphone:      c.CheckMicrophone(),
		Accessibility:   c.CheckAccessibility(),
		InputMonitoring: c.CheckInputMonitoring(),
		Platform:        runtime.GOOS + "/" + runtime.GOARCH,
		CheckedAt:       time.Now().UTC(),
	}
}

// OpenSettings 仅允许打开白名单中的 macOS 系统隐私设置面板，
// 并在打开前主动触发对应原生权限注册弹窗，确保 App 自动出现在系统设置列表中。
func (c *DarwinPermissionChecker) OpenSettings(kind PermissionKind) error {
	url, ok := ResolveAllowedSettingsURL(kind)
	if !ok {
		return fmt.Errorf("%w: 不支持的权限设置类型 %q", ErrForbiddenURL, kind)
	}
	if c.promptCmd != nil {
		c.promptCmd(kind)
	}
	if c.openCmd == nil {
		return fmt.Errorf("open command not configured")
	}
	return c.openCmd(url)
}

// ResolveAllowedSettingsURL 校验并返回受控白名单 URL。
func ResolveAllowedSettingsURL(kind PermissionKind) (string, bool) {
	url, ok := allowedSettingsURLs[kind]
	if !ok {
		return "", false
	}
	if !strings.HasPrefix(url, "x-apple.systempreferences:com.apple.preference.security?Privacy_") {
		return "", false
	}
	return url, true
}
