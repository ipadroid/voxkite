//go:build !darwin

package preferences

import (
	"fmt"
	"runtime"
	"time"
)

// StubPermissionChecker 为非 macOS 平台提供权限检查兜底与白名单校验。
type StubPermissionChecker struct{}

// NewPermissionChecker 创建当前平台的权限检查器。
func NewPermissionChecker() PermissionChecker {
	return &StubPermissionChecker{}
}

func (c *StubPermissionChecker) CheckMicrophone() PermissionStatus {
	return PermissionStatus{
		Kind:        PermissionMicrophone,
		State:       StateUnknown,
		Granted:     false,
		CanPrompt:   false,
		Description: "当前平台未实现原生麦克风 TCC 探针。",
	}
}

func (c *StubPermissionChecker) CheckAccessibility() PermissionStatus {
	return PermissionStatus{
		Kind:        PermissionAccessibility,
		State:       StateUnknown,
		Granted:     false,
		CanPrompt:   false,
		Description: "当前平台未实现辅助功能权限探针。",
	}
}

func (c *StubPermissionChecker) CheckInputMonitoring() PermissionStatus {
	return PermissionStatus{
		Kind:        PermissionInputMonitoring,
		State:       StateUnknown,
		Granted:     false,
		CanPrompt:   false,
		Description: "当前平台未实现输入监听权限探针。",
	}
}

func (c *StubPermissionChecker) CheckAll() PermissionSummary {
	return PermissionSummary{
		Microphone:      c.CheckMicrophone(),
		Accessibility:   c.CheckAccessibility(),
		InputMonitoring: c.CheckInputMonitoring(),
		Platform:        runtime.GOOS + "/" + runtime.GOARCH,
		CheckedAt:       time.Now().UTC(),
	}
}

func (c *StubPermissionChecker) OpenSettings(kind PermissionKind) error {
	return fmt.Errorf("%w: 当前平台不支持打开系统设置 (%s)", ErrForbiddenURL, kind)
}
