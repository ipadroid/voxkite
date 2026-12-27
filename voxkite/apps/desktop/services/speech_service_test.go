package services

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type fakeSpeechClient struct {
	mu           sync.Mutex
	sessions     []*fakeSpeechSession
	transcribeFn func(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error)
}

func (f *fakeSpeechClient) NewSession(_ context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sess := &fakeSpeechSession{
		cfg:    cfg,
		events: make(chan speech.Event, 16),
	}
	f.sessions = append(f.sessions, sess)
	return sess, nil
}

func (f *fakeSpeechClient) Transcribe(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
	if f.transcribeFn != nil {
		return f.transcribeFn(ctx, in)
	}
	_, _ = io.ReadAll(in.Audio)
	return speech.Transcript{
		RawText:      "测试转写文本",
		SelectedText: "测试转写文本。",
		Mode:         in.Mode,
		Purpose:      in.Purpose,
		Segments:     []speech.Segment{{SegmentID: 1, StartSample: 0, EndSample: 16000, Text: "测试转写文本"}},
		Warnings:     []string{},
	}, nil
}

type fakeSpeechSession struct {
	cfg       speech.SessionConfig
	events    chan speech.Event
	mu        sync.Mutex
	fedBytes  int
	canceled  bool
	finished  bool
	closeOnce sync.Once
}

func (s *fakeSpeechSession) Events() <-chan speech.Event { return s.events }

func (s *fakeSpeechSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.canceled || s.finished {
		return speech.ErrCanceled
	}
	s.fedBytes += len(frame.Data)
	if s.fedBytes == len(frame.Data) {
		s.events <- speech.Event{
			Type:    speech.EventTranscriptPartial,
			Payload: speech.Segment{SegmentID: 1, Revision: 1, Text: "正在识别..."},
		}
	}
	return nil
}

func (s *fakeSpeechSession) Finish(_ context.Context) (speech.Transcript, error) {
	s.mu.Lock()
	s.finished = true
	s.mu.Unlock()
	tr := speech.Transcript{
		RawText:        "hello voxkite",
		NormalizedText: "Hello Voxkite.",
		SelectedText:   "Hello Voxkite.",
		Mode:           s.cfg.Mode,
		Purpose:        s.cfg.Purpose,
		Segments:       []speech.Segment{{SegmentID: 1, StartSample: 0, EndSample: 8000, Text: "hello voxkite"}},
		Warnings:       []string{},
	}
	s.events <- speech.Event{Type: speech.EventSessionCompleted, Payload: tr}
	s.closeOnce.Do(func() { close(s.events) })
	return tr, nil
}

func (s *fakeSpeechSession) Cancel() error {
	s.mu.Lock()
	s.canceled = true
	s.mu.Unlock()
	s.events <- speech.Event{Type: speech.EventSessionCanceled}
	s.closeOnce.Do(func() { close(s.events) })
	return nil
}

func (s *fakeSpeechSession) Close() error {
	s.mu.Lock()
	s.canceled = true
	s.mu.Unlock()
	s.closeOnce.Do(func() { close(s.events) })
	return nil
}

func buildTestWAV(t *testing.T, path string, pcmBytes int) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("create wav: %v", err)
	}
	defer f.Close()

	dataSize := uint32(pcmBytes)
	riffSize := uint32(36) + dataSize
	var hdr [44]byte
	copy(hdr[0:4], "RIFF")
	binary.LittleEndian.PutUint32(hdr[4:8], riffSize)
	copy(hdr[8:12], "WAVE")
	copy(hdr[12:16], "fmt ")
	binary.LittleEndian.PutUint32(hdr[16:20], 16)
	binary.LittleEndian.PutUint16(hdr[20:22], 1)     // PCM
	binary.LittleEndian.PutUint16(hdr[22:24], 1)     // mono
	binary.LittleEndian.PutUint32(hdr[24:28], 16000) // 16kHz
	binary.LittleEndian.PutUint32(hdr[28:32], 32000) // byte rate
	binary.LittleEndian.PutUint16(hdr[32:34], 2)     // block align
	binary.LittleEndian.PutUint16(hdr[34:36], 16)    // bits per sample
	copy(hdr[36:40], "data")
	binary.LittleEndian.PutUint32(hdr[40:44], dataSize)
	if _, err := f.Write(hdr[:]); err != nil {
		t.Fatalf("write wav header: %v", err)
	}
	pcm := make([]byte, pcmBytes)
	for i := 0; i < pcmBytes/2; i++ {
		val := int16(4000 * math.Sin(2*math.Pi*float64(i)/32.0))
		binary.LittleEndian.PutUint16(pcm[i*2:i*2+2], uint16(val))
	}
	if _, err := f.Write(pcm); err != nil {
		t.Fatalf("write wav data: %v", err)
	}
}

func TestSpeechServiceRealtimeDrainAndCancel(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	audioSvc := NewAudioService(capProv)
	cli := &fakeSpeechClient{}

	svc := NewSpeechService(nil, audioSvc)
	svc.clientFactory = func() (SpeechClient, error) { return cli, nil }

	var mu sync.Mutex
	var events []ASRTextEvent
	svc.SetCallbacks(nil, func(_ string, ev ASRTextEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}, nil)

	// 1. 正常录音并 Stop 排空尾段
	ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	capProv.streams[0].emit(make([]byte, 640))
	capProv.streams[0].emit(make([]byte, 320)) // 尾段音频

	res, err := svc.StopRealtime(ref.SessionID)
	if err != nil {
		t.Fatalf("StopRealtime failed: %v", err)
	}
	if res.SelectedText != "Hello Voxkite." || res.RawText != "hello voxkite" {
		t.Fatalf("unexpected StopRealtime result: %+v", res)
	}
	if cli.sessions[0].fedBytes != 960 {
		t.Fatalf("expected all 960 bytes drained to session, got %d", cli.sessions[0].fedBytes)
	}

	// 2. Cancel 不提交结果且立即释放设备
	ref2, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("second StartRealtime failed: %v", err)
	}
	mu.Lock()
	beforeCancelCount := len(events)
	mu.Unlock()

	if err := svc.CancelRealtime(ref2.SessionID); err != nil {
		t.Fatalf("CancelRealtime failed: %v", err)
	}
	if !capProv.streams[1].stopped.Load() {
		t.Fatalf("expected capture stream to be stopped immediately on cancel")
	}
	mu.Lock()
	afterCancelCount := len(events)
	mu.Unlock()
	if afterCancelCount != beforeCancelCount {
		t.Fatalf("expected no completed transcript emitted after cancel")
	}
}

func TestValidateWAVAndFileTranscription(t *testing.T) {
	dir := t.TempDir()
	validWav := filepath.Join(dir, "sample.wav")
	buildTestWAV(t, validWav, 3200)

	if sz, err := ValidateWAVFile(validWav, DefaultMaxWAVBytes); err != nil || sz != 3244 {
		t.Fatalf("ValidateWAVFile valid failed: size=%d err=%v", sz, err)
	}

	// 非法扩展名与损坏文件校验
	mp3Path := filepath.Join(dir, "bad.mp3")
	_ = os.WriteFile(mp3Path, make([]byte, 100), 0o644)
	if _, err := ValidateWAVFile(mp3Path, DefaultMaxWAVBytes); err == nil {
		t.Fatalf("expected error for non-wav file")
	}

	corruptWav := filepath.Join(dir, "corrupt.wav")
	_ = os.WriteFile(corruptWav, []byte("NOT_RIFF_DATA_PADDING_1234567890_1234567890_123456"), 0o644)
	if _, err := ValidateWAVFile(corruptWav, DefaultMaxWAVBytes); err == nil {
		t.Fatalf("expected error for corrupt wav header")
	}

	// 超限校验
	if _, err := ValidateWAVFile(validWav, 1024); err == nil {
		t.Fatalf("expected error when wav exceeds max size")
	}

	// 文件转写取消测试
	capProv := &fakeCaptureProvider{perm: audio.PermissionStatus{Microphone: "granted"}}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	started := make(chan struct{})
	cli := &fakeSpeechClient{
		transcribeFn: func(ctx context.Context, _ speech.TranscribeRequest) (speech.Transcript, error) {
			close(started)
			<-ctx.Done()
			return speech.Transcript{}, ctx.Err()
		},
	}
	svc.clientFactory = func() (SpeechClient, error) { return cli, nil }

	var mu sync.Mutex
	var lastStage string
	svc.SetCallbacks(nil, nil, func(_ string, ev TaskProgressEvent) {
		mu.Lock()
		lastStage = ev.Stage
		mu.Unlock()
	})

	ref, err := svc.TranscribeFile(TranscribeFileRequest{FilePath: validWav, Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("TranscribeFile failed: %v", err)
	}
	<-started
	if err := svc.CancelFileTask(ref.TaskID); err != nil {
		t.Fatalf("CancelFileTask failed: %v", err)
	}

	mu.Lock()
	stage := lastStage
	mu.Unlock()
	if stage != "canceled" {
		t.Fatalf("expected final stage=canceled, got %q", stage)
	}

	// 导出 TXT 测试
	outPath := filepath.Join(dir, "out", "transcript.txt")
	if err := svc.ExportText(outPath, "导出的识别内容"); err != nil {
		t.Fatalf("ExportText failed: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil || string(got) != "导出的识别内容" {
		t.Fatalf("ExportText content mismatch: %q, err=%v", string(got), err)
	}
}

func TestSpeechServiceRealDaemonIntegration(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("cannot resolve home dir")
	}
	modelStore := filepath.Join(home, "Library", "Application Support", "Voxkite", "model-library", "store")
	if _, err := os.Stat(filepath.Join(modelStore, "sensevoice-int8")); err != nil {
		t.Skip("sensevoice-int8 model not installed locally; skipping real daemon integration test")
	}
	if _, err := os.Stat(filepath.Join(modelStore, "silero-vad")); err != nil {
		t.Skip("silero-vad model not installed locally; skipping real daemon integration test")
	}

	// 检查或编译 voxkite 与 voxkite-worker 原生二进制到临时目录
	repoRoot := filepath.Clean(filepath.Join("..", "..", ".."))
	binDir := t.TempDir()
	voxkiteBin := filepath.Join(binDir, "voxkite")
	workerBin := filepath.Join(binDir, "voxkite-worker")

	buildCmd := exec.Command("go", "build", "-tags", "native", "-o", voxkiteBin, "./cmd/voxkite")
	buildCmd.Dir = repoRoot
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Skipf("cannot build native voxkite binary: %v (%s)", err, string(out))
	}
	buildWorker := exec.Command("go", "build", "-tags", "native", "-o", workerBin, "./cmd/voxkite-worker")
	buildWorker.Dir = repoRoot
	if out, err := buildWorker.CombinedOutput(); err != nil {
		t.Skipf("cannot build native voxkite-worker binary: %v (%s)", err, string(out))
	}

	// 使用 macOS say 生成真实 16kHz PCM16 WAV 人声样本；若无 say 则跳过真实 ASR 文本校验
	wavPath := filepath.Join(binDir, "real_speech.wav")
	if sayPath, err := exec.LookPath("say"); err == nil {
		sayCmd := exec.Command(sayPath, "-o", wavPath, "--data-format=LEI16@16000", "Hello Voxkite desktop voice recognition test.")
		if out, err := sayCmd.CombinedOutput(); err != nil {
			t.Fatalf("say failed: %v (%s)", err, string(out))
		}
	} else {
		buildTestWAV(t, wavPath, 32000)
	}

	dataDir := filepath.Join(binDir, "desktop-data")
	rt := NewRuntimeService(RuntimeConfig{
		DataDir:        dataDir,
		VoxkiteBinary:  voxkiteBin,
		WorkerBinary:   workerBin,
		ModelCacheDir:  modelStore,
		CatalogPath:    filepath.Join(repoRoot, "models", "catalog.json"),
		StartupTimeout: 20 * time.Second,
	})
	defer rt.ShutdownUI(true)

	snap, err := rt.StartManaged(false)
	if err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}
	if !snap.Healthy {
		t.Fatalf("expected daemon healthy, got %+v", snap)
	}

	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Virtual Test Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	speechSvc := NewSpeechService(rt, NewAudioService(capProv))

	// 1. 真实 WAV 文件转写
	var doneMu sync.Mutex
	var fileDone = make(chan TaskProgressEvent, 1)
	var completedASR = make(chan ASRTextEvent, 4)
	speechSvc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
		if name == EventASRCompleted {
			completedASR <- ev
		}
	}, func(_ string, ev TaskProgressEvent) {
		if ev.Terminal {
			doneMu.Lock()
			select {
			case fileDone <- ev:
			default:
			}
			doneMu.Unlock()
		}
	})

	ref, err := speechSvc.TranscribeFile(TranscribeFileRequest{
		FilePath: wavPath,
		Model:    "sensevoice-int8",
		Language: "en",
		Mode:     "fast",
	})
	if err != nil {
		t.Fatalf("TranscribeFile failed: %v", err)
	}

	select {
	case ev := <-fileDone:
		if ev.Stage != "completed" || ev.Error != nil {
			t.Fatalf("real TranscribeFile failed: %+v", ev)
		}
	case <-time.After(60 * time.Second):
		t.Fatalf("real TranscribeFile timed out")
	}

	res, err := speechSvc.GetFileTaskResult(ref.TaskID)
	if err != nil {
		t.Fatalf("GetFileTaskResult failed: %v", err)
	}
	t.Logf("REAL FILE ASR OUTPUT: raw=%q selected=%q segments=%d", res.RawText, res.SelectedText, len(res.Segments))
	if strings.TrimSpace(res.SelectedText) == "" {
		t.Fatalf("expected non-empty real file transcription result")
	}

	// 2. 真实 /v1/realtime WebSocket 流式转写
	rtRef, err := speechSvc.StartRealtime(RealtimeStartRequest{
		Model:    "sensevoice-int8",
		Language: "en",
		Mode:     "fast",
	})
	if err != nil {
		t.Fatalf("real StartRealtime failed: %v", err)
	}

	// 读取真实 WAV 的 PCM 数据分片推入虚拟采集流
	rawWav, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatalf("read wav: %v", err)
	}
	pcmOffset := 44
	for i := pcmOffset; i < len(rawWav); i += 640 {
		end := i + 640
		if end > len(rawWav) {
			end = len(rawWav)
		}
		// 确保偶数长度
		chunk := rawWav[i:end]
		if len(chunk)%2 != 0 {
			chunk = chunk[:len(chunk)-1]
		}
		if len(chunk) > 0 {
			capProv.streams[0].emit(chunk)
		}
		time.Sleep(5 * time.Millisecond)
	}
	// 追加 600ms 静音帮助 VAD 收尾
	for i := 0; i < 30; i++ {
		capProv.streams[0].emit(make([]byte, 640))
		time.Sleep(5 * time.Millisecond)
	}

	rtRes, err := speechSvc.StopRealtime(rtRef.SessionID)
	if err != nil {
		t.Fatalf("real StopRealtime failed: %v", err)
	}
	t.Logf("REAL WS ASR OUTPUT: raw=%q selected=%q", rtRes.RawText, rtRes.SelectedText)
	if strings.TrimSpace(rtRes.SelectedText) == "" {
		t.Fatalf("expected non-empty real realtime transcription result")
	}
	if _, err := os.Stat(filepath.Join(modelStore, "zipformer-streaming-zh-en")); err == nil {
		t.Run("LiveCaptions", func(t *testing.T) {
			partial := make(chan string, 1)
			speechSvc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
				if name == EventASRPartial && strings.TrimSpace(ev.Text) != "" {
					select {
					case partial <- ev.Text:
					default:
					}
				}
			}, nil)
			ref, err := speechSvc.StartRealtime(RealtimeStartRequest{Captions: true})
			if err != nil {
				t.Fatal(err)
			}
			defer speechSvc.CancelRealtime(ref.SessionID)
			pcm := append(rawWav[44:], make([]byte, 32000)...)
			for i := 0; i < len(pcm); i += 640 {
				capProv.streams[1].emit(pcm[i:min(i+640, len(pcm))])
				time.Sleep(20 * time.Millisecond)
			}
			select {
			case text := <-partial:
				t.Logf("before stop: %q", text)
			case <-time.After(4 * time.Second):
				t.Fatal("no preview before stop")
			}
			ev, err := speechSvc.StopRealtime(ref.SessionID)
			if err != nil || ev.RawText == "" {
				t.Fatal(ev, err)
			}
			t.Logf("caption transcript: %q", ev.RawText)
			mgr, err := preferences.NewManager(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			prefs := NewPreferenceService(mgr, nil)
			rt.SetPreferenceService(prefs)
			prefs.SetPerformanceApplier(func(profile string, enabled bool, seconds int, keep bool) error {
				_, err := rt.ApplyPerformancePreferences(profile, enabled, seconds, keep)
				return err
			})
			draft := mgr.GetPreferences()
			draft.Performance.RestrictModelStartup = true
			if _, err := prefs.SavePreferences(draft); err != nil {
				t.Fatal(err)
			}
			if _, err := speechSvc.StartRealtime(RealtimeStartRequest{Captions: true}); err == nil || mapSpeechError(err).Code != "FORBIDDEN" {
				t.Fatalf("restricted: %v", err)
			}
			draft.Performance.RestrictModelStartup = false
			if _, err := prefs.SavePreferences(draft); err != nil {
				t.Fatal(err)
			}
			again, err := speechSvc.StartRealtime(RealtimeStartRequest{Captions: true})
			if err != nil {
				t.Fatal(err)
			}
			if err := speechSvc.CancelRealtime(again.SessionID); err != nil {
				t.Fatal(err)
			}
		})
	}
	for _, id := range []string{"sensevoice-int8", "parakeet-tdt-0.6b-v3-int8"} {
		t.Run("Segmented-"+id, func(t *testing.T) {
			if _, err := os.Stat(filepath.Join(modelStore, id)); err != nil {
				t.Skip("model missing")
			}
			final := make(chan string, 1)
			speechSvc.SetCallbacks(nil, func(name string, e ASRTextEvent) {
				if name == EventASRFinal && e.Text != "" {
					select {
					case final <- e.Text:
					default:
					}
				}
			}, nil)
			ref, err := speechSvc.StartRealtime(RealtimeStartRequest{Captions: true, CaptionMode: "segmented", Model: id})
			if err != nil || ref.Model != id {
				t.Fatal(ref, err)
			}
			defer speechSvc.CancelRealtime(ref.SessionID)
			stream := capProv.streams[len(capProv.streams)-1]
			pcm := append(rawWav[44:], make([]byte, 64000)...)
			for i := 0; i < len(pcm); i += 640 {
				stream.emit(pcm[i:min(i+640, len(pcm))])
				time.Sleep(20 * time.Millisecond)
			}
			select {
			case text := <-final:
				t.Logf("before stop: %q", text)
			case <-time.After(6 * time.Second):
				t.Fatal("no committed segment before stop")
			}
			ev, err := speechSvc.StopRealtime(ref.SessionID)
			if err != nil || ev.RawText == "" {
				t.Fatal(ev, err)
			}
		})
	}
	t.Run("HotkeyBuffered", func(t *testing.T) {
		provider := &fakeCaptureProvider{capacity: len(rawWav)}
		voice := NewSpeechService(rt, NewAudioService(provider))
		mgr, err := preferences.NewManager(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		pref := NewPreferenceService(mgr, nil)
		cfg := mgr.GetPreferences()
		cfg.Audio.DictationModel = "sensevoice-int8"
		if _, err := mgr.SavePreferences(cfg); err != nil {
			t.Fatal(err)
		}
		rt.SetPreferenceService(pref)
		svc := NewDictationService(voice, nil, pref, platform.Adapter{})
		defer svc.Close()
		started := time.Now()
		svc.coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown})
		for svc.GetState().State != dictation.StateRecording {
			if time.Since(started) > time.Second {
				t.Fatal(svc.GetState())
			}
			time.Sleep(time.Millisecond)
		}
		ready := time.Since(started)
		provider.mu.Lock()
		stream := provider.streams[0]
		provider.mu.Unlock()
		stream.emit(rawWav[44:])
		svc.coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp})
		for time.Since(started) < 30*time.Second {
			snap := svc.GetState()
			if snap.State == dictation.StateCompleted {
				t.Logf("virtual mic ready=%s finished=%s text=%q", ready, time.Since(started), snap.RawText)
				if !stream.stopped.Load() || !strings.Contains(strings.ToLower(snap.RawText), "test") || !snap.DeliveryResult.RetainedForCopy {
					t.Fatal(snap)
				}
				return
			}
			if snap.State == dictation.StateFailed || snap.State == dictation.StateCancelled {
				t.Fatal(snap)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal(svc.GetState())
	})
	_ = errors.Is // keep import clean if needed
}

func TestFileTaskRetiredBeforeTerminalCallbacks(t *testing.T) {
	for _, outcome := range []string{"completed", "failed", "canceled"} {
		t.Run(outcome, func(t *testing.T) {
			svc := NewSpeechService(nil, nil)
			svc.clientFactory = func() (SpeechClient, error) {
				return &fakeSpeechClient{transcribeFn: func(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
					if outcome == "failed" {
						return speech.Transcript{}, os.ErrInvalid
					}
					if outcome == "canceled" {
						return speech.Transcript{}, context.Canceled
					}
					return speech.Transcript{SelectedText: "done"}, nil
				}}, nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h := &fileTaskHandle{taskID: "file-1", done: make(chan struct{}), cancel: cancel}
			svc.fileTasks[h.taskID] = h
			path := filepath.Join(t.TempDir(), "input.wav")
			if err := os.WriteFile(path, []byte("test"), 0600); err != nil {
				t.Fatal(err)
			}
			check := func() {
				svc.mu.Lock()
				defer svc.mu.Unlock()
				if len(svc.fileTasks) != 0 {
					t.Error("terminal callback still sees busy file task")
				}
			}
			var stage string
			svc.SetCallbacks(nil, func(_ string, _ ASRTextEvent) { check() }, func(_ string, ev TaskProgressEvent) {
				if ev.Terminal {
					check()
					stage = ev.Stage
				}
			})
			svc.runFileTranscription(ctx, h, path, 4, "sensevoice-int8", "en", "fast")
			if stage != outcome {
				t.Fatalf("got %s, want %s", stage, outcome)
			}
		})
	}
}

func TestFloatingCaptions(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS caption panel")
	}
	cap := &fakeCaptureProvider{perm: audio.PermissionStatus{Microphone: "granted"}, devices: []audio.Device{{ID: "default", IsDefault: true}}}
	svc := NewSpeechService(nil, NewAudioService(cap))
	cli := &fakeSpeechClient{}
	svc.clientFactory = func() (SpeechClient, error) { return cli, nil }
	ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true, Mode: "smart", Model: "sensevoice-int8"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := cli.sessions[0].cfg
	if !cfg.Preview || cfg.Streaming != speech.StreamingTrue || cfg.Mode != speech.ModeRaw || cfg.Model != "zipformer-streaming-zh-en" {
		t.Fatal(cfg)
	}
	if _, err := svc.StartRealtime(RealtimeStartRequest{Captions: true}); err == nil {
		t.Fatal("duplicate")
	}
	if err := svc.CancelRealtime(ref.SessionID); err != nil {
		t.Fatal(err)
	}
	ref, err = svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil || cli.sessions[1].cfg.Streaming != "" {
		t.Fatal("normal session", err)
	}
	if _, err := svc.StopRealtime(ref.SessionID); err != nil {
		t.Fatal(err)
	}
}
