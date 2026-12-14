package services

import (
	"errors"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

const (
	// EventSelectionTTSState 是划词朗读状态变化事件名。
	EventSelectionTTSState = "selection_tts.state"

	// ErrCodeSecureFieldBlocked 表示当前前台焦点为密码框或受保护输入，禁止读取。
	ErrCodeSecureFieldBlocked = "SECURE_FIELD_BLOCKED"
	// ErrCodeEmptySelection 表示未检测到有效选中文本。
	ErrCodeEmptySelection = "EMPTY_SELECTION"
	// ErrCodeSelectionTooLong 表示选中文本超过单次朗读安全上限。
	ErrCodeSelectionTooLong = "TEXT_TOO_LONG"
	// ErrCodeSelectionUnverified 表示选区不可信（无权限/目标变化/不可验证），拒绝朗读。
	ErrCodeSelectionUnverified = "SELECTION_UNVERIFIED"
	// ErrCodeSelectionOwnWindow 表示前台窗口为 Voxkite 自身，应改用托盘非激活入口。
	ErrCodeSelectionOwnWindow = "SELECTION_OWN_WINDOW"
)

// SelectionTextReader 可信读取当前前台应用选区（如 macOS AXSelectedText，同窗同元素前后复核）。
// 实现不得模拟复制快捷键、不得读写用户剪贴板；不可靠时返回明确错误。
type SelectionTextReader interface {
	ReadSelectedText(maxBytes int) (text string, target platform.TargetInfo, err error)
}

// SelectionTTSRequest 配置一次划词朗读请求。
type SelectionTTSRequest struct {
	Model    string  `json:"model,omitempty"`
	Voice    string  `json:"voice,omitempty"`
	Speed    float64 `json:"speed,omitempty"`
	DeviceID string  `json:"deviceId,omitempty"`
}

// SelectionTTSSnapshot 描述划词朗读的实时状态与安全结果（ClipboardRestored 恒 false：不再触碰剪贴板）。
type SelectionTTSSnapshot struct {
	State             string        `json:"state"` // idle / capturing / speaking / stopped / blocked / error
	TaskID            string        `json:"taskId,omitempty"`
	TargetApp         string        `json:"targetApp,omitempty"`
	TargetBundleID    string        `json:"targetBundleId,omitempty"`
	CharCount         int           `json:"charCount"`
	PreviewText       string        `json:"previewText,omitempty"`
	ClipboardRestored bool          `json:"clipboardRestored"`
	Error             *ServiceError `json:"error,omitempty"`
	UpdatedAt         time.Time     `json:"updatedAt"`
}

// SelectionTTSOptions 配置 SelectionTTSService 的可注入依赖（用于测试或自定义平台实现）。
type SelectionTTSOptions struct {
	TextReader SelectionTextReader
	MaxBytes   int
}

// SelectionTTSService 提供基于可信 AX 选区直读的划词朗读：密码/不可信/自身窗口一律拒绝，
// 不模拟 Cmd+C、不读写用户剪贴板；播放按任务 ID 追踪终态，旧停止不得误停新任务。
// 捕获以代际（generation）原子抢占：capturing/speaking 期间重入返回 BUSY 且不改快照；
// 捕获中停止置取消代际，迟到结果不得进入合成或覆盖新一代。
type SelectionTTSService struct {
	synthesis *SynthesisService
	reader    SelectionTextReader
	maxBytes  int

	mu           sync.Mutex
	snap         SelectionTTSSnapshot
	emit         func(eventName string, payload any)
	captureGen   uint64 // 当前已抢占的捕获代际（mu 保护）
	cancelledGen uint64 // 被 StopSpeaking 取消的代际（mu 保护，0=无）
}

// NewSelectionTTSService 构造 SelectionTTSService 实例，并向合成服务登记任务终态监听。
func NewSelectionTTSService(synth *SynthesisService, opts SelectionTTSOptions) *SelectionTTSService {
	reader := opts.TextReader
	if reader == nil {
		reader = defaultSelectionTextReader()
	}
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultMaxTTSTextBytes
	}
	svc := &SelectionTTSService{
		synthesis: synth,
		reader:    reader,
		maxBytes:  maxBytes,
		snap: SelectionTTSSnapshot{
			State:     "idle",
			UpdatedAt: time.Now().UTC(),
		},
	}
	if synth != nil {
		synth.AddProgressListener(svc.onSynthProgress)
	}
	return svc
}

// SetEmitFunc 注册 Wails 事件推送回调（EventSelectionTTSState）。
func (s *SelectionTTSService) SetEmitFunc(fn func(eventName string, payload any)) {
	s.mu.Lock()
	s.emit = fn
	s.mu.Unlock()
}

// GetState 返回当前划词朗读状态快照。
func (s *SelectionTTSService) GetState() SelectionTTSSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap
}

// SpeakSelection 可信读取当前选区文本后调用 SynthesisService 按任务 ID 朗读。
// 密码框、不可信、目标变化、未选中、过长或自身窗口均以明确错误拒绝，且不进入合成。
// capturing/speaking 期间重入返回 BUSY，不修改当前快照、不重复读取选区。
func (s *SelectionTTSService) SpeakSelection(req SelectionTTSRequest) (SelectionTTSSnapshot, error) {
	return s.speakSelection(req, nil)
}

// SpeakSelectionWithVoiceResolver 先可信捕获选区，成功后才调用 resolve 解析合成音色再朗读捕获文本。
// 解析始终发生在捕获之后（托盘入口避免在捕获前长时间查音色而读到错误应用的选区）；
// 解析失败以错误快照可见呈现且不进入合成。
func SpeakSelectionWithVoiceResolver(s *SelectionTTSService, req SelectionTTSRequest, resolveVoice func() (model string, voice string, err error)) (SelectionTTSSnapshot, error) {
	return s.speakSelection(req, resolveVoice)
}

func (s *SelectionTTSService) speakSelection(req SelectionTTSRequest, resolveVoice func() (string, string, error)) (SelectionTTSSnapshot, error) {
	if s.synthesis == nil {
		err := &ServiceError{Code: "UNAVAILABLE", Message: "语音合成服务未初始化"}
		return s.setErrorState("", "", err), err
	}
	if s.reader == nil {
		err := &ServiceError{Code: "UNSUPPORTED", Message: "当前平台暂不支持可信划词朗读能力"}
		return s.setErrorState("", "", err), err
	}

	gen, claimedSnap, claimed := s.claimCapture()
	if !claimed {
		return claimedSnap, &ServiceError{Code: "BUSY", Message: "划词朗读正在捕获或播放中，请稍候", Retryable: true}
	}
	s.emitSnapshotNow(claimedSnap)

	fail := func(snap SelectionTTSSnapshot, svcErr *ServiceError) (SelectionTTSSnapshot, error) {
		if !s.applyForGen(gen, snap) {
			return s.abortCapture(gen)
		}
		return snap, svcErr
	}

	text, target, readErr := s.reader.ReadSelectedText(s.maxBytes)
	if s.captureAborted(gen) {
		return s.abortCapture(gen)
	}
	if readErr != nil {
		svcErr, state := mapSelectionReaderError(readErr)
		return fail(SelectionTTSSnapshot{
			State:          state,
			TargetApp:      target.AppName,
			TargetBundleID: target.BundleID,
			Error:          svcErr,
			UpdatedAt:      time.Now().UTC(),
		}, svcErr)
	}

	// 服务层防御复核（不依赖读取器实现自律）：密码、未验证、自身窗口一律拒绝。
	if target.IsSecureField ||
		strings.EqualFold(strings.TrimSpace(target.ElementSubrole), "AXSecureTextField") ||
		strings.EqualFold(strings.TrimSpace(target.ElementRole), "AXSecureTextField") {
		svcErr := &ServiceError{Code: ErrCodeSecureFieldBlocked, Message: "检测到密码框或受保护输入字段，已禁止划词朗读"}
		return fail(SelectionTTSSnapshot{State: "blocked", TargetApp: target.AppName, TargetBundleID: target.BundleID, Error: svcErr, UpdatedAt: time.Now().UTC()}, svcErr)
	}
	if target.PID > 0 && target.PID == os.Getpid() {
		svcErr := &ServiceError{Code: ErrCodeSelectionOwnWindow, Message: "当前前台窗口是 Voxkite 自身，请先在其他应用中选中文本，再通过托盘菜单「朗读选中文本」触发（不会切换主窗口）"}
		return fail(SelectionTTSSnapshot{State: "blocked", TargetApp: target.AppName, TargetBundleID: target.BundleID, Error: svcErr, UpdatedAt: time.Now().UTC()}, svcErr)
	}
	if !target.Verified {
		svcErr := &ServiceError{Code: ErrCodeSelectionUnverified, Message: "当前选区安全属性未通过校验，已拒绝朗读"}
		return fail(SelectionTTSSnapshot{State: "blocked", TargetApp: target.AppName, TargetBundleID: target.BundleID, Error: svcErr, UpdatedAt: time.Now().UTC()}, svcErr)
	}

	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		svcErr := &ServiceError{Code: ErrCodeEmptySelection, Message: "未检测到选中的文本，请先选中文字后再试"}
		return fail(SelectionTTSSnapshot{
			State:          "idle",
			TargetApp:      target.AppName,
			TargetBundleID: target.BundleID,
			Error:          svcErr,
			UpdatedAt:      time.Now().UTC(),
		}, svcErr)
	}
	if len(trimmed) > s.maxBytes {
		svcErr := &ServiceError{Code: ErrCodeSelectionTooLong, Message: "选中文本过长，请分段选取后朗读"}
		return fail(SelectionTTSSnapshot{
			State:          "error",
			TargetApp:      target.AppName,
			TargetBundleID: target.BundleID,
			CharCount:      utf8.RuneCountInString(trimmed),
			Error:          svcErr,
			UpdatedAt:      time.Now().UTC(),
		}, svcErr)
	}

	// 音色解析在捕获与校验全部通过之后（锁外执行，捕获中可被停止取消）。
	model := strings.TrimSpace(req.Model)
	voice := strings.TrimSpace(req.Voice)
	if resolveVoice != nil {
		resolvedModel, resolvedVoice, resolveErr := resolveVoice()
		if resolveErr != nil {
			svcErr := mapSelectionSynthError(resolveErr)
			return fail(SelectionTTSSnapshot{
				State:          "error",
				TargetApp:      target.AppName,
				TargetBundleID: target.BundleID,
				CharCount:      utf8.RuneCountInString(trimmed),
				Error:          svcErr,
				UpdatedAt:      time.Now().UTC(),
			}, svcErr)
		}
		if strings.TrimSpace(resolvedModel) != "" {
			model = strings.TrimSpace(resolvedModel)
		}
		voice = strings.TrimSpace(resolvedVoice)
	}
	if s.captureAborted(gen) {
		return s.abortCapture(gen)
	}

	taskRef, synthErr := s.synthesis.SynthesizeAndPlay(SynthesizeRequest{
		Text:     trimmed,
		Model:    model,
		Voice:    voice,
		Speed:    req.Speed,
		DeviceID: strings.TrimSpace(req.DeviceID),
	})
	if synthErr != nil {
		if s.captureAborted(gen) {
			return s.abortCapture(gen)
		}
		svcErr := mapSelectionSynthError(synthErr)
		return fail(SelectionTTSSnapshot{
			State:          "error",
			TargetApp:      target.AppName,
			TargetBundleID: target.BundleID,
			CharCount:      utf8.RuneCountInString(trimmed),
			Error:          svcErr,
			UpdatedAt:      time.Now().UTC(),
		}, svcErr)
	}
	if s.captureAborted(gen) {
		s.synthesis.StopPlaybackForTask(taskRef.TaskID)
		return s.abortCapture(gen)
	}

	preview := trimmed
	if runes := []rune(preview); len(runes) > 80 {
		preview = string(runes[:80]) + "…"
	}
	snap := SelectionTTSSnapshot{
		State:          "speaking",
		TaskID:         taskRef.TaskID,
		TargetApp:      target.AppName,
		TargetBundleID: target.BundleID,
		CharCount:      utf8.RuneCountInString(trimmed),
		PreviewText:    preview,
		UpdatedAt:      time.Now().UTC(),
	}
	if !s.applyForGen(gen, snap) {
		s.synthesis.StopPlaybackForTask(taskRef.TaskID)
		return s.abortCapture(gen)
	}
	// 回放竞态：任务可能已在登记 speaking 前终态，立即按任务 ID 应用最新进度。
	if ev, ok := s.synthesis.LastProgressForTask(taskRef.TaskID); ok {
		s.onSynthProgress(ev)
	}
	return s.GetState(), nil
}

// claimCapture 在锁内原子抢占 capturing：capturing/speaking 时不修改快照并返回 BUSY 所需快照。
func (s *SelectionTTSService) claimCapture() (gen uint64, snap SelectionTTSSnapshot, claimed bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.snap.State == "capturing" || s.snap.State == "speaking" {
		return 0, s.snap, false
	}
	s.captureGen++
	s.snap = SelectionTTSSnapshot{State: "capturing", UpdatedAt: time.Now().UTC()}
	return s.captureGen, s.snap, true
}

// captureAborted 判定该代际是否已被停止或被新一代取代（锁内读状态，锁外做外部调用）。
func (s *SelectionTTSService) captureAborted(gen uint64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return gen != s.captureGen || gen == s.cancelledGen
}

// applyForGen 仅当该代际仍为当前且未被取消时才写入快照；事件回调在解锁后执行。
func (s *SelectionTTSService) applyForGen(gen uint64, snap SelectionTTSSnapshot) bool {
	s.mu.Lock()
	if gen != s.captureGen || gen == s.cancelledGen {
		s.mu.Unlock()
		return false
	}
	s.snap = snap
	fn := s.emit
	s.mu.Unlock()
	if fn != nil {
		fn(EventSelectionTTSState, snap)
	}
	return true
}

// abortCapture 收尾被停止/被取代的代际：被取代时不触碰新一代快照，
// 被取消且仍为当前代际时落定 stopped。返回当前快照与 CANCELED 错误。
func (s *SelectionTTSService) abortCapture(gen uint64) (SelectionTTSSnapshot, error) {
	canceledErr := &ServiceError{Code: "CANCELED", Message: "划词朗读已取消", Retryable: true}
	s.mu.Lock()
	if gen != s.captureGen {
		snap := s.snap
		s.mu.Unlock()
		return snap, canceledErr
	}
	next := s.snap
	if next.State == "speaking" {
		next.State = "stopped"
	} else {
		next = SelectionTTSSnapshot{
			State:          "stopped",
			TargetApp:      next.TargetApp,
			TargetBundleID: next.TargetBundleID,
		}
	}
	next.UpdatedAt = time.Now().UTC()
	s.snap = next
	fn := s.emit
	s.mu.Unlock()
	if fn != nil {
		fn(EventSelectionTTSState, next)
	}
	return next, canceledErr
}

// StopSpeaking 停止当前划词自身：speaking 时按任务 ID 停止；capturing（含慢捕获/音色解析）时
// 置取消代际并落定 stopped，迟到结果不得进入合成。已终态/空闲时无副作用，绝不误停新任务。
func (s *SelectionTTSService) StopSpeaking() error {
	s.mu.Lock()
	switch s.snap.State {
	case "capturing":
		s.cancelledGen = s.captureGen
		next := s.snap
		next.State = "stopped"
		next.UpdatedAt = time.Now().UTC()
		s.snap = next
		fn := s.emit
		s.mu.Unlock()
		if fn != nil {
			fn(EventSelectionTTSState, next)
		}
		return nil
	case "speaking":
		snap := s.snap
		s.mu.Unlock()
		if snap.TaskID != "" && s.synthesis != nil {
			s.synthesis.StopPlaybackForTask(snap.TaskID)
		}
		s.mu.Lock()
		next := s.snap
		changed := false
		if next.TaskID == snap.TaskID && next.State == "speaking" {
			next.State = "stopped"
			next.UpdatedAt = time.Now().UTC()
			s.snap = next
			changed = true
		}
		fn := s.emit
		s.mu.Unlock()
		if changed && fn != nil {
			fn(EventSelectionTTSState, next)
		}
		return nil
	default:
		s.mu.Unlock()
		return nil
	}
}

// onSynthProgress 按任务 ID 应用合成/播放终态：自然结束转 idle、失败转 error、取消转 stopped；
// 非当前任务的迟到事件一律忽略。
func (s *SelectionTTSService) onSynthProgress(ev TTSProgressEvent) {
	s.mu.Lock()
	if s.snap.TaskID == "" || s.snap.TaskID != ev.TaskID || s.snap.State != "speaking" {
		s.mu.Unlock()
		return
	}
	next := s.snap
	switch {
	case ev.SynthState == "error" || ev.PlayState == "error":
		next.State = "error"
		if ev.Error != nil {
			next.Error = ev.Error
		} else {
			next.Error = &ServiceError{Code: "INTERNAL", Message: "划词朗读播放失败"}
		}
	case ev.SynthState == "completed" && ev.PlayState == "idle":
		next.State = "idle"
		next.Error = nil
	case ev.SynthState == "canceled" || ev.PlayState == "stopped":
		next.State = "stopped"
	default:
		s.mu.Unlock()
		return
	}
	next.UpdatedAt = time.Now().UTC()
	s.snap = next
	fn := s.emit
	s.mu.Unlock()
	if fn != nil {
		fn(EventSelectionTTSState, next)
	}
}

func mapSelectionReaderError(err error) (*ServiceError, string) {
	switch {
	case errors.Is(err, platform.ErrSelectionSecureField):
		return &ServiceError{Code: ErrCodeSecureFieldBlocked, Message: err.Error()}, "blocked"
	case errors.Is(err, platform.ErrSelectionEmpty):
		return &ServiceError{Code: ErrCodeEmptySelection, Message: err.Error()}, "idle"
	case errors.Is(err, platform.ErrSelectionTooLong):
		return &ServiceError{Code: ErrCodeSelectionTooLong, Message: err.Error()}, "error"
	case errors.Is(err, platform.ErrSelectionOwnWindow):
		return &ServiceError{Code: ErrCodeSelectionOwnWindow, Message: "当前前台窗口是 Voxkite 自身，请先在其他应用中选中文本，再通过托盘菜单「朗读选中文本」触发（不会切换主窗口）"}, "blocked"
	case errors.Is(err, platform.ErrSelectionChanged):
		return &ServiceError{Code: ErrCodeSelectionUnverified, Message: err.Error()}, "blocked"
	default:
		return &ServiceError{Code: ErrCodeSelectionUnverified, Message: err.Error()}, "blocked"
	}
}

func (s *SelectionTTSService) setErrorState(appName, bundleID string, svcErr *ServiceError) SelectionTTSSnapshot {
	snap := SelectionTTSSnapshot{
		State:          "error",
		TargetApp:      appName,
		TargetBundleID: bundleID,
		Error:          svcErr,
		UpdatedAt:      time.Now().UTC(),
	}
	s.updateSnapshot(snap)
	return snap
}

func (s *SelectionTTSService) updateSnapshot(snap SelectionTTSSnapshot) {
	s.mu.Lock()
	s.snap = snap
	s.mu.Unlock()
	s.emitSnapshotNow(snap)
}

func (s *SelectionTTSService) emitSnapshotNow(snap SelectionTTSSnapshot) {
	s.mu.Lock()
	fn := s.emit
	s.mu.Unlock()
	if fn != nil {
		fn(EventSelectionTTSState, snap)
	}
}

func mapSelectionSynthError(err error) *ServiceError {
	if err == nil {
		return nil
	}
	if se, ok := err.(*ServiceError); ok {
		return se
	}
	return &ServiceError{Code: "INTERNAL", Message: err.Error()}
}
