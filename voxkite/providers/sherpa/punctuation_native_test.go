//go:build native

package sherpa

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
	native "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

type fakePunctBinding struct {
	addFunc func(string) string
	closed  int
}

func (f *fakePunctBinding) addPunct(text string) string {
	if f.addFunc != nil {
		return f.addFunc(text)
	}
	return text + "。"
}

func (f *fakePunctBinding) close() {
	f.closed++
}

func writeFakePunctModel(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, PunctuationModelFile)
	if err := os.WriteFile(path, []byte("onnx-stub"), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestPunctuationNativeValidationAndLifecycle(t *testing.T) {
	dir := writeFakePunctModel(t)
	openCalls := 0
	var lastCfg *native.OfflinePunctuationConfig
	binding := &fakePunctBinding{
		addFunc: func(s string) string { return s + "。" },
	}
	p := &PunctuationProvider{
		opts: PunctuationOptions{NumThreads: 2},
		open: func(_ context.Context, cfg *native.OfflinePunctuationConfig) (punctNativeBinding, error) {
			openCalls++
			lastCfg = cfg
			return binding, nil
		},
	}

	t.Run("rejects empty or wrong model id or version before native open", func(t *testing.T) {
		if _, err := p.Load(context.Background(), speech.ModelSpec{ID: "", Version: PunctuationModelVersion, Path: dir}); !errors.Is(err, speech.ErrModelNotFound) {
			t.Fatalf("empty id err = %v, want ErrModelNotFound", err)
		}
		if _, err := p.Load(context.Background(), speech.ModelSpec{ID: PunctuationModelID, Version: "", Path: dir}); !errors.Is(err, speech.ErrModelNotFound) {
			t.Fatalf("empty version err = %v, want ErrModelNotFound", err)
		}
		if _, err := p.Load(context.Background(), speech.ModelSpec{ID: "other-punct", Version: PunctuationModelVersion, Path: dir}); !errors.Is(err, speech.ErrModelNotFound) {
			t.Fatalf("wrong id err = %v, want ErrModelNotFound", err)
		}
		if _, err := p.Load(context.Background(), speech.ModelSpec{ID: PunctuationModelID, Version: "2024-01-01", Path: dir}); !errors.Is(err, speech.ErrModelNotFound) {
			t.Fatalf("wrong version err = %v, want ErrModelNotFound", err)
		}
		if openCalls != 0 {
			t.Fatalf("open called %d times on invalid spec", openCalls)
		}
	})

	t.Run("rejects missing or empty model file without leaking dir", func(t *testing.T) {
		emptyDir := t.TempDir()
		if _, err := p.Load(context.Background(), speech.ModelSpec{ID: PunctuationModelID, Version: PunctuationModelVersion, Path: emptyDir}); !errors.Is(err, speech.ErrModelNotFound) || strings.Contains(err.Error(), emptyDir) {
			t.Fatalf("missing file err = %v", err)
		}
		zeroFile := filepath.Join(emptyDir, PunctuationModelFile)
		if err := os.WriteFile(zeroFile, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := p.Load(context.Background(), speech.ModelSpec{ID: PunctuationModelID, Version: PunctuationModelVersion, Path: emptyDir}); !errors.Is(err, speech.ErrModelNotReady) {
			t.Fatalf("empty file err = %v, want ErrModelNotReady", err)
		}
		if openCalls != 0 {
			t.Fatalf("open called %d times on missing/empty file", openCalls)
		}
	})

	t.Run("loads configures CtTransformer and runs AddPunct and idempotent Close", func(t *testing.T) {
		m, err := p.Load(context.Background(), speech.ModelSpec{
			ID:      PunctuationModelID,
			Version: PunctuationModelVersion,
			Path:    dir,
		})
		if err != nil {
			t.Fatal(err)
		}
		if openCalls != 1 {
			t.Fatalf("openCalls = %d, want 1", openCalls)
		}
		if lastCfg == nil || lastCfg.Model.CtTransformer != filepath.Join(dir, PunctuationModelFile) || lastCfg.Model.NumThreads != 2 || lastCfg.Model.Provider != "cpu" {
			t.Fatalf("unexpected native config: %+v", lastCfg)
		}
		out, err := m.AddPunct(context.Background(), "你好世界")
		if err != nil || out != "你好世界。" {
			t.Fatalf("AddPunct() = %q, %v", out, err)
		}
		if _, err := m.AddPunct(context.Background(), "   "); !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatalf("empty AddPunct err = %v, want ErrInvalidArgument", err)
		}
		if _, err := m.AddPunct(context.Background(), strings.Repeat("字", speech.MaxPunctuationRunes+1)); !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatalf("oversized AddPunct err = %v, want ErrInvalidArgument", err)
		}
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		if err := m.Close(); err != nil {
			t.Fatal(err)
		}
		if binding.closed != 1 {
			t.Fatalf("binding.closed = %d, want 1", binding.closed)
		}
		if _, err := m.AddPunct(context.Background(), "你好"); !errors.Is(err, speech.ErrModelNotReady) {
			t.Fatalf("AddPunct after Close err = %v, want ErrModelNotReady", err)
		}
	})
}

func TestPunctuationNativeModelSmoke(t *testing.T) {
	dir := strings.TrimSpace(os.Getenv("VOXKITE_PUNCT_MODEL_DIR"))
	if dir == "" {
		t.Skip("VOXKITE_PUNCT_MODEL_DIR not set; skipping native punctuation model smoke")
	}
	p := NewPunctuationProvider(PunctuationOptions{NumThreads: 1})
	m, err := p.Load(context.Background(), speech.ModelSpec{
		ID:      PunctuationModelID,
		Version: PunctuationModelVersion,
		Path:    dir,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	out, err := m.AddPunct(context.Background(), "今天天气不错我们去公园散步吧")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) == "" {
		t.Fatalf("AddPunct returned empty output")
	}
}
