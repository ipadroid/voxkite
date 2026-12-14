package services

import (
	"sync"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

// ProfileService 向 Wails 前端暴露应用 Profile 配置与安全解析服务。
type ProfileService struct {
	mu      sync.RWMutex
	manager *preferences.ProfileManager
	focus   platform.FocusInspector
}

// NewProfileService 构造 ProfileService 实例。
func NewProfileService(manager *preferences.ProfileManager, focus platform.FocusInspector) *ProfileService {
	return &ProfileService{
		manager: manager,
		focus:   focus,
	}
}

// ListProfiles 返回所有应用 Profile 规则。
func (s *ProfileService) ListProfiles() ([]preferences.AppProfile, error) {
	if s.manager == nil {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "应用 Profile 存储未初始化"}
	}
	return s.manager.ListProfiles(), nil
}

// UpsertProfile 新增或更新应用 Profile 规则。
func (s *ProfileService) UpsertProfile(profile preferences.AppProfile) (preferences.AppProfile, error) {
	if s.manager == nil {
		return preferences.AppProfile{}, &ServiceError{Code: "UNAVAILABLE", Message: "应用 Profile 存储未初始化"}
	}
	res, err := s.manager.UpsertProfile(profile)
	if err != nil {
		return preferences.AppProfile{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: err.Error()}
	}
	return res, nil
}

// DeleteProfile 删除指定 ID 的应用 Profile 规则。
func (s *ProfileService) DeleteProfile(id string) error {
	if s.manager == nil {
		return &ServiceError{Code: "UNAVAILABLE", Message: "应用 Profile 存储未初始化"}
	}
	if err := s.manager.DeleteProfile(id); err != nil {
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: err.Error()}
	}
	return nil
}

// ToggleProfile 切换指定 ID 的应用 Profile 启停状态。
func (s *ProfileService) ToggleProfile(id string, enabled bool) (preferences.AppProfile, error) {
	if s.manager == nil {
		return preferences.AppProfile{}, &ServiceError{Code: "UNAVAILABLE", Message: "应用 Profile 存储未初始化"}
	}
	res, err := s.manager.ToggleProfile(id, enabled)
	if err != nil {
		return preferences.AppProfile{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: err.Error()}
	}
	return res, nil
}

// ResolveProfile 根据传入目标解析生效的应用 Profile（未命中/异常/密码框一律强制回退 fast）。
func (s *ProfileService) ResolveProfile(target platform.TargetInfo) preferences.ResolvedProfile {
	if s.manager == nil {
		return preferences.ResolvedProfile{
			Matched:        false,
			AppName:        target.AppName,
			BundleID:       target.BundleID,
			TextMode:       "fast",
			UsesLLM:        false,
			FallbackReason: "profile_manager_unavailable",
		}
	}
	return s.manager.ResolveProfile(target)
}

// ResolveActiveTarget 读取当前前台目标并安全解析生效的应用 Profile。
// 若平台焦点探测失败或未提供 FocusInspector，一律安全回退默认 fast 模式。
func (s *ProfileService) ResolveActiveTarget() preferences.ResolvedProfile {
	s.mu.RLock()
	focus := s.focus
	s.mu.RUnlock()

	if focus == nil {
		return preferences.ResolvedProfile{
			Matched:        false,
			TextMode:       "fast",
			UsesLLM:        false,
			FallbackReason: preferences.FallbackReasonUnverifiedTarget,
		}
	}
	target, err := focus.CaptureTarget()
	if err != nil {
		return preferences.ResolvedProfile{
			Matched:        false,
			TextMode:       "fast",
			UsesLLM:        false,
			FallbackReason: preferences.FallbackReasonUnverifiedTarget,
		}
	}
	return s.ResolveProfile(target)
}
