package regression

// This file holds the offline decoding case of the real voice regression
// suite: the real SenseVoice model against the real audio of the machine.
//
// The case asserts the structure of the result, never the exact wording of
// the model: a real model is not deterministic and its wording is not a
// contract. The character and the word error rate are recorded as data.

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

// stableKeywords holds the content that every published variant of a
// fixture carries.
//
// The upstream documentation publishes two variants of the output of a
// fixture: one without and one with the inverse text normalisation. The
// keywords below are present in both variants, so they hold whichever
// variant the model produces. They are the only assertion on the content of
// a transcript.
var stableKeywords = map[string][]string{
	"zh": {"时间", "点"},
	"en": {"chieftain", "boy"},
}

// TestRealVoiceOfflineDecode runs the real model against the real audio of
// the machine.
//
// The case asserts that the decode succeeds, that the transcript is not
// empty, that it carries the stable keywords of the fixture and that the
// decode stays inside the loose bound of the suite. It records the
// transcript, the character error rate and the word error rate as data.
func TestRealVoiceOfflineDecode(t *testing.T) {
	// The fixtures are located first: a machine without them has no audio
	// to run against and needs no model either.
	fixturesRoot(t)
	asrDir, _ := models(t)
	doc := loadManifest(t)

	provider := sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu", Language: "auto", ITN: true})
	ctx, cancel := context.WithTimeout(context.Background(), modelImportTimeout)
	defer cancel()
	model, err := provider.Load(ctx, speech.ModelSpec{ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: asrDir})
	if err != nil {
		if isUnsupported(err) {
			t.Skipf("the build carries no native runtime: %v", err)
		}
		t.Fatalf("the real SenseVoice model cannot be loaded: %v", err)
	}
	t.Cleanup(func() {
		if err := model.Close(); err != nil {
			t.Errorf("the real SenseVoice model cannot be closed: %v", err)
		}
	})

	for _, entry := range doc.Fixtures {
		if entry.Language == "unknown" {
			continue
		}
		t.Run(entry.ID, func(t *testing.T) {
			path := fixtureFile(t, entry)
			buf, _ := readFixture(t, path)

			decodeCtx, decodeCancel := context.WithTimeout(context.Background(), decodeTimeout)
			defer decodeCancel()
			start := time.Now()
			result, err := model.Decode(decodeCtx, buf, asr.DecodeOptions{Language: "auto", ITN: true})
			elapsed := time.Since(start)
			if err != nil {
				t.Fatalf("the real model cannot decode the fixture %q: %v", entry.ID, err)
			}
			text := strings.TrimSpace(result.Text)
			if text == "" {
				t.Fatalf("the real model returned no text for the fixture %q", entry.ID)
			}
			for _, keyword := range stableKeywords[entry.Language] {
				if !strings.Contains(text, keyword) {
					t.Errorf("the transcript of the fixture %q carries no %q: %q", entry.ID, keyword, text)
				}
			}
			if result.Language != "" && result.Language != entry.Language {
				t.Logf("the fixture %q is reported as %q by the model, the manifest records %q", entry.ID, result.Language, entry.Language)
			}
			rtf := float64(elapsed) / float64(buf.Duration())
			if rtf > maxDecodeRTF {
				t.Errorf("the decode of the fixture %q reached the real time factor %v, the bound is %v", entry.ID, rtf, maxDecodeRTF)
			}
			t.Logf("the fixture %q decodes in %v (real time factor %v) into %q", entry.ID, elapsed, rtf, text)
			if entry.Reference != nil {
				cer := characterErrorRate(entry.Reference.Text, text)
				t.Logf("the fixture %q has the character error rate %v against the published reference", entry.ID, cer)
				if wer, ok := wordErrorRate(entry.Reference.Text, text); ok {
					t.Logf("the fixture %q has the word error rate %v against the published reference", entry.ID, wer)
				} else {
					t.Logf("the fixture %q has no word error rate: the published reference holds no word boundary", entry.ID)
				}
			} else {
				t.Logf("the fixture %q has no published reference: no error rate is computed", entry.ID)
			}
		})
	}
}
