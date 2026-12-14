//go:build native && darwin && amd64

package embedded

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

// These arbitrary test estimates exercise accounting, not physical memory sizing.
const (
	residentMeasureModel     = int64(100) << 20
	residentMeasureDecode    = int64(40) << 20
	residentMeasureSynthesis = int64(60) << 20
)

// Darwin ps reports rss in units of 1024 bytes.
func residentMeasureParseRSS(output string) (int64, error) {
	value := strings.TrimSpace(output)
	if value == "" {
		return 0, errors.New("missing RSS")
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return 0, fmt.Errorf("invalid RSS value %q", value)
		}
	}
	kib, err := strconv.ParseUint(value, 10, 64)
	if err != nil || kib == 0 || kib > math.MaxInt64/1024 {
		return 0, fmt.Errorf("invalid or overflowing RSS value %q", value)
	}
	return int64(kib * 1024), nil
}

func residentMeasureCurrentRSS() (int64, error) {
	output, err := exec.Command("/bin/ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return 0, fmt.Errorf("ps RSS: %w", err)
	}
	return residentMeasureParseRSS(string(output))
}

type residentMeasureDecoder struct {
	asr.ASRModel
	budget     *resource.ResidentBudget
	observed   resource.ResidentSnapshot
	calls      int
	peak       int64
	peakErr    error
	current    int64
	currentErr error
}

func (m *residentMeasureDecoder) Decode(ctx context.Context, b speech.AudioBuffer, o asr.DecodeOptions) (asr.SegmentResult, error) {
	m.observed = m.budget.Snapshot()
	m.calls++
	var u syscall.Rusage
	m.peakErr = syscall.Getrusage(syscall.RUSAGE_SELF, &u)
	m.peak = u.Maxrss
	m.current, m.currentErr = residentMeasureCurrentRSS()
	return m.ASRModel.Decode(ctx, b, o)
}

func TestNativeResidentBudgetMeasurements(t *testing.T) {
	residentMeasureScenario(t, false)
}

func TestNativeResidentBudgetLowLimit(t *testing.T) {
	residentMeasureScenario(t, true)
}

func residentMeasureScenario(t *testing.T, lowLimit bool) {
	t.Helper()
	limit := int64(1 << 30)
	if lowLimit {
		limit = 3*residentMeasureModel + residentMeasureSynthesis + 10<<20
	}
	if os.Getenv("VOXKITE_BENCH_RESIDENT_MEMORY") != "1" {
		t.Skip("set VOXKITE_BENCH_RESIDENT_MEMORY=1 for exclusive native measurement")
	}
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		t.Fatal("VOXKITE_MODEL_CACHE is required")
	}
	var asrDir string
	for _, name := range []string{"sensevoice-int8-2024-07-17", sherpa.SenseVoiceModelID} {
		dir := filepath.Join(root, name)
		if _, err := os.Stat(filepath.Join(dir, "model.int8.onnx")); err == nil {
			asrDir = dir
			break
		}
	}
	if asrDir == "" {
		t.Fatal("SenseVoice model missing")
	}
	vadDir, ttsDir := filepath.Join(root, sherpa.SileroVADModelID), filepath.Join(root, sherpa.KokoroModelID)
	for _, p := range []string{filepath.Join(asrDir, "tokens.txt"), filepath.Join(asrDir, "test_wavs/en.wav"), filepath.Join(vadDir, "silero_vad.onnx"), ttsDir} {
		if _, err := os.Stat(p); err != nil {
			t.Fatal("required model or fixture missing")
		}
	}
	f, err := os.Open(filepath.Join(asrDir, "test_wavs/en.wav"))
	if err != nil {
		t.Fatal("open fixture failed")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		_ = f.Close()
		t.Fatal("fixture hash failed")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		_ = f.Close()
		t.Fatal("fixture seek failed")
	}
	t.Logf("fixture_sha256=%x", hash.Sum(nil))
	reader, err := audio.NewWAVReader(f, 0)
	if err != nil {
		_ = f.Close()
		t.Fatal("invalid fixture")
	}
	info := reader.Info()
	var samples []float32
	chunk := make([]float32, 4096)
	for {
		n, e := reader.ReadMono(chunk)
		samples = append(samples, chunk[:n]...)
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			_ = f.Close()
			t.Fatal("fixture read failed")
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal("fixture close failed")
	}
	if info.SampleRate != 16000 || len(samples) == 0 {
		t.Fatal("fixture must contain 16 kHz audio")
	}
	t.Logf("platform=darwin/amd64 threads=1 fixture=test_wavs/en.wav sample_rate=%d samples=%d model_estimate=%d decode_workspace=%d synthesis_workspace=%d limit=%d", info.SampleRate, len(samples), residentMeasureModel, residentMeasureDecode, residentMeasureSynthesis, limit)
	peak := func(stage string, r *Runtime) {
		t.Helper()
		var u syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
			t.Fatalf("getrusage: %v", err)
		}
		current, err := residentMeasureCurrentRSS()
		if err != nil {
			t.Fatalf("current RSS: %v", err)
		}
		t.Logf("stage=%s current_rss_bytes=%d peak_rss_bytes=%d logical=%+v", stage, current, u.Maxrss, r.residentBudget.Snapshot())
	}
	ctx := context.Background()
	r := newTestRuntime(t, func(o *Options) {
		o.ASR = sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"})
		o.VAD = sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"})
		o.TTS = sherpa.NewTTSProvider(sherpa.TTSOptions{NumThreads: 1})
		o.Config.ASR.Provider = "sherpa"
		o.Config.ASR.Model = sherpa.SenseVoiceModelID
		o.Config.VAD.Provider = "sherpa"
		o.Config.TTS.Enabled = true
		o.Config.TTS.Provider = "sherpa"
		o.Config.TTS.Model = sherpa.KokoroModelID
		o.VADModelID = sherpa.SileroVADModelID
		o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{sherpa.SenseVoiceModelID: {ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: asrDir}, sherpa.SileroVADModelID: {ID: sherpa.SileroVADModelID, Version: "v4", Path: vadDir}, sherpa.KokoroModelID: {ID: sherpa.KokoroModelID, Version: "v1", Path: ttsDir}}}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: limit, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: residentMeasureModel}, nil
		}, EstimateASRDecode: func(context.Context, speech.ModelSpec, speech.AudioFormat, int) (int64, error) {
			return residentMeasureDecode, nil
		}, EstimateSynthesis: func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error) {
			return residentMeasureSynthesis, nil
		}}
	})
	peak("baseline", r)
	for _, item := range []struct{ id, task string }{{sherpa.SenseVoiceModelID, TaskASR}, {sherpa.SileroVADModelID, TaskVAD}, {sherpa.KokoroModelID, TaskTTS}} {
		if err := r.LoadModel(ctx, item.id, item.task); err != nil {
			t.Fatalf("load %s failed: %v", item.id, err)
		}
		peak("loaded_"+item.task, r)
	}
	check := func(stage string, models, work int64, active int) {
		t.Helper()
		s := r.residentBudget.Snapshot()
		if s.Used.ModelBytes != models || s.Used.WorkspaceBytes != work || s.Used.KVBytes != 0 || s.Active != active {
			t.Fatalf("%s: unexpected logical snapshot %+v", stage, s)
		}
	}
	check("models", 3*residentMeasureModel, 0, 3)
	format := speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 24000, Channels: 1}
	stream, err := r.Synthesize(ctx, speech.SynthesizeRequest{Text: "Hello world.", Voice: "af_maple", Format: format})
	if err != nil {
		t.Fatalf("synthesis failed: %v", err)
	}
	defer func() {
		if err := stream.Close(); err != nil {
			t.Error("stream cleanup failed")
		}
	}()
	check("generated stream", 3*residentMeasureModel, residentMeasureSynthesis, 4)
	peak("synthesized_stream_open", r)
	if lowLimit {
		wav, err := os.ReadFile(filepath.Join(asrDir, "test_wavs/en.wav"))
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		transcribe := func() (speech.Transcript, error) {
			return r.Transcribe(ctx, speech.TranscribeRequest{Model: sherpa.SenseVoiceModelID, Audio: bytes.NewReader(wav), Mode: speech.ModeRaw})
		}
		_, err = transcribe()
		var typed *speech.Error
		if !errors.As(err, &typed) || speech.CodeOf(err) != speech.CodeResourceExhausted {
			t.Fatalf("Transcribe with stream open: %v, want typed RESOURCE_EXHAUSTED", err)
		}
		check("rejected decode", 3*residentMeasureModel, residentMeasureSynthesis, 4)
		peak("rejected_decode", r)
		if err := stream.Close(); err != nil {
			t.Fatalf("stream close: %v", err)
		}
		check("stream closed", 3*residentMeasureModel, 0, 3)
		peak("low_limit_stream_closed", r)
		transcript, err := transcribe()
		if err != nil {
			t.Fatalf("Transcribe after stream close: %v", err)
		}
		if strings.TrimSpace(transcript.RawText) == "" {
			t.Fatal("empty recognition after stream close")
		}
		check("retry returned", 3*residentMeasureModel, 0, 3)
		peak("retry_returned", r)
		for _, id := range []string{sherpa.KokoroModelID, sherpa.SenseVoiceModelID, sherpa.SileroVADModelID} {
			if err := r.UnloadModel(ctx, id); err != nil {
				t.Fatalf("unload %s: %v", id, err)
			}
		}
		check("unloaded", 0, 0, 0)
		peak("low_limit_unloaded", r)
		if err := r.Close(); err != nil {
			t.Fatalf("runtime close: %v", err)
		}
		check("closed", 0, 0, 0)
		peak("low_limit_closed", r)
		return
	}
	model, lease, err := r.acquireASR(ctx, sherpa.SenseVoiceModelID)
	if err != nil {
		t.Fatalf("acquire ASR: %v", err)
	}
	wrapped := model.(*residentASRModel)
	observer := &residentMeasureDecoder{ASRModel: wrapped.ASRModel, budget: r.residentBudget}
	wrapped.ASRModel = observer
	result, decodeErr := model.Decode(ctx, speech.AudioBuffer{Format: speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1}, Samples: samples}, asr.DecodeOptions{})
	lease.Release()
	if decodeErr != nil {
		t.Fatalf("decode failed: %v", decodeErr)
	}
	if strings.TrimSpace(result.Text) == "" {
		t.Fatal("empty recognition")
	}
	if observer.calls != 1 || observer.observed.Used.ModelBytes != 3*residentMeasureModel || observer.observed.Used.WorkspaceBytes != residentMeasureSynthesis+residentMeasureDecode || observer.observed.Active != 5 {
		t.Fatalf("during decode: calls=%d snapshot=%+v", observer.calls, observer.observed)
	}
	if observer.peakErr != nil {
		t.Fatalf("decode entry getrusage: %v", observer.peakErr)
	}
	if observer.currentErr != nil {
		t.Fatalf("decode entry current RSS: %v", observer.currentErr)
	}
	t.Logf("stage=decode_entry current_rss_bytes=%d peak_rss_bytes=%d logical=%+v", observer.current, observer.peak, observer.observed)
	check("decode returned", 3*residentMeasureModel, residentMeasureSynthesis, 4)
	peak("decode_returned", r)
	total := 0
	nonzero := false
	for {
		frame, e := stream.ReadFrame(ctx)
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			t.Fatal("stream read failed")
		}
		if frame.Format != format || len(frame.Data) == 0 || len(frame.Data)%2 != 0 || frame.StartSample != int64(total/2) {
			t.Fatal("invalid audio frame")
		}
		total += len(frame.Data)
		for _, b := range frame.Data {
			if b != 0 {
				nonzero = true
			}
		}
	}
	if total == 0 || !nonzero {
		t.Fatal("empty or silent synthesis")
	}
	check("stream read", 3*residentMeasureModel, residentMeasureSynthesis, 4)
	peak("stream_read", r)
	if err := stream.Close(); err != nil {
		t.Fatal("stream close failed")
	}
	check("stream closed", 3*residentMeasureModel, 0, 3)
	peak("stream_closed", r)
	for _, id := range []string{sherpa.KokoroModelID, sherpa.SenseVoiceModelID, sherpa.SileroVADModelID} {
		if err := r.UnloadModel(ctx, id); err != nil {
			t.Fatalf("unload %s: %v", id, err)
		}
	}
	check("unloaded", 0, 0, 0)
	peak("unloaded", r)
	if err := r.Close(); err != nil {
		t.Fatalf("runtime close: %v", err)
	}
	check("closed", 0, 0, 0)
	peak("closed", r)
}

func TestNativeResidentBudgetVADContention(t *testing.T) {
	if os.Getenv("VOXKITE_BENCH_RESIDENT_MEMORY") != "1" {
		t.Skip("set VOXKITE_BENCH_RESIDENT_MEMORY=1 for exclusive native measurement")
	}
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		t.Fatal("VOXKITE_MODEL_CACHE is required")
	}
	var asrDir string
	for _, name := range []string{"sensevoice-int8-2024-07-17", sherpa.SenseVoiceModelID} {
		dir := filepath.Join(root, name)
		if _, err := os.Stat(filepath.Join(dir, "model.int8.onnx")); err == nil {
			asrDir = dir
			break
		}
	}
	if asrDir == "" {
		t.Fatal("SenseVoice model missing")
	}
	vadDir := filepath.Join(root, sherpa.SileroVADModelID)
	for _, path := range []string{filepath.Join(asrDir, "tokens.txt"), filepath.Join(asrDir, "test_wavs/en.wav"), filepath.Join(vadDir, "silero_vad.onnx")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("required model or fixture: %v", err)
		}
	}
	const workspace = int64(40) << 20
	ctx := context.Background()
	r := newTestRuntime(t, func(o *Options) {
		o.ASR = sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"})
		o.VAD = sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"})
		o.Config.ASR.Provider, o.Config.ASR.Model = "sherpa", sherpa.SenseVoiceModelID
		o.Config.VAD.Provider = "sherpa"
		o.VADModelID = sherpa.SileroVADModelID
		o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{
			sherpa.SenseVoiceModelID: {ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: asrDir},
			sherpa.SileroVADModelID:  {ID: sherpa.SileroVADModelID, Version: "v4", Path: vadDir},
		}}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 2*residentMeasureModel + workspace, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: residentMeasureModel}, nil
		}, EstimateVADSession: func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error) { return workspace, nil }}
	})
	observe := func(stage string, models, work int64, active int) {
		t.Helper()
		s := r.residentBudget.Snapshot()
		if s.Used.ModelBytes != models || s.Used.WorkspaceBytes != work || s.Used.KVBytes != 0 || s.Active != active {
			t.Fatalf("%s: snapshot %+v", stage, s)
		}
		var u syscall.Rusage
		if err := syscall.Getrusage(syscall.RUSAGE_SELF, &u); err != nil {
			t.Fatal(err)
		}
		current, err := residentMeasureCurrentRSS()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("stage=%s current_rss_bytes=%d peak_rss_bytes=%d logical=%+v", stage, current, u.Maxrss, s)
	}
	if r.cfg.Resources.MaxSessions < 2 {
		t.Fatal("scenario requires at least two session slots")
	}
	for _, item := range []struct{ id, task string }{{sherpa.SenseVoiceModelID, TaskASR}, {sherpa.SileroVADModelID, TaskVAD}} {
		if err := r.LoadModel(ctx, item.id, item.task); err != nil {
			t.Fatalf("load %s: %v", item.id, err)
		}
	}
	observe("models_loaded", 2*residentMeasureModel, 0, 2)
	cfg := speech.SessionConfig{Model: sherpa.SenseVoiceModelID, Format: speech.FormatPCM16Mono16k}
	first, err := r.NewSession(ctx, cfg)
	if err != nil {
		t.Fatalf("first session: %v", err)
	}
	defer func() {
		if err := first.Close(); err != nil {
			t.Errorf("first cleanup: %v", err)
		}
	}()
	observe("first_open", 2*residentMeasureModel, workspace, 3)
	second, err := r.NewSession(ctx, cfg)
	if err == nil {
		if closeErr := second.Close(); closeErr != nil {
			t.Errorf("unexpected session cleanup: %v", closeErr)
		}
		t.Fatal("second session unexpectedly admitted")
	}
	if !errors.Is(err, speech.ErrResourceExhausted) || !strings.Contains(err.Error(), "resident budget exhausted") {
		t.Fatalf("expected resident budget rejection, got: %v", err)
	}
	observe("second_rejected", 2*residentMeasureModel, workspace, 3)
	f, err := os.Open(filepath.Join(asrDir, "test_wavs/en.wav"))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := audio.NewWAVReader(f, 0)
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if reader.Info().SampleRate != 16000 {
		_ = f.Close()
		t.Fatal("fixture sample rate")
	}
	var samples []float32
	chunk := make([]float32, 4096)
	for {
		n, e := reader.ReadMono(chunk)
		samples = append(samples, chunk[:n]...)
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			_ = f.Close()
			t.Fatal(e)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	pcm, err := audio.Float32ToPCM16(samples, nil)
	if err != nil || len(pcm) == 0 {
		t.Fatalf("fixture PCM: %v", err)
	}
	for offset := 0; offset < len(pcm); offset += 8192 {
		end := offset + 8192
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := first.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: pcm[offset:end], StartSample: int64(offset / 2)}); err != nil {
			t.Fatalf("feed: %v", err)
		}
	}
	observe("audio_fed", 2*residentMeasureModel, workspace, 3)
	eventsDone := make(chan struct{})
	go func() {
		for range first.Events() {
		}
		close(eventsDone)
	}()
	transcript, err := first.Finish(ctx)
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	<-eventsDone
	if strings.TrimSpace(transcript.RawText) == "" {
		t.Fatal("empty recognition")
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	observe("first_closed", 2*residentMeasureModel, 0, 2)
	second, err = r.NewSession(ctx, cfg)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	observe("retry_open", 2*residentMeasureModel, workspace, 3)
	if err := second.Close(); err != nil {
		t.Fatalf("retry close: %v", err)
	}
	observe("retry_closed", 2*residentMeasureModel, 0, 2)
	for _, id := range []string{sherpa.SenseVoiceModelID, sherpa.SileroVADModelID} {
		if err := r.UnloadModel(ctx, id); err != nil {
			t.Fatalf("unload: %v", err)
		}
	}
	observe("unloaded", 0, 0, 0)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	observe("closed", 0, 0, 0)
}

func TestResidentMeasureParseRSS(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        int64
		valid       bool
	}{
		{"kilobytes", " 1234\n", 1234 * 1024, true},
		{"minimum", "1\n", 1024, true},
		{"maximum", "9007199254740991", 9223372036854774784, true},
		{"empty", " \n", 0, false},
		{"zero", "0", 0, false},
		{"negative", "-1", 0, false},
		{"unit suffix", "12 KB", 0, false},
		{"multiple values", "12\n34", 0, false},
		{"decimal", "1.5", 0, false},
		{"overflow bytes", "9007199254740992", 0, false},
		{"overflow integer", "18446744073709551616", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := residentMeasureParseRSS(tc.input)
			if (err == nil) != tc.valid || (tc.valid && got != tc.want) {
				t.Fatalf("parse %q: got %d, error %v; want %d, valid %t", tc.input, got, err, tc.want, tc.valid)
			}
		})
	}
}

// residentCancelProvider holds a real decode at its entry until the test releases it.
type residentCancelProvider struct {
	asr.ASRProvider
	entered, release chan struct{}
	returned         chan error
	started          atomic.Bool
}

func (p *residentCancelProvider) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	m, err := p.ASRProvider.Load(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &residentCancelModel{ASRModel: m, p: p}, nil
}

type residentCancelModel struct {
	asr.ASRModel
	p *residentCancelProvider
}

func (m *residentCancelModel) Decode(_ context.Context, b speech.AudioBuffer, o asr.DecodeOptions) (asr.SegmentResult, error) {
	if !m.p.started.CompareAndSwap(false, true) {
		return asr.SegmentResult{}, errors.New("unexpected second decode in cancellation fixture")
	}
	close(m.p.entered)
	<-m.p.release
	result, err := m.ASRModel.Decode(context.Background(), b, o)
	m.p.returned <- err
	return result, err
}

type residentCancelVADProvider struct {
	vad.VADProvider
	closed   chan error
	budget   *resource.ResidentBudget
	observed chan int64
}

func (p *residentCancelVADProvider) Load(ctx context.Context, spec speech.ModelSpec) (vad.VADModel, error) {
	m, err := p.VADProvider.Load(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &residentCancelVADModel{VADModel: m, p: p}, nil
}

type residentCancelVADModel struct {
	vad.VADModel
	p *residentCancelVADProvider
}

func (m *residentCancelVADModel) NewSession(ctx context.Context, cfg vad.VADConfig) (vad.VADSession, error) {
	s, err := m.VADModel.NewSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &residentCancelVADSession{VADSession: s, p: m.p}, nil
}

type residentCancelVADSession struct {
	vad.VADSession
	p *residentCancelVADProvider
}

func (s *residentCancelVADSession) Close() error {
	err := s.VADSession.Close()
	s.p.observed <- s.p.budget.Snapshot().Used.WorkspaceBytes
	s.p.closed <- err
	return err
}

func TestNativeResidentBudgetCancelSettlement(t *testing.T) {
	if os.Getenv("VOXKITE_BENCH_RESIDENT_MEMORY") != "1" {
		t.Skip("set VOXKITE_BENCH_RESIDENT_MEMORY=1 for exclusive native measurement")
	}
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		t.Fatal("VOXKITE_MODEL_CACHE is required")
	}
	var asrDir string
	for _, name := range []string{"sensevoice-int8-2024-07-17", sherpa.SenseVoiceModelID} {
		dir := filepath.Join(root, name)
		if _, err := os.Stat(filepath.Join(dir, "model.int8.onnx")); err == nil {
			asrDir = dir
			break
		}
	}
	if asrDir == "" {
		t.Fatal("SenseVoice model missing")
	}
	vadDir := filepath.Join(root, sherpa.SileroVADModelID)
	for _, path := range []string{filepath.Join(asrDir, "tokens.txt"), filepath.Join(asrDir, "test_wavs/en.wav"), filepath.Join(vadDir, "silero_vad.onnx")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("required fixture: %v", err)
		}
	}
	f, err := os.Open(filepath.Join(asrDir, "test_wavs/en.wav"))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := audio.NewWAVReader(f, 0)
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if reader.Info().SampleRate != 16000 {
		_ = f.Close()
		t.Fatal("fixture sample rate")
	}
	var samples []float32
	chunk := make([]float32, 4096)
	for {
		n, e := reader.ReadMono(chunk)
		samples = append(samples, chunk[:n]...)
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			_ = f.Close()
			t.Fatal(e)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	pcm, err := audio.Float32ToPCM16(samples, nil)
	if err != nil || len(pcm) == 0 {
		t.Fatalf("fixture PCM: %v", err)
	}
	p := &residentCancelProvider{ASRProvider: sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"}), entered: make(chan struct{}), release: make(chan struct{}), returned: make(chan error, 1)}
	v := &residentCancelVADProvider{VADProvider: sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"}), closed: make(chan error, 2), observed: make(chan int64, 2)}
	const vadWorkspace = int64(20) << 20
	r := newTestRuntime(t, func(o *Options) {
		o.Config.Resources.MaxSessions = 1
		o.ASR = p
		o.VAD = v
		o.Config.ASR.Provider = "sherpa"
		o.Config.ASR.Model = sherpa.SenseVoiceModelID
		o.Config.VAD.Provider = "sherpa"
		o.VADModelID = sherpa.SileroVADModelID
		o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{sherpa.SenseVoiceModelID: {ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: asrDir}, sherpa.SileroVADModelID: {ID: sherpa.SileroVADModelID, Version: "v4", Path: vadDir}}}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 1 << 30, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: residentMeasureModel}, nil
		}, EstimateASRDecode: func(context.Context, speech.ModelSpec, speech.AudioFormat, int) (int64, error) {
			return residentMeasureDecode, nil
		}, EstimateVADSession: func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error) { return vadWorkspace, nil }}
	})
	v.budget = r.residentBudget
	var once sync.Once
	release := func() { once.Do(func() { close(p.release) }) }
	t.Cleanup(release)
	ctx := context.Background()
	cfg := speech.SessionConfig{Model: sherpa.SenseVoiceModelID, Format: speech.FormatPCM16Mono16k}
	s, err := r.NewSession(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < len(pcm); offset += 8192 {
		end := offset + 8192
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: pcm[offset:end], StartSample: int64(offset / 2)}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-p.entered:
	case <-time.After(15 * time.Second):
		t.Fatal("decode did not enter")
	}
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	events := make(chan []speech.Event, 1)
	go func() {
		var all []speech.Event
		for ev := range s.Events() {
			all = append(all, ev)
		}
		events <- all
	}()
	select {
	case all := <-events:
		terminals := 0
		for _, ev := range all {
			if ev.Type == speech.EventSessionCanceled {
				terminals++
			}
			if ev.Type == speech.EventSessionCompleted {
				t.Fatal("unexpected completion")
			}
			if ev.Type == speech.EventError {
				if payload, ok := ev.Payload.(speech.ErrorPayload); ok && payload.Terminal {
					t.Fatal("unexpected terminal error")
				}
			}
		}
		if terminals != 1 {
			t.Fatalf("canceled terminals=%d", terminals)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("events did not close")
	}
	if err := s.Close(); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("initial close while decode retains audio: %v", err)
	}
	select {
	case err := <-v.closed:
		if err != nil {
			t.Fatalf("underlying VAD close: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("underlying VAD not closed")
	}
	if got := <-v.observed; got != vadWorkspace+residentMeasureDecode {
		t.Fatalf("workspace at underlying VAD close: %d", got)
	}
	a := r.budget.Snapshot()
	resident := r.residentBudget.Snapshot()
	t.Logf("blocked audio=%+v resident=%+v", a, resident)
	if a.UsedBytes <= 0 || a.ActiveLeases <= 0 || resident.Used.WorkspaceBytes != residentMeasureDecode {
		t.Fatalf("resources not retained: audio=%+v resident=%+v", a, resident)
	}
	if _, err := r.NewSession(ctx, cfg); !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("session slot while decoding: %v", err)
	}
	select {
	case <-p.returned:
		t.Fatal("decode returned before release")
	default:
	}
	release()
	select {
	case err := <-p.returned:
		if err != nil {
			t.Fatalf("real decode: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("real decode did not return")
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		r.mu.Lock()
		count := r.sessionCount
		r.mu.Unlock()
		if r.budget.Snapshot().ActiveLeases == 0 && r.residentBudget.Snapshot().Used.WorkspaceBytes == 0 && count == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("settlement timeout: audio=%+v resident=%+v slots=%d", r.budget.Snapshot(), r.residentBudget.Snapshot(), count)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("settled close retry: %v", err)
	}
	next, err := r.NewSession(ctx, cfg)
	if err != nil {
		t.Fatalf("next session: %v", err)
	}
	if err := next.Close(); err != nil {
		t.Fatalf("next close: %v", err)
	}
	for _, id := range []string{sherpa.SenseVoiceModelID, sherpa.SileroVADModelID} {
		if err := r.UnloadModel(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.residentBudget.Snapshot(); got.Active != 0 || got.Used.ModelBytes != 0 || got.Used.WorkspaceBytes != 0 {
		t.Fatalf("unload: %+v", got)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
}
