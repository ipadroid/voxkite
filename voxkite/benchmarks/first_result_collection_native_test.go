//go:build native

package benchmarks

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
)

func TestFirstResultCollectionSamples(t *testing.T) {
	cold, warm := 0, 0
	measureCold := func() (time.Duration, error) {
		cold++
		return time.Duration(cold) * time.Millisecond, nil
	}
	measureWarm := func() (time.Duration, error) {
		if cold != 2 {
			t.Fatalf("warm measurement began after %d cold measurements, want 2", cold)
		}
		warm++
		return time.Duration(warm+10) * time.Millisecond, nil
	}
	got, err := collectFirstResults(2, measureCold, measureWarm)
	want := []benchmarkSample{
		{metric: "first_result_ms", value: 1},
		{metric: "first_result_ms", value: 2},
		{metric: "first_result_ms", warm: true, value: 11},
		{metric: "first_result_ms", warm: true, value: 12},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
}

func TestFirstResultCollectionFailure(t *testing.T) {
	for _, fail := range []int{1, 3} {
		calls := 0
		measure := func() (time.Duration, error) {
			calls++
			if calls == fail {
				return 0, errors.New("failure")
			}
			return time.Millisecond, nil
		}
		got, err := collectFirstResults(2, measure, measure)
		if err == nil || got != nil {
			t.Fatalf("failure %d: got %v, %v", fail, got, err)
		}
	}
}

func collectFirstResults(n int, cold, warm func() (time.Duration, error)) ([]benchmarkSample, error) {
	if n < 1 || n > 200 {
		return nil, errors.New("invalid sample count")
	}
	samples := make([]benchmarkSample, 0, 2*n)
	for _, state := range []struct {
		warm    bool
		measure func() (time.Duration, error)
	}{{false, cold}, {true, warm}} {
		for i := 0; i < n; i++ {
			duration, err := state.measure()
			if err != nil {
				return nil, err
			}
			if duration < 0 {
				return nil, errors.New("invalid duration")
			}
			samples = append(samples, benchmarkSample{metric: "first_result_ms", warm: state.warm, value: float64(duration) / float64(time.Millisecond)})
		}
	}
	return samples, nil
}

func TestCollectSenseVoiceFirstResult(t *testing.T) {
	raw, enabled := os.LookupEnv("VOXKITE_BENCH_FIRST_RESULT_SAMPLES")
	if !enabled {
		t.Skip("set VOXKITE_BENCH_FIRST_RESULT_SAMPLES to enable first-result collection")
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			t.Fatal("VOXKITE_BENCH_FIRST_RESULT_SAMPLES must be a decimal integer from 1 to 200")
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 200 {
		t.Fatal("VOXKITE_BENCH_FIRST_RESULT_SAMPLES must be a decimal integer from 1 to 200")
	}
	report := os.Getenv("VOXKITE_BENCH_WARM_REPORT") == "1"
	if report && !warmReportSupported() {
		t.Skip("warm report requires macOS amd64")
	}
	dir, buf := checkedFirstResultFixture(t)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal("cannot locate test executable")
	}
	var model asr.ASRModel
	defer func() {
		if model != nil {
			if err := model.Close(); err != nil {
				t.Error("failed to close model")
			}
		}
	}()
	measure := func() (time.Duration, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_, sample, err := MeasureDecode(ctx, model, buf, asr.DecodeOptions{})
		if err == nil {
			err = ctx.Err()
		}
		return sample.DecodeDuration, err
	}
	measureCold := func() (time.Duration, error) {
		return measureColdFirstResult(context.Background(), executable, dir)
	}
	measureWarm := func() (time.Duration, error) {
		// Keep the warm model out of the parent process during cold samples.
		if model == nil {
			loaded, err := loadFirstResultModel(context.Background(), dir)
			if err != nil {
				return 0, errors.New("failed to load and warm SenseVoice")
			}
			model = loaded
			if _, err := measure(); err != nil {
				return 0, errors.New("warmup decode failed")
			}
		}
		return measure()
	}
	samples, err := collectFirstResults(n, measureCold, measureWarm)
	if err != nil {
		t.Fatal("first-result collection failed")
	}
	closeErr := model.Close()
	model = nil
	if closeErr != nil {
		t.Fatal("failed to close model")
	}
	summaries, err := summarizeMetrics(samples)
	if err != nil {
		t.Fatal(err)
	}
	var line string
	if report {
		line, err = warmReport(samples, buf.Duration(), 1)
		if err != nil {
			t.Fatal("first-result report failed")
		}
	}
	for _, s := range summaries {
		t.Logf("metric=%s warm=%t count=%d min=%g p50=%g p95=%g max=%g audio_ms=%g", s.metric, s.warm, s.count, s.min, s.p50, s.p95, s.max, float64(buf.Duration())/float64(time.Millisecond))
	}
	if report {
		t.Logf("benchmark_run=%s", line)
	}
}

func TestColdFirstResultProcessFailures(t *testing.T) {
	for _, tc := range []struct{ name, script string }{
		{"bad marker", "printf bad >&3"},
		{"failure after marker", "printf VOXKITE_FIRST_RESULT_OK >&3; exit 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "helper")
			if err := os.WriteFile(path, []byte("#!/bin/sh\n"+tc.script+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
			duration, err := measureColdFirstResult(context.Background(), path, "")
			if err == nil || duration != 0 {
				t.Fatalf("got %v, %v", duration, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	duration, err := measureColdFirstResult(ctx, os.Args[0], "")
	if err == nil || duration != 0 {
		t.Fatalf("canceled: got %v, %v", duration, err)
	}
}
