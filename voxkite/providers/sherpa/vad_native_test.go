//go:build native

package sherpa

// This file covers the native Silero VAD adapter. It is compiled only with the
// "native" build tag. The tests that need the real model skip themselves when
// the model is not in the model cache; a skipped test does not count as native
// acceptance (see Voxkite-design/docs/TESTING.md).

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

const (
	// sileroVADDirName is the directory of the Silero VAD model inside the
	// model cache.
	sileroVADDirName = "silero-vad"
	// sileroVADFixtureDir is the directory of the upstream sample
	// recordings inside the model cache.
	sileroVADFixtureDir = "fixtures"
	// sileroVADFixtureFile is the name of the upstream sample recording.
	sileroVADFixtureFile = "test_silero_vad.wav"
	// sileroVADModelSHA256 is the SHA-256 of the frozen Silero VAD model
	// file (docs/upstream-lock.md §3.2).
	sileroVADModelSHA256 = "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"
	// sileroVADFixtureSHA256 is the SHA-256 of the upstream sample
	// recording (docs/upstream-lock.md §3.2).
	sileroVADFixtureSHA256 = "89f17d9c94c4b31eb320f424628bcbc920abaddbee6e2760fd868bfb1d9a2e47"
)

// sileroVADModelDir returns the directory of the Silero VAD model. It
// returns an empty string when the model is not in the cache.
func sileroVADModelDir() string {
	root := modelCacheRoot()
	if root == "" {
		return ""
	}
	dir := filepath.Join(root, sileroVADDirName)
	if fileExists(filepath.Join(dir, sileroVADModelFileName)) {
		return dir
	}
	return ""
}

// sileroVADFixturePath returns the path of the upstream sample recording. It
// returns an empty string when the recording is not in the cache.
func sileroVADFixturePath() string {
	root := modelCacheRoot()
	if root == "" {
		return ""
	}
	path := filepath.Join(root, sileroVADFixtureDir, sileroVADFixtureFile)
	if fileExists(path) {
		return path
	}
	return ""
}

// loadVADModel loads the Silero VAD model from the model cache. It skips the
// test when the model is not available.
func loadVADModel(t *testing.T) *VADModel {
	t.Helper()
	dir := sileroVADModelDir()
	if dir == "" {
		t.Skipf("the Silero VAD model is not in the model cache (%q); native acceptance needs it", modelCacheRoot())
	}
	m, err := NewVADProvider(VADOptions{}).Load(context.Background(), speech.ModelSpec{
		ID:      SileroVADModelID,
		Version: "v4",
		Path:    dir,
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	loaded, ok := m.(*VADModel)
	if !ok {
		t.Fatalf("Load returned %T, want *VADModel", m)
	}
	t.Cleanup(func() {
		if err := loaded.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return loaded
}

// newVADSession creates a session of the model with the given configuration.
func newVADSession(t *testing.T, m *VADModel, cfg vad.VADConfig) vad.VADSession {
	t.Helper()
	session, err := m.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	t.Cleanup(func() {
		if err := session.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return session
}

// sileroVADFixture reads the upstream sample recording into mono float32
// samples. It skips the test when the recording is not available.
func sileroVADFixture(t *testing.T) []float32 {
	t.Helper()
	path := sileroVADFixturePath()
	if path == "" {
		t.Skipf("the Silero VAD recording is not in the model cache (%q); native acceptance needs it", modelCacheRoot())
	}
	buf := readFixture(t, path)
	if len(buf.Samples) == 0 {
		t.Fatal("the recording has no samples")
	}
	if buf.Format.SampleRate != VADSampleRate {
		t.Fatalf("the recording runs at %d Hz, want %d Hz", buf.Format.SampleRate, VADSampleRate)
	}
	return buf.Samples
}

// drainSegments returns every closed segment of the session. It stops at
// vad.ErrNoSegment and at io.EOF, the end of the segment stream.
func drainSegments(t *testing.T, session vad.VADSession) []speech.VADSegment {
	t.Helper()
	var segments []speech.VADSegment
	for {
		segment, err := session.NextSegment(context.Background())
		if err != nil {
			if errors.Is(err, vad.ErrNoSegment) || errors.Is(err, io.EOF) {
				return segments
			}
			t.Fatalf("NextSegment: %v", err)
		}
		segments = append(segments, segment)
	}
}

// runtimeSessionConfig returns the session configuration of the shipped
// runtime defaults (internal/config). The adapter maps it onto the native
// configuration, so the native behaviour is measured with it.
func runtimeSessionConfig() vad.VADConfig {
	return vad.VADConfig{
		EnterThreshold: 0.5,
		ExitThreshold:  0.35,
		MinSpeech:      250 * time.Millisecond,
		SilenceEnd:     600 * time.Millisecond,
		PreRoll:        400 * time.Millisecond,
		MaxSegment:     30 * time.Second,
	}
}

// g00a3SessionConfig returns the configuration of the G00A-3 probe
// (experiments/native-smoke). With it the adapter must reproduce the measured
// upstream behaviour of evidence/G00A-3.md exactly.
func g00a3SessionConfig() vad.VADConfig {
	return vad.VADConfig{
		EnterThreshold: 0.5,
		MinSpeech:      250 * time.Millisecond,
		SilenceEnd:     500 * time.Millisecond,
		MaxSegment:     10 * time.Second,
	}
}

func TestNativeVADProviderName(t *testing.T) {
	if got := NewVADProvider(VADOptions{}).Name(); got != VADProviderName {
		t.Fatalf("Name() = %q, want %q", got, VADProviderName)
	}
}

func TestNativeVADCapabilitiesMatchTheFrozenContract(t *testing.T) {
	caps := NewVADProvider(VADOptions{}).Capabilities()
	if caps.FrameProbability {
		t.Error("FrameProbability = true, want false")
	}
	if !caps.SpeechDetection {
		t.Error("SpeechDetection = false, want true")
	}
	if !caps.NativeSegmentation {
		t.Error("NativeSegmentation = false, want true")
	}
	if caps.ConfigurableExitThreshold {
		t.Error("ConfigurableExitThreshold = true, want false")
	}
	if VADWindowSamples != 512 {
		t.Errorf("VADWindowSamples = %d, want 512", VADWindowSamples)
	}
	if caps.WindowSamples != VADWindowSamples {
		t.Errorf("WindowSamples = %d, want %d", caps.WindowSamples, VADWindowSamples)
	}
	if VADSampleRate != 16000 {
		t.Errorf("VADSampleRate = %d, want 16000", VADSampleRate)
	}
	if caps.SampleRate != VADSampleRate {
		t.Errorf("SampleRate = %d, want %d", caps.SampleRate, VADSampleRate)
	}
}

func TestNativeVADLoadRejectsAMissingDirectory(t *testing.T) {
	m, err := NewVADProvider(VADOptions{}).Load(context.Background(), speech.ModelSpec{
		ID:   SileroVADModelID,
		Path: filepath.Join(t.TempDir(), "absent"),
	})
	if err == nil {
		t.Fatal("Load returned no error, want MODEL_NOT_FOUND")
	}
	if m != nil {
		t.Fatalf("Load returned a model %v, want nil", m)
	}
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotFound)
	}
}

func TestNativeVADLoadRejectsAMissingModelFile(t *testing.T) {
	dir := t.TempDir()
	_, err := NewVADProvider(VADOptions{}).Load(context.Background(), speech.ModelSpec{
		ID:   SileroVADModelID,
		Path: dir,
	})
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotFound)
	}
}

func TestNativeVADLoadRejectsAnEmptyModelFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, sileroVADModelFileName), nil, 0o600); err != nil {
		t.Fatalf("write the model file: %v", err)
	}
	_, err := NewVADProvider(VADOptions{}).Load(context.Background(), speech.ModelSpec{
		ID:   SileroVADModelID,
		Path: dir,
	})
	if got := speech.CodeOf(err); got != speech.CodeModelNotReady {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotReady)
	}
}

func TestNativeVADLoadRejectsAnUnknownModelID(t *testing.T) {
	_, err := NewVADProvider(VADOptions{}).Load(context.Background(), speech.ModelSpec{
		ID:   "ten-vad",
		Path: t.TempDir(),
	})
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotFound)
	}
}

func TestNativeVADLoadHonoursACancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewVADProvider(VADOptions{}).Load(ctx, speech.ModelSpec{ID: SileroVADModelID})
	if got := speech.CodeOf(err); got != speech.CodeCanceled {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeCanceled)
	}
}

// TestNativeVADConfigMapsTheSessionConfiguration checks the mapping frozen in
// docs/native-contract.md §3.
func TestNativeVADConfigMapsTheSessionConfiguration(t *testing.T) {
	opts := VADOptions{NumThreads: 2, Device: "cpu", MaxSegmentSeconds: 30}
	cfg := vad.VADConfig{
		EnterThreshold: 0.7,
		ExitThreshold:  0.2,
		MinSpeech:      250 * time.Millisecond,
		SilenceEnd:     600 * time.Millisecond,
		MaxSegment:     20 * time.Second,
		WindowSamples:  VADWindowSamples,
	}
	config, err := nativeVADConfig("/models/silero-vad/silero_vad.onnx", cfg, opts)
	if err != nil {
		t.Fatalf("nativeVADConfig: %v", err)
	}
	if config.SileroVad.Model != "/models/silero-vad/silero_vad.onnx" {
		t.Errorf("Model = %q, want the model path", config.SileroVad.Model)
	}
	if config.SileroVad.Threshold != 0.7 {
		t.Errorf("Threshold = %v, want 0.7", config.SileroVad.Threshold)
	}
	if config.SileroVad.MinSpeechDuration != 0.25 {
		t.Errorf("MinSpeechDuration = %v, want 0.25", config.SileroVad.MinSpeechDuration)
	}
	if config.SileroVad.MinSilenceDuration != 0.6 {
		t.Errorf("MinSilenceDuration = %v, want 0.6", config.SileroVad.MinSilenceDuration)
	}
	if config.SileroVad.MaxSpeechDuration != 20 {
		t.Errorf("MaxSpeechDuration = %v, want 20", config.SileroVad.MaxSpeechDuration)
	}
	if config.SileroVad.WindowSize != VADWindowSamples {
		t.Errorf("WindowSize = %d, want %d", config.SileroVad.WindowSize, VADWindowSamples)
	}
	if config.SampleRate != VADSampleRate {
		t.Errorf("SampleRate = %d, want %d", config.SampleRate, VADSampleRate)
	}
	if config.NumThreads != 2 {
		t.Errorf("NumThreads = %d, want 2", config.NumThreads)
	}
	if config.Provider != "cpu" {
		t.Errorf("Provider = %q, want %q", config.Provider, "cpu")
	}
}

// TestNativeVADConfigIgnoresTheExitThreshold checks that the exit threshold
// never reaches the native configuration: the model has a single threshold.
func TestNativeVADConfigIgnoresTheExitThreshold(t *testing.T) {
	opts := VADOptions{NumThreads: 1, Device: "cpu", MaxSegmentSeconds: 30}
	withExit, err := nativeVADConfig("/model.onnx", vad.VADConfig{EnterThreshold: 0.5, ExitThreshold: 0.2}, opts)
	if err != nil {
		t.Fatalf("nativeVADConfig: %v", err)
	}
	withoutExit, err := nativeVADConfig("/model.onnx", vad.VADConfig{EnterThreshold: 0.5}, opts)
	if err != nil {
		t.Fatalf("nativeVADConfig: %v", err)
	}
	if withExit.SileroVad.Threshold != withoutExit.SileroVad.Threshold {
		t.Errorf("the exit threshold changed the native threshold: %v and %v",
			withExit.SileroVad.Threshold, withoutExit.SileroVad.Threshold)
	}
}

// TestNativeVADConfigRejectsAForeignWindow checks that a window the ONNX
// Runtime would abort on is refused before it reaches the native library.
func TestNativeVADConfigRejectsAForeignWindow(t *testing.T) {
	opts := VADOptions{NumThreads: 1, Device: "cpu", MaxSegmentSeconds: 30}
	for _, window := range []int{256, 1024, 2048, 511} {
		_, err := nativeVADConfig("/model.onnx", vad.VADConfig{WindowSamples: window}, opts)
		if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
			t.Fatalf("the window %d gave the error code %q, want %q", window, got, speech.CodeInvalidArgument)
		}
	}
}

// TestNativeVADConfigUsesTheDefaultWindow checks that a session that does not
// set a window uses the capability value.
func TestNativeVADConfigUsesTheDefaultWindow(t *testing.T) {
	opts := VADOptions{NumThreads: 1, Device: "cpu", MaxSegmentSeconds: 30}
	config, err := nativeVADConfig("/model.onnx", vad.VADConfig{}, opts)
	if err != nil {
		t.Fatalf("nativeVADConfig: %v", err)
	}
	if config.SileroVad.WindowSize != VADWindowSamples {
		t.Errorf("WindowSize = %d, want %d", config.SileroVad.WindowSize, VADWindowSamples)
	}
	if config.SileroVad.Threshold != DefaultVADEnterThreshold {
		t.Errorf("Threshold = %v, want %v", config.SileroVad.Threshold, DefaultVADEnterThreshold)
	}
}

// TestNativeVADBufferSize checks the frozen ring buffer size of
// docs/native-contract.md §3: twice the longest segment plus five seconds.
func TestNativeVADBufferSize(t *testing.T) {
	cases := []struct {
		name       string
		maxSegment time.Duration
		want       float32
	}{
		{name: "the default segment", maxSegment: 30 * time.Second, want: 65},
		{name: "a short segment", maxSegment: 10 * time.Second, want: 25},
		{name: "an unset segment", maxSegment: 0, want: 65},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := vadBufferSeconds(tc.maxSegment); got != tc.want {
				t.Fatalf("vadBufferSeconds(%s) = %v, want %v", tc.maxSegment, got, tc.want)
			}
		})
	}
}

// TestNativeVADEffectiveMaxSegment checks the precedence of the session
// configuration, the provider option and the package default.
func TestNativeVADEffectiveMaxSegment(t *testing.T) {
	opts := VADOptions{MaxSegmentSeconds: 20}
	if got := effectiveMaxSegment(vad.VADConfig{MaxSegment: 10 * time.Second}, opts); got != 10*time.Second {
		t.Errorf("effectiveMaxSegment = %s, want 10s", got)
	}
	if got := effectiveMaxSegment(vad.VADConfig{}, opts); got != 20*time.Second {
		t.Errorf("effectiveMaxSegment = %s, want 20s", got)
	}
	if got := effectiveMaxSegment(vad.VADConfig{}, VADOptions{}); got != 30*time.Second {
		t.Errorf("effectiveMaxSegment = %s, want 30s", got)
	}
}

// TestNativeVADModelChecksum verifies that the model in the cache is the frozen
// one. The native acceptance is only valid for this checksum
// (Voxkite-design/docs/TESTING.md, "native 测试必须同时满足 … 固定模型 checksum").
func TestNativeVADModelChecksum(t *testing.T) {
	dir := sileroVADModelDir()
	if dir == "" {
		t.Skipf("the Silero VAD model is not in the model cache (%q); native acceptance needs it", modelCacheRoot())
	}
	modelSum, err := sha256File(filepath.Join(dir, sileroVADModelFileName))
	if err != nil {
		t.Fatalf("hash the model file: %v", err)
	}
	t.Logf("model_sha256=%s", modelSum)
	if modelSum != sileroVADModelSHA256 {
		t.Fatalf("the model checksum is %s, want %s", modelSum, sileroVADModelSHA256)
	}
}

func TestNativeVADFixtureChecksum(t *testing.T) {
	path := sileroVADFixturePath()
	if path == "" {
		t.Skipf("the Silero VAD recording is not in the model cache (%q)", modelCacheRoot())
	}
	sum, err := sha256File(path)
	if err != nil {
		t.Fatalf("hash the recording: %v", err)
	}
	t.Logf("fixture_sha256=%s", sum)
	if sum != sileroVADFixtureSHA256 {
		t.Fatalf("the recording checksum is %s, want %s", sum, sileroVADFixtureSHA256)
	}
}

// TestNativeVADNextSegmentReportsNoSegmentBeforeTheFlush checks that the
// segment stream does not block and does not end before the flush.
func TestNativeVADNextSegmentReportsNoSegmentBeforeTheFlush(t *testing.T) {
	m := loadVADModel(t)
	session := newVADSession(t, m, runtimeSessionConfig())
	_, err := session.NextSegment(context.Background())
	if !errors.Is(err, vad.ErrNoSegment) {
		t.Fatalf("NextSegment error = %v, want %v", err, vad.ErrNoSegment)
	}
	if err := session.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	_, err = session.NextSegment(context.Background())
	if !errors.Is(err, io.EOF) {
		t.Fatalf("NextSegment error after the flush = %v, want %v", err, io.EOF)
	}
}

// TestNativeVADFlushIsIdempotent checks that the flush can be repeated.
func TestNativeVADFlushIsIdempotent(t *testing.T) {
	m := loadVADModel(t)
	session := newVADSession(t, m, runtimeSessionConfig())
	if err := session.Flush(context.Background()); err != nil {
		t.Fatalf("the first Flush: %v", err)
	}
	if err := session.Flush(context.Background()); err != nil {
		t.Fatalf("the second Flush: %v", err)
	}
}

// TestNativeVADFeedAfterTheFlushIsRefused checks that the session does not
// accept audio after the end of the input was announced.
func TestNativeVADFeedAfterTheFlushIsRefused(t *testing.T) {
	m := loadVADModel(t)
	session := newVADSession(t, m, runtimeSessionConfig())
	if err := session.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	err := session.Feed(context.Background(), make([]float32, VADWindowSamples))
	if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
		t.Fatalf("Feed error code = %q, want %q", got, speech.CodeInvalidArgument)
	}
}

// TestNativeVADSessionCloseIsIdempotent checks that a closed session refuses
// every operation.
func TestNativeVADSessionCloseIsIdempotent(t *testing.T) {
	m := loadVADModel(t)
	session := newVADSession(t, m, runtimeSessionConfig())
	if err := session.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := session.Close(); err != nil {
		t.Fatalf("the second Close: %v", err)
	}
	if err := session.Feed(context.Background(), nil); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("Feed error code = %q, want %q", speech.CodeOf(err), speech.CodeModelNotReady)
	}
	if _, err := session.NextSegment(context.Background()); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("NextSegment error code = %q, want %q", speech.CodeOf(err), speech.CodeModelNotReady)
	}
}

// TestNativeVADProcessReportsThePerWindowFlag checks the per-frame speech
// decision of the real model: one frame per window, no probability, and both
// speech and silence in the upstream recording.
//
// The counts are the ones evidence/G00A-3.md measured with the same model and
// the same configuration, so the adapter reproduces the frozen upstream
// behaviour.
func TestNativeVADProcessReportsThePerWindowFlag(t *testing.T) {
	samples := sileroVADFixture(t)
	m := loadVADModel(t)
	session := newVADSession(t, m, g00a3SessionConfig())

	var frames []speech.VADFrame
	for offset := 0; offset < len(samples); offset += VADWindowSamples {
		end := offset + VADWindowSamples
		if end > len(samples) {
			end = len(samples)
		}
		got, err := session.Process(context.Background(), samples[offset:end])
		if err != nil {
			t.Fatalf("Process: %v", err)
		}
		frames = append(frames, got...)
	}

	want := len(samples) / VADWindowSamples
	if len(frames) != want {
		t.Fatalf("Process returned %d frames, want %d", len(frames), want)
	}
	speechFrames := 0
	for i, frame := range frames {
		if frame.NumSamples != VADWindowSamples {
			t.Fatalf("the frame %d holds %d samples, want %d", i, frame.NumSamples, VADWindowSamples)
		}
		if frame.StartSample != int64(i*VADWindowSamples) {
			t.Fatalf("the frame %d starts at %d, want %d", i, frame.StartSample, i*VADWindowSamples)
		}
		if frame.Probability != nil {
			t.Fatalf("the frame %d carries a probability %v, want none: the binding does not expose it", i, *frame.Probability)
		}
		if frame.Speech {
			speechFrames++
		}
	}
	t.Logf("frames=%d speech_frames=%d silence_frames=%d", len(frames), speechFrames, len(frames)-speechFrames)
	if speechFrames == 0 {
		t.Fatal("no frame was reported as speech")
	}
	if speechFrames == len(frames) {
		t.Fatal("every frame was reported as speech, the recording holds silence")
	}
	if speechFrames != 1594 {
		t.Errorf("the speech frames are %d, want 1594", speechFrames)
	}
	if len(frames)-speechFrames != 281 {
		t.Errorf("the silence frames are %d, want 281", len(frames)-speechFrames)
	}
}

// TestNativeVADKeepsTheIncompleteWindow checks that the samples of a window
// that is not complete are kept for the next call.
func TestNativeVADKeepsTheIncompleteWindow(t *testing.T) {
	m := loadVADModel(t)
	session := newVADSession(t, m, runtimeSessionConfig())

	frames, err := session.Process(context.Background(), make([]float32, 1000))
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process returned %d frames, want 1", len(frames))
	}
	if frames[0].StartSample != 0 || frames[0].NumSamples != VADWindowSamples {
		t.Fatalf("the frame is %d..%d, want 0..%d", frames[0].StartSample, frames[0].StartSample+int64(frames[0].NumSamples), VADWindowSamples)
	}
	frames, err = session.Process(context.Background(), make([]float32, 24))
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process returned %d frames, want 1", len(frames))
	}
	if frames[0].StartSample != VADWindowSamples {
		t.Fatalf("the frame starts at %d, want %d", frames[0].StartSample, VADWindowSamples)
	}
}

// TestNativeVADDetectsTheFixture runs the real model over the upstream
// recording and checks the closed segments: they are speech segments, their
// offsets are absolute and the trailing segment only appears after the flush.
//
// With the configuration of the G00A-3 probe the adapter must reproduce the
// measured upstream behaviour of evidence/G00A-3.md: ten closed segments
// before the flush, one after it, and a trailing segment that starts at the
// absolute sample offset 817760.
func TestNativeVADDetectsTheFixture(t *testing.T) {
	samples := sileroVADFixture(t)
	m := loadVADModel(t)
	session := newVADSession(t, m, g00a3SessionConfig())

	if err := session.Feed(context.Background(), samples); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	segments := drainSegments(t, session)
	t.Logf("segments_before_flush=%d", len(segments))
	if len(segments) != 10 {
		t.Errorf("the recording gave %d segments before the flush, want 10", len(segments))
	}
	if len(segments) == 0 {
		t.Fatal("the recording holds no segment")
	}
	for i, segment := range segments {
		if !segment.Speech {
			t.Fatalf("the segment %d is not a speech segment", i)
		}
		if segment.StartSample < 0 {
			t.Fatalf("the segment %d starts at %d", i, segment.StartSample)
		}
		if segment.EndSample <= segment.StartSample {
			t.Fatalf("the segment %d is %d..%d, want a non empty range", i, segment.StartSample, segment.EndSample)
		}
		if segment.EndSample > int64(len(samples)) {
			t.Fatalf("the segment %d ends at %d, past the %d samples of the recording", i, segment.EndSample, len(samples))
		}
		if i > 0 && segment.StartSample < segments[i-1].EndSample {
			t.Fatalf("the segment %d starts at %d, before the end %d of the previous segment",
				i, segment.StartSample, segments[i-1].EndSample)
		}
	}

	if err := session.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	tail := drainSegments(t, session)
	t.Logf("segments_after_flush=%d", len(tail))
	if len(tail) != 1 {
		t.Errorf("the flush gave %d segments, want 1", len(tail))
	}
	if len(tail) == 0 {
		t.Fatal("the flush closed no segment")
	}
	last := tail[len(tail)-1]
	if last.StartSample != 817760 {
		t.Errorf("the trailing segment starts at %d, want 817760", last.StartSample)
	}
	if last.EndSample != int64(len(samples)) {
		t.Errorf("the trailing segment ends at %d, want %d", last.EndSample, len(samples))
	}
	if last.EndSample-last.StartSample != 142240 {
		t.Errorf("the trailing segment holds %d samples, want 142240", last.EndSample-last.StartSample)
	}
	if last.StartSample%VADWindowSamples == 0 {
		t.Errorf("the trailing segment starts at a window boundary (%d), want an absolute sample offset",
			last.StartSample)
	}
	if _, err := session.NextSegment(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("NextSegment error = %v, want %v", err, io.EOF)
	}
}

// TestNativeVADDetectsTheFixtureWithTheRuntimeConfig runs the real model with
// the session configuration of the shipped runtime defaults. The segmentation
// differs from the one of the G00A-3 probe, because the durations differ, but
// the absolute offsets of the segments stay the same.
func TestNativeVADDetectsTheFixtureWithTheRuntimeConfig(t *testing.T) {
	samples := sileroVADFixture(t)
	m := loadVADModel(t)
	session := newVADSession(t, m, runtimeSessionConfig())

	if err := session.Feed(context.Background(), samples); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	segments := drainSegments(t, session)
	t.Logf("segments_before_flush=%d", len(segments))
	if len(segments) == 0 {
		t.Fatal("the recording holds no segment")
	}
	for i, segment := range segments {
		if !segment.Speech {
			t.Fatalf("the segment %d is not a speech segment", i)
		}
		if segment.EndSample <= segment.StartSample {
			t.Fatalf("the segment %d is %d..%d, want a non empty range", i, segment.StartSample, segment.EndSample)
		}
	}
	if err := session.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	tail := drainSegments(t, session)
	if len(tail) == 0 {
		t.Fatal("the flush closed no segment")
	}
	last := tail[len(tail)-1]
	if last.StartSample != 817760 {
		t.Errorf("the trailing segment starts at %d, want 817760", last.StartSample)
	}
	if last.EndSample != int64(len(samples)) {
		t.Errorf("the trailing segment ends at %d, want %d", last.EndSample, len(samples))
	}
}

// TestNativeVADKeepsTheOffsetsAcrossTheChunks checks that the samples of an
// incomplete window do not shift the offsets of the segments: the same
// recording fed in one chunk and in odd chunks gives the same segments.
func TestNativeVADKeepsTheOffsetsAcrossTheChunks(t *testing.T) {
	samples := sileroVADFixture(t)
	m := loadVADModel(t)

	whole := newVADSession(t, m, runtimeSessionConfig())
	if err := whole.Feed(context.Background(), samples); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	wholeSegments := drainSegments(t, whole)
	if err := whole.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	wholeSegments = append(wholeSegments, drainSegments(t, whole)...)

	chunked := newVADSession(t, m, runtimeSessionConfig())
	const chunk = 1000
	for offset := 0; offset < len(samples); offset += chunk {
		end := offset + chunk
		if end > len(samples) {
			end = len(samples)
		}
		if err := chunked.Feed(context.Background(), samples[offset:end]); err != nil {
			t.Fatalf("Feed: %v", err)
		}
	}
	chunkedSegments := drainSegments(t, chunked)
	if err := chunked.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	chunkedSegments = append(chunkedSegments, drainSegments(t, chunked)...)

	if len(chunkedSegments) != len(wholeSegments) {
		t.Fatalf("the chunked feed gave %d segments, want %d", len(chunkedSegments), len(wholeSegments))
	}
	for i := range wholeSegments {
		if chunkedSegments[i] != wholeSegments[i] {
			t.Fatalf("the segment %d is %d..%d, want %d..%d",
				i, chunkedSegments[i].StartSample, chunkedSegments[i].EndSample,
				wholeSegments[i].StartSample, wholeSegments[i].EndSample)
		}
	}
}

// TestNativeVADResetRestartsTheOffsets checks that a reset clears the
// detection state and the sample counter.
func TestNativeVADResetRestartsTheOffsets(t *testing.T) {
	samples := sileroVADFixture(t)
	m := loadVADModel(t)
	session := newVADSession(t, m, runtimeSessionConfig())

	if err := session.Feed(context.Background(), samples); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	first := drainSegments(t, session)
	if len(first) == 0 {
		t.Fatal("the recording holds no segment")
	}
	if err := session.Reset(); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	if err := session.Feed(context.Background(), samples); err != nil {
		t.Fatalf("Feed after the reset: %v", err)
	}
	second := drainSegments(t, session)
	if len(second) != len(first) {
		t.Fatalf("the reset gave %d segments, want %d", len(second), len(first))
	}
	for i := range first {
		if second[i] != first[i] {
			t.Fatalf("the segment %d after the reset is %d..%d, want %d..%d",
				i, second[i].StartSample, second[i].EndSample, first[i].StartSample, first[i].EndSample)
		}
	}
}

// TestNativeVADProcessConsumesManyWindowsInOneCall checks that a single call
// that holds the whole recording reports one frame per window, with the
// offsets of the windows, and that the samples of an incomplete window are
// kept for the next call.
//
// It guards the way the tail of the session is consumed: the samples that are
// left must be moved once per call, and not once per window.
func TestNativeVADProcessConsumesManyWindowsInOneCall(t *testing.T) {
	samples := sileroVADFixture(t)
	m := loadVADModel(t)
	session := newVADSession(t, m, g00a3SessionConfig())

	frames, err := session.Process(context.Background(), samples)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}

	want := len(samples) / VADWindowSamples
	if len(frames) != want {
		t.Fatalf("Process returned %d frames, want %d", len(frames), want)
	}
	for i, frame := range frames {
		if frame.NumSamples != VADWindowSamples {
			t.Fatalf("the frame %d holds %d samples, want %d", i, frame.NumSamples, VADWindowSamples)
		}
		if frame.StartSample != int64(i*VADWindowSamples) {
			t.Fatalf("the frame %d starts at %d, want %d", i, frame.StartSample, i*VADWindowSamples)
		}
	}

	// The recording is a whole number of windows: the next window needs
	// VADWindowSamples more samples.
	partial := make([]float32, VADWindowSamples-1)
	got, err := session.Process(context.Background(), partial)
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("an incomplete window returned %d frames, want 0", len(got))
	}
	got, err = session.Process(context.Background(), []float32{0})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("the completed window returned %d frames, want 1", len(got))
	}
	if got[0].StartSample != int64(want*VADWindowSamples) {
		t.Fatalf("the completed window starts at %d, want %d", got[0].StartSample, want*VADWindowSamples)
	}
}

// TestNativeVADProcessAfterTheFlushIsRefused checks that the session does not
// accept audio after the flush on the custom path either.
func TestNativeVADProcessAfterTheFlushIsRefused(t *testing.T) {
	m := loadVADModel(t)
	session := newVADSession(t, m, runtimeSessionConfig())
	if err := session.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	frames, err := session.Process(context.Background(), make([]float32, VADWindowSamples))

	if err == nil {
		t.Fatalf("Process after the flush returned %d frames, want an error", len(frames))
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("Process after the flush error = %v, want the code %q", err, speech.CodeInvalidArgument)
	}
	if len(frames) != 0 {
		t.Fatalf("Process after the flush returned %d frames, want none", len(frames))
	}
}
