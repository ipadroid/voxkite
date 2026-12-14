package model

import (
	"context"
	"errors"
	"fmt"
	"io"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestLifecycleStateMachine(t *testing.T) {
	rec := &lifecycleRecorder{}
	var closer *lifecycleCloser
	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			closer = &lifecycleCloser{counter: &lifecycleCounter{}}
			return closer, nil
		},
		OnEvent: rec.onEvent,
	})

	st := m.Status("unknown-model")
	if st.State != StateAbsent {
		t.Fatalf("Status(unknown).State = %s, want %s", st.State, StateAbsent)
	}
	if st.RefCount != 0 {
		t.Fatalf("Status(unknown).RefCount = %d, want 0", st.RefCount)
	}
	if st.LastErr != nil {
		t.Fatalf("Status(unknown).LastErr = %v, want nil", st.LastErr)
	}

	spec := speech.ModelSpec{ID: "state-machine"}
	lease := lifecycleAcquire(t, m, spec)
	if got := m.Status(spec.ID).State; got != StateReady {
		t.Fatalf("State = %s, want %s", got, StateReady)
	}
	if got := m.Status(spec.ID).LoadedAt; got.IsZero() {
		t.Fatal("LoadedAt is zero, want the load time")
	}

	lifecycleRelease(lease)
	if got := m.Status(spec.ID).State; got != StateReady {
		t.Fatalf("State after Release = %s, want %s", got, StateReady)
	}
	if got := m.Status(spec.ID).LastUsed; got.IsZero() {
		t.Fatal("LastUsed is zero, want the release time")
	}

	if err := m.Unload(context.Background(), spec.ID); err != nil {
		t.Fatalf("Unload() error = %v", err)
	}
	if closer.closeCount() != 1 {
		t.Fatalf("Closer.Close called %d times, want 1", closer.closeCount())
	}

	want := []ModelState{StateLoading, StateReady, StateUnloading, StateVerified}
	got := rec.lifecycleStates()
	if len(got) != len(want) {
		t.Fatalf("event sequence = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("event sequence = %v, want %v", got, want)
		}
	}
	events := rec.snapshot()
	if events[0].from != StateAbsent {
		t.Fatalf("first event from = %s, want %s", events[0].from, StateAbsent)
	}
	if events[0].modelID != spec.ID {
		t.Fatalf("first event model = %q, want %q", events[0].modelID, spec.ID)
	}
}

func TestLifecycleSingleflight(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	loaderCalled := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once

	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			once.Do(func() { close(loaderCalled) })
			<-release
			return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
		},
	})

	const n = 32
	spec := speech.ModelSpec{ID: "singleflight"}
	results := make(chan *Lease, n)
	errs := make(chan error, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease, err := m.Acquire(context.Background(), spec)
			if err != nil {
				errs <- err
				return
			}
			results <- lease
		}()
	}

	<-loaderCalled
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		t.Fatalf("Acquire() error = %v", err)
	}
	leases := make([]*Lease, 0, n)
	for lease := range results {
		lifecycleTrack(lease, 1)
		leases = append(leases, lease)
	}
	if len(leases) != n {
		t.Fatalf("got %d leases, want %d", len(leases), n)
	}

	mu.Lock()
	got := calls
	mu.Unlock()
	if got != 1 {
		t.Fatalf("Loader called %d times, want 1", got)
	}

	seen := make(map[*Lease]bool, n)
	for _, lease := range leases {
		if seen[lease] {
			t.Fatal("two callers received the same lease pointer")
		}
		seen[lease] = true
	}

	if st := m.Status(spec.ID); st.RefCount != n {
		t.Fatalf("RefCount = %d, want %d", st.RefCount, n)
	}
	for _, lease := range leases {
		lifecycleRelease(lease)
	}
	if st := m.Status(spec.ID); st.RefCount != 0 {
		t.Fatalf("RefCount = %d after releasing all leases, want 0", st.RefCount)
	}
}

func TestLifecycleLoadFailureFallback(t *testing.T) {
	cases := []struct {
		name      string
		verifyErr error
		wantState ModelState
	}{
		{name: "verify ok falls back to VERIFIED", verifyErr: nil, wantState: StateVerified},
		{name: "verify error falls back to ABSENT", verifyErr: errors.New("corrupt"), wantState: StateAbsent},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			calls := 0
			loadErr := speech.NewError(speech.CodeInternal, "load failed")
			loaderCalled := make(chan struct{})
			release := make(chan struct{})
			var once sync.Once
			rec := &lifecycleRecorder{}

			m := lifecycleNewManager(t, ManagerOptions{
				Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
					mu.Lock()
					calls++
					n := calls
					mu.Unlock()
					if n == 1 {
						once.Do(func() { close(loaderCalled) })
						<-release
						return nil, loadErr
					}
					return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
				},
				Verify:  func(spec speech.ModelSpec) error { return tc.verifyErr },
				OnEvent: rec.onEvent,
			})

			spec := speech.ModelSpec{ID: "failure"}
			errCh := make(chan error, 2)
			for i := 0; i < 2; i++ {
				go func() {
					_, err := m.Acquire(context.Background(), spec)
					errCh <- err
				}()
			}
			<-loaderCalled
			time.Sleep(50 * time.Millisecond)
			close(release)

			first := <-errCh
			second := <-errCh
			if first == nil || second == nil {
				t.Fatalf("Acquire() errors = %v / %v, want the load error", first, second)
			}
			if first != second {
				t.Fatalf("waiters received different errors: %v and %v", first, second)
			}
			if !errors.Is(first, loadErr) {
				t.Fatalf("error %v does not wrap the loader error", first)
			}

			states := rec.lifecycleStates()
			want := []ModelState{StateLoading, StateFailed, tc.wantState}
			if len(states) != len(want) {
				t.Fatalf("event sequence = %v, want %v", states, want)
			}
			for i := range want {
				if states[i] != want[i] {
					t.Fatalf("event sequence = %v, want %v", states, want)
				}
			}

			st := m.Status(spec.ID)
			if st.State != tc.wantState {
				t.Fatalf("State = %s, want %s", st.State, tc.wantState)
			}
			if st.RefCount != 0 {
				t.Fatalf("RefCount = %d after a failed load, want 0", st.RefCount)
			}
			if st.LastErr == nil {
				t.Fatal("LastErr = nil, want the load error")
			}
			if st.Retryable {
				t.Fatal("Retryable = true, want false for a non retryable loader error")
			}

			// The failed result must not be reused: the next Acquire loads again.
			lease := lifecycleAcquire(t, m, spec)
			mu.Lock()
			got := calls
			mu.Unlock()
			if got != 2 {
				t.Fatalf("Loader called %d times, want 2", got)
			}
			if st := m.Status(spec.ID); st.State != StateReady {
				t.Fatalf("State = %s, want %s", st.State, StateReady)
			}
			if st := m.Status(spec.ID); st.LastErr != nil {
				t.Fatalf("LastErr = %v after a successful load, want nil", st.LastErr)
			}
			lifecycleRelease(lease)
		})
	}
}

func TestLifecycleAcquireWithCanceledContext(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
		},
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	lease, err := m.Acquire(ctx, speech.ModelSpec{ID: "pre-canceled"})
	if err == nil {
		t.Fatal("Acquire() error = nil, want CANCELED")
	}
	if lease != nil {
		t.Fatal("Acquire() returned a lease, want nil")
	}
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("code = %s, want %s", speech.CodeOf(err), speech.CodeCanceled)
	}
	mu.Lock()
	got := calls
	mu.Unlock()
	if got != 0 {
		t.Fatalf("Loader called %d times, want 0", got)
	}
}

func TestLifecycleWaitingCallerCancel(t *testing.T) {
	var mu sync.Mutex
	calls := 0
	loaderCalled := make(chan struct{})
	release := make(chan struct{})

	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			close(loaderCalled)
			<-release
			return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
		},
	})

	spec := speech.ModelSpec{ID: "waiter-cancel"}
	ctx, cancel := context.WithCancel(context.Background())
	canceledErr := make(chan error, 1)
	okLease := make(chan *Lease, 1)
	okErr := make(chan error, 1)

	go func() {
		_, err := m.Acquire(ctx, spec)
		canceledErr <- err
	}()
	go func() {
		lease, err := m.Acquire(context.Background(), spec)
		if err != nil {
			okErr <- err
			return
		}
		okLease <- lease
	}()

	<-loaderCalled
	time.Sleep(50 * time.Millisecond)
	cancel()

	select {
	case err := <-canceledErr:
		if err == nil {
			t.Fatal("Acquire() error = nil, want CANCELED")
		}
		if speech.CodeOf(err) != speech.CodeCanceled {
			t.Fatalf("code = %s, want %s", speech.CodeOf(err), speech.CodeCanceled)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the canceled caller did not return")
	}

	// The load must still be running for the other caller.
	if st := m.Status(spec.ID); st.State != StateLoading {
		t.Fatalf("State = %s, want %s while the load is running", st.State, StateLoading)
	}

	close(release)
	var lease *Lease
	select {
	case err := <-okErr:
		t.Fatalf("Acquire() error = %v, want a lease", err)
	case lease = <-okLease:
	case <-time.After(2 * time.Second):
		t.Fatal("the remaining caller did not get a lease")
	}

	mu.Lock()
	got := calls
	mu.Unlock()
	if got != 1 {
		t.Fatalf("Loader called %d times, want 1", got)
	}
	if st := m.Status(spec.ID); st.RefCount != 1 {
		t.Fatalf("RefCount = %d, want 1", st.RefCount)
	}
	if st := m.Status(spec.ID); st.State != StateReady {
		t.Fatalf("State = %s, want %s", st.State, StateReady)
	}
	lifecycleRelease(lease)
}

func TestLifecycleLoadTimeout(t *testing.T) {
	m := lifecycleNewManager(t, ManagerOptions{
		LoadTimeout: 50 * time.Millisecond,
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})

	spec := speech.ModelSpec{ID: "timeout"}
	lease, err := m.Acquire(context.Background(), spec)
	if err == nil {
		t.Fatal("Acquire() error = nil, want a timeout")
	}
	if lease != nil {
		t.Fatal("Acquire() returned a lease, want nil")
	}
	if speech.CodeOf(err) != speech.CodeDeadlineExceeded {
		t.Fatalf("code = %s, want %s", speech.CodeOf(err), speech.CodeDeadlineExceeded)
	}
	if !speech.Retryable(err) {
		t.Fatal("the timeout error is not retryable")
	}

	st := m.Status(spec.ID)
	if st.State != StateVerified {
		t.Fatalf("State = %s, want %s", st.State, StateVerified)
	}
	if st.LastErr == nil {
		t.Fatal("LastErr = nil, want the timeout error")
	}
	if !st.Retryable {
		t.Fatal("Retryable = false, want true for a timeout")
	}
	if st.RefCount != 0 {
		t.Fatalf("RefCount = %d, want 0", st.RefCount)
	}
}

func TestLifecycleUnloadConflict(t *testing.T) {
	var closer *lifecycleCloser
	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			closer = &lifecycleCloser{counter: &lifecycleCounter{}}
			return closer, nil
		},
	})

	spec := speech.ModelSpec{ID: "conflict"}
	first := lifecycleAcquire(t, m, spec)
	second := lifecycleAcquire(t, m, spec)

	err := m.Unload(context.Background(), spec.ID)
	if err == nil {
		t.Fatal("Unload() error = nil, want a conflict")
	}
	if speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("code = %s, want %s", speech.CodeOf(err), speech.CodeModelNotReady)
	}
	if !strings.Contains(err.Error(), "2") {
		t.Fatalf("error %q does not report the reference count", err.Error())
	}
	if closer.closeCount() != 0 {
		t.Fatal("the model was closed while leases were active")
	}
	if st := m.Status(spec.ID); st.State != StateReady {
		t.Fatalf("State = %s, want %s", st.State, StateReady)
	}

	lifecycleRelease(first)
	if err := m.Unload(context.Background(), spec.ID); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("Unload() error = %v, want a conflict while one lease is active", err)
	}

	lifecycleRelease(second)
	if err := m.Unload(context.Background(), spec.ID); err != nil {
		t.Fatalf("Unload() error = %v, want nil", err)
	}
	if closer.closeCount() != 1 {
		t.Fatalf("Closer.Close called %d times, want 1", closer.closeCount())
	}
	if err := m.Unload(context.Background(), spec.ID); err != nil {
		t.Fatalf("second Unload() error = %v, want nil", err)
	}
	if closer.closeCount() != 1 {
		t.Fatalf("Closer.Close called %d times, want 1", closer.closeCount())
	}
	if err := m.Unload(context.Background(), "never-loaded"); err != nil {
		t.Fatalf("Unload() of an absent model error = %v, want nil", err)
	}
}

func TestLifecycleIdleUnload(t *testing.T) {
	fake := mock.NewFakeClock(time.Unix(1700000000, 0))
	var closer *lifecycleCloser
	m := lifecycleNewManager(t, ManagerOptions{
		Clock:       fake,
		IdleTimeout: 5 * time.Second,
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			closer = &lifecycleCloser{counter: &lifecycleCounter{}}
			return closer, nil
		},
	})

	spec := speech.ModelSpec{ID: "idle"}
	lease := lifecycleAcquire(t, m, spec)
	lifecycleRelease(lease)

	fake.Advance(4 * time.Second)
	if st := m.Status(spec.ID); st.State != StateReady {
		t.Fatalf("State = %s, want %s after 4s", st.State, StateReady)
	}
	if closer.closeCount() != 0 {
		t.Fatal("the model was closed before the idle timeout expired")
	}

	fake.Advance(1 * time.Second)
	lifecycleWaitFor(t, 2*time.Second, "the idle unload", func() bool {
		return m.Status(spec.ID).State == StateVerified
	})
	if closer.closeCount() != 1 {
		t.Fatalf("Closer.Close called %d times, want 1", closer.closeCount())
	}
	if n := closer.closedWithLeases(); n != 0 {
		t.Fatalf("the model was closed with %d outstanding leases, want 0", n)
	}
}

func TestLifecycleIdleRaceWithAcquire(t *testing.T) {
	for i := 0; i < 200; i++ {
		fake := mock.NewFakeClock(time.Unix(1700000000, 0))
		var mu sync.Mutex
		var closers []*lifecycleCloser
		m := lifecycleNewManager(t, ManagerOptions{
			Clock:       fake,
			IdleTimeout: time.Second,
			Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
				mu.Lock()
				defer mu.Unlock()
				c := &lifecycleCloser{counter: &lifecycleCounter{}}
				closers = append(closers, c)
				return c, nil
			},
		})

		spec := speech.ModelSpec{ID: "idle-race"}
		lease := lifecycleAcquire(t, m, spec)
		lifecycleRelease(lease)

		start := make(chan struct{})
		acquired := make(chan *Lease, 1)
		acquireErr := make(chan error, 1)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			fake.Advance(time.Second)
		}()
		go func() {
			defer wg.Done()
			<-start
			next, err := m.Acquire(context.Background(), spec)
			if err != nil {
				acquireErr <- err
				return
			}
			acquired <- next
		}()
		close(start)
		wg.Wait()

		select {
		case err := <-acquireErr:
			t.Fatalf("iteration %d: Acquire() error = %v", i, err)
		default:
		}
		var next *Lease
		select {
		case next = <-acquired:
		default:
			t.Fatalf("iteration %d: the caller did not get a lease", i)
		}
		lifecycleTrack(next, 1)

		mu.Lock()
		first := closers[0]
		mu.Unlock()
		if n := first.closedWithLeases(); n > 0 {
			t.Fatalf("iteration %d: the model was closed with %d outstanding leases", i, n)
		}
		st := m.Status(spec.ID)
		if st.State != StateReady || st.RefCount != 1 {
			t.Fatalf("iteration %d: status = %+v, want READY with RefCount 1", i, st)
		}

		lifecycleRelease(next)
		if err := m.Close(); err != nil {
			t.Fatalf("iteration %d: Close() error = %v", i, err)
		}
	}
}

func TestLifecycleClose(t *testing.T) {
	before := runtime.NumGoroutine()
	var mu sync.Mutex
	var closers []*lifecycleCloser
	m := lifecycleNewManager(t, ManagerOptions{
		IdleTimeout: time.Second,
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			mu.Lock()
			defer mu.Unlock()
			c := &lifecycleCloser{counter: &lifecycleCounter{}}
			closers = append(closers, c)
			return c, nil
		},
	})

	spec := speech.ModelSpec{ID: "close"}
	lease := lifecycleAcquire(t, m, spec)

	if err := m.Close(); err == nil {
		t.Fatal("Close() error = nil, want a conflict while a lease is active")
	} else if speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("code = %s, want %s", speech.CodeOf(err), speech.CodeModelNotReady)
	}
	if st := m.Status(spec.ID); st.State != StateReady {
		t.Fatalf("State = %s, want %s", st.State, StateReady)
	}
	mu.Lock()
	closed := closers[0].closeCount()
	mu.Unlock()
	if closed != 0 {
		t.Fatal("the model was closed while a lease was active")
	}

	lifecycleRelease(lease)
	if err := m.Close(); err != nil {
		t.Fatalf("Close() error = %v, want nil", err)
	}
	mu.Lock()
	closed = closers[0].closeCount()
	mu.Unlock()
	if closed != 1 {
		t.Fatalf("Closer.Close called %d times, want 1", closed)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second Close() error = %v, want nil", err)
	}
	mu.Lock()
	closed = closers[0].closeCount()
	mu.Unlock()
	if closed != 1 {
		t.Fatalf("Closer.Close called %d times after an idempotent Close, want 1", closed)
	}

	lifecycleWaitFor(t, 2*time.Second, "the manager goroutines to exit", func() bool {
		return runtime.NumGoroutine() <= before+1
	})
}

func TestLifecycleBoundedState(t *testing.T) {
	var calls int
	m := lifecycleNewManager(t, ManagerOptions{Loader: lifecycleLoader(&calls, nil)})

	for i := 0; i < 1000; i++ {
		spec := speech.ModelSpec{ID: fmt.Sprintf("bounded-%d", i)}
		lease := lifecycleAcquire(t, m, spec)
		lifecycleRelease(lease)
		if err := m.Unload(context.Background(), spec.ID); err != nil {
			t.Fatalf("Unload(%q) error = %v", spec.ID, err)
		}
	}

	if got := len(m.entries); got != 0 {
		t.Fatalf("internal state entries = %d, want 0", got)
	}
	if got := len(m.Models()); got != 0 {
		t.Fatalf("Models() = %d entries, want 0", got)
	}
}

func TestLifecycleRetryableFlag(t *testing.T) {
	cases := []struct {
		name      string
		loaderErr error
		wantCode  speech.Code
		wantRetry bool
	}{
		{name: "retryable loader error", loaderErr: speech.NewError(speech.CodeUnavailable, "upstream down"), wantCode: speech.CodeUnavailable, wantRetry: true},
		{name: "non retryable loader error", loaderErr: speech.NewError(speech.CodeInternal, "broken"), wantCode: speech.CodeInternal, wantRetry: false},
		{name: "canceled load", loaderErr: context.Canceled, wantCode: speech.CodeCanceled, wantRetry: true},
		{name: "plain error", loaderErr: errors.New("boom"), wantCode: speech.CodeInternal, wantRetry: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := lifecycleNewManager(t, ManagerOptions{
				Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
					return nil, tc.loaderErr
				},
			})

			spec := speech.ModelSpec{ID: "retryable"}
			_, err := m.Acquire(context.Background(), spec)
			if err == nil {
				t.Fatal("Acquire() error = nil, want the loader error")
			}
			if got := speech.CodeOf(err); got != tc.wantCode {
				t.Fatalf("code = %s, want %s", got, tc.wantCode)
			}
			st := m.Status(spec.ID)
			if st.LastErr == nil {
				t.Fatal("LastErr = nil, want the loader error")
			}
			if st.Retryable != tc.wantRetry {
				t.Fatalf("Retryable = %v, want %v", st.Retryable, tc.wantRetry)
			}
			if st.State != StateVerified {
				t.Fatalf("State = %s, want %s", st.State, StateVerified)
			}
		})
	}
}

func TestLifecycleCloseCancelsInFlightLoad(t *testing.T) {
	loaderCalled := make(chan struct{})
	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			close(loaderCalled)
			<-ctx.Done()
			return nil, ctx.Err()
		},
	})

	spec := speech.ModelSpec{ID: "close-load"}
	acquireErr := make(chan error, 1)
	go func() {
		_, err := m.Acquire(context.Background(), spec)
		acquireErr <- err
	}()

	<-loaderCalled
	if err := m.Close(); err != nil {
		t.Fatalf("Close() error = %v, want nil", err)
	}

	select {
	case err := <-acquireErr:
		if err == nil {
			t.Fatal("Acquire() error = nil, want the canceled load error")
		}
		if speech.CodeOf(err) != speech.CodeCanceled {
			t.Fatalf("code = %s, want %s", speech.CodeOf(err), speech.CodeCanceled)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the caller did not get the canceled load error")
	}

	if _, err := m.Acquire(context.Background(), spec); err == nil {
		t.Fatal("Acquire() after Close error = nil, want an error")
	}
}

// lifecycleFailingCloser is a loaded model whose Close fails.
type lifecycleFailingCloser struct {
	err error
}

func (c *lifecycleFailingCloser) Close() error { return c.err }

// TestLifecycleUnloadReportsCloseError proves that the error of a failing
// model Close is not dropped: the unload still succeeds, but the
// UNLOADING -> VERIFIED transition carries the error to OnEvent.
func TestLifecycleUnloadReportsCloseError(t *testing.T) {
	rec := &lifecycleRecorder{}
	closeErr := errors.New("native free failed")
	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			return &lifecycleFailingCloser{err: closeErr}, nil
		},
		OnEvent: rec.onEvent,
	})

	spec := speech.ModelSpec{ID: "unload-close-error"}
	lease := lifecycleAcquire(t, m, spec)
	lifecycleRelease(lease)

	if err := m.Unload(context.Background(), spec.ID); err != nil {
		t.Fatalf("Unload() error = %v, want nil", err)
	}

	var found bool
	for _, event := range rec.snapshot() {
		if event.from != StateUnloading || event.to != StateVerified {
			continue
		}
		found = true
		if event.err == nil {
			t.Fatal("UNLOADING -> VERIFIED event err = nil, want the Close error")
		}
		if !errors.Is(event.err, closeErr) {
			t.Fatalf("event err = %v, want it to wrap %v", event.err, closeErr)
		}
	}
	if !found {
		t.Fatal("no UNLOADING -> VERIFIED event was reported")
	}
}
