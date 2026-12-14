package services

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
)

type fakePlaybackStream struct {
	format audio.PlaybackFormat

	mu      sync.Mutex
	written []byte
	stopped bool
	drained bool
	writeCh chan struct{}
	stopCh  chan struct{}
}

func newFakePlaybackStream(format audio.PlaybackFormat) *fakePlaybackStream {
	return &fakePlaybackStream{
		format:  format,
		writeCh: make(chan struct{}, 16),
		stopCh:  make(chan struct{}),
	}
}

func (f *fakePlaybackStream) Write(ctx context.Context, pcm []byte) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.stopCh:
		return audio.ErrPlaybackStopped
	default:
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		return audio.ErrPlaybackStopped
	}
	f.written = append(f.written, pcm...)
	select {
	case f.writeCh <- struct{}{}:
	default:
	}
	return nil
}

func (f *fakePlaybackStream) Drain(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.stopCh:
		return audio.ErrPlaybackStopped
	default:
	}
	f.mu.Lock()
	f.drained = true
	f.mu.Unlock()
	return nil
}

func (f *fakePlaybackStream) Stop() error {
	f.mu.Lock()
	if !f.stopped {
		f.stopped = true
		close(f.stopCh)
	}
	f.mu.Unlock()
	return nil
}

func (f *fakePlaybackStream) Stats() audio.PlaybackStats {
	f.mu.Lock()
	defer f.mu.Unlock()
	return audio.PlaybackStats{
		PlayedBytes:  uint64(len(f.written)),
		PlayedFrames: uint64(len(f.written) / f.format.BytesPerFrame()),
	}
}

func (f *fakePlaybackStream) Format() audio.PlaybackFormat {
	return f.format
}

func (f *fakePlaybackStream) Bytes() []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]byte, len(f.written))
	copy(cp, f.written)
	return cp
}

func (f *fakePlaybackStream) IsStopped() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopped
}

type fakePlaybackProvider struct {
	mu      sync.Mutex
	devices []audio.Device
	streams []*fakePlaybackStream
}

func (p *fakePlaybackProvider) ListOutputDevices() ([]audio.Device, error) {
	return append([]audio.Device(nil), p.devices...), nil
}

func (p *fakePlaybackProvider) OpenPlayback(_ string, format audio.PlaybackFormat) (audio.PlaybackStream, error) {
	s := newFakePlaybackStream(format)
	p.mu.Lock()
	p.streams = append(p.streams, s)
	p.mu.Unlock()
	return s, nil
}

func (p *fakePlaybackProvider) LatestStream() *fakePlaybackStream {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.streams) == 0 {
		return nil
	}
	return p.streams[len(p.streams)-1]
}

func newMockTTSRuntime(t *testing.T, models []ModelResidencyInfo, handler http.Handler) (*RuntimeService, *httptest.Server) {
	t.Helper()
	rt, srv := newMockRuntimeWithServer(t, handler)
	rt.mu.Lock()
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Models = models
	if len(models) > 0 {
		rt.snapshot.Capabilities.TTS = CapabilityItem{
			Task:    "tts",
			Status:  CapabilityAvailable,
			ModelID: models[0].ID,
		}
	} else {
		rt.snapshot.Capabilities.TTS = CapabilityItem{
			Task:   "tts",
			Status: CapabilityMissing,
			Reason: "未安装 TTS 模型",
		}
	}
	rt.mu.Unlock()
	return rt, srv
}

func makeDeterministicWAV(sampleRate int, tag uint16, samples int) ([]byte, []byte) {
	pcm := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		binary.LittleEndian.PutUint16(pcm[i*2:i*2+2], tag+uint16(i))
	}
	wav, err := audio.EncodeWAVPCM16(audio.PlaybackFormat{
		SampleRate:    sampleRate,
		Channels:      1,
		BitsPerSample: 16,
	}, pcm)
	if err != nil {
		panic(err)
	}
	return wav, pcm
}

func TestSynthesisListVoices(t *testing.T) {
	rtMissing, srv1 := newMockTTSRuntime(t, nil, http.NewServeMux())
	defer srv1.Close()

	svcMissing := NewSynthesisService(rtMissing, &fakePlaybackProvider{})
	res, err := svcMissing.ListVoices("")
	if err != nil {
		t.Fatalf("ListVoices failed: %v", err)
	}
	if res.Installed || len(res.Voices) != 0 || res.Reason == "" {
		t.Fatalf("expected uninstalled TTS status with empty voices, got %+v", res)
	}

	models := []ModelResidencyInfo{{
		ID:      KokoroModelID,
		Version: "1.1",
		Task:    "tts",
		State:   "loaded",
	}}
	rtInstalled, srv2 := newMockTTSRuntime(t, models, http.NewServeMux())
	defer srv2.Close()

	svcInstalled := NewSynthesisService(rtInstalled, &fakePlaybackProvider{})
	res2, err := svcInstalled.ListVoices("")
	if err != nil {
		t.Fatalf("ListVoices failed: %v", err)
	}
	if !res2.Installed || len(res2.Models) != 1 || len(res2.Voices) != len(kokoroVoiceNames) {
		t.Fatalf("expected %d kokoro voices, got installed=%v models=%d voices=%d",
			len(kokoroVoiceNames), res2.Installed, len(res2.Models), len(res2.Voices))
	}
}

func TestSynthesisLongTextChunkingAndSequentialPlayback(t *testing.T) {
	text := "第一句中文测试内容，确保不被截断。第二句英文 Hello Voxkite! 第三句继续验证分段顺序完整性。"
	chunks := splitSpeechChunks(text, 48)
	if len(chunks) < 3 {
		t.Fatalf("expected >= 3 chunks, got %d: %v", len(chunks), chunks)
	}

	var (
		mu          sync.Mutex
		gotInputs   []string
		gotAuth     []string
		expectedPCM []byte
	)

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		gotAuth = append(gotAuth, r.Header.Get("Authorization"))
		body, _ := io.ReadAll(r.Body)
		var req struct {
			Input string  `json:"input"`
			Model string  `json:"model"`
			Voice string  `json:"voice"`
			Speed float64 `json:"speed"`
		}
		_ = json.Unmarshal(body, &req)

		mu.Lock()
		idx := len(gotInputs)
		gotInputs = append(gotInputs, req.Input)
		wav, pcm := makeDeterministicWAV(24000, uint16((idx+1)*100), 64)
		expectedPCM = append(expectedPCM, pcm...)
		mu.Unlock()

		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wav)
	})

	models := []ModelResidencyInfo{{ID: KokoroModelID, Task: "tts", State: "loaded"}}
	rt, srv := newMockTTSRuntime(t, models, mux)
	defer srv.Close()

	provider := &fakePlaybackProvider{}
	svc := NewSynthesisService(rt, provider)
	svc.chunkMaxBytes = 48

	var (
		evMu   sync.Mutex
		events []TTSProgressEvent
		doneCh = make(chan struct{})
	)
	svc.SetProgressCallback(func(ev TTSProgressEvent) {
		evMu.Lock()
		events = append(events, ev)
		done := ev.SynthState == "completed" && ev.PlayState == "idle"
		evMu.Unlock()
		if done {
			select {
			case <-doneCh:
			default:
				close(doneCh)
			}
		}
	})

	ref, err := svc.SynthesizeAndPlay(SynthesizeRequest{
		Text:  text,
		Model: KokoroModelID,
		Voice: "zf_001",
		Speed: 1.1,
	})
	if err != nil {
		t.Fatalf("SynthesizeAndPlay failed: %v", err)
	}
	if ref.TaskID == "" {
		t.Fatal("expected non-empty TaskID")
	}

	select {
	case <-doneCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for synthesis & playback completion")
	}

	if len(gotInputs) != len(chunks) {
		t.Fatalf("expected %d speech requests, got %d", len(chunks), len(gotInputs))
	}
	for i := range chunks {
		if gotInputs[i] != chunks[i] {
			t.Fatalf("chunk %d mismatch: got %q, want %q", i, gotInputs[i], chunks[i])
		}
		if gotAuth[i] != "Bearer test-inference-token" {
			t.Fatalf("expected inference bearer token, got %q", gotAuth[i])
		}
	}

	stream := provider.LatestStream()
	if stream == nil {
		t.Fatal("expected opened playback stream")
	}
	if !bytes.Equal(stream.Bytes(), expectedPCM) {
		t.Fatalf("played PCM mismatch: got %d bytes, want %d bytes", len(stream.Bytes()), len(expectedPCM))
	}

	evMu.Lock()
	defer evMu.Unlock()
	hasIntermediate := false
	for _, ev := range events {
		if ev.SynthState == "synthesizing" && ev.PlayState == "playing" {
			hasIntermediate = true
		}
	}
	if !hasIntermediate {
		t.Fatalf("expected intermediate synthesizing/playing progress event, got %+v", events)
	}
}

func TestSynthesisCancelAndStopNoLeak(t *testing.T) {
	firstChunkStarted := make(chan struct{})
	releaseSecondChunk := make(chan struct{})
	var reqCount atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		if n == 1 {
			wav, _ := makeDeterministicWAV(24000, 10, 32)
			w.Header().Set("Content-Type", "audio/wav")
			_, _ = w.Write(wav)
			close(firstChunkStarted)
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-releaseSecondChunk:
			wav, _ := makeDeterministicWAV(24000, 20, 32)
			_, _ = w.Write(wav)
		}
	})

	models := []ModelResidencyInfo{{ID: KokoroModelID, Task: "tts", State: "loaded"}}
	rt, srv := newMockTTSRuntime(t, models, mux)
	defer srv.Close()
	defer close(releaseSecondChunk)

	provider := &fakePlaybackProvider{}
	svc := NewSynthesisService(rt, provider)
	svc.chunkMaxBytes = 20

	var (
		evMu   sync.Mutex
		events []TTSProgressEvent
	)
	svc.SetProgressCallback(func(ev TTSProgressEvent) {
		evMu.Lock()
		events = append(events, ev)
		evMu.Unlock()
	})

	ref, err := svc.SynthesizeAndPlay(SynthesizeRequest{
		Text:  "第一段测试文本。第二段测试文本。第三段测试文本。",
		Model: KokoroModelID,
		Voice: "zf_001",
		Speed: 1.0,
	})
	if err != nil {
		t.Fatalf("SynthesizeAndPlay failed: %v", err)
	}

	<-firstChunkStarted
	time.Sleep(20 * time.Millisecond)

	if err := svc.CancelSynthesis(ref.TaskID); err != nil {
		t.Fatalf("CancelSynthesis failed: %v", err)
	}

	stream := provider.LatestStream()
	if stream == nil || !stream.IsStopped() {
		t.Fatal("expected playback stream to be stopped immediately on cancel")
	}

	evMu.Lock()
	last := events[len(events)-1]
	evMu.Unlock()
	if last.SynthState != "canceled" || last.PlayState != "stopped" {
		t.Fatalf("expected terminal canceled/stopped event, got %+v", last)
	}
	if reqCount.Load() > 2 {
		t.Fatalf("expected subsequent chunks not to be requested after cancel, got %d requests", reqCount.Load())
	}
}

func TestSynthesisExportWAVAtomicAndCleanupOnFailure(t *testing.T) {
	var callNum atomic.Int32
	var expectedPCM []byte

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/audio/speech", func(w http.ResponseWriter, r *http.Request) {
		n := callNum.Add(1)
		if n >= 4 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"code":"INTERNAL","message":"合成引擎异常"}}`))
			return
		}
		wav, pcm := makeDeterministicWAV(24000, uint16(n*50), 40)
		expectedPCM = append(expectedPCM, pcm...)
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(wav)
	})

	models := []ModelResidencyInfo{{ID: KokoroModelID, Task: "tts", State: "loaded"}}
	rt, srv := newMockTTSRuntime(t, models, mux)
	defer srv.Close()

	svc := NewSynthesisService(rt, &fakePlaybackProvider{})
	svc.chunkMaxBytes = 25

	outDir := t.TempDir()
	okPath := filepath.Join(outDir, "ok.wav")
	res, err := svc.ExportWAV(SynthesizeRequest{
		Text:  "第一段导出。第二段导出。第三段导出。",
		Model: KokoroModelID,
		Voice: "zf_001",
		Speed: 1.0,
	}, okPath)
	if err != nil {
		t.Fatalf("ExportWAV failed: %v", err)
	}
	if res.SampleRate != 24000 || res.Channels != 1 || res.BytesWritten != int64(44+len(expectedPCM)) {
		t.Fatalf("unexpected export result: %+v", res)
	}

	raw, err := os.ReadFile(okPath)
	if err != nil {
		t.Fatalf("ReadFile failed: %v", err)
	}
	gotFmt, gotPCM, err := audio.ParseWAVPCM16(raw)
	if err != nil {
		t.Fatalf("exported WAV invalid: %v", err)
	}
	if gotFmt.SampleRate != 24000 || !bytes.Equal(gotPCM, expectedPCM) {
		t.Fatalf("exported WAV PCM mismatch")
	}

	// 失败场景：必须清理临时文件且不得生成目标文件。
	failPath := filepath.Join(outDir, "fail.wav")
	_, err = svc.ExportWAV(SynthesizeRequest{
		Text:  "一段。二段。",
		Model: KokoroModelID,
		Voice: "zf_001",
	}, failPath)
	if err == nil {
		t.Fatal("expected ExportWAV to fail when backend returns 500")
	}
	if _, statErr := os.Stat(failPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("failed export must not leave output file, got stat err=%v", statErr)
	}
	entries, _ := os.ReadDir(outDir)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("leftover temporary file detected: %s", entry.Name())
		}
	}
}

func TestSynthesisRealKokoroIntegration(t *testing.T) {
	endpoint := strings.TrimSpace(os.Getenv("VOXKITE_REAL_TTS_ENDPOINT"))
	tokenFile := strings.TrimSpace(os.Getenv("VOXKITE_REAL_TTS_TOKEN_FILE"))
	if endpoint == "" || tokenFile == "" {
		t.Skip("set VOXKITE_REAL_TTS_ENDPOINT and VOXKITE_REAL_TTS_TOKEN_FILE to run real Kokoro integration test")
	}

	tokens, err := LoadCredentialsFile(tokenFile)
	if err != nil {
		t.Fatalf("LoadCredentialsFile failed: %v", err)
	}
	client, err := NewRuntimeClient(endpoint, tokens)
	if err != nil {
		t.Fatalf("NewRuntimeClient failed: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	models, err := client.ListModels(ctx)
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}

	// 若 TTS 模型尚未驻留加载，则通过 Admin API 触发加载并等待就绪。
	if status, stErr := client.ModelStatus(ctx, KokoroModelID); stErr != nil || status.State != "loaded" {
		loadReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
			client.baseURL.JoinPath("/v1/models/"+KokoroModelID+"/load").String(), nil)
		if err != nil {
			t.Fatalf("build load request failed: %v", err)
		}
		loadReq.Header.Set("Authorization", "Bearer "+tokens.Admin)
		loadResp, err := client.http.Do(loadReq)
		if err != nil {
			t.Fatalf("load model request failed: %v", err)
		}
		loadBody, _ := io.ReadAll(loadResp.Body)
		loadResp.Body.Close()
		if loadResp.StatusCode < 200 || loadResp.StatusCode >= 300 {
			t.Fatalf("load model HTTP %d: %s", loadResp.StatusCode, string(loadBody))
		}
		var op struct {
			OperationID string `json:"operation_id"`
		}
		_ = json.Unmarshal(loadBody, &op)
		if op.OperationID != "" {
			for i := 0; i < 60; i++ {
				var opState struct {
					Status string `json:"status"`
					Error  string `json:"error"`
				}
				if err := client.doJSON(ctx, http.MethodGet, "/v1/operations/"+op.OperationID, tokens.Admin, &opState); err == nil {
					if opState.Status == "completed" {
						break
					}
					if opState.Status == "failed" {
						t.Fatalf("load model operation failed: %s", opState.Error)
					}
				}
				time.Sleep(250 * time.Millisecond)
			}
		}
		if stAfter, stAfterErr := client.ModelStatus(ctx, KokoroModelID); stAfterErr == nil {
			t.Logf("Kokoro status after load: state=%s err=%s", stAfter.State, stAfter.ErrorCode)
		}
	}

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          t.TempDir(),
		VoxkiteConfigDir: t.TempDir(),
	})
	rt.mu.Lock()
	rt.client = client
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Endpoint = endpoint
	rt.snapshot.Models = models
	rt.mu.Unlock()

	svc := NewSynthesisService(rt, &fakePlaybackProvider{})
	svc.chunkMaxBytes = 40

	voicesRes, err := svc.ListVoices(KokoroModelID)
	if err != nil {
		t.Fatalf("ListVoices failed: %v", err)
	}
	if !voicesRes.Installed || len(voicesRes.Voices) != 103 {
		t.Fatalf("expected installed Kokoro with 103 voices, got installed=%v count=%d reason=%s",
			voicesRes.Installed, len(voicesRes.Voices), voicesRes.Reason)
	}

	outPath := filepath.Join(t.TempDir(), "real-kokoro-export.wav")
	res, err := svc.ExportWAV(SynthesizeRequest{
		Text:  "你好，这是本地语音合成长文本第一段测试。今天天气晴朗，适合测试语音合成。Hello world, this is the third sentence.",
		Model: KokoroModelID,
		Voice: "zf_001",
		Speed: 1.0,
	}, outPath)
	if err != nil {
		t.Fatalf("real Kokoro ExportWAV failed: %v", err)
	}
	if res.SampleRate != 24000 || res.Channels != 1 || res.BytesWritten <= 44 || res.DurationMs <= 0 {
		t.Fatalf("unexpected real export result: %+v", res)
	}

	raw, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read exported WAV failed: %v", err)
	}
	fmtInfo, pcm, err := audio.ParseWAVPCM16(raw)
	if err != nil {
		t.Fatalf("ParseWAVPCM16 failed: %v", err)
	}
	var nonZero int
	for i := 0; i+1 < len(pcm); i += 2 {
		if pcm[i] != 0 || pcm[i+1] != 0 {
			nonZero++
		}
	}
	if nonZero == 0 {
		t.Fatal("expected non-silent synthesized PCM samples from real Kokoro")
	}
	t.Logf("REAL KOKORO EXPORT OK: bytes=%d sampleRate=%dHz channels=%d durationMs=%d nonZeroSamples=%d",
		res.BytesWritten, fmtInfo.SampleRate, fmtInfo.Channels, res.DurationMs, nonZero)
}

func TestSynthesisKokoroVariants(t *testing.T) {
	const fp = "kokoro-multi-lang-v1_1"
	rt, srv := newMockTTSRuntime(t, []ModelResidencyInfo{{ID: KokoroModelID, Task: "tts", State: "loaded"}, {ID: fp, Task: "tts", State: "ABSENT", Version: "v1_1"}}, http.NewServeMux())
	defer srv.Close()
	dir := t.TempDir()
	rt.cfg.ModelCacheDir = dir
	rt.snapshot.Ownership = OwnershipManaged
	svc := NewSynthesisService(rt, &fakePlaybackProvider{})
	if got, err := svc.ListVoices(""); err != nil || len(got.Models) != 1 {
		t.Fatalf("uninstalled option exposed: %v %v", got.Models, err)
	}
	root := filepath.Join(dir, fp, "v1_1")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".installed"), []byte("marker"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := svc.ListVoices(fp)
	if err != nil || len(got.Models) != 1 || got.Models[0].ID != fp || len(got.Voices) != 103 || got.Voices[0].ModelID != fp {
		t.Fatalf("wrong FP32 voices: %v %v", got.Models, err)
	}
}
