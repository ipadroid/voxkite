package services

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type stubBatchSpeechClient struct {
	mu        sync.Mutex
	calls     int
	delay     time.Duration
	failPaths map[string]bool
}

func (s *stubBatchSpeechClient) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, errors.New("not implemented")
}

func (s *stubBatchSpeechClient) Transcribe(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
	if s.delay > 0 {
		select {
		case <-ctx.Done():
			return speech.Transcript{}, ctx.Err()
		case <-time.After(s.delay):
		}
	}
	s.mu.Lock()
	s.calls++
	idx := s.calls
	s.mu.Unlock()

	return speech.Transcript{
		RawText:      "测试转写文本",
		SelectedText: "测试转写文本",
		Mode:         in.Mode,
		Purpose:      in.Purpose,
		Segments: []speech.Segment{
			{
				SegmentID:   idx,
				StartSample: 0,
				EndSample:   24000, // 1.5s @ 16kHz
				Text:        "测试转写文本",
			},
		},
		Warnings: []string{},
	}, nil
}

type stubBatchDecoder struct {
	available bool
	failExt   string
	delay     time.Duration
	cleaned   atomic.Int32
	calls     atomic.Int32
}

func (d *stubBatchDecoder) DecodeToWAV(ctx context.Context, inputPath string, outDir string) (string, func(), error) {
	d.calls.Add(1)
	if !d.available {
		return "", func() {}, &ServiceError{
			Code:    ErrCodeDecoderUnavailable,
			Message: "未检测到可用的本机音视频解码器（afconvert/ffmpeg）",
		}
	}
	if d.delay > 0 {
		select {
		case <-ctx.Done():
			return "", func() {}, ctx.Err()
		case <-time.After(d.delay):
		}
	}
	if d.failExt != "" && strings.EqualFold(filepath.Ext(inputPath), d.failExt) {
		return "", func() {}, &ServiceError{
			Code:    ErrCodeDecodeFailed,
			Message: "受控解码失败",
		}
	}
	outPath := filepath.Join(outDir, "decoded.wav")
	writeMinimalBatchWAV(outPath, 1.0)
	cleanup := func() {
		_ = os.Remove(outPath)
		d.cleaned.Add(1)
	}
	return outPath, cleanup, nil
}

func writeMinimalBatchWAV(path string, durationSec float64) {
	const sampleRate = 16000
	numSamples := int(float64(sampleRate) * durationSec)
	dataSize := numSamples * 2
	buf := make([]byte, 44+dataSize)
	copy(buf[0:4], "RIFF")
	binary.LittleEndian.PutUint32(buf[4:8], uint32(36+dataSize))
	copy(buf[8:12], "WAVE")
	copy(buf[12:16], "fmt ")
	binary.LittleEndian.PutUint32(buf[16:20], 16)
	binary.LittleEndian.PutUint16(buf[20:22], 1)
	binary.LittleEndian.PutUint16(buf[22:24], 1)
	binary.LittleEndian.PutUint32(buf[24:28], sampleRate)
	binary.LittleEndian.PutUint32(buf[28:32], sampleRate*2)
	binary.LittleEndian.PutUint16(buf[32:34], 2)
	binary.LittleEndian.PutUint16(buf[34:36], 16)
	copy(buf[36:40], "data")
	binary.LittleEndian.PutUint32(buf[40:44], uint32(dataSize))
	for i := 0; i < numSamples; i++ {
		val := int16(4000 * math.Sin(2*math.Pi*440*float64(i)/float64(sampleRate)))
		binary.LittleEndian.PutUint16(buf[44+i*2:46+i*2], uint16(val))
	}
	_ = os.WriteFile(path, buf, 0600)
}

func waitBatchSettled(t *testing.T, svc *BatchTranscriptionService) BatchQueueSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.GetQueue()
		if snap.PendingCount == 0 && snap.ActiveCount == 0 {
			return snap
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for batch queue to settle, snap=%+v", svc.GetQueue())
	return BatchQueueSnapshot{}
}

func TestBatchTranscription_QueueDecodeCleanupAndExport(t *testing.T) {
	rt := NewRuntimeService(RuntimeConfig{DataDir: t.TempDir()})
	rt.mu.Lock()
	rt.snapshot.Capabilities.ASR = CapabilityItem{Task: "asr", Status: CapabilityAvailable, ModelID: "sensevoice-int8"}
	rt.mu.Unlock()

	speechSvc := NewSpeechService(rt, NewAudioService(nil))
	speechSvc.clientFactory = func() (SpeechClient, error) {
		return &stubBatchSpeechClient{}, nil
	}

	decoder := &stubBatchDecoder{available: true, failExt: ".broken"}
	tempDir := t.TempDir()
	batchSvc := NewBatchTranscriptionService(speechSvc, BatchServiceOptions{
		Decoder: decoder,
		TempDir: tempDir,
	})
	defer batchSvc.Close()

	var events []BatchQueueSnapshot
	var evMu sync.Mutex
	batchSvc.SetEmitFunc(func(name string, payload any) {
		if name == EventBatchUpdated {
			if snap, ok := payload.(BatchQueueSnapshot); ok {
				evMu.Lock()
				events = append(events, snap)
				evMu.Unlock()
			}
		}
	})

	mediaDir := t.TempDir()
	wavFile := filepath.Join(mediaDir, "a.wav")
	writeMinimalBatchWAV(wavFile, 1.0)
	mp3File := filepath.Join(mediaDir, "b.mp3")
	_ = os.WriteFile(mp3File, []byte("fake mp3 bytes"), 0600)
	brokenFile := filepath.Join(mediaDir, "c.broken")
	_ = os.WriteFile(brokenFile, []byte("broken"), 0600)

	snap, err := batchSvc.EnqueueFiles(BatchEnqueueRequest{
		FilePaths: []string{wavFile, mp3File, brokenFile},
		Model:     "sensevoice-int8",
		Mode:      "fast",
	})
	if err != nil {
		t.Fatalf("EnqueueFiles failed: %v", err)
	}
	if len(snap.Items) != 3 {
		t.Fatalf("expected 3 items, got %d", len(snap.Items))
	}

	finalSnap := waitBatchSettled(t, batchSvc)
	if finalSnap.CompletedCount != 2 || finalSnap.FailedCount != 1 {
		t.Fatalf("expected 2 completed and 1 failed, got %+v", finalSnap)
	}
	if decoder.cleaned.Load() != 1 {
		t.Fatalf("expected decoded temp file cleaned up once, got %d", decoder.cleaned.Load())
	}

	// 导出 MP3 项的真实时间戳 SRT
	var mp3ItemID string
	var brokenItemID string
	for _, it := range finalSnap.Items {
		if it.FilePath == mp3File {
			mp3ItemID = it.ID
		}
		if it.FilePath == brokenFile {
			brokenItemID = it.ID
		}
	}
	srtOut := filepath.Join(t.TempDir(), "b.srt")
	expRes, err := batchSvc.ExportItemSubtitle(mp3ItemID, SubtitleFormatSRT, srtOut)
	if err != nil || !expRes.HasRealTimestamps {
		t.Fatalf("ExportItemSubtitle failed: res=%+v err=%v", expRes, err)
	}

	// 失败项修复后可重试
	decoder.failExt = ""
	if err := batchSvc.RetryItem(brokenItemID); err != nil {
		t.Fatalf("RetryItem failed: %v", err)
	}
	afterRetry := waitBatchSettled(t, batchSvc)
	if afterRetry.CompletedCount != 3 || afterRetry.FailedCount != 0 {
		t.Fatalf("expected 3 completed after retry, got %+v", afterRetry)
	}

	evMu.Lock()
	evCount := len(events)
	evMu.Unlock()
	if evCount == 0 {
		t.Fatal("expected batch.updated events emitted")
	}
}

func TestBatchTranscription_DecoderUnavailableAndCancel(t *testing.T) {
	rt := NewRuntimeService(RuntimeConfig{DataDir: t.TempDir()})
	rt.mu.Lock()
	rt.snapshot.Capabilities.ASR = CapabilityItem{Task: "asr", Status: CapabilityAvailable, ModelID: "sensevoice-int8"}
	rt.mu.Unlock()

	speechSvc := NewSpeechService(rt, NewAudioService(nil))
	speechSvc.clientFactory = func() (SpeechClient, error) {
		return &stubBatchSpeechClient{delay: 500 * time.Millisecond}, nil
	}

	// 1. 无可用解码器时返回明确错误码 DECODER_UNAVAILABLE
	noDecSvc := NewBatchTranscriptionService(speechSvc, BatchServiceOptions{
		Decoder: &stubBatchDecoder{available: false},
		TempDir: t.TempDir(),
	})
	defer noDecSvc.Close()

	mp4File := filepath.Join(t.TempDir(), "video.mp4")
	_ = os.WriteFile(mp4File, []byte("fake mp4"), 0600)
	if _, err := noDecSvc.EnqueueFiles(BatchEnqueueRequest{FilePaths: []string{mp4File}}); err != nil {
		t.Fatalf("EnqueueFiles failed: %v", err)
	}
	settled := waitBatchSettled(t, noDecSvc)
	if settled.FailedCount != 1 || settled.Items[0].Error == nil || settled.Items[0].Error.Code != ErrCodeDecoderUnavailable {
		t.Fatalf("expected DECODER_UNAVAILABLE error, got %+v", settled.Items[0])
	}

	// 2. 取消整队列
	cancelSvc := NewBatchTranscriptionService(speechSvc, BatchServiceOptions{
		Decoder: &stubBatchDecoder{available: true, delay: 400 * time.Millisecond},
		TempDir: t.TempDir(),
	})
	defer cancelSvc.Close()
	m4a1 := filepath.Join(t.TempDir(), "1.m4a")
	m4a2 := filepath.Join(t.TempDir(), "2.m4a")
	_ = os.WriteFile(m4a1, []byte("m4a"), 0600)
	_ = os.WriteFile(m4a2, []byte("m4a"), 0600)
	if _, err := cancelSvc.EnqueueFiles(BatchEnqueueRequest{FilePaths: []string{m4a1, m4a2}}); err != nil {
		t.Fatalf("EnqueueFiles failed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if err := cancelSvc.CancelAll(); err != nil {
		t.Fatalf("CancelAll failed: %v", err)
	}
	canceledSnap := waitBatchSettled(t, cancelSvc)
	if canceledSnap.CanceledCount == 0 {
		t.Fatalf("expected at least 1 canceled item, got %+v", canceledSnap)
	}
}

func newBatchTestService(t *testing.T, decoder *stubBatchDecoder, maxBytes int64) *BatchTranscriptionService {
	t.Helper()
	rt := NewRuntimeService(RuntimeConfig{DataDir: t.TempDir()})
	rt.mu.Lock()
	rt.snapshot.Capabilities.ASR = CapabilityItem{Task: "asr", Status: CapabilityAvailable, ModelID: "sensevoice-int8"}
	rt.mu.Unlock()
	speechSvc := NewSpeechService(rt, NewAudioService(nil))
	speechSvc.clientFactory = func() (SpeechClient, error) { return &stubBatchSpeechClient{}, nil }
	return NewBatchTranscriptionService(speechSvc, BatchServiceOptions{
		Decoder: decoder, TempDir: t.TempDir(), MaxFileBytes: maxBytes,
	})
}

func waitBatchItemStatus(t *testing.T, svc *BatchTranscriptionService, id string, want BatchItemStatus) BatchQueueItem {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, it := range svc.GetQueue().Items {
			if it.ID == id && it.Status == want {
				return it
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timeout waiting item %s -> %s; queue=%+v", id, want, svc.GetQueue())
	return BatchQueueItem{}
}

// D12 回修 05：不同目录同名、仅扩展名不同时批量导出默认自动编号，已有目标原文件必须完好，逐项报告最终路径。
func TestBatchExport_SameBaseDifferentDirsAutoNumber(t *testing.T) {
	decoder := &stubBatchDecoder{available: true}
	svc := newBatchTestService(t, decoder, 0)
	defer svc.Close()

	dirA := t.TempDir()
	dirB := t.TempDir()
	fileA := filepath.Join(dirA, "meeting.wav")
	fileB := filepath.Join(dirB, "meeting.mp3")
	writeMinimalBatchWAV(fileA, 0.25)
	if err := os.WriteFile(fileB, []byte("fake mp3 bytes"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EnqueueFiles(BatchEnqueueRequest{FilePaths: []string{fileA, fileB}, Model: "sensevoice-int8", Mode: "fast"}); err != nil {
		t.Fatalf("EnqueueFiles: %v", err)
	}
	settled := waitBatchSettled(t, svc)
	if settled.CompletedCount != 2 {
		t.Fatalf("expected 2 completed, got %+v", settled)
	}

	outDir := t.TempDir()
	existing := filepath.Join(outDir, "meeting.txt")
	if err := os.WriteFile(existing, []byte("ORIGINAL"), 0600); err != nil {
		t.Fatal(err)
	}
	ids := []string{settled.Items[0].ID, settled.Items[1].ID}
	results, err := svc.ExportBatchSubtitles(ids, SubtitleFormatTXT, outDir)
	if err != nil {
		t.Fatalf("ExportBatchSubtitles: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("expected 2 per-item results, got %d (%+v)", len(results), results)
	}
	want0 := filepath.Join(outDir, "meeting-1.txt")
	want1 := filepath.Join(outDir, "meeting-2.txt")
	if results[0].OutputPath != want0 || results[1].OutputPath != want1 {
		t.Fatalf("expected final paths %s and %s, got %s and %s", want0, want1, results[0].OutputPath, results[1].OutputPath)
	}
	if got, _ := os.ReadFile(existing); string(got) != "ORIGINAL" {
		t.Fatalf("pre-existing target overwritten: %q", got)
	}
	for _, r := range results {
		data, err := os.ReadFile(r.OutputPath)
		if err != nil || !strings.Contains(string(data), "测试转写文本") {
			t.Fatalf("final path %s content mismatch err=%v data=%q", r.OutputPath, err, data)
		}
	}
}

// D12 回修 13：重试前必须复用入队校验；超限文件重试仍失败且绝不进入解码器。
func TestBatchRetry_OversizeNeverReachesDecoder(t *testing.T) {
	decoder := &stubBatchDecoder{available: true}
	// 上限 8 字节：入队即应拒绝 20 字节 fake mp3。
	svc := newBatchTestService(t, decoder, 8)
	defer svc.Close()

	mp3 := filepath.Join(t.TempDir(), "big.mp3")
	if err := os.WriteFile(mp3, []byte("01234567890123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.EnqueueFiles(BatchEnqueueRequest{FilePaths: []string{mp3}, Mode: "fast"}); err != nil {
		t.Fatalf("EnqueueFiles: %v", err)
	}
	settled := waitBatchSettled(t, svc)
	if settled.FailedCount != 1 || settled.Items[0].Error == nil || settled.Items[0].Error.Code != ErrCodeFileTooLarge {
		t.Fatalf("expected initial FILE_TOO_LARGE, got %+v", settled.Items[0])
	}
	if decoder.calls.Load() != 0 {
		t.Fatalf("oversize file reached decoder at enqueue: calls=%d", decoder.calls.Load())
	}

	if err := svc.RetryItem(settled.Items[0].ID); err == nil {
		t.Fatal("expected RetryItem to surface FILE_TOO_LARGE for oversize file")
	}
	after := waitBatchSettled(t, svc)
	if after.FailedCount != 1 || after.Items[0].Error == nil || after.Items[0].Error.Code != ErrCodeFileTooLarge {
		t.Fatalf("expected retry still FILE_TOO_LARGE, got %+v", after.Items[0])
	}
	if decoder.calls.Load() != 0 {
		t.Fatalf("oversize retry reached decoder: calls=%d", decoder.calls.Load())
	}
}

// D12 回修 13：排队期间文件被替换（同尺寸新 inode）或删除时，解码前复核拦截、不得进入解码器，队列其余项继续。
func TestBatchDispatch_FileReplacedOrDeletedSkipsDecoder(t *testing.T) {
	run := func(t *testing.T, mutate func(second string)) {
		decoder := &stubBatchDecoder{available: true, delay: 400 * time.Millisecond}
		svc := newBatchTestService(t, decoder, 0)
		defer svc.Close()

		dir := t.TempDir()
		first := filepath.Join(dir, "first.mp3")
		second := filepath.Join(dir, "second.mp3")
		_ = os.WriteFile(first, []byte("first-bytes"), 0600)
		_ = os.WriteFile(second, []byte("second-bytes"), 0600)
		snap, err := svc.EnqueueFiles(BatchEnqueueRequest{FilePaths: []string{first, second}, Mode: "fast"})
		if err != nil {
			t.Fatalf("EnqueueFiles: %v", err)
		}
		if len(snap.Items) != 2 {
			t.Fatalf("expected 2 items, got %+v", snap)
		}
		firstID, secondID := snap.Items[0].ID, snap.Items[1].ID
		waitBatchItemStatus(t, svc, firstID, BatchStatusDecoding)
		mutate(second)
		settled := waitBatchSettled(t, svc)
		if settled.CompletedCount != 1 || settled.FailedCount != 1 {
			t.Fatalf("expected first completed + second failed (queue continues), got %+v", settled)
		}
		if decoder.calls.Load() != 1 {
			t.Fatalf("replaced/deleted file reached decoder: calls=%d want 1", decoder.calls.Load())
		}
		for _, it := range settled.Items {
			if it.ID == secondID && (it.Error == nil || it.Error.Code == "") {
				t.Fatalf("second item must carry failure reason, got %+v", it)
			}
		}
	}

	t.Run("deleted while queued", func(t *testing.T) {
		run(t, func(second string) { _ = os.Remove(second) })
	})
	t.Run("replaced with same-size new file while queued", func(t *testing.T) {
		run(t, func(second string) {
			tmp := second + ".new"
			_ = os.WriteFile(tmp, []byte("SECOND-BYTES"), 0600)
			_ = os.Rename(tmp, second)
		})
	})
	t.Run("grown oversize while queued", func(t *testing.T) {
		// 第一项解码延迟窗口内把第二项放大；上限在独立服务中以定制路径验证，
		// 这里以替换为不同尺寸新文件覆盖“入队后变化”拦截面。
		run(t, func(second string) {
			tmp := second + ".new"
			_ = os.WriteFile(tmp, []byte("second-bytes-with-extra"), 0600)
			_ = os.Rename(tmp, second)
		})
	})
}

func TestBatchRetryAfterCloseDoesNotRestorePending(t *testing.T) {
	svc := newBatchTestService(t, &stubBatchDecoder{available: true}, 0)
	path := filepath.Join(t.TempDir(), "restored.mp3")
	snap, err := svc.EnqueueFiles(BatchEnqueueRequest{FilePaths: []string{path}, Mode: "fast"})
	if err != nil || len(snap.Items) != 1 || snap.FailedCount != 1 {
		t.Fatalf("expected failed item: %+v %v", snap, err)
	}
	svc.Close()
	if err := os.WriteFile(path, []byte("media"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.RetryItem(snap.Items[0].ID); err == nil || svc.GetQueue().FailedCount != 1 {
		t.Fatalf("retry on closed queue: %v %+v", err, svc.GetQueue())
	}
}

type perFileSpeechClient struct {
	mu      sync.Mutex
	calls   int
	ordered []speech.Transcript
}

func (c *perFileSpeechClient) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, errors.New("not implemented")
}

func (c *perFileSpeechClient) Transcribe(_ context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
	c.mu.Lock()
	idx := c.calls
	c.calls++
	c.mu.Unlock()
	if idx < len(c.ordered) {
		return c.ordered[idx], nil
	}
	return speech.Transcript{
		RawText:      "默认",
		SelectedText: "默认",
		Mode:         in.Mode,
	}, nil
}

// D12 2026-12-26 回修：部分无时间戳（三句中第二句无时间）在批量队列中被标为 HasRealTimestamps=false，
// 阻断单项及整批 SRT/VTT 导出且不落盘任何文件，Markdown/TXT 保留全部内容。
func TestBatchExport_MixedTimestampsBlocksWholeBatchAndMarksItemFalse(t *testing.T) {
	dir := t.TempDir()
	validWAV := filepath.Join(dir, "valid.wav")
	mixedWAV := filepath.Join(dir, "mixed.wav")
	writeMinimalBatchWAV(validWAV, 0.5)
	writeMinimalBatchWAV(mixedWAV, 0.5)

	rt := NewRuntimeService(RuntimeConfig{DataDir: t.TempDir()})
	rt.mu.Lock()
	rt.snapshot.Capabilities.ASR = CapabilityItem{Task: "asr", Status: CapabilityAvailable, ModelID: "sensevoice-int8"}
	rt.mu.Unlock()
	speechSvc := NewSpeechService(rt, NewAudioService(nil))
	client := &perFileSpeechClient{
		ordered: []speech.Transcript{
			{
				RawText:      "第一句。第二句。",
				SelectedText: "第一句。第二句。",
				Mode:         "fast",
				Segments: []speech.Segment{
					{SegmentID: 1, StartSample: 0, EndSample: 8000, Text: "第一句。"},
					{SegmentID: 2, StartSample: 8000, EndSample: 16000, Text: "第二句。"},
				},
			},
			{
				RawText:      "第一句。第二句无时间。第三句。",
				SelectedText: "润色后全文",
				Mode:         "fast",
				Segments: []speech.Segment{
					{SegmentID: 1, StartSample: 0, EndSample: 8000, Text: "第一句。"},
					{SegmentID: 2, StartSample: 0, EndSample: 0, Text: "第二句无时间。"},
					{SegmentID: 3, StartSample: 16000, EndSample: 24000, Text: "第三句。"},
				},
			},
		},
	}
	speechSvc.clientFactory = func() (SpeechClient, error) {
		return client, nil
	}
	svc := NewBatchTranscriptionService(speechSvc, BatchServiceOptions{
		Decoder: &stubBatchDecoder{available: true},
		TempDir: t.TempDir(),
	})
	defer svc.Close()

	snap, err := svc.EnqueueFiles(BatchEnqueueRequest{
		FilePaths: []string{validWAV, mixedWAV},
		Model:     "sensevoice-int8",
		Mode:      "fast",
	})
	if err != nil {
		t.Fatalf("EnqueueFiles failed: %v", err)
	}
	settled := waitBatchSettled(t, svc)
	if settled.CompletedCount != 2 {
		t.Fatalf("expected 2 completed, got %+v", settled)
	}

	var validItem, mixedItem BatchQueueItem
	for _, it := range settled.Items {
		if it.FilePath == validWAV {
			validItem = it
		} else if it.FilePath == mixedWAV {
			mixedItem = it
		}
	}
	if !validItem.HasRealTimestamps {
		t.Fatalf("expected validItem.HasRealTimestamps=true, got false")
	}
	if mixedItem.HasRealTimestamps {
		t.Fatalf("expected mixedItem.HasRealTimestamps=false when second segment lacks timestamps")
	}

	// 单项导出 SRT/VTT 必须被阻断且不落盘。
	singleOut := filepath.Join(t.TempDir(), "mixed.srt")
	if _, err := svc.ExportItemSubtitle(mixedItem.ID, SubtitleFormatSRT, singleOut); err == nil {
		t.Fatal("expected single item SRT export to fail for mixed timestamps")
	} else if se, ok := err.(*ServiceError); !ok || se.Code != ErrCodeTimestampsUnavailable {
		t.Fatalf("expected TIMESTAMPS_UNAVAILABLE, got %v", err)
	}
	if _, err := os.Stat(singleOut); !os.IsNotExist(err) {
		t.Fatalf("mixed SRT file must not be written: %v", err)
	}

	// 整批导出包含混合项时，预检阻断整批，第一项也不得落盘。
	batchOutDir := t.TempDir()
	if _, err := svc.ExportBatchSubtitles([]string{validItem.ID, mixedItem.ID}, SubtitleFormatSRT, batchOutDir); err == nil {
		t.Fatal("expected batch SRT export to fail when any item has mixed timestamps")
	} else if se, ok := err.(*ServiceError); !ok || se.Code != ErrCodeTimestampsUnavailable {
		t.Fatalf("expected TIMESTAMPS_UNAVAILABLE for batch preflight, got %v", err)
	}
	entries, err := os.ReadDir(batchOutDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected zero files written when batch preflight fails, got %d", len(entries))
	}

	// 混合项导出 Markdown 真实落盘且保留三句顺序；TXT 保留全文。
	mdOut := filepath.Join(t.TempDir(), "mixed.md")
	mdExp, err := svc.ExportItemSubtitle(mixedItem.ID, SubtitleFormatMarkdown, mdOut)
	if err != nil || mdExp.HasRealTimestamps {
		t.Fatalf("expected Markdown export to succeed with HasRealTimestamps=false, res=%+v err=%v", mdExp, err)
	}
	mdRaw, err := os.ReadFile(mdOut)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mdRaw), "第一句。") || !strings.Contains(string(mdRaw), "第二句无时间。") || !strings.Contains(string(mdRaw), "第三句。") {
		t.Fatalf("Markdown export missing segment(s):\n%s", string(mdRaw))
	}
	_ = snap
}
