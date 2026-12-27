package dictation

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/internal/wake"
)

type activeSession struct {
	id         string
	generation uint64
	trigger    TriggerMode
	textMode   string
	// profileMatched/profileFallback 为捕获可信目标后冻结的会话 Profile 结论（执行与预览共用同一逻辑）。
	profileMatched     bool
	profileFallback    string
	deviceID           string
	model              string
	language           string
	deliveryStrategy   platform.DeliveryStrategy
	target             platform.TargetInfo
	backendSessionID   string
	partialText        string
	rawText            string
	selectedText       string
	actualMode         string
	fallbackReason     string
	level              float64
	startedAt          time.Time
	recordingStartedAt time.Time
	stopRequested      bool
	stopCapture        func()
	releaseCh          chan struct{}
	releaseChOnce      sync.Once
	canceled           bool
	deliveredStarted   atomic.Bool
	deliveryReserved   atomic.Bool
	deliveryResult     platform.DeliveryResult
	maxTimer           *time.Timer
	cancelCtx          context.CancelFunc
	ctx                context.Context
	captureErr         error
	// 语音指令：会话开始时从 Dependencies.VoiceCommands 与 VoicePhrases 冻结；命中后原子记录控制元数据。
	voiceCommandMode   string
	voicePhrases       wake.Phrases
	lastCommandSegment int
	voiceCommand       *matchedVoiceCommand
	// 本会话独立绑定（由可选工厂创建；无工厂时回退共享依赖，mock 兼容）。
	focus          platform.FocusInspector
	deliverer      platform.TextDeliverer
	releaseBinding func()
	releaseOnce    sync.Once
}

// releaseBindingOnce 恰一次释放本会话绑定（终态/取消/迟到路径共用，幂等）。
func (s *activeSession) releaseBindingOnce() {
	if s == nil {
		return
	}
	s.releaseOnce.Do(func() {
		if s.releaseBinding != nil {
			s.releaseBinding()
		}
	})
}

func (s *activeSession) signalRelease() {
	if s == nil {
		return
	}
	s.releaseChOnce.Do(func() {
		if s.releaseCh != nil {
			close(s.releaseCh)
		}
	})
}

// sessionBindingFactory 是可选的每会话绑定工厂：平台层（macOS）实现之，
// 为每次听写返回独立的 FocusInspector、配套 Deliverer 与释放函数，
// 使 profile/learning 等对共享 Focus 的并发捕获不会覆盖听写会话的 AX 绑定。
// 未实现该接口的旧替身仍走共享路径（mock 兼容）。
type sessionBindingFactory interface {
	NewSessionBinding() (platform.FocusInspector, platform.TextDeliverer, func())
}

// detailedStopRunner 是可选的详细停录结果接口：适配层可一次返回真正原文与选中文本，
// 无需修改公共 SpeechRunner 契约即可让 Raw 只取原文、其他模式保留原文供复制。
type detailedStopRunner interface {
	StopRealtimeDetailed(backendSessionID string) (rawText string, selectedText string, err error)
}

// SessionProfile 是单次听写会话解析后的策略结论（由 ProfileResolver 在可信捕获后给出）。
type SessionProfile struct {
	Matched        bool
	TextMode       string
	Language       string
	FallbackReason string
}

// ProfileResolver 在开始捕获可信目标后解析本次会话的应用 Profile（服务层适配 preferences 解析）。
type ProfileResolver interface {
	ResolveProfile(target platform.TargetInfo) SessionProfile
}

// ResolveFrozenTextMode 是会话冻结与 HUD 预览共用的单一策略逻辑：
// 未配置解析器时保留全局模式（旧路径兼容）；已配置时，可信可编辑且已识别应用（已知 BundleID 或 AppName）：
// 命中应用规则优先（命中 Raw 覆盖全局 Smart/Rewrite，命中 Smart/Rewrite 保留显式 LLM 策略）；
// 明确无匹配规则（no_matching_profile）时正常继承全局模式；
// 异常/未验证/无标识/安全字段/不可编辑/其他解析失败一律冻结 fast 且绝不调用 LLM。
func ResolveFrozenTextMode(globalMode string, target platform.TargetInfo, captureErr error, resolved SessionProfile, hasResolver bool) (mode string, language string, matched bool, fallback string) {
	if !hasResolver {
		return normalizeTextMode(globalMode), "", false, ""
	}
	if _, trusted := targetBlockReason(target, captureErr); !trusted {
		fb := "unverified_target_fallback"
		if isSecureTarget(target) {
			fb = "secure_field_fallback"
		}
		return "fast", "", false, fb
	}
	if strings.TrimSpace(target.BundleID) == "" && strings.TrimSpace(target.AppName) == "" {
		return "fast", "", false, "unverified_target_fallback"
	}
	if resolved.Matched {
		return normalizeTextMode(resolved.TextMode), strings.TrimSpace(resolved.Language), true, strings.TrimSpace(resolved.FallbackReason)
	}
	fb := strings.TrimSpace(resolved.FallbackReason)
	if fb == "no_matching_profile" {
		return normalizeTextMode(globalMode), "", false, ""
	}
	if fb == "" {
		fb = "unverified_target_fallback"
	}
	return "fast", "", false, fb
}

// DefaultShortcutCaptureTimeout 是快捷键录入隔离的看门超时：到时自动恢复全局触发。
const DefaultShortcutCaptureTimeout = 30 * time.Second

// Coordinator 是系统级语音输入的唯一状态机与并发调度 Owner。
type Coordinator struct {
	mu           sync.Mutex
	deps         Dependencies
	cfg          Config
	state        State
	gen          uint64
	seq          atomic.Uint64
	session      *activeSession
	lastSnap     SessionSnapshot
	lastToggleAt time.Time

	eventLoopStop chan struct{}
	eventLoopDone chan struct{}
	closed        bool

	// 快捷键录入隔离（mu 保护）：录入期间忽略全部全局触发，不落盘，带看门超时恢复。
	shortcutCapture bool
	captureTimer    *time.Timer
	captureTimeout  time.Duration

	// HUD 同步代次守卫（mu 保护）：终态处理后同代迟到快照不得复活面板。
	hudMu       sync.Mutex
	hudGen      uint64
	hudTerminal bool

	// profileResolver 为可选会话级 Profile 解析器（mu 保护，服务层启动时设置一次）。
	profileResolver ProfileResolver

	// learningObserver 为可选的投递后学习观察者（mu 保护，服务层启动时设置一次）；
	// 仅在真实投递返回 Delivered 后由 Coordinator 交接独立保留的范围读取器。
	learningObserver deliveryLearningObserver
}

// DeliveredDeliveryContext 描述一次已确认投递的内部学习交接上下文。
// Reader 为投递前独立保留的短期引用，所有权随交接转移给观察者（恰一次释放）。
// PreDelivery 为投递前同绑定读取的选区元数据（零正文）；Epoch 为保留时刻的观察代次，
// 若投递期间发生取消（关闭再开/清空/新会话/关闭）则交接代次已过期，观察者必须拒绝。
type DeliveredDeliveryContext struct {
	SessionID     string
	Generation    uint64
	DeliveredText string
	Target        platform.TargetInfo
	DeliveredAt   time.Time
	Reader        platform.InsertedRangeReader
	PreDelivery   platform.InsertedRangeSnapshot
	Epoch         uint64
}

// deliveryLearningObserver 是 Coordinator 与学习服务之间的内部观察接口（不向 Wails 暴露）。
type deliveryLearningObserver interface {
	DeliveryLearningEnabled() bool
	DeliveryLearningEpoch() uint64
	ObserveDeliveredDelivery(ctx DeliveredDeliveryContext)
	CancelDeliveryObservation()
}

// insertedRangeRetainer 由每会话平台绑定可选实现：投递前独立保留元素/窗口引用，
// 并返回同绑定的投递前选区元数据（零正文）；无原窗口引用时拒绝（返回 false）。
type insertedRangeRetainer interface {
	RetainInsertedRangeReader(target platform.TargetInfo) (platform.InsertedRangeReader, platform.InsertedRangeSnapshot, bool)
}

// SetLearningObserver 设置投递学习观察者（nil 表示禁用学习交接）。
func (c *Coordinator) SetLearningObserver(observer deliveryLearningObserver) {
	c.mu.Lock()
	c.learningObserver = observer
	c.mu.Unlock()
}

func (c *Coordinator) learningObserverSnapshot() deliveryLearningObserver {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.learningObserver
}

func (c *Coordinator) cancelLearningObservation() {
	if observer := c.learningObserverSnapshot(); observer != nil {
		observer.CancelDeliveryObservation()
	}
}

// SetProfileResolver 设置会话级 Profile 解析器（nil 表示沿用全局模式旧路径）。
func (c *Coordinator) SetProfileResolver(resolver ProfileResolver) {
	c.mu.Lock()
	c.profileResolver = resolver
	c.mu.Unlock()
}

// SetDefaultTextMode 仅更新默认文本处理模式，供偏好保存成功回调调用；
// 不重注册热键、不覆盖其他配置项，且不影响已启动的活跃会话。
func (c *Coordinator) SetDefaultTextMode(mode string) {
	norm := normalizeTextMode(mode)
	c.mu.Lock()
	c.cfg.TextMode = norm
	if c.state == StateIdle {
		c.lastSnap.TextMode = norm
	}
	c.mu.Unlock()
}

// DisableVoiceCommandsForCurrentSession 在互斥锁内停用当前尚未命中指令的活跃会话的语音指令解释。
// 已命中并进入收尾的指令继续完成；关闭不会停麦、清空正文或重置快捷键。
func (c *Coordinator) DisableVoiceCommandsForCurrentSession() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session == nil || c.session.canceled || c.session.voiceCommand != nil {
		return
	}
	c.session.voiceCommandMode = VoiceCommandModeOff
}

// NewCoordinator 创建并初始化语音输入单 Coordinator。
func NewCoordinator(deps Dependencies, cfg Config) *Coordinator {
	if cfg.TextMode == "" {
		cfg.TextMode = "fast"
	}
	if cfg.MaxRecordingDuration <= 0 {
		cfg.MaxRecordingDuration = DefaultMaxRecordingDuration
	}
	if cfg.DeliveryStrategy == "" {
		cfg.DeliveryStrategy = platform.DeliveryStrategyAuto
	}
	c := &Coordinator{
		deps:           deps,
		cfg:            cfg,
		captureTimeout: DefaultShortcutCaptureTimeout,
		state:          StateIdle,
		lastSnap: SessionSnapshot{
			State:     StateIdle,
			TextMode:  cfg.TextMode,
			UpdatedAt: time.Now(),
		},
	}
	if hud, ok := deps.HUD.(interface{ SetCancelHandler(func(string)) }); ok {
		hud.SetCancelHandler(func(id string) { c.cancelSession(id) })
	}
	return c
}

// StartHotkeyLoop 启动平台热键事件监听循环（幂等）。
func (c *Coordinator) StartHotkeyLoop() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("coordinator closed")
	}
	if c.deps.Hotkey == nil {
		c.mu.Unlock()
		return nil
	}
	if c.eventLoopStop != nil {
		c.mu.Unlock()
		return nil
	}
	cfg := c.cfg.Hotkey
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	c.eventLoopStop = stopCh
	c.eventLoopDone = doneCh
	c.mu.Unlock()

	if err := c.deps.Hotkey.Register(cfg); err != nil {
		c.mu.Lock()
		c.eventLoopStop = nil
		c.eventLoopDone = nil
		c.mu.Unlock()
		close(doneCh)
		return err
	}

	evCh := c.deps.Hotkey.Events()
	go func() {
		defer close(doneCh)
		for {
			select {
			case <-stopCh:
				return
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				c.HandleHotkeyEvent(ev)
			}
		}
	}()
	return nil
}

// SetShortcutCapture 隔离（true）或恢复（false）全局快捷键触发，供快捷键录入期间防误触发。
// 仅内存状态、不落盘；活跃会话期间拒绝进入录入；看门超时自动恢复。
func (c *Coordinator) SetShortcutCapture(active bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return fmt.Errorf("coordinator closed")
	}
	if !active {
		c.clearShortcutCaptureLocked()
		return nil
	}
	if c.session != nil && !isTerminalOrIdle(c.state) {
		return ErrBusy
	}
	c.shortcutCapture = true
	if c.captureTimer != nil {
		c.captureTimer.Stop()
		c.captureTimer = nil
	}
	timeout := c.captureTimeout
	if timeout <= 0 {
		timeout = DefaultShortcutCaptureTimeout
	}
	c.captureTimer = time.AfterFunc(timeout, func() {
		c.mu.Lock()
		c.clearShortcutCaptureLocked()
		c.mu.Unlock()
	})
	return nil
}

// ShortcutCapture 返回当前是否处于快捷键录入隔离中。
func (c *Coordinator) ShortcutCapture() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.shortcutCapture
}

func (c *Coordinator) clearShortcutCaptureLocked() {
	c.shortcutCapture = false
	if c.captureTimer != nil {
		c.captureTimer.Stop()
		c.captureTimer = nil
	}
}

// HotkeyConfig 返回协调器当前内存热键配置（注册回滚基线）。
func (c *Coordinator) HotkeyConfig() platform.HotkeyConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg.Hotkey
}

// HotkeyLoopRunning 返回全局热键监听循环是否已启动（未启动/注册失败时为 false，不得冒充活跃）。
func (c *Coordinator) HotkeyLoopRunning() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.eventLoopStop != nil
}

// UpdateConfig 更新运行时配置（含热键重注册；注册失败时保持旧配置不被覆盖）。
func (c *Coordinator) UpdateConfig(cfg Config) error {
	if cfg.TextMode == "" {
		cfg.TextMode = "fast"
	}
	if cfg.MaxRecordingDuration <= 0 {
		cfg.MaxRecordingDuration = DefaultMaxRecordingDuration
	}
	if cfg.DeliveryStrategy == "" {
		cfg.DeliveryStrategy = platform.DeliveryStrategyAuto
	}

	conflicts := platform.DetectHotkeyConflicts(cfg.Hotkey)
	for _, cf := range conflicts {
		if cf.Severity == "error" {
			return fmt.Errorf("%w: %s", ErrInvalidConfig, cf.Message)
		}
	}

	c.mu.Lock()
	if c.shortcutCapture && c.cfg.Hotkey != cfg.Hotkey {
		c.mu.Unlock()
		return ErrBusy
	}
	hotkey := c.deps.Hotkey
	loopRunning := c.eventLoopStop != nil
	c.mu.Unlock()

	if hotkey != nil && loopRunning {
		// 先注册新配置，成功后才替换内存旧配置；失败保留旧键与旧监听。
		if err := hotkey.Register(cfg.Hotkey); err != nil {
			return err
		}
	}

	c.mu.Lock()
	c.cfg = cfg
	if c.state == StateIdle {
		c.lastSnap.TextMode = cfg.TextMode
	}
	c.mu.Unlock()
	return nil
}

// Close 停止热键循环并取消任何活跃会话。
func (c *Coordinator) Close() error {
	_ = c.Cancel()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.clearShortcutCaptureLocked()
	stopCh := c.eventLoopStop
	doneCh := c.eventLoopDone
	c.eventLoopStop = nil
	c.eventLoopDone = nil
	hotkey := c.deps.Hotkey
	c.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if hotkey != nil {
		_ = hotkey.Close()
	}
	if doneCh != nil {
		<-doneCh
	}
	// 退出时取消任何在途学习观察并释放其独立引用（迟到结果不得回写）。
	c.cancelLearningObservation()
	return nil
}

// StateSnapshot 返回当前权威状态快照。
func (c *Coordinator) StateSnapshot() SessionSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lastSnap
}

// Dismiss 在当前处于终态（completed/failed/cancelled）时将状态重置为 idle，避免 HUD 关闭后被旧终态重新唤起。
func (c *Coordinator) Dismiss() SessionSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dismissLocked()
}

func (c *Coordinator) dismissLocked() SessionSnapshot {
	if isTerminalOrIdle(c.state) {
		c.state = StateIdle
		c.lastSnap = SessionSnapshot{
			State:     StateIdle,
			TextMode:  c.cfg.TextMode,
			UpdatedAt: time.Now(),
		}
	}
	return c.lastSnap
}

// HandleHotkeyEvent 在单 Coordinator 内串行处理全局热键事件。
func (c *Coordinator) HandleHotkeyEvent(ev platform.HotkeyEvent) {
	// 快捷键录入隔离期间忽略全部全局触发，避免新绑定在保存前误启会话。
	c.mu.Lock()
	capturing := c.shortcutCapture
	c.mu.Unlock()
	if capturing {
		return
	}
	switch ev.Kind {
	case platform.HotkeyEventEscape:
		_ = c.Cancel()
	case platform.HotkeyEventPTTDown:
		_ = c.startSession(TriggerPTT)
	case platform.HotkeyEventPTTUp:
		_ = c.stopSession(TriggerPTT)
	case platform.HotkeyEventToggle:
		evTime := ev.Timestamp
		if evTime.IsZero() {
			evTime = time.Now()
		}
		c.mu.Lock()
		debounce := c.cfg.ToggleDebounce
		if debounce > 0 && !c.lastToggleAt.IsZero() && evTime.Sub(c.lastToggleAt) < debounce {
			c.mu.Unlock()
			return
		}
		c.lastToggleAt = evTime
		st := c.state
		hotkeyCfg := c.cfg.Hotkey
		var activeTrigger TriggerMode
		if c.session != nil {
			activeTrigger = c.session.trigger
		}
		if activeTrigger == TriggerPTT && (st == StatePreparing || st == StateRecording) &&
			c.session != nil && !c.session.stopRequested && !c.session.canceled &&
			togglePromotesActivePTT(ev.Binding, hotkeyCfg) {
			// 单修饰键 PTT 是共享修饰键完整 Toggle 的前缀（如 RightOption 与 Option+Space）时，
			// 在准备/录音中原地接管同一会话为 Toggle：不重启采集、不丢首音，松开 PTT 不再停止。
			c.session.trigger = TriggerToggle
			c.lastSnap.TriggerMode = TriggerToggle
			c.mu.Unlock()
			return
		}
		c.mu.Unlock()

		if isTerminalOrIdle(st) {
			_ = c.startSession(TriggerToggle)
		} else if activeTrigger == TriggerToggle && (st == StatePreparing || st == StateRecording) {
			_ = c.stopSession(TriggerToggle)
		}
		// 若当前是 PTT（未完整匹配共享修饰键）或正在 Finalizing/Rewriting/Delivering，严格互斥忽略 Toggle
	}
}

// singleModifierComboName 返回单修饰键 PTT 在组合键 Toggle 中对应的修饰键名；Fn 无组合键修饰名。
func singleModifierComboName(modifierOnly string) string {
	switch modifierOnly {
	case "RightOption", "LeftOption":
		return "Option"
	case "RightCommand", "LeftCommand":
		return "Cmd"
	case "RightControl", "LeftControl":
		return "Ctrl"
	default:
		return ""
	}
}

// hotkeySpecsMatch 判断两个解析后的组合键规格是否完整一致（修饰键顺序无关）。
func hotkeySpecsMatch(a, b platform.HotkeySpec) bool {
	if a.IsSingleMod || b.IsSingleMod {
		return a.IsSingleMod == b.IsSingleMod && a.ModifierOnly == b.ModifierOnly
	}
	if a.Key != b.Key || len(a.Modifiers) != len(b.Modifiers) {
		return false
	}
	for _, mod := range a.Modifiers {
		matched := false
		for _, other := range b.Modifiers {
			if mod == other {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// togglePromotesActivePTT 仅当 PTT 为单修饰键、Toggle 为完整组合键且组合键包含该修饰键
// （PTT 键是 Toggle 组合的前缀，如 RightOption 与 Option+Space），并且事件 Binding 完整匹配
// 已启用的 Toggle 配置时才允许原地接管。空 Binding、无关组合键、单修饰键 Toggle 与未启用配置一律保留原互斥。
func togglePromotesActivePTT(binding string, cfg platform.HotkeyConfig) bool {
	if strings.TrimSpace(binding) == "" || !cfg.PTTEnabled || !cfg.ToggleEnabled {
		return false
	}
	pttSpec, err := platform.ParseHotkeySpec(cfg.PTTHotkey)
	if err != nil || !pttSpec.IsSingleMod {
		return false
	}
	toggleSpec, err := platform.ParseHotkeySpec(cfg.ToggleHotkey)
	if err != nil || toggleSpec.IsSingleMod {
		return false
	}
	sharedMod := singleModifierComboName(pttSpec.ModifierOnly)
	if sharedMod == "" {
		return false
	}
	containsShared := false
	for _, mod := range toggleSpec.Modifiers {
		if mod == sharedMod {
			containsShared = true
			break
		}
	}
	if !containsShared {
		return false
	}
	eventSpec, err := platform.ParseHotkeySpec(binding)
	if err != nil {
		return false
	}
	return hotkeySpecsMatch(eventSpec, toggleSpec)
}

// StartManual 由 UI 手动触发语音输入（与 PTT/Toggle 严格互斥）。
func (c *Coordinator) StartManual() error {
	return c.startSession(TriggerManual)
}

// StartWake 由本地唤醒监听在检测到唤醒词时调用：仅允许从 idle 或终态启动现有 Toggle 会话，
// 绝不会终止已有听写会话（与 HandleHotkeyEvent 的 Toggle 反转语义区分）。
// 交接流仅属于本次会话，与快捷键共用同一把锁检查忙碌状态。
func (c *Coordinator) StartWake(parent context.Context) error {
	return c.startSessionWithContext(TriggerToggle, parent)
}

// StopManual 由 UI 手动停止录音并进入收尾与投递。
func (c *Coordinator) StopManual() error {
	return c.stopSession(TriggerManual)
}

func (c *Coordinator) startSession(trigger TriggerMode) error {
	return c.startSessionWithContext(trigger, nil)
}

func (c *Coordinator) startSessionWithContext(trigger TriggerMode, parentCtx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return fmt.Errorf("coordinator closed")
	}
	if c.shortcutCapture {
		c.mu.Unlock()
		return ErrBusy
	}
	// 严格互斥：同一时刻仅允许一个活跃会话；忽略重复 KeyDown 或交叉模式并发触发
	if !isTerminalOrIdle(c.state) && c.session != nil {
		if c.session.trigger == trigger && trigger == TriggerPTT {
			// 重复 KeyDown 幂等忽略
			c.mu.Unlock()
			return nil
		}
		c.mu.Unlock()
		return ErrBusy
	}

	// 与关闭当前会话的操作共享锁，避免读完旧值后才注册一段已停用的录音。
	voiceCommandMode := VoiceCommandModeOff
	voicePhrases := wake.Defaults()
	if trigger != TriggerManual {
		if c.deps.VoiceCommands != nil {
			voiceCommandMode = NormalizeVoiceCommandMode(c.deps.VoiceCommands())
		}
		if c.deps.VoicePhrases != nil {
			voicePhrases = c.deps.VoicePhrases()
		}
	}
	c.gen++
	gen := c.gen
	sid := fmt.Sprintf("dict-%d-%d", gen, c.seq.Add(1))
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancelCtx := context.WithCancel(parentCtx)

	// 每会话独立绑定：工厂仅做轻量构造（不捕获），并发捕获由后续 CaptureTarget 隔离完成。
	sessFocus := c.deps.Focus
	sessDeliverer := c.deps.Deliverer
	var releaseBinding func()
	if fac, ok := sessFocus.(sessionBindingFactory); ok && sessFocus != nil {
		sessFocus, sessDeliverer, releaseBinding = fac.NewSessionBinding()
	}

	sess := &activeSession{
		id:               sid,
		generation:       gen,
		trigger:          trigger,
		textMode:         normalizeTextMode(c.cfg.TextMode),
		deviceID:         c.cfg.DeviceID,
		model:            c.cfg.Model,
		language:         c.cfg.Language,
		deliveryStrategy: c.cfg.DeliveryStrategy,
		startedAt:        time.Now(),
		cancelCtx:        cancelCtx,
		ctx:              ctx,
		releaseCh:        make(chan struct{}),
		voiceCommandMode: voiceCommandMode,
		voicePhrases:     voicePhrases,
		focus:            sessFocus,
		deliverer:        sessDeliverer,
		releaseBinding:   releaseBinding,
	}
	c.session = sess
	c.state = StatePreparing
	snap := c.buildSnapshotLocked(sess, StatePreparing, nil, "按 Esc 可取消")
	c.lastSnap = snap
	maxDur := c.cfg.MaxRecordingDuration
	c.mu.Unlock()

	// 新会话开始即取消上一会话的学习观察（旧读取器释放、迟到结果禁止回写）。
	c.cancelLearningObservation()

	if _, early := c.deps.Speech.(earlyCaptureRunner); !early {
		c.emitState(snap)
	}

	go c.runPrepare(ctx, sid, gen, sess, sessFocus, maxDur)
	return nil
}

type earlyCaptureRunner interface {
	BeginCapture(context.Context, string) (context.Context, func(), error)
}

type earlyCaptureReleaseRunner interface {
	BeginCaptureUntilRelease(context.Context, string, <-chan struct{}) (context.Context, func(), error)
}

type hotkeyBackendStarter interface {
	PrepareHotkeyBackend(context.Context) context.Context
}

func (c *Coordinator) runPrepare(
	ctx context.Context,
	sid string,
	gen uint64,
	sessPtr *activeSession,
	focus platform.FocusInspector,
	maxDur time.Duration,
) {
	var target platform.TargetInfo
	var captureErr error
	captureTarget := func() {
		if focus != nil {
			target, captureErr = focus.CaptureTarget()
		} else {
			captureErr = fmt.Errorf("focus inspector unavailable")
		}

	}
	if runner, ok := c.deps.Speech.(earlyCaptureRunner); ok {
		// trigger 可被共享修饰键 Toggle 在准备中原地改写，必须在锁内快照读取。
		c.mu.Lock()
		trigger := sessPtr.trigger
		c.mu.Unlock()
		if trigger == TriggerPTT || trigger == TriggerToggle {
			if starter, ok := c.deps.Speech.(hotkeyBackendStarter); ok {
				ctx = starter.PrepareHotkeyBackend(ctx)
			}
		}
		// Snapshot focus at key-down independently of device startup and model loading.
		focused := make(chan struct{})
		go func() { defer close(focused); captureTarget() }()
		var (
			captureCtx context.Context
			stop       func()
			err        error
		)
		if relRunner, ok := c.deps.Speech.(earlyCaptureReleaseRunner); ok {
			captureCtx, stop, err = relRunner.BeginCaptureUntilRelease(ctx, sessPtr.deviceID, sessPtr.releaseCh)
		} else {
			captureCtx, stop, err = runner.BeginCapture(ctx, sessPtr.deviceID)
		}
		if err != nil {
			<-focused
			c.failSession(sid, gen, "ASR_START_FAILED", err.Error(), true)
			sessPtr.releaseBindingOnce()
			return
		}
		if stop == nil {
			<-focused
			c.mu.Lock()
			if sess := c.matchSessionLocked(sid, gen); sess != nil {
				c.transitionCancelLocked(sess, "按键已释放，已取消")
			}
			c.mu.Unlock()
			sessPtr.releaseBindingOnce()
			return
		}
		ctx = captureCtx
		c.mu.Lock()
		if c.matchSessionLocked(sid, gen) == nil {
			c.mu.Unlock()
			stop()
			<-focused
			sessPtr.releaseBindingOnce()
			return
		}
		sessPtr.stopCapture = stop
		if sessPtr.stopRequested {
			var snap SessionSnapshot
			needEmit := c.state != StateFinalizing
			if needEmit {
				c.state = StateFinalizing
				snap = c.buildSnapshotLocked(sessPtr, StateFinalizing, nil, "正在收尾识别...")
				c.lastSnap = snap
			}
			c.mu.Unlock()
			stop()
			if needEmit {
				c.emitState(snap)
			}
			<-focused
		} else {
			sessPtr.recordingStartedAt = time.Now()
			c.state = StateRecording
			sessPtr.maxTimer = time.AfterFunc(maxDur, func() { c.handleRecordingTimeout(sid, gen) })
			snap := c.buildSnapshotLocked(sessPtr, StateRecording, nil, "按 Esc 取消")
			c.lastSnap = snap
			c.mu.Unlock()
			c.emitState(snap)
			<-focused
		}
	} else {
		captureTarget()
	}

	// 检查在捕获目标期间是否已取消或被释放。捕获失败/不可验证不会在此静默丢弃：
	// 错误随会话保存，投递阶段据此仅保留结果，绝不退化为按 PID/标题投递。
	c.mu.Lock()
	sess := c.matchSessionLocked(sid, gen)
	if sess == nil {
		c.mu.Unlock()
		// 慢捕获迟到返回：会话已取消，释放其独立绑定（恰一次），不得投递。
		sessPtr.releaseBindingOnce()
		return
	}
	sess.target = target
	sess.captureErr = captureErr
	if sess.stopRequested && sess.stopCapture == nil {
		// Preparing 阶段未完成准备即释放：直接取消（尚未开始采集任何合法音频）
		c.transitionCancelLocked(sess, "按键在准备完成前释放，已取消")
		c.mu.Unlock()
		return
	}
	// 会话绑定：捕获可信目标后解析并冻结本次 Profile；不可信时不解析、强制 Fast（不调用 LLM）。
	// 冻结后会话内全局偏好或解析结果变化不影响本次会话，预览/执行共用 sess.textMode。
	resolver := c.profileResolver
	trusted := false
	if _, ok := targetBlockReason(target, captureErr); ok {
		trusted = true
	}
	var resolved SessionProfile
	if resolver != nil && trusted {
		resolved = resolver.ResolveProfile(target)
	}
	frozenMode, frozenLang, matched, fb := ResolveFrozenTextMode(sess.textMode, target, captureErr, resolved, resolver != nil)
	sess.textMode = frozenMode
	if strings.TrimSpace(frozenLang) != "" {
		sess.language = frozenLang
	}
	sess.profileMatched = matched
	sess.profileFallback = fb
	speechRunner := c.deps.Speech
	deviceID := sess.deviceID
	model := sess.model
	language := sess.language
	realtimeMode := realtimeModeForTextMode(sess.textMode)
	c.mu.Unlock()

	if speechRunner == nil {
		c.failSession(sid, gen, "UNAVAILABLE", "语音识别服务未初始化", false)
		return
	}

	backendID, err := speechRunner.StartRealtime(ctx, deviceID, model, language, realtimeMode)
	if err != nil {
		c.mu.Lock()
		sess := c.matchSessionLocked(sid, gen)
		if sess == nil {
			c.mu.Unlock()
			sessPtr.releaseBindingOnce()
			return
		}
		if sess.canceled {
			c.mu.Unlock()
			sessPtr.releaseBindingOnce()
			return
		}
		c.mu.Unlock()
		c.failSession(sid, gen, "ASR_START_FAILED", err.Error(), true)
		return
	}

	c.mu.Lock()
	sess = c.matchSessionLocked(sid, gen)
	if sess == nil {
		c.mu.Unlock()
		// 迟到回调：会话已取消或已切换，立即销毁刚创建的后端会话
		if backendID != "" {
			_ = speechRunner.CancelRealtime(backendID)
		}
		sessPtr.releaseBindingOnce()
		return
	}
	if backendID == "" {
		// 早停且无有效音频：直接复用空音频完成逻辑，不创建后端会话、不投递。
		snap := c.completeEmptySessionLocked(sess, sess.textMode)
		c.mu.Unlock()
		sess.releaseBindingOnce()
		c.emitState(snap)
		return
	}
	sess.backendSessionID = backendID
	if sess.stopCapture != nil {
		stopped := sess.stopRequested
		c.mu.Unlock()
		if stopped {
			go c.runFinalizeAndDeliver(sid, gen)
		}
		return
	}
	sess.recordingStartedAt = time.Now()

	// 若在 StartRealtime 过程中收到了 PTT Up，则立即进入 Finalizing
	if sess.stopRequested {
		c.state = StateFinalizing
		snap := c.buildSnapshotLocked(sess, StateFinalizing, nil, "正在完成识别...")
		c.lastSnap = snap
		c.mu.Unlock()
		c.emitState(snap)
		go c.runFinalizeAndDeliver(sid, gen)
		return
	}

	c.state = StateRecording
	sess.maxTimer = time.AfterFunc(maxDur, func() {
		c.handleRecordingTimeout(sid, gen)
	})
	snap := c.buildSnapshotLocked(sess, StateRecording, nil, "按 Esc 取消")
	c.lastSnap = snap
	c.mu.Unlock()

	c.emitState(snap)
}

func (c *Coordinator) stopSession(trigger TriggerMode) error {
	c.mu.Lock()
	sess := c.session
	if sess == nil || isTerminalOrIdle(c.state) {
		c.mu.Unlock()
		return ErrNotActive
	}
	// 触发源必须匹配（避免 PTT Up 误停 Toggle，或反之）
	if sess.trigger != trigger {
		c.mu.Unlock()
		return nil
	}
	if sess.canceled {
		c.mu.Unlock()
		return nil
	}

	if c.state == StatePreparing {
		sess.stopRequested = true
		sess.signalRelease()
		if _, isEarly := c.deps.Speech.(earlyCaptureRunner); isEarly && sess.stopCapture == nil {
			c.state = StateFinalizing
			snap := c.buildSnapshotLocked(sess, StateFinalizing, nil, "正在收尾识别...")
			c.lastSnap = snap
			c.mu.Unlock()
			c.emitState(snap)
			return nil
		}
		if sess.backendSessionID == "" {
			// 尚未创建后端采集会话，立即取消准备
			c.transitionCancelLocked(sess, "按键已释放，已取消")
			c.mu.Unlock()
			return nil
		}
		// 已经存在后端会话，标记 stopRequested，等待转入 Finalizing
		c.mu.Unlock()
		return nil
	}

	if c.state != StateRecording {
		c.mu.Unlock()
		return nil
	}

	if sess.maxTimer != nil {
		sess.maxTimer.Stop()
		sess.maxTimer = nil
	}
	sid := sess.id
	gen := sess.generation
	c.state = StateFinalizing
	sess.stopRequested = true
	pending := sess.backendSessionID == "" && sess.stopCapture != nil
	stop := sess.stopCapture
	snap := c.buildSnapshotLocked(sess, StateFinalizing, nil, "正在收尾识别...")
	c.lastSnap = snap
	c.mu.Unlock()

	if pending {
		go stop()
	}
	c.emitState(snap)
	if pending {
		return nil
	}
	go c.runFinalizeAndDeliver(sid, gen)
	return nil
}

func (c *Coordinator) handleRecordingTimeout(sid string, gen uint64) {
	c.mu.Lock()
	sess := c.matchSessionLocked(sid, gen)
	if sess == nil || c.state != StateRecording {
		c.mu.Unlock()
		return
	}
	sess.maxTimer = nil
	c.state = StateFinalizing
	sess.stopRequested = true
	pending := sess.backendSessionID == "" && sess.stopCapture != nil
	stop := sess.stopCapture
	snap := c.buildSnapshotLocked(sess, StateFinalizing, nil, "已达最长录音时间，正在自动收尾...")
	c.lastSnap = snap
	c.mu.Unlock()

	if pending {
		go stop()
	}
	c.emitState(snap)
	if pending {
		return
	}
	go c.runFinalizeAndDeliver(sid, gen)
}

// Cancel 在任意未进入不可撤销投递前的阶段安全取消当前会话。
func (c *Coordinator) Cancel() error { return c.cancelSession("") }

func (c *Coordinator) cancelSession(id string) error {
	c.mu.Lock()
	// 关闭留稿面板只清理匹配的结果，防止迟到回调取消下一次听写。
	if id != "" && c.lastSnap.TransientResult && c.lastSnap.SessionID == id {
		snap := c.dismissLocked()
		c.mu.Unlock()
		if c.deps.OnState != nil {
			c.deps.OnState(snap)
		}
		return nil
	}
	sess := c.session
	if sess == nil || (id != "" && id != sess.id) || isTerminalOrIdle(c.state) {
		c.mu.Unlock()
		return nil
	}
	// 若已发出不可撤销的 OS 投递动作，不再允许伪造取消
	if sess.deliveredStarted.Load() {
		c.mu.Unlock()
		return nil
	}
	c.transitionCancelLocked(sess, "已取消")
	c.mu.Unlock()
	return nil
}

// HandleSystemWake 响应系统休眠/唤醒事件：安全取消任何未完成的活跃会话，并自愈重建热键监听探针。
func (c *Coordinator) HandleSystemWake() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	if c.session != nil && !isTerminalOrIdle(c.state) && !c.session.deliveredStarted.Load() {
		c.transitionCancelLocked(c.session, "系统休眠唤醒，已安全中断会话")
	}
	hotkey := c.deps.Hotkey
	loopRunning := c.eventLoopStop != nil
	cfg := c.cfg.Hotkey
	c.mu.Unlock()

	if hotkey != nil && loopRunning {
		if rec, ok := hotkey.(platform.RecoverableHotkeyProvider); ok {
			return rec.Recover()
		}
		return hotkey.Register(cfg)
	}
	return nil
}

// HandlePermissionChanged 响应系统权限变化：权限被撤销时安全终止活跃会话；权限恢复后自动重建热键探针。
func (c *Coordinator) HandlePermissionChanged(micGranted, axGranted, inputGranted bool, detail string) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	hotkey := c.deps.Hotkey
	loopRunning := c.eventLoopStop != nil
	cfg := c.cfg.Hotkey

	revoked := !micGranted || (loopRunning && !inputGranted)
	if revoked && c.session != nil && !isTerminalOrIdle(c.state) && !c.session.deliveredStarted.Load() {
		msg := "系统权限已变更，已安全停止语音输入"
		if strings.TrimSpace(detail) != "" {
			msg = detail
		}
		sess := c.session
		sid := sess.id
		gen := sess.generation
		c.mu.Unlock()
		c.failSession(sid, gen, "PERMISSION_REVOKED", msg, false)
		return nil
	}
	c.mu.Unlock()

	if !revoked && hotkey != nil && loopRunning {
		if rec, ok := hotkey.(platform.RecoverableHotkeyProvider); ok {
			if !rec.IsHealthy() {
				return rec.Recover()
			}
			return nil
		}
		_ = axGranted
		return hotkey.Register(cfg)
	}
	return nil
}

func (c *Coordinator) transitionCancelLocked(sess *activeSession, reason string) {
	if sess.canceled {
		return
	}
	sess.canceled = true
	if sess.maxTimer != nil {
		sess.maxTimer.Stop()
		sess.maxTimer = nil
	}
	if sess.cancelCtx != nil {
		sess.cancelCtx()
	}
	backendID := sess.backendSessionID
	speechRunner := c.deps.Speech
	stopCapture := sess.stopCapture

	c.state = StateCancelled
	snap := c.buildSnapshotLocked(sess, StateCancelled, nil, reason)
	c.lastSnap = snap
	c.session = nil

	c.mu.Unlock()
	if stopCapture != nil {
		stopCapture()
	}
	sess.releaseBindingOnce()
	if backendID != "" && speechRunner != nil {
		go func() {
			_ = speechRunner.CancelRealtime(backendID)
		}()
	}
	c.emitState(snap)
	c.mu.Lock()
}

func (c *Coordinator) runFinalizeAndDeliver(sid string, gen uint64) {
	c.mu.Lock()
	sess := c.matchSessionLocked(sid, gen)
	if sess == nil {
		c.mu.Unlock()
		return
	}
	backendID := sess.backendSessionID
	speechRunner := c.deps.Speech
	vocab := c.deps.Vocab
	rewriteRunner := c.deps.Rewrite
	textMode := sess.textMode
	sessCtx := sess.ctx
	origSess := sess
	defer origSess.cancelCtx()
	// Profile 路径的复验上下文（目标在 prepare 时冻结，focus 为本会话绑定）。
	capturedTarget := sess.target
	sessFocus := sess.focus
	profileFallback := sess.profileFallback
	profileActive := c.profileResolver != nil
	voiceCmd := sess.voiceCommand
	c.mu.Unlock()

	if speechRunner == nil || backendID == "" {
		c.failSession(sid, gen, "ASR_NOT_READY", "录音会话未就绪", false)
		return
	}

	// 优先详细结果通路：命中语音指令且适配器支持分段返回时走 StopRealtimeWithSegments；
	// 未命中时保持既有详细/单文本停录通路不变。
	var stopErr error
	var stopRes StopResult
	if segRunner, ok := speechRunner.(voiceCommandStopRunner); voiceCmd != nil && ok {
		stopRes, stopErr = segRunner.StopRealtimeWithSegments(backendID)
	} else if detailed, ok := speechRunner.(detailedStopRunner); ok {
		stopRes.RawText, stopRes.SelectedText, stopErr = detailed.StopRealtimeDetailed(backendID)
	} else {
		stopRes.RawText, stopErr = speechRunner.StopRealtime(backendID)
		stopRes.SelectedText = stopRes.RawText
	}
	if stopErr != nil {
		c.failSession(sid, gen, "ASR_FAILED", stopErr.Error(), true)
		return
	}
	trueRawText, baseText := stopRes.RawText, stopRes.SelectedText
	if textMode == "raw" {
		baseText = trueRawText
	}
	if voiceCmd != nil {
		outcome := reconcileVoiceCommandStop(voiceCmd, stopRes)
		if outcome.conflict || voiceCmd.action == VoiceCommandCancel || strings.TrimSpace(outcome.bodyRaw) == "" {
			c.mu.Lock()
			sess = c.matchSessionLocked(sid, gen)
			if sess == nil {
				c.mu.Unlock()
				origSess.releaseBindingOnce()
				return
			}
			// 取消或复核不一致只在当前快照留稿。仅有口令时让 HUD 静默收起。
			retained, reason := outcome.bodyRaw, "已取消输入，可手动复制正文"
			if outcome.conflict {
				retained, reason = outcome.retainText, outcome.reason
			}
			sess.rawText, sess.selectedText = retained, retained
			sess.actualMode = "raw"
			if strings.TrimSpace(retained) != "" {
				sess.deliveryResult = platform.DeliveryResult{
					Status:          platform.DeliveryStatusBlocked,
					Method:          "none",
					Reason:          reason,
					RetainedForCopy: true,
				}
			}
			c.state = StateCompleted
			snap := c.buildSnapshotLocked(sess, StateCompleted, nil, "")
			snap.TransientResult = true
			c.lastSnap = snap
			c.session = nil
			c.mu.Unlock()
			sess.releaseBindingOnce()
			c.emitState(snap)
			return
		}
		trueRawText, baseText = outcome.bodyRaw, outcome.bodyRaw
	}
	rawText := trueRawText

	c.mu.Lock()
	sess = c.matchSessionLocked(sid, gen)
	if sess == nil {
		c.mu.Unlock()
		origSess.releaseBindingOnce()
		return
	}
	sess.rawText = trueRawText
	c.mu.Unlock()

	// 空文本直接安全完成（不触发 LLM，不操作剪贴板）。判空以提交基线文本为准：
	// Raw 模式基线即真正原文，不得以规范化文本冒充。
	if strings.TrimSpace(baseText) == "" {
		c.mu.Lock()
		sess = c.matchSessionLocked(sid, gen)
		if sess == nil {
			c.mu.Unlock()
			return
		}
		snap := c.completeEmptySessionLocked(sess, textMode)
		c.mu.Unlock()
		sess.releaseBindingOnce()
		c.emitState(snap)
		return
	}

	// 1. 个人词典确定性替换（所有非 Raw 模式均生效；Raw 绝不改动原文）
	processedText := baseText
	if textMode != "raw" && vocab != nil {
		if applied, applyErr := vocab.ApplyEnabledTerms(baseText, "global"); applyErr == nil {
			processedText = applied
		}
	}

	selectedText := processedText
	actualMode := textMode
	fallbackReason := ""

	// 投递前目标复验（仅 Profile 路径）：目标变化/复验失败时不调用 LLM 且阻断投递，仅保留结果。
	// 无解析器旧路径沿用既有“捕获可信性 + 投递器复验”语义，兼容既有替身。
	verifyBlockedReason := ""
	if profileActive && sessFocus != nil {
		if vr, verr := sessFocus.VerifyTarget(capturedTarget); verr != nil || !vr.Valid || vr.Blocked {
			reason := strings.TrimSpace(vr.Reason)
			if reason == "" && verr != nil {
				reason = verr.Error()
			}
			if reason == "" {
				reason = "目标复验未通过"
			}
			verifyBlockedReason = reason
		}
	}

	// 2. 铁律：Raw/Fast 绝不调用 LLM；仅用户显式选择 Smart/Rewrite 时进入 Rewriting
	if textMode == "smart" || textMode == "rewrite" {
		if verifyBlockedReason != "" {
			actualMode = "fast"
			fallbackReason = "目标复验未通过（" + verifyBlockedReason + "），已回退 Fast 且不调用 LLM"
		} else {
			c.mu.Lock()
			sess = c.matchSessionLocked(sid, gen)
			if sess == nil {
				c.mu.Unlock()
				origSess.releaseBindingOnce()
				return
			}
			c.state = StateRewriting
			snap := c.buildSnapshotLocked(sess, StateRewriting, nil, "正在润色文本...")
			c.lastSnap = snap
			c.mu.Unlock()
			c.emitState(snap)

			if rewriteRunner == nil {
				actualMode = "fast"
				fallbackReason = "文本润色服务未就绪，已安全回退到 Fast 结果"
			} else {
				var protected []string
				if vocab != nil {
					protected = vocab.ProtectedTerms()
				}
				// 沿会话 context 派生超时：Esc 取消立刻中止润色请求，不占用推理资源。
				parentCtx := sessCtx
				if parentCtx == nil {
					parentCtx = context.Background()
				}
				rwCtx, rwCancel := context.WithTimeout(parentCtx, 15*time.Second)
				rwRes, rwErr := rewriteRunner.ProcessText(rwCtx, processedText, textMode, protected)
				rwCancel()
				if rwErr != nil {
					actualMode = "fast"
					fallbackReason = "智能处理失败，已安全回退到 Fast 结果"
				} else {
					if strings.TrimSpace(rwRes.SelectedText) != "" {
						selectedText = rwRes.SelectedText
					}
					if rwRes.ActualMode != "" {
						actualMode = rwRes.ActualMode
					}
					fallbackReason = rwRes.FallbackReason
				}
			}
		}
	}

	// Profile 不可信/异常回退原因在终态快照中可见（可信无匹配正常继承时不记回退；原文始终保留于 RawText）。
	if fallbackReason == "" && profileFallback != "" && textMode == "fast" {
		fallbackReason = profileFallback
	}

	// 3. 进入投递阶段前再次核对取消状态，并原子获取唯一投递权
	c.mu.Lock()
	sess = c.matchSessionLocked(sid, gen)
	if sess == nil {
		c.mu.Unlock()
		origSess.releaseBindingOnce()
		return
	}
	sess.selectedText = selectedText
	sess.actualMode = actualMode
	sess.fallbackReason = fallbackReason

	if !sess.deliveryReserved.CompareAndSwap(false, true) {
		c.mu.Unlock()
		return
	}

	c.state = StateDelivering
	snap := c.buildSnapshotLocked(sess, StateDelivering, nil, "正在安全上屏...")
	c.lastSnap = snap
	deliverer := sess.deliverer
	target := sess.target
	captureErr := sess.captureErr
	strategy := sess.deliveryStrategy
	history := c.deps.History
	durationMs := time.Since(sess.startedAt).Milliseconds()
	c.mu.Unlock()
	c.emitState(snap)

	var delRes platform.DeliveryResult
	if reason, trusted := targetBlockReason(target, captureErr); !trusted {
		// 起始捕获失败/密码/不可编辑/不可确认：仅保留结果，绝不调用投递器，
		// 不退化为按 PID、窗口标题寻焦的旧逻辑。
		delRes = platform.DeliveryResult{
			Status:          platform.DeliveryStatusBlocked,
			Method:          "none",
			Reason:          reason,
			RetainedForCopy: true,
		}
	} else if verifyBlockedReason != "" {
		// 复验失败（目标变化/切换应用）：仅保留结果，绝不调用投递器。
		delRes = platform.DeliveryResult{
			Status:          platform.DeliveryStatusBlocked,
			Method:          "none",
			Reason:          "目标复验未通过，已保留结果供手动复制（" + verifyBlockedReason + "）",
			RetainedForCopy: true,
		}
	} else if deliverer == nil {
		delRes = platform.DeliveryResult{
			Status:          platform.DeliveryStatusBlocked,
			Method:          "none",
			Reason:          "平台投递适配器未就绪，已保留文本供复制",
			RetainedForCopy: true,
		}
	} else {
		// 再次核对未被取消后才发出 OS 投递动作
		c.mu.Lock()
		stillValid := c.matchSessionLocked(sid, gen) != nil
		if stillValid {
			sess.deliveredStarted.Store(true)
		}
		c.mu.Unlock()

		if !stillValid {
			origSess.releaseBindingOnce()
			return
		}
		// D14 学习前置：投递器释放会话绑定之前，先为本次投递独立保留一份短期引用，
		// 并记录同一保留绑定在投递前的选区元数据（零正文）与观察代次。
		// 仅自动学习显式开启、目标可信可编辑且投递文本非敏感时创建。
		var learnReader platform.InsertedRangeReader
		var learnPre platform.InsertedRangeSnapshot
		var learnEpoch uint64
		observer := c.learningObserverSnapshot()
		if observer != nil && observer.DeliveryLearningEnabled() && !IsSensitiveText(selectedText) {
			learnEpoch = observer.DeliveryLearningEpoch()
			if retainer, ok := sessFocus.(insertedRangeRetainer); ok && retainer != nil {
				if reader, pre, retained := retainer.RetainInsertedRangeReader(target); retained {
					learnReader = reader
					learnPre = pre
				}
			}
		}
		delRes = deliverer.Deliver(target, selectedText, strategy)
		if learnReader != nil {
			if delRes.Status == platform.DeliveryStatusDelivered {
				// 仅 Delivered 交接学习观察（所有权转移）；失败/未知/保留复制一律释放且不学习。
				// 投递期间的取消已推进代次，观察者将按 Epoch 拒绝重启。
				observer.ObserveDeliveredDelivery(DeliveredDeliveryContext{
					SessionID:     sid,
					Generation:    gen,
					DeliveredText: selectedText,
					Target:        target,
					DeliveredAt:   time.Now(),
					Reader:        learnReader,
					PreDelivery:   learnPre,
					Epoch:         learnEpoch,
				})
			} else {
				learnReader.Release()
			}
		}
	}

	// 记录可选本地历史（若关闭则由 HistoryAppender 严格跳过）
	if history != nil && strings.TrimSpace(selectedText) != "" {
		_ = history.AppendHistory(HistoryRecord{
			SessionID:  sid,
			RawText:    rawText,
			FinalText:  selectedText,
			Mode:       actualMode,
			TargetApp:  target.AppName,
			DurationMs: durationMs,
		})
	}

	c.mu.Lock()
	sess = c.matchSessionLocked(sid, gen)
	if sess == nil {
		// 即使在不可撤销投递后被外部状态覆盖，也绝不二次投递
		c.mu.Unlock()
		origSess.releaseBindingOnce()
		return
	}
	sess.deliveryResult = delRes
	finalState := StateCompleted
	var sErr *SessionError
	if delRes.Status == platform.DeliveryStatusFailed || delRes.Status == platform.DeliveryStatusUnknown {
		finalState = StateFailed
		sErr = &SessionError{
			Code:      "DELIVERY_" + strings.ToUpper(string(delRes.Status)),
			Message:   delRes.Reason,
			Retryable: false, // 禁止自动重试投递，防止重复上屏
		}
	}
	c.state = finalState
	finalSnap := c.buildSnapshotLocked(sess, finalState, sErr, "")
	c.lastSnap = finalSnap
	c.session = nil
	c.mu.Unlock()
	sess.releaseBindingOnce()

	c.emitState(finalSnap)
}

func (c *Coordinator) completeEmptySessionLocked(sess *activeSession, textMode string) SessionSnapshot {
	sess.selectedText = ""
	sess.actualMode = textMode
	sess.deliveryResult = platform.DeliveryResult{
		Status: platform.DeliveryStatusBlocked,
		Method: "none",
		Reason: "未识别到有效语音内容",
	}
	c.state = StateCompleted
	snap := c.buildSnapshotLocked(sess, StateCompleted, nil, "")
	c.lastSnap = snap
	c.session = nil
	return snap
}

func (c *Coordinator) failSession(sid string, gen uint64, code, message string, retryable bool) {
	c.mu.Lock()
	sess := c.matchSessionLocked(sid, gen)
	if sess == nil {
		c.mu.Unlock()
		return
	}
	sess.canceled = true
	if sess.maxTimer != nil {
		sess.maxTimer.Stop()
		sess.maxTimer = nil
	}
	if sess.cancelCtx != nil {
		sess.cancelCtx()
	}
	backendID := sess.backendSessionID
	speechRunner := c.deps.Speech
	stopCapture := sess.stopCapture
	c.state = StateFailed
	snap := c.buildSnapshotLocked(sess, StateFailed, &SessionError{
		Code:      code,
		Message:   message,
		Retryable: retryable,
	}, "")
	c.lastSnap = snap
	c.session = nil
	c.mu.Unlock()
	sess.releaseBindingOnce()

	if backendID != "" && speechRunner != nil {
		go func() {
			_ = speechRunner.CancelRealtime(backendID)
		}()
	}
	c.emitState(snap)
	if stopCapture != nil {
		stopCapture()
	}
}

// OnASRPartial 接收实时识别增量预览（严格校验 sessionID + generation，取消后丢弃）。
func (c *Coordinator) OnASRPartial(sessionID string, generation uint64, text string) {
	c.mu.Lock()
	sess := c.matchSessionLocked(sessionID, generation)
	if sess == nil || sess.voiceCommand != nil || (c.state != StateRecording && c.state != StateFinalizing) {
		c.mu.Unlock()
		return
	}
	sess.partialText = text
	snap := c.buildSnapshotLocked(sess, c.state, nil, c.lastSnap.CancelHint)
	c.lastSnap = snap
	c.mu.Unlock()

	c.emitState(snap)
}

// OnASRFinal 接收实时识别最终段（严格校验会话、代次与后端会话 ID）。
// 仅在切换模式录音阶段（含由 PTT 共享前缀升级）且未手动关闭语音指令时匹配指令；
// 命中后原子占有一次收尾并在独立 goroutine 执行停录与刷尾，绝不阻塞事件回调。
func (c *Coordinator) OnASRFinal(sessionID string, generation uint64, backendSessionID string, segmentID int, revision int, rawText string) {
	c.mu.Lock()
	sess := c.matchSessionLocked(sessionID, generation)
	if sess == nil || sess.voiceCommand != nil || backendSessionID == "" || sess.backendSessionID != backendSessionID ||
		(c.state != StateRecording && c.state != StateFinalizing) {
		c.mu.Unlock()
		return
	}
	action := VoiceCommandNone
	if sess.voiceCommandMode != VoiceCommandModeOff && c.state == StateRecording && !sess.stopRequested {
		// Both ASR engines commit positive segment IDs in strictly increasing order.
		if segmentID <= sess.lastCommandSegment || revision < 1 {
			c.mu.Unlock()
			return
		}
		sess.lastCommandSegment = segmentID
		if sess.trigger == TriggerToggle {
			action = matchVoiceCommand(sess.voiceCommandMode, sess.voicePhrases, rawText)
		}
	}
	if action == VoiceCommandNone {
		sess.partialText = rawText
		snap := c.buildSnapshotLocked(sess, c.state, nil, c.lastSnap.CancelHint)
		c.lastSnap = snap
		c.mu.Unlock()
		c.emitState(snap)
		return
	}

	sess.partialText = ""
	sess.voiceCommand = &matchedVoiceCommand{
		action:    action,
		segmentID: segmentID,
		revision:  revision,
		rawText:   rawText,
	}
	if sess.maxTimer != nil {
		sess.maxTimer.Stop()
		sess.maxTimer = nil
	}
	sid := sess.id
	gen := sess.generation
	c.state = StateFinalizing
	sess.stopRequested = true
	hint := "检测到结束指令，正在收尾识别..."
	if action == VoiceCommandCancel {
		hint = "检测到取消指令，正在收尾..."
	}
	finalizingSnap := c.buildSnapshotLocked(sess, StateFinalizing, nil, hint)
	c.lastSnap = finalizingSnap
	c.mu.Unlock()

	c.emitState(finalizingSnap)
	go c.runFinalizeAndDeliver(sid, gen)
}

// OnAudioLevel 更新当前活跃会话的实时音频电平（严格校验 generation）。
func (c *Coordinator) OnAudioLevel(sessionID string, generation uint64, level float64) {
	c.mu.Lock()
	sess := c.matchSessionLocked(sessionID, generation)
	if sess == nil || c.state != StateRecording {
		c.mu.Unlock()
		return
	}
	sess.level = level
	snap := c.buildSnapshotLocked(sess, c.state, nil, c.lastSnap.CancelHint)
	c.lastSnap = snap
	c.mu.Unlock()

	c.emitState(snap)
}

func (c *Coordinator) matchSessionLocked(sid string, gen uint64) *activeSession {
	if c.session == nil {
		return nil
	}
	if c.session.id != sid || c.session.generation != gen || c.session.canceled {
		return nil
	}
	return c.session
}

func (c *Coordinator) buildSnapshotLocked(sess *activeSession, st State, err *SessionError, cancelHint string) SessionSnapshot {
	return SessionSnapshot{
		SessionID:      sess.id,
		Generation:     sess.generation,
		State:          st,
		TriggerMode:    sess.trigger,
		TextMode:       sess.textMode,
		ActualMode:     sess.actualMode,
		Target:         sess.target,
		PartialText:    sess.partialText,
		RawText:        sess.rawText,
		SelectedText:   sess.selectedText,
		DeliveryResult: sess.deliveryResult,
		Level:          sess.level,
		DurationMs:     time.Since(sess.startedAt).Milliseconds(),
		FallbackReason: sess.fallbackReason,
		Error:          err,
		CancelHint:     cancelHint,
		UpdatedAt:      time.Now(),
	}
}

func (c *Coordinator) emitState(snap SessionSnapshot) {
	if c.deps.HUD != nil {
		c.hudMu.Lock()
		// cfg 读取与代次守卫必须在 mu 内完成，与 UpdateConfig 的写互斥（修复数据竞态）。
		c.mu.Lock()
		showHUD := c.cfg.ShowHUD
		shouldSync := c.hudShouldSyncLocked(snap)
		c.mu.Unlock()
		if shouldSync {
			c.syncNativeHUD(snap, showHUD)
		}
		c.hudMu.Unlock()
	}
	if c.deps.OnState != nil {
		c.deps.OnState(snap)
	}
}

// hudShouldSyncLocked 判定原生 HUD 同步是否应接受该快照（mu 持有时调用）：
// 迟到于已处理终态的同代帧、旧代帧一律忽略，防止复活/覆盖终态面板；新代次重置守卫。
func (c *Coordinator) hudShouldSyncLocked(snap SessionSnapshot) bool {
	if snap.State == StateIdle {
		c.hudGen = 0
		c.hudTerminal = false
		return true
	}
	if snap.Generation == 0 {
		return c.hudGen == 0
	}
	if snap.Generation < c.hudGen {
		return false
	}
	if snap.Generation == c.hudGen && c.hudTerminal {
		return false
	}
	if snap.Generation > c.hudGen {
		c.hudGen = snap.Generation
		c.hudTerminal = false
	}
	if isTerminalOrIdle(snap.State) {
		c.hudTerminal = true
	}
	return true
}

// syncNativeHUD 同步原生非激活 HUD：遵守 ShowHUD 开关；成功/取消等终态收起面板；
// 投递受阻或失败终态保留面板并带上保留文本，主窗口隐藏时仍可读、仍可手动复制。
func (c *Coordinator) syncNativeHUD(snap SessionSnapshot, showHUD bool) {
	if !showHUD || snap.State == StateIdle {
		c.deps.HUD.Hide()
		return
	}
	terminal := isTerminalOrIdle(snap.State)
	dr := snap.DeliveryResult
	retainedTerminal := terminal && (dr.RetainedForCopy ||
		dr.Status == platform.DeliveryStatusBlocked ||
		dr.Status == platform.DeliveryStatusFailed ||
		dr.Status == platform.DeliveryStatusUnknown ||
		snap.Error != nil)
	if terminal && !retainedTerminal {
		if snap.State == StateCompleted && dr.Status == platform.DeliveryStatusDelivered {
			if hud, ok := c.deps.HUD.(interface{ ShowSuccess(string) }); ok {
				hud.ShowSuccess(snap.SessionID)
				return
			}
		}
		c.deps.HUD.Hide()
		return
	}
	errMsg := ""
	if snap.Error != nil {
		errMsg = snap.Error.Message
	}
	if errMsg == "" {
		errMsg = dr.Reason
	}
	preview := snap.PartialText
	if retainedTerminal {
		preview = snap.SelectedText
	}
	hudState := string(snap.State)
	if snap.TransientResult && dr.RetainedForCopy {
		hudState = "draft"
	}
	c.deps.HUD.Show(platform.HudViewState{
		DeliveryStatus: dr.Status,
		Visible:        true,
		SessionID:      snap.SessionID,
		State:          hudState,
		TextMode:       snap.TextMode,
		Level:          snap.Level,
		DurationMs:     snap.DurationMs,
		PreviewText:    preview,
		ErrorMessage:   errMsg,
	})
}

// targetBlockReason 判定起始目标是否可信到允许进入投递器复核（同一元素复核由平台层完成）。
func targetBlockReason(target platform.TargetInfo, captureErr error) (string, bool) {
	if captureErr == platform.ErrPermissionDenied {
		return "未授予辅助功能权限", false
	}
	if captureErr != nil {
		return "开始捕获目标失败，已保留结果供手动复制", false
	}
	if !target.Verified {
		reason := target.Reason
		if strings.TrimSpace(reason) == "" {
			reason = "开始目标不可验证，已保留结果供手动复制"
		}
		return reason, false
	}
	if isSecureTarget(target) {
		return "开始目标为密码输入框，已保留结果供手动复制", false
	}
	if !target.IsEditable {
		return "开始目标不可编辑，已保留结果供手动复制", false
	}
	return "", true
}

// realtimeModeForTextMode 映射实时会话模式：Raw 传 raw，Fast 传 fast，
// Smart/Rewrite 实时阶段保持 fast（不调用 LLM），润色仅在最终阶段显式进行。
func realtimeModeForTextMode(textMode string) string {
	if normalizeTextMode(textMode) == "raw" {
		return "raw"
	}
	return "fast"
}

func isTerminalOrIdle(s State) bool {
	return s == StateIdle || s == StateCompleted || s == StateFailed || s == StateCancelled
}

func normalizeTextMode(raw string) string {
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
