package services

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// ErrCodeTimestampsUnavailable 表示转写结果缺少真实时间戳，拒绝生成伪造 SRT/VTT。
	ErrCodeTimestampsUnavailable = "TIMESTAMPS_UNAVAILABLE"

	SubtitleFormatTXT      = "txt"
	SubtitleFormatMarkdown = "md"
	SubtitleFormatSRT      = "srt"
	SubtitleFormatVTT      = "vtt"
)

// SubtitleExportRequest 描述字幕或文本导出的输入载荷。
type SubtitleExportRequest struct {
	Title    string       `json:"title,omitempty"`
	Format   string       `json:"format"` // txt / md / srt / vtt
	Model    string       `json:"model,omitempty"`
	Mode     string       `json:"mode,omitempty"`
	FullText string       `json:"fullText,omitempty"`
	Segments []ASRSegment `json:"segments,omitempty"`
}

// SubtitleFormatResult 返回格式化后的文本与真实时间戳可用性标记。
type SubtitleFormatResult struct {
	Format            string `json:"format"`
	Content           string `json:"content"`
	HasRealTimestamps bool   `json:"hasRealTimestamps"`
	SegmentCount      int    `json:"segmentCount"`
	Warning           string `json:"warning,omitempty"`
}

// SubtitleExportResult 描述导出落盘结果。
type SubtitleExportResult struct {
	OutputPath        string `json:"outputPath"`
	Format            string `json:"format"`
	BytesWritten      int64  `json:"bytesWritten"`
	HasRealTimestamps bool   `json:"hasRealTimestamps"`
	Warning           string `json:"warning,omitempty"`
}

func isSegmentTimestampValid(seg ASRSegment) bool {
	if seg.StartMs == nil || seg.EndMs == nil {
		return false
	}
	return *seg.StartMs >= 0 && *seg.EndMs > *seg.StartMs
}

// inspectSegments 是唯一的时间轴校验入口：
// 忽略空白文本段；要求全部非空段均具备完整非负正时长且起点不倒退（允许相同起点与重叠）。
// collect 为 false 时不分配分段切片，供 HasValidTimestamps 零拷贝判定。
func inspectSegments(segments []ASRSegment, collect bool) (nonEmpty []ASRSegment, hasComplete, hasAnyPartial bool) {
	allValid := true
	hasNonEmpty := false
	hasAnyField := false
	var prevStart int64 = -1

	for _, seg := range segments {
		if strings.TrimSpace(seg.Text) == "" {
			continue
		}
		hasNonEmpty = true
		if collect {
			nonEmpty = append(nonEmpty, seg)
		}
		if seg.StartMs != nil || seg.EndMs != nil {
			hasAnyField = true
		}
		if !isSegmentTimestampValid(seg) {
			allValid = false
			continue
		}
		if prevStart >= 0 && *seg.StartMs < prevStart {
			allValid = false
		}
		prevStart = *seg.StartMs
	}

	hasComplete = hasNonEmpty && allValid
	hasAnyPartial = !hasComplete && hasNonEmpty && hasAnyField
	return nonEmpty, hasComplete, hasAnyPartial
}

// HasValidTimestamps 检查 segments 是否全部非空段均包含完整有效的真实起止毫秒时间戳且起点有序。
func HasValidTimestamps(segments []ASRSegment) bool {
	_, hasComplete, _ := inspectSegments(segments, false)
	return hasComplete
}

// FormatSubtitles 将转写分段按指定格式渲染为 TXT / Markdown / SRT / WebVTT。
// 对于 SRT 与 WebVTT，若缺少或存在不完整/无效时间戳则立即返回 TIMESTAMPS_UNAVAILABLE 错误，绝不伪造时间轴或漏句。
func FormatSubtitles(req SubtitleExportRequest) (SubtitleFormatResult, error) {
	format := normalizeSubtitleFormat(req.Format)
	if format == "" {
		return SubtitleFormatResult{}, &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("不支持的导出格式 %q，仅支持 txt/md/srt/vtt", req.Format),
		}
	}

	nonEmpty, hasReal, hasAnyPartial := inspectSegments(req.Segments, true)

	switch format {
	case SubtitleFormatSRT, SubtitleFormatVTT:
		if !hasReal {
			return SubtitleFormatResult{}, &ServiceError{
				Code:    ErrCodeTimestampsUnavailable,
				Message: "当前模型或音频未返回完整有效的分段时间戳，无法导出带时间轴的 SRT/WebVTT 字幕（可改为导出 TXT 或 Markdown）",
			}
		}
		var b strings.Builder
		if format == SubtitleFormatVTT {
			b.WriteString("WEBVTT\n\n")
		}
		for idx, seg := range nonEmpty {
			start := formatTimestamp(*seg.StartMs, format == SubtitleFormatSRT)
			end := formatTimestamp(*seg.EndMs, format == SubtitleFormatSRT)
			if format == SubtitleFormatSRT {
				fmt.Fprintf(&b, "%d\n%s --> %s\n%s\n", idx+1, start, end, strings.TrimSpace(seg.Text))
			} else {
				fmt.Fprintf(&b, "%s --> %s\n%s\n", start, end, strings.TrimSpace(seg.Text))
			}
			if idx < len(nonEmpty)-1 {
				b.WriteByte('\n')
			}
		}
		return SubtitleFormatResult{
			Format:            format,
			Content:           b.String(),
			HasRealTimestamps: true,
			SegmentCount:      len(nonEmpty),
		}, nil

	case SubtitleFormatMarkdown:
		var b strings.Builder
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = "转写结果"
		}
		fmt.Fprintf(&b, "# %s\n\n", title)
		if req.Model != "" || req.Mode != "" {
			fmt.Fprintf(&b, "- 模型：`%s` · 模式：`%s`\n\n", nonEmptyOrUnknown(req.Model), nonEmptyOrUnknown(req.Mode))
		}
		var warning string
		segCount := len(nonEmpty)
		if hasReal {
			for _, seg := range nonEmpty {
				fmt.Fprintf(&b, "- [%s - %s] %s\n", formatTimestamp(*seg.StartMs, false), formatTimestamp(*seg.EndMs, false), strings.TrimSpace(seg.Text))
			}
		} else if hasAnyPartial {
			// 混合/不完整时间轴时保留所有原始非空段顺序，不使用可能不同的 FullText，且不伪造时间。
			warning = "当前结果时间轴不完整（部分分段缺少或存在无效时间戳），已按原始分段顺序保留全部文本，未生成完整时间轴。"
			fmt.Fprintf(&b, "> 注：%s\n\n", warning)
			for _, seg := range nonEmpty {
				if isSegmentTimestampValid(seg) {
					fmt.Fprintf(&b, "- [%s - %s] %s\n", formatTimestamp(*seg.StartMs, false), formatTimestamp(*seg.EndMs, false), strings.TrimSpace(seg.Text))
				} else {
					fmt.Fprintf(&b, "- [无时间戳] %s\n", strings.TrimSpace(seg.Text))
				}
			}
		} else {
			warning = "当前模型或输入未返回真实分段时间戳，仅导出纯文本。"
			fmt.Fprintf(&b, "> 注：%s\n\n", warning)
			b.WriteString(strings.TrimSpace(buildPlainText(req)))
			b.WriteByte('\n')
		}
		return SubtitleFormatResult{
			Format:            format,
			Content:           b.String(),
			HasRealTimestamps: hasReal,
			SegmentCount:      segCount,
			Warning:           warning,
		}, nil

	default: // txt
		plain := buildPlainText(req)
		var warning string
		if !hasReal {
			if hasAnyPartial {
				warning = "当前结果不含完整真实分段时间戳，已导出纯文本。"
			} else {
				warning = "当前结果不含真实分段时间戳，已导出纯文本。"
			}
		}
		return SubtitleFormatResult{
			Format:            SubtitleFormatTXT,
			Content:           plain,
			HasRealTimestamps: hasReal,
			SegmentCount:      len(nonEmpty),
			Warning:           warning,
		}, nil
	}
}

// ExportSubtitles 格式化并原子写入字幕或文本文件。
func ExportSubtitles(req SubtitleExportRequest, outPath string) (SubtitleExportResult, error) {
	cleaned := strings.TrimSpace(outPath)
	if cleaned == "" {
		return SubtitleExportResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "导出路径不能为空"}
	}
	absPath, err := filepath.Abs(cleaned)
	if err != nil {
		return SubtitleExportResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "无效的导出路径"}
	}
	formatted, err := FormatSubtitles(req)
	if err != nil {
		return SubtitleExportResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0755); err != nil {
		return SubtitleExportResult{}, &ServiceError{Code: "INTERNAL", Message: fmt.Sprintf("创建导出目录失败: %v", err)}
	}
	tmp, err := os.CreateTemp(filepath.Dir(absPath), ".voxkite-sub-*")
	if err != nil {
		return SubtitleExportResult{}, &ServiceError{Code: "INTERNAL", Message: fmt.Sprintf("创建临时导出文件失败: %v", err)}
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	data := []byte(formatted.Content)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return SubtitleExportResult{}, &ServiceError{Code: "INTERNAL", Message: fmt.Sprintf("写入导出文件失败: %v", err)}
	}
	if err := tmp.Close(); err != nil {
		return SubtitleExportResult{}, &ServiceError{Code: "INTERNAL", Message: fmt.Sprintf("关闭导出文件失败: %v", err)}
	}
	// 默认自动编号、绝不覆盖：以硬链接原子声明最终路径（目标已存在或为软链接时
	// link 必失败而不会跟随/覆盖），逐项以实际最终路径报告。
	finalPath, err := linkExportWithoutOverwrite(tmpPath, absPath)
	if err != nil {
		return SubtitleExportResult{}, &ServiceError{Code: "INTERNAL", Message: fmt.Sprintf("保存导出文件失败: %v", err)}
	}
	cleanup = false

	return SubtitleExportResult{
		OutputPath:        finalPath,
		Format:            formatted.Format,
		BytesWritten:      int64(len(data)),
		HasRealTimestamps: formatted.HasRealTimestamps,
		Warning:           formatted.Warning,
	}, nil
}

// linkExportWithoutOverwrite 将临时文件以硬链接方式原子声明为最终路径：
// 首选 desired 原路径，已存在（文件、目录或软链接）时依次尝试 -1、-2… 后缀。
// link(2) 对已存在目标必失败且不跟随软链接，并发下亦不会出现 TOCTOU 覆盖窗口。
func linkExportWithoutOverwrite(tmpPath string, desired string) (string, error) {
	dir := filepath.Dir(desired)
	ext := filepath.Ext(desired)
	base := strings.TrimSuffix(filepath.Base(desired), ext)
	for i := 0; i < 10000; i++ {
		candidate := desired
		if i > 0 {
			candidate = filepath.Join(dir, fmt.Sprintf("%s-%d%s", base, i, ext))
		}
		err := os.Link(tmpPath, candidate)
		if err == nil {
			_ = os.Remove(tmpPath)
			return candidate, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return "", err
	}
	return "", fmt.Errorf("导出目标编号已耗尽（尝试 10000 个路径）")
}

func normalizeSubtitleFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "txt":
		return SubtitleFormatTXT
	case "md", "markdown":
		return SubtitleFormatMarkdown
	case "srt":
		return SubtitleFormatSRT
	case "vtt", "webvtt":
		return SubtitleFormatVTT
	default:
		return ""
	}
}

func formatTimestamp(ms int64, comma bool) string {
	if ms < 0 {
		ms = 0
	}
	hours := ms / 3600000
	ms %= 3600000
	minutes := ms / 60000
	ms %= 60000
	seconds := ms / 1000
	millis := ms % 1000
	sep := "."
	if comma {
		sep = ","
	}
	return fmt.Sprintf("%02d:%02d:%02d%s%03d", hours, minutes, seconds, sep, millis)
}

func buildPlainText(req SubtitleExportRequest) string {
	if trimmed := strings.TrimSpace(req.FullText); trimmed != "" {
		return trimmed
	}
	parts := make([]string, 0, len(req.Segments))
	for _, seg := range req.Segments {
		if t := strings.TrimSpace(seg.Text); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "\n")
}

func nonEmptyOrUnknown(s string) string {
	if strings.TrimSpace(s) == "" {
		return "unknown"
	}
	return strings.TrimSpace(s)
}
