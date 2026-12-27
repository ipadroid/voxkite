package services

import (
	"errors"
	"strings"
	"sync"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

// PerformanceApplier 将已保存的性能偏好真实应用到运行时（空闲秒数/开关与常驻优先级）。
// 返回错误时偏好服务回滚已存偏好，调用方可以同值重试。
type PerformanceApplier func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error

// PreferenceService 向前端与 D02/D06/D07 暴露统一的设置、个人词典、可选本地历史与系统权限接口。
type PreferenceService struct {
	runtime *RuntimeService
	mgr     *preferences.Manager
	checker preferences.PermissionChecker

	// perfApplier 在启动时由生命周期接线到 RuntimeService；未接线时仅持久化不应用（单测/嵌入场景）。
	perfApplier PerformanceApplier

	applierMu       sync.RWMutex
	textModeApplier func(mode string)
}

// setTextModeApplier 注册默认文字模式变更回调（内部使用，不向 Wails 暴露），
// 仅在 SavePreferences 事务成功后触发。
func (s *PreferenceService) setTextModeApplier(fn func(mode string)) {
	if s == nil {
		return
	}
	s.applierMu.Lock()
	s.textModeApplier = fn
	s.applierMu.Unlock()
}

// SetPerformanceApplier 注入性能应用回调（供 app 生命周期接线 RuntimeService）。
func (s *PreferenceService) SetPerformanceApplier(fn PerformanceApplier) {
	if s != nil {
		s.perfApplier = fn
	}
}

// NewPreferenceService 创建配置服务实例。
func NewPreferenceService(mgr *preferences.Manager, checker preferences.PermissionChecker) *PreferenceService {
	if checker == nil {
		checker = preferences.NewPermissionChecker()
	}
	return &PreferenceService{
		mgr:     mgr,
		checker: checker,
	}
}

// GetPreferences 获取当前桌面端配置。
func (s *PreferenceService) GetPreferences() (preferences.Preferences, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.Preferences{}, err
	}
	return s.mgr.GetPreferences(), nil
}

// SavePreferences 校验并原子保存配置；保存后经性能事务真实应用空闲卸载/常驻偏好，
// 应用失败（如 BUSY）回滚到保存前偏好并返回可见错误，调用方可以同值重试。
func (s *PreferenceService) SavePreferences(prefs preferences.Preferences) (preferences.Preferences, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.Preferences{}, err
	}
	prev := s.mgr.GetPreferences()
	if err := s.validateASRChoices(prev.Audio, prefs.Audio); err != nil {
		return preferences.Preferences{}, err
	}
	saved, err := s.mgr.SavePreferences(prefs)
	if err != nil {
		return preferences.Preferences{}, mapPreferenceError(err)
	}
	if s.perfApplier != nil {
		if applyErr := s.perfApplier(saved.Performance.Profile, saved.Performance.IdleUnloadEnabled, saved.Performance.IdleUnloadSeconds, saved.General.KeepModelsResident); applyErr != nil {
			if _, rollbackErr := s.mgr.SavePreferences(prev); rollbackErr != nil {
				return preferences.Preferences{}, withRollbackFailure(mapPreferenceError(applyErr), mapPreferenceError(rollbackErr))
			}
			return preferences.Preferences{}, mapPreferenceError(applyErr)
		}
	}
	s.applierMu.RLock()
	fn := s.textModeApplier
	s.applierMu.RUnlock()
	if fn != nil {
		fn(saved.TextProcessing.DefaultMode)
	}
	return saved, nil
}

// savePreferencesInternal 仅持久化不触发性能应用，供 RuntimeService 内部回滚与迁移路径使用（防递归）。
func (s *PreferenceService) savePreferencesInternal(prefs preferences.Preferences) (preferences.Preferences, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.Preferences{}, err
	}
	saved, err := s.mgr.SavePreferences(prefs)
	if err != nil {
		return preferences.Preferences{}, mapPreferenceError(err)
	}
	return saved, nil
}

// ListTerms 按查询关键词列出个人词典条目。
func (s *PreferenceService) ListTerms(query string) ([]preferences.VocabularyTerm, error) {
	if err := s.ensureReady(); err != nil {
		return nil, err
	}
	return s.mgr.ListTerms(query), nil
}

// UpsertTerm 新增或更新个人词典条目。
func (s *PreferenceService) UpsertTerm(term preferences.VocabularyTerm) (preferences.VocabularyTerm, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.VocabularyTerm{}, err
	}
	saved, err := s.mgr.UpsertTerm(term)
	if err != nil {
		return preferences.VocabularyTerm{}, mapPreferenceError(err)
	}
	return saved, nil
}

// DeleteTerm 删除个人词典条目。
func (s *PreferenceService) DeleteTerm(id string) error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	if err := s.mgr.DeleteTerm(id); err != nil {
		return mapPreferenceError(err)
	}
	return nil
}

// ToggleTerm 启用或停用个人词典条目。
func (s *PreferenceService) ToggleTerm(id string, enabled bool) (preferences.VocabularyTerm, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.VocabularyTerm{}, err
	}
	updated, err := s.mgr.ToggleTerm(id, enabled)
	if err != nil {
		return preferences.VocabularyTerm{}, mapPreferenceError(err)
	}
	return updated, nil
}

// ApplyEnabledTerms 使用已启用词典规则处理文本，供 D05/D06 实时生效。
func (s *PreferenceService) ApplyEnabledTerms(text string, scope string) (string, error) {
	if err := s.ensureReady(); err != nil {
		return "", err
	}
	out, _ := s.mgr.ApplyEnabledTerms(text, scope)
	return out, nil
}

// ExportVocabularyRules 导出当前所有已启用的词典规则。
func (s *PreferenceService) ExportVocabularyRules() []preferences.VocabRule {
	if s == nil || s.mgr == nil {
		return nil
	}
	return s.mgr.ExportVocabularyRules()
}

// GetHistoryConfig 获取可选本地历史配置。
func (s *PreferenceService) GetHistoryConfig() (preferences.HistoryConfig, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.HistoryConfig{}, err
	}
	return s.mgr.GetHistoryConfig(), nil
}

// SetHistoryEnabled 切换本地历史记录开关，clearExisting 为 true 时同时清空历史。
func (s *PreferenceService) SetHistoryEnabled(enabled bool, clearExisting bool) (preferences.HistoryConfig, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.HistoryConfig{}, err
	}
	cfg, err := s.mgr.SetHistoryEnabled(enabled, clearExisting)
	if err != nil {
		return preferences.HistoryConfig{}, mapPreferenceError(err)
	}
	return cfg, nil
}

// SetHistoryRetention 更新本地历史保留期与最大条数。
func (s *PreferenceService) SetHistoryRetention(retentionDays int, maxEntries int) (preferences.HistoryConfig, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.HistoryConfig{}, err
	}
	cfg, err := s.mgr.SetHistoryRetention(retentionDays, maxEntries)
	if err != nil {
		return preferences.HistoryConfig{}, mapPreferenceError(err)
	}
	return cfg, nil
}

// AppendHistory 记录本地文本历史；历史关闭时严格跳过不落盘。
func (s *PreferenceService) AppendHistory(req preferences.AppendHistoryRequest) (preferences.AppendHistoryResult, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.AppendHistoryResult{}, err
	}
	res, err := s.mgr.AppendHistory(req)
	if err != nil {
		return preferences.AppendHistoryResult{}, mapPreferenceError(err)
	}
	return res, nil
}

// SearchHistory 搜索本地历史记录；最近过期清理落盘失败时返回可见错误（不返回可能滞留的数据）。
func (s *PreferenceService) SearchHistory(query string) ([]preferences.HistoryItem, error) {
	if err := s.ensureReady(); err != nil {
		return nil, err
	}
	if err := s.mgr.HistoryCleanupError(); err != nil {
		return nil, mapPreferenceError(err)
	}
	return s.mgr.SearchHistory(query), nil
}

// DeleteHistoryItem 删除单条本地历史。
func (s *PreferenceService) DeleteHistoryItem(id string) error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	if err := s.mgr.DeleteHistoryItem(id); err != nil {
		return mapPreferenceError(err)
	}
	return nil
}

// ClearHistory 清空全部本地历史。
func (s *PreferenceService) ClearHistory() error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	if err := s.mgr.ClearHistory(); err != nil {
		return mapPreferenceError(err)
	}
	return nil
}

// GetPermissions 检测并返回真实系统权限状态。
func (s *PreferenceService) GetPermissions() preferences.PermissionSummary {
	if s == nil || s.checker == nil {
		return preferences.NewPermissionChecker().CheckAll()
	}
	return s.checker.CheckAll()
}

// OpenSystemPermissionSettings 通过受控白名单打开系统隐私设置面板。
func (s *PreferenceService) OpenSystemPermissionSettings(kind string) error {
	if s == nil || s.checker == nil {
		return &ServiceError{
			Code:    "PREFERENCE_NOT_READY",
			Message: "权限检查器尚未初始化",
		}
	}
	normKind := preferences.PermissionKind(strings.TrimSpace(kind))
	if err := s.checker.OpenSettings(normKind); err != nil {
		return mapPreferenceError(err)
	}
	return nil
}

func (s *PreferenceService) ensureReady() error {
	if s == nil || s.mgr == nil {
		return &ServiceError{
			Code:    "PREFERENCE_NOT_READY",
			Message: "配置管理器尚未初始化",
		}
	}
	return nil
}

func mapPreferenceError(err error) error {
	if err == nil {
		return nil
	}
	// 已结构化为 ServiceError 的错误（如性能事务 BUSY）原样保留码与可重试性。
	var svcErr *ServiceError
	if errors.As(err, &svcErr) {
		return svcErr
	}
	switch {
	case errors.Is(err, preferences.ErrInvalidArgument):
		return &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: err.Error(),
		}
	case errors.Is(err, preferences.ErrConflict):
		return &ServiceError{
			Code:    "CONFLICT",
			Message: err.Error(),
		}
	case errors.Is(err, preferences.ErrNotFound):
		return &ServiceError{
			Code:    "NOT_FOUND",
			Message: err.Error(),
		}
	case errors.Is(err, preferences.ErrForbiddenURL):
		return &ServiceError{
			Code:    "FORBIDDEN_URL",
			Message: err.Error(),
		}
	default:
		return &ServiceError{
			Code:      "STORAGE_ERROR",
			Message:   "本地配置存储操作失败",
			Retryable: true,
			Detail:    err.Error(),
		}
	}
}
