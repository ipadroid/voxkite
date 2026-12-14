package platform

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// 标准平台错误定义。
var (
	ErrPlatformUnsupported = errors.New("platform adapter unsupported on current os/arch")
	ErrPermissionDenied    = errors.New("system permission denied")
	ErrHotkeyInvalid       = errors.New("invalid hotkey configuration")
	ErrHotkeyConflict      = errors.New("hotkey conflicts with another binding")
	ErrTargetUnverified    = errors.New("target focus or security attributes unverified")
	ErrTargetSecureField   = errors.New("target is a secure password field")
	ErrTargetChanged       = errors.New("target application or window changed")
)

// HotkeyConfig 描述全局热键配置。
type HotkeyConfig struct {
	PTTHotkey     string `json:"pttHotkey"`
	ToggleHotkey  string `json:"toggleHotkey"`
	PTTEnabled    bool   `json:"pttEnabled"`
	ToggleEnabled bool   `json:"toggleEnabled"`
}

// HotkeyEventKind 描述热键事件类型。
type HotkeyEventKind string

const (
	HotkeyEventPTTDown HotkeyEventKind = "ptt_down"
	HotkeyEventPTTUp   HotkeyEventKind = "ptt_up"
	HotkeyEventToggle  HotkeyEventKind = "toggle"
	HotkeyEventEscape  HotkeyEventKind = "escape"
)

// HotkeyEvent 描述一次全局热键触发事件。
type HotkeyEvent struct {
	Kind      HotkeyEventKind `json:"kind"`
	Binding   string          `json:"binding"`
	Timestamp time.Time       `json:"timestamp"`
}

// HotkeyConflict 描述热键配置中的冲突或系统保留键警告。
type HotkeyConflict struct {
	Field    string `json:"field"` // pttHotkey / toggleHotkey
	Code     string `json:"code"`  // duplicate / system_reserved / invalid_format
	Message  string `json:"message"`
	Severity string `json:"severity"` // error / warning
}

// HotkeyProvider 定义跨平台全局热键监听接口（D00 契约 §4.3）。
type HotkeyProvider interface {
	Register(cfg HotkeyConfig) error
	Events() <-chan HotkeyEvent
	Unregister() error
	Close() error
}

// TargetInfo 描述触发或投递时刻的前台目标应用与焦点元素信息。
type TargetInfo struct {
	PID            int       `json:"pid"`
	BundleID       string    `json:"bundleId"`
	AppName        string    `json:"appName"`
	WindowTitle    string    `json:"windowTitle,omitempty"`
	ElementRole    string    `json:"elementRole,omitempty"`
	ElementSubrole string    `json:"elementSubrole,omitempty"`
	IsEditable     bool      `json:"isEditable"`
	IsSecureField  bool      `json:"isSecureField"`
	Verified       bool      `json:"verified"`
	Reason         string    `json:"reason,omitempty"`
	CapturedAt     time.Time `json:"capturedAt"`
}

// TargetVerifyResult 描述投递前目标身份与安全属性复核结果。
type TargetVerifyResult struct {
	Valid   bool       `json:"valid"`
	Blocked bool       `json:"blocked"`
	Reason  string     `json:"reason,omitempty"`
	Current TargetInfo `json:"current"`
}

// FocusInspector 定义前台目标捕获与安全复核接口（D00 契约 §4.3）。
type FocusInspector interface {
	CaptureTarget() (TargetInfo, error)
	VerifyTarget(expected TargetInfo) (TargetVerifyResult, error)
}

// DeliveryStrategy 描述文本投递策略。
type DeliveryStrategy string

const (
	// DeliveryStrategyAuto 优先检查原生 AX 可写性，否则使用条件剪贴板粘贴回退（同一会话绝不依次盲试）。
	DeliveryStrategyAuto DeliveryStrategy = "auto"
	// DeliveryStrategyPaste 仅使用条件剪贴板粘贴回退。
	DeliveryStrategyPaste DeliveryStrategy = "paste"
	// DeliveryStrategyAXOnly 仅使用原生 AX 插入。
	DeliveryStrategyAXOnly DeliveryStrategy = "ax_only"
)

// DeliveryStatus 描述单次文本投递终态。
type DeliveryStatus string

const (
	DeliveryStatusDelivered DeliveryStatus = "delivered"
	DeliveryStatusBlocked   DeliveryStatus = "blocked"
	DeliveryStatusFailed    DeliveryStatus = "failed"
	DeliveryStatusUnknown   DeliveryStatus = "unknown"
)

// DeliveryResult 描述文本投递结果（不含剪贴板备份或识别文本）。
type DeliveryResult struct {
	Status            DeliveryStatus `json:"status"`
	Method            string         `json:"method,omitempty"` // ax_insert / paste / none
	Reason            string         `json:"reason,omitempty"`
	ClipboardRestored bool           `json:"clipboardRestored"`
	RetainedForCopy   bool           `json:"retainedForCopy"`
}

// TextDeliverer 定义一次性安全文本投递接口（D00 契约 §4.3）。
type TextDeliverer interface {
	Deliver(target TargetInfo, text string, strategy DeliveryStrategy) DeliveryResult
}

// HudViewState 描述悬浮窗需要同步的精简状态。
type HudViewState struct {
	DeliveryStatus DeliveryStatus `json:"-"`
	Visible        bool           `json:"visible"`
	SessionID      string         `json:"sessionId,omitempty"`
	State          string         `json:"state"`
	TextMode       string         `json:"textMode"`
	Level          float64        `json:"level"`
	DurationMs     int64          `json:"durationMs"`
	PreviewText    string         `json:"previewText,omitempty"`
	ErrorMessage   string         `json:"errorMessage,omitempty"`
}

// HudWindow 定义非抢焦点悬浮窗控制接口（D00 契约 §4.3）。
type HudWindow interface {
	Show(state HudViewState)
	Hide()
	SetNonActivating()
}

// Adapter 汇总 D06 所需的平台原生适配器能力。
type Adapter struct {
	Hotkey    HotkeyProvider
	Focus     FocusInspector
	Deliverer TextDeliverer
	HUD       HudWindow
}

// PermissionProbe 描述当前平台辅助功能与输入监听权限探针结果。
type PermissionProbe struct {
	Accessibility   bool `json:"accessibility"`
	InputMonitoring bool `json:"inputMonitoring"`
}

// RecoverableHotkeyProvider 为支持休眠唤醒/权限恢复自愈的扩展热键接口（可选实现）。
type RecoverableHotkeyProvider interface {
	HotkeyProvider
	IsHealthy() bool
	Recover() error
}

// HotkeySpec 表示解析后的标准热键规格。
type HotkeySpec struct {
	Raw          string
	IsSingleMod  bool
	ModifierOnly string // RightOption / LeftOption / RightCommand / LeftCommand / RightControl / LeftControl / Fn
	Modifiers    []string
	Key          string
}

var systemReservedCombos = map[string]string{
	"Cmd+Space":     "与系统 Spotlight 搜索快捷键冲突",
	"Command+Space": "与系统 Spotlight 搜索快捷键冲突",
	"Cmd+Tab":       "与系统应用切换快捷键冲突",
	"Command+Tab":   "与系统应用切换快捷键冲突",
	"Cmd+Q":         "与系统退出应用快捷键冲突",
	"Command+Q":     "与系统退出应用快捷键冲突",
	"Cmd+W":         "与系统关闭窗口快捷键冲突",
	"Command+W":     "与系统关闭窗口快捷键冲突",
	"Cmd+V":         "与系统粘贴快捷键冲突",
	"Command+V":     "与系统粘贴快捷键冲突",
	"Esc":           "Esc 保留用于取消当前语音输入",
	"Escape":        "Esc 保留用于取消当前语音输入",
}

// ParseHotkeySpec 解析并校验热键字符串。
func ParseHotkeySpec(raw string) (HotkeySpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return HotkeySpec{}, fmt.Errorf("%w: 空快捷键", ErrHotkeyInvalid)
	}

	switch normalizeToken(trimmed) {
	case "RightOption", "LeftOption", "RightCommand", "LeftCommand", "RightControl", "LeftControl", "Fn":
		return HotkeySpec{
			Raw:          trimmed,
			IsSingleMod:  true,
			ModifierOnly: normalizeToken(trimmed),
		}, nil
	}

	parts := strings.Split(trimmed, "+")
	if len(parts) < 2 {
		return HotkeySpec{}, fmt.Errorf("%w: 组合键必须包含修饰键与主键 (%s)", ErrHotkeyInvalid, trimmed)
	}

	var mods []string
	seenMod := make(map[string]bool)
	for i := 0; i < len(parts)-1; i++ {
		mod := normalizeModifier(parts[i])
		if mod == "" {
			return HotkeySpec{}, fmt.Errorf("%w: 未知修饰键 %q", ErrHotkeyInvalid, parts[i])
		}
		if !seenMod[mod] {
			seenMod[mod] = true
			mods = append(mods, mod)
		}
	}
	key := normalizeKey(parts[len(parts)-1])
	if key == "" {
		return HotkeySpec{}, fmt.Errorf("%w: 无效主键 %q", ErrHotkeyInvalid, parts[len(parts)-1])
	}
	return HotkeySpec{
		Raw:       trimmed,
		Modifiers: mods,
		Key:       key,
	}, nil
}

// DetectHotkeyConflicts 检测 PTT/Toggle 热键配置的冲突与系统保留警告。
func DetectHotkeyConflicts(cfg HotkeyConfig) []HotkeyConflict {
	var conflicts []HotkeyConflict

	var pttSpec, toggleSpec HotkeySpec
	var pttOK, toggleOK bool

	if cfg.PTTEnabled {
		spec, err := ParseHotkeySpec(cfg.PTTHotkey)
		if err != nil {
			conflicts = append(conflicts, HotkeyConflict{
				Field:    "pttHotkey",
				Code:     "invalid_format",
				Message:  err.Error(),
				Severity: "error",
			})
		} else {
			pttSpec = spec
			pttOK = true
			if msg, ok := systemReservedCombos[canonicalHotkey(spec)]; ok {
				conflicts = append(conflicts, HotkeyConflict{
					Field:    "pttHotkey",
					Code:     "system_reserved",
					Message:  msg,
					Severity: "warning",
				})
			}
		}
	}

	if cfg.ToggleEnabled {
		spec, err := ParseHotkeySpec(cfg.ToggleHotkey)
		if err != nil {
			conflicts = append(conflicts, HotkeyConflict{
				Field:    "toggleHotkey",
				Code:     "invalid_format",
				Message:  err.Error(),
				Severity: "error",
			})
		} else {
			toggleSpec = spec
			toggleOK = true
			if msg, ok := systemReservedCombos[canonicalHotkey(spec)]; ok {
				conflicts = append(conflicts, HotkeyConflict{
					Field:    "toggleHotkey",
					Code:     "system_reserved",
					Message:  msg,
					Severity: "warning",
				})
			}
		}
	}

	if pttOK && toggleOK && canonicalHotkey(pttSpec) == canonicalHotkey(toggleSpec) {
		conflicts = append(conflicts, HotkeyConflict{
			Field:    "toggleHotkey",
			Code:     "duplicate",
			Message:  "按住说话 (PTT) 与切换录音 (Toggle) 快捷键不能相同",
			Severity: "error",
		})
	}

	return conflicts
}

func canonicalHotkey(s HotkeySpec) string {
	if s.IsSingleMod {
		return s.ModifierOnly
	}
	return strings.Join(append(append([]string(nil), s.Modifiers...), s.Key), "+")
}

func normalizeToken(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "rightoption", "rightalt", "roption", "ralt":
		return "RightOption"
	case "leftoption", "leftalt", "loption", "lalt":
		return "LeftOption"
	case "rightcommand", "rightcmd", "rcommand", "rcmd":
		return "RightCommand"
	case "leftcommand", "leftcmd", "lcommand", "lcmd":
		return "LeftCommand"
	case "rightcontrol", "rightctrl", "rcontrol", "rctrl":
		return "RightControl"
	case "leftcontrol", "leftctrl", "lcontrol", "lctrl":
		return "LeftControl"
	case "fn", "globe":
		return "Fn"
	default:
		return strings.TrimSpace(t)
	}
}

func normalizeModifier(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "option", "alt":
		return "Option"
	case "cmd", "command", "meta", "super":
		return "Cmd"
	case "ctrl", "control":
		return "Ctrl"
	case "shift":
		return "Shift"
	default:
		return ""
	}
}

func normalizeKey(t string) string {
	s := strings.ToLower(strings.TrimSpace(t))
	switch s {
	case "space", "spacebar":
		return "Space"
	case "enter", "return":
		return "Return"
	case "tab":
		return "Tab"
	case "esc", "escape":
		return "Esc"
	case "backspace", "delete":
		return "Backspace"
	case "f1", "f2", "f3", "f4", "f5", "f6", "f7", "f8", "f9", "f10", "f11", "f12":
		return strings.ToUpper(s)
	default:
		if len(s) == 1 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= '0' && s[0] <= '9')) {
			return strings.ToUpper(s)
		}
		return ""
	}
}

// CaptionWindow presents only live ASR text. The event pump owns Close.
type CaptionWindow interface {
	Update(text string, final bool)
	Close()
}
