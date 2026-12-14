package ttssmoke

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Probe sentences used by the tests.
const (
	englishSentence = "The Voxkite speech pipeline listens to the microphone."
	chineseSentence = "小米的核心价值观是什么？答案是真诚热爱！"
)

// multiSentenceText is used by the cancellation test. The Kokoro generation
// reports its progress once per sentence, so a generation can only be stopped
// between two sentences.
const multiSentenceText = "This model supports both Chinese and English. 小米的核心价值观是什么？答案是真诚热爱！有困难，请拨打110 或者18601200909。I am learning 机器学习. 我在研究 machine learning。What do you think 中英文说的如何呢?今天是 2025年6月18号."

// TestResolvePaths checks the model cache layout without touching the disk.
func TestResolvePaths(t *testing.T) {
	paths := ResolvePaths("/tmp/cache")

	cases := []struct {
		name string
		got  string
		want string
	}{
		{"cache root", paths.CacheRoot, "/tmp/cache"},
		{"kokoro dir", paths.KokoroDir, filepath.Join("/tmp/cache", KokoroDirName)},
		{"model", paths.Model, filepath.Join("/tmp/cache", KokoroDirName, KokoroModelFile)},
		{"voices", paths.Voices, filepath.Join("/tmp/cache", KokoroDirName, KokoroVoicesFile)},
		{"tokens", paths.Tokens, filepath.Join("/tmp/cache", KokoroDirName, KokoroTokensFile)},
		{"license", paths.License, filepath.Join("/tmp/cache", KokoroDirName, KokoroLicenseFile)},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}

	wantLexicon := filepath.Join("/tmp/cache", KokoroDirName, KokoroLexiconUSENFile) + "," +
		filepath.Join("/tmp/cache", KokoroDirName, KokoroLexiconZHFile)
	if paths.Lexicon() != wantLexicon {
		t.Errorf("Lexicon() = %q, want %q", paths.Lexicon(), wantLexicon)
	}
}

// TestCacheRootFromEnv checks that an unset cache root is an error rather
// than a silently guessed path.
func TestCacheRootFromEnv(t *testing.T) {
	t.Setenv(EnvModelCache, "")
	if _, err := CacheRootFromEnv(); err == nil {
		t.Fatalf("CacheRootFromEnv() error = nil, want an error when %s is unset", EnvModelCache)
	}

	t.Setenv(EnvModelCache, "/tmp/cache")
	root, err := CacheRootFromEnv()
	if err != nil {
		t.Fatalf("CacheRootFromEnv() error = %v", err)
	}
	if root != "/tmp/cache" {
		t.Errorf("CacheRootFromEnv() = %q, want %q", root, "/tmp/cache")
	}
}

// TestVoiceNames checks the published voice list against the model.
func TestVoiceNames(t *testing.T) {
	if len(VoiceNames) != 103 {
		t.Fatalf("len(VoiceNames) = %d, want 103", len(VoiceNames))
	}
	if VoiceNames[0] != "af_maple" || VoiceNames[2] != "bf_vale" {
		t.Errorf("VoiceNames[0] = %q and VoiceNames[2] = %q, want af_maple and bf_vale", VoiceNames[0], VoiceNames[2])
	}
	if VoiceLanguage("af_maple") != "en-us" {
		t.Errorf("VoiceLanguage(af_maple) = %q, want en-us", VoiceLanguage("af_maple"))
	}
	if VoiceLanguage("bf_vale") != "en-gb" {
		t.Errorf("VoiceLanguage(bf_vale) = %q, want en-gb", VoiceLanguage("bf_vale"))
	}
	if VoiceLanguage("zf_001") != "zh" || VoiceLanguage("zm_100") != "zh" {
		t.Errorf("the Chinese voices are not mapped to zh")
	}
	if VoiceLanguage("xx_unknown") != "" {
		t.Errorf("VoiceLanguage(xx_unknown) = %q, want an empty string", VoiceLanguage("xx_unknown"))
	}
}

// TestWriteWAV checks the wave file the synthesis writes.
func TestWriteWAV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "out.wav")
	samples := []float32{0, 0.5, -0.5, 1, -1}
	if err := WriteWAV(path, 24000, samples); err != nil {
		t.Fatalf("WriteWAV() error = %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read wave file: %v", err)
	}
	if len(data) != 44+2*len(samples) {
		t.Fatalf("wave file length = %d, want %d", len(data), 44+2*len(samples))
	}
	if string(data[0:4]) != "RIFF" || string(data[8:12]) != "WAVE" {
		t.Fatalf("wave file has no RIFF/WAVE magic")
	}
	if got := binary.LittleEndian.Uint32(data[24:28]); got != 24000 {
		t.Errorf("wave sample rate = %d, want 24000", got)
	}
	if got := binary.LittleEndian.Uint16(data[22:24]); got != 1 {
		t.Errorf("wave channels = %d, want 1", got)
	}
	if got := binary.LittleEndian.Uint32(data[40:44]); got != uint32(2*len(samples)) {
		t.Errorf("wave data size = %d, want %d", got, 2*len(samples))
	}
}

// TestSynthesize generates English and Chinese speech with the real model.
//
// The test is skipped when VOXKITE_MODEL_CACHE is unset or does not hold the
// Kokoro model.
func TestSynthesize(t *testing.T) {
	paths := requireModel(t)

	synthesizer, err := New(Options{
		Model:      paths.Model,
		Voices:     paths.Voices,
		Tokens:     paths.Tokens,
		Lexicon:    paths.Lexicon(),
		NumThreads: 1,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer synthesizer.Close()

	t.Logf("sample rate = %d, speakers = %d", synthesizer.SampleRate(), synthesizer.NumSpeakers())
	if synthesizer.NumSpeakers() != len(VoiceNames) {
		t.Errorf("the model has %d voices, the published list has %d", synthesizer.NumSpeakers(), len(VoiceNames))
	}
	if synthesizer.SampleRate() != 24000 {
		t.Errorf("sample rate = %d, want 24000", synthesizer.SampleRate())
	}

	for _, utterance := range []struct {
		name string
		text string
	}{
		{"en", englishSentence},
		{"zh", chineseSentence},
	} {
		result, err := synthesizer.Synthesize(context.Background(), utterance.text, 0, 1.0)
		if err != nil {
			t.Fatalf("Synthesize(%s) error = %v", utterance.name, err)
		}
		t.Logf("%s: samples = %d, duration = %s, peak = %.6f, elapsed = %s",
			utterance.name, result.NumSamples, result.Duration, result.Peak, result.Elapsed)

		if result.NumSamples <= 0 {
			t.Errorf("Synthesize(%s) produced %d samples, want > 0", utterance.name, result.NumSamples)
		}
		if !hasSignal(result.Samples) {
			t.Errorf("Synthesize(%s) produced only zero samples", utterance.name)
		}
		if result.SampleRate != synthesizer.SampleRate() {
			t.Errorf("Synthesize(%s) sample rate = %d, want %d", utterance.name, result.SampleRate, synthesizer.SampleRate())
		}

		path := filepath.Join(t.TempDir(), "kokoro-"+utterance.name+".wav")
		if err := WriteWAV(path, result.SampleRate, result.Samples); err != nil {
			t.Fatalf("WriteWAV(%s) error = %v", utterance.name, err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read wave file: %v", err)
		}
		if got := binary.LittleEndian.Uint32(data[24:28]); int(got) != result.SampleRate {
			t.Errorf("wave header sample rate = %d, want %d", got, result.SampleRate)
		}
		if got := binary.LittleEndian.Uint32(data[40:44]); int(got) != result.NumSamples*2 {
			t.Errorf("wave header data size = %d, want %d", got, result.NumSamples*2)
		}
	}
}

// TestSpeedChangesDuration checks that the speed parameter of the generation
// config is applied.
func TestSpeedChangesDuration(t *testing.T) {
	paths := requireModel(t)

	synthesizer, err := New(Options{
		Model:      paths.Model,
		Voices:     paths.Voices,
		Tokens:     paths.Tokens,
		Lexicon:    paths.Lexicon(),
		NumThreads: 1,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer synthesizer.Close()

	normal, err := synthesizer.Synthesize(context.Background(), englishSentence, 0, 1.0)
	if err != nil {
		t.Fatalf("Synthesize(speed 1.0) error = %v", err)
	}
	fast, err := synthesizer.Synthesize(context.Background(), englishSentence, 0, 1.5)
	if err != nil {
		t.Fatalf("Synthesize(speed 1.5) error = %v", err)
	}

	t.Logf("speed 1.0: samples = %d, duration = %s", normal.NumSamples, normal.Duration)
	t.Logf("speed 1.5: samples = %d, duration = %s", fast.NumSamples, fast.Duration)

	if fast.NumSamples >= normal.NumSamples {
		t.Errorf("speed 1.5 produced %d samples, speed 1.0 produced %d; the speed parameter has no effect",
			fast.NumSamples, normal.NumSamples)
	}
}

// TestCancelStopsGeneration checks that a cancelled context really stops the
// generation.
//
// The Kokoro generation only reports progress once per sentence, so a
// generation can only be stopped between two sentences. The test uses a text
// with several sentences.
func TestCancelStopsGeneration(t *testing.T) {
	paths := requireModel(t)

	synthesizer, err := New(Options{
		Model:      paths.Model,
		Voices:     paths.Voices,
		Tokens:     paths.Tokens,
		Lexicon:    paths.Lexicon(),
		NumThreads: 1,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer synthesizer.Close()

	full, err := synthesizer.Synthesize(context.Background(), multiSentenceText, 0, 1.0)
	if err != nil {
		t.Fatalf("Synthesize() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := synthesizer.Synthesize(ctx, multiSentenceText, 0, 1.0)
	if err != nil {
		t.Fatalf("Synthesize() error = %v", err)
	}
	t.Logf("full: samples = %d, cancelled: samples = %d", full.NumSamples, result.NumSamples)

	if !result.Cancelled {
		t.Error("the generation was not reported as cancelled")
	}
	if result.NumSamples >= full.NumSamples {
		t.Errorf("the cancelled generation produced %d samples, the full generation produced %d; the cancellation had no effect",
			result.NumSamples, full.NumSamples)
	}
}

// TestCancelDoesNotShortenSingleSentence documents that a single sentence
// cannot be shortened: the generation reports its progress only after the
// sentence is finished.
func TestCancelDoesNotShortenSingleSentence(t *testing.T) {
	paths := requireModel(t)

	synthesizer, err := New(Options{
		Model:      paths.Model,
		Voices:     paths.Voices,
		Tokens:     paths.Tokens,
		Lexicon:    paths.Lexicon(),
		NumThreads: 1,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer synthesizer.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	result, err := synthesizer.Synthesize(ctx, englishSentence, 0, 1.0)
	if err != nil {
		t.Fatalf("Synthesize() error = %v", err)
	}
	t.Logf("cancelled single sentence: samples = %d, cancelled = %v", result.NumSamples, result.Cancelled)

	if result.NumSamples == 0 {
		t.Error("the cancelled single sentence produced no samples at all")
	}
}

// TestRepeatedGenerationIsStable generates several times with the same
// instance and with a fresh instance and checks that the results agree.
//
// The generation is not bit exact: repeated runs of the same text produced
// sample counts that differ by a few samples. The test therefore checks that
// the results stay within one percent of each other.
func TestRepeatedGenerationIsStable(t *testing.T) {
	paths := requireModel(t)

	options := Options{
		Model:      paths.Model,
		Voices:     paths.Voices,
		Tokens:     paths.Tokens,
		Lexicon:    paths.Lexicon(),
		NumThreads: 1,
	}

	synthesizer, err := New(options)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	counts := make([]int, 0, 3)
	for i := 0; i < 3; i++ {
		result, err := synthesizer.Synthesize(context.Background(), englishSentence, 0, 1.0)
		if err != nil {
			t.Fatalf("Synthesize() round %d error = %v", i, err)
		}
		counts = append(counts, result.NumSamples)
	}
	synthesizer.Close()

	synthesizer, err = New(options)
	if err != nil {
		t.Fatalf("New() after release error = %v", err)
	}
	defer synthesizer.Close()

	result, err := synthesizer.Synthesize(context.Background(), englishSentence, 0, 1.0)
	if err != nil {
		t.Fatalf("Synthesize() after reload error = %v", err)
	}
	counts = append(counts, result.NumSamples)

	t.Logf("sample counts of four identical generations: %v", counts)

	lowest, highest := counts[0], counts[0]
	for _, count := range counts {
		if count < lowest {
			lowest = count
		}
		if count > highest {
			highest = count
		}
	}
	if lowest == 0 {
		t.Fatal("a generation produced no samples")
	}
	spread := float64(highest-lowest) / float64(lowest)
	if spread > 0.01 {
		t.Errorf("the sample counts %v differ by %.4f, want less than 1 percent", counts, spread)
	}
}

// TestSynthesizeRejectsBadInput checks the error paths.
func TestSynthesizeRejectsBadInput(t *testing.T) {
	paths := requireModel(t)

	synthesizer, err := New(Options{
		Model:      paths.Model,
		Voices:     paths.Voices,
		Tokens:     paths.Tokens,
		Lexicon:    paths.Lexicon(),
		NumThreads: 1,
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer synthesizer.Close()

	if _, err := synthesizer.Synthesize(context.Background(), "", 0, 1.0); err == nil {
		t.Error("Synthesize() error = nil, want an error for an empty text")
	}
	if _, err := synthesizer.Synthesize(context.Background(), "x", -1, 1.0); err == nil {
		t.Error("Synthesize() error = nil, want an error for a negative voice id")
	}
	if _, err := synthesizer.Synthesize(context.Background(), "x", synthesizer.NumSpeakers(), 1.0); err == nil {
		t.Error("Synthesize() error = nil, want an error for a voice id that is out of range")
	}
}

// TestNewRejectsMissingFiles checks the error paths of the constructor.
func TestNewRejectsMissingFiles(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Error("New() error = nil, want an error for empty options")
	}
	if _, err := New(Options{Model: "missing.onnx", Voices: "missing.bin", Tokens: "missing.txt"}); err == nil {
		t.Error("New() error = nil, want an error for missing model files")
	}
}

// hasSignal reports whether the samples contain a value other than zero.
func hasSignal(samples []float32) bool {
	for _, sample := range samples {
		if sample != 0 {
			return true
		}
	}
	return false
}

// requireModel skips the test when the Kokoro model is not available and
// returns the resolved paths otherwise.
func requireModel(t *testing.T) Paths {
	t.Helper()

	root, err := CacheRootFromEnv()
	if err != nil {
		t.Skipf("skipping: %v", err)
	}
	paths := ResolvePaths(root)
	if missing := paths.Missing(); len(missing) > 0 {
		t.Skipf("skipping: the model cache %s is incomplete: %s", root, strings.Join(missing, ", "))
	}
	return paths
}
