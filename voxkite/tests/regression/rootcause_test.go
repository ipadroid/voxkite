package regression

// This file holds the diagnostic cases of the investigation of the difference
// between the two transcription paths of the same audio.
//
// The suite of the regression decodes the whole fixture in one call of the
// recognition provider. The product path decodes the segments the detection
// provider cuts out of the stream. The two paths reported a different
// wording for the same audio, so the cases below measure the configuration
// of the two paths and change one variable at a time.
//
// The cases never assert a wording: a real model is not a contract and the
// wording is the very thing under investigation. They assert the facts of the
// configuration (the digests of the model files, the ranges of the samples,
// the number of the segments) and record the transcripts of the model as
// data.

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// The names of the files of the SenseVoice model of the catalog.
const (
	rootCauseModelFile  = "model.int8.onnx"
	rootCauseTokensFile = "tokens.txt"
)

// rootCauseProductConfig returns the configuration of the product path.
//
// The values are the ones of the native acceptance of the adaptive slicing
// state machine (cmd/voxkite/serve_adaptive_native_test.go): one thread, the
// automatic language, the inverse text normalisation on and the custom
// segmentation with a long silence end.
func rootCauseProductConfig() config.Config {
	cfg := config.Default()
	cfg.ASR = config.ASRConfig{
		Provider: "sherpa",
		Model:    asrModelID,
		Device:   "cpu",
		Threads:  1,
		Language: "auto",
		ITN:      true,
	}
	cfg.VAD = config.VADConfig{
		Provider:       "silero",
		Threads:        1,
		Segmentation:   "custom",
		EnterThreshold: 0.5,
		ExitThreshold:  0.35,
		MinSpeech:      config.Duration(250 * millisecond),
		SilenceEnd:     config.Duration(5 * second),
		PreRoll:        config.Duration(400 * millisecond),
		MaxSegment:     config.Duration(30 * second),
		Preview:        true,
	}
	return cfg
}

// millisecond and second are the durations of the configuration.
const (
	millisecond = 1000000
	second      = 1000000000
)

// rootCauseCatalog returns the catalog entry of the recognition model.
func rootCauseCatalog(t *testing.T) model.Entry {
	t.Helper()
	catalog, err := model.Load(catalogPath)
	if err != nil {
		t.Fatalf("the catalog cannot be read: %v", err)
	}
	entry, ok := catalog.Find(asrModelID, "")
	if !ok {
		t.Skipf("the catalog holds no model %q", asrModelID)
	}
	return entry
}

// rootCauseProductStore imports the recognition model into a store of its
// own, the way the command of the product does, and returns the directory of
// the installation.
func rootCauseProductStore(t *testing.T) string {
	t.Helper()
	entry := rootCauseCatalog(t)
	source, found := modelSource(entry)
	if !found {
		t.Skipf("the model %q is not in the model cache of the machine (%q)", asrModelID, modelCacheDir())
	}
	dir := t.TempDir()
	store, err := model.NewStore(model.StoreOptions{Root: dir})
	if err != nil {
		t.Fatalf("the store of the product path cannot be built: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), modelImportTimeout)
	defer cancel()
	if err := store.Import(ctx, entry, source); err != nil {
		t.Fatalf("the model %q cannot be imported into the store of the product path: %v", asrModelID, err)
	}
	return store.Dir(entry.ID, entry.Version)
}

// rootCauseLoadModel loads the recognition model of a directory with the
// given provider options.
func rootCauseLoadModel(t *testing.T, dir string, opts sherpa.Options) asr.ASRModel {
	t.Helper()
	provider := sherpa.NewProvider(opts)
	ctx, cancel := context.WithTimeout(context.Background(), modelImportTimeout)
	defer cancel()
	loaded, err := provider.Load(ctx, speech.ModelSpec{ID: sherpa.SenseVoiceModelID, Version: modelVersion(t, asrModelID), Path: dir})
	if err != nil {
		if isUnsupported(err) {
			t.Skipf("the build carries no native runtime: %v", err)
		}
		t.Fatalf("the real SenseVoice model cannot be loaded: %v", err)
	}
	t.Cleanup(func() {
		if err := loaded.Close(); err != nil {
			t.Errorf("the real SenseVoice model cannot be closed: %v", err)
		}
	})
	return loaded
}

// rootCauseDecode decodes a window of samples with a loaded model and
// returns the text of the model.
func rootCauseDecode(t *testing.T, loaded asr.ASRModel, samples []float32, start int64, opts asr.DecodeOptions) string {
	t.Helper()
	buf := speech.AudioBuffer{
		Format:      speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: sherpa.ModelSampleRate, Channels: 1},
		Samples:     samples,
		StartSample: start,
	}
	ctx, cancel := context.WithTimeout(context.Background(), decodeTimeout)
	defer cancel()
	result, err := loaded.Decode(ctx, buf, opts)
	if err != nil {
		t.Fatalf("the model cannot decode the window: %v", err)
	}
	t.Logf("the window of %d samples starting at %d decodes into %q, the model reports the language %q",
		len(samples), start, strings.TrimSpace(result.Text), result.Language)
	return strings.TrimSpace(result.Text)
}

// rootCauseRuntime starts an embedded runtime on the real models with the
// given configuration.
func rootCauseRuntime(t *testing.T, cfg config.Config) *embedded.Runtime {
	t.Helper()
	asrDir, vadDir := models(t)
	resolver := embedded.StaticResolver{Specs: map[string]speech.ModelSpec{
		asrModelID: {ID: asrModelID, Version: modelVersion(t, asrModelID), Path: asrDir},
		vadModelID: {ID: vadModelID, Version: modelVersion(t, vadModelID), Path: vadDir},
	}}
	rt, err := embedded.New(embedded.Options{
		Config:   &cfg,
		ASR:      sherpa.NewProvider(sherpa.Options{NumThreads: cfg.ASR.Threads, Language: cfg.ASR.Language, ITN: cfg.ASR.ITN, Device: cfg.ASR.Device}),
		VAD:      sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: cfg.VAD.Threads}),
		Resolver: resolver,
	})
	if err != nil {
		t.Fatalf("the embedded runtime cannot be built: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), modelImportTimeout)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		_ = closeRuntime(rt)
		if isUnsupported(err) {
			t.Skipf("the build carries no native runtime: %v", err)
		}
		t.Fatalf("the embedded runtime cannot be started: %v", err)
	}
	t.Cleanup(func() {
		if err := closeRuntime(rt); err != nil {
			t.Errorf("the embedded runtime cannot be closed: %v", err)
		}
	})
	return rt
}

// rootCauseTranscribe transcribes a fixture through the embedded runtime,
// the way the product path does, and returns the transcript.
func rootCauseTranscribe(t *testing.T, rt *embedded.Runtime, cfg config.Config, path string, mode speech.Mode) speech.Transcript {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("the fixture %q cannot be opened: %v", path, err)
	}
	defer func() {
		if err := file.Close(); err != nil {
			t.Errorf("the fixture %q cannot be closed: %v", path, err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), decodeTimeout)
	defer cancel()
	transcript, err := rt.Transcribe(ctx, speech.TranscribeRequest{
		Model:   cfg.ASR.Model,
		Mode:    mode,
		Purpose: speech.PurposeGeneral,
		Audio:   file,
	})
	if err != nil {
		t.Fatalf("the runtime cannot transcribe the fixture %q: %v", path, err)
	}
	return transcript
}

// TestRootCauseModelBytesAreIdenticalAcrossImportPaths compares the model
// files of the three directories the two paths use: the store of the
// regression suite, the store of the product path and the cache of the
// machine.
//
// The case asserts that the bytes are the same: a difference of the model
// files would explain a different transcript without any other variable.
func TestRootCauseModelBytesAreIdenticalAcrossImportPaths(t *testing.T) {
	regressionDir, _ := models(t)
	productDir := rootCauseProductStore(t)
	source, found := modelSource(rootCauseCatalog(t))
	if !found {
		t.Skipf("the model %q is not in the model cache of the machine", asrModelID)
	}
	dirs := map[string]string{
		"regression store": regressionDir,
		"product store":    productDir,
		"model cache":      source,
	}
	for _, name := range []string{rootCauseModelFile, rootCauseTokensFile} {
		digests := map[string]string{}
		for label, dir := range dirs {
			path := filepath.Join(dir, name)
			if _, err := os.Stat(path); err != nil {
				t.Fatalf("the file %q is missing in the %s: %v", name, label, err)
			}
			digests[label] = fileDigest(t, path)
		}
		for label, digest := range digests {
			t.Logf("the file %q of the %s has the digest %s", name, label, digest)
		}
		for label, digest := range digests {
			if digest != digests["regression store"] {
				t.Errorf("the file %q of the %s has the digest %s, the regression store holds %s", name, label, digest, digests["regression store"])
			}
		}
	}
}

// TestRootCauseInverseTextNormalizationSwitch decodes the same audio with
// the inverse text normalisation on and off.
//
// The option is a load time option of the provider: the recognition model is
// loaded twice and the option is carried by the two loads. The case records
// the two transcripts and reports whether they differ.
func TestRootCauseInverseTextNormalizationSwitch(t *testing.T) {
	fixturesRoot(t)
	asrDir, _ := models(t)
	entry := fixture(t, "sensevoice-zh")
	path := fixtureFile(t, entry)
	buf, _ := readFixture(t, path)

	transcripts := map[string]string{}
	for _, tc := range []struct {
		name string
		itn  bool
	}{{"itn on", true}, {"itn off", false}} {
		loaded := rootCauseLoadModel(t, asrDir, sherpa.Options{NumThreads: 1, Device: "cpu", Language: "auto", ITN: tc.itn})
		text := rootCauseDecode(t, loaded, buf.Samples, 0, asr.DecodeOptions{Language: "auto", ITN: tc.itn})
		if text == "" {
			t.Fatalf("the model returned no text with the %s", tc.name)
		}
		transcripts[tc.name] = text
		t.Logf("the whole fixture decodes with the %s into %q", tc.name, text)
	}
	if transcripts["itn on"] == transcripts["itn off"] {
		t.Logf("the inverse text normalisation does not change the transcript of the fixture")
	} else {
		t.Logf("the inverse text normalisation changes the transcript of the fixture")
	}
}

// TestRootCauseLanguageSwitch decodes the same audio with the automatic
// language and with the language of the fixture.
func TestRootCauseLanguageSwitch(t *testing.T) {
	fixturesRoot(t)
	asrDir, _ := models(t)
	entry := fixture(t, "sensevoice-zh")
	path := fixtureFile(t, entry)
	buf, _ := readFixture(t, path)

	for _, tc := range []struct {
		name     string
		language string
	}{{"auto", "auto"}, {"zh", "zh"}} {
		loaded := rootCauseLoadModel(t, asrDir, sherpa.Options{NumThreads: 1, Device: "cpu", Language: tc.language, ITN: true})
		text := rootCauseDecode(t, loaded, buf.Samples, 0, asr.DecodeOptions{Language: tc.language, ITN: true})
		if text == "" {
			t.Fatalf("the model returned no text with the language %q", tc.language)
		}
		t.Logf("the whole fixture decodes with the language %q into %q", tc.language, text)
	}
}

// TestRootCauseAudioWindowSwitch decodes windows of the fixture.
//
// The windows are the candidates of the segmentation of the detection
// provider: the whole file, the file without its leading silence, the file
// without its trailing silence and the file without both. The case records
// the transcript of every window.
func TestRootCauseAudioWindowSwitch(t *testing.T) {
	fixturesRoot(t)
	asrDir, _ := models(t)
	entry := fixture(t, "sensevoice-zh")
	path := fixtureFile(t, entry)
	buf, _ := readFixture(t, path)
	loaded := rootCauseLoadModel(t, asrDir, sherpa.Options{NumThreads: 1, Device: "cpu", Language: "auto", ITN: true})

	total := len(buf.Samples)
	quarter := total / 4
	windows := []struct {
		name  string
		start int
		end   int
	}{
		{"whole file", 0, total},
		{"without the leading quarter", quarter, total},
		{"without the trailing quarter", 0, total - quarter},
		{"without the leading and the trailing quarter", quarter, total - quarter},
		{"the second quarter", quarter, 2 * quarter},
	}
	for _, window := range windows {
		text := rootCauseDecode(t, loaded, buf.Samples[window.start:window.end], int64(window.start), asr.DecodeOptions{Language: "auto", ITN: true})
		if text == "" {
			t.Fatalf("the model returned no text for the window %q", window.name)
		}
		t.Logf("the window %q holds %d samples and decodes into %q", window.name, window.end-window.start, text)
	}
}

// TestRootCauseLeadingContextBoundary scans the start of the audio window.
//
// The case decodes the fixture with a moving start and a fixed end, and
// with the start of the segment of the product path and the two settings of
// the inverse text normalisation. It records the transcript of every window:
// the boundary of the homophone of the transcript is the fact under
// investigation.
func TestRootCauseLeadingContextBoundary(t *testing.T) {
	fixturesRoot(t)
	asrDir, _ := models(t)
	entry := fixture(t, "sensevoice-zh")
	path := fixtureFile(t, entry)
	buf, _ := readFixture(t, path)

	total := len(buf.Samples)
	loaded := rootCauseLoadModel(t, asrDir, sherpa.Options{NumThreads: 1, Device: "cpu", Language: "auto", ITN: true})
	for _, start := range []int{0, 512, 1024, 2048, 4096, 8192, 9984, 11872, 16384} {
		if start >= total {
			continue
		}
		text := rootCauseDecode(t, loaded, buf.Samples[start:total], int64(start), asr.DecodeOptions{Language: "auto", ITN: true})
		t.Logf("the window [%d,%d) decodes into %q", start, total, text)
	}

	// The window of the product path, decoded with the two settings of the
	// inverse text normalisation.
	for _, tc := range []struct {
		name string
		itn  bool
	}{{"itn on", true}, {"itn off", false}} {
		other := rootCauseLoadModel(t, asrDir, sherpa.Options{NumThreads: 1, Device: "cpu", Language: "auto", ITN: tc.itn})
		text := rootCauseDecode(t, other, buf.Samples[9984:89088], 9984, asr.DecodeOptions{Language: "auto", ITN: tc.itn})
		t.Logf("the window [9984,89088) decodes with the %s into %q", tc.name, text)
	}
}

// TestRootCauseProductPathReplication transcribes the fixture through the
// embedded runtime of the product path and records the segments it cuts.
//
// The case records the transcript of the runtime, the ranges of the samples
// of every segment and the transcript of the model for the same audio
// decoded in one call. The ranges are the fact under investigation: they
// say which audio the product path hands to the model.
func TestRootCauseProductPathReplication(t *testing.T) {
	fixturesRoot(t)
	asrDir, _ := models(t)
	entry := fixture(t, "sensevoice-zh")
	path := fixtureFile(t, entry)
	buf, _ := readFixture(t, path)

	cfg := rootCauseProductConfig()
	rt := rootCauseRuntime(t, cfg)
	transcript := rootCauseTranscribe(t, rt, cfg, path, speech.ModeRaw)
	t.Logf("the product path transcribes the fixture into %q", transcript.RawText)
	if len(transcript.Segments) == 0 {
		t.Fatalf("the product path cut no segment out of the fixture")
	}
	for _, segment := range transcript.Segments {
		t.Logf("the product path cut the segment %d over the samples [%d,%d) and decoded %q",
			segment.SegmentID, segment.StartSample, segment.EndSample, segment.Text)
		if segment.StartSample < 0 || segment.EndSample > int64(len(buf.Samples)) {
			t.Errorf("the segment %d reaches outside the fixture: [%d,%d)", segment.SegmentID, segment.StartSample, segment.EndSample)
		}
		if segment.EndSample <= segment.StartSample {
			t.Errorf("the segment %d holds no sample: [%d,%d)", segment.SegmentID, segment.StartSample, segment.EndSample)
		}
	}

	// The same audio, decoded in one call, is the measurement of the
	// regression path.
	loaded := rootCauseLoadModel(t, asrDir, sherpa.Options{NumThreads: 1, Device: "cpu", Language: "auto", ITN: true})
	text := rootCauseDecode(t, loaded, buf.Samples, 0, asr.DecodeOptions{Language: "auto", ITN: true})
	t.Logf("the whole fixture decodes in one call into %q", text)
	if text == transcript.RawText {
		t.Logf("the whole file and the product path decode into the same transcript")
	} else {
		t.Logf("the whole file and the product path decode into different transcripts")
	}
}

// TestRootCauseDecodedWindowOfTheProductPath decodes the audio the product
// path handed to the model, in one call of the provider.
//
// The case cuts the fixture with the ranges of the segments of the product
// path and decodes every cut with the recognition provider. When the decode
// of the cut reproduces the transcript of the product path, the difference
// of the two paths comes from the audio window and not from the model, the
// import path or the text post-processing.
func TestRootCauseDecodedWindowOfTheProductPath(t *testing.T) {
	fixturesRoot(t)
	asrDir, _ := models(t)
	entry := fixture(t, "sensevoice-zh")
	path := fixtureFile(t, entry)
	buf, _ := readFixture(t, path)

	cfg := rootCauseProductConfig()
	rt := rootCauseRuntime(t, cfg)
	transcript := rootCauseTranscribe(t, rt, cfg, path, speech.ModeRaw)
	if len(transcript.Segments) == 0 {
		t.Fatalf("the product path cut no segment out of the fixture")
	}

	loaded := rootCauseLoadModel(t, asrDir, sherpa.Options{NumThreads: 1, Device: "cpu", Language: "auto", ITN: true})
	for _, segment := range transcript.Segments {
		start := int(segment.StartSample)
		end := int(segment.EndSample)
		if start < 0 || end > len(buf.Samples) || end <= start {
			t.Fatalf("the segment %d does not fit the fixture: [%d,%d)", segment.SegmentID, segment.StartSample, segment.EndSample)
		}
		text := rootCauseDecode(t, loaded, buf.Samples[start:end], segment.StartSample, asr.DecodeOptions{Language: "auto", ITN: true})
		t.Logf("the samples [%d,%d) of the fixture decode in one call into %q", start, end, text)
		if text == segment.Text {
			t.Logf("the decode of the samples [%d,%d) reproduces the transcript of the segment %d", start, end, segment.SegmentID)
		} else {
			t.Logf("the decode of the samples [%d,%d) differs from the transcript of the segment %d", start, end, segment.SegmentID)
		}
	}
}

// TestRootCauseSegmentationModes compares the segmentation authorities of
// the product path.
//
// The case transcribes the fixture with the custom segmentation of the
// acceptance, with the native segmentation and with the automatic one, and
// records the ranges of the samples of every segment.
func TestRootCauseSegmentationModes(t *testing.T) {
	fixturesRoot(t)
	entry := fixture(t, "sensevoice-zh")
	path := fixtureFile(t, entry)
	buf, _ := readFixture(t, path)

	t.Logf("the fixture holds %d samples", len(buf.Samples))
	for _, tc := range []struct {
		name       string
		segmenting string
		silenceEnd time.Duration
		preRoll    time.Duration
	}{
		{"custom, silence end 5s, pre roll 400ms", "custom", 5 * time.Second, 400 * time.Millisecond},
		{"custom, silence end 5s, pre roll 1ms", "custom", 5 * time.Second, time.Millisecond},
		{"custom, silence end 600ms, pre roll 400ms", "custom", 600 * time.Millisecond, 400 * time.Millisecond},
		{"native", "native", 5 * time.Second, 400 * time.Millisecond},
		{"auto", "auto", 5 * time.Second, 400 * time.Millisecond},
	} {
		cfg := rootCauseProductConfig()
		cfg.VAD.Segmentation = tc.segmenting
		cfg.VAD.SilenceEnd = config.Duration(tc.silenceEnd)
		cfg.VAD.PreRoll = config.Duration(tc.preRoll)
		rt := rootCauseRuntime(t, cfg)
		transcript := rootCauseTranscribe(t, rt, cfg, path, speech.ModeRaw)
		t.Logf("the segmentation %q transcribes the fixture into %q", tc.name, transcript.RawText)
		for _, segment := range transcript.Segments {
			t.Logf("the segmentation %q cut the segment %d over the samples [%d,%d)",
				tc.name, segment.SegmentID, segment.StartSample, segment.EndSample)
		}
		if len(transcript.Segments) == 0 {
			t.Errorf("the segmentation %q cut no segment out of the fixture", tc.name)
		}
	}
}
