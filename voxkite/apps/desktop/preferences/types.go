package preferences

import (
	"errors"
	"github.com/ipadroid/voxkite/internal/wake"
	"time"
)

// 存储目录与文件权限常量。
const (
	AppConfigDirName = "VoxkiteDesktop"
	DirPermission    = 0o700
	FilePermission   = 0o600

	DefaultLanguage             = "zh-CN"
	DefaultTheme                = "light"
	DefaultFontSize             = 17
	MinFontSize                 = 15
	MaxFontSize                 = 22
	MinServicePort              = 1024
	MaxServicePort              = 65535
	DefaultPerformanceMode      = "balanced"
	DefaultTextMode             = "fast"
	DefaultVoiceCommandLanguage = "zh-en"
	DefaultRewriteProtection    = "strict"
	RewriteProtectionStrict     = "strict"
	RewriteProtectionBalanced   = "balanced"
	RewriteProtectionOff        = "off"
	DefaultIdleUnloadSeconds    = 300
	DefaultRetentionDays        = 30
	DefaultMaxHistoryEntries    = 500

	CaptionPunctuationRaw      = "raw"
	CaptionPunctuationAuto     = "auto"
	CaptionPunctuationAccurate = "accurate"
	DefaultCaptionPunctuation  = CaptionPunctuationAuto
)

// 业务校验错误，供上层服务映射为结构化 ServiceError。
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrConflict        = errors.New("conflict")
	ErrNotFound        = errors.New("not found")
	ErrForbiddenURL    = errors.New("forbidden settings url")
)

// GeneralPreferences 描述通用应用设置。
type GeneralPreferences struct {
	Language           string   `json:"language"`
	Theme              string   `json:"theme"`
	FontSize           int      `json:"fontSize,omitempty"`
	ServicePort        int      `json:"servicePort,omitempty"`
	HideToTrayOnClose  bool     `json:"hideToTrayOnClose"`
	KeepDaemonOnExit   bool     `json:"keepDaemonOnExit"`
	ModelCacheDir      string   `json:"modelCacheDir,omitempty"`
	AutoLoadModels     []string `json:"autoLoadModels,omitempty"`
	KeepModelsResident bool     `json:"keepModelsResident"`
}

// AudioPreferences 描述音频设备偏好（不存原始音频）。
type AudioPreferences struct {
	ASRModel           string `json:"asrModel,omitempty"`
	TTSModel           string `json:"ttsModel,omitempty"`
	LLMModel           string `json:"llmModel,omitempty"`
	CaptionModel       string `json:"captionModel,omitempty"`
	CaptionPunctuation string `json:"captionPunctuation,omitempty"`
	DictationModel     string `json:"dictationModel,omitempty"`

	InputDeviceID  string `json:"inputDeviceId"`
	OutputDeviceID string `json:"outputDeviceId"`
	AutoGain       bool   `json:"autoGain"`
}

// PerformancePreferences 描述资源与空闲卸载策略。
type PerformancePreferences struct {
	RestrictModelStartup bool   `json:"restrictModelStartup"`
	Profile              string `json:"profile"`
	IdleUnloadEnabled    bool   `json:"idleUnloadEnabled"`
	IdleUnloadSeconds    int    `json:"idleUnloadSeconds"`
}

// TextProcessingPreferences 描述文本处理默认模式与改写保护策略。
type TextProcessingPreferences struct {
	DefaultMode       string `json:"defaultMode"`
	RewriteProtection string `json:"rewriteProtection,omitempty"`
}

// DictationPreferences 描述语音输入热键与 HUD 默认偏好。
type DictationPreferences struct {
	VoicePhrases         wake.Phrases `json:"voicePhrases"`
	WakeEnabled          bool         `json:"wakeEnabled"`
	VoiceCommandLanguage string       `json:"voiceCommandLanguage"`
	VoiceCommands        string       `json:"voiceCommands"`
	PTTHotkey            string       `json:"pttHotkey"`
	ToggleHotkey         string       `json:"toggleHotkey"`
	PTTEnabled           bool         `json:"pttEnabled"`
	ToggleEnabled        bool         `json:"toggleEnabled"`
	HUDStyle             string       `json:"hudStyle"`
	ShowHUD              bool         `json:"showHud"`
}

// PrivacyPreferences 描述隐私边界，默认且强制禁止后台录音存储、遥测和云同步。
type PrivacyPreferences struct {
	SaveAudio        bool `json:"saveAudio"`
	TelemetryEnabled bool `json:"telemetryEnabled"`
	CloudSyncEnabled bool `json:"cloudSyncEnabled"`
}

// Preferences 为桌面端统一本地配置结构（严禁存放 Token）。
type Preferences struct {
	Version        int                       `json:"version"`
	General        GeneralPreferences        `json:"general"`
	Audio          AudioPreferences          `json:"audio"`
	Performance    PerformancePreferences    `json:"performance"`
	TextProcessing TextProcessingPreferences `json:"textProcessing"`
	Dictation      DictationPreferences      `json:"dictation"`
	Privacy        PrivacyPreferences        `json:"privacy"`
	UpdatedAt      time.Time                 `json:"updatedAt"`
}

// DefaultPreferences 返回符合 D00/D09 安全隐私基线的默认配置。
func DefaultPreferences() Preferences {
	return Preferences{
		Version: 1,
		General: GeneralPreferences{
			Language:          DefaultLanguage,
			Theme:             DefaultTheme,
			FontSize:          DefaultFontSize,
			HideToTrayOnClose: true,
			KeepDaemonOnExit:  true,
		},
		Audio: AudioPreferences{
			CaptionPunctuation: DefaultCaptionPunctuation,
			InputDeviceID:      "",
			OutputDeviceID:     "",
			AutoGain:           false,
		},
		Performance: PerformancePreferences{
			Profile:           DefaultPerformanceMode,
			IdleUnloadEnabled: true,
			IdleUnloadSeconds: DefaultIdleUnloadSeconds,
		},
		TextProcessing: TextProcessingPreferences{
			DefaultMode:       DefaultTextMode,
			RewriteProtection: DefaultRewriteProtection,
		},
		Dictation: DictationPreferences{
			VoicePhrases:         wake.Defaults(),
			VoiceCommandLanguage: DefaultVoiceCommandLanguage,
			VoiceCommands:        "off",
			PTTHotkey:            "RightOption",
			ToggleHotkey:         "Option+Space",
			PTTEnabled:           true,
			ToggleEnabled:        true,
			HUDStyle:             "capsule", ShowHUD: true,
		},
		Privacy: PrivacyPreferences{
			SaveAudio:        false,
			TelemetryEnabled: false,
			CloudSyncEnabled: false,
		},
	}
}

// VocabularyTerm 表示单条个人词典条目。
// Source 为常见误识别或待替换词，Target 为期望输出的正确词汇。
type VocabularyTerm struct {
	ID            string    `json:"id"`
	Source        string    `json:"source"`
	Target        string    `json:"target"`
	Scope         string    `json:"scope"`
	CaseSensitive bool      `json:"caseSensitive"`
	Enabled       bool      `json:"enabled"`
	Note          string    `json:"note,omitempty"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
}

// HistoryConfig 描述可选本地历史开关及保留策略。
type HistoryConfig struct {
	Enabled       bool      `json:"enabled"`
	RetentionDays int       `json:"retentionDays"`
	MaxEntries    int       `json:"maxEntries"`
	UpdatedAt     time.Time `json:"updatedAt,omitempty"`
}

// DefaultHistoryConfig 返回默认关闭的本地历史配置。
func DefaultHistoryConfig() HistoryConfig {
	return HistoryConfig{
		Enabled:       false,
		RetentionDays: DefaultRetentionDays,
		MaxEntries:    DefaultMaxHistoryEntries,
	}
}

// HistoryItem 表示一条本地文本输入历史（绝不含音频或剪贴板备份）。
type HistoryItem struct {
	ID        string    `json:"id"`
	Text      string    `json:"text"`
	Mode      string    `json:"mode"`
	Source    string    `json:"source"`
	Status    string    `json:"status"`
	TargetApp string    `json:"targetApp,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

// AppendHistoryRequest 描述写入本地历史的请求载荷。
type AppendHistoryRequest struct {
	Text      string `json:"text"`
	Mode      string `json:"mode"`
	Source    string `json:"source"`
	Status    string `json:"status"`
	TargetApp string `json:"targetApp,omitempty"`
}

// AppendHistoryResult 描述写入本地历史的结果；关闭时 Skipped=true 且不落盘。
type AppendHistoryResult struct {
	Saved   bool         `json:"saved"`
	Skipped bool         `json:"skipped"`
	Reason  string       `json:"reason,omitempty"`
	Item    *HistoryItem `json:"item,omitempty"`
}

// PermissionKind 标识受检的原生系统权限类型。
type PermissionKind string

const (
	PermissionMicrophone      PermissionKind = "microphone"
	PermissionAccessibility   PermissionKind = "accessibility"
	PermissionInputMonitoring PermissionKind = "input_monitoring"
)

// PermissionState 标识系统权限的真实授权状态。
type PermissionState string

const (
	StateGranted       PermissionState = "granted"
	StateDenied        PermissionState = "denied"
	StateNotDetermined PermissionState = "not_determined"
	StateRestricted    PermissionState = "restricted"
	StateUnknown       PermissionState = "unknown"
)

// PermissionStatus 描述单项系统权限的实时状态与设置引导 URL。
type PermissionStatus struct {
	Kind        PermissionKind  `json:"kind"`
	State       PermissionState `json:"state"`
	Granted     bool            `json:"granted"`
	CanPrompt   bool            `json:"canPrompt"`
	Description string          `json:"description"`
	SettingsURL string          `json:"settingsUrl"`
}

// PermissionSummary 汇总所有必需或可选的原生权限状态。
type PermissionSummary struct {
	Microphone      PermissionStatus `json:"microphone"`
	Accessibility   PermissionStatus `json:"accessibility"`
	InputMonitoring PermissionStatus `json:"inputMonitoring"`
	Platform        string           `json:"platform"`
	CheckedAt       time.Time        `json:"checkedAt"`
}

// PermissionChecker 定义 D00 契约 §4.3 要求的原生权限检查与受控设置跳转接口。
type PermissionChecker interface {
	CheckMicrophone() PermissionStatus
	CheckAccessibility() PermissionStatus
	CheckInputMonitoring() PermissionStatus
	CheckAll() PermissionSummary
	OpenSettings(kind PermissionKind) error
}
