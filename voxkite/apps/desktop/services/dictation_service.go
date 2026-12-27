package services

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

// HotkeyUpdateRequest 描述前端更新语音输入热键与 HUD 偏好的请求。
type HotkeyUpdateRequest struct {
	PTTHotkey     string `json:"pttHotkey"`
	ToggleHotkey  string `json:"toggleHotkey"`
	PTTEnabled    bool   `json:"pttEnabled"`
	ToggleEnabled bool   `json:"toggleEnabled"`
	ShowHUD       bool   `json:"showHud"`
	TextMode      string `json:"textMode,omitempty"`
}

// HotkeyUpdateResult 返回更新后的热键配置及冲突列表。
type HotkeyUpdateResult struct {
	Config    platform.HotkeyConfig     `json:"config"`
	Conflicts []platform.HotkeyConflict `json:"conflicts"`
	Saved     bool                      `json:"saved"`
	Active    bool                      `json:"active"`
	Warning   string                    `json:"warning,omitempty"`
}

// DictationConfigView 汇总 UI05 常规设置页所需的只读视图状态。
type DictationConfigView struct {
	VoiceCommandLanguage string                        `json:"voiceCommandLanguage"`
	VoiceCommands        string                        `json:"voiceCommands"`
	HUDStyle             string                        `json:"hudStyle"`
	Hotkey               platform.HotkeyConfig         `json:"hotkey"`
	TextMode             string                        `json:"textMode"`
	ShowHUD              bool                          `json:"showHud"`
	Conflicts            []platform.HotkeyConflict     `json:"conflicts"`
	Permissions          preferences.PermissionSummary `json:"permissions"`
	State                dictation.SessionSnapshot     `json:"state"`
}

// DictationService 向 Wails 前端暴露系统级语音输入服务（D00 契约 §4.1）。
type DictationService struct {
	speech  *SpeechService
	rewrite *RewriteService
	prefs   *PreferenceService
	adapter platform.Adapter
	coord   *dictation.Coordinator
	startup *dictationStartupCoordinator

	styleMu      sync.Mutex
	voiceWriteMu sync.Mutex
	wake         wakeController
	mu           sync.RWMutex
	emit         func(eventName string, payload any)
	lastResult   string
	hotkeyActive bool
	profileSvc   *ProfileService                // 可选：会话冻结与预览共用同一 Profile 解析
	sessionMap   map[string]dictationSessionRef // backendSessionID -> coordinator (sessionID, generation)
}

type dictationSessionRef struct {
	sessionID  string
	generation uint64
	mode       string
	backendGen uint64
}

// NewDictationService 创建 DictationService 实例并绑定单 Coordinator。
func NewDictationService(
	speechSvc *SpeechService,
	rewriteSvc *RewriteService,
	prefSvc *PreferenceService,
	adapter platform.Adapter,
) *DictationService {
	var rt *RuntimeService
	if speechSvc != nil {
		rt = speechSvc.runtime
	}
	if rt == nil && rewriteSvc != nil {
		rt = rewriteSvc.runtime
	}
	svc := &DictationService{
		wake:       wakeController{sessionOpen: wakeSessionOpen},
		speech:     speechSvc,
		rewrite:    rewriteSvc,
		prefs:      prefSvc,
		adapter:    adapter,
		startup:    newDictationStartupCoordinator(rt),
		sessionMap: make(map[string]dictationSessionRef),
	}

	cfg := dictation.DefaultConfig()
	if prefSvc != nil {
		if p, err := prefSvc.GetPreferences(); err == nil {
			svc.applyHUDStyle(p.Dictation.HUDStyle)
			cfg.TextMode = normalizeDictationMode(p.TextProcessing.DefaultMode)
			// 留空让 AudioService 在每次采集时使用当前选择，避免沿用启动时已拔出的设备。
			cfg.ShowHUD = p.Dictation.ShowHUD
			cfg.Hotkey = platform.HotkeyConfig{
				PTTHotkey:     p.Dictation.PTTHotkey,
				ToggleHotkey:  p.Dictation.ToggleHotkey,
				PTTEnabled:    p.Dictation.PTTEnabled,
				ToggleEnabled: p.Dictation.ToggleEnabled,
			}
		}
	}

	deps := dictation.Dependencies{
		VoiceCommands: svc.voiceCommands,
		VoicePhrases:  svc.voicePhrases,
		Hotkey:        adapter.Hotkey,
		Focus:         adapter.Focus,
		Deliverer:     adapter.Deliverer,
		HUD:           adapter.HUD,
		Speech:        &speechServiceAdapter{svc: svc},
		Rewrite:       &rewriteServiceAdapter{svc: rewriteSvc},
		Vocab:         &preferenceVocabAdapter{svc: prefSvc, runtime: rt},
		History:       &preferenceHistoryAdapter{svc: prefSvc},
		OnState:       svc.handleCoordinatorState,
	}
	svc.coord = dictation.NewCoordinator(deps, cfg)
	if prefSvc != nil {
		prefSvc.setTextModeApplier(func(mode string) {
			if svc.coord != nil {
				svc.coord.SetDefaultTextMode(mode)
			}
		})
	}
	if hud, ok := adapter.HUD.(interface{ SetPreviewCloseHandler(func()) }); ok {
		hud.SetPreviewCloseHandler(func() { svc.emitState(svc.coord.StateSnapshot()) })
	}
	return svc
}

// SetProfileService 接线应用 Profile 服务：Coordinator 会话在捕获可信目标后冻结本次 Profile，
// 预览与执行共用 ResolveFrozenTextMode 逻辑（命中规则优先；可信已识别应用无匹配规则时继承全局模式；不可信/无标识/安全字段/不可编辑强制 Fast）。
func (s *DictationService) SetProfileService(profileSvc *ProfileService) {
	s.mu.Lock()
	s.profileSvc = profileSvc
	s.mu.Unlock()
	if profileSvc != nil && s.coord != nil {
		s.coord.SetProfileResolver(&profileResolverAdapter{svc: profileSvc})
	}
}

// ConnectDictationLearning 仅在应用装配时绑定，避免将接线方法暴露为 Wails 服务方法。
func ConnectDictationLearning(s *DictationService, learningSvc *LearningService) {
	s.coord.SetLearningObserver(&deliveryLearningAdapter{svc: learningSvc})
}

// deliveryLearningAdapter 将 LearningService 适配为 Coordinator 内部学习观察接口。
type deliveryLearningAdapter struct {
	svc *LearningService
}

func (a *deliveryLearningAdapter) DeliveryLearningEnabled() bool {
	return a.svc.autoLearnEnabled()
}

func (a *deliveryLearningAdapter) DeliveryLearningEpoch() uint64 {
	return a.svc.deliveryLearningEpoch()
}

func (a *deliveryLearningAdapter) ObserveDeliveredDelivery(ctx dictation.DeliveredDeliveryContext) {
	a.svc.observeDeliveredDelivery(ctx)
}

func (a *deliveryLearningAdapter) CancelDeliveryObservation() {
	a.svc.cancelDeliveryObservation()
}

// profileResolverAdapter 将 ProfileService 的安全解析适配为 Coordinator 会话解析接口。
type profileResolverAdapter struct {
	svc *ProfileService
}

func (a *profileResolverAdapter) ResolveProfile(target platform.TargetInfo) dictation.SessionProfile {
	res := a.svc.ResolveProfile(target)
	return dictation.SessionProfile{
		Matched:        res.Matched,
		TextMode:       res.TextMode,
		Language:       res.Language,
		FallbackReason: res.FallbackReason,
	}
}

// frozenPreviewTextMode 以与正式会话相同的冻结逻辑计算预览模式（预览不启动会话、不调用 LLM）。
func (s *DictationService) frozenPreviewTextMode(globalMode string) string {
	s.mu.RLock()
	profileSvc := s.profileSvc
	s.mu.RUnlock()
	if profileSvc == nil {
		return normalizeDictationMode(globalMode)
	}
	profileSvc.mu.RLock()
	focus := profileSvc.focus
	profileSvc.mu.RUnlock()
	if focus == nil {
		mode, _, _, _ := dictation.ResolveFrozenTextMode(globalMode, platform.TargetInfo{}, platform.ErrTargetUnverified, dictation.SessionProfile{}, true)
		return mode
	}
	target, capErr := focus.CaptureTarget()
	if capErr != nil {
		mode, _, _, _ := dictation.ResolveFrozenTextMode(globalMode, target, capErr, dictation.SessionProfile{}, true)
		return mode
	}
	res := profileSvc.ResolveProfile(target)
	mode, _, _, _ := dictation.ResolveFrozenTextMode(globalMode, target, nil, dictation.SessionProfile{
		Matched: res.Matched, TextMode: res.TextMode, Language: res.Language, FallbackReason: res.FallbackReason,
	}, true)
	return mode
}

// SetEmitFunc 注册 Wails 事件总线推送回调（统一推送 EventDictationState）。
func (s *DictationService) SetEmitFunc(fn func(eventName string, payload any)) {
	s.mu.Lock()
	s.emit = fn
	s.mu.Unlock()
}

// StartHotkeyListener 启动全局热键监听；若缺少系统权限则降级为仅手动模式而不阻塞应用启动。
func (s *DictationService) StartHotkeyListener() error {
	err := s.coord.StartHotkeyLoop()
	s.mu.Lock()
	s.hotkeyActive = err == nil
	s.mu.Unlock()
	if err == nil && s.speech != nil && s.speech.audio != nil && s.prefs != nil {
		audioSvc := s.speech.audio
		if warm, ok := audioSvc.provider.(interface{ Warmup(string) error }); ok {
			go func() {
				if s.prefs.GetPermissions().Microphone.Granted {
					if timer, ok := audioSvc.provider.(interface{ SetIdleTimeout(time.Duration) }); ok {
						timer.SetIdleTimeout(10 * time.Minute)
					}
					// Optional handle preparation only. OpenCapture retries on demand.
					_ = warm.Warmup(audioSvc.GetSelectedInputDevice())
				}
			}()
		}
	}
	return err
}

// Close 停止热键监听并清理活跃听写会话。
func (s *DictationService) Close() error {
	s.voiceWriteMu.Lock()
	s.wake.closed = true
	s.stopWakeLocked()
	s.voiceWriteMu.Unlock()
	if s.coord != nil {
		return s.coord.Close()
	}
	return nil
}

// GetState 返回当前听写状态机权威快照。
func (s *DictationService) GetState() dictation.SessionSnapshot {
	return s.coord.StateSnapshot()
}

// GetConfig 返回 UI05 常规设置页所需的配置、冲突与系统权限状态。
func (s *DictationService) GetConfig() DictationConfigView {
	cfg := dictation.DefaultConfig()
	style := "capsule"
	commands := "off"
	language := preferences.DefaultVoiceCommandLanguage
	var perms preferences.PermissionSummary
	if s.prefs != nil {
		if p, err := s.prefs.GetPreferences(); err == nil {
			style = p.Dictation.HUDStyle
			commands = p.Dictation.VoiceCommands
			language = p.Dictation.VoiceCommandLanguage
			cfg.TextMode = normalizeDictationMode(p.TextProcessing.DefaultMode)
			cfg.ShowHUD = p.Dictation.ShowHUD
			cfg.Hotkey = platform.HotkeyConfig{
				PTTHotkey:     p.Dictation.PTTHotkey,
				ToggleHotkey:  p.Dictation.ToggleHotkey,
				PTTEnabled:    p.Dictation.PTTEnabled,
				ToggleEnabled: p.Dictation.ToggleEnabled,
			}
		}
		perms = s.prefs.GetPermissions()
	}

	return DictationConfigView{
		VoiceCommandLanguage: language,
		VoiceCommands:        commands,
		Hotkey:               cfg.Hotkey,
		TextMode:             cfg.TextMode,
		ShowHUD:              cfg.ShowHUD, HUDStyle: style,
		Conflicts:   platform.DetectHotkeyConflicts(cfg.Hotkey),
		Permissions: perms,
		State:       s.coord.StateSnapshot(),
	}
}

func (s *DictationService) applyHUDStyle(style string) {
	if hud, ok := s.adapter.HUD.(interface{ SetStyle(string) }); ok {
		hud.SetStyle(style)
	}
}

func (s *DictationService) voiceCommands() string {
	if s.prefs.ensureReady() != nil {
		return "off"
	}
	return s.prefs.mgr.GetPreferences().Dictation.VoiceCommands
}

// SetVoiceCommands changes the command language without registering hotkeys or starting audio.
func (s *DictationService) SetVoiceCommands(language string) error {
	s.voiceWriteMu.Lock()
	defer s.voiceWriteMu.Unlock()
	if err := s.prefs.ensureReady(); err != nil {
		return err
	}
	if err := s.prefs.mgr.SetVoiceCommands(language); err != nil {
		return mapPreferenceError(err)
	}
	if language == "off" && s.coord != nil {
		s.coord.DisableVoiceCommandsForCurrentSession()
	}
	if s.wake.cancel != nil || s.GetWakeStatus().Reason == "commands" {
		s.refreshWakeLocked()
	}
	return nil
}

// SetHUDStyle persists the selection independently of hotkey permissions.
func (s *DictationService) SetHUDStyle(style string) error {
	s.styleMu.Lock()
	defer s.styleMu.Unlock()
	if err := s.prefs.ensureReady(); err != nil {
		return err
	}
	if err := s.prefs.mgr.SetHUDStyle(style); err != nil {
		return mapPreferenceError(err)
	}
	s.applyHUDStyle(style)
	return nil
}

// CheckHotkeyConflicts 校验并返回热键冲突与系统保留警告。
func (s *DictationService) CheckHotkeyConflicts(cfg platform.HotkeyConfig) []platform.HotkeyConflict {
	return platform.DetectHotkeyConflicts(cfg)
}

// SetShortcutCapture 隔离或恢复全局快捷键触发（快捷键录入期间使用）。
// 仅内存隔离状态，不改持久偏好；活跃听写会话期间拒绝进入录入，带看门超时自动恢复。
func (s *DictationService) SetShortcutCapture(active bool) error {
	if s == nil || s.coord == nil {
		return &ServiceError{Code: "UNAVAILABLE", Message: "语音输入服务未初始化", Retryable: true}
	}
	if err := s.coord.SetShortcutCapture(active); err != nil {
		if errors.Is(err, dictation.ErrBusy) {
			if active {
				return &ServiceError{Code: "SHORTCUT_CAPTURE_BUSY", Message: "当前已有语音输入会话，无法录入快捷键", Retryable: true}
			}
			return &ServiceError{Code: "SHORTCUT_CAPTURE_BUSY", Message: "无法结束快捷键录入隔离", Retryable: true}
		}
		return &ServiceError{Code: "SHORTCUT_CAPTURE_FAILED", Message: err.Error(), Retryable: true}
	}
	return nil
}

// UpdateHotkey 校验、持久化热键配置并热更新全局热键监听。
func (s *DictationService) UpdateHotkey(req HotkeyUpdateRequest) (HotkeyUpdateResult, error) {
	hkCfg := platform.HotkeyConfig{
		PTTHotkey:     strings.TrimSpace(req.PTTHotkey),
		ToggleHotkey:  strings.TrimSpace(req.ToggleHotkey),
		PTTEnabled:    req.PTTEnabled,
		ToggleEnabled: req.ToggleEnabled,
	}
	conflicts := platform.DetectHotkeyConflicts(hkCfg)
	for _, c := range conflicts {
		if c.Severity == "error" {
			return HotkeyUpdateResult{
				Config:    hkCfg,
				Conflicts: conflicts,
				Saved:     false,
			}, &ServiceError{Code: "HOTKEY_CONFLICT", Message: c.Message}
		}
	}

	mode := normalizeDictationMode(req.TextMode)
	// 保存旧偏好快照：热键注册失败（常见于缺少输入监控权限）时必须恢复旧配置与旧键，
	// 绝不能只改落盘值却谎报已生效。
	var oldPrefs *preferences.Preferences
	var oldHotkey platform.HotkeyConfig
	if s.prefs != nil {
		p, err := s.prefs.GetPreferences()
		if err != nil {
			return HotkeyUpdateResult{}, err
		}
		oldCopy := p
		oldPrefs = &oldCopy
		oldHotkey = platform.HotkeyConfig{
			PTTHotkey:     p.Dictation.PTTHotkey,
			ToggleHotkey:  p.Dictation.ToggleHotkey,
			PTTEnabled:    p.Dictation.PTTEnabled,
			ToggleEnabled: p.Dictation.ToggleEnabled,
		}
		p.Dictation.PTTHotkey = hkCfg.PTTHotkey
		p.Dictation.ToggleHotkey = hkCfg.ToggleHotkey
		p.Dictation.PTTEnabled = hkCfg.PTTEnabled
		p.Dictation.ToggleEnabled = hkCfg.ToggleEnabled
		p.Dictation.ShowHUD = req.ShowHUD
		if strings.TrimSpace(req.TextMode) != "" {
			p.TextProcessing.DefaultMode = mode
		} else {
			mode = normalizeDictationMode(p.TextProcessing.DefaultMode)
		}
		if _, err := s.prefs.SavePreferences(p); err != nil {
			return HotkeyUpdateResult{}, err
		}
	}
	if s.prefs == nil {
		oldHotkey = s.coordStateHotkey()
	}

	coordCfg := dictation.DefaultConfig()
	coordCfg.Hotkey = hkCfg
	coordCfg.ShowHUD = req.ShowHUD
	coordCfg.TextMode = mode
	err := s.coord.UpdateConfig(coordCfg)
	if err != nil {
		// 注册失败：恢复旧偏好与旧协调器配置，返回旧键且 Saved/Active 均为 false。
		warning := err.Error() + "；已恢复为原快捷键配置"
		if s.prefs != nil && oldPrefs != nil {
			if _, rbErr := s.prefs.SavePreferences(*oldPrefs); rbErr != nil {
				warning += "；恢复原配置失败：" + rbErr.Error()
			}
		}
		oldCoordCfg := dictation.DefaultConfig()
		oldCoordCfg.Hotkey = oldHotkey
		if oldPrefs != nil {
			oldCoordCfg.ShowHUD = oldPrefs.Dictation.ShowHUD
			oldCoordCfg.TextMode = normalizeDictationMode(oldPrefs.TextProcessing.DefaultMode)
		}
		rollbackErr := s.coord.UpdateConfig(oldCoordCfg)
		active := rollbackErr == nil && s.coord.HotkeyLoopRunning()
		s.mu.Lock()
		s.hotkeyActive = active
		s.mu.Unlock()
		return HotkeyUpdateResult{
			Config:    oldHotkey,
			Conflicts: conflicts,
			Saved:     false,
			Active:    false,
			Warning:   warning,
		}, nil
	}

	active := s.coord.HotkeyLoopRunning()
	var warning string
	if !active {
		warning = "快捷键配置已保存，但全局快捷键监听未生效（可能缺少输入监控权限或尚未注册成功），当前只能使用页面内按钮"
	}

	s.mu.Lock()
	s.hotkeyActive = active
	s.mu.Unlock()

	return HotkeyUpdateResult{
		Config:    hkCfg,
		Conflicts: conflicts,
		Saved:     true,
		Active:    active,
		Warning:   warning,
	}, nil
}

// coordStateHotkey 读取协调器当前热键（无偏好服务时的回滚基线）。
func (s *DictationService) coordStateHotkey() platform.HotkeyConfig {
	if s.coord == nil {
		return platform.HotkeyConfig{PTTHotkey: "RightOption", ToggleHotkey: "Option+Space", PTTEnabled: true, ToggleEnabled: true}
	}
	return s.coord.HotkeyConfig()
}

// UpdateMode 切换系统语音输入的文本处理模式（默认 fast），不重注册热键或覆盖其他参数。
func (s *DictationService) UpdateMode(mode string) error {
	norm := normalizeDictationMode(mode)
	if s.prefs != nil {
		p, err := s.prefs.GetPreferences()
		if err != nil {
			return err
		}
		p.TextProcessing.DefaultMode = norm
		if _, err := s.prefs.SavePreferences(p); err != nil {
			return err
		}
		return nil
	}
	if s.coord != nil {
		s.coord.SetDefaultTextMode(norm)
	}
	return nil
}

// StartManual 手动启动一次语音输入会话（与 PTT/Toggle 严格互斥）。
func (s *DictationService) StartManual() (TaskRef, error) {
	if err := s.coord.StartManual(); err != nil {
		if errors.Is(err, dictation.ErrBusy) {
			return TaskRef{}, &ServiceError{Code: "BUSY", Message: "当前已有语音输入会话正在运行", Retryable: true}
		}
		return TaskRef{}, &ServiceError{Code: "DICTATION_START_FAILED", Message: err.Error(), Retryable: true}
	}
	snap := s.coord.StateSnapshot()
	return TaskRef{
		TaskID:    snap.SessionID,
		SessionID: snap.SessionID,
	}, nil
}

// StopManual 手动停止当前录音并执行收尾、文本处理与安全上屏。
func (s *DictationService) StopManual() (dictation.SessionSnapshot, error) {
	if err := s.coord.StopManual(); err != nil {
		if errors.Is(err, dictation.ErrNotActive) {
			return dictation.SessionSnapshot{}, &ServiceError{Code: "NOT_ACTIVE", Message: "当前没有活跃的语音输入会话"}
		}
		return dictation.SessionSnapshot{}, &ServiceError{Code: "DICTATION_STOP_FAILED", Message: err.Error()}
	}
	return s.coord.StateSnapshot(), nil
}

// Cancel 安全取消当前语音输入会话（任意未投递阶段）。
func (s *DictationService) Cancel() error {
	return s.coord.Cancel()
}

// CopyLastResult 返回最近一次保留的结果文本，供前端在投递受阻时显式复制。
func (s *DictationService) CopyLastResult() (string, error) {
	snap := s.coord.StateSnapshot()
	if strings.TrimSpace(snap.SelectedText) != "" {
		return snap.SelectedText, nil
	}
	s.mu.RLock()
	res := s.lastResult
	s.mu.RUnlock()
	if strings.TrimSpace(res) == "" {
		return "", &ServiceError{Code: "NOT_FOUND", Message: "暂无可复制的识别结果"}
	}
	return res, nil
}

// PreviewHUD 触发 HUD 指定状态预览（供 UI05 常规设置页使用，不启动真实录音）。
func (s *DictationService) PreviewHUD(state string) dictation.SessionSnapshot {
	st := dictation.State(strings.TrimSpace(strings.ToLower(state)))
	if st == "" {
		st = dictation.StateRecording
	}
	snap := dictation.SessionSnapshot{
		SessionID:   "hud-preview",
		Generation:  0,
		State:       st,
		TextMode:    s.frozenPreviewTextMode(s.GetConfig().TextMode),
		Level:       0.42,
		DurationMs:  2400,
		PartialText: "Voxkite 桌面端实时语音输入预览",
		CancelHint:  "按 Esc 取消",
		UpdatedAt:   time.Now(),
	}
	if st == dictation.StateFailed {
		snap.SelectedText = "目标应用已切换，请点击复制结果。"
		snap.DeliveryResult = platform.DeliveryResult{
			Status:          platform.DeliveryStatusBlocked,
			Method:          "none",
			Reason:          "前台窗口已切换，已拦截自动上屏",
			RetainedForCopy: true,
		}
		snap.Error = &dictation.SessionError{
			Code:    "DELIVERY_BLOCKED",
			Message: "前台窗口已切换，已拦截自动上屏",
		}
	}
	s.emitState(snap)
	// 活跃会话期间预览不得覆盖/隐藏原生 HUD（会话自身同步优先）。
	if !dictationStateIsActive(s.coord.StateSnapshot().State) {
		s.showNativeHUDPreview(snap)
	}
	return snap
}

// dictationStateIsActive 判定听写状态是否处于活跃（非终态、非空闲）。
func dictationStateIsActive(st dictation.State) bool {
	switch st {
	case dictation.StatePreparing, dictation.StateRecording,
		dictation.StateFinalizing, dictation.StateRewriting, dictation.StateDelivering:
		return true
	default:
		return false
	}
}

// showNativeHUDPreview 以预览快照驱动真实原生 HUD（显式预览不走 Coordinator 状态机）。
func (s *DictationService) showNativeHUDPreview(snap dictation.SessionSnapshot) {
	if s.adapter.HUD == nil {
		return
	}
	errMsg := ""
	if snap.Error != nil {
		errMsg = snap.Error.Message
	}
	preview := snap.PartialText
	if snap.DeliveryResult.RetainedForCopy && strings.TrimSpace(snap.SelectedText) != "" {
		preview = snap.SelectedText
	}
	s.adapter.HUD.Show(platform.HudViewState{
		DeliveryStatus: snap.DeliveryResult.Status,
		Visible:        true,
		SessionID:      snap.SessionID,
		State:          string(snap.State),
		TextMode:       snap.TextMode,
		Level:          snap.Level,
		DurationMs:     snap.DurationMs,
		PreviewText:    preview,
		ErrorMessage:   errMsg,
	})
}

// HideHUDPreview 关闭 HUD 预览或收起终态 HUD；若当前不在活跃会话中则将 Coordinator 重置为 idle。
func (s *DictationService) HideHUDPreview() {
	s.emitState(s.coord.Dismiss())
	// 活跃会话期间收起预览不得隐藏会话 HUD（终态面板可由关闭/Dismiss 收起，不永久遮挡）。
	if s.adapter.HUD != nil && !dictationStateIsActive(s.coord.StateSnapshot().State) {
		s.adapter.HUD.Hide()
	}
}

// HandleASREvent 将底层 SpeechService 的识别增量同步给 Coordinator（按 sessionID+generation 校验）。
func (s *DictationService) HandleASREvent(ev ASRTextEvent) {
	s.mu.RLock()
	ref, ok := s.sessionMap[ev.SessionID]
	s.mu.RUnlock()
	if !ok {
		return
	}
	if ref.backendGen != 0 && ev.Generation != ref.backendGen {
		return
	}
	if ev.Kind == "partial" {
		s.coord.OnASRPartial(ref.sessionID, ref.generation, ev.Text)
	} else if ev.Kind == "final" {
		s.coord.OnASRFinal(ref.sessionID, ref.generation, ev.SessionID, ev.SegmentID, ev.Revision, ev.Text)
	}
}

// HandleAudioLevel 将底层音频电平同步给 Coordinator。
func (s *DictationService) HandleAudioLevel(ev AudioLevelEvent) {
	s.mu.RLock()
	ref, ok := s.sessionMap[ev.SessionID]
	s.mu.RUnlock()
	if !ok {
		return
	}
	s.coord.OnAudioLevel(ref.sessionID, ref.generation, ev.RMS)
}

func (s *DictationService) handleCoordinatorState(snap dictation.SessionSnapshot) {
	if snap.TransientResult {
		s.mu.Lock()
		s.lastResult = ""
		s.mu.Unlock()
	} else if strings.TrimSpace(snap.SelectedText) != "" {
		s.mu.Lock()
		s.lastResult = snap.SelectedText
		s.mu.Unlock()
	}
	s.emitState(snap)
}

func (s *DictationService) emitState(snap dictation.SessionSnapshot) {
	s.mu.RLock()
	emit := s.emit
	s.mu.RUnlock()
	if emit != nil {
		emit(EventDictationState, snap)
	}
}

// ---------- 内部适配器桥接 ----------

type speechServiceAdapter struct {
	svc *DictationService
}

func (a *speechServiceAdapter) PrepareHotkeyBackend(ctx context.Context) context.Context {
	if a.svc == nil || a.svc.startup == nil {
		return ctx
	}
	flight := a.svc.startup.ensureAsync()
	if flight == nil {
		return ctx
	}
	return context.WithValue(ctx, hotkeyStartupKey{}, flight)
}

func (a *speechServiceAdapter) StartRealtime(ctx context.Context, deviceID, model, language, mode string) (string, error) {
	if a.svc == nil || a.svc.speech == nil {
		return "", &ServiceError{Code: "UNAVAILABLE", Message: "SpeechService 未初始化"}
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		early, _ := ctx.Value(captureKey{}).(*earlyInput)
		consumeEmptyEarly := func() bool {
			if early == nil || !early.isStoppedEmpty() {
				return false
			}
			a.svc.speech.mu.Lock()
			if a.svc.speech.early == early {
				a.svc.speech.early = nil
			}
			a.svc.speech.mu.Unlock()
			return true
		}
		if consumeEmptyEarly() {
			return "", nil
		}
		if flight, ok := ctx.Value(hotkeyStartupKey{}).(*backendStartupFlight); ok && flight != nil {
			timeout := 30 * time.Second
			if a.svc.startup != nil && a.svc.startup.timeout > 0 {
				timeout = a.svc.startup.timeout
			}
			if err := flight.wait(ctx, timeout); err != nil {
				return "", err
			}
			// 等待后台启动期间若已松手且确认无音频，不再建空会话。
			if consumeEmptyEarly() {
				return "", nil
			}
		}
	}
	snap := a.svc.coord.StateSnapshot()
	if model == "" {
		model = a.svc.speech.runtime.audioDefaults().DictationModel
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ref, err := a.svc.speech.startRealtime(ctx, RealtimeStartRequest{
		DeviceID: deviceID,
		Model:    model,
		Language: language,
		Mode:     mode,
		Purpose:  "general",
	})
	if err != nil {
		return "", err
	}
	var backendGen uint64
	a.svc.speech.mu.Lock()
	if h := a.svc.speech.activeRT; h != nil && h.sessionID == ref.SessionID {
		backendGen = h.generation
	}
	a.svc.speech.mu.Unlock()
	a.svc.mu.Lock()
	a.svc.sessionMap[ref.SessionID] = dictationSessionRef{
		sessionID:  snap.SessionID,
		generation: snap.Generation,
		mode:       mode,
		backendGen: backendGen,
	}
	a.svc.mu.Unlock()
	return ref.SessionID, nil
}

func (a *speechServiceAdapter) StopRealtime(backendSessionID string) (string, error) {
	_, selected, err := a.StopRealtimeDetailed(backendSessionID)
	return selected, err
}

// StopRealtimeDetailed 返回真正原文与模式选中文本：Raw 仅取 RawText，其他模式保留 Fast 选中语义。
func (a *speechServiceAdapter) StopRealtimeDetailed(backendSessionID string) (string, string, error) {
	mode, ev, err := a.stopWithEvent(backendSessionID)
	if err != nil {
		return "", "", err
	}
	raw, selected := selectDictationStopText(mode, ev)
	return raw, selected, nil
}

func (a *speechServiceAdapter) stopWithEvent(backendSessionID string) (string, ASRTextEvent, error) {
	if a.svc == nil || a.svc.speech == nil {
		return "", ASRTextEvent{}, &ServiceError{Code: "UNAVAILABLE", Message: "SpeechService 未初始化"}
	}
	a.svc.mu.Lock()
	mode := a.svc.sessionMap[backendSessionID].mode
	delete(a.svc.sessionMap, backendSessionID)
	a.svc.mu.Unlock()
	ev, err := a.svc.speech.StopRealtime(backendSessionID)
	return mode, ev, err
}

// selectDictationStopText 依据实时模式选择停录文本（纯函数，便于隔离测试）。
func selectDictationStopText(mode string, ev ASRTextEvent) (rawText string, selectedText string) {
	rawText = ev.RawText
	if rawText == "" {
		rawText = ev.Text
	}
	if rawText == "" {
		rawText = ev.SelectedText
	}
	if strings.EqualFold(strings.TrimSpace(mode), "raw") {
		// Raw 仅以真正的 RawText 为准，不采用规范化/选中文本冒充。
		return ev.RawText, ev.RawText
	}
	selectedText = ev.SelectedText
	if selectedText == "" {
		selectedText = ev.Text
	}
	if selectedText == "" {
		selectedText = ev.RawText
	}
	return rawText, selectedText
}

func (a *speechServiceAdapter) CancelRealtime(backendSessionID string) error {
	if a.svc == nil || a.svc.speech == nil {
		return nil
	}
	a.svc.mu.Lock()
	delete(a.svc.sessionMap, backendSessionID)
	a.svc.mu.Unlock()
	return a.svc.speech.CancelRealtime(backendSessionID)
}

type rewriteServiceAdapter struct {
	svc *RewriteService
}

func (a *rewriteServiceAdapter) ProcessText(ctx context.Context, text string, mode string, protectedTerms []string) (dictation.RewriteResult, error) {
	if a.svc == nil {
		return dictation.RewriteResult{
			SelectedText:   text,
			ActualMode:     "fast",
			FallbackReason: "文本处理服务未初始化",
		}, nil
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return dictation.RewriteResult{}, err
		}
	}
	// 沿会话 context 调用：听写取消立刻中止润色 HTTP/推理占用。
	res, err := a.svc.ProcessTextContext(ctx, ProcessTextRequest{
		Text:           text,
		Mode:           TextMode(mode),
		Purpose:        "general",
		ProtectedTerms: protectedTerms,
	})
	if err != nil {
		return dictation.RewriteResult{}, err
	}
	return dictation.RewriteResult{
		SelectedText:   res.SelectedText,
		ActualMode:     string(res.ActualMode),
		FallbackReason: res.FallbackReason,
		LLMInvoked:     res.LLMInvoked,
	}, nil
}

type preferenceVocabAdapter struct {
	svc     *PreferenceService
	runtime *RuntimeService
}

func (a *preferenceVocabAdapter) ApplyEnabledTerms(text string, scope string) (string, error) {
	if a.svc == nil {
		return text, nil
	}
	return a.svc.ApplyEnabledTerms(text, scope)
}

func (a *preferenceVocabAdapter) ProtectedTerms() []string {
	if a.svc == nil {
		return nil
	}
	// 仅在受管服务实际生效策略为 off 时，自动词典保护词不再参与一致性回退；
	// 外部、无服务、未知或非 off 状态保持原有保护，个人词典替换不受影响。
	if a.runtime != nil {
		if policy, ok := a.runtime.managedRewriteProtection(); ok && policy == preferences.RewriteProtectionOff {
			return nil
		}
	}
	rules := a.svc.ExportVocabularyRules()
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		if strings.TrimSpace(r.Target) != "" {
			out = append(out, r.Target)
		}
	}
	return out
}

type preferenceHistoryAdapter struct {
	svc *PreferenceService
}

func (a *preferenceHistoryAdapter) AppendHistory(rec dictation.HistoryRecord) error {
	if a.svc == nil {
		return nil
	}
	_, err := a.svc.AppendHistory(preferences.AppendHistoryRequest{
		Text:      rec.FinalText,
		Mode:      rec.Mode,
		Source:    "dictation",
		Status:    "delivered",
		TargetApp: rec.TargetApp,
	})
	return err
}

func normalizeDictationMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "raw":
		return "raw"
	case "smart":
		return "smart"
	case "rewrite":
		return "rewrite"
	default:
		return "fast"
	}
}
