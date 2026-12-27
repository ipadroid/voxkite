//go:build native && cgo

package sherpa

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestNativeFamilyDispatchBeforeOptionsAndPath(t *testing.T) {
	p := NewProvider(Options{})
	for _, tc := range []struct {
		id   string
		want error
	}{
		{"parakeet-tdt-0.6b-v3-int8", speech.ErrModelNotFound},
		{"sensevoice-other", speech.ErrModelNotFound},
		{"parakeet-tdt-0.6b-v3-int8-extra", speech.ErrModelNotFound},
		{"", speech.ErrModelNotFound},
		{SenseVoiceModelID, speech.ErrModelNotFound},
	} {
		t.Run(tc.id, func(t *testing.T) {
			_, err := p.Load(context.Background(), speech.ModelSpec{ID: tc.id, Path: "/nonexistent/voxkite-model", Options: map[string]string{"model": "sensevoice-int8"}})
			if !errors.Is(err, tc.want) {
				t.Fatalf("Load(%q) = %v, want %v", tc.id, err, tc.want)
			}
		})
	}
}

func TestParakeetOptionsAndFiles(t *testing.T) {
	p := NewProvider(Options{})
	for _, opts := range []map[string]string{{"language": "zh"}, {"itn": "true"}, {"context_prompt": "hint"}} {
		_, err := p.Load(context.Background(), speech.ModelSpec{ID: parakeetModelID, Path: t.TempDir(), Options: opts})
		if !errors.Is(err, speech.ErrUnsupported) {
			t.Fatalf("options %v: %v", opts, err)
		}
	}
	_, err := p.Load(context.Background(), speech.ModelSpec{ID: parakeetModelID, Path: t.TempDir()})
	if !errors.Is(err, speech.ErrModelNotFound) {
		t.Fatalf("missing files: %v", err)
	}
}

func TestParakeetDecodeRejectsExplicitITN(t *testing.T) {
	m := &model{family: parakeet, provider: NewProvider(Options{})}
	if _, err := m.Decode(context.Background(), speech.AudioBuffer{}, asr.DecodeOptions{ITN: true}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("explicit ITN: %v", err)
	}
}

func TestParakeetNativeIntegration(t *testing.T) {
	dir, wav := os.Getenv("VOXKITE_PARAKEET_DIR"), os.Getenv("VOXKITE_PARAKEET_WAV")
	if dir == "" || wav == "" {
		t.Skip("VOXKITE_PARAKEET_DIR and VOXKITE_PARAKEET_WAV required")
	}
	p := NewProvider(Options{Warmup: true})
	m, err := p.Load(context.Background(), speech.ModelSpec{ID: parakeetModelID, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	result, err := m.Decode(context.Background(), readFixture(t, wav), asr.DecodeOptions{Language: "en", WordTimestamps: true})
	if err != nil {
		t.Fatal(err)
	}
	if result.Words == nil || len(result.Words.Words) == 0 {
		t.Fatal("missing Parakeet word timings")
	}
	for _, w := range result.Words.Words {
		if w.End <= w.Start || w.Start < 0 {
			t.Fatalf("invalid word timing: %+v", w)
		}
	}
	t.Logf("word timings: %d", len(result.Words.Words))
	t.Logf("text: %q language: %q", result.Text, result.Language)
	if !strings.Contains(strings.ToLower(result.Text), "hello") || result.Language != "" {
		t.Fatalf("unexpected result: %+v", result)
	}
	if _, err := m.Decode(context.Background(), speech.AudioBuffer{}, asr.DecodeOptions{Language: "zh"}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("language: %v", err)
	}
	if _, err := m.Decode(context.Background(), speech.AudioBuffer{}, asr.DecodeOptions{ContextPrompt: "test"}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("prompt: %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Decode(context.Background(), speech.AudioBuffer{}, asr.DecodeOptions{}); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("closed: %v", err)
	}
}

func TestParakeetRequiredFiles(t *testing.T) {
	names := []string{"encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt"}
	for _, missing := range names {
		t.Run(missing, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range names {
				if name != missing {
					if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := resolveParakeetFiles(dir); !errors.Is(err, speech.ErrModelNotFound) {
				t.Fatalf("missing %s: %v", missing, err)
			}
		})
	}
}

func TestXASRZipformerOptionsAndFiles(t *testing.T) {
	p := NewProvider(Options{})
	for _, opts := range []map[string]string{{"language": "ja"}, {"context_prompt": "hint"}} {
		_, err := p.Load(context.Background(), speech.ModelSpec{ID: XASRZipformerModelID, Path: t.TempDir(), Options: opts})
		if !errors.Is(err, speech.ErrUnsupported) {
			t.Fatalf("options %v: %v", opts, err)
		}
	}
	// 全局 ITN=true 时不拒绝加载，仅在缺文件时返回 ErrModelNotFound。
	_, err := p.Load(context.Background(), speech.ModelSpec{ID: XASRZipformerModelID, Path: t.TempDir(), Options: map[string]string{"itn": "true", "language": "zh"}})
	if !errors.Is(err, speech.ErrModelNotFound) {
		t.Fatalf("missing files: %v", err)
	}
}

func TestXASRZipformerRequiredFiles(t *testing.T) {
	names := []string{"encoder-epoch-99-avg-1.int8.onnx", "decoder-epoch-99-avg-1.onnx", "joiner-epoch-99-avg-1.int8.onnx", "tokens.txt"}
	for _, missing := range names {
		t.Run(missing, func(t *testing.T) {
			dir := t.TempDir()
			for _, name := range names {
				if name != missing {
					if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if _, err := resolveXASRZipformerFiles(dir); !errors.Is(err, speech.ErrModelNotFound) {
				t.Fatalf("missing %s: %v", missing, err)
			}
		})
	}
}

func TestXASRZipformerNativeIntegration(t *testing.T) {
	dir, wav := os.Getenv("VOXKITE_X_ASR_DIR"), os.Getenv("VOXKITE_X_ASR_WAV")
	if dir == "" || wav == "" {
		t.Skip("VOXKITE_X_ASR_DIR and VOXKITE_X_ASR_WAV required")
	}
	p := NewProvider(Options{ITN: true, Warmup: true})
	m, err := p.Load(context.Background(), speech.ModelSpec{ID: XASRZipformerModelID, Path: dir})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	result, err := m.Decode(context.Background(), readFixture(t, wav), asr.DecodeOptions{Language: "auto", ITN: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("text: %q", result.Text)
	if result.Text == "" || !strings.ContainsAny(result.Text, "，。！？,.") {
		t.Fatalf("expected punctuated transcript, got: %q", result.Text)
	}
	if _, err := m.Decode(context.Background(), speech.AudioBuffer{}, asr.DecodeOptions{Language: "ja"}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("unsupported language: %v", err)
	}
}
