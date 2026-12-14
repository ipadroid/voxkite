package mock

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
)

// FakeClock is a deterministic clock.Clock for tests. It never reads the
// wall clock and never starts a goroutine: time only moves when Advance is
// called. Every method is safe for concurrent use.
//
// The zero value is not usable; use NewFakeClock.
type FakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
	seq    uint64
}

// fakeTimer is a one-shot timer owned by a FakeClock. Its state is only
// mutated while the owning clock's mutex is held.
type fakeTimer struct {
	clk      *FakeClock
	ch       chan time.Time
	deadline time.Time
	armed    bool
	fired    bool
	gen      uint64
	seq      uint64
}

// dueTimer is a timer that collected due during an Advance.
type dueTimer struct {
	timer    *fakeTimer
	deadline time.Time
	gen      uint64
}

// NewFakeClock returns a FakeClock whose current time is start.
func NewFakeClock(start time.Time) *FakeClock {
	return &FakeClock{now: start}
}

// Now returns the current fake time.
func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Advance moves the clock forward by d and fires every timer that becomes
// due, oldest deadline first. Timers registered while the advance is running
// are fired too when their deadline is at or before the new current time.
//
// The clock lock is released before a timer is notified, so a timer consumer
// may call back into the clock without deadlocking.
func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	target := c.now
	c.mu.Unlock()

	for {
		c.mu.Lock()
		due := c.collectDue(target)
		c.mu.Unlock()
		if len(due) == 0 {
			return
		}
		for _, dt := range due {
			c.mu.Lock()
			current := dt.timer.gen == dt.gen
			c.mu.Unlock()
			if !current {
				// The timer was reset while the advance was running.
				continue
			}
			dt.timer.notify(dt.deadline)
		}
	}
}

// collectDue removes the timers that are due at target from the pending set
// and returns them ordered by deadline. The caller holds c.mu.
func (c *FakeClock) collectDue(target time.Time) []dueTimer {
	var due []dueTimer
	for _, t := range c.timers {
		if !t.armed || t.fired {
			continue
		}
		if t.deadline.After(target) {
			continue
		}
		t.armed = false
		t.fired = true
		due = append(due, dueTimer{timer: t, deadline: t.deadline, gen: t.gen})
	}
	sort.Slice(due, func(i, j int) bool {
		if !due[i].deadline.Equal(due[j].deadline) {
			return due[i].deadline.Before(due[j].deadline)
		}
		return due[i].timer.seq < due[j].timer.seq
	})
	return due
}

// NewTimer returns a timer that fires once, d after the current fake time.
// A duration of zero or less fires on the next Advance, even Advance(0).
func (c *FakeClock) NewTimer(d time.Duration) clock.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	t := &fakeTimer{
		clk:      c,
		ch:       make(chan time.Time, 1),
		deadline: c.now.Add(d),
		armed:    true,
		gen:      1,
		seq:      c.seq,
	}
	c.timers = append(c.timers, t)
	return t
}

// Sleep blocks until the fake clock has advanced by d or until ctx is done.
// It returns ctx.Err() when the context ends first and nil once d has
// elapsed. A duration of zero or less returns immediately, mirroring the
// production clock.
func (c *FakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	timer := c.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C():
		return nil
	}
}

// PendingTimers returns the number of timers that are armed and have not
// fired yet.
func (c *FakeClock) PendingTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if t.armed && !t.fired {
			n++
		}
	}
	return n
}

// C returns the channel the timer fires on.
func (t *fakeTimer) C() <-chan time.Time { return t.ch }

// Stop prevents the timer from firing. It reports whether the timer was
// still armed.
func (t *fakeTimer) Stop() bool {
	c := t.clk
	c.mu.Lock()
	defer c.mu.Unlock()
	if !t.armed || t.fired {
		return false
	}
	t.armed = false
	t.fired = true
	t.gen++
	return true
}

// Reset restarts the timer with duration d, counted from the current fake
// time. It reports whether the timer was armed before the reset.
func (t *fakeTimer) Reset(d time.Duration) bool {
	c := t.clk
	c.mu.Lock()
	defer c.mu.Unlock()
	wasActive := t.armed && !t.fired
	t.deadline = c.now.Add(d)
	t.armed = true
	t.fired = false
	t.gen++
	// Drain a value left over from a previous firing.
	select {
	case <-t.ch:
	default:
	}
	return wasActive
}

// notify delivers the firing time to the timer consumer. The send never
// blocks: the channel has room for one value and the timer fires once per
// arming.
func (t *fakeTimer) notify(deadline time.Time) {
	select {
	case <-t.ch:
	default:
	}
	select {
	case t.ch <- deadline:
	default:
	}
}
