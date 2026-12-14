//go:build native

package sherpa

// This file covers the native SenseVoice adapter. It is compiled only with the
// "native" build tag. The tests that need the real model skip themselves when
// the model is not in the model cache; a skipped test does not count as native
// acceptance (see Voxkite-design/docs/TESTING.md).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// envModelCache names the environment variable that holds the model cache
	// root. It is never a path inside the repository.
	envModelCache = "VOXKITE_MODEL_CACHE"
	// defaultModelCache is the cache root used when the variable is not set.
	defaultModelCache = "Library/Caches/voxkite/models"
	// senseVoiceDirName is the directory of the SenseVoice INT8 model inside
	// the model cache.
	senseVoiceDirName = "sensevoice-int8-2024-07-17"
	// senseVoiceFixtureDir is the directory of the upstream sample recordings
	// inside the model directory.
	senseVoiceFixtureDir = "test_wavs"
	// senseVoiceModelSHA256 is the SHA-256 of the frozen SenseVoice INT8
	// model file (docs/upstream-lock.md §3.1).
	senseVoiceModelSHA256 = "c71f0ce00bec95b07744e116345e33d8cbbe08cef896382cf907bf4b51a2cd51"
	// senseVoiceTokensSHA256 is the SHA-256 of the frozen SenseVoice tokens
	// file (docs/upstream-lock.md §3.1).
	senseVoiceTokensSHA256 = "f449eb28dc567533d7fa59be34e2abca8784f771850c78a47fb731a31429a1dc"
)

// sha256File returns the SHA-256 of a file.
func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// modelCacheRoot returns the root of the model cache.
func modelCacheRoot() string {
	if root := os.Getenv(envModelCache); root != "" {
		return root
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, defaultModelCache)
}

// senseVoiceModelDir returns the directory of the SenseVoice model. It
// returns an empty string when the model is not in the cache.
func senseVoiceModelDir() string {
	root := modelCacheRoot()
	if root == "" {
		return ""
	}
	for _, name := range []string{senseVoiceDirName, SenseVoiceModelID} {
		dir := filepath.Join(root, name)
		if fileExists(filepath.Join(dir, senseVoiceModelFileName)) && fileExists(filepath.Join(dir, senseVoiceTokensFileName)) {
			return dir
		}
	}
	return ""
}

// fileExists reports whether path is an existing file.
func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// loadModel loads the SenseVoice model from the model cache. It skips the
// test when the model is not available.
func loadModel(t *testing.T, opts Options) *model {
	t.Helper()
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q); native acceptance needs it", modelCacheRoot())
	}
	m, err := NewProvider(opts).Load(context.Background(), speech.ModelSpec{
		ID:      SenseVoiceModelID,
		Version: "2024-07-17",
		Path:    dir,
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	loaded, ok := m.(*model)
	if !ok {
		t.Fatalf("Load returned %T, want *model", m)
	}
	t.Cleanup(func() {
		if err := loaded.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return loaded
}

// readFixture reads a WAV recording into a mono float32 buffer.
func readFixture(t *testing.T, path string) speech.AudioBuffer {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", filepath.Base(path), err)
	}
	defer f.Close()
	reader, err := audio.NewWAVReader(f, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", filepath.Base(path), err)
	}
	info := reader.Info()
	samples := make([]float32, 0, 64*1024)
	chunk := make([]float32, 4096)
	for {
		n, err := reader.ReadMono(chunk)
		samples = append(samples, chunk[:n]...)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("read %s: %v", filepath.Base(path), err)
		}
	}
	return speech.AudioBuffer{
		Format: speech.AudioFormat{
			Encoding:   speech.EncodingFloat32,
			SampleRate: info.SampleRate,
			Channels:   1,
		},
		Samples: samples,
	}
}

// recordingObserver records the copy factor notifications.
type recordingObserver struct {
	before int
	after  int
	events []CopyFactorEvent
}

func (o *recordingObserver) BeforeDecode() any {
	o.before++
	return o.before
}

func (o *recordingObserver) AfterDecode(state any, event CopyFactorEvent) {
	o.after++
	o.events = append(o.events, event)
}

// cancelingObserver cancels the context right before the native call.
type cancelingObserver struct {
	cancel context.CancelFunc
}

func (o *cancelingObserver) BeforeDecode() any {
	o.cancel()
	return nil
}

func (o *cancelingObserver) AfterDecode(state any, event CopyFactorEvent) {}

func TestNativeProviderName(t *testing.T) {
	if got := NewProvider(Options{}).Name(); got != ProviderName {
		t.Fatalf("Name() = %q, want %q", got, ProviderName)
	}
}

// TestNativeModelChecksum verifies that the model in the cache is the frozen
// one. The native acceptance is only valid for this checksum
// (Voxkite-design/docs/TESTING.md, "native 测试必须同时满足 … 固定模型 checksum").
func TestNativeModelChecksum(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q); native acceptance needs it", modelCacheRoot())
	}
	modelSum, err := sha256File(filepath.Join(dir, senseVoiceModelFileName))
	if err != nil {
		t.Fatalf("hash the model file: %v", err)
	}
	tokensSum, err := sha256File(filepath.Join(dir, senseVoiceTokensFileName))
	if err != nil {
		t.Fatalf("hash the tokens file: %v", err)
	}
	t.Logf("model_sha256=%s tokens_sha256=%s", modelSum, tokensSum)
	if modelSum != senseVoiceModelSHA256 {
		t.Fatalf("the model checksum is %s, want %s", modelSum, senseVoiceModelSHA256)
	}
	if tokensSum != senseVoiceTokensSHA256 {
		t.Fatalf("the tokens checksum is %s, want %s", tokensSum, senseVoiceTokensSHA256)
	}
}

func TestNativeCapabilitiesMatchTheFrozenContract(t *testing.T) {
	caps := NewProvider(Options{}).Capabilities()
	if caps.ID != SenseVoiceModelID {
		t.Errorf("ID = %q, want %q", caps.ID, SenseVoiceModelID)
	}
	if caps.Task != "asr" {
		t.Errorf("Task = %q, want %q", caps.Task, "asr")
	}
	if caps.Streaming != speech.StreamingOffline {
		t.Errorf("Streaming = %q, want %q", caps.Streaming, speech.StreamingOffline)
	}
	if !caps.ITN {
		t.Error("ITN = false, want true")
	}
	if caps.ContextPrompt {
		t.Error("ContextPrompt = true, want false")
	}
	if caps.Timestamps != speech.TimestampsNone {
		t.Errorf("Timestamps = %q, want %q", caps.Timestamps, speech.TimestampsNone)
	}
	if caps.Translation {
		t.Error("Translation = true, want false")
	}
	if len(caps.SampleRates) != 1 || caps.SampleRates[0] != ModelSampleRate {
		t.Errorf("SampleRates = %v, want [%d]", caps.SampleRates, ModelSampleRate)
	}
	if len(caps.Devices) != 1 || caps.Devices[0] != "cpu" {
		t.Errorf("Devices = %v, want [cpu]", caps.Devices)
	}
	if len(caps.Languages) != len(SenseVoiceLanguages) {
		t.Fatalf("Languages = %v, want %v", caps.Languages, SenseVoiceLanguages)
	}
	for i, want := range SenseVoiceLanguages {
		if caps.Languages[i] != want {
			t.Fatalf("Languages = %v, want %v", caps.Languages, SenseVoiceLanguages)
		}
	}
}

func TestNativeLoadRejectsAMissingModelDirectory(t *testing.T) {
	m, err := NewProvider(Options{}).Load(context.Background(), speech.ModelSpec{
		ID:   SenseVoiceModelID,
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

func TestNativeLoadRejectsAMissingModelFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, senseVoiceTokensFileName), []byte("tokens"), 0o600); err != nil {
		t.Fatalf("write the tokens file: %v", err)
	}
	_, err := NewProvider(Options{}).Load(context.Background(), speech.ModelSpec{
		ID:   SenseVoiceModelID,
		Path: dir,
	})
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotFound)
	}
}

func TestNativeLoadRejectsAMissingTokensFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, senseVoiceModelFileName), []byte("not an onnx model"), 0o600); err != nil {
		t.Fatalf("write the model file: %v", err)
	}
	_, err := NewProvider(Options{}).Load(context.Background(), speech.ModelSpec{
		ID:   SenseVoiceModelID,
		Path: dir,
	})
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotFound)
	}
}

func TestNativeLoadRejectsAnEmptyModelFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, senseVoiceModelFileName), nil, 0o600); err != nil {
		t.Fatalf("write the model file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, senseVoiceTokensFileName), []byte("tokens"), 0o600); err != nil {
		t.Fatalf("write the tokens file: %v", err)
	}
	_, err := NewProvider(Options{}).Load(context.Background(), speech.ModelSpec{
		ID:   SenseVoiceModelID,
		Path: dir,
	})
	if got := speech.CodeOf(err); got != speech.CodeModelNotReady {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotReady)
	}
}

func TestNativeLoadRejectsACorruptModel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, senseVoiceModelFileName), []byte("this is not an onnx model"), 0o600); err != nil {
		t.Fatalf("write the model file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, senseVoiceTokensFileName), []byte("<blk> 0\n"), 0o600); err != nil {
		t.Fatalf("write the tokens file: %v", err)
	}
	_, err := NewProvider(Options{}).Load(context.Background(), speech.ModelSpec{
		ID:   SenseVoiceModelID,
		Path: dir,
	})
	if got := speech.CodeOf(err); got != speech.CodeModelNotReady {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotReady)
	}
}

func TestNativeLoadRejectsAnUnknownModelID(t *testing.T) {
	_, err := NewProvider(Options{}).Load(context.Background(), speech.ModelSpec{
		ID:   "paraformer-zh",
		Path: t.TempDir(),
	})
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeModelNotFound)
	}
}

func TestNativeLoadRejectsAnUnsupportedDevice(t *testing.T) {
	_, err := NewProvider(Options{Device: "cuda"}).Load(context.Background(), speech.ModelSpec{
		ID:   SenseVoiceModelID,
		Path: t.TempDir(),
	})
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeUnsupported)
	}
}

func TestNativeLoadRejectsAnUnsupportedLanguage(t *testing.T) {
	_, err := NewProvider(Options{Language: "de"}).Load(context.Background(), speech.ModelSpec{
		ID:   SenseVoiceModelID,
		Path: t.TempDir(),
	})
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Load error code = %q, want %q", got, speech.CodeUnsupported)
	}
}

func TestNativeLoadAcceptsTheSpecOptions(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q)", modelCacheRoot())
	}
	m, err := NewProvider(Options{Language: "en"}).Load(context.Background(), speech.ModelSpec{
		ID:      SenseVoiceModelID,
		Path:    dir,
		Options: map[string]string{"threads": "2", "language": "zh", "itn": "true", "device": "cpu"},
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	defer m.Close()
	loaded := m.(*model)
	if loaded.threads != 2 {
		t.Errorf("threads = %d, want 2", loaded.threads)
	}
	if loaded.language != "zh" {
		t.Errorf("language = %q, want %q", loaded.language, "zh")
	}
	if !loaded.itn {
		t.Error("itn = false, want true")
	}
}

func TestNativeDecodeFixtureEnglish(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q)", modelCacheRoot())
	}
	m := loadModel(t, Options{ITN: true})
	buf := readFixture(t, filepath.Join(dir, senseVoiceFixtureDir, "en.wav"))
	if len(buf.Samples) == 0 {
		t.Fatal("the fixture has no samples")
	}
	result, err := m.Decode(context.Background(), buf, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	t.Logf("text=%q language=%q samples=%d", result.Text, result.Language, len(buf.Samples))
	if !strings.Contains(result.Text, "chieftain") {
		t.Fatalf("Text = %q, want it to contain %q", result.Text, "chieftain")
	}
	if result.Language != "en" {
		t.Errorf("Language = %q, want %q", result.Language, "en")
	}
	if result.StartSample != buf.StartSample {
		t.Errorf("StartSample = %d, want %d", result.StartSample, buf.StartSample)
	}
	if result.EndSample != buf.StartSample+int64(len(buf.Samples)) {
		t.Errorf("EndSample = %d, want %d", result.EndSample, buf.StartSample+int64(len(buf.Samples)))
	}
}

func TestNativeDecodeFixtureChinese(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q)", modelCacheRoot())
	}
	m := loadModel(t, Options{})
	buf := readFixture(t, filepath.Join(dir, senseVoiceFixtureDir, "zh.wav"))
	result, err := m.Decode(context.Background(), buf, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	t.Logf("text=%q language=%q samples=%d", result.Text, result.Language, len(buf.Samples))
	if !strings.Contains(result.Text, "开饭") {
		t.Fatalf("Text = %q, want it to contain %q", result.Text, "开饭")
	}
	if result.Language != "zh" {
		t.Errorf("Language = %q, want %q", result.Language, "zh")
	}
}

func TestNativeDecodeEmptyBuffer(t *testing.T) {
	m := loadModel(t, Options{})
	result, err := m.Decode(context.Background(), speech.AudioBuffer{
		Format:      speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: ModelSampleRate, Channels: 1},
		Samples:     nil,
		StartSample: 42,
	}, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if result.Text != "" {
		t.Errorf("Text = %q, want an empty text", result.Text)
	}
	if result.StartSample != 42 || result.EndSample != 42 {
		t.Errorf("sample range = [%d, %d), want [42, 42)", result.StartSample, result.EndSample)
	}
}

func TestNativeDecodeRejectsALongSegment(t *testing.T) {
	m := loadModel(t, Options{MaxSegmentSeconds: 1})
	buf := speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: ModelSampleRate, Channels: 1},
		Samples: make([]float32, 2*ModelSampleRate),
	}
	_, err := m.Decode(context.Background(), buf, asr.DecodeOptions{})
	if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
		t.Fatalf("Decode error code = %q, want %q", got, speech.CodeInvalidArgument)
	}
}

func TestNativeDecodeRejectsAContextPrompt(t *testing.T) {
	m := loadModel(t, Options{})
	_, err := m.Decode(context.Background(), speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: ModelSampleRate, Channels: 1},
		Samples: make([]float32, 160),
	}, asr.DecodeOptions{ContextPrompt: "Voxkite"})
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Decode error code = %q, want %q", got, speech.CodeUnsupported)
	}
}

func TestNativeDecodeRejectsAnUnknownLanguage(t *testing.T) {
	m := loadModel(t, Options{})
	_, err := m.Decode(context.Background(), speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: ModelSampleRate, Channels: 1},
		Samples: make([]float32, 160),
	}, asr.DecodeOptions{Language: "de"})
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Decode error code = %q, want %q", got, speech.CodeUnsupported)
	}
}

func TestNativeDecodeHonoursACancelledContext(t *testing.T) {
	m := loadModel(t, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := m.Decode(ctx, speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: ModelSampleRate, Channels: 1},
		Samples: make([]float32, 160),
	}, asr.DecodeOptions{})
	if got := speech.CodeOf(err); got != speech.CodeCanceled {
		t.Fatalf("Decode error code = %q, want %q", got, speech.CodeCanceled)
	}
}

func TestNativeDecodeDropsTheResultOfACanceledCall(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q); native acceptance needs it", modelCacheRoot())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := loadModel(t, Options{CopyFactorObserver: &cancelingObserver{cancel: cancel}})
	buf := readFixture(t, filepath.Join(dir, senseVoiceFixtureDir, "en.wav"))
	_, err := m.Decode(ctx, buf, asr.DecodeOptions{})
	if got := speech.CodeOf(err); got != speech.CodeCanceled {
		t.Fatalf("Decode error code = %q, want %q", got, speech.CodeCanceled)
	}
}

func TestNativeNewStreamIsUnsupported(t *testing.T) {
	m := loadModel(t, Options{})
	stream, err := m.NewStream(context.Background(), asr.DecodeOptions{})
	if err == nil {
		t.Fatal("NewStream returned no error, want an UNSUPPORTED error")
	}
	if stream != nil {
		t.Fatalf("NewStream returned a stream %v, want nil", stream)
	}
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("NewStream error code = %q, want %q", got, speech.CodeUnsupported)
	}
}

func TestNativeCloseIsIdempotentAndStopsTheDecode(t *testing.T) {
	m := loadModel(t, Options{})
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("the second Close: %v", err)
	}
	_, err := m.Decode(context.Background(), speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: ModelSampleRate, Channels: 1},
		Samples: make([]float32, 160),
	}, asr.DecodeOptions{})
	if got := speech.CodeOf(err); got != speech.CodeModelNotReady {
		t.Fatalf("Decode error code = %q, want %q", got, speech.CodeModelNotReady)
	}
}

func TestNativeRepeatedDecodeIsStable(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q)", modelCacheRoot())
	}
	m := loadModel(t, Options{})
	buf := readFixture(t, filepath.Join(dir, senseVoiceFixtureDir, "en.wav"))
	first, err := m.Decode(context.Background(), buf, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("the first Decode: %v", err)
	}
	for i := 0; i < 2; i++ {
		again, err := m.Decode(context.Background(), buf, asr.DecodeOptions{})
		if err != nil {
			t.Fatalf("Decode %d: %v", i+2, err)
		}
		if again.Text != first.Text {
			t.Fatalf("Decode %d returned %q, want %q", i+2, again.Text, first.Text)
		}
		if again.Language != first.Language {
			t.Fatalf("Decode %d returned the language %q, want %q", i+2, again.Language, first.Language)
		}
	}
}

func TestNativeThreadCountsProduceTheSameText(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q)", modelCacheRoot())
	}
	buf := readFixture(t, filepath.Join(dir, senseVoiceFixtureDir, "en.wav"))
	var texts []string
	for _, threads := range []int{1, 2} {
		m := loadModel(t, Options{NumThreads: threads})
		result, err := m.Decode(context.Background(), buf, asr.DecodeOptions{})
		if err != nil {
			t.Fatalf("Decode with %d threads: %v", threads, err)
		}
		texts = append(texts, result.Text)
	}
	if texts[0] != texts[1] {
		t.Fatalf("the text differs between 1 and 2 threads: %q and %q", texts[0], texts[1])
	}
}

func TestNativeWarmupRunsDuringTheLoad(t *testing.T) {
	warm := loadModel(t, Options{Warmup: true})
	if warm.warmups != 1 {
		t.Fatalf("warmups = %d, want 1", warm.warmups)
	}
	cold := loadModel(t, Options{})
	if cold.warmups != 0 {
		t.Fatalf("warmups = %d, want 0", cold.warmups)
	}
}

func TestNativeCopyFactorObserverSeesTheDecode(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q)", modelCacheRoot())
	}
	observer := &recordingObserver{}
	m := loadModel(t, Options{CopyFactorObserver: observer})
	buf := readFixture(t, filepath.Join(dir, senseVoiceFixtureDir, "en.wav"))
	if _, err := m.Decode(context.Background(), buf, asr.DecodeOptions{}); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if observer.before != 1 || observer.after != 1 {
		t.Fatalf("the observer was called %d/%d times, want 1/1", observer.before, observer.after)
	}
	if len(observer.events) != 1 {
		t.Fatalf("the observer got %d events, want 1", len(observer.events))
	}
	event := observer.events[0]
	if event.InputSamples != len(buf.Samples) {
		t.Errorf("InputSamples = %d, want %d", event.InputSamples, len(buf.Samples))
	}
	if event.SampleBytes != 4 {
		t.Errorf("SampleBytes = %d, want 4", event.SampleBytes)
	}
	if want := int64(len(buf.Samples)) * 4; event.InputBytes != want {
		t.Errorf("InputBytes = %d, want %d", event.InputBytes, want)
	}
	if event.RetainedBytes != 0 {
		t.Errorf("RetainedBytes = %d, want 0", event.RetainedBytes)
	}
}

func TestNativePrepareSamplesResamplesToTheModelRate(t *testing.T) {
	m := &model{provider: NewProvider(Options{})}
	buf := speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 48000, Channels: 1},
		Samples: make([]float32, 48000),
	}
	samples, err := m.prepareSamples(buf)
	if err != nil {
		t.Fatalf("prepareSamples: %v", err)
	}
	if len(samples) != ModelSampleRate {
		t.Fatalf("prepareSamples returned %d samples, want %d", len(samples), ModelSampleRate)
	}
}

func TestNativePrepareSamplesRejectsALongSegment(t *testing.T) {
	m := &model{provider: NewProvider(Options{MaxSegmentSeconds: 1})}
	buf := speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: ModelSampleRate, Channels: 1},
		Samples: make([]float32, 2*ModelSampleRate),
	}
	_, err := m.prepareSamples(buf)
	if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
		t.Fatalf("prepareSamples error code = %q, want %q", got, speech.CodeInvalidArgument)
	}
}

func TestNativePrepareSamplesMixesStereoDownToMono(t *testing.T) {
	m := &model{provider: NewProvider(Options{})}
	buf := speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: ModelSampleRate, Channels: 2},
		Samples: []float32{1, -1, 0.5, 0.5},
	}
	samples, err := m.prepareSamples(buf)
	if err != nil {
		t.Fatalf("prepareSamples: %v", err)
	}
	if len(samples) != 2 {
		t.Fatalf("prepareSamples returned %d samples, want 2", len(samples))
	}
	if samples[0] != 0 || samples[1] != 0.5 {
		t.Fatalf("prepareSamples returned %v, want [0 0.5]", samples)
	}
}

func TestNativeDecodeDoesNotModifyTheBuffer(t *testing.T) {
	dir := senseVoiceModelDir()
	if dir == "" {
		t.Skipf("the SenseVoice model is not in the model cache (%q)", modelCacheRoot())
	}
	m := loadModel(t, Options{})
	buf := readFixture(t, filepath.Join(dir, senseVoiceFixtureDir, "en.wav"))
	original := append([]float32(nil), buf.Samples...)
	if _, err := m.Decode(context.Background(), buf, asr.DecodeOptions{}); err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if len(buf.Samples) != len(original) {
		t.Fatalf("the buffer length changed from %d to %d", len(original), len(buf.Samples))
	}
	for i := range original {
		if buf.Samples[i] != original[i] {
			t.Fatalf("the buffer was modified at the sample %d", i)
		}
	}
}

func TestNativeStripTags(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain text", in: "hello world", want: "hello world"},
		{name: "leading tags", in: "<|zh|><|NEUTRAL|><|Speech|>你好", want: "你好"},
		{name: "trailing tag", in: "hello<|zh|>", want: "hello"},
		{name: "tag inside", in: "a<|x|>b", want: "ab"},
		{name: "unterminated tag", in: "hello<|zh", want: "hello"},
		{name: "empty", in: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripTags(tc.in); got != tc.want {
				t.Fatalf("stripTags(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestNativeNormalizeLanguage(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{in: "<|zh|>", want: "zh"},
		{in: "<|en|>", want: "en"},
		{in: "zh", want: "zh"},
		{in: "  <|yue|> ", want: "yue"},
		{in: "", want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			if got := normalizeLanguage(tc.in); got != tc.want {
				t.Fatalf("normalizeLanguage(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSenseVoiceDecodeHonorsLoadedLanguage(t *testing.T) {
	for _, tc := range []struct {
		loaded, compatible, incompatible, fixture, text string
	}{
		{"zh", "zh", "en", "zh", "开饭"},
		{"en", "en", "zh", "en", "chieftain"},
		{"auto", "auto", "en", "en", "chieftain"},
		{"zh", "zh", "auto", "zh", "开饭"},
	} {
		t.Run(tc.loaded+"/"+tc.incompatible, func(t *testing.T) {
			m := loadModel(t, Options{Language: tc.loaded})
			if m.language != tc.loaded {
				t.Fatalf("native language %q, want %q", m.language, tc.loaded)
			}
			buf := readFixture(t, filepath.Join(senseVoiceModelDir(), senseVoiceFixtureDir, tc.fixture+".wav"))
			if _, err := m.Decode(context.Background(), buf, asr.DecodeOptions{Language: tc.incompatible}); !errors.Is(err, speech.ErrUnsupported) {
				t.Errorf("native language %q, incompatible Decode(%q) = %v, want UNSUPPORTED", m.language, tc.incompatible, err)
			}
			for _, language := range []string{"", tc.compatible} {
				result, err := m.Decode(context.Background(), buf, asr.DecodeOptions{Language: language})
				if err != nil || !strings.Contains(result.Text, tc.text) {
					t.Fatalf("Decode(%q) = %+v, %v, want %q", language, result, err, tc.text)
				}
				t.Logf("native language=%s hint=%q samples=%d text=%q reported language=%q", m.language, language, len(buf.Samples), result.Text, result.Language)
			}
		})
	}
}
