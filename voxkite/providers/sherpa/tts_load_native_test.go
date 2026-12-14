//go:build native

package sherpa

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestKokoroLoadValidation(t *testing.T) {
	files := []string{"model.int8.onnx", "voices.bin", "tokens.txt", "lexicon-us-en.txt", "lexicon-zh.txt"}
	check := func(t *testing.T, ctx context.Context, spec speech.ModelSpec, want speech.Code) {
		t.Helper()
		h, err := loadKokoro(ctx, spec, TTSOptions{})
		if h != nil || speech.CodeOf(err) != want {
			t.Fatalf("handle=%v error=%v code=%s, want %s", h, err, speech.CodeOf(err), want)
		}
		if strings.Contains(err.Error(), spec.Path) && spec.Path != "" {
			t.Fatal("error leaks model path")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	check(t, ctx, speech.ModelSpec{Path: "/private/missing"}, speech.CodeCanceled)
	check(t, context.Background(), speech.ModelSpec{ID: "wrong", Path: "/private/missing"}, speech.CodeModelNotFound)
	check(t, context.Background(), speech.ModelSpec{Path: filepath.Join(t.TempDir(), "models,kokoro")}, speech.CodeInvalidArgument)
	check(t, context.Background(), speech.ModelSpec{Path: filepath.Join(t.TempDir(), "missing")}, speech.CodeModelNotFound)
	root := t.TempDir()
	check(t, context.Background(), speech.ModelSpec{Path: root}, speech.CodeModelNotFound)
	for _, name := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range files {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(root, name)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			check(t, context.Background(), speech.ModelSpec{Path: root}, speech.CodeModelNotFound)
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			check(t, context.Background(), speech.ModelSpec{Path: root}, speech.CodeModelNotReady)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0700); err != nil {
				t.Fatal(err)
			}
			check(t, context.Background(), speech.ModelSpec{Path: root}, speech.CodeModelNotReady)
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("x"), 0600); err != nil {
				t.Fatal(err)
			}
		})
	}
	check(t, context.Background(), speech.ModelSpec{Path: filepath.Join(root, files[0])}, speech.CodeModelNotReady)
}

func TestKokoroLoadRealCache(t *testing.T) {
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		t.Skip("VOXKITE_MODEL_CACHE is not set; real model unavailable")
	}
	path := filepath.Join(root, KokoroModelID)
	if _, err := os.Stat(path); os.IsNotExist(err) {
		t.Skip("Kokoro model cache unavailable")
	} else if err != nil {
		t.Fatal(err)
	}
	h, err := loadKokoro(context.Background(), speech.ModelSpec{ID: KokoroModelID, Path: path, Options: map[string]string{"ignored": "value"}}, TTSOptions{NumThreads: -1})
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	if h.tts == nil || h.tts.SampleRate() != KokoroSampleRate || h.tts.NumSpeakers() != len(kokoroVoiceNames) {
		h.mu.Unlock()
		h.Close()
		t.Fatal("native metadata mismatch")
	}
	t.Logf("sample rate=%d speakers=%d", h.tts.SampleRate(), h.tts.NumSpeakers())
	h.mu.Unlock()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); h.Close() }()
	}
	wg.Wait()
	h.Close()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tts != nil {
		t.Fatal("handle remains open")
	}
}

func TestKokoroFP32Weights(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"model.onnx", "voices.bin", "tokens.txt", "lexicon-us-en.txt", "lexicon-zh.txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	spec := speech.ModelSpec{ID: "kokoro-multi-lang-v1_1", Path: dir, Options: map[string]string{"kokoro_weights": "model.onnx"}}
	paths, err := checkKokoroFiles(context.Background(), spec)
	if err != nil || paths[0] != filepath.Join(dir, "model.onnx") {
		t.Fatalf("paths=%v error=%v", paths, err)
	}
	spec.ID = KokoroModelID
	if _, err := checkKokoroFiles(context.Background(), spec); err == nil {
		t.Fatal("INT8 accepted FP32 weights")
	}
}
