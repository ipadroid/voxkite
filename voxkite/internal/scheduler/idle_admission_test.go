package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func idleError(t *testing.T, h Handle, err error, code speech.Code) {
	t.Helper()
	var se *speech.Error
	if h != nil || !errors.As(err, &se) || se.Code != code {
		t.Fatalf("handle=%v error=%v, want nil and %s", h, err, code)
	}
	if code == speech.CodeBackpressure && !se.Retryable {
		t.Fatal("backpressure must be retryable")
	}
}

func TestIdleAdmissionRunningRetryAndQueue(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	task := Task{ID: "idle", Lane: LaneHeavy, IdleOnly: true, Run: func(context.Context) error { close(started); <-release; return nil }}
	h, err := s.Submit(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, started, "idle start")
	var ran atomic.Bool
	retry := Task{ID: "retry", Lane: LaneHeavy, IdleOnly: true, Run: func(context.Context) error { ran.Store(true); return nil }}
	rejected, err := s.Submit(context.Background(), retry)
	idleError(t, rejected, err, speech.CodeBackpressure)
	queued, err := s.Submit(context.Background(), Task{ID: "regular", Lane: LaneHeavy, Run: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if st := s.Stats(); st.Submitted != 2 || st.Rejected != 1 || st.HeavyQueued != 1 {
		t.Fatalf("stats: %+v", st)
	}
	queued.Cancel()
	waitClosed(t, queued.Done(), "queued cancellation")
	if !errors.Is(queued.Err(), speech.ErrCanceled) {
		t.Fatalf("cancel: %v", queued.Err())
	}
	var regularRan atomic.Bool
	regular, err := s.Submit(context.Background(), Task{ID: "regular", Lane: LaneHeavy, Run: func(context.Context) error {
		regularRan.Store(true)
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	if regular.Started() {
		t.Fatal("regular task started while the idle-only task held the slot")
	}
	once.Do(func() { close(release) })
	waitClosed(t, h.Done(), "idle completion")
	if h.Err() != nil || ran.Load() {
		t.Fatalf("idle error=%v rejected ran=%v", h.Err(), ran.Load())
	}
	waitClosed(t, regular.Done(), "regular completion")
	if regular.Err() != nil || !regularRan.Load() {
		t.Fatalf("regular error=%v ran=%v", regular.Err(), regularRan.Load())
	}
	h, err = s.Submit(context.Background(), retry)
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, h.Done(), "retry completion")
	if h.Err() != nil || !ran.Load() {
		t.Fatalf("retry error=%v ran=%v", h.Err(), ran.Load())
	}
	if st := s.Stats(); st.Submitted != 4 || st.Rejected != 1 || st.Canceled != 1 || st.HeavyQueued != 0 {
		t.Fatalf("stats: %+v", st)
	}
}

func TestIdleAdmissionOtherLanes(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	for _, lane := range []Lane{LaneLight, LaneControl} {
		h, err := s.Submit(context.Background(), Task{ID: fmt.Sprint(lane), Lane: lane, IdleOnly: true, Run: func(context.Context) error { t.Error("rejected task ran"); return nil }})
		idleError(t, h, err, speech.CodeInvalidArgument)
	}
	if st := s.Stats(); st.Submitted != 0 || st.Rejected != 2 {
		t.Fatalf("stats: %+v", st)
	}
}

func TestIdleAdmissionConcurrent(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	const n = 16
	start := make(chan struct{})
	type result struct {
		h   Handle
		err error
	}
	results := make(chan result, n)
	for i := 0; i < n; i++ {
		go func(i int) {
			<-start
			h, err := s.Submit(context.Background(), Task{ID: fmt.Sprint(i), Lane: LaneHeavy, IdleOnly: true, Run: func(context.Context) error { <-release; return nil }})
			results <- result{h, err}
		}(i)
	}
	close(start)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var accepted Handle
	for i := 0; i < n; i++ {
		var r result
		select {
		case r = <-results:
		case <-ctx.Done():
			t.Fatal("timed out waiting for concurrent submit results")
		}
		if r.err == nil {
			if accepted != nil {
				t.Fatal("more than one accepted")
			}
			accepted = r.h
		} else {
			idleError(t, r.h, r.err, speech.CodeBackpressure)
		}
	}
	if accepted == nil {
		t.Fatal("none accepted")
	}
	if st := s.Stats(); st.Submitted != 1 || st.Rejected != n-1 {
		t.Fatalf("stats: %+v", st)
	}
	once.Do(func() { close(release) })
	waitClosed(t, accepted.Done(), "concurrent completion")
	if accepted.Err() != nil {
		t.Fatal(accepted.Err())
	}
}

func TestIdleAdmissionQueuedWithoutRunning(t *testing.T) {
	s := &Scheduler{opts: baseOptions(), activeIDs: make(map[string]struct{})}
	// A scheduler without workers makes the queue-only state deterministic.
	s.mu.Lock()
	s.heavyQ = append(s.heavyQ, &taskState{id: "fixture"})
	s.mu.Unlock()
	h, err := s.Submit(context.Background(), Task{ID: "idle", Lane: LaneHeavy, IdleOnly: true, Run: func(context.Context) error { t.Error("rejected task ran"); return nil }})
	s.mu.Lock()
	s.heavyQ = nil
	s.mu.Unlock()
	idleError(t, h, err, speech.CodeBackpressure)
	if st := s.Stats(); st.Submitted != 0 || st.Rejected != 1 {
		t.Fatalf("stats: %+v", st)
	}
}

func TestIdleAdmissionRunningCancelReleasesSlot(t *testing.T) {
	s, _ := newTestScheduler(t, baseOptions())
	started := make(chan struct{})
	h, err := s.Submit(context.Background(), Task{ID: "cancel", Lane: LaneHeavy, IdleOnly: true, Run: func(ctx context.Context) error { close(started); <-ctx.Done(); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, started, "cancelable start")
	h.Cancel()
	waitClosed(t, h.Done(), "canceled completion")
	if !errors.Is(h.Err(), speech.ErrCanceled) {
		t.Fatalf("cancel: %v", h.Err())
	}
	h, err = s.Submit(context.Background(), Task{ID: "cancel", Lane: LaneHeavy, IdleOnly: true, Run: func(context.Context) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
	waitClosed(t, h.Done(), "post-cancel completion")
	if h.Err() != nil {
		t.Fatal(h.Err())
	}
	if st := s.Stats(); st.Submitted != 2 || st.Rejected != 0 || st.Canceled != 1 || st.HeavyRunning != 0 || st.HeavyQueued != 0 {
		t.Fatalf("stats: %+v", st)
	}
}
