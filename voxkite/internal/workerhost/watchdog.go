package workerhost

import (
	"math"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/scheduler"
)

// HeavyWatchdog observes actual scheduler execution, independently of IPC.
type HeavyWatchdog struct {
	mu     sync.Mutex
	clock  clock.Clock
	limit  time.Duration
	exit   func()
	active *watchdogRun
	closed bool
}
type watchdogRun struct {
	id    string
	timer clock.Timer
	done  chan struct{}
}

// NewHeavyWatchdog creates a watchdog. The exit function must not block.
func NewHeavyWatchdog(c clock.Clock, limit time.Duration, exit func()) *HeavyWatchdog {
	if c == nil {
		c = clock.New()
	}
	return &HeavyWatchdog{clock: c, limit: limit, exit: exit}
}

// HeavyWatchdogLimit computes the maximum duration of one heavy task.
func HeavyWatchdogLimit(c config.Config) time.Duration {
	max := 2 * time.Minute
	for _, d := range []time.Duration{safeDurationSum(c.Timeouts.ModelLoad.Max.Std(), c.Timeouts.Warmup.Std()), c.Timeouts.Decode.Max.Std(), c.Text.Cleanup.Timeout.Std()} {
		if d > max {
			max = d
		}
	}
	return safeDurationSum(max, c.Runtime.CancelGrace.Std())
}
func safeDurationSum(a, b time.Duration) time.Duration {
	if b > 0 && a > time.Duration(math.MaxInt64)-b {
		return time.Duration(math.MaxInt64)
	}
	return a + b
}

// Observe must be called synchronously for scheduler events.
func (w *HeavyWatchdog) Observe(e scheduler.Event) {
	if e.Lane != scheduler.LaneHeavy {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return
	}
	switch e.Type {
	case scheduler.EventStarted:
		// The runtime has exactly one heavy slot.
		if w.active != nil {
			return
		}
		r := &watchdogRun{id: e.TaskID, timer: w.clock.NewTimer(w.limit), done: make(chan struct{})}
		w.active = r
		go w.wait(r)
	case scheduler.EventFinished:
		if w.active != nil && w.active.id == e.TaskID {
			w.stopLocked()
		}
	}
}
func (w *HeavyWatchdog) wait(r *watchdogRun) {
	select {
	case <-r.done:
		return
	case <-r.timer.C():
		w.mu.Lock()
		if w.closed || w.active != r {
			w.mu.Unlock()
			return
		}
		w.active = nil
		w.closed = true
		exit := w.exit
		w.mu.Unlock()
		if exit != nil {
			exit()
		}
	}
}
func (w *HeavyWatchdog) stopLocked() {
	r := w.active
	w.active = nil
	r.timer.Stop()
	close(r.done)
}

// Close disarms the watchdog.
func (w *HeavyWatchdog) Close() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.active != nil {
		w.stopLocked()
	}
}
