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
