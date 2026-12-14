package model

import (
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestScheduledLoadMergesBeforeDispatch(t *testing.T) {
	queued, release := make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	defer finish()
	var dispatches, calls atomic.Int32
	m := lifecycleNewManager(t, ManagerOptions{
		RunLoad: func(ctx context.Context, run func(context.Context) error) error {
			if dispatches.Add(1) == 1 {
				close(queued)
			}
			<-release
			return run(ctx)
		},
		Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
			calls.Add(1)
			return nil, nil
		},
	})
	spec := speech.ModelSpec{ID: "scheduled"}
	id := LoadIdentity{Task: "asr", Provider: "test"}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() {
			l, err := m.AcquireWithIdentity(ctx, spec, id)
			if l != nil {
				l.Release()
			}
			done <- err
		}()
		return done
	}
	first := start(ctx)
	guardWait(t, queued)
	waiting := make(chan struct{})
	second := start(&drainObservedContext{Context: context.Background(), waiting: waiting})
	guardWait(t, waiting)
	cancel()
	if err := <-first; speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled first waiter: %v", err)
	}
	if dispatches.Load() != 1 || calls.Load() != 0 || m.Status(spec.ID).State != StateLoading {
		t.Fatal("the second waiter failed to join the queued attempt")
	}
	finish()
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if err := <-start(context.Background()); err != nil || dispatches.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("warm hit: %v, dispatches=%d calls=%d", err, dispatches.Load(), calls.Load())
	}
}
