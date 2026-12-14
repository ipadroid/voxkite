//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package observability

import (
	"syscall"
	"testing"
	"time"
)

// cpuBurnSink keeps the busy loop from being optimized away.
var cpuBurnSink uint64

func TestSelfCPUTimeStatsReadsOwnCPU(t *testing.T) {
	stats := NewSelfCPUTimeStats()
	first, err := stats.SampleCPUTime()
	if err != nil {
		t.Fatalf("SampleCPUTime: %v", err)
	}
	if first.At.IsZero() {
		t.Fatal("expected a non-zero sample timestamp")
	}
	if first.CPUTime < 0 {
		t.Fatalf("CPUTime = %v, want >= 0", first.CPUTime)
	}
	deadline := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(deadline) {
		cpuBurnSink += uint64(time.Now().UnixNano())
	}
	second, err := stats.SampleCPUTime()
	if err != nil {
		t.Fatalf("SampleCPUTime: %v", err)
	}
	if second.CPUTime <= first.CPUTime {
		t.Fatalf("accumulated CPU time did not grow after burning CPU: %v then %v", first.CPUTime, second.CPUTime)
	}
	if !second.At.After(first.At) {
		t.Fatalf("sample time did not advance: %v then %v", first.At, second.At)
	}
}

func TestSelfCPUTimeStatsDoesNotFork(t *testing.T) {
	stats := NewSelfCPUTimeStats()
	var before, after syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &before); err != nil {
		t.Fatalf("getrusage(RUSAGE_CHILDREN): %v", err)
	}
	for i := 0; i < 200; i++ {
		if _, err := stats.SampleCPUTime(); err != nil {
			t.Fatalf("SampleCPUTime: %v", err)
		}
	}
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &after); err != nil {
		t.Fatalf("getrusage(RUSAGE_CHILDREN): %v", err)
	}
	if after.Utime != before.Utime || after.Stime != before.Stime {
		t.Fatalf("sampling spawned child processes: children CPU grew from %v to %v", rusageCPUTime(before), rusageCPUTime(after))
	}
}
