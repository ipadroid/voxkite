//go:build native

package sherpa

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
	native "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// kokoroHandle owns the native instance. All native accesses and Close must
// hold mu, including accesses added by the synthesis implementation.
type kokoroHandle struct {
	mu  sync.Mutex
	tts *native.OfflineTts
}

func (h *kokoroHandle) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.tts != nil {
		native.DeleteOfflineTts(h.tts)
		h.tts = nil
	}
}

// loadKokoro ignores ModelSpec.Options, for which no Kokoro keys are defined.
func loadKokoro(ctx context.Context, spec speech.ModelSpec, opts TTSOptions) (*kokoroHandle, error) {
	paths, err := checkKokoroFiles(ctx, spec)
	if err != nil {
		return nil, err
	}
	return openKokoro(ctx, paths, opts)
}

func checkKokoroFiles(ctx context.Context, spec speech.ModelSpec) ([]string, error) {
	canceled := func() error { return speech.NewError(speech.CodeCanceled, "sherpa: the Kokoro load was canceled") }
	notReady := func() error {
		return speech.NewError(speech.CodeModelNotReady, "sherpa: the Kokoro model is not ready")
	}
	notFound := func() error {
		return speech.NewError(speech.CodeModelNotFound, "sherpa: the Kokoro model was not found")
	}
	if ctx.Err() != nil {
		return nil, canceled()
	}
	weights := "model.int8.onnx"
	if spec.ID != "" && spec.ID != KokoroModelID {
		weights = spec.Options["kokoro_weights"]
		if filepath.Base(weights) != weights || filepath.Ext(weights) != ".onnx" || strings.ContainsAny(weights, "\\,:\x00") {
			return nil, notFound()
		}
	}
	// The native API accepts the lexicon paths as a comma-separated list.
	if strings.ContainsRune(spec.Path, ',') {
		return nil, speech.NewError(speech.CodeInvalidArgument, "sherpa: the Kokoro model directory cannot contain a comma")
	}
	info, err := os.Stat(spec.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, notFound()
		}
		return nil, notReady()
	}
	if !info.IsDir() {
		return nil, notReady()
	}
	names := []string{weights, "voices.bin", "tokens.txt", "lexicon-us-en.txt", "lexicon-zh.txt"}
	paths := make([]string, len(names))
	for i, name := range names {
		paths[i] = filepath.Join(spec.Path, name)
		info, err := os.Stat(paths[i])
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, notFound()
			}
			return nil, notReady()
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, notReady()
		}
	}
	if ctx.Err() != nil {
		return nil, canceled()
	}
	return paths, nil
}

func openKokoro(ctx context.Context, paths []string, opts TTSOptions) (*kokoroHandle, error) {
	canceled := func() error { return speech.NewError(speech.CodeCanceled, "sherpa: the Kokoro load was canceled") }
	notReady := func() error {
		return speech.NewError(speech.CodeModelNotReady, "sherpa: the Kokoro model is not ready")
	}
	if ctx.Err() != nil {
		return nil, canceled()
	}
	threads := opts.NumThreads
	if threads < 1 {
		threads = 1
	}
	config := &native.OfflineTtsConfig{Model: native.OfflineTtsModelConfig{
		Kokoro:     native.OfflineTtsKokoroModelConfig{Model: paths[0], Voices: paths[1], Tokens: paths[2], Lexicon: paths[3] + "," + paths[4], LengthScale: 1},
		NumThreads: threads, Provider: "cpu",
	}, MaxNumSentences: 1}
	tts := native.NewOfflineTts(config)
	if ctx.Err() != nil {
		if tts != nil {
			native.DeleteOfflineTts(tts)
		}
		return nil, canceled()
	}
	if tts == nil {
		return nil, notReady()
	}
	if tts.SampleRate() != KokoroSampleRate || tts.NumSpeakers() != len(kokoroVoiceNames) {
		native.DeleteOfflineTts(tts)
		return nil, notReady()
	}
	if ctx.Err() != nil {
		native.DeleteOfflineTts(tts)
		return nil, canceled()
	}
	return &kokoroHandle{tts: tts}, nil
}
