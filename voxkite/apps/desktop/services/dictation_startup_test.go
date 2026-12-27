package services

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestD06_HotkeyColdBackend_AlreadyConnectedSkipsSlowQuery(t *testing.T) {
	var connectCalls atomic.Int32
	rt := NewRuntimeService(RuntimeConfig{})
	rt.mu.Lock()
	rt.client = &RuntimeClient{}
	rt.mu.Unlock()

	coord := newDictationStartupCoordinator(rt)
	coord.connect = func(bool) (RuntimeSnapshot, error) {
		connectCalls.Add(1)
		return RuntimeSnapshot{}, nil
	}

	if flight := coord.ensureAsync(); flight != nil {
		t.Fatal("expected nil flight when runtime is already connected")
	}
	if connectCalls.Load() != 0 {
		t.Fatalf("expected 0 ConnectOrStart calls when already connected, got %d", connectCalls.Load())
	}
}

func TestD06_HotkeyColdBackend_ConcurrentDedupAndBoundedWait(t *testing.T) {
	var connectCalls atomic.Int32
	var extFlag atomic.Bool
	entered := make(chan struct{})
	gate := make(chan struct{})
	var once sync.Once

	coord := &dictationStartupCoordinator{
		isReady: func() bool { return false },
		connect: func(external bool) (RuntimeSnapshot, error) {
			extFlag.Store(external)
			connectCalls.Add(1)
			once.Do(func() { close(entered) })
			<-gate
			return RuntimeSnapshot{Healthy: true}, nil
		},
		timeout: time.Second,
	}

	var flights [4]*backendStartupFlight
	var wg sync.WaitGroup
	for i := range flights {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			flights[idx] = coord.ensureAsync()
		}(i)
	}
	wg.Wait()

	<-entered
	for i := 1; i < len(flights); i++ {
		if flights[i] != flights[0] {
			t.Fatalf("expected deduplicated flight, got %p vs %p", flights[i], flights[0])
		}
	}
	if connectCalls.Load() != 1 {
		t.Fatalf("expected 1 ConnectOrStart call, got %d", connectCalls.Load())
	}
	if extFlag.Load() {
		t.Fatal("expected ConnectOrStart(false)")
	}

	// Cancel context interrupts wait without waiting for backend
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := flights[0].wait(cancelCtx, time.Second); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	close(gate)
	if err := flights[0].wait(context.Background(), time.Second); err != nil {
		t.Fatalf("expected nil after backend ready, got %v", err)
	}
}

func TestD06_HotkeyColdBackend_FailureDoesNotReplayAndNilRuntimeIgnored(t *testing.T) {
	nilCoord := newDictationStartupCoordinator(nil)
	if flight := nilCoord.ensureAsync(); flight != nil {
		t.Fatal("nil runtime must be ignored")
	}

	boom := errors.New("daemon start failed")
	var calls atomic.Int32
	coord := &dictationStartupCoordinator{
		isReady: func() bool { return false },
		connect: func(bool) (RuntimeSnapshot, error) {
			calls.Add(1)
			return RuntimeSnapshot{}, boom
		},
		timeout: time.Second,
	}
	f1 := coord.ensureAsync()
	if err := f1.wait(context.Background(), time.Second); !errors.Is(err, boom) {
		t.Fatalf("expected boom, got %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("must not replay failed startup, got %d calls", calls.Load())
	}
}
