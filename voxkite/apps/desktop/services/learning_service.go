package services

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

// EventLearningUpdated 在自动学习配置、候选池或已学习词条变化时推送至 Wails 前端。
const EventLearningUpdated = "learning.updated"

// observeCorrectionRequest 描述一次投递后局部编辑观察请求。
type observeCorrectionRequest struct {
	Observation   dictation.DeliveryObservation `json:"observation"`
	CurrentTarget platform.TargetInfo           `json:"currentTarget"`
	EditedText    string                        `json:"editedText"`
	ObservedAt    time.Time                     `json:"observedAt,omitempty"`
}

// ContextPreviewRequest 描述受控上下文读取与边界预览请求。
type ContextPreviewRequest struct {
	Target     *platform.TargetInfo `json:"target,omitempty"`
	SampleText string               `json:"sampleText"`
}

// LearningService 向 Wails 前端暴露 D14 自动词汇学习管理与受控上下文感知能力。
type LearningService struct {
	learningMgr *preferences.LearningManager
	prefMgr     *preferences.Manager
	focus       platform.FocusInspector

	mu   sync.RWMutex
	emit func(eventName string, payload any)

	// D14 投递后观察状态（observeMu 保护）：同一时刻至多一个活跃观察；observeEpoch
	// 在每次取消（关闭/清空/新会话/退出）时推进，使慢投递返回的旧代次交接被拒。
	observeMu         sync.Mutex
	activeObservation *deliveryObservationState
	observeEpoch      uint64
	nowFn             func() time.Time
	pollInterval      time.Duration
	// observeErrLog 仅接收不含文本的失败码（测试可注入捕获）；为 nil 时走标准日志。
	observeErrLog func(code string)
}

// NewLearningService 创建 LearningService 实例。
func NewLearningService(
	learningMgr *preferences.LearningManager,
	prefMgr *preferences.Manager,
	focus platform.FocusInspector,
) *LearningService {
	return &LearningService{
		learningMgr:  learningMgr,
		prefMgr:      prefMgr,
		focus:        focus,
		nowFn:        time.Now,
		pollInterval: defaultLearningPollInterval,
	}
}

// SetEmitFunc 注册 Wails 事件总线推送回调。
func (s *LearningService) SetEmitFunc(fn func(eventName string, payload any)) {
	s.mu.Lock()
	s.emit = fn
	s.mu.Unlock()
}

// GetState 获取当前自动词汇学习配置、候选池与已学习词条列表。
func (s *LearningService) GetState() (preferences.LearningState, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.LearningState{}, err
	}
	return s.learningMgr.GetState(), nil
}

// UpdateConfig 校验并更新学习与上下文配置。
func (s *LearningService) UpdateConfig(cfg preferences.LearningConfig) (preferences.LearningConfig, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.LearningConfig{}, err
	}
	saved, err := s.learningMgr.UpdateConfig(cfg)
	if err != nil {
		return preferences.LearningConfig{}, mapPreferenceError(err)
	}
	if !saved.AutoLearnEnabled {
		// 经 UpdateConfig 关闭同样立即取消观察（推进代次、释放引用、迟到不回写）。
		s.cancelDeliveryObservation()
	}
	s.emitUpdated()
	return saved, nil
}

// SetAutoLearnEnabled 一键开启或关闭自动词汇学习。
func (s *LearningService) SetAutoLearnEnabled(enabled bool) (preferences.LearningState, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.LearningState{}, err
	}
	state := s.learningMgr.GetState()
	state.Config.AutoLearnEnabled = enabled
	if _, err := s.learningMgr.UpdateConfig(state.Config); err != nil {
		return preferences.LearningState{}, mapPreferenceError(err)
	}
	if !enabled {
		// 关闭自动学习立即取消在途观察：停止读取、释放引用、迟到结果禁止回写。
		s.cancelDeliveryObservation()
	}
	updated := s.learningMgr.GetState()
	s.emitUpdated()
	return updated, nil
}

// SetContextAwareEnabled 一键开启或关闭受控上下文感知（默认关闭）。
func (s *LearningService) SetContextAwareEnabled(enabled bool) (preferences.LearningState, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.LearningState{}, err
	}
	state := s.learningMgr.GetState()
	state.Config.ContextAwareEnabled = enabled
	if _, err := s.learningMgr.UpdateConfig(state.Config); err != nil {
		return preferences.LearningState{}, mapPreferenceError(err)
	}
	updated := s.learningMgr.GetState()
	s.emitUpdated()
	return updated, nil
}

// observeCorrection 仅接受来自桌面内部的投递事件，不向 Wails 暴露目标声明。
// 在安全目标跟踪与词边界校验通过后记录候选；若达到重复阈值则自动晋升并同步词典。
func (s *LearningService) observeCorrection(req observeCorrectionRequest) (dictation.ExtractCorrectionResult, error) {
	res, changed, err := s.recordCorrection(req)
	if err != nil {
		return res, err
	}
	if changed {
		s.emitUpdated()
	}
	return res, nil
}

// recordCorrection 执行提取与记录（不发事件）：观察轮询在 observeMu 内调用本函数，
// 使最后检查与写入相对取消/清空严格串行，事件在锁外发出以避免回调死锁。
func (s *LearningService) recordCorrection(req observeCorrectionRequest) (dictation.ExtractCorrectionResult, bool, error) {
	if err := s.ensureReady(); err != nil {
		return dictation.ExtractCorrectionResult{}, false, err
	}
	state := s.learningMgr.GetState()
	now := req.ObservedAt
	if now.IsZero() {
		now = time.Now().UTC()
	}

	res := dictation.ExtractCorrections(
		req.Observation,
		req.CurrentTarget,
		req.EditedText,
		now,
		state.Config.AutoLearnEnabled,
	)
	if !res.Allowed || len(res.Pairs) == 0 {
		return res, false, nil
	}

	changed := false
	for _, pair := range res.Pairs {
		_, promoted, recorded, err := s.learningMgr.RecordCandidate(
			pair.Original,
			pair.Corrected,
			pair.SourceApp,
			pair.BundleID,
		)
		if err != nil {
			return res, changed, mapPreferenceError(err)
		}
		if recorded {
			changed = true
		}
		if promoted != nil {
			if err := s.syncPromotedToVocabulary(promoted); err != nil {
				return res, changed, err
			}
		}
	}
	return res, changed, nil
}

// AdoptCandidate 手动采纳候选词条并同步写入个人词典。
func (s *LearningService) AdoptCandidate(candidateID string) (preferences.LearnedTerm, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.LearnedTerm{}, err
	}
	term, err := s.learningMgr.AdoptCandidate(candidateID, "")
	if err != nil {
		return preferences.LearnedTerm{}, mapPreferenceError(err)
	}
	if err := s.syncPromotedToVocabulary(&term); err != nil {
		return preferences.LearnedTerm{}, err
	}
	s.emitUpdated()
	return term, nil
}

// DismissCandidate 忽略候选词条并加入短期黑名单。
func (s *LearningService) DismissCandidate(candidateID string) error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	if err := s.learningMgr.DismissCandidate(candidateID); err != nil {
		return mapPreferenceError(err)
	}
	s.emitUpdated()
	return nil
}

// ToggleLearnedTerm 启用或停用单条已学习词条，并同步个人词典状态。
func (s *LearningService) ToggleLearnedTerm(id string, enabled bool) (preferences.LearnedTerm, error) {
	if err := s.ensureReady(); err != nil {
		return preferences.LearnedTerm{}, err
	}
	// 守卫比较须以切换前词条为准（启用状态为本次同步目标，不参与“是否手改”判定）。
	prev := updatedPrevForGuard(s.learningMgr.GetState(), id)
	updated, err := s.learningMgr.ToggleLearnedTerm(id, enabled)
	if err != nil {
		return preferences.LearnedTerm{}, mapPreferenceError(err)
	}
	guardTerm := updated
	if prev != nil {
		guardTerm = *prev
		guardTerm.VocabTermID = updated.VocabTermID
	}
	if s.prefMgr != nil && strings.TrimSpace(updated.VocabTermID) != "" && s.boundTermUnmodified(updated.VocabTermID, guardTerm) {
		if _, err := s.prefMgr.ToggleTerm(updated.VocabTermID, enabled); err != nil {
			return preferences.LearnedTerm{}, mapPreferenceError(err)
		}
	}
	s.emitUpdated()
	return updated, nil
}

// RevokeLearnedTerm 一键撤销已学习词条：从个人词典移除并加入短期黑名单防止重复推荐。
func (s *LearningService) RevokeLearnedTerm(id string) error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	removed, err := s.learningMgr.RevokeLearnedTerm(id)
	if err != nil {
		return mapPreferenceError(err)
	}
	if s.prefMgr != nil && strings.TrimSpace(removed.VocabTermID) != "" && s.boundTermUnmodified(removed.VocabTermID, removed) {
		if delErr := s.prefMgr.DeleteTerm(removed.VocabTermID); delErr != nil && !errors.Is(delErr, preferences.ErrNotFound) {
			return mapPreferenceError(delErr)
		}
	}
	s.emitUpdated()
	return nil
}

// ClearAll 清空全部学习候选、已学习历史与黑名单，并从个人词典移除由自动学习创建的词条。
func (s *LearningService) ClearAll() error {
	if err := s.ensureReady(); err != nil {
		return err
	}
	// 先取消在途观察（停止读取并释放引用，迟到结果禁止回写），再快照已学习词条。
	s.cancelDeliveryObservation()
	before := s.learningMgr.GetState()
	byVocabID := make(map[string]preferences.LearnedTerm, len(before.Learned))
	for _, item := range before.Learned {
		if strings.TrimSpace(item.VocabTermID) != "" {
			byVocabID[item.VocabTermID] = item
		}
	}
	vocabIDs, err := s.learningMgr.ClearAll()
	if err != nil {
		return mapPreferenceError(err)
	}
	if s.prefMgr != nil {
		for _, vid := range vocabIDs {
			learned, ok := byVocabID[vid]
			if !ok || !s.boundTermUnmodified(vid, learned) {
				continue
			}
			if delErr := s.prefMgr.DeleteTerm(vid); delErr != nil && !errors.Is(delErr, preferences.ErrNotFound) {
				return mapPreferenceError(delErr)
			}
		}
	}
	s.emitUpdated()
	return nil
}

// PreviewControlledContext 检查当前前台目标安全属性并预览受控隔离后的上下文包。
func (s *LearningService) PreviewControlledContext(req ContextPreviewRequest) (dictation.ContextPacket, error) {
	if err := s.ensureReady(); err != nil {
		return dictation.ContextPacket{}, err
	}
	state := s.learningMgr.GetState()

	var target platform.TargetInfo
	if req.Target != nil {
		target = *req.Target
	} else if s.focus != nil {
		captured, err := s.focus.CaptureTarget()
		if err != nil {
			return dictation.ContextPacket{
				Allowed:       false,
				BlockedReason: "unverified_target",
			}, nil
		}
		target = captured
	}

	return dictation.ReadControlledContext(state.Config.ContextAwareEnabled, target, req.SampleText), nil
}

// BuildControlledRewriteInput 为文本处理/润色提供只读受控辅助输入（Raw/Fast 绝不调用 LLM 或附带上下文）。
func (s *LearningService) BuildControlledRewriteInput(
	text string,
	mode string,
	sampleContext string,
) (dictation.ControlledRewriteInput, error) {
	if err := s.ensureReady(); err != nil {
		return dictation.ControlledRewriteInput{}, err
	}
	state := s.learningMgr.GetState()

	var target platform.TargetInfo
	if s.focus != nil {
		if captured, err := s.focus.CaptureTarget(); err == nil {
			target = captured
		}
	}
	return dictation.PrepareControlledRewriteInput(
		text,
		mode,
		state.Config.ContextAwareEnabled,
		target,
		sampleContext,
	), nil
}

func (s *LearningService) syncPromotedToVocabulary(term *preferences.LearnedTerm) error {
	if s.prefMgr == nil || term == nil {
		return nil
	}
	saved, err := s.prefMgr.UpsertTerm(preferences.VocabularyTerm{
		Source:        term.Original,
		Target:        term.Corrected,
		Scope:         preferences.GlobalScope,
		CaseSensitive: true,
		Enabled:       term.Enabled,
		Note:          "自动词汇学习(" + term.SourceApp + ")",
	})
	if err != nil {
		if errors.Is(err, preferences.ErrConflict) {
			return nil
		}
		return mapPreferenceError(err)
	}
	term.VocabTermID = saved.ID
	if err := s.learningMgr.BindVocabTermID(term.ID, saved.ID); err != nil {
		return mapPreferenceError(err)
	}
	return nil
}

// updatedPrevForGuard 在学习管理器快照中查找切换前词条（停用守卫比较基线）。
func updatedPrevForGuard(state preferences.LearningState, id string) *preferences.LearnedTerm {
	for i := range state.Learned {
		if state.Learned[i].ID == id {
			return &state.Learned[i]
		}
	}
	return nil
}

// boundTermUnmodified 判断绑定词条是否仍为自动学习创建时的内容（完整字段比较）。
// 用户手改过来源/目标/作用域/大小写/启用状态/备注任一项的词条不再被联动改动。
func (s *LearningService) boundTermUnmodified(vocabID string, learned preferences.LearnedTerm) bool {
	if s == nil || s.prefMgr == nil || strings.TrimSpace(vocabID) == "" {
		return false
	}
	for _, term := range s.prefMgr.ListTerms("") {
		if term.ID == vocabID {
			return term.Source == learned.Original &&
				term.Target == learned.Corrected &&
				term.Scope == preferences.GlobalScope &&
				term.CaseSensitive &&
				term.Enabled == learned.Enabled &&
				term.Note == "自动词汇学习("+learned.SourceApp+")"
		}
	}
	return false
}

func (s *LearningService) emitUpdated() {
	s.mu.RLock()
	fn := s.emit
	s.mu.RUnlock()
	if fn == nil {
		return
	}
	fn(EventLearningUpdated, s.learningMgr.GetState())
}

func (s *LearningService) ensureReady() error {
	if s == nil || s.learningMgr == nil {
		return &ServiceError{
			Code:    "INTERNAL_ERROR",
			Message: "自动词汇学习服务尚未初始化",
		}
	}
	return nil
}
