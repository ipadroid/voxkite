package model

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestLifecycleSpecIdentityReady(t *testing.T) {
	var calls atomic.Int32
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
		calls.Add(1)
		return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
	}})
	original := speech.ModelSpec{ID: "identity", Version: "v1", Path: "secret-path", Options: map[string]string{"key": "secret-value"}}
	first := lifecycleAcquire(t, m, original)
	for _, other := range []speech.ModelSpec{
		{ID: original.ID, Version: "v2", Path: original.Path, Options: original.Options},
		{ID: original.ID, Version: original.Version, Path: "other", Options: original.Options},
		{ID: original.ID, Version: original.Version, Path: original.Path, Options: map[string]string{"key": "other"}},
		{ID: original.ID, Version: original.Version, Path: original.Path, Options: map[string]string{"different": "secret-value"}},
	} {
		l, err := m.Acquire(context.Background(), other)
		if l != nil {
			l.Release()
		}
		if speech.CodeOf(err) != speech.CodeModelNotReady {
			t.Errorf("conflict error = %v", err)
		} else if strings.Contains(err.Error(), "secret-path") || strings.Contains(err.Error(), "secret-value") || !strings.Contains(strings.ToLower(err.Error()), "unload") {
			t.Errorf("unsafe or unhelpful error: %v", err)
		}
	}
	same := lifecycleAcquire(t, m, speech.ModelSpec{ID: original.ID, Version: original.Version, Path: original.Path, Options: map[string]string{"key": "secret-value"}})
	first.Release()
	same.Release()
	if err := m.Unload(context.Background(), original.ID); err != nil {
		t.Fatal(err)
	}
	changed := lifecycleAcquire(t, m, speech.ModelSpec{ID: original.ID, Version: "v2"})
	changed.Release()
	if calls.Load() != 2 {
		t.Fatalf("loads = %d, want 2", calls.Load())
	}
}

func TestLifecycleSpecIdentityLoadingAndCancel(t *testing.T) {
	started, unblock := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	m := lifecycleNewManager(t, ManagerOptions{Loader: func(context.Context, speech.ModelSpec) (io.Closer, error) {
		calls.Add(1)
		close(started)
		<-unblock
		return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
	}})
	result := make(chan *Lease, 1)
	go func() {
		l, _ := m.Acquire(context.Background(), speech.ModelSpec{ID: "loading", Options: nil})
		result <- l
	}()
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := m.Acquire(ctx, speech.ModelSpec{ID: "loading", Version: "other"})
	if speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Errorf("loading conflict error = %v", err)
	}
	waitCtx, stop := context.WithCancel(context.Background())
	canceled := make(chan error, 1)
	go func() {
		_, e := m.Acquire(waitCtx, speech.ModelSpec{ID: "loading", Options: map[string]string{}})
		canceled <- e
	}()
	stop()
	if e := <-canceled; speech.CodeOf(e) != speech.CodeCanceled {
		t.Errorf("canceled waiter = %v", e)
	}
	same := make(chan *Lease, 1)
	go func() {
		l, _ := m.Acquire(context.Background(), speech.ModelSpec{ID: "loading", Options: map[string]string{}})
		same <- l
	}()
	close(unblock)
	for _, ch := range []chan *Lease{result, same} {
		l := <-ch
		if l == nil {
			t.Fatal("missing lease")
		}
		l.Release()
	}
	if calls.Load() != 1 {
		t.Fatalf("loads = %d, want 1", calls.Load())
	}
}

func TestLifecycleSpecSnapshots(t *testing.T) {
	entered, proceed := make(chan struct{}), make(chan struct{})
	seen := make(chan string, 1)
	m := lifecycleNewManager(t, ManagerOptions{
		LoadGuard: func(_ context.Context, s speech.ModelSpec) (func(), error) {
			s.Options["k"] = "guard"
			close(entered)
			<-proceed
			return nil, nil
		},
		Loader: func(_ context.Context, s speech.ModelSpec) (io.Closer, error) {
			seen <- s.Options["k"]
			s.Options["k"] = "loader"
			return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
		},
	})
	input := speech.ModelSpec{ID: "snapshot", Options: map[string]string{"k": "original"}}
	result := make(chan *Lease, 1)
	go func() { l, _ := m.Acquire(context.Background(), input); result <- l }()
	<-entered
	input.Options["k"] = "caller"
	close(proceed)
	l := <-result
	if got := <-seen; got != "original" {
		t.Errorf("loader received %q", got)
	}
	if got := l.Spec().Options["k"]; got != "original" {
		t.Errorf("lease spec = %q", got)
	}
	s := l.Spec()
	s.Options["k"] = "lease"
	if got := l.Spec().Options["k"]; got != "original" {
		t.Errorf("lease spec mutated = %q", got)
	}
	same := lifecycleAcquire(t, m, speech.ModelSpec{ID: "snapshot", Options: map[string]string{"k": "original"}})
	l.Release()
	same.Release()
}

func TestLifecycleSpecAfterFailedLoad(t *testing.T) {
	var calls atomic.Int32
	var verified string
	m := lifecycleNewManager(t, ManagerOptions{
		Loader: func(_ context.Context, s speech.ModelSpec) (io.Closer, error) {
			if calls.Add(1) == 1 {
				s.Options["k"] = "loader"
				return nil, errors.New("failed")
			}
			return &lifecycleCloser{counter: &lifecycleCounter{}}, nil
		},
		Verify: func(s speech.ModelSpec) error { verified = s.Options["k"]; s.Options["k"] = "verify"; return nil },
	})
	_, err := m.Acquire(context.Background(), speech.ModelSpec{ID: "retry-spec", Options: map[string]string{"k": "original"}})
	if err == nil || verified != "original" {
		t.Fatalf("failure = %v, verify saw %q", err, verified)
	}
	l := lifecycleAcquire(t, m, speech.ModelSpec{ID: "retry-spec", Version: "new"})
	l.Release()
}
