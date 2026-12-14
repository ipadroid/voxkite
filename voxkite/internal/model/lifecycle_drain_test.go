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
)

func TestAcquireDrainCanceledOwnerAndOrdinaryWaiter(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(ctx context.Context, _ speech.ModelSpec) (io.Closer, error) {
		calls.Add(1)
		close(started)
		<-finish
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, nil
	}})
	spec := speech.ModelSpec{ID: "drain"}
	id := LoadIdentity{Task: "asr", Provider: "test"}
	ctx, cancel := context.WithCancel(context.Background())
	type result struct {
		lease *Lease
		err   error
	}
	owner := make(chan result, 1)
	go func() { l, e := m.AcquireWithIdentityAndDrain(ctx, spec, id); owner <- result{l, e} }()
	<-started
	ordinary := make(chan result, 1)
	go func() { l, e := m.AcquireWithIdentity(context.Background(), spec, id); ordinary <- result{l, e} }()
	cancel()
	select {
	case r := <-owner:
		t.Fatalf("drain returned before load: %+v", r)
	case <-time.After(30 * time.Millisecond):
	}
	close(finish)
	r := <-owner
	if r.lease != nil || !errors.Is(r.err, context.Canceled) || speech.CodeOf(r.err) != speech.CodeCanceled {
		t.Fatalf("owner: %+v", r)
	}
	r = <-ordinary
	if r.err != nil || r.lease == nil {
		t.Fatalf("waiter: %+v", r)
	}
	r.lease.Release()
	if calls.Load() != 1 || m.Status(spec.ID).RefCount != 0 {
		t.Fatalf("calls=%d status=%+v", calls.Load(), m.Status(spec.ID))
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireDrainPreCanceledAndLegacyFastCancel(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
		calls.Add(1)
		close(started)
		<-finish
		return nil, nil
	}})
	spec := speech.ModelSpec{ID: "cancel"}
	id := LoadIdentity{Task: "asr", Provider: "test"}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if l, e := m.AcquireWithIdentityAndDrain(ctx, spec, id); l != nil || !errors.Is(e, context.Canceled) {
		t.Fatalf("pre-canceled: %v %v", l, e)
	}
	if calls.Load() != 0 {
		t.Fatal("pre-canceled started load")
	}
	ctx, cancel = context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, e := m.AcquireWithIdentity(ctx, spec, id); result <- e }()
	<-started
	cancel()
	select {
	case e := <-result:
		if !errors.Is(e, context.Canceled) {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("legacy acquire did not cancel promptly")
	}
	close(finish)
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}

type drainObservedContext struct {
	context.Context
	once    sync.Once
	waiting chan struct{}
}

func (c *drainObservedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func TestAcquireDrainReadyWindowWaitsForLoadCompletion(t *testing.T) {
	ready, finish := make(chan struct{}), make(chan struct{})
	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) { return nil, nil },
		OnEvent: func(_ string, _, to ModelState, _ error) {
			if to == StateReady {
				close(ready)
				<-finish
			}
		},
	})
	spec := speech.ModelSpec{ID: "window"}
	id := LoadIdentity{Task: "asr", Provider: "test"}
	first := make(chan *Lease, 1)
	go func() { l, _ := m.AcquireWithIdentity(context.Background(), spec, id); first <- l }()
	<-ready
	base, cancel := context.WithCancel(context.Background())
	ctx := &drainObservedContext{Context: base, waiting: make(chan struct{})}
	result := make(chan error, 1)
	go func() {
		l, e := m.AcquireWithIdentityAndDrain(ctx, spec, id)
		if l != nil {
			l.Release()
			result <- errors.New("unexpected lease")
			return
		}
		result <- e
	}()
	<-ctx.waiting
	cancel()
	select {
	case e := <-result:
		t.Fatalf("returned before completion: %v", e)
	case <-time.After(30 * time.Millisecond):
	}
	close(finish)
	if e := <-result; !errors.Is(e, context.Canceled) {
		t.Fatalf("got %v", e)
	}
	l := <-first
	if l == nil {
		t.Fatal("ordinary owner did not receive lease")
	}
	l.Release()
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAcquireDrainWaitsForFailedLoadGuardRelease(t *testing.T) {
	releasing, finish := make(chan struct{}), make(chan struct{})
	m := lifecycleNewManager(t, ManagerOptions{
		LoadGuard: func(context.Context, speech.ModelSpec) (func(), error) {
			return func() { close(releasing); <-finish }, nil
		},
		Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) { return nil, errors.New("load failed") },
	})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() {
		_, err := m.AcquireWithIdentityAndDrain(ctx, speech.ModelSpec{ID: "guard"}, LoadIdentity{Task: "asr", Provider: "test"})
		result <- err
	}()
	<-releasing
	cancel()
	select {
	case err := <-result:
		t.Fatalf("returned during guard release: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(finish)
	if err := <-result; !errors.Is(err, context.Canceled) || speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("got %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
}
