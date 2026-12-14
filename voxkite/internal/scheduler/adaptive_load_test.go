package scheduler

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/providers/mock"
)

func TestAdaptiveLoadLifecycle(t *testing.T) {
	opts := baseOptions()
	opts.QueueWaitTimeout = func(float64) time.Duration { return 10 * time.Second }
	s, clk := newTestScheduler(t, opts)
	check := func(p, age time.Duration) {
		t.Helper()
		got, a := s.AdaptiveLoad()
		if got != p || a != age {
			t.Fatalf("AdaptiveLoad = (%s, %s), want (%s, %s)", got, a, p, age)
		}
	}
	check(0, 0)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseTask := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releaseTask)
	started := make(chan struct{})
	submit := func(ctx context.Context, id string, lane Lane, seconds float64, run func(context.Context) error) Handle {
		t.Helper()
		h, err := s.Submit(ctx, Task{ID: id, Lane: lane, AudioSeconds: seconds, Run: run})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	running := submit(context.Background(), "running", LaneHeavy, 2, func(context.Context) error { close(started); <-release; return nil })
	waitClosed(t, started, "heavy start")
	noop := func(context.Context) error { return nil }
	canceledCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	submit(canceledCtx, "canceled", LaneHeavy, 10, noop)
	clk.Advance(2 * time.Second)
	submit(context.Background(), "old", LaneHeavy, 3.5, noop)
	clk.Advance(time.Second)
	submit(context.Background(), "new", LaneHeavy, 4, noop)
	submit(context.Background(), "light", LaneLight, 100, noop)
	submit(context.Background(), "control", LaneControl, 100, noop)
	check(19500*time.Millisecond, 3*time.Second)
	cancel()
	check(9500*time.Millisecond, time.Second)
	running.Cancel()
	check(9500*time.Millisecond, time.Second)
	clk.Advance(9 * time.Second)
	check(6*time.Second, 9*time.Second)
	clk.Advance(time.Second)
	check(2*time.Second, 0)
	// Release is owned by cleanup; cancel queued tasks before releasing the slot.
	s.mu.Lock()
	queued := append([]*taskState(nil), s.heavyQ...)
	s.mu.Unlock()
	for _, q := range queued {
		q.handle.Cancel()
	}
	releaseTask()
	waitClosed(t, running.Done(), "running completion")
	check(0, 0)
}

func TestAdaptiveLoadInvalidAndSaturation(t *testing.T) {
	clk := mock.NewFakeClock(fakeClockStart)
	s := &Scheduler{clk: clk, running: make(map[*taskState]struct{})}
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	s.heavyQ = []*taskState{
		{audioSeconds: 100, submitCtx: canceled, enqueuedAt: fakeClockStart.Add(-time.Hour)},
		{audioSeconds: 100, submitCtx: ctx, enqueuedAt: fakeClockStart.Add(-time.Hour), hasDeadline: true, deadline: fakeClockStart},
	}
	if p, age := s.AdaptiveLoad(); p != 0 || age != 0 {
		t.Fatalf("invalid queue entries: %s, %s", p, age)
	}
	s.heavyQ = nil
	for _, v := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		s.heavyQ = append(s.heavyQ, &taskState{audioSeconds: v, submitCtx: ctx, enqueuedAt: fakeClockStart.Add(-2 * time.Second)})
	}
	s.heavyQ = append(s.heavyQ, &taskState{audioSeconds: 1.25, submitCtx: ctx, enqueuedAt: fakeClockStart.Add(time.Second)})
	p, age := s.AdaptiveLoad()
	if p != 1250*time.Millisecond || age != 2*time.Second {
		t.Fatalf("invalid inputs: %s, %s", p, age)
	}
	s.heavyQ = s.heavyQ[4:]
	p, age = s.AdaptiveLoad()
	if p != 1250*time.Millisecond || age != 0 {
		t.Fatalf("clock rollback: %s, %s", p, age)
	}
	s.heavyQ = append(s.heavyQ, &taskState{audioSeconds: math.MaxFloat64, submitCtx: ctx})
	p, _ = s.AdaptiveLoad()
	if p != time.Duration(math.MaxInt64) {
		t.Fatalf("saturation: %s", p)
	}
	s.heavyQ = []*taskState{{audioSeconds: 5e9, submitCtx: ctx}, {audioSeconds: 5e9, submitCtx: ctx}}
	p, _ = s.AdaptiveLoad()
	if p != time.Duration(math.MaxInt64) {
		t.Fatalf("sum saturation: %s", p)
	}
}

func TestSnapshotAdaptiveLoadQueueValidity(t *testing.T) {
	clk := mock.NewFakeClock(fakeClockStart)
	ctx := context.Background()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	s := &Scheduler{clk: clk, running: make(map[*taskState]struct{})}
	check := func(wantIdle bool) {
		t.Helper()
		got := s.SnapshotAdaptiveLoad()
		if got.HeavyIdle != wantIdle || got.PendingAudio != 0 || got.QueueAge != 0 {
			t.Fatalf("snapshot = %+v, want zero load and HeavyIdle=%v", got, wantIdle)
		}
	}
	check(true)
	s.heavyQ = []*taskState{{submitCtx: ctx, enqueuedAt: fakeClockStart}}
	check(false)
	s.heavyQ = []*taskState{
		{submitCtx: canceled, enqueuedAt: fakeClockStart},
		{submitCtx: ctx, hasDeadline: true, deadline: fakeClockStart, enqueuedAt: fakeClockStart},
	}
	check(true)
	s.running[&taskState{lane: LaneLight}] = struct{}{}
	s.running[&taskState{lane: LaneControl}] = struct{}{}
	check(true)
	for _, seconds := range []float64{-1, math.NaN(), math.Inf(1)} {
		ts := &taskState{lane: LaneHeavy, audioSeconds: seconds}
		s.running[ts] = struct{}{}
		check(false)
		delete(s.running, ts)
	}
}

func TestSnapshotAdaptiveLoadRunningCancellation(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	h, err := s.Submit(context.Background(), Task{ID: "zero-heavy", Lane: LaneHeavy, Run: func(context.Context) error {
		close(started)
		<-release
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, started, "heavy start")
	check := func(wantIdle bool) {
		t.Helper()
		got := s.SnapshotAdaptiveLoad()
		if got.HeavyIdle != wantIdle || got.PendingAudio != 0 || got.QueueAge != 0 {
			t.Fatalf("snapshot = %+v, want zero load and HeavyIdle=%v", got, wantIdle)
		}
	}
	check(false)
	h.Cancel()
	check(false)
	unblock()
	waitClosed(t, h.Done(), "heavy completion")
	check(true)
}
