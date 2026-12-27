package dictation

import (
	"context"
	"errors"
	"github.com/ipadroid/voxkite/internal/wake"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

// 标准状态机错误。
var (
	ErrBusy            = errors.New("dictation session is already active")
	ErrNotActive       = errors.New("no active dictation session")
	ErrInvalidConfig   = errors.New("invalid dictation configuration")
	ErrPermissionCheck = errors.New("required system permission missing")
)

// State 表示系统级语音输入单 Coordinator 状态机状态。
type State string

const (
	StateIdle       State = "idle"
	StatePreparing  State = "preparing"
	StateRecording  State = "recording"
	StateFinalizing State = "finalizing"
	StateRewriting  State = "rewriting"
	StateDelivering State = "delivering"
	StateCompleted  State = "completed"
	StateFailed     State = "failed"
	StateCancelled  State = "cancelled"
)

// TriggerMode 表示本次听写会话的触发方式。
type TriggerMode string

const (
	TriggerPTT    TriggerMode = "ptt"
	TriggerToggle TriggerMode = "toggle"
	TriggerManual TriggerMode = "manual"
)

// DefaultMaxRecordingDuration 是录音最大安全超时，防止丢失释放事件导致无限录音。
const DefaultMaxRecordingDuration = 120 * time.Second

// DefaultToggleDebounce 是 Toggle 快捷键防机械抖动/快速连击的默认去抖窗口。
const DefaultToggleDebounce = 40 * time.Millisecond

// Config 描述 Coordinator 运行配置。
type Config struct {
	TextMode             string                    `json:"textMode"` // 默认 "fast"
	Language             string                    `json:"language"`
	DeviceID             string                    `json:"deviceId"`
	Model                string                    `json:"model"`
	ShowHUD              bool                      `json:"showHud"`
	MaxRecordingDuration time.Duration             `json:"-"`
	ToggleDebounce       time.Duration             `json:"-"`
	DeliveryStrategy     platform.DeliveryStrategy `json:"-"`
	Hotkey               platform.HotkeyConfig     `json:"hotkey"`
}

// DefaultConfig 返回符合 D06 安全基线的默认配置（默认 Fast、显示 HUD、120s 安全超时）。
func DefaultConfig() Config {
	return Config{
		TextMode:             "fast",
		ShowHUD:              true,
		MaxRecordingDuration: DefaultMaxRecordingDuration,
		DeliveryStrategy:     platform.DeliveryStrategyAuto,
		Hotkey: platform.HotkeyConfig{
			PTTHotkey:     "RightOption",
			ToggleHotkey:  "Option+Space",
			PTTEnabled:    true,
			ToggleEnabled: true,
		},
	}
}

// SessionError 描述脱敏后的会话错误信息（不含 Token/PCM/用户文本）。
type SessionError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
}

// SessionSnapshot 描述发往前端 `dictation.state` 与 HUD 的权威状态快照。
type SessionSnapshot struct {
	SessionID      string                  `json:"sessionId"`
	Generation     uint64                  `json:"generation"`
	State          State                   `json:"state"`
	TriggerMode    TriggerMode             `json:"triggerMode,omitempty"`
	TextMode       string                  `json:"textMode"`
	ActualMode     string                  `json:"actualMode,omitempty"`
	Target         platform.TargetInfo     `json:"target"`
	PartialText    string                  `json:"partialText,omitempty"`
	RawText        string                  `json:"rawText,omitempty"`
	SelectedText   string                  `json:"selectedText,omitempty"`
	DeliveryResult platform.DeliveryResult `json:"deliveryResult"`
	Level          float64                 `json:"level"`
	DurationMs     int64                   `json:"durationMs"`
	FallbackReason string                  `json:"fallbackReason,omitempty"`
	Error          *SessionError           `json:"error,omitempty"`
	CancelHint     string                  `json:"cancelHint,omitempty"`
	UpdatedAt      time.Time               `json:"updatedAt"`

	// TransientResult restricts a voice-canceled draft to the current snapshot.
	// It must never be copied into a cross-session last-result cache.
	TransientResult bool `json:"-"`
}

// SpeechRunner 抽象底层实时语音识别能力（由 SpeechService 适配）。
type SpeechRunner interface {
	StartRealtime(ctx context.Context, deviceID, model, language, mode string) (backendSessionID string, err error)
	StopRealtime(backendSessionID string) (rawText string, err error)
	CancelRealtime(backendSessionID string) error
}

// RewriteResult 描述最终文本处理结果。
type RewriteResult struct {
	SelectedText   string
	ActualMode     string
	FallbackReason string
	LLMInvoked     bool
}

// RewriteRunner 抽象最终阶段文本处理能力（由 RewriteService 适配）。
type RewriteRunner interface {
	ProcessText(ctx context.Context, text string, mode string, protectedTerms []string) (RewriteResult, error)
}

// VocabApplier 抽象个人词典替换与保护词提取（由 PreferenceService 适配）。
type VocabApplier interface {
	ApplyEnabledTerms(text string, scope string) (string, error)
	ProtectedTerms() []string
}

// HistoryRecord 描述写入本地可选历史的记录项（不含原始音频）。
type HistoryRecord struct {
	SessionID  string
	RawText    string
	FinalText  string
	Mode       string
	TargetApp  string
	DurationMs int64
}

// HistoryAppender 抽象可选本地历史写入（由 PreferenceService 适配，关闭时不落盘）。
type HistoryAppender interface {
	AppendHistory(rec HistoryRecord) error
}

// Dependencies 汇总 Coordinator 所需全部依赖。
type Dependencies struct {
	// VoiceCommands reads the in-memory preference under the coordinator lock.
	// It must not call back into the coordinator. Nil disables commands.
	VoiceCommands func() string
	VoicePhrases  func() wake.Phrases
	Hotkey        platform.HotkeyProvider
	Focus         platform.FocusInspector
	Deliverer     platform.TextDeliverer
	HUD           platform.HudWindow
	Speech        SpeechRunner
	Rewrite       RewriteRunner
	Vocab         VocabApplier
	History       HistoryAppender
	OnState       func(SessionSnapshot)
}
