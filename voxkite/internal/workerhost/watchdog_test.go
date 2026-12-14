package workerhost

import (
	"context"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/scheduler"
)

type watchdogClock struct{ timers chan *watchdogTimer }
type watchdogTimer struct{ ch chan time.Time }

func (c *watchdogClock) Now() time.Time { return time.Time{} }
func (c *watchdogClock) NewTimer(time.Duration) clock.Timer {
	t := &watchdogTimer{make(chan time.Time, 1)}
	c.timers <- t
	return t
}
func (c *watchdogClock) Sleep(context.Context, time.Duration) error { return nil }
func (t *watchdogTimer) C() <-chan time.Time                        { return t.ch }
func (t *watchdogTimer) Stop() bool                                 { return true }
func (t *watchdogTimer) Reset(time.Duration) bool                   { return true }

func TestWatchdogEvents(t *testing.T) {
	c := &watchdogClock{make(chan *watchdogTimer, 4)}
	expired := make(chan struct{}, 1)
	w := NewHeavyWatchdog(c, time.Minute, func() { expired <- struct{}{} })
	defer w.Close()
	w.Observe(scheduler.Event{Type: scheduler.EventStarted, Lane: scheduler.LaneLight})
	w.Observe(scheduler.Event{Type: scheduler.EventCanceled, Lane: scheduler.LaneHeavy, TaskID: "queued"})
	select {
	case <-c.timers:
		t.Fatal("non-heavy work armed timer")
	default:
	}
	w.Observe(scheduler.Event{Type: scheduler.EventStarted, Lane: scheduler.LaneHeavy, TaskID: "done"})
	first := <-c.timers
	w.Observe(scheduler.Event{Type: scheduler.EventFinished, Lane: scheduler.LaneHeavy, TaskID: "done"})
	first.ch <- time.Now()
	w.Observe(scheduler.Event{Type: scheduler.EventStarted, Lane: scheduler.LaneHeavy, TaskID: "stuck"})
	second := <-c.timers
	w.Observe(scheduler.Event{Type: scheduler.EventCanceled, Lane: scheduler.LaneHeavy, TaskID: "stuck"})
	second.ch <- time.Now()
	select {
	case <-expired:
	case <-time.After(time.Second):
		t.Fatal("canceled running task did not expire")
	}
	select {
	case <-expired:
		t.Fatal("expired twice")
	default:
	}
}

func TestHeavyWatchdogLimit(t *testing.T) {
	cfg := config.Default()
	cfg.Timeouts.ModelLoad.Max = config.Duration(3 * time.Minute)
	cfg.Timeouts.Warmup = config.Duration(time.Minute)
	cfg.Timeouts.Decode.Max = config.Duration(5 * time.Minute)
	cfg.Text.Cleanup.Timeout = config.Duration(6 * time.Minute)
	cfg.Timeouts.FinishDrain.Max = config.Duration(10 * time.Hour)
	cfg.Runtime.CancelGrace = config.Duration(time.Second)
	if got := HeavyWatchdogLimit(cfg); got != 6*time.Minute+time.Second {
		t.Fatalf("limit = %v", got)
	}
	cfg.Timeouts.ModelLoad.Max = config.Duration(math.MaxInt64)
	if got := HeavyWatchdogLimit(cfg); got != time.Duration(math.MaxInt64) {
		t.Fatalf("overflow = %v", got)
	}
}

func TestHeavyWatchdogProcessExit(t *testing.T) {
	if os.Getenv("VOXKITE_WATCHDOG_CHILD") == "1" {
		w := NewHeavyWatchdog(nil, time.Millisecond, func() { os.Exit(4) })
		w.Observe(scheduler.Event{Type: scheduler.EventStarted, Lane: scheduler.LaneHeavy})
		select {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHeavyWatchdogProcessExit$")
	cmd.Env = append(os.Environ(), "VOXKITE_WATCHDOG_CHILD=1")
	err := cmd.Run()
	if e, ok := err.(*exec.ExitError); !ok || e.ExitCode() != 4 {
		t.Fatalf("child exit = %v", err)
	}
}
