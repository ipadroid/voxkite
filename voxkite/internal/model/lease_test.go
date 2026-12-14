package model

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// lifecycleCounter counts the leases that are outstanding for one loaded
// model generation.
type lifecycleCounter struct {
	mu sync.Mutex
	n  int
}

func (c *lifecycleCounter) inc() {
	c.mu.Lock()
	c.n++
	c.mu.Unlock()
}

func (c *lifecycleCounter) dec() {
	c.mu.Lock()
	c.n--
	c.mu.Unlock()
}

func (c *lifecycleCounter) get() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

// lifecycleCloser is a fake loaded model. It records how many leases were
// outstanding at the moment it was closed, so a test can prove that a model
// is never closed while it is still rented.
type lifecycleCloser struct {
	mu         sync.Mutex
	closes     int
	counter    *lifecycleCounter
	closedWith int
}

func (c *lifecycleCloser) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closes++
	c.closedWith = -1
	if c.counter != nil {
		c.closedWith = c.counter.get()
	}
	return nil
}

func (c *lifecycleCloser) closeCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closes
}

func (c *lifecycleCloser) closedWithLeases() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closedWith
}

// lifecycleTransition is one recorded state transition.
type lifecycleTransition struct {
	modelID string
	from    ModelState
	to      ModelState
	err     error
}

// lifecycleRecorder records the OnEvent callbacks of a Manager.
type lifecycleRecorder struct {
	mu     sync.Mutex
	events []lifecycleTransition
}

func (r *lifecycleRecorder) onEvent(modelID string, from, to ModelState, err error) {
	r.mu.Lock()
	r.events = append(r.events, lifecycleTransition{modelID: modelID, from: from, to: to, err: err})
	r.mu.Unlock()
}

func (r *lifecycleRecorder) snapshot() []lifecycleTransition {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]lifecycleTransition, len(r.events))
	copy(out, r.events)
	return out
}

// lifecycleStates returns the target state of every recorded transition.
func (r *lifecycleRecorder) lifecycleStates() []ModelState {
	events := r.snapshot()
	out := make([]ModelState, 0, len(events))
	for _, ev := range events {
		out = append(out, ev.to)
	}
	return out
}

// lifecycleNewManager builds a Manager with a deterministic clock.
func lifecycleNewManager(t *testing.T, opts ManagerOptions) *Manager {
	t.Helper()
	if opts.Clock == nil {
		opts.Clock = mock.NewFakeClock(time.Unix(1700000000, 0))
	}
	m, err := NewManager(opts)
	if err != nil {
		t.Fatalf("NewManager() error = %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m
}

// lifecycleLoader returns a Loader that always succeeds and counts calls.
func lifecycleLoader(calls *int, mu *sync.Mutex) Loader {
	return func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
		if mu != nil {
			mu.Lock()
		}
		*calls++
		if mu != nil {
			mu.Unlock()
		}
		return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
	}
}

// lifecycleTrack adjusts the outstanding lease counter of the model that the
// lease refers to. It must be called before Release.
func lifecycleTrack(lease *Lease, delta int) {
	closer, ok := lease.Model().(*lifecycleCloser)
	if !ok || closer.counter == nil {
		return
	}
	if delta > 0 {
		closer.counter.inc()
	} else {
		closer.counter.dec()
	}
}

// lifecycleAcquire acquires a lease and registers it with the model counter.
func lifecycleAcquire(t *testing.T, m *Manager, spec speech.ModelSpec) *Lease {
	t.Helper()
	lease, err := m.Acquire(context.Background(), spec)
	if err != nil {
		t.Fatalf("Acquire(%q) error = %v", spec.ID, err)
	}
	lifecycleTrack(lease, 1)
	return lease
}

// lifecycleRelease releases a lease and updates the model counter first, so
// that the counter never lags behind the manager reference count.
func lifecycleRelease(lease *Lease) {
	lifecycleTrack(lease, -1)
	lease.Release()
}

// lifecycleWaitFor waits until cond holds or the timeout expires.
func lifecycleWaitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, what)
}

func TestLifecycleLeaseReleaseIsIdempotent(t *testing.T) {
	var calls int
	m := lifecycleNewManager(t, ManagerOptions{Loader: lifecycleLoader(&calls, nil)})
	spec := speech.ModelSpec{ID: "lease-idem"}

	lease := lifecycleAcquire(t, m, spec)
	if lease.Model() == nil {
		t.Fatal("Model() = nil, want the loaded model before Release")
	}
	if got := lease.Spec().ID; got != spec.ID {
		t.Fatalf("Spec().ID = %q, want %q", got, spec.ID)
	}
	if got := m.Status(spec.ID).RefCount; got != 1 {
		t.Fatalf("RefCount = %d, want 1", got)
	}

	lifecycleRelease(lease)
	lifecycleRelease(lease)
	lifecycleRelease(lease)

	if lease.Model() != nil {
		t.Fatal("Model() != nil after Release")
	}
	if got := m.Status(spec.ID).RefCount; got != 0 {
		t.Fatalf("RefCount = %d after repeated Release, want 0", got)
	}
}

func TestLifecycleLeaseConcurrentRelease(t *testing.T) {
	var calls int
	m := lifecycleNewManager(t, ManagerOptions{Loader: lifecycleLoader(&calls, nil)})
	spec := speech.ModelSpec{ID: "lease-concurrent"}

	lease := lifecycleAcquire(t, m, spec)

	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			lease.Release()
		}()
	}
	wg.Wait()

	if got := m.Status(spec.ID).RefCount; got != 0 {
		t.Fatalf("RefCount = %d after concurrent Release, want 0", got)
	}
}

func TestLifecycleLeaseModelRaceWithRelease(t *testing.T) {
	var calls int
	m := lifecycleNewManager(t, ManagerOptions{Loader: lifecycleLoader(&calls, nil)})
	spec := speech.ModelSpec{ID: "lease-race"}

	lease := lifecycleAcquire(t, m, spec)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = lease.Model()
		}
	}()
	go func() {
		defer wg.Done()
		lease.Release()
	}()
	wg.Wait()

	if lease.Model() != nil {
		t.Fatal("Model() != nil after Release")
	}
}
