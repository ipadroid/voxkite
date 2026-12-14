package model

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func guardWait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out")
	}
}

func TestGuardUnloadDuringLoad(t *testing.T) {
	started, unblock := make(chan struct{}), make(chan struct{})
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
		close(started)
		<-unblock
		return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
	}})
	result := make(chan *Lease, 1)
	go func() { l, _ := m.Acquire(context.Background(), speech.ModelSpec{ID: "loading"}); result <- l }()
	guardWait(t, started)
	err := m.Unload(context.Background(), "loading")
	if speech.CodeOf(err) != speech.CodeModelNotReady || m.Status("loading").State != StateLoading {
		close(unblock)
		t.Fatalf("Unload during load: err=%v state=%v", err, m.Status("loading").State)
	}
	close(unblock)
	select {
	case l := <-result:
		if l == nil {
			t.Fatal("missing lease")
		}
		l.Release()
	case <-time.After(3 * time.Second):
		t.Fatal("acquire timed out")
	}
	if err := m.Unload(context.Background(), "loading"); err != nil {
		t.Fatal(err)
	}
}

func TestGuardLifecycle(t *testing.T) {
	released := make(chan struct{})
	closed := make(chan struct{})
	unblock := make(chan struct{})
	model := &guardCloser{started: closed, unblock: unblock}
	m := lifecycleNewManager(t, ManagerOptions{
		LoadGuard: func(ctx context.Context, spec speech.ModelSpec) (func(), error) {
			return func() { close(released) }, nil
		},
		Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) { return model, nil },
	})
	l := lifecycleAcquire(t, m, speech.ModelSpec{ID: "guard"})
	if l.Model() != model {
		t.Fatal("model identity changed")
	}
	l.Release()
	select {
	case <-released:
		t.Fatal("released on lease release")
	default:
	}
	done := make(chan struct{})
	go func() { _ = m.Unload(context.Background(), "guard"); close(done) }()
	guardWait(t, closed)
	select {
	case <-released:
		t.Fatal("released before Close returned")
	default:
	}
	close(unblock)
	guardWait(t, done)
	guardWait(t, released)
}

type guardCloser struct{ started, unblock chan struct{} }

func (c *guardCloser) Close() error { close(c.started); <-c.unblock; return nil }

func TestGuardFailuresAndRetry(t *testing.T) {
	var guards, loaders, releases atomic.Int32
	failure := errors.New("failure")
	m := lifecycleNewManager(t, ManagerOptions{
		LoadGuard: func(context.Context, speech.ModelSpec) (func(), error) {
			n := guards.Add(1)
			if n == 1 {
				return nil, failure
			}
			return func() { releases.Add(1) }, nil
		},
		Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
			n := loaders.Add(1)
			if n == 1 {
				return nil, failure
			}
			return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
		},
	})
	spec := speech.ModelSpec{ID: "retry"}
	if _, err := m.Acquire(context.Background(), spec); !errors.Is(err, failure) || loaders.Load() != 0 {
		t.Fatalf("guard failure: %v, loaders %d", err, loaders.Load())
	}
	if _, err := m.Acquire(context.Background(), spec); !errors.Is(err, failure) || releases.Load() != 1 {
		t.Fatalf("loader failure: %v, releases %d", err, releases.Load())
	}
	l := lifecycleAcquire(t, m, spec)
	l.Release()
	if releases.Load() != 1 {
		t.Fatal("released resident guard")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if guards.Load() != 3 || loaders.Load() != 2 || releases.Load() != 2 {
		t.Fatalf("counts: %d %d %d", guards.Load(), loaders.Load(), releases.Load())
	}
}

func TestGuardSingleflight(t *testing.T) {
	started, proceed := make(chan struct{}), make(chan struct{})
	var guards, loaders, releases atomic.Int32
	m := lifecycleNewManager(t, ManagerOptions{
		LoadGuard: func(ctx context.Context, spec speech.ModelSpec) (func(), error) {
			guards.Add(1)
			close(started)
			<-proceed
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return func() { releases.Add(1) }, nil
		},
		Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
			loaders.Add(1)
			return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
		},
	})
	spec := speech.ModelSpec{ID: "single"}
	results := make(chan *Lease, 2)
	go func() { l, _ := m.Acquire(context.Background(), spec); results <- l }()
	guardWait(t, started)
	go func() { l, _ := m.Acquire(context.Background(), spec); results <- l }()
	close(proceed)
	for i := 0; i < 2; i++ {
		select {
		case l := <-results:
			if l == nil {
				t.Fatal("nil lease")
			}
			l.Release()
		case <-time.After(3 * time.Second):
			t.Fatal("acquire timed out")
		}
	}
	if guards.Load() != 1 || loaders.Load() != 1 {
		t.Fatalf("counts %d %d", guards.Load(), loaders.Load())
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if releases.Load() != 1 {
		t.Fatal("release count", releases.Load())
	}
}

func TestGuardIdleUnload(t *testing.T) {
	fake := mock.NewFakeClock(time.Unix(1700000000, 0))
	released := make(chan struct{})
	m := lifecycleNewManager(t, ManagerOptions{Clock: fake, IdleTimeout: time.Second, LoadGuard: func(context.Context, speech.ModelSpec) (func(), error) { return func() { close(released) }, nil }, Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
		return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
	}})
	l := lifecycleAcquire(t, m, speech.ModelSpec{ID: "idle"})
	l.Release()
	fake.Advance(time.Second)
	guardWait(t, released)
}

func TestGuardLateLoadShutdown(t *testing.T) {
	started, proceed, closing, finish, released := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
	finishClose := sync.OnceFunc(func() { close(finish) })
	defer finishClose()
	m := lifecycleNewManager(t, ManagerOptions{LoadGuard: func(context.Context, speech.ModelSpec) (func(), error) { return func() { close(released) }, nil }, Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
		close(started)
		<-proceed
		return &guardCloser{started: closing, unblock: finish}, nil
	}})
	acquireDone := make(chan struct{})
	go func() { _, _ = m.Acquire(context.Background(), speech.ModelSpec{ID: "late"}); close(acquireDone) }()
	guardWait(t, started)
	closeDone := make(chan struct{})
	go func() { _ = m.Close(); close(closeDone) }()
	m.mu.Lock()
	load := m.entries["late"].load
	m.mu.Unlock()
	// Wait for cancellation before allowing the loader to return.
	guardWait(t, m.loadCtx.Done())
	close(proceed)
	guardWait(t, closing)
	m.mu.Lock()
	unloadDone := m.entries["late"].unloadDone
	m.mu.Unlock()
	if unloadDone == nil {
		t.Fatal("unload waits on a nil completion channel during a late close")
	}
	select {
	case <-load.done:
		t.Fatal("load published before model close")
	default:
	}
	select {
	case <-released:
		t.Fatal("guard released before model close")
	default:
	}
	finishClose()
	guardWait(t, released)
	guardWait(t, unloadDone)
	guardWait(t, load.done)
	guardWait(t, closeDone)
	guardWait(t, acquireDone)
}

func TestGuardCanceledBeforeLoader(t *testing.T) {
	entered := make(chan struct{})
	var loads, releases atomic.Int32
	m := lifecycleNewManager(t, ManagerOptions{
		LoadGuard: func(ctx context.Context, _ speech.ModelSpec) (func(), error) {
			close(entered)
			<-ctx.Done()
			return func() { releases.Add(1) }, nil
		},
		Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
			loads.Add(1)
			return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
		},
	})
	acquired := make(chan error, 1)
	go func() {
		l, err := m.Acquire(context.Background(), speech.ModelSpec{ID: "cancel-before-loader"})
		if l != nil {
			l.Release()
		}
		acquired <- err
	}()
	guardWait(t, entered)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-acquired:
		if speech.CodeOf(err) != speech.CodeCanceled {
			t.Fatalf("Acquire: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Acquire did not return")
	}
	if loads.Load() != 0 || releases.Load() != 1 {
		t.Fatalf("loads=%d releases=%d, want 0 and 1", loads.Load(), releases.Load())
	}
}

type guardErrorCloser struct{ err error }

func (c *guardErrorCloser) Close() error { return c.err }

func TestGuardCloseErrorEvent(t *testing.T) {
	failure := errors.New("close failed")
	released := make(chan struct{})
	events := make(chan error, 1)
	m := lifecycleNewManager(t, ManagerOptions{
		LoadGuard: func(context.Context, speech.ModelSpec) (func(), error) { return func() { close(released) }, nil },
		Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
			return &guardErrorCloser{err: failure}, nil
		},
		OnEvent: func(_ string, from, to ModelState, err error) {
			if from == StateUnloading && to == StateVerified {
				events <- err
			}
		},
	})
	l := lifecycleAcquire(t, m, speech.ModelSpec{ID: "close-error"})
	l.Release()
	if err := m.Unload(context.Background(), "close-error"); err != nil {
		t.Fatal(err)
	}
	guardWait(t, released)
	select {
	case err := <-events:
		if !errors.Is(err, failure) {
			t.Fatalf("event error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("event timed out")
	}
}
