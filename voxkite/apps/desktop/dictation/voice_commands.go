package dictation

import (
	"strings"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/internal/wake"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// 语音指令模式合法值（与偏好 dictation.voiceCommands 一致）。
const (
	VoiceCommandModeOff  = "off"
	VoiceCommandModeZH   = "zh"
	VoiceCommandModeEN   = "en"
	VoiceCommandModeZHEN = "zh-en"
)

// VoiceCommandAction 表示识别到的语音指令动作。
type VoiceCommandAction string

const (
	VoiceCommandNone   VoiceCommandAction = ""
	VoiceCommandFinish VoiceCommandAction = "finish"
	VoiceCommandCancel VoiceCommandAction = "cancel"
)

// StopResult 描述一次停录的完整结果（供支持分段复核的适配器返回）。
type StopResult struct {
	RawText      string
	SelectedText string
	Segments     []speech.Segment
}

// voiceCommandStopRunner 是可选的详细停录接口：除原文与选中文本外，返回最终原始分段列表，
// 以便 Coordinator 严格复核命中指令段的身份（SegmentID/Revision/原始文本）并安全移除且仅移除该段。
type voiceCommandStopRunner interface {
	StopRealtimeWithSegments(backendSessionID string) (StopResult, error)
}

// matchedVoiceCommand 保存命中时刻的控制元数据（零 PCM、无额外定时器）。
type matchedVoiceCommand struct {
	action    VoiceCommandAction
	segmentID int
	revision  int
	rawText   string
}

// voiceCommandOutcome 描述完成记录复核后的处理结果。
type voiceCommandOutcome struct {
	// conflict 为 true 表示缺段、修订冲突、文本不一致或存在尾随新正文；优先留稿不上屏。
	conflict bool
	// bodyRaw 是去掉且仅去掉已核实指令段后，通过 internal/transcript.Assemble 重新装配的原始正文。
	bodyRaw string
	// retainText 是冲突场景下保留供手动复制的完整原始文本。
	retainText string
	// reason 是给快照/HUD 的简短说明。
	reason string
}

// NormalizeVoiceCommandMode 归一化语音指令语言配置；未知或空值一律回退 off。
func NormalizeVoiceCommandMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case VoiceCommandModeZH:
		return VoiceCommandModeZH
	case VoiceCommandModeEN:
		return VoiceCommandModeEN
	case VoiceCommandModeZHEN:
		return VoiceCommandModeZHEN
	default:
		return VoiceCommandModeOff
	}
}

// MatchVoiceCommand 按冻结的指令模式对单个最终原始语音段做严格整句匹配（使用默认口令）。
// 仅忽略首尾空白、英文连续空白与大小写，以及最多一个句末句号/感叹号；
// 严格拒绝问号、引号、否定词、附加词、省略号、多标点及混合正文。
func MatchVoiceCommand(mode string, rawText string) VoiceCommandAction {
	return matchVoiceCommand(mode, wake.Defaults(), rawText)
}

// matchVoiceCommand 按冻结的指令模式与口令快照对单个最终原始语音段做严格整句匹配。
// 自定义的 zh/en Finish 与 Cancel 替换对应默认词；仅当英文结束词为默认值时兼容 "Stop dictation"。
func matchVoiceCommand(mode string, phrases wake.Phrases, rawText string) VoiceCommandAction {
	normMode := NormalizeVoiceCommandMode(mode)
	if normMode == VoiceCommandModeOff {
		return VoiceCommandNone
	}
	cleaned := stripSingleTerminalPunct(rawText)
	if cleaned == "" {
		return VoiceCommandNone
	}
	defaults := wake.Defaults()
	if normMode == VoiceCommandModeZH || normMode == VoiceCommandModeZHEN {
		zhFinish := strings.TrimSpace(phrases.ZH.Finish)
		if zhFinish == "" {
			zhFinish = defaults.ZH.Finish
		}
		zhCancel := strings.TrimSpace(phrases.ZH.Cancel)
		if zhCancel == "" {
			zhCancel = defaults.ZH.Cancel
		}
		if cleaned == zhFinish {
			return VoiceCommandFinish
		}
		if cleaned == zhCancel {
			return VoiceCommandCancel
		}
	}
	if normMode == VoiceCommandModeEN || normMode == VoiceCommandModeZHEN {
		defaultENFinish := collapseWhitespaceLower(defaults.EN.Finish)
		enFinish := collapseWhitespaceLower(phrases.EN.Finish)
		if enFinish == "" {
			enFinish = defaultENFinish
		}
		enCancel := collapseWhitespaceLower(phrases.EN.Cancel)
		if enCancel == "" {
			enCancel = collapseWhitespaceLower(defaults.EN.Cancel)
		}
		normEN := collapseWhitespaceLower(cleaned)
		if normEN == enFinish {
			return VoiceCommandFinish
		}
		if enFinish == defaultENFinish && normEN == "stop dictation" {
			return VoiceCommandFinish
		}
		if normEN == enCancel {
			return VoiceCommandCancel
		}
	}
	return VoiceCommandNone
}

func stripSingleTerminalPunct(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	rs := []rune(s)
	switch rs[len(rs)-1] {
	case '.', '。', '!', '！':
		rs = rs[:len(rs)-1]
	}
	return strings.TrimSpace(string(rs))
}

func collapseWhitespaceLower(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return strings.ToLower(strings.Join(fields, " "))
}

// reconcileVoiceCommandStop 在完成记录中复核命中段的 ID、修订号与原始文本，并检查是否存在尾随新正文。
// 仅在唯一精确匹配且无尾随非空段时移除该段并用 internal/transcript.Assemble 装配剩余正文。
func reconcileVoiceCommandStop(hit *matchedVoiceCommand, res StopResult) voiceCommandOutcome {
	fullRaw := res.RawText
	if strings.TrimSpace(fullRaw) == "" && len(res.Segments) > 0 {
		fullRaw = transcript.Assemble(res.Segments)
	}
	if strings.TrimSpace(fullRaw) == "" {
		fullRaw = res.SelectedText
	}

	if hit == nil || len(res.Segments) == 0 {
		return voiceCommandOutcome{
			conflict:   true,
			retainText: fullRaw,
			reason:     "缺少完成分段信息，已保留原文供手动复制",
		}
	}

	matchIdx := -1
	for i, seg := range res.Segments {
		if seg.SegmentID == hit.segmentID {
			if matchIdx != -1 {
				return voiceCommandOutcome{
					conflict:   true,
					retainText: fullRaw,
					reason:     "检测到重复分段标识，已保留原文供手动复制",
				}
			}
			matchIdx = i
		}
	}
	if matchIdx == -1 {
		return voiceCommandOutcome{
			conflict:   true,
			retainText: fullRaw,
			reason:     "未在完成记录中找到指令段，已保留原文供手动复制",
		}
	}

	matchedSeg := res.Segments[matchIdx]
	if matchedSeg.Revision != hit.revision || matchedSeg.Text != hit.rawText {
		return voiceCommandOutcome{
			conflict:   true,
			retainText: fullRaw,
			reason:     "指令段在收尾时发生修订冲突，已保留原文供手动复制",
		}
	}

	for j := matchIdx + 1; j < len(res.Segments); j++ {
		if strings.TrimSpace(res.Segments[j].Text) != "" {
			return voiceCommandOutcome{
				conflict:   true,
				retainText: fullRaw,
				reason:     "检测到指令后仍有尾随语音，已保留原文供手动复制",
			}
		}
	}

	// A truncated segment list can still contain a perfectly valid command.
	// Never discard text that exists only in the raw completion record.
	if assembled := transcript.Assemble(res.Segments); assembled != fullRaw &&
		strings.Join(strings.Fields(assembled), "") != strings.Join(strings.Fields(fullRaw), "") {
		return voiceCommandOutcome{
			conflict: true, retainText: fullRaw, reason: "录音分段与原文不一致，已保留原文供手动复制",
		}
	}
	// Only whitespace follows the matched segment. Assemble ignores it.
	return voiceCommandOutcome{bodyRaw: transcript.Assemble(res.Segments[:matchIdx])}
}
