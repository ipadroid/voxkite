//go:build native

package benchmarks

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

type fakeSessionObserver struct {
	elapsed time.Duration
	calls   int64
}

func (o *fakeSessionObserver) consume() (time.Duration, int64) {
	d, c := o.elapsed, o.calls
	o.elapsed, o.calls = 0, 0
	return d, c
}

func TestWarmSessionCollection(t *testing.T) {
	o := &fakeSessionObserver{elapsed: 99 * time.Second, calls: 1}
	i := 0
	measure := func() (time.Duration, error) {
		i++
		o.elapsed += time.Duration(i) * time.Second
		o.calls++
		return time.Duration(i) * time.Millisecond, nil
	}
	got, err := collectWarmSessions(3, 10*time.Second, measure, o)
	if err != nil {
		t.Fatal(err)
	}
	if i != 4 || len(got) != 6 {
		t.Fatalf("calls=%d samples=%v", i, got)
	}
	wantSamples := []benchmarkSample{
		{metric: "finish_ms", warm: true, value: 2}, {metric: "rtf_session", warm: true, value: .2},
		{metric: "finish_ms", warm: true, value: 3}, {metric: "rtf_session", warm: true, value: .3},
		{metric: "finish_ms", warm: true, value: 4}, {metric: "rtf_session", warm: true, value: .4},
	}
	for j := range wantSamples {
		if got[j] != wantSamples[j] {
			t.Fatalf("sample %d: got %+v want %+v", j, got[j], wantSamples[j])
		}
	}
	summaries, err := summarizeMetrics(got)
	if err != nil {
		t.Fatal(err)
	}
	want := []metricSummary{
		{metric: "finish_ms", warm: true, sampleSummary: sampleSummary{count: 3, min: 2, p50: 3, p95: 4, max: 4}},
		{metric: "rtf_session", warm: true, sampleSummary: sampleSummary{count: 3, min: .2, p50: .3, p95: .4, max: .4}},
	}
	for j := range want {
		if summaries[j] != want[j] {
			t.Fatalf("summary %d: got %+v want %+v", j, summaries[j], want[j])
		}
	}
}

func TestWarmSessionNegativeFinish(t *testing.T) {
	o := &fakeSessionObserver{}
	measure := func() (time.Duration, error) { o.elapsed, o.calls = time.Second, 1; return -time.Millisecond, nil }
	got, err := collectWarmSessions(1, time.Second, measure, o)
	if err == nil || got != nil {
		t.Fatalf("got %v, %v; want error and no results", got, err)
	}
}

func TestWarmSessionCollectionErrors(t *testing.T) {
	for _, tc := range []struct {
		name     string
		duration time.Duration
		failAt   int
		elapsed  time.Duration
		calls    int64
	}{
		{"warmup failure", time.Second, 1, time.Second, 1}, {"measurement failure", time.Second, 3, time.Second, 1},
		{"no decode", time.Second, 0, time.Second, 0}, {"invalid decode duration", time.Second, 0, 0, 1}, {"invalid audio duration", 0, 0, time.Second, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &fakeSessionObserver{}
			i := 0
			measure := func() (time.Duration, error) {
				i++
				if i == tc.failAt {
					return 0, errors.New("failed")
				}
				if i == 1 {
					o.elapsed, o.calls = time.Second, 1
				} else {
					o.elapsed, o.calls = tc.elapsed, tc.calls
				}
				return time.Millisecond, nil
			}
			got, err := collectWarmSessions(3, tc.duration, measure, o)
			if err == nil || got != nil {
				t.Fatalf("got %v, %v; want error and no results", got, err)
			}
		})
	}
}

type sessionObserver interface{ consume() (time.Duration, int64) }

func collectWarmSessions(n int, audioDuration time.Duration, measure func() (time.Duration, error), observer sessionObserver) ([]benchmarkSample, error) {
	if n < 1 || n > 200 || audioDuration <= 0 {
		return nil, errors.New("invalid session count or audio duration")
	}
	observer.consume()
	if _, err := measure(); err != nil {
		return nil, fmt.Errorf("warmup session: %w", err)
	}
	elapsed, calls := observer.consume()
	if calls < 1 || elapsed <= 0 {
		return nil, errors.New("warmup session has no valid native decode timing")
	}
	samples := make([]benchmarkSample, 0, 2*n)
	for i := 0; i < n; i++ {
		observer.consume()
		finish, err := measure()
		if err != nil {
			return nil, fmt.Errorf("measured session %d: %w", i+1, err)
		}
		elapsed, calls := observer.consume()
		if finish < 0 {
			return nil, fmt.Errorf("measured session %d has a negative Finish duration", i+1)
		}
		if calls < 1 || elapsed <= 0 {
			return nil, fmt.Errorf("measured session %d has no valid native decode timing", i+1)
		}
		samples = append(samples, benchmarkSample{metric: "finish_ms", warm: true, value: float64(finish) / float64(time.Millisecond)}, benchmarkSample{metric: "rtf_session", warm: true, value: float64(elapsed) / float64(audioDuration)})
	}
	return samples, nil
}

func TestCollectEmbeddedWarmSessions(t *testing.T) {
	raw, enabled := os.LookupEnv("VOXKITE_BENCH_WARM_SESSIONS")
	if !enabled {
		t.Skip("set VOXKITE_BENCH_WARM_SESSIONS to enable warm session collection")
	}
	for _, c := range raw {
		if c < '0' || c > '9' {
			t.Fatal("VOXKITE_BENCH_WARM_SESSIONS must be a decimal integer from 1 to 200")
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 200 {
		t.Fatal("VOXKITE_BENCH_WARM_SESSIONS must be a decimal integer from 1 to 200")
	}
	report := os.Getenv("VOXKITE_BENCH_WARM_REPORT") == "1"
	if report && !warmReportSupported() {
		t.Skip("warm report requires macOS amd64")
	}
	fixture := newSessionFixture(t)
	samples, err := collectWarmSessions(n, fixture.duration, fixture.measure, fixture.observer)
	if err != nil {
		t.Fatalf("session collection failed: %s", fixture.safeError(err))
	}
	if report {
		line, err := warmReport(samples, fixture.duration, sessionASRThreads)
		if err != nil {
			t.Fatalf("warm report: %v", err)
		}
		t.Logf("benchmark_run=%s", line)
		return
	}
	summaries, err := summarizeMetrics(samples)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range summaries {
		t.Logf("metric=%s warm=%t count=%d min=%g p50=%g p95=%g max=%g audio_ms=%g", s.metric, s.warm, s.count, s.min, s.p50, s.p95, s.max, float64(fixture.duration)/float64(time.Millisecond))
	}
}
