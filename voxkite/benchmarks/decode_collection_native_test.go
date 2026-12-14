//go:build native

package benchmarks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

func TestWarmDecodeCollection(t *testing.T) {
	calls := 0
	warm := func(ctx context.Context) error {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing deadline")
		}
		return nil
	}
	measure := func(ctx context.Context) (DecodeSample, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Error("missing deadline")
		}
		return DecodeSample{DecodeDuration: time.Duration(calls) * time.Millisecond, RTFDecode: float64(calls) / 10}, nil
	}
	got, err := collectWarmDecodes(context.Background(), 3, warm, measure)
	if err != nil {
		t.Fatal(err)
	}
	want := []benchmarkSample{{metric: "decode_ms", warm: true, value: 2}, {metric: "rtf_decode", warm: true, value: .2}, {metric: "decode_ms", warm: true, value: 3}, {metric: "rtf_decode", warm: true, value: .3}, {metric: "decode_ms", warm: true, value: 4}, {metric: "rtf_decode", warm: true, value: .4}}
	if calls != 4 || len(got) != len(want) {
		t.Fatalf("calls=%d samples=%v", calls, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("sample %d: got %+v want %+v", i, got[i], want[i])
		}
	}
}

func TestWarmDecodeCollectionErrors(t *testing.T) {
	for _, fail := range []int{1, 3} {
		t.Run(fmt.Sprintf("failure_at_call_%d", fail), func(t *testing.T) {
			calls := 0
			warm := func(context.Context) error {
				calls++
				if calls == fail {
					return errors.New("failure")
				}
				return nil
			}
			measure := func(context.Context) (DecodeSample, error) {
				calls++
				if calls == fail {
					return DecodeSample{}, errors.New("failure")
				}
				return DecodeSample{DecodeDuration: time.Millisecond, RTFDecode: 1}, nil
			}
			got, err := collectWarmDecodes(context.Background(), 3, warm, measure)
			if err == nil || got != nil {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := collectWarmDecodes(ctx, 1, func(ctx context.Context) error { return ctx.Err() }, func(context.Context) (DecodeSample, error) {
		t.Error("unexpected measurement")
		return DecodeSample{}, nil
	})
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	calls := 0
	got, err = collectWarmDecodes(ctx2, 3, func(context.Context) error { return nil }, func(context.Context) (DecodeSample, error) {
		calls++
		if calls == 2 {
			cancel2()
		}
		return DecodeSample{DecodeDuration: time.Millisecond, RTFDecode: 1}, nil
	})
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("mid-collection cancellation: got %v, %v", got, err)
	}
}

func collectWarmDecodes(ctx context.Context, n int, warm func(context.Context) error, measure func(context.Context) (DecodeSample, error)) ([]benchmarkSample, error) {
	if n < 1 || n > 200 {
		return nil, errors.New("invalid decode count")
	}
	runWarm := func() error {
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if err := callCtx.Err(); err != nil {
			return err
		}
		if err := warm(callCtx); err != nil {
			return err
		}
		return callCtx.Err()
	}
	if err := runWarm(); err != nil {
		return nil, fmt.Errorf("warmup decode: %w", err)
	}
	samples := make([]benchmarkSample, 0, 2*n)
	for i := 0; i < n; i++ {
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		var sample DecodeSample
		err := callCtx.Err()
		if err == nil {
			sample, err = measure(callCtx)
		}
		if err == nil {
			err = callCtx.Err()
		}
		cancel()
		if err != nil {
			return nil, fmt.Errorf("measured decode %d: %w", i+1, err)
		}
		samples = append(samples,
			benchmarkSample{metric: "decode_ms", warm: true, value: float64(sample.DecodeDuration) / float64(time.Millisecond)},
			benchmarkSample{metric: "rtf_decode", warm: true, value: sample.RTFDecode},
		)
	}
	return samples, nil
}

func TestCollectSenseVoiceWarmDecode(t *testing.T) {
	raw, enabled := os.LookupEnv("VOXKITE_BENCH_DECODE_SAMPLES")
	if !enabled {
		t.Skip("set VOXKITE_BENCH_DECODE_SAMPLES to enable warm decode collection")
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			t.Fatal("VOXKITE_BENCH_DECODE_SAMPLES must be a decimal integer from 1 to 200")
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 200 {
		t.Fatal("VOXKITE_BENCH_DECODE_SAMPLES must be a decimal integer from 1 to 200")
	}
	report := os.Getenv("VOXKITE_BENCH_WARM_REPORT") == "1"
	if report && !warmReportSupported() {
		t.Skip("warm report requires macOS amd64")
	}
	dir, buf := senseVoiceFixture(t)
	model, err := sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"}).Load(context.Background(), speech.ModelSpec{ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: dir})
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
		_, err := model.Decode(ctx, buf, opts)
		return err
	}
	samples, err := collectWarmDecodes(context.Background(), n, warm, func(ctx context.Context) (DecodeSample, error) {
		_, sample, err := MeasureDecode(ctx, model, buf, opts)
		return sample, err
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
		line, err := warmReport(samples, buf.Duration(), 1)
		if err != nil {
			t.Fatalf("warm report: %v", err)
		}
		t.Logf("benchmark_run=%s", line)
	}
}
