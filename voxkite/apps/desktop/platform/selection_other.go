//go:build !darwin || !cgo

package platform

import (
	"errors"
	"os"
	"time"
)

// 本文件是非 macOS/CGO 构建的选区读取桩：纯映射逻辑（状态码、错误、目标构造）
// 与 darwin 实现保持一致，真实读取恒以 ErrSelectionUnverified 明确拒绝。

// 选区读取状态码（与 selection_darwin.go 一一对应）。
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

// 角色/受保护属性三态判定（与 selection_darwin.go 对应）。
const (
	selectionSecurityUnverifiable = -1
	selectionSecuritySafe         = 0
	selectionSecuritySecure       = 1
)

// AX 可选属性“不存在”类错误码（与 selection_darwin.go 一致）。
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

// selectionSnapshot 是选区快照的 Go 镜像（纯映射逻辑可隔离测试，不触真实选区）。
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

// SelectionReader 读取前台应用的可信 AX 选区（非 darwin/CGO 构建无实现）。
type SelectionReader struct {
	ownPID int
}

// NewSelectionReader 构造选区读取器（自身 PID 用于拒绝主窗口选区）。
func NewSelectionReader() *SelectionReader {
	return &SelectionReader{ownPID: os.Getpid()}
}

// ReadSelectedText 在本平台无可信读取实现，明确返回不可验证错误。
func (r *SelectionReader) ReadSelectedText(maxBytes int) (string, TargetInfo, error) {
	return "", TargetInfo{}, ErrSelectionUnverified
}
