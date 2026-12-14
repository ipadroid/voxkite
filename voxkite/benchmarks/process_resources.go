package benchmarks

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"time"

	vclock "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/observability"
)

type processResources struct {
	peakRSSBytes   int64
	steadyRSSBytes int64
	cpuPercent     float64
}

// sampleProcessResources samples each fixed process sequentially in every round.
// RSS is a sum of readings from the same round, not an instantaneous snapshot.
// The caller must supply at most one sampler for each process.
func sampleProcessResources(ctx context.Context, stats []observability.ProcStats, rounds int, interval time.Duration, clk vclock.Clock) (processResources, error) {
	var zero processResources
	if ctx == nil || isNilResource(clk) || len(stats) == 0 || rounds < 2 || interval <= 0 {
		return zero, fmt.Errorf("invalid process sampling arguments")
	}
	seen := make(map[observability.ProcStats]struct{}, len(stats))
	for _, s := range stats {
		if isNilResource(s) {
			return zero, fmt.Errorf("invalid process sampler")
		}
		if !reflect.ValueOf(s).Comparable() {
			continue
		}
		if _, ok := seen[s]; ok {
			return zero, fmt.Errorf("duplicate process sampler")
		}
		seen[s] = struct{}{}
	}
	first := make([]observability.ProcSample, len(stats))
	previous := make([]observability.ProcSample, len(stats))
	var result processResources
	for round := 0; round < rounds; round++ {
		var rss int64
		for i, s := range stats {
			if err := ctx.Err(); err != nil {
				return zero, err
			}
			v, err := s.Sample()
			if err != nil {
				return zero, fmt.Errorf("sample process %d: %w", i, err)
			}
			if err := ctx.Err(); err != nil {
				return zero, err
			}
			if v.RSSBytes < 0 || v.CPUTime < 0 {
				return zero, fmt.Errorf("negative process reading %d", i)
			}
			if round == 0 {
				first[i] = v
			} else if !v.At.After(previous[i].At) || v.CPUTime < previous[i].CPUTime {
				return zero, fmt.Errorf("non-monotonic process reading %d", i)
			}
			if v.RSSBytes > math.MaxInt64-rss {
				return zero, fmt.Errorf("process RSS overflow")
			}
			rss += v.RSSBytes
			previous[i] = v
		}
		if rss > result.peakRSSBytes {
			result.peakRSSBytes = rss
		}
		result.steadyRSSBytes = rss
		if round < rounds-1 {
			if err := clk.Sleep(ctx, interval); err != nil {
				return zero, fmt.Errorf("sampling wait: %w", err)
			}
			if err := ctx.Err(); err != nil {
				return zero, err
			}
		}
	}
	for i, last := range previous {
		result.cpuPercent += float64(last.CPUTime-first[i].CPUTime) / float64(last.At.Sub(first[i].At)) * 100
	}
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	return result, nil
}

func isNilResource(v any) bool {
	if v == nil {
		return true
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		return r.IsNil()
	}
	return false
}

// idleCPUWindow is one long measurement window of the idle CPU usage.
type idleCPUWindow struct {
	// Index is the zero-based position of the window inside the run.
	Index int
	// Duration is the wall clock length of the window.
	Duration time.Duration
	// RawCPUPercent is the CPU usage of the measured process during the
	// window, in percent of one logical core.
	RawCPUPercent float64
	// NetCPUPercent is the raw CPU usage minus the calibrated self overhead
	// of the sampling loop, in percent of one logical core.
	NetCPUPercent float64
	// PeakRSSBytes is the highest resident set size observed in the window.
	PeakRSSBytes int64
}

// measureIdleCPUWindows measures the idle CPU usage of the calling process in
// long windows.
//
// The CPU time comes from cpu, which must not spawn a child process: a forked
// child charges its CPU time to the parent, so a sampler that forks charges
// its own overhead to the measured process. The resident set size comes from
// rss and is read once at the start and once at the end of a window, so the
// fork cost of that reading is amortized over the whole window.
//
// overheadPercent is the calibrated self overhead of the sampling loop in
// percent of one logical core. The net value of a window is the raw value
// minus that overhead and is floored at zero.
//
// Every window covers at least the requested window length.
func measureIdleCPUWindows(ctx context.Context, cpu observability.CPUTimeStats, rss observability.ProcStats, windows int, window time.Duration, interval time.Duration, overheadPercent float64, clk vclock.Clock) ([]idleCPUWindow, error) {
	if ctx == nil || isNilResource(clk) || isNilResource(cpu) || isNilResource(rss) || windows < 1 || window <= 0 || interval <= 0 {
		return nil, fmt.Errorf("invalid idle cpu sampling arguments")
	}
	if math.IsNaN(overheadPercent) || math.IsInf(overheadPercent, 0) || overheadPercent < 0 {
		return nil, fmt.Errorf("invalid idle cpu overhead")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	results := make([]idleCPUWindow, 0, windows)
	for index := 0; index < windows; index++ {
		result, err := measureIdleCPUWindow(ctx, cpu, rss, index, window, interval, overheadPercent, clk)
		if err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, nil
}

// measureIdleCPUWindow measures one idle CPU window.
func measureIdleCPUWindow(ctx context.Context, cpu observability.CPUTimeStats, rss observability.ProcStats, index int, window time.Duration, interval time.Duration, overheadPercent float64, clk vclock.Clock) (idleCPUWindow, error) {
	startRSS, err := rss.Sample()
	if err != nil {
		return idleCPUWindow{}, fmt.Errorf("sample resident set size: %w", err)
	}
	if startRSS.RSSBytes < 0 {
		return idleCPUWindow{}, fmt.Errorf("negative resident set size")
	}
	start, err := cpu.SampleCPUTime()
	if err != nil {
		return idleCPUWindow{}, fmt.Errorf("sample cpu time: %w", err)
	}
	if start.CPUTime < 0 {
		return idleCPUWindow{}, fmt.Errorf("negative cpu time")
	}
	deadline := clk.Now().Add(window)
	last := start
	for {
		if err := ctx.Err(); err != nil {
			return idleCPUWindow{}, err
		}
		remaining := deadline.Sub(clk.Now())
		if remaining <= 0 {
			break
		}
		wait := interval
		if remaining < wait {
			wait = remaining
		}
		if err := clk.Sleep(ctx, wait); err != nil {
			return idleCPUWindow{}, fmt.Errorf("idle window wait: %w", err)
		}
		sample, err := cpu.SampleCPUTime()
		if err != nil {
			return idleCPUWindow{}, fmt.Errorf("sample cpu time: %w", err)
		}
		if sample.CPUTime < last.CPUTime {
			return idleCPUWindow{}, fmt.Errorf("cpu time went backwards")
		}
		if !sample.At.After(last.At) {
			return idleCPUWindow{}, fmt.Errorf("cpu sample time did not advance")
		}
		last = sample
	}
	endRSS, err := rss.Sample()
	if err != nil {
		return idleCPUWindow{}, fmt.Errorf("sample resident set size: %w", err)
	}
	if endRSS.RSSBytes < 0 {
		return idleCPUWindow{}, fmt.Errorf("negative resident set size")
	}
	elapsed := last.At.Sub(start.At)
	if elapsed < window {
		return idleCPUWindow{}, fmt.Errorf("idle window covered %v, want at least %v", elapsed, window)
	}
	raw := float64(last.CPUTime-start.CPUTime) / float64(elapsed) * 100
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw < 0 {
		return idleCPUWindow{}, fmt.Errorf("invalid cpu percentage")
	}
	net := raw - overheadPercent
	if net < 0 {
		net = 0
	}
	peak := startRSS.RSSBytes
	if endRSS.RSSBytes > peak {
		peak = endRSS.RSSBytes
	}
	return idleCPUWindow{
		Index:         index,
		Duration:      elapsed,
		RawCPUPercent: raw,
		NetCPUPercent: net,
		PeakRSSBytes:  peak,
	}, nil
}
