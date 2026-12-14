package benchmarks

import (
	"context"
	"fmt"
	"time"

	vclock "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/observability"
)

func sampleProcessWorkload(ctx context.Context, stats observability.ProcStats, interval time.Duration, clk vclock.Clock, work func(context.Context) error) (processResources, int, error) {
	var zero processResources
	if ctx == nil || isNilResource(stats) || isNilResource(clk) || work == nil || interval <= 0 {
		return zero, 0, fmt.Errorf("invalid workload sampling arguments")
	}
	if err := ctx.Err(); err != nil {
		return zero, 0, err
	}
	first, err := stats.Sample()
	if err != nil {
		return zero, 0, fmt.Errorf("baseline sample: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return zero, 0, err
	}
	if first.RSSBytes < 0 || first.CPUTime < 0 {
		return zero, 0, fmt.Errorf("negative baseline reading")
	}
	workCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- work(workCtx) }()
	timer := clk.NewTimer(interval)
	defer timer.Stop()
	last := first
	result := processResources{peakRSSBytes: first.RSSBytes}
	count := 0
	sample := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		v, err := stats.Sample()
		if err != nil {
			return fmt.Errorf("sample process: %w", err)
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if v.RSSBytes < 0 || v.CPUTime < 0 || !v.At.After(last.At) || v.CPUTime < last.CPUTime {
			return fmt.Errorf("invalid or non-monotonic process reading")
		}
		last = v
		if v.RSSBytes > result.peakRSSBytes {
			result.peakRSSBytes = v.RSSBytes
		}
		return nil
	}
	fail := func(err error) (processResources, int, error) { cancel(); <-done; return zero, 0, err }
	for {
		select {
		case <-ctx.Done():
			return fail(ctx.Err())
		case err := <-done:
			if err != nil {
				return zero, 0, fmt.Errorf("workload: %w", err)
			}
			if err = sample(); err != nil {
				return zero, 0, err
			}
			result.steadyRSSBytes = last.RSSBytes
			result.cpuPercent = float64(last.CPUTime-first.CPUTime) / float64(last.At.Sub(first.At)) * 100
			return result, count, nil
		case <-timer.C():
			if err := sample(); err != nil {
				return fail(err)
			}
			count++
			timer.Reset(interval)
		}
	}
}
