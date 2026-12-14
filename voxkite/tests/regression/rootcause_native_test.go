//go:build native

package regression

// This file holds the native diagnostic of the root cause investigation.
//
// It calls the native library of sherpa-onnx directly, with the very
// configuration the provider of the product builds when it loads the
// SenseVoice model, and records what the model emits before the provider
// strips the tags of the text: the raw text, the tokens, the language, the
// emotion and the event.
//
// The file is compiled only with the "native" build tag: the native library
// is not available in the builds without it.

import (
	"path/filepath"
	"testing"

	sherpaonnx "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/ipadroid/voxkite/providers/sherpa"
)

// TestRootCauseRawNativeOutput records the raw output of the native model.
//
// The case decodes the windows of the investigation with the configuration
// of the provider and records the raw text of the model with its tags, the
// tokens it emits and the language it reports.
func TestRootCauseRawNativeOutput(t *testing.T) {
	fixturesRoot(t)
	asrDir, _ := models(t)
	entry := fixture(t, "sensevoice-zh")
	path := fixtureFile(t, entry)
	buf, _ := readFixture(t, path)

	config := &sherpaonnx.OfflineRecognizerConfig{}
	config.FeatConfig.SampleRate = sherpa.ModelSampleRate
	config.FeatConfig.FeatureDim = sherpa.ModelFeatureDim
	config.ModelConfig.SenseVoice.Model = filepath.Join(asrDir, "model.int8.onnx")
	config.ModelConfig.SenseVoice.Language = "auto"
	config.ModelConfig.SenseVoice.UseInverseTextNormalization = 1
	config.ModelConfig.Tokens = filepath.Join(asrDir, "tokens.txt")
	config.ModelConfig.NumThreads = 1
	config.ModelConfig.Provider = "cpu"
	config.ModelConfig.ModelingUnit = "cjkchar"
	config.DecodingMethod = "greedy_search"

	recognizer := sherpaonnx.NewOfflineRecognizer(config)
	if recognizer == nil {
		t.Skipf("the native library carries no SenseVoice recognizer")
	}
	defer sherpaonnx.DeleteOfflineRecognizer(recognizer)

	total := len(buf.Samples)
	for _, window := range []struct {
		name  string
		start int
		end   int
	}{
		{"the whole file", 0, total},
		{"the window of the product path", 9984, 89088},
		{"the window of the product path without its tail", 9984, total},
		{"the file without its first 512 samples", 512, total},
	} {
		stream := sherpaonnx.NewOfflineStream(recognizer)
		if stream == nil {
			t.Fatalf("the native library could not create an offline stream")
		}
		stream.AcceptWaveform(sherpa.ModelSampleRate, buf.Samples[window.start:window.end])
		recognizer.Decode(stream)
		result := stream.GetResult()
		if result == nil {
			sherpaonnx.DeleteOfflineStream(stream)
			t.Fatalf("the native library returned no result")
		}
		t.Logf("the window %q decodes into the raw text %q", window.name, result.Text)
		t.Logf("the window %q reports the language %q, the emotion %q and the event %q", window.name, result.Lang, result.Emotion, result.Event)
		t.Logf("the window %q emits the tokens %v", window.name, result.Tokens)
		sherpaonnx.DeleteOfflineStream(stream)
	}
}
