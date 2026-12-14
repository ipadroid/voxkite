// Package clock provides the time source used by schedulers, watchdogs and
// timeouts. Production code takes a clock.Clock; tests inject a fake so that
// deadline and timeout behaviour is deterministic.
package clock

import (
	"context"
	"time"
)

// Clock is the time source abstraction.
type Clock interface {
	// Now returns the current time.
	Now() time.Time
	// NewTimer returns a timer that fires once after d.
	NewTimer(d time.Duration) Timer
	// Sleep blocks for d or until ctx is done, whichever comes first. It
	// returns ctx.Err() on cancellation and nil after d has elapsed.
	Sleep(ctx context.Context, d time.Duration) error
}

// Timer is a one-shot timer.
type Timer interface {
	// C is the channel the timer sends its firing time on.
	C() <-chan time.Time
	// Stop prevents the timer from firing. It reports whether the call
	// stopped the timer before it fired.
	Stop() bool
	// Reset restarts the timer with duration d. It reports whether the timer
	// was active.
	Reset(d time.Duration) bool
}

type realClock struct{}

// New returns a Clock backed by the time package.
func New() Clock { return realClock{} }

func (realClock) Now() time.Time { return time.Now() }

func (realClock) NewTimer(d time.Duration) Timer {
	return &realTimer{t: time.NewTimer(d)}
}

func (realClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

type realTimer struct{ t *time.Timer }

func (r *realTimer) C() <-chan time.Time        { return r.t.C }
func (r *realTimer) Stop() bool                 { return r.t.Stop() }
func (r *realTimer) Reset(d time.Duration) bool { return r.t.Reset(d) }
