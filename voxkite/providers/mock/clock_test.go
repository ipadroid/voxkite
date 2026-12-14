package mock

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
)

func testStart() time.Time {
	return time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
}

// waitFor polls cond until it holds or the deadline expires. It is only used
// to synchronise with a goroutine that is about to register a timer; it never
// stands in for the behaviour under test.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestFakeClockNow(t *testing.T) {
	c := NewFakeClock(testStart())
	if got := c.Now(); !got.Equal(testStart()) {
		t.Fatalf("Now() = %v, want %v", got, testStart())
	}
	c.Advance(90 * time.Second)
	if got, want := c.Now(), testStart().Add(90*time.Second); !got.Equal(want) {
		t.Fatalf("Now() after Advance = %v, want %v", got, want)
	}
}

func TestFakeClockTimerFiresInDeadlineOrder(t *testing.T) {
	c := NewFakeClock(testStart())
	late := c.NewTimer(3 * time.Second)
	early := c.NewTimer(1 * time.Second)
	middle := c.NewTimer(2 * time.Second)

	c.Advance(5 * time.Second)

	for _, tc := range []struct {
		name  string
		timer clock.Timer
		want  time.Duration
	}{
		{"early", early, 1 * time.Second},
		{"middle", middle, 2 * time.Second},
		{"late", late, 3 * time.Second},
	} {
		select {
		case at := <-tc.timer.C():
			if got := at.Sub(testStart()); got != tc.want {
				t.Errorf("%s fired at +%v, want +%v", tc.name, got, tc.want)
			}
		default:
			t.Errorf("%s did not fire", tc.name)
		}
	}
}

func TestFakeClockAdvanceZeroFiresNonPositiveTimer(t *testing.T) {
	c := NewFakeClock(testStart())
	timer := c.NewTimer(0)
	if got := c.PendingTimers(); got != 1 {
		t.Fatalf("PendingTimers() = %d, want 1", got)
	}
	c.Advance(0)
	select {
	case <-timer.C():
	default:
		t.Fatal("timer with d<=0 did not fire on Advance(0)")
	}
	if got := c.PendingTimers(); got != 0 {
		t.Fatalf("PendingTimers() after fire = %d, want 0", got)
	}
}

func TestFakeClockTimerNotDueIsNotFired(t *testing.T) {
	c := NewFakeClock(testStart())
	timer := c.NewTimer(10 * time.Second)
	c.Advance(9 * time.Second)
	select {
	case <-timer.C():
		t.Fatal("timer fired before its deadline")
	default:
	}
	if got := c.PendingTimers(); got != 1 {
		t.Fatalf("PendingTimers() = %d, want 1", got)
	}
	c.Advance(time.Second)
	select {
	case <-timer.C():
	default:
		t.Fatal("timer did not fire at its deadline")
	}
}

func TestFakeClockStop(t *testing.T) {
	c := NewFakeClock(testStart())
	timer := c.NewTimer(time.Second)
	if stopped := timer.Stop(); !stopped {
		t.Fatal("Stop() on a live timer returned false, want true")
	}
	if stopped := timer.Stop(); stopped {
		t.Fatal("second Stop() returned true, want false")
	}
	if got := c.PendingTimers(); got != 0 {
		t.Fatalf("PendingTimers() after Stop = %d, want 0", got)
	}
	c.Advance(time.Second)
	select {
	case <-timer.C():
		t.Fatal("stopped timer fired")
	default:
	}
}

func TestFakeClockStopAfterFireReturnsFalse(t *testing.T) {
	c := NewFakeClock(testStart())
	timer := c.NewTimer(time.Second)
	c.Advance(time.Second)
	<-timer.C()
	if stopped := timer.Stop(); stopped {
		t.Fatal("Stop() after firing returned true, want false")
	}
}

func TestFakeClockReset(t *testing.T) {
	c := NewFakeClock(testStart())
	timer := c.NewTimer(time.Second)
	if active := timer.Reset(2 * time.Second); !active {
		t.Fatal("Reset() on an armed timer returned false, want true")
	}
	c.Advance(time.Second)
	select {
	case <-timer.C():
		t.Fatal("timer fired at the old deadline after Reset")
	default:
	}
	c.Advance(time.Second)
	select {
	case <-timer.C():
	default:
		t.Fatal("timer did not fire at the new deadline")
	}
	if active := timer.Reset(time.Second); active {
		t.Fatal("Reset() on a fired timer returned true, want false")
	}
	if got := c.PendingTimers(); got != 1 {
		t.Fatalf("PendingTimers() after Reset = %d, want 1", got)
	}
}

func TestFakeClockPendingTimers(t *testing.T) {
	c := NewFakeClock(testStart())
	if got := c.PendingTimers(); got != 0 {
		t.Fatalf("PendingTimers() on a fresh clock = %d, want 0", got)
	}
	a := c.NewTimer(time.Second)
	b := c.NewTimer(2 * time.Second)
	if got := c.PendingTimers(); got != 2 {
		t.Fatalf("PendingTimers() = %d, want 2", got)
	}
	a.Stop()
	if got := c.PendingTimers(); got != 1 {
		t.Fatalf("PendingTimers() after Stop = %d, want 1", got)
	}
	c.Advance(3 * time.Second)
	if got := c.PendingTimers(); got != 0 {
		t.Fatalf("PendingTimers() after both timers fired = %d, want 0", got)
	}
	_ = b
}

func TestFakeClockSleepReturnsAfterAdvance(t *testing.T) {
	c := NewFakeClock(testStart())
	done := make(chan error, 1)
	go func() { done <- c.Sleep(context.Background(), time.Second) }()

	waitFor(t, "the sleep timer to be registered", func() bool { return c.PendingTimers() == 1 })
	select {
	case err := <-done:
		t.Fatalf("Sleep returned before Advance: %v", err)
	default:
	}
	c.Advance(time.Second)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Sleep returned %v, want nil", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Sleep did not return after Advance")
	}
}

func TestFakeClockSleepReturnsContextError(t *testing.T) {
	c := NewFakeClock(testStart())
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Sleep(ctx, time.Hour) }()

	waitFor(t, "the sleep timer to be registered", func() bool { return c.PendingTimers() == 1 })
	cancel()
	select {
	case err := <-done:
		if err != context.Canceled {
			t.Fatalf("Sleep returned %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Sleep did not return after the context was cancelled")
	}
	waitFor(t, "the cancelled sleep timer to be released", func() bool { return c.PendingTimers() == 0 })
}

func TestFakeClockSleepWithCancelledContextFailsFast(t *testing.T) {
	c := NewFakeClock(testStart())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Sleep(ctx, time.Hour); err != context.Canceled {
		t.Fatalf("Sleep returned %v, want context.Canceled", err)
	}
	if got := c.PendingTimers(); got != 0 {
		t.Fatalf("PendingTimers() = %d, want 0", got)
	}
}

func TestFakeClockTimerRegisteredDuringAdvanceAlsoFires(t *testing.T) {
	c := NewFakeClock(testStart())
	// A timer whose deadline is already in the past when it is registered.
	past := c.NewTimer(-time.Second)

	c.Advance(time.Second)

	select {
	case <-past.C():
	default:
		t.Fatal("timer registered during Advance did not fire")
	}
}

func TestFakeClockConcurrentUseIsRaceFree(t *testing.T) {
	c := NewFakeClock(testStart())
	done := make(chan struct{})
	// The driver keeps the fake clock moving so that concurrent Sleep calls
	// always come back.
	go func() {
		for {
			select {
			case <-done:
				return
			default:
				c.Advance(time.Millisecond)
				time.Sleep(time.Millisecond)
			}
		}
	}()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				switch (i + j) % 3 {
				case 0:
					c.Advance(time.Millisecond)
				case 1:
					timer := c.NewTimer(time.Millisecond)
					_ = timer.Stop()
				default:
					_ = c.Sleep(context.Background(), time.Millisecond)
				}
				_ = c.PendingTimers()
			}
		}(i)
	}
	wg.Wait()
	close(done)
}
