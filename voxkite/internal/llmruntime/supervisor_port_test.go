package llmruntime

import (
	"context"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"
)

type portStarter struct {
	calls    int
	failures int
	failure  error
	ports    []string
	delay    time.Duration
}

func (s *portStarter) Start(ctx context.Context, spec ProcessSpec) (Process, error) {
	s.calls++
	for i := range spec.Args {
		if spec.Args[i] == "--port" {
			s.ports = append(s.ports, spec.Args[i+1])
		}
	}
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s.calls <= s.failures {
		return nil, s.failure
	}
	return &fakeProcess{baseURL: "http://127.0.0.1:" + s.ports[len(s.ports)-1]}, nil
}
func TestAutomaticPortRetry(t *testing.T) {
	cause := errors.New("child exited")
	for _, tc := range []struct {
		name                     string
		explicit, failures, want int
		failure                  error
	}{
		{"recover", 0, 1, 2, &portConflictError{cause}}, {"limit", 0, 5, 3, &portConflictError{cause}},
		{"fixed", 32123, 5, 1, &portConflictError{cause}}, {"ordinary", 0, 5, 1, cause},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := &portStarter{failures: tc.failures, failure: tc.failure}
			s := newTestSupervisor(t, st, func(o *SupervisorOptions) { o.Port = tc.explicit })
			_, err := s.Acquire(context.Background())
			if st.calls != tc.want {
				t.Fatalf("calls = %d, want %d", st.calls, tc.want)
			}
			if tc.failures >= tc.want && !errors.Is(err, cause) {
				t.Fatalf("missing cause: %v", err)
			}
			if tc.failures < tc.want && err != nil {
				t.Fatal(err)
			}
			if tc.explicit != 0 && st.ports[0] != strconv.Itoa(tc.explicit) {
				t.Fatal(st.ports)
			}
		})
	}
}
func TestAutomaticPortRetryBudget(t *testing.T) {
	cause := errors.New("collision")
	st := &portStarter{failures: 5, failure: &portConflictError{cause}, delay: 40 * time.Millisecond}
	s := newTestSupervisor(t, st, func(o *SupervisorOptions) { o.StartupTimeout = 65 * time.Millisecond })
	_, err := s.Acquire(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, cause) || st.calls != 2 {
		t.Fatalf("calls=%d err=%v", st.calls, err)
	}
}
func TestEarlyExitConflictDetection(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	starter := execStarter{timeout: time.Second}
	_, err = starter.Start(context.Background(), helperSpec(t, "exit", l.Addr().String()))
	var conflict *portConflictError
	if !errors.As(err, &conflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
}

type retiringPortStarter struct {
	calls int
	proc  *execProcess
}

func (s *retiringPortStarter) Start(context.Context, ProcessSpec) (Process, error) {
	s.calls++
	return s.proc, &portConflictError{errors.New("conflict")}
}
func TestPortConflictDoesNotReplaceRetiringProcess(t *testing.T) {
	p := &execProcess{done: make(chan struct{})}
	st := &retiringPortStarter{proc: p}
	s := newTestSupervisor(t, st, nil)
	_, err := s.Acquire(context.Background())
	if err == nil || st.calls != 1 || s.proc != p || !s.retiring {
		t.Fatalf("err=%v calls=%d retiring=%v", err, st.calls, s.retiring)
	}
	close(p.done)
}
func TestPortRetryCancellation(t *testing.T) {
	st := &portStarter{failures: 5, failure: &portConflictError{errors.New("conflict")}, delay: time.Second}
	s := newTestSupervisor(t, st, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.Acquire(ctx)
	if !errors.Is(err, context.Canceled) || st.calls != 0 {
		t.Fatalf("calls=%d err=%v", st.calls, err)
	}
}

type lateSuccessfulStarter struct {
	proc Process
}

func (s lateSuccessfulStarter) Start(ctx context.Context, _ ProcessSpec) (Process, error) {
	<-ctx.Done()
	return s.proc, nil
}

func TestAutomaticPortDoesNotPublishAfterStartupDeadline(t *testing.T) {
	proc := &fakeProcess{baseURL: "http://127.0.0.1:1234"}
	s := newTestSupervisor(t, lateSuccessfulStarter{proc}, func(o *SupervisorOptions) {
		o.StartupTimeout = 20 * time.Millisecond
	})
	_, err := s.Acquire(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || s.Running() {
		t.Fatalf("late startup was published: %v", err)
	}
	if s.proc != nil {
		t.Fatal("late process was not stopped")
	}
}
