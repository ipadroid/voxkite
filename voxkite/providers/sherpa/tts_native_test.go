//go:build native

package sherpa

import (
	"context"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestNativeProviderValidation(t *testing.T) {
	p := NewTTSProvider(TTSOptions{})
	if p.Name() != ProviderName {
		t.Fatal("name")
	}
	m := &kokoroModel{}
	_, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("got %v", err)
	}
}

func TestNativeStream(t *testing.T) {
	samples := make([]float32, 2501)
	for i := range samples {
		samples[i] = 0.5
	}
	pcm, err := audio.Float32ToPCM16(samples, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &kokoroStream{pcm: pcm}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = s.ReadFrame(ctx); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatal(err)
	}
	offset := 0
	for _, n := range []int{2400, 101} {
		f, err := s.ReadFrame(context.Background())
		if err != nil || len(f.Data) != n*2 || f.Format != kokoroFormat || f.StartSample != int64(offset) {
			t.Fatalf("frame=%+v err=%v", f, err)
		}
		offset += n
		if f.Data[0] != 0 || f.Data[1] != 64 {
			t.Fatal("PCM data")
		}
	}
	if _, err = s.ReadFrame(context.Background()); err != io.EOF {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNativeRejects(t *testing.T) {
	m := &kokoroModel{}
	good := speech.SynthesizeRequest{Voice: "af_maple", Format: kokoroFormat}
	cases := []struct {
		req  speech.SynthesizeRequest
		code speech.Code
	}{
		{speech.SynthesizeRequest{Voice: "AF_MAPLE", Format: kokoroFormat}, speech.CodeUnsupported},
		{speech.SynthesizeRequest{Voice: "af_maple"}, speech.CodeUnsupported},
		{speech.SynthesizeRequest{Voice: "af_maple", Format: kokoroFormat, Speed: math.NaN()}, speech.CodeInvalidArgument},
		{speech.SynthesizeRequest{Voice: "af_maple", Format: kokoroFormat, Speed: 2.1}, speech.CodeInvalidArgument},
		{speech.SynthesizeRequest{Voice: "af_maple", Format: kokoroFormat, Text: strings.Repeat("x", 2049)}, speech.CodeResourceExhausted},
	}
	for _, c := range cases {
		if _, err := m.Synthesize(context.Background(), c.req); speech.CodeOf(err) != c.code {
			t.Fatalf("got %v want %s", err, c.code)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := m.Synthesize(ctx, good); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatal(err)
	}
}

func TestNativeRealSynthesis(t *testing.T) {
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
	m, err := NewTTSProvider(TTSOptions{}).Load(context.Background(), speech.ModelSpec{ID: KokoroModelID, Path: path})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	})
	synthesize := func(text, voice string, speed float64) speech.AudioStream {
		t.Helper()
		s, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{Text: text, Voice: voice, Speed: speed, Format: kokoroFormat})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
		return s
	}
	countSamples := func(s speech.AudioStream) int {
		t.Helper()
		n := 0
		nonzero := false
		for {
			f, err := s.ReadFrame(context.Background())
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
			if f.Format != kokoroFormat || f.StartSample != int64(n) || len(f.Data) == 0 || len(f.Data)%2 != 0 || len(f.Data) > frameSamples*2 {
				t.Fatal("invalid frame")
			}
			for _, b := range f.Data {
				if b != 0 {
					nonzero = true
				}
			}
			n += len(f.Data) / 2
		}
		if n == 0 || !nonzero {
			t.Fatal("empty audio")
		}
		return n
	}
	normal := countSamples(synthesize("Hello world.", "af_maple", 0))
	fast := countSamples(synthesize("Hello world.", "af_maple", 1.5))
	if fast >= normal {
		t.Fatalf("speed: normal=%d fast=%d", normal, fast)
	}
	zh := synthesize("你好世界。", "zf_001", 1)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	countSamples(zh)
}

func TestNativeLexiconAndClosedModel(t *testing.T) {
	m := &kokoroModel{lex: textLexicon(t), h: &kokoroHandle{}}
	req := speech.SynthesizeRequest{Voice: "af_maple", Format: kokoroFormat, Text: "hello unknown"}
	if s, err := m.Synthesize(context.Background(), req); s != nil || speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("%v %v", s, err)
	}
	req.Text = strings.Repeat("hello ", 129)
	if s, err := m.Synthesize(context.Background(), req); s != nil || speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("%v %v", s, err)
	}
	req.Text = "hello"
	if s, err := m.Synthesize(context.Background(), req); s != nil || speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("%v %v", s, err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}
