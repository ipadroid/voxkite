//go:build native

package benchmarks

import (
	"context"
	"errors"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

func TestFiveSecondAudio(t *testing.T) {
	samples := make([]float32, 80001)
	for i := range samples {
		samples[i] = float32(i)
	}
	original := append([]float32(nil), samples...)
	buf := speech.AudioBuffer{Format: speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1}, Samples: samples}
	got, err := fiveSecondAudio(buf)
	if err != nil || len(got.Samples) != 80000 || !reflect.DeepEqual(got.Samples, original[:80000]) || !reflect.DeepEqual(buf.Samples, original) {
		t.Fatalf("incorrect crop: length=%d err=%v", len(got.Samples), err)
	}
	for _, bad := range []speech.AudioBuffer{
		{Format: buf.Format, Samples: samples[:79999]},
		{Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 1}, Samples: samples},
		{Format: speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 8000, Channels: 1}, Samples: samples},
		{Format: speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 2}, Samples: samples},
	} {
		if _, err := fiveSecondAudio(bad); err == nil {
			t.Errorf("accepted invalid buffer: %+v", bad.Format)
		}
	}
}

func TestFiveSecondThreads(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		set   bool
		want  int
		valid bool
	}{
		{"", false, 1, true}, {"1", true, 1, true}, {"2", true, 2, true}, {"4", true, 4, true},
		{"", true, 0, false}, {"01", true, 0, false}, {"3", true, 0, false}, {" 1", true, 0, false}, {"+1", true, 0, false},
	} {
		got, err := fiveSecondThreads(tc.raw, tc.set)
		if (err == nil) != tc.valid || got != tc.want {
			t.Errorf("%q set=%t: got %d, %v", tc.raw, tc.set, got, err)
		}
	}
}

func fiveSecondAudio(buf speech.AudioBuffer) (speech.AudioBuffer, error) {
	if buf.Format != (speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1}) {
		return speech.AudioBuffer{}, errors.New("five-second input must be 16 kHz mono float32")
	}
	if len(buf.Samples) < 80000 {
		return speech.AudioBuffer{}, errors.New("five-second input has fewer than 80000 samples")
	}
	buf.Samples = buf.Samples[:80000:80000]
	return buf, nil
}

func fiveSecondThreads(raw string, set bool) (int, error) {
	if !set {
		return 1, nil
	}
	switch raw {
	case "1":
		return 1, nil
	case "2":
		return 2, nil
	case "4":
		return 4, nil
	}
	return 0, errors.New("VOXKITE_BENCH_DECODE_5S_THREADS must be 1, 2, or 4")
}

func TestCollectSenseVoiceWarmDecode5s(t *testing.T) {
	raw, enabled := os.LookupEnv("VOXKITE_BENCH_DECODE_5S_SAMPLES")
	if !enabled {
		t.Skip("set VOXKITE_BENCH_DECODE_5S_SAMPLES to enable five-second warm decode collection")
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			t.Fatal("VOXKITE_BENCH_DECODE_5S_SAMPLES must be a decimal integer from 1 to 200")
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 200 {
		t.Fatal("VOXKITE_BENCH_DECODE_5S_SAMPLES must be a decimal integer from 1 to 200")
	}
	rawThreads, set := os.LookupEnv("VOXKITE_BENCH_DECODE_5S_THREADS")
	threads, err := fiveSecondThreads(rawThreads, set)
	if err != nil {
		t.Fatal(err)
	}
	report := os.Getenv("VOXKITE_BENCH_WARM_REPORT") == "1"
	if report && !warmReportSupported() {
		t.Skip("warm report requires macOS amd64")
	}
	dir, buf := senseVoiceFixture(t)
	buf, err = fiveSecondAudio(buf)
	if err != nil {
		t.Fatal(err)
	}
	model, err := sherpa.NewProvider(sherpa.Options{NumThreads: threads, Device: "cpu"}).Load(context.Background(), speech.ModelSpec{ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: dir})
	if err != nil {
		t.Fatal("failed to load frozen SenseVoice model")
	}
	t.Cleanup(func() {
		if err := model.Close(); err != nil {
			t.Error("failed to close model")
		}
	})
	opts := asr.DecodeOptions{}
	warm := func(ctx context.Context) error {
		result, err := model.Decode(ctx, buf, opts)
		if err != nil {
			return err
		}
		if strings.TrimSpace(result.Text) == "" {
			return errors.New("empty transcription")
		}
		return nil
	}
	samples, err := collectWarmDecodes(context.Background(), n, warm, func(ctx context.Context) (DecodeSample, error) {
		result, sample, err := MeasureDecode(ctx, model, buf, opts)
		if err != nil {
			return DecodeSample{}, err
		}
		if strings.TrimSpace(result.Text) == "" {
			return DecodeSample{}, errors.New("empty transcription")
		}
		return sample, nil
	})
	if err != nil {
		t.Fatalf("decode collection failed: %s", strings.ReplaceAll(err.Error(), dir, "[ASR model]"))
	}
	summaries, err := summarizeMetrics(samples)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range summaries {
		t.Logf("metric=%s warm=%t count=%d min=%g p50=%g p95=%g max=%g audio_ms=%g", s.metric, s.warm, s.count, s.min, s.p50, s.p95, s.max, float64(buf.Duration())/float64(time.Millisecond))
	}
	if report {
		line, err := warmReport(samples, buf.Duration(), threads)
		if err != nil {
			t.Fatalf("warm report: %v", err)
		}
		t.Logf("benchmark_run=%s", line)
	}
}
