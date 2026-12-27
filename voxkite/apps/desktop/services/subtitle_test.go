package services

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func int64Ptr(v int64) *int64 {
	return &v
}

func TestSubtitle_FormatAndExport_RealTimestamps(t *testing.T) {
	req := SubtitleExportRequest{
		Title:    "会议录音",
		Format:   SubtitleFormatSRT,
		Mode:     "fast",
		Model:    "sensevoice-int8",
		FullText: "你好世界。今天天气不错。",
		Segments: []ASRSegment{
			{SegmentID: 1, StartMs: int64Ptr(120), EndMs: int64Ptr(1850), Text: "你好世界。"},
			{SegmentID: 2, StartMs: int64Ptr(2100), EndMs: int64Ptr(4350), Text: "今天天气不错。"},
		},
	}

	// SRT 格式验证
	srtRes, err := FormatSubtitles(req)
	if err != nil {
		t.Fatalf("FormatSubtitles SRT failed: %v", err)
	}
	if !srtRes.HasRealTimestamps {
		t.Fatal("expected HasRealTimestamps=true")
	}
	wantSRT := "1\n00:00:00,120 --> 00:00:01,850\n你好世界。\n\n2\n00:00:02,100 --> 00:00:04,350\n今天天气不错。\n"
	if srtRes.Content != wantSRT {
		t.Fatalf("SRT mismatch:\ngot:\n%s\nwant:\n%s", srtRes.Content, wantSRT)
	}

	// VTT 格式验证
	req.Format = SubtitleFormatVTT
	vttRes, err := FormatSubtitles(req)
	if err != nil {
		t.Fatalf("FormatSubtitles VTT failed: %v", err)
	}
	wantVTT := "WEBVTT\n\n00:00:00.120 --> 00:00:01.850\n你好世界。\n\n00:00:02.100 --> 00:00:04.350\n今天天气不错。\n"
	if vttRes.Content != wantVTT {
		t.Fatalf("VTT mismatch:\ngot:\n%s\nwant:\n%s", vttRes.Content, wantVTT)
	}

	// Markdown 与 TXT 格式验证
	req.Format = SubtitleFormatMarkdown
	mdRes, err := FormatSubtitles(req)
	if err != nil {
		t.Fatalf("FormatSubtitles Markdown failed: %v", err)
	}
	if !strings.Contains(mdRes.Content, "[00:00:00.120 - 00:00:01.850] 你好世界。") {
		t.Fatalf("Markdown missing timestamped segment: %s", mdRes.Content)
	}

	outPath := filepath.Join(t.TempDir(), "subtitles.srt")
	req.Format = SubtitleFormatSRT
	expRes, err := ExportSubtitles(req, outPath)
	if err != nil {
		t.Fatalf("ExportSubtitles failed: %v", err)
	}
	raw, err := os.ReadFile(outPath)
	if err != nil || string(raw) != wantSRT || expRes.BytesWritten != int64(len(wantSRT)) {
		t.Fatalf("ExportSubtitles file mismatch: err=%v bytes=%d", err, expRes.BytesWritten)
	}
}

func TestSubtitle_RefusesFakeTimestampsForSRTAndVTT(t *testing.T) {
	// 无有效时间戳（StartMs/EndMs 为 nil）
	req := SubtitleExportRequest{
		Title:    "无时间戳样本",
		Format:   SubtitleFormatSRT,
		FullText: "这是一段没有真实时间戳的识别文本。",
		Segments: []ASRSegment{
			{SegmentID: 1, StartMs: nil, EndMs: nil, Text: "这是一段没有真实时间戳的识别文本。"},
		},
	}

	if _, err := FormatSubtitles(req); err == nil {
		t.Fatal("expected error when exporting SRT without real timestamps")
	} else if se, ok := err.(*ServiceError); !ok || se.Code != ErrCodeTimestampsUnavailable {
		t.Fatalf("expected TIMESTAMPS_UNAVAILABLE, got %v", err)
	}

	req.Format = SubtitleFormatVTT
	if _, err := FormatSubtitles(req); err == nil {
		t.Fatal("expected error when exporting VTT without real timestamps")
	} else if se, ok := err.(*ServiceError); !ok || se.Code != ErrCodeTimestampsUnavailable {
		t.Fatalf("expected TIMESTAMPS_UNAVAILABLE, got %v", err)
	}

	// 非法时间戳（EndMs < StartMs）同样拒绝
	req.Format = SubtitleFormatSRT
	req.Segments = []ASRSegment{
		{SegmentID: 1, StartMs: int64Ptr(3000), EndMs: int64Ptr(1000), Text: "倒挂时间戳"},
	}
	if _, err := FormatSubtitles(req); err == nil {
		t.Fatal("expected error for inverted timestamps")
	}

	// 允许导出纯 TXT 与 Markdown（明确标注无真实时间戳）
	req.Segments = nil
	req.Format = SubtitleFormatTXT
	txtRes, err := FormatSubtitles(req)
	if err != nil || txtRes.HasRealTimestamps || strings.TrimSpace(txtRes.Content) == "" {
		t.Fatalf("TXT export should succeed without timestamps: res=%+v err=%v", txtRes, err)
	}

	req.Format = SubtitleFormatMarkdown
	mdRes, err := FormatSubtitles(req)
	if err != nil || mdRes.HasRealTimestamps || !strings.Contains(mdRes.Content, "未返回真实分段时间戳") {
		t.Fatalf("Markdown export should annotate missing timestamps: res=%+v err=%v", mdRes, err)
	}
}

// D12 回修 05：导出目标已存在时默认自动编号，绝不覆盖原文件；软链接目标不得被跟随覆盖。
func TestSubtitleExport_NoOverwriteAutoNumberAndSymlinkSafe(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "meeting.txt")
	if err := os.WriteFile(target, []byte("ORIGINAL"), 0600); err != nil {
		t.Fatal(err)
	}
	req := SubtitleExportRequest{Format: SubtitleFormatTXT, FullText: "新内容一"}
	res1, err := ExportSubtitles(req, target)
	if err != nil {
		t.Fatalf("first export: %v", err)
	}
	if res1.OutputPath != filepath.Join(dir, "meeting-1.txt") {
		t.Fatalf("expected auto-numbered meeting-1.txt, got %s", res1.OutputPath)
	}
	if got, _ := os.ReadFile(target); string(got) != "ORIGINAL" {
		t.Fatalf("existing file must stay intact, got %q", got)
	}
	if got, _ := os.ReadFile(res1.OutputPath); string(got) != "新内容一" {
		t.Fatalf("numbered export content mismatch: %q", got)
	}

	req.FullText = "新内容二"
	res2, err := ExportSubtitles(req, target)
	if err != nil {
		t.Fatalf("second export: %v", err)
	}
	if res2.OutputPath != filepath.Join(dir, "meeting-2.txt") {
		t.Fatalf("expected meeting-2.txt, got %s", res2.OutputPath)
	}
	if got, _ := os.ReadFile(target); string(got) != "ORIGINAL" {
		t.Fatalf("existing file overwritten on second export: %q", got)
	}

	// 软链接目标：不得跟随写入链接指向的文件，应另行编号落盘。
	linkVictim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(linkVictim, []byte("VICTIM"), 0600); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "linked.txt")
	if err := os.Symlink(linkVictim, linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	req.FullText = "新内容三"
	res3, err := ExportSubtitles(req, linkPath)
	if err != nil {
		t.Fatalf("symlink export: %v", err)
	}
	if res3.OutputPath == linkPath {
		t.Fatalf("must not write through symlink path itself, got res=%s", res3.OutputPath)
	}
	if got, _ := os.ReadFile(linkVictim); string(got) != "VICTIM" {
		t.Fatalf("symlink victim overwritten: %q", got)
	}
	if info, _ := os.Lstat(linkPath); info == nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink itself must remain a symlink: %v", info)
	}
}

// D12 回修 05：并发导出同一目标必须各自生成不同最终路径（不得 TOCTOU 互相覆盖），逐项报告最终路径。
func TestSubtitleExport_ConcurrentSameTargetDistinctPaths(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "meeting.txt")
	if err := os.WriteFile(target, []byte("ORIGINAL"), 0600); err != nil {
		t.Fatal(err)
	}
	const n = 6
	results := make([]SubtitleExportResult, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			req := SubtitleExportRequest{Format: SubtitleFormatTXT, FullText: fmt.Sprintf("内容-%d", i)}
			results[i], errs[i] = ExportSubtitles(req, target)
		}(i)
	}
	wg.Wait()
	seen := map[string]bool{}
	for i := 0; i < n; i++ {
		if errs[i] != nil {
			t.Fatalf("concurrent export %d failed: %v", i, errs[i])
		}
		if seen[results[i].OutputPath] {
			t.Fatalf("duplicate final path reported: %s", results[i].OutputPath)
		}
		seen[results[i].OutputPath] = true
		if _, err := os.Stat(results[i].OutputPath); err != nil {
			t.Fatalf("reported final path missing: %s (%v)", results[i].OutputPath, err)
		}
	}
	if len(seen) != n {
		t.Fatalf("expected %d distinct final paths, got %d", n, len(seen))
	}
	if got, _ := os.ReadFile(target); string(got) != "ORIGINAL" {
		t.Fatalf("original overwritten under concurrency: %q", got)
	}
}

// D12 2026-12-26 回修：混合/缺失/无效时间轴校验、阻断落盘、空白忽略、允许重叠与相同起点。
func TestSubtitle_MixedOrInvalidTimestamps_BlocksSRTAndVTTNoFileWritten(t *testing.T) {
	// 1. 基线三句中第二句无时间戳：必须判定 HasValidTimestamps=false，阻断 SRT/VTT 且不落盘。
	mixedThree := []ASRSegment{
		{SegmentID: 1, StartMs: int64Ptr(100), EndMs: int64Ptr(1200), Text: "第一句有时间。"},
		{SegmentID: 2, StartMs: nil, EndMs: nil, Text: "第二句无时间。"},
		{SegmentID: 3, StartMs: int64Ptr(1500), EndMs: int64Ptr(2800), Text: "第三句有时间。"},
	}
	if HasValidTimestamps(mixedThree) {
		t.Fatal("expected HasValidTimestamps=false when second segment lacks timestamps")
	}

	for _, fmtName := range []string{SubtitleFormatSRT, SubtitleFormatVTT} {
		req := SubtitleExportRequest{
			Title:    "混合轴样本",
			Format:   fmtName,
			FullText: "第一句有时间。第二句无时间。第三句有时间。",
			Segments: mixedThree,
		}
		if _, err := FormatSubtitles(req); err == nil {
			t.Fatalf("expected error for %s with mixed timestamps", fmtName)
		} else if se, ok := err.(*ServiceError); !ok || se.Code != ErrCodeTimestampsUnavailable {
			t.Fatalf("expected TIMESTAMPS_UNAVAILABLE for %s, got %v", fmtName, err)
		}

		nonExistentSubdir := filepath.Join(t.TempDir(), "should-not-exist")
		outPath := filepath.Join(nonExistentSubdir, "out."+fmtName)
		if _, err := ExportSubtitles(req, outPath); err == nil {
			t.Fatalf("expected ExportSubtitles error for %s", fmtName)
		} else if se, ok := err.(*ServiceError); !ok || se.Code != ErrCodeTimestampsUnavailable {
			t.Fatalf("expected TIMESTAMPS_UNAVAILABLE on export for %s, got %v", fmtName, err)
		}
		if _, err := os.Stat(nonExistentSubdir); !os.IsNotExist(err) {
			t.Fatalf("must not create directory or file when blocked, stat err=%v", err)
		}
	}

	// 2. 零时长、负起点、倒挂、起点倒退均视为无效。
	invalidCases := []struct {
		name string
		segs []ASRSegment
	}{
		{
			name: "zero-duration",
			segs: []ASRSegment{{SegmentID: 1, StartMs: int64Ptr(1000), EndMs: int64Ptr(1000), Text: "零时长"}},
		},
		{
			name: "negative-start",
			segs: []ASRSegment{{SegmentID: 1, StartMs: int64Ptr(-10), EndMs: int64Ptr(500), Text: "负起点"}},
		},
		{
			name: "end-before-start",
			segs: []ASRSegment{{SegmentID: 1, StartMs: int64Ptr(2000), EndMs: int64Ptr(1000), Text: "倒挂"}},
		},
		{
			name: "regressing-start",
			segs: []ASRSegment{
				{SegmentID: 1, StartMs: int64Ptr(2000), EndMs: int64Ptr(3000), Text: "第一句"},
				{SegmentID: 2, StartMs: int64Ptr(1000), EndMs: int64Ptr(2500), Text: "第二句起点倒退"},
			},
		},
		{
			name: "only-blank-segments",
			segs: []ASRSegment{{SegmentID: 1, StartMs: int64Ptr(0), EndMs: int64Ptr(1000), Text: "   \n\t "}},
		},
	}
	for _, tc := range invalidCases {
		if HasValidTimestamps(tc.segs) {
			t.Fatalf("%s: expected HasValidTimestamps=false", tc.name)
		}
		_, err := FormatSubtitles(SubtitleExportRequest{Format: SubtitleFormatSRT, Segments: tc.segs})
		if se, ok := err.(*ServiceError); !ok || se.Code != ErrCodeTimestampsUnavailable {
			t.Fatalf("%s: expected TIMESTAMPS_UNAVAILABLE, got %v", tc.name, err)
		}
	}

	// 3. 空白段忽略 + 允许相同起点与重叠。
	overlapWithBlank := []ASRSegment{
		{SegmentID: 1, StartMs: nil, EndMs: nil, Text: "   "},
		{SegmentID: 2, StartMs: int64Ptr(0), EndMs: int64Ptr(1500), Text: "第一句"},
		{SegmentID: 3, StartMs: int64Ptr(0), EndMs: int64Ptr(2000), Text: "相同起点重叠"},
		{SegmentID: 4, StartMs: int64Ptr(1800), EndMs: int64Ptr(3200), Text: "重叠后继"},
		{SegmentID: 5, StartMs: int64Ptr(-1), EndMs: int64Ptr(-1), Text: "\t"},
	}
	if !HasValidTimestamps(overlapWithBlank) {
		t.Fatal("expected HasValidTimestamps=true when non-empty segments are valid, ordered, and allow same-start/overlap")
	}
	srtRes, err := FormatSubtitles(SubtitleExportRequest{Format: SubtitleFormatSRT, Segments: overlapWithBlank})
	if err != nil || !srtRes.HasRealTimestamps || srtRes.SegmentCount != 3 {
		t.Fatalf("expected valid SRT with 3 non-empty segments, res=%+v err=%v", srtRes, err)
	}
	wantSRT := "1\n00:00:00,000 --> 00:00:01,500\n第一句\n\n2\n00:00:00,000 --> 00:00:02,000\n相同起点重叠\n\n3\n00:00:01,800 --> 00:00:03,200\n重叠后继\n"
	if srtRes.Content != wantSRT {
		t.Fatalf("SRT mismatch:\ngot:\n%s\nwant:\n%s", srtRes.Content, wantSRT)
	}
}

// D12 2026-12-26 回修：Markdown 混合时间轴保留全部原始非空段顺序与警示，纯无时间与 TXT 保持全文选择语义。
func TestSubtitle_MarkdownAndTXT_MixedVsPlainFallback(t *testing.T) {
	mixedThree := []ASRSegment{
		{SegmentID: 1, StartMs: int64Ptr(100), EndMs: int64Ptr(1200), Text: "第一句原文。"},
		{SegmentID: 2, StartMs: nil, EndMs: nil, Text: "第二句无时间戳。"},
		{SegmentID: 3, StartMs: int64Ptr(1500), EndMs: int64Ptr(2800), Text: "第三句原文。"},
	}

	// 1. Markdown 混合时间轴：必须保留所有原始非空段顺序，不得使用可能不同的 FullText（SelectedText），且清楚警示。
	mdMixed, err := FormatSubtitles(SubtitleExportRequest{
		Title:    "混合轴记录",
		Format:   SubtitleFormatMarkdown,
		FullText: "润色后可能不同的全文文本",
		Segments: mixedThree,
	})
	if err != nil {
		t.Fatalf("Markdown mixed failed: %v", err)
	}
	if mdMixed.HasRealTimestamps {
		t.Fatal("expected HasRealTimestamps=false for mixed-timestamp Markdown")
	}
	if strings.TrimSpace(mdMixed.Warning) == "" {
		t.Fatal("expected non-empty Warning for mixed-timestamp Markdown")
	}
	if strings.Contains(mdMixed.Content, "润色后可能不同的全文文本") {
		t.Fatalf("mixed-timestamp Markdown must preserve original segments instead of SelectedText/FullText: %s", mdMixed.Content)
	}
	idx1 := strings.Index(mdMixed.Content, "第一句原文。")
	idx2 := strings.Index(mdMixed.Content, "第二句无时间戳。")
	idx3 := strings.Index(mdMixed.Content, "第三句原文。")
	if idx1 < 0 || idx2 <= idx1 || idx3 <= idx2 {
		t.Fatalf("Markdown must preserve all non-empty segments in original order:\n%s", mdMixed.Content)
	}

	// 2. TXT 混合时间轴：保持全文选择语义（优先 FullText），且 HasRealTimestamps=false。
	txtMixed, err := FormatSubtitles(SubtitleExportRequest{
		Format:   SubtitleFormatTXT,
		FullText: "整理后的完整全文",
		Segments: mixedThree,
	})
	if err != nil {
		t.Fatalf("TXT mixed failed: %v", err)
	}
	if txtMixed.HasRealTimestamps {
		t.Fatal("expected HasRealTimestamps=false for mixed-timestamp TXT")
	}
	if txtMixed.Content != "整理后的完整全文" {
		t.Fatalf("TXT must keep FullText selection semantics, got %q", txtMixed.Content)
	}

	// 3. 纯无时间且无 FullText 时回退拼段；有 FullText 时保持 FullText。
	pureNoTS := []ASRSegment{
		{SegmentID: 1, Text: "甲句"},
		{SegmentID: 2, Text: "   "},
		{SegmentID: 3, Text: "乙句"},
	}
	mdPlainWithFull, err := FormatSubtitles(SubtitleExportRequest{
		Format:   SubtitleFormatMarkdown,
		FullText: "全文优先",
		Segments: pureNoTS,
	})
	if err != nil || mdPlainWithFull.HasRealTimestamps || !strings.Contains(mdPlainWithFull.Content, "全文优先") {
		t.Fatalf("pure no-ts Markdown should keep FullText: res=%+v err=%v", mdPlainWithFull, err)
	}
	txtNoFull, err := FormatSubtitles(SubtitleExportRequest{
		Format:   SubtitleFormatTXT,
		Segments: pureNoTS,
	})
	if err != nil || txtNoFull.HasRealTimestamps || txtNoFull.Content != "甲句\n乙句" {
		t.Fatalf("TXT without FullText should join non-empty segments, got res=%+v err=%v", txtNoFull, err)
	}
}
