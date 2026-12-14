package llmruntime

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestRetiringProcessPreventsRestart(t *testing.T) {
	for _, stopErr := range []error{errExitWaitTimeout, errors.New("signal failed")} {
		t.Run(stopErr.Error(), func(t *testing.T) {
			starter := &fakeStarter{}
			s := newTestSupervisor(t, starter, func(o *SupervisorOptions) { o.IdleUnload = time.Hour })
			p := &execProcess{done: make(chan struct{}), baseURL: "http://127.0.0.1:9999", stopErr: stopErr}
			p.stopOnce.Do(func() {})
			s.mu.Lock()
			s.proc = p
			err := s.stopLocked()
			s.mu.Unlock()
			if !errors.Is(err, stopErr) {
				t.Fatalf("stop: %v", err)
			}
			if s.Running() {
				t.Fatal("retiring process reported running")
			}
			for i := 0; i < 2; i++ {
				_, err = s.Acquire(context.Background())
				var se *speech.Error
				if !errors.As(err, &se) || se.Code != speech.CodeUnavailable {
					t.Fatalf("acquire: %v", err)
				}
			}
			if starter.count() != 0 {
				t.Fatal("started before exit")
			}
			close(p.done)
			if _, err = s.Acquire(context.Background()); err != nil {
				t.Fatalf("acquire after exit: %v", err)
			}
			if starter.count() != 1 {
				t.Fatalf("starts: %d", starter.count())
			}
		})
	}
}

func TestAcquireChecksContextAfterLock(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, nil)
	s.mu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := s.Acquire(ctx); result <- err }()
	cancel()
	s.mu.Unlock()
	if err := <-result; err == nil {
		t.Fatal("expected cancellation")
	}
	if starter.count() != 0 {
		t.Fatal("started for canceled request")
	}
}

func TestIdleRetirementWaitsForExit(t *testing.T) {
	starter := &fakeStarter{}
	s := newTestSupervisor(t, starter, func(o *SupervisorOptions) { o.IdleUnload = 20 * time.Millisecond })
	p := &execProcess{done: make(chan struct{}), stopErr: errExitWaitTimeout}
	p.stopOnce.Do(func() {})
	s.mu.Lock()
	s.proc = p
	s.lastActivity = s.clk.Now()
	s.signalIdle()
	s.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for {
		s.mu.Lock()
		retiring := s.retiring
		s.mu.Unlock()
		if retiring {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("idle process was not retired")
		}
		time.Sleep(time.Millisecond)
	}
	if s.Running() {
		t.Fatal("retiring process reported running")
	}
	if _, err := s.Acquire(context.Background()); err == nil {
		t.Fatal("acquire succeeded before exit")
	}
	close(p.done)
	if _, err := s.Acquire(context.Background()); err != nil {
		t.Fatalf("acquire after exit: %v", err)
	}
	if starter.count() != 1 {
		t.Fatalf("starts: %d", starter.count())
	}
}
