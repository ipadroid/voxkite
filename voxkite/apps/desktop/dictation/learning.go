package dictation

import (
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

const (
	// DefaultObserveWindow 是语音投递完成后的默认纠错观察窗口（15 秒）。
	DefaultObserveWindow = 15 * time.Second
	// MinCorrectionRunes 是提取词条的最小 rune 长度。
	MinCorrectionRunes = 1
	// MaxCorrectionRunes 是提取词条的最大 rune 长度，防止整句或大段文本被误学。
	MaxCorrectionRunes = 24
	// MaxEditRatio 是允许的最大编辑比例（Levenshtein 距离 / 原文长度）。
	MaxEditRatio = 0.40
)

// DeliveryObservation 描述一次语音听写投递后的安全观察上下文。
type DeliveryObservation struct {
	SessionID     string              `json:"sessionId"`
	DeliveredText string              `json:"deliveredText"`
	Target        platform.TargetInfo `json:"target"`
	DeliveredAt   time.Time           `json:"deliveredAt"`
	Window        time.Duration       `json:"window"`
}

// CorrectionPair 描述从用户局部修订中提取出的词边界纠错对。
type CorrectionPair struct {
	Original  string `json:"original"`
	Corrected string `json:"corrected"`
	SourceApp string `json:"sourceApp"`
	BundleID  string `json:"bundleId,omitempty"`
}

// ExtractCorrectionResult 描述安全目标跟踪与词边界纠错提取结果。
type ExtractCorrectionResult struct {
	Allowed       bool             `json:"allowed"`
	BlockedReason string           `json:"blockedReason,omitempty"`
	Pairs         []CorrectionPair `json:"pairs"`
}

var (
	reAPIKeyLike = regexp.MustCompile(`(?i)\b(sk-[a-z0-9]{8,}|ghp_[a-z0-9]{10,}|akia[0-9a-z]{8,}|xox[baprs]-[a-z0-9-]{8,})\b`)
	reBearerLike = regexp.MustCompile(`(?i)\bbearer\s+[a-z0-9._-]{6,}`)
	reSecretKV   = regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key)\s*[:=]\s*\S+`)
	reEmailLike  = regexp.MustCompile(`[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}`)
	reURLLike    = regexp.MustCompile(`(?i)https?://\S+`)
	reLongDigits = regexp.MustCompile(`\d{8,}`)
	reJWT        = regexp.MustCompile(`eyJ[a-zA-Z0-9_-]{6,}\.[a-zA-Z0-9_-]{6,}`)
)

// IsSensitiveText 检测文本是否包含疑似密钥、Token、密码、邮箱、URL 或长数字串等敏感信息。
func IsSensitiveText(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	return reAPIKeyLike.MatchString(text) ||
		reBearerLike.MatchString(text) ||
		reSecretKV.MatchString(text) ||
		reEmailLike.MatchString(text) ||
		reURLLike.MatchString(text) ||
		reLongDigits.MatchString(text) ||
		reJWT.MatchString(text)
}

// ExtractCorrections 在严格安全边界内对比投递文本与修订文本，提取词边界局部纠错对。
func ExtractCorrections(
	obs DeliveryObservation,
	currentTarget platform.TargetInfo,
	editedText string,
	now time.Time,
	enabled bool,
) ExtractCorrectionResult {
	if !enabled {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "learning_disabled"}
	}

	// 1. 密码框与未验证目标拦截（同时检查投递时刻与当前时刻）
	if isSecureTarget(obs.Target) || isSecureTarget(currentTarget) {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "secure_field_blocked"}
	}
	if !obs.Target.Verified || !currentTarget.Verified {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "unverified_target"}
	}

	// 2. 目标应用一致性校验
	if !isSameTargetApp(obs.Target, currentTarget) {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "target_switched"}
	}

	// 3. 观察窗口超时校验
	window := obs.Window
	if window <= 0 {
		window = DefaultObserveWindow
	}
	if !obs.DeliveredAt.IsZero() && !now.IsZero() {
		if now.Before(obs.DeliveredAt) || now.Sub(obs.DeliveredAt) > window {
			return ExtractCorrectionResult{Allowed: false, BlockedReason: "window_expired"}
		}
	}

	origText := strings.TrimSpace(obs.DeliveredText)
	editText := strings.TrimSpace(editedText)
	if origText == "" || editText == "" || origText == editText {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "empty_edit"}
	}

	// 4. 敏感内容过滤（原文或修订后含敏感串一律拦截）
	if IsSensitiveText(origText) || IsSensitiveText(editText) {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "sensitive_content_blocked"}
	}

	// 5. 纯标点微调过滤
	if stripPunctAndSpace(origText) == stripPunctAndSpace(editText) {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "punctuation_only"}
	}

	origRunes := []rune(origText)
	editRunes := []rune(editText)

	// 6. 公共前缀与公共后缀定位差异区间，并向左右扩展到完整词边界
	prefix := 0
	for prefix < len(origRunes) && prefix < len(editRunes) && origRunes[prefix] == editRunes[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(origRunes)-prefix && suffix < len(editRunes)-prefix &&
		origRunes[len(origRunes)-1-suffix] == editRunes[len(editRunes)-1-suffix] {
		suffix++
	}

	origStart, origEnd := prefix, len(origRunes)-suffix
	editStart, editEnd := prefix, len(editRunes)-suffix

	// 向左扩展到 ASCII 单词边界（如果差异起点落在英文单词中间）
	for origStart > 0 && editStart > 0 &&
		(isASCIIWordRune(origRunes[origStart-1]) && (origStart < len(origRunes) && isASCIIWordRune(origRunes[origStart]) || editStart < len(editRunes) && isASCIIWordRune(editRunes[editStart]))) {
		origStart--
		editStart--
	}
	// 向右扩展到 ASCII 单词边界（如果差异终点落在英文单词中间）
	for origEnd < len(origRunes) && editEnd < len(editRunes) &&
		(isASCIIWordRune(origRunes[origEnd]) && ((origEnd > origStart && isASCIIWordRune(origRunes[origEnd-1])) || (editEnd > editStart && isASCIIWordRune(editRunes[editEnd-1])))) {
		origEnd++
		editEnd++
	}

	// 7. 评估编辑比例与保留上下文比例，拒绝整句重写/大段新增或删减
	dist := runeLevenshtein(origRunes, editRunes)
	baseLen := len(origRunes)
	if len(editRunes) > baseLen {
		baseLen = len(editRunes)
	}
	unchangedRunes := origStart + (len(origRunes) - origEnd)
	unchangedRatio := 0.0
	if len(origRunes) > 0 {
		unchangedRatio = float64(unchangedRunes) / float64(len(origRunes))
	}
	// 若编辑比例超过阈值，且未保留足够局部上下文（例如中翻英专有名词替换场景），则拒绝
	if baseLen > 0 && float64(dist)/float64(baseLen) > MaxEditRatio && unchangedRatio < 0.55 {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "edit_ratio_exceeded"}
	}
	// 即使整体较短，若完全没有未修改上下文（整句被替换），也必须拒绝
	if unchangedRunes == 0 {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "edit_ratio_exceeded"}
	}

	origFrag := strings.TrimSpace(string(origRunes[origStart:origEnd]))
	editFrag := strings.TrimSpace(string(editRunes[editStart:editEnd]))

	// 8. 纯新增或纯删除（任一侧为空）不视为替换纠错
	if origFrag == "" || editFrag == "" || origFrag == editFrag {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "non_substitution_edit"}
	}

	// 若差异片段本身包含句子分隔符（跨越多句或包含标点），则拒绝
	if containsSentenceBreak(origFrag) || containsSentenceBreak(editFrag) {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "edit_ratio_exceeded"}
	}

	origFragLen := utf8.RuneCountInString(origFrag)
	editFragLen := utf8.RuneCountInString(editFrag)
	if origFragLen < MinCorrectionRunes || origFragLen > MaxCorrectionRunes ||
		editFragLen < MinCorrectionRunes || editFragLen > MaxCorrectionRunes {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "length_exceeded"}
	}

	if IsSensitiveText(origFrag) || IsSensitiveText(editFrag) {
		return ExtractCorrectionResult{Allowed: false, BlockedReason: "sensitive_content_blocked"}
	}

	sourceApp := strings.TrimSpace(currentTarget.AppName)
	if sourceApp == "" {
		sourceApp = strings.TrimSpace(currentTarget.BundleID)
	}

	return ExtractCorrectionResult{
		Allowed: true,
		Pairs: []CorrectionPair{
			{
				Original:  origFrag,
				Corrected: editFrag,
				SourceApp: sourceApp,
				BundleID:  strings.TrimSpace(currentTarget.BundleID),
			},
		},
	}
}

func isSecureTarget(t platform.TargetInfo) bool {
	if t.IsSecureField {
		return true
	}
	role := strings.TrimSpace(t.ElementRole)
	subrole := strings.TrimSpace(t.ElementSubrole)
	return strings.EqualFold(role, "AXSecureTextField") || strings.EqualFold(subrole, "AXSecureTextField")
}

func isSameTargetApp(a, b platform.TargetInfo) bool {
	if a.BundleID != "" && b.BundleID != "" {
		if !strings.EqualFold(strings.TrimSpace(a.BundleID), strings.TrimSpace(b.BundleID)) {
			return false
		}
	}
	if a.PID > 0 && b.PID > 0 && a.PID != b.PID {
		return false
	}
	if a.BundleID == "" && b.BundleID == "" && a.PID == 0 && b.PID == 0 {
		return strings.EqualFold(strings.TrimSpace(a.AppName), strings.TrimSpace(b.AppName))
	}
	return true
}

func isASCIIWordRune(r rune) bool {
	return (r >= 'a' && r <= 'z') ||
		(r >= 'A' && r <= 'Z') ||
		(r >= '0' && r <= '9') ||
		r == '_' || r == '-'
}

func containsSentenceBreak(s string) bool {
	for _, r := range s {
		switch r {
		case '。', '！', '？', '；', '.', '!', '?', ';', '\n', '\r':
			return true
		}
	}
	return false
}

func stripPunctAndSpace(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func runeLevenshtein(a, b []rune) int {
	if len(a) == 0 {
		return len(b)
	}
	if len(b) == 0 {
		return len(a)
	}
	prev := make([]int, len(b)+1)
	curr := make([]int, len(b)+1)
	for j := 0; j <= len(b); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		curr[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := curr[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[len(b)]
}
