//go:build native

package benchmarks

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

func TestCopyProbeInput(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		set   bool
		want  int
		valid bool
	}{{"", false, 0, true}, {"2", true, 32000, true}, {"5", true, 80000, true}, {"", true, 0, false}, {"3", true, 0, false}} {
		got, err := copyProbeSamples(tc.raw, tc.set)
		if got != tc.want || (err == nil) != tc.valid {
			t.Errorf("parameter %q: %d %v", tc.raw, got, err)
		}
	}
	format := speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1}
	for _, tc := range []struct {
		buf   speech.AudioBuffer
		n     int
		valid bool
	}{{speech.AudioBuffer{Format: format, Samples: make([]float32, 80000)}, 32000, true}, {speech.AudioBuffer{Format: format, Samples: make([]float32, 31999)}, 32000, false}, {speech.AudioBuffer{Samples: make([]float32, 80000)}, 32000, false}} {
		got, err := copyProbeAudio(tc.buf, tc.n)
		if (err == nil) != tc.valid || (tc.valid && len(got.Samples) != tc.n) {
			t.Errorf("audio: %d %v", len(got.Samples), err)
		}
	}
}

func copyProbeSamples(raw string, set bool) (int, error) {
	if !set {
		return 0, nil
	}
	switch raw {
	case "2":
		return 32000, nil
	case "5":
		return 80000, nil
	}
	return 0, errors.New("VOXKITE_BENCH_COPY_SECONDS must be 2 or 5")
}

func copyProbeAudio(buf speech.AudioBuffer, n int) (speech.AudioBuffer, error) {
	if buf.Format != (speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1}) || n <= 0 || len(buf.Samples) < n {
		return speech.AudioBuffer{}, errors.New("input must contain the requested 16 kHz mono float32 samples")
	}
	buf.Samples = buf.Samples[:n:n]
	return buf, nil
}

func TestSenseVoiceCopyProbe(t *testing.T) {
	raw, set := os.LookupEnv("VOXKITE_BENCH_COPY_SECONDS")
	n, err := copyProbeSamples(raw, set)
	if err != nil {
		t.Fatal(err)
	}
	if !set {
		t.Skip("set VOXKITE_BENCH_COPY_SECONDS to 2 or 5 to enable native allocation probe")
	}
	dir, buf := senseVoiceFixture(t)
	buf, err = copyProbeAudio(buf, n)
	if err != nil {
		t.Fatal(err)
	}
	warm, err := copyProbeAudio(buf, 32000)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	model, err := sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"}).Load(ctx, speech.ModelSpec{ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: dir})
	if err != nil {
		t.Fatal("failed to load frozen SenseVoice model")
	}
	t.Cleanup(func() {
		if err := model.Close(); err != nil {
			t.Error("failed to close model")
		}
	})
	decode := func(input speech.AudioBuffer) {
		result, err := model.Decode(ctx, input, asr.DecodeOptions{})
		if err != nil {
			t.Fatal("native decode failed")
		}
		if strings.TrimSpace(result.Text) == "" {
			t.Fatal("native decode returned empty text")
		}
	}
	decode(warm)
	t.Logf("copy_probe_start samples=%d input_bytes=%d", n, n*4)
	decode(buf)
	t.Logf("copy_probe_end samples=%d input_bytes=%d", n, n*4)
}
