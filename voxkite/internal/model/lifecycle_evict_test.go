package model

import (
	"context"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type evictionObservedContext struct {
	context.Context
	checked chan struct{}
	checks  atomic.Int32
}

func (c *evictionObservedContext) Err() error {
	err := c.Context.Err()
	if c.checks.Add(1) == 1 {
		close(c.checked)
	}
	return err
}

func TestEvictIdleUsesLaterTimestamp(t *testing.T) {
	base := time.Unix(100, 0)
	a := &lifecycleEntry{id: "a", loadedAt: base.Add(2 * time.Second), lastUsed: base}
	b := &lifecycleEntry{id: "b", loadedAt: base, lastUsed: base.Add(time.Second)}
	if lifecycleEvictionBefore(a, b) || !lifecycleEvictionBefore(b, a) {
		t.Fatal("loaded time must override an older last-used time")
	}
}

func TestEvictIdleOrderingAndIdentity(t *testing.T) {
	clk := mock.NewFakeClock(time.Unix(100, 0))
	closers := make(map[string]*lifecycleCloser)
	m := lifecycleNewManager(t, ManagerOptions{Clock: clk, Loader: func(_ context.Context, s speech.ModelSpec) (io.Closer, error) {
		c := &lifecycleCloser{}
		closers[s.Path] = c
		return c, nil
	}})
	acquire := func(id, path string, identity *LoadIdentity) *Lease {
		t.Helper()
		s := speech.ModelSpec{ID: id, Path: path}
		var l *Lease
		var err error
		if identity == nil {
			l, err = m.Acquire(context.Background(), s)
		} else {
			l, err = m.AcquireWithIdentity(context.Background(), s, *identity)
		}
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	a, b := LoadIdentity{Task: "a", Provider: "p"}, LoadIdentity{Task: "b", Provider: "p"}
	acquire("z", "old", nil).Release()
	clk.Advance(time.Second)
	acquire("same", "legacy", nil).Release()
	acquire("same", "a", &a).Release()
	acquire("same", "b", &b).Release()
	active := acquire("same", "active", &LoadIdentity{Task: "active", Provider: "p"})
	acquire("aaa", "aaa", nil).Release()
	// LastUsed predates LoadedAt: the most recent of the two controls LRU.
	m.mu.Lock()
	m.entries["z"].lastUsed = time.Unix(1, 0)
	m.mu.Unlock()
	expected := []string{"old", "aaa", "legacy"}
	// Composite keys are hashed; their lexical order is the stable tiebreaker.
	if lifecycleIdentityKey(speech.ModelSpec{ID: "same", Path: "a"}, a) < lifecycleIdentityKey(speech.ModelSpec{ID: "same", Path: "b"}, b) {
		expected = append(expected, "a", "b")
	} else {
		expected = append(expected, "b", "a")
	}
	for _, name := range expected {
		ok, err := m.EvictIdle(context.Background())
		if err != nil || !ok || closers[name].closeCount() != 1 {
			t.Fatalf("evict %s: ok=%v err=%v closes=%d", name, ok, err, closers[name].closeCount())
		}
		if closers["active"].closeCount() != 0 {
			t.Fatal("active variant closed")
		}
	}
	if ok, err := m.EvictIdle(context.Background()); ok || err != nil {
		t.Fatalf("no candidate: %v %v", ok, err)
	}
	active.Release()
}

func TestEvictIdleLoadingAndCancellation(t *testing.T) {
	started, unblock := make(chan struct{}), make(chan struct{})
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(_ context.Context, s speech.ModelSpec) (io.Closer, error) {
		if s.ID == "loading" {
			close(started)
			<-unblock
		}
		return &lifecycleCloser{}, nil
	}})
	result := make(chan *Lease, 1)
	go func() { l, _ := m.Acquire(context.Background(), speech.ModelSpec{ID: "loading"}); result <- l }()
	guardWait(t, started)
	if ok, err := m.EvictIdle(context.Background()); ok || err != nil {
		t.Fatalf("loading: %v %v", ok, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if ok, err := m.EvictIdle(ctx); ok || speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled: %v %v", ok, err)
	}
	m.mu.Lock()
	base, cancel2 := context.WithCancel(context.Background())
	ctx2 := &evictionObservedContext{Context: base, checked: make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := m.EvictIdle(ctx2); done <- err }()
	guardWait(t, ctx2.checked)
	cancel2()
	m.mu.Unlock()
	if err := <-done; speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled while waiting: %v", err)
	}
	close(unblock)
	l := <-result
	if l == nil {
		t.Fatal("load failed")
	}
	l.Release()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.EvictIdle(context.Background()); ok || speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("closed: %v %v", ok, err)
	}
}

func TestEvictIdleOwnership(t *testing.T) {
	started, unblock := make(chan struct{}), make(chan struct{})
	var calls, releases atomic.Int32
	first := &guardCloser{started: started, unblock: unblock}
	m := lifecycleNewManager(t, ManagerOptions{LoadGuard: func(context.Context, speech.ModelSpec) (func(), error) { return func() { releases.Add(1) }, nil }, Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
		if calls.Add(1) == 1 {
			return first, nil
		}
		return &lifecycleCloser{}, nil
	}})
	spec := speech.ModelSpec{ID: "x"}
	l := lifecycleAcquire(t, m, spec)
	l.Release()
	evicted := make(chan error, 1)
	go func() {
		ok, err := m.EvictIdle(context.Background())
		if !ok && err == nil {
			err = io.ErrUnexpectedEOF
		}
		evicted <- err
	}()
	guardWait(t, started)
	status := make(chan Status, 1)
	go func() { status <- m.Status("x") }()
	select {
	case s := <-status:
		if s.State != StateUnloading {
			t.Fatalf("status=%+v", s)
		}
	case <-time.After(time.Second):
		t.Fatal("Close held manager lock")
	}
	acquired := make(chan *Lease, 1)
	go func() { l, _ := m.Acquire(context.Background(), spec); acquired <- l }()
	select {
	case <-acquired:
		t.Fatal("acquired during eviction")
	case <-time.After(30 * time.Millisecond):
	}
	if releases.Load() != 0 {
		t.Fatal("guard released before close completed")
	}
	close(unblock)
	if err := <-evicted; err != nil {
		t.Fatal(err)
	}
	l = <-acquired
	if l == nil || l.Model() == first || calls.Load() != 2 || releases.Load() != 1 {
		t.Fatal("eviction did not transfer ownership")
	}
	l.Release()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestEvictIdleCloseWaits(t *testing.T) {
	started, unblock := make(chan struct{}), make(chan struct{})
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
		return &guardCloser{started: started, unblock: unblock}, nil
	}})
	l := lifecycleAcquire(t, m, speech.ModelSpec{ID: "x"})
	l.Release()
	evicted := make(chan struct{})
	go func() { _, _ = m.EvictIdle(context.Background()); close(evicted) }()
	guardWait(t, started)
	closed := make(chan error, 1)
	go func() { closed <- m.Close() }()
	select {
	case <-closed:
		t.Fatal("Close returned during eviction")
	case <-time.After(30 * time.Millisecond):
	}
	close(unblock)
	guardWait(t, evicted)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
}
