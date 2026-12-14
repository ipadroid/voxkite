//go:build native

package benchmarks

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"testing"
	"time"

	vclock "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/observability"
)

func TestCollectEmbeddedActiveResources(t *testing.T) {
	if os.Getenv("VOXKITE_BENCH_ACTIVE_RESOURCES") != "1" {
		t.Skip("set VOXKITE_BENCH_ACTIVE_RESOURCES=1 to enable active resource collection")
	}
	report := os.Getenv("VOXKITE_BENCH_WARM_REPORT") == "1"
	if report && !warmReportSupported() {
		t.Skip("warm report requires macOS amd64")
	}
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("ps unavailable")
	}
	fixture := newSessionFixture(t)
	if _, err := fixture.measure(); err != nil {
		t.Fatalf("warmup session: %s", fixture.safeError(err))
	}
	elapsed, calls := fixture.observer.consume()
	if calls < 1 || elapsed <= 0 {
		t.Fatal("warmup has no valid native decode")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 7*time.Minute)
	defer cancel()
	completed := 0
	resources, count, err := sampleProcessWorkload(ctx, observability.NewSelfProcStats(), 150*time.Millisecond, vclock.New(), func(ctx context.Context) error {
		for i := 0; i < 3; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			finish, err := fixture.measure()
			if err != nil {
				return fmt.Errorf("session %d: %w", i+1, err)
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			elapsed, calls := fixture.observer.consume()
			if finish < 0 || calls < 1 || elapsed <= 0 {
				return fmt.Errorf("session %d has invalid completion or decode", i+1)
			}
			completed++
		}
		return nil
	})
	if err != nil {
		t.Fatalf("active collection: %s", fixture.safeError(err))
	}
	if completed != 3 || count < 1 {
		t.Fatalf("completed=%d periodic_samples=%d", completed, count)
	}
	t.Logf("completed_sessions=%d periodic_samples=%d peak_rss_bytes=%d post_rss_bytes=%d cpu_pct=%g", completed, count, resources.peakRSSBytes, resources.steadyRSSBytes, resources.cpuPercent)
	if report {
		samples := []benchmarkSample{{metric: "sampled_workload_peak_rss_bytes", warm: true, value: float64(resources.peakRSSBytes)}, {metric: "post_workload_rss_bytes", warm: true, value: float64(resources.steadyRSSBytes)}, {metric: "workload_cpu_pct", warm: true, value: resources.cpuPercent}}
		line, err := warmReport(samples, fixture.duration, sessionASRThreads)
		if err != nil {
			t.Fatalf("warm report: %v", err)
		}
		t.Logf("benchmark_run=%s", line)
	}
}
