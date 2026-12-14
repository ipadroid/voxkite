package scheduler

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// fakeClockStart is the fixed start time of the fake clock used by the
// tests. The fake clock never moves on its own, so every queue wait in the
// tests is fully deterministic.
var fakeClockStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// baseOptions returns valid options for a scheduler with one heavy slot,
// one light worker and a one second aging interval.
func baseOptions() Options {
	return Options{
		HeavySlots:    1,
		LightSlots:    1,
		MaxHeavyQueue: 32,
		MaxLightQueue: 32,
		MaxControl:    4,
		AgingInterval: time.Second,
		MaxAgingBoost: 8,
	}
}

// newTestScheduler builds a scheduler driven by a fake clock and closes it
// when the test ends.
func newTestScheduler(t *testing.T, opts Options) (*Scheduler, *mock.FakeClock) {
	t.Helper()
	clk := mock.NewFakeClock(fakeClockStart)
	if opts.Clock == nil {
		opts.Clock = clk
	}
	s, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.Close(ctx)
	})
	return s, clk
}

// orderRecorder collects the IDs of the tasks in execution order.
type orderRecorder struct {
	mu    sync.Mutex
	items []string
}

func (r *orderRecorder) add(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items = append(r.items, id)
}

func (r *orderRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.items))
	copy(out, r.items)
	return out
}

// waitClosed waits until ch is closed.
func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(5 * time.Second):
		t.Fatalf("timeout waiting for %s", what)
	}
}

// assertNoClosed fails when ch is closed within d.
func assertNoClosed(t *testing.T, ch <-chan struct{}, what string, d time.Duration) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("unexpected signal: %s", what)
	case <-time.After(d):
	}
}

// waitAll waits for every handle to reach its final state.
func waitAll(t *testing.T, handles []Handle) {
	t.Helper()
	for i, h := range handles {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := h.Wait(ctx)
		cancel()
		if err != nil {
			t.Fatalf("handle %d: Wait: %v", i, err)
		}
	}
}

// occupyHeavy submits a heavy task that holds the heavy slot until the
// returned release channel is closed.
func occupyHeavy(t *testing.T, s *Scheduler, id string) chan struct{} {
	t.Helper()
	release := make(chan struct{})
	started := make(chan struct{})
	_, err := s.Submit(context.Background(), Task{
		ID:        id,
		Lane:      LaneHeavy,
		SessionID: id,
		Run: func(ctx context.Context) error {
			close(started)
			<-release
			return nil
		},
	})
	if err != nil {
		t.Fatalf("submit blocker %q: %v", id, err)
	}
	waitClosed(t, started, "blocker "+id+" start")
	return release
}

func TestNewRejectsInvalidOptions(t *testing.T) {
	cases := []struct {
		name string
		opts Options
	}{
		{"no heavy slot", Options{HeavySlots: 0, LightSlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 1, AgingInterval: time.Second}},
		{"two heavy slots", Options{HeavySlots: 2, LightSlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 1, AgingInterval: time.Second}},
		{"negative light slots", Options{HeavySlots: 1, LightSlots: -1, MaxHeavyQueue: 1, MaxLightQueue: 1, AgingInterval: time.Second}},
		{"zero heavy queue", Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 0, MaxLightQueue: 1, AgingInterval: time.Second}},
		{"zero light queue", Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 0, AgingInterval: time.Second}},
		{"negative control limit", Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 1, MaxControl: -1, AgingInterval: time.Second}},
		{"zero aging interval", Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 1, AgingInterval: 0}},
		{"negative aging interval", Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 1, AgingInterval: -time.Second}},
		{"negative aging boost", Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 1, AgingInterval: time.Second, MaxAgingBoost: -1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := New(tc.opts)
			if err == nil {
				_ = s.Close(context.Background())
				t.Fatal("expected an error")
			}
			var se *speech.Error
			if !errors.As(err, &se) {
				t.Fatalf("error %v is not a *speech.Error", err)
			}
			if se.Code != speech.CodeInvalidArgument {
				t.Fatalf("code = %s, want %s", se.Code, speech.CodeInvalidArgument)
			}
		})
	}
}

func TestNewAppliesDefaults(t *testing.T) {
	s, err := New(Options{HeavySlots: 1, MaxHeavyQueue: 1, MaxLightQueue: 1, AgingInterval: time.Second})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close(context.Background())
	if s.opts.LightSlots != 1 {
		t.Fatalf("LightSlots = %d, want 1", s.opts.LightSlots)
	}
	if s.opts.MaxControl != 16 {
		t.Fatalf("MaxControl = %d, want 16", s.opts.MaxControl)
	}
	if s.clk == nil {
		t.Fatal("Clock was not defaulted")
	}
}

func TestSubmitRejectsMalformedTasks(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	ctx := context.Background()

	if _, err := s.Submit(ctx, Task{ID: "", Lane: LaneHeavy, Run: func(context.Context) error { return nil }}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("empty ID: code = %s, want INVALID_ARGUMENT", speech.CodeOf(err))
	}
	if _, err := s.Submit(ctx, Task{ID: "x", Lane: LaneHeavy, Run: nil}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("nil Run: code = %s, want INVALID_ARGUMENT", speech.CodeOf(err))
	}
	if _, err := s.Submit(ctx, Task{ID: "x", Lane: Lane(42), Run: func(context.Context) error { return nil }}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("invalid lane: code = %s, want INVALID_ARGUMENT", speech.CodeOf(err))
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Submit(canceled, Task{ID: "y", Lane: LaneHeavy, Run: func(context.Context) error { return nil }}); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled context: code = %s, want CANCELED", speech.CodeOf(err))
	}
	if got := s.Stats().Rejected; got != 4 {
		t.Fatalf("Rejected = %d, want 4", got)
	}
}

func TestSubmitRejectsDuplicateID(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	release := occupyHeavy(t, s, "blocker")

	h, err := s.Submit(context.Background(), Task{
		ID:   "dup",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("first submit: %v", err)
	}
	if _, err := s.Submit(context.Background(), Task{
		ID:   "dup",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return nil },
	}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("duplicate ID: code = %s, want INVALID_ARGUMENT", speech.CodeOf(err))
	}
	close(release)
	waitAll(t, []Handle{h})

	// The ID becomes reusable once the task is finished.
	h2, err := s.Submit(context.Background(), Task{
		ID:   "dup",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("reuse of a finished ID: %v", err)
	}
	waitAll(t, []Handle{h2})
}

func TestHeavyLaneRunsOneTaskAtATime(t *testing.T) {
	opts := baseOptions()
	opts.MaxHeavyQueue = 64
	s, _ := newTestScheduler(t, opts)

	var running, peak atomic.Int32
	handles := make([]Handle, 0, 50)
	for i := 0; i < 50; i++ {
		id := fmt.Sprintf("h%02d", i)
		h, err := s.Submit(context.Background(), Task{
			ID:        id,
			Lane:      LaneHeavy,
			SessionID: fmt.Sprintf("session-%d", i),
			Run: func(ctx context.Context) error {
				cur := running.Add(1)
				for {
					old := peak.Load()
					if cur <= old || peak.CompareAndSwap(old, cur) {
						break
					}
				}
				time.Sleep(time.Millisecond)
				running.Add(-1)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit %q: %v", id, err)
		}
		handles = append(handles, h)
	}
	waitAll(t, handles)

	if got := peak.Load(); got != 1 {
		t.Fatalf("peak heavy concurrency = %d, want 1", got)
	}
	stats := s.Stats()
	if stats.Completed != 50 {
		t.Fatalf("Completed = %d, want 50", stats.Completed)
	}
	if stats.HeavyRunning != 0 || stats.HeavyQueued != 0 {
		t.Fatalf("heavy lane not drained: %+v", stats)
	}
}

func TestHeavySlotIsReleasedOnlyAfterRunReturns(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())

	aStarted := make(chan struct{})
	releaseA := make(chan struct{})
	a, err := s.Submit(context.Background(), Task{
		ID:   "a",
		Lane: LaneHeavy,
		Run: func(ctx context.Context) error {
			close(aStarted)
			<-releaseA
			return nil
		},
	})
	if err != nil {
		t.Fatalf("submit a: %v", err)
	}
	waitClosed(t, aStarted, "task a start")

	bStarted := make(chan struct{})
	b, err := s.Submit(context.Background(), Task{
		ID:   "b",
		Lane: LaneHeavy,
		Run: func(ctx context.Context) error {
			close(bStarted)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("submit b: %v", err)
	}

	// Canceling the running task must not release the slot: the task
	// function still has to return.
	a.Cancel()
	assertNoClosed(t, bStarted, "task b start", 100*time.Millisecond)
	if got := s.Stats().HeavyRunning; got != 1 {
		t.Fatalf("HeavyRunning = %d, want 1", got)
	}

	close(releaseA)
	waitClosed(t, bStarted, "task b start after a returned")
	waitAll(t, []Handle{a, b})
	if !errors.Is(a.Err(), speech.ErrCanceled) {
		t.Fatalf("a.Err() = %v, want canceled", a.Err())
	}
}

func TestSameSessionKeepsSubmissionOrder(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	release := occupyHeavy(t, s, "blocker")

	rec := &orderRecorder{}
	var handles []Handle
	for i, priority := range []int{0, 10, 0} {
		id := fmt.Sprintf("s%d", i)
		h, err := s.Submit(context.Background(), Task{
			ID:        id,
			Lane:      LaneHeavy,
			SessionID: "S",
			Priority:  priority,
			Run: func(ctx context.Context) error {
				rec.add(id)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit %q: %v", id, err)
		}
		handles = append(handles, h)
	}
	close(release)
	waitAll(t, handles)

	got := rec.snapshot()
	want := []string{"s0", "s1", "s2"}
	if len(got) != len(want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ran %v, want %v", got, want)
		}
	}
}

func TestHeavyLaneRoundRobinsAcrossSessions(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	release := occupyHeavy(t, s, "blocker")

	rec := &orderRecorder{}
	var handles []Handle
	for _, id := range []string{"a1", "b1", "a2", "b2"} {
		session := id[:1]
		taskID := id
		h, err := s.Submit(context.Background(), Task{
			ID:        taskID,
			Lane:      LaneHeavy,
			SessionID: session,
			Run: func(ctx context.Context) error {
				rec.add(taskID)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit %q: %v", taskID, err)
		}
		handles = append(handles, h)
	}
	close(release)
	waitAll(t, handles)

	got := rec.snapshot()
	want := []string{"a1", "b1", "a2", "b2"}
	if len(got) != len(want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ran %v, want %v", got, want)
		}
	}
}

func TestEmptySessionIDIsOneSession(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	release := occupyHeavy(t, s, "blocker")

	rec := &orderRecorder{}
	var handles []Handle
	for i, priority := range []int{5, 0, 9} {
		id := fmt.Sprintf("n%d", i)
		h, err := s.Submit(context.Background(), Task{
			ID:       id,
			Lane:     LaneHeavy,
			Priority: priority,
			Run: func(ctx context.Context) error {
				rec.add(id)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit %q: %v", id, err)
		}
		handles = append(handles, h)
	}
	close(release)
	waitAll(t, handles)

	got := rec.snapshot()
	want := []string{"n0", "n1", "n2"}
	if len(got) != len(want) {
		t.Fatalf("ran %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ran %v, want %v", got, want)
		}
	}
}

func TestSubmitContextDoesNotAffectARunningTask(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())

	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	release := make(chan struct{})
	h, err := s.Submit(ctx, Task{
		ID:   "running",
		Lane: LaneHeavy,
		Run: func(ctx context.Context) error {
			close(started)
			<-release
			return nil
		},
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitClosed(t, started, "task start")

	// The context of the Submit call only constrains the queueing phase.
	cancel()
	time.Sleep(50 * time.Millisecond)
	if h.Err() != nil {
		t.Fatalf("Err() = %v, want nil", h.Err())
	}
	select {
	case <-h.Done():
		t.Fatal("the running task was canceled through the submit context")
	default:
	}
	close(release)
	waitAll(t, []Handle{h})
	if h.Err() != nil {
		t.Fatalf("Err() = %v, want nil", h.Err())
	}
}

func TestHigherPriorityRunsFirst(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	release := occupyHeavy(t, s, "blocker")

	rec := &orderRecorder{}
	var handles []Handle
	for _, spec := range []struct {
		id       string
		session  string
		priority int
	}{{"b", "B", 5}, {"c", "C", 0}} {
		spec := spec
		h, err := s.Submit(context.Background(), Task{
			ID:        spec.id,
			Lane:      LaneHeavy,
			SessionID: spec.session,
			Priority:  spec.priority,
			Run: func(ctx context.Context) error {
				rec.add(spec.id)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit %q: %v", spec.id, err)
		}
		handles = append(handles, h)
	}
	close(release)
	waitAll(t, handles)

	got := rec.snapshot()
	want := []string{"b", "c"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("ran %v, want %v", got, want)
	}
}

func TestAgingLetsAnOlderSessionOvertake(t *testing.T) {
	t.Run("equal age keeps the priority order", func(t *testing.T) {
		s, clk := newTestScheduler(t, baseOptions())
		release := occupyHeavy(t, s, "blocker")

		rec := &orderRecorder{}
		var handles []Handle
		for _, spec := range []struct {
			id       string
			session  string
			priority int
		}{{"b", "B", 0}, {"c", "C", 2}} {
			spec := spec
			h, err := s.Submit(context.Background(), Task{
				ID:        spec.id,
				Lane:      LaneHeavy,
				SessionID: spec.session,
				Priority:  spec.priority,
				Run: func(ctx context.Context) error {
					rec.add(spec.id)
					return nil
				},
			})
			if err != nil {
				t.Fatalf("submit %q: %v", spec.id, err)
			}
			handles = append(handles, h)
		}
		// Both tasks waited more than two aging intervals.
		clk.Advance(2500 * time.Millisecond)
		close(release)
		waitAll(t, handles)

		got := rec.snapshot()
		if len(got) != 2 || got[0] != "c" {
			t.Fatalf("ran %v, want c first", got)
		}
	})

	t.Run("longer wait beats a higher priority", func(t *testing.T) {
		s, clk := newTestScheduler(t, baseOptions())
		release := occupyHeavy(t, s, "blocker")

		rec := &orderRecorder{}
		bHandle, err := s.Submit(context.Background(), Task{
			ID:        "b",
			Lane:      LaneHeavy,
			SessionID: "B",
			Priority:  0,
			Run: func(ctx context.Context) error {
				rec.add("b")
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit b: %v", err)
		}
		// B waits four aging intervals while C only waits one, so the
		// aging bonus of B (4) beats the priority of C (2 + 1).
		clk.Advance(3 * time.Second)
		cHandle, err := s.Submit(context.Background(), Task{
			ID:        "c",
			Lane:      LaneHeavy,
			SessionID: "C",
			Priority:  2,
			Run: func(ctx context.Context) error {
				rec.add("c")
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit c: %v", err)
		}
		clk.Advance(time.Second)
		close(release)
		waitAll(t, []Handle{bHandle, cHandle})

		got := rec.snapshot()
		if len(got) != 2 || got[0] != "b" {
			t.Fatalf("ran %v, want b first", got)
		}
	})

	t.Run("the aging bonus is capped", func(t *testing.T) {
		opts := baseOptions()
		opts.MaxAgingBoost = 1
		s, clk := newTestScheduler(t, opts)
		release := occupyHeavy(t, s, "blocker")

		rec := &orderRecorder{}
		bHandle, err := s.Submit(context.Background(), Task{
			ID:        "b",
			Lane:      LaneHeavy,
			SessionID: "B",
			Priority:  0,
			Run: func(ctx context.Context) error {
				rec.add("b")
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit b: %v", err)
		}
		clk.Advance(10 * time.Second)
		cHandle, err := s.Submit(context.Background(), Task{
			ID:        "c",
			Lane:      LaneHeavy,
			SessionID: "C",
			Priority:  2,
			Run: func(ctx context.Context) error {
				rec.add("c")
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit c: %v", err)
		}
		clk.Advance(time.Second)
		close(release)
		waitAll(t, []Handle{bHandle, cHandle})

		// The bonus of B is capped at one point, so C still wins.
		got := rec.snapshot()
		if len(got) != 2 || got[0] != "c" {
			t.Fatalf("ran %v, want c first", got)
		}
	})
}

func TestFullQueueReturnsBackpressure(t *testing.T) {
	opts := baseOptions()
	opts.MaxHeavyQueue = 2
	s, _ := newTestScheduler(t, opts)
	release := occupyHeavy(t, s, "blocker")

	var ran atomic.Bool
	handles := make([]Handle, 0, 2)
	for i := 0; i < 2; i++ {
		h, err := s.Submit(context.Background(), Task{
			ID:   fmt.Sprintf("q%d", i),
			Lane: LaneHeavy,
			Run: func(ctx context.Context) error {
				ran.Store(true)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit q%d: %v", i, err)
		}
		handles = append(handles, h)
	}
	if _, err := s.Submit(context.Background(), Task{
		ID:   "overflow",
		Lane: LaneHeavy,
		Run: func(ctx context.Context) error {
			ran.Store(true)
			return nil
		},
	}); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("code = %s, want BACKPRESSURE", speech.CodeOf(err))
	}
	if ran.Load() {
		t.Fatal("the rejected task ran")
	}
	if got := s.Stats().Rejected; got != 1 {
		t.Fatalf("Rejected = %d, want 1", got)
	}

	// Releasing one slot makes room again.
	close(release)
	waitAll(t, handles)
	h, err := s.Submit(context.Background(), Task{
		ID:   "after",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("submit after drain: %v", err)
	}
	waitAll(t, []Handle{h})
}

func TestQueuedTaskCanBeCanceled(t *testing.T) {
	t.Run("through the submit context", func(t *testing.T) {
		s, _ := newTestScheduler(t, baseOptions())
		release := occupyHeavy(t, s, "blocker")

		ctx, cancel := context.WithCancel(context.Background())
		var ran atomic.Bool
		h, err := s.Submit(ctx, Task{
			ID:   "queued",
			Lane: LaneHeavy,
			Run: func(context.Context) error {
				ran.Store(true)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		cancel()
		waitClosed(t, h.Done(), "queued task cancellation")
		if !errors.Is(h.Err(), speech.ErrCanceled) {
			t.Fatalf("Err() = %v, want canceled", h.Err())
		}
		if ran.Load() {
			t.Fatal("the canceled task ran")
		}
		if h.Started() {
			t.Fatal("the canceled task reports that it started")
		}
		if got := s.Stats().Canceled; got != 1 {
			t.Fatalf("Canceled = %d, want 1", got)
		}
		close(release)
	})

	t.Run("through the handle", func(t *testing.T) {
		s, _ := newTestScheduler(t, baseOptions())
		release := occupyHeavy(t, s, "blocker")

		var ran atomic.Bool
		h, err := s.Submit(context.Background(), Task{
			ID:   "queued",
			Lane: LaneHeavy,
			Run: func(context.Context) error {
				ran.Store(true)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		h.Cancel()
		h.Cancel() // idempotent
		waitClosed(t, h.Done(), "queued task cancellation")
		if !errors.Is(h.Err(), speech.ErrCanceled) {
			t.Fatalf("Err() = %v, want canceled", h.Err())
		}
		if ran.Load() {
			t.Fatal("the canceled task ran")
		}
		if got := s.Stats().Canceled; got != 1 {
			t.Fatalf("Canceled = %d, want 1", got)
		}
		close(release)
	})
}

func TestRunningTaskCanBeCanceled(t *testing.T) {
	t.Run("the run error is visible", func(t *testing.T) {
		s, _ := newTestScheduler(t, baseOptions())
		started := make(chan struct{})
		h, err := s.Submit(context.Background(), Task{
			ID:   "running",
			Lane: LaneHeavy,
			Run: func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			},
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		waitClosed(t, started, "task start")
		h.Cancel()
		waitClosed(t, h.Done(), "task cancellation")
		if !errors.Is(h.Err(), context.Canceled) {
			t.Fatalf("Err() = %v, want context.Canceled", h.Err())
		}
		if !h.Started() {
			t.Fatal("Started() = false, want true")
		}
	})

	t.Run("a canceled task that returns nil reports canceled", func(t *testing.T) {
		s, _ := newTestScheduler(t, baseOptions())
		started := make(chan struct{})
		h, err := s.Submit(context.Background(), Task{
			ID:   "running",
			Lane: LaneHeavy,
			Run: func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit: %v", err)
		}
		waitClosed(t, started, "task start")
		h.Cancel()
		waitClosed(t, h.Done(), "task cancellation")
		if !errors.Is(h.Err(), speech.ErrCanceled) {
			t.Fatalf("Err() = %v, want canceled", h.Err())
		}
	})
}

func TestQueuedTaskExpiresBeforeItRuns(t *testing.T) {
	var aheadSeen float64 = -1
	opts := baseOptions()
	opts.QueueWaitTimeout = func(ahead float64) time.Duration {
		aheadSeen = ahead
		return time.Second
	}
	s, clk := newTestScheduler(t, opts)
	release := occupyHeavy(t, s, "blocker")

	// A queued task with audio contributes to the budget of the next one.
	if _, err := s.Submit(context.Background(), Task{
		ID:           "audio",
		Lane:         LaneHeavy,
		AudioSeconds: 3,
		Run:          func(context.Context) error { return nil },
	}); err != nil {
		t.Fatalf("submit audio: %v", err)
	}
	var ran atomic.Bool
	h, err := s.Submit(context.Background(), Task{
		ID:   "expired",
		Lane: LaneHeavy,
		Run: func(context.Context) error {
			ran.Store(true)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("submit expired: %v", err)
	}
	if aheadSeen != 3 {
		t.Fatalf("ahead audio seconds = %v, want 3", aheadSeen)
	}

	clk.Advance(2 * time.Second)
	close(release)

	waitClosed(t, h.Done(), "queue timeout")
	if ran.Load() {
		t.Fatal("the expired task ran")
	}
	if speech.CodeOf(h.Err()) != speech.CodeDeadlineExceeded {
		t.Fatalf("Err() = %v, want DEADLINE_EXCEEDED", h.Err())
	}
	// Both queued tasks expired: the task that carries the audio and the
	// task that was submitted behind it.
	if got := s.Stats().QueueTimedOut; got != 2 {
		t.Fatalf("QueueTimedOut = %d, want 2", got)
	}
}

func TestLightLaneRunsSeveralTasksAtOnce(t *testing.T) {
	opts := baseOptions()
	opts.LightSlots = 3
	s, _ := newTestScheduler(t, opts)

	arrived := make(chan struct{}, 3)
	release := make(chan struct{})
	handles := make([]Handle, 0, 3)
	for i := 0; i < 3; i++ {
		h, err := s.Submit(context.Background(), Task{
			ID:   fmt.Sprintf("l%d", i),
			Lane: LaneLight,
			Run: func(ctx context.Context) error {
				arrived <- struct{}{}
				<-release
				return nil
			},
		})
		if err != nil {
			t.Fatalf("submit l%d: %v", i, err)
		}
		handles = append(handles, h)
	}
	// All three tasks have to run at the same time, otherwise this blocks.
	for i := 0; i < 3; i++ {
		waitClosed(t, arrived, "light task arrival")
	}
	close(release)
	waitAll(t, handles)
}

func TestControlLaneStartsWhileHeavyIsBusy(t *testing.T) {
	opts := baseOptions()
	opts.MaxHeavyQueue = 2
	s, _ := newTestScheduler(t, opts)
	release := occupyHeavy(t, s, "blocker")

	// Saturate the heavy queue as well.
	var queued []Handle
	for i := 0; i < 2; i++ {
		h, err := s.Submit(context.Background(), Task{
			ID:   fmt.Sprintf("queued-%d", i),
			Lane: LaneHeavy,
			Run:  func(context.Context) error { return nil },
		})
		if err != nil {
			t.Fatalf("submit queued-%d: %v", i, err)
		}
		queued = append(queued, h)
	}
	if got := s.Stats().HeavyQueued; got != 2 {
		t.Fatalf("HeavyQueued = %d, want 2", got)
	}

	started := make(chan struct{})
	h, err := s.Submit(context.Background(), Task{
		ID:   "control",
		Lane: LaneControl,
		Run: func(ctx context.Context) error {
			close(started)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("submit control: %v", err)
	}
	waitClosed(t, started, "control task start")
	if got := s.Stats().HeavyRunning; got != 1 {
		t.Fatalf("HeavyRunning = %d, want 1", got)
	}
	close(release)
	waitAll(t, append(queued, h))
}

func TestControlLaneReportsBackpressure(t *testing.T) {
	opts := baseOptions()
	opts.MaxControl = 1
	s, _ := newTestScheduler(t, opts)

	release := make(chan struct{})
	started := make(chan struct{})
	h1, err := s.Submit(context.Background(), Task{
		ID:   "control-1",
		Lane: LaneControl,
		Run: func(ctx context.Context) error {
			close(started)
			<-release
			return nil
		},
	})
	if err != nil {
		t.Fatalf("submit control-1: %v", err)
	}
	waitClosed(t, started, "control task start")

	var ran atomic.Bool
	if _, err := s.Submit(context.Background(), Task{
		ID:   "control-2",
		Lane: LaneControl,
		Run: func(context.Context) error {
			ran.Store(true)
			return nil
		},
	}); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("code = %s, want BACKPRESSURE", speech.CodeOf(err))
	}
	if ran.Load() {
		t.Fatal("the rejected control task ran")
	}
	close(release)
	waitAll(t, []Handle{h1})
}

func TestRunErrorIsVisibleAndWaitHonorsContext(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())

	sentinel := errors.New("decode failed")
	h, err := s.Submit(context.Background(), Task{
		ID:   "failing",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return sentinel },
	})
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	waitClosed(t, h.Done(), "task completion")
	if !errors.Is(h.Err(), sentinel) {
		t.Fatalf("Err() = %v, want %v", h.Err(), sentinel)
	}

	// A waiting caller can give up without stopping the task.
	release := make(chan struct{})
	started := make(chan struct{})
	h2, err := s.Submit(context.Background(), Task{
		ID:   "slow",
		Lane: LaneHeavy,
		Run: func(ctx context.Context) error {
			close(started)
			<-release
			return nil
		},
	})
	if err != nil {
		t.Fatalf("submit slow: %v", err)
	}
	waitClosed(t, started, "slow task start")
	waitCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := h2.Wait(waitCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Wait() = %v, want DeadlineExceeded", err)
	}
	if s.Stats().HeavyRunning != 1 {
		t.Fatal("the task stopped when the waiter gave up")
	}
	close(release)
	waitAll(t, []Handle{h2})
}

func TestCloseRejectsSubmitsAndIsIdempotent(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	if err := s.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := s.Submit(context.Background(), Task{
		ID:   "late",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return nil },
	}); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("code = %s, want UNAVAILABLE", speech.CodeOf(err))
	}
	if err := s.Close(context.Background()); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestCloseCancelsTasksAndLeaksNoGoroutines(t *testing.T) {
	before := runtime.NumGoroutine()

	s, _ := newTestScheduler(t, baseOptions())

	// The heavy slot is held by a task that only returns when its
	// context is canceled.
	blockerStarted := make(chan struct{})
	blocker, err := s.Submit(context.Background(), Task{
		ID:   "blocker",
		Lane: LaneHeavy,
		Run: func(ctx context.Context) error {
			close(blockerStarted)
			<-ctx.Done()
			return ctx.Err()
		},
	})
	if err != nil {
		t.Fatalf("submit blocker: %v", err)
	}
	waitClosed(t, blockerStarted, "blocker start")

	queued, err := s.Submit(context.Background(), Task{
		ID:   "queued",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("submit queued: %v", err)
	}

	// A light task runs in parallel to the heavy slot.
	runningStarted := make(chan struct{})
	running, err := s.Submit(context.Background(), Task{
		ID:   "running",
		Lane: LaneLight,
		Run: func(ctx context.Context) error {
			close(runningStarted)
			<-ctx.Done()
			return ctx.Err()
		},
	})
	if err != nil {
		t.Fatalf("submit running: %v", err)
	}
	waitClosed(t, runningStarted, "running task start")

	if err := s.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	waitClosed(t, queued.Done(), "queued task cancellation")
	waitClosed(t, running.Done(), "running task cancellation")
	waitClosed(t, blocker.Done(), "blocker cancellation")
	if !errors.Is(queued.Err(), speech.ErrCanceled) {
		t.Fatalf("queued Err() = %v, want canceled", queued.Err())
	}
	if !errors.Is(running.Err(), context.Canceled) {
		t.Fatalf("running Err() = %v, want context.Canceled", running.Err())
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutine leak: before = %d, after = %d", before, runtime.NumGoroutine())
}

func TestConcurrentSubmitCancelAndWait(t *testing.T) {
	opts := baseOptions()
	opts.MaxHeavyQueue = 128
	s, _ := newTestScheduler(t, opts)

	const workers = 100
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(i int) {
			defer wg.Done()
			h, err := s.Submit(context.Background(), Task{
				ID:        fmt.Sprintf("c%03d", i),
				Lane:      LaneHeavy,
				SessionID: fmt.Sprintf("session-%d", i%7),
				Run: func(ctx context.Context) error {
					select {
					case <-ctx.Done():
						return ctx.Err()
					default:
					}
					return nil
				},
			})
			if err != nil {
				t.Errorf("submit %d: %v", i, err)
				return
			}
			if i%3 == 0 {
				h.Cancel()
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := h.Wait(ctx); err != nil {
				t.Errorf("wait %d: %v", i, err)
			}
		}(i)
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("concurrent submit, cancel and wait deadlocked")
	}

	stats := s.Stats()
	if stats.Submitted != workers {
		t.Fatalf("Submitted = %d, want %d", stats.Submitted, workers)
	}
	inFlight := int64(stats.HeavyRunning + stats.LightRunning + stats.ControlRunning)
	queued := int64(stats.HeavyQueued + stats.LightQueued)
	if stats.Completed+stats.Canceled+stats.QueueTimedOut+inFlight+queued != stats.Submitted {
		t.Fatalf("counters are inconsistent: %+v", stats)
	}
}

func TestEventsMatchStats(t *testing.T) {
	var mu sync.Mutex
	var events []Event
	opts := baseOptions()
	opts.OnEvent = func(ev Event) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, ev)
	}
	s, _ := newTestScheduler(t, opts)

	release := occupyHeavy(t, s, "blocker")

	handles := make([]Handle, 0, 4)
	for _, id := range []string{"h1", "h2"} {
		h, err := s.Submit(context.Background(), Task{
			ID:   id,
			Lane: LaneHeavy,
			Run:  func(context.Context) error { return nil },
		})
		if err != nil {
			t.Fatalf("submit %q: %v", id, err)
		}
		handles = append(handles, h)
	}
	light, err := s.Submit(context.Background(), Task{
		ID:   "l1",
		Lane: LaneLight,
		Run:  func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("submit l1: %v", err)
	}
	handles = append(handles, light)

	canceled, err := s.Submit(context.Background(), Task{
		ID:   "canceled",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatalf("submit canceled: %v", err)
	}
	canceled.Cancel()

	if _, err := s.Submit(context.Background(), Task{
		ID:   "",
		Lane: LaneHeavy,
		Run:  func(context.Context) error { return nil },
	}); err == nil {
		t.Fatal("expected the empty ID to be rejected")
	}

	close(release)
	waitAll(t, handles)
	waitClosed(t, canceled.Done(), "canceled task")

	mu.Lock()
	snapshot := make([]Event, len(events))
	copy(snapshot, events)
	mu.Unlock()

	started := map[string]int{}
	finished := map[string]int{}
	canceledEvents := map[string]int{}
	rejected := 0
	timeouts := 0
	for _, ev := range snapshot {
		switch ev.Type {
		case EventStarted:
			started[ev.TaskID]++
		case EventFinished:
			finished[ev.TaskID]++
		case EventCanceled:
			canceledEvents[ev.TaskID]++
		case EventRejected:
			rejected++
		case EventQueueTimeout:
			timeouts++
		}
	}

	// Every started task finishes exactly once.
	if len(started) != len(finished) {
		t.Fatalf("started %v, finished %v", started, finished)
	}
	for id, n := range started {
		if finished[id] != n {
			t.Fatalf("task %q started %d times and finished %d times", id, n, finished[id])
		}
	}
	if canceledEvents["canceled"] != 1 {
		t.Fatalf("cancellation events = %v, want one for the canceled task", canceledEvents)
	}
	if rejected != 1 {
		t.Fatalf("rejection events = %d, want 1", rejected)
	}
	if timeouts != 0 {
		t.Fatalf("timeout events = %d, want 0", timeouts)
	}

	stats := s.Stats()
	if stats.Rejected != int64(rejected) {
		t.Fatalf("Rejected = %d, want %d", stats.Rejected, rejected)
	}
	inFlight := int64(stats.HeavyRunning + stats.LightRunning + stats.ControlRunning)
	queued := int64(stats.HeavyQueued + stats.LightQueued)
	if stats.Submitted != stats.Completed+stats.Canceled+stats.QueueTimedOut+inFlight+queued {
		t.Fatalf("counters are inconsistent: %+v", stats)
	}
}

// TestSessionStateIsReleased checks that the fairness state of a session is
// dropped once the session has no heavy task queued or running, so that the
// map does not grow with the number of sessions a long-lived scheduler sees.
func TestSessionStateIsReleased(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	ctx := context.Background()

	countSessions := func() int {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.sessions)
	}

	for i := 0; i < 200; i++ {
		h, err := s.Submit(ctx, Task{
			ID:        fmt.Sprintf("task-%d", i),
			Lane:      LaneHeavy,
			SessionID: fmt.Sprintf("session-%d", i),
			Run:       func(context.Context) error { return nil },
		})
		if err != nil {
			t.Fatalf("Submit %d: %v", i, err)
		}
		if err := h.Wait(ctx); err != nil {
			t.Fatalf("Wait %d: %v", i, err)
		}
	}
	if kept := countSessions(); kept != 0 {
		t.Fatalf("session states kept after 200 finished sessions = %d, want 0", kept)
	}

	block := make(chan struct{})
	started := make(chan struct{})
	h1, err := s.Submit(ctx, Task{ID: "blocker", Lane: LaneHeavy, SessionID: "busy", Run: func(context.Context) error {
		close(started)
		<-block
		return nil
	}})
	if err != nil {
		t.Fatalf("Submit blocker: %v", err)
	}
	<-started
	h2, err := s.Submit(ctx, Task{ID: "queued", Lane: LaneHeavy, SessionID: "busy", Run: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatalf("Submit queued: %v", err)
	}
	if kept := countSessions(); kept != 1 {
		t.Fatalf("session states while one session is busy = %d, want 1", kept)
	}

	h3, err := s.Submit(ctx, Task{ID: "cancelled", Lane: LaneHeavy, SessionID: "gone", Run: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatalf("Submit cancelled: %v", err)
	}
	h3.Cancel()
	if kept := countSessions(); kept != 1 {
		t.Fatalf("session states after cancelling a queued task = %d, want 1 (only the busy session)", kept)
	}

	close(block)
	if err := h1.Wait(ctx); err != nil {
		t.Fatalf("Wait blocker: %v", err)
	}
	if err := h2.Wait(ctx); err != nil {
		t.Fatalf("Wait queued: %v", err)
	}
	if kept := countSessions(); kept != 0 {
		t.Fatalf("session states after everything finished = %d, want 0", kept)
	}
}
