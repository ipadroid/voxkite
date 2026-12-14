//go:build native

package embedded

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

type nativeCountingProvider struct {
	tts.TTSProvider
	loads, closes atomic.Int32
}

func (p *nativeCountingProvider) Load(ctx context.Context, spec speech.ModelSpec) (tts.TTSModel, error) {
	p.loads.Add(1)
	m, err := p.TTSProvider.Load(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &nativeCountingModel{TTSModel: m, provider: p}, nil
}

type nativeCountingModel struct {
	tts.TTSModel
	provider *nativeCountingProvider
}

func (m *nativeCountingModel) Close() error { m.provider.closes.Add(1); return m.TTSModel.Close() }

func TestNativeEmbeddedSynthesize(t *testing.T) {
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		t.Skip("VOXKITE_MODEL_CACHE is not set; real model unavailable")
	}
	path := filepath.Join(root, sherpa.KokoroModelID)
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		t.Skip("Kokoro model cache unavailable")
	}
	if err != nil {
		t.Fatal("cannot inspect model cache")
	}
	if !info.IsDir() {
		t.Fatal("Kokoro cache is not a directory")
	}
	p := &nativeCountingProvider{TTSProvider: sherpa.NewTTSProvider(sherpa.TTSOptions{})}
	r := newTestRuntime(t, func(o *Options) {
		o.TTS = p
		o.Config.TTS.Enabled = true
		o.Config.TTS.Provider = "sherpa"
		o.Config.TTS.Model = sherpa.KokoroModelID
		resolver := testResolver()
		resolver.Specs[sherpa.KokoroModelID] = speech.ModelSpec{ID: sherpa.KokoroModelID, Version: "v1", Path: path}
		o.Resolver = resolver
	})
	ctx := context.Background()
	format := speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 24000, Channels: 1}
	request := func(text, voice, model string) speech.SynthesizeRequest {
		return speech.SynthesizeRequest{Text: text, Voice: voice, Model: model, Format: format}
	}
	synth := func(req speech.SynthesizeRequest) speech.AudioStream {
		t.Helper()
		s, err := r.Synthesize(ctx, req)
		if err != nil {
			t.Fatalf("Synthesize failed (code %s)", speech.CodeOf(err))
		}
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error("stream close failed")
			}
		})
		return s
	}
	status := func(refs int) {
		t.Helper()
		s, err := r.ModelStatus(ctx, sherpa.KokoroModelID)
		if err != nil || s.RefCount != refs || s.LoadedAt.IsZero() {
			t.Fatalf("model status: refs=%d loaded=%t err=%v", s.RefCount, !s.LoadedAt.IsZero(), err)
		}
	}
	read := func(s speech.AudioStream) {
		t.Helper()
		if s.Format() != format {
			t.Fatal("unexpected stream format")
		}
		n, nonzero := 0, false
		for {
			f, err := s.ReadFrame(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal("frame read failed")
			}
			if f.Format != format || f.StartSample != int64(n) || len(f.Data) == 0 || len(f.Data)%2 != 0 {
				t.Fatal("invalid audio frame")
			}
			for _, b := range f.Data {
				if b != 0 {
					nonzero = true
				}
			}
			n += len(f.Data) / 2
		}
		if n == 0 || !nonzero {
			t.Fatal("empty or silent audio")
		}
	}
	en := synth(request("Hello world.", "af_maple", ""))
	status(1)
	if err := r.UnloadModel(ctx, sherpa.KokoroModelID); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("active unload code = %s", speech.CodeOf(err))
	}
	read(en)
	if err := en.Close(); err != nil {
		t.Fatal("stream close failed")
	}
	status(0)
	zh := synth(request("你好世界。", "zf_001", sherpa.KokoroModelID))
	status(1)
	read(zh)
	if err := zh.Close(); err != nil {
		t.Fatal("stream close failed")
	}
	status(0)
	if p.loads.Load() != 1 {
		t.Fatalf("loads = %d, want 1", p.loads.Load())
	}
	for _, tc := range []struct {
		req  speech.SynthesizeRequest
		code speech.Code
	}{
		{request("Hello world.", "unsupported", ""), speech.CodeUnsupported},
		{request("hello qzxqzxqzxqzx", "af_maple", ""), speech.CodeInvalidArgument},
	} {
		s, err := r.Synthesize(ctx, tc.req)
		if s != nil {
			_ = s.Close()
			t.Fatal("unexpected stream")
		}
		if speech.CodeOf(err) != tc.code {
			t.Fatalf("rejection code = %s, want %s", speech.CodeOf(err), tc.code)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if s, err := r.Synthesize(canceled, request("Hello world.", "af_maple", "")); s != nil || !(errors.Is(err, context.Canceled) || speech.CodeOf(err) == speech.CodeCanceled) {
		t.Fatal("canceled synthesis was not rejected")
	}
	status(0)
	if err := r.UnloadModel(ctx, sherpa.KokoroModelID); err != nil {
		t.Fatal("idle unload failed")
	}
	if p.closes.Load() != 1 {
		t.Fatalf("model closes = %d, want 1", p.closes.Load())
	}
	outstanding := synth(request("Hello world.", "af_maple", ""))
	status(1)
	if err := r.Close(); err != nil {
		t.Fatal("runtime close failed")
	}
	if p.loads.Load() != 2 || p.closes.Load() != 2 {
		t.Fatalf("loads=%d closes=%d", p.loads.Load(), p.closes.Load())
	}
	if _, err := outstanding.ReadFrame(ctx); !errors.Is(err, io.EOF) {
		t.Fatal("runtime did not close outstanding stream")
	}
}
