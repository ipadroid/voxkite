//go:build native

package benchmarks

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

func TestParakeetQualityErrorClassification(t *testing.T) {
	caps := []string{"en"}
	unsupported := speech.NewError(speech.CodeUnsupported, "private")
	for _, tc := range []struct {
		language string
		err      error
		want     bool
	}{
		{"fr", unsupported, true}, {"en", unsupported, false},
		{"fr", errors.New("UNSUPPORTED"), false},
		{"fr", speech.NewError(speech.CodeInternal, "private"), false},
	} {
		if got := parakeetUnsupportedLanguage(tc.language, caps, tc.err); got != tc.want {
			t.Errorf("classification = %v, want %v", got, tc.want)
		}
	}
}

func parakeetUnsupportedLanguage(language string, languages []string, err error) bool {
	var typed *speech.Error
	if !errors.As(err, &typed) || typed.Code != speech.CodeUnsupported {
		return false
	}
	for _, known := range languages {
		if language == known {
			return false
		}
	}
	return true
}

func TestParakeetQualityNative(t *testing.T) {
	if os.Getenv("VOXKITE_PARAKEET_QUALITY") != "1" {
		t.Skip("set VOXKITE_PARAKEET_QUALITY=1 to run the local quality collector")
	}
	datasetDir, parakeetDir, senseDir, vadDir := os.Getenv("VOXKITE_QUALITY_DATASET"), os.Getenv("VOXKITE_PARAKEET_DIR"), os.Getenv("VOXKITE_SENSEVOICE_DIR"), os.Getenv("VOXKITE_SILERO_DIR")
	for _, dir := range []string{datasetDir, parakeetDir, senseDir, vadDir} {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			t.Fatal("CONFIG_INVALID")
		}
	}
	for _, item := range []struct {
		dir   string
		files []string
	}{
		{parakeetDir, []string{"encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt"}},
		{senseDir, []string{"model.int8.onnx", "tokens.txt"}},
		{vadDir, []string{"silero_vad.onnx"}},
	} {
		for _, name := range item.files {
			info, err := os.Stat(filepath.Join(item.dir, name))
			if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
				t.Fatal("CONFIG_INVALID")
			}
		}
	}
	dataset, err := loadParakeetQualityDataset(datasetDir)
	if err != nil {
		t.Fatal("DATASET_INVALID")
	}
	defer func() {
		if dataset.Close() != nil {
			t.Error("DATASET_CLOSE_FAILED")
		}
	}()
	for i, sample := range dataset.samples {
		if !qualityLanguage.MatchString(sample.Language) {
			t.Fatal("DATASET_INVALID")
		}
		if _, err := dataset.readAudio(i); err != nil {
			t.Fatal("DATASET_INVALID")
		}
	}
	for _, model := range []struct{ id, version, dir string }{
		{"parakeet-tdt-0.6b-v3-int8", "v3", parakeetDir},
		{sherpa.SenseVoiceModelID, "2024-07-17", senseDir},
	} {
		provider := sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"})
		caps, err := provider.CapabilitiesFor(model.id)
		if err != nil {
			t.Fatal("CAPABILITIES_FAILED")
		}
		rt, err := embedded.New(embedded.Options{ASR: provider, VAD: sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"}), Resolver: embedded.StaticResolver{Specs: map[string]speech.ModelSpec{
			model.id:                {ID: model.id, Version: model.version, Path: model.dir},
			sherpa.SileroVADModelID: {ID: sherpa.SileroVADModelID, Version: "v4", Path: vadDir},
		}}})
		if err != nil {
			t.Fatal("RUNTIME_CREATE_FAILED")
		}
		if err = rt.Start(context.Background()); err != nil {
			if rt.Close() != nil {
				t.Error("RUNTIME_CLOSE_FAILED")
			}
			t.Fatal("RUNTIME_START_FAILED")
		}
		var scored []parakeetQualitySample
		type group struct{ language, length string }
		unsupported := map[group]int{}
		failures := map[speech.Code]int{}
		for i, sample := range dataset.samples {
			wav, readErr := dataset.readAudio(i)
			if readErr != nil {
				failures[speech.CodeInvalidArgument]++
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			transcript, transcribeErr := rt.Transcribe(ctx, speech.TranscribeRequest{Model: model.id, Language: sample.Language, Purpose: speech.PurposeAssessment, Mode: speech.ModeRaw, Audio: bytes.NewReader(wav)})
			cancel()
			if transcribeErr != nil {
				if parakeetUnsupportedLanguage(sample.Language, caps.Languages, transcribeErr) {
					unsupported[group{sample.Language, sample.LengthGroup}]++
				} else {
					code := speech.CodeOf(transcribeErr)
					if !code.Valid() {
						code = speech.CodeInternal
					}
					failures[code]++
				}
				continue
			}
			scored = append(scored, parakeetQualitySample{language: sample.Language, lengthGroup: sample.LengthGroup, reference: sample.Reference, recognition: transcript.RawText})
		}
		if rt.Close() != nil {
			failures[speech.CodeInternal]++
		}
		groups, err := scoreParakeetQuality(scored)
		if err != nil {
			failures[speech.CodeInternal]++
		}
		for _, g := range groups {
			t.Logf("model=%s language=%s length=%s count=%d strict_wer=%.6f strict_cer=%.6f normalized_wer=%.6f normalized_cer=%.6f word_hits=%d word_deletions=%d word_substitutions=%d word_extra_outputs=%d", model.id, g.language, g.lengthGroup, g.count, g.strictWER, g.strictCER, g.normalizedWER, g.normalizedCER, g.wordHits, g.wordDeletions, g.wordSubstitutions, g.wordExtraOutputs)
		}
		keys := make([]group, 0, len(unsupported))
		for k := range unsupported {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool {
			if keys[i].language != keys[j].language {
				return keys[i].language < keys[j].language
			}
			return keys[i].length < keys[j].length
		})
		for _, k := range keys {
			t.Logf("model=%s language=%s length=%s unsupported_language=%d", model.id, k.language, k.length, unsupported[k])
		}
		if len(scored) == 0 {
			t.Errorf("model=%s code=NO_SCORED_SAMPLES", model.id)
		}
		for _, code := range speech.AllCodes {
			if failures[code] > 0 {
				t.Errorf("model=%s code=%s count=%d", model.id, code, failures[code])
			}
		}
	}
}

var qualityLanguage = regexp.MustCompile(`^[a-z]{2,3}$`)
