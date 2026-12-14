package contract

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// stubSession is a session whose Close reports RESOURCE_EXHAUSTED a few times
// before it succeeds. It stands for the case of ADR 0001-O: the resources of
// the session are not back yet.
type stubSession struct {
	// closeCalls counts the calls to Close.
	closeCalls int
	// remaining is the number of times Close reports RESOURCE_EXHAUSTED.
	remaining int
	// err is the error Close reports when remaining is zero.
	err error
}

// Feed admits a frame.
func (s *stubSession) Feed(context.Context, speech.AudioFrame) error { return nil }

// Events returns the channel of the events.
func (s *stubSession) Events() <-chan speech.Event { return nil }

// Finish returns an empty transcript.
func (s *stubSession) Finish(context.Context) (speech.Transcript, error) {
	return speech.Transcript{}, nil
}

// Cancel reports no error.
func (s *stubSession) Cancel() error { return nil }

// Close reports RESOURCE_EXHAUSTED while the resources are not back.
func (s *stubSession) Close() error {
	s.closeCalls++
	if s.remaining > 0 {
		s.remaining--
		return speech.NewError(speech.CodeResourceExhausted, "the resources are not back yet")
	}
	return s.err
}

// stubRuntime is a runtime whose Close reports RESOURCE_EXHAUSTED a few times
// before it succeeds.
type stubRuntime struct {
	// closeCalls counts the calls to Close.
	closeCalls int
	// remaining is the number of times Close reports RESOURCE_EXHAUSTED.
	remaining int
}

// Start reports no error.
func (r *stubRuntime) Start(context.Context) error { return nil }

// Transcribe returns an empty transcript.
func (r *stubRuntime) Transcribe(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, nil
}

// NewSession returns no session.
func (r *stubRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, nil
}

// Synthesize reports no capability.
func (r *stubRuntime) Synthesize(context.Context, speech.SynthesizeRequest) (speech.AudioStream, error) {
	return nil, speech.ErrUnsupported
}

// Capabilities returns an empty report.
func (r *stubRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	return speech.Capabilities{}, nil
}

// Close reports RESOURCE_EXHAUSTED while the resources are not back.
func (r *stubRuntime) Close() error {
	r.closeCalls++
	if r.remaining > 0 {
		r.remaining--
		return speech.NewError(speech.CodeResourceExhausted, "the resources are not back yet")
	}
	return nil
}

// TestCloseSessionWaitsForTheResources checks that the suite waits for the
// resources of a session instead of reporting a failure.
func TestCloseSessionWaitsForTheResources(t *testing.T) {
	stub := &stubSession{remaining: 3}
	if err := closeSession(stub, time.Second); err != nil {
		t.Fatalf("closeSession: %v", err)
	}
	if stub.closeCalls != 4 {
		t.Errorf("the session was closed %d times, want 4", stub.closeCalls)
	}
}

// TestCloseSessionReportsTheOtherErrors checks that an error that is not
// RESOURCE_EXHAUSTED is reported at once.
func TestCloseSessionReportsTheOtherErrors(t *testing.T) {
	want := speech.NewError(speech.CodeInternal, "the engine refused to close")
	stub := &stubSession{err: want}
	err := closeSession(stub, time.Second)
	if !errors.Is(err, want) {
		t.Fatalf("closeSession = %v, want %v", err, want)
	}
	if stub.closeCalls != 1 {
		t.Errorf("the session was closed %d times, want 1", stub.closeCalls)
	}
}

// TestCloseSessionGivesUpOnATimeout checks that the wait for the resources is
// bounded.
func TestCloseSessionGivesUpOnATimeout(t *testing.T) {
	stub := &stubSession{remaining: 1 << 30}
	err := closeSession(stub, 50*time.Millisecond)
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("closeSession = %v, want RESOURCE_EXHAUSTED", err)
	}
}

// TestCloseRuntimeWaitsForTheResources checks the same for a runtime.
func TestCloseRuntimeWaitsForTheResources(t *testing.T) {
	stub := &stubRuntime{remaining: 2}
	if err := closeRuntime(stub, time.Second); err != nil {
		t.Fatalf("closeRuntime: %v", err)
	}
	if stub.closeCalls != 3 {
		t.Errorf("the runtime was closed %d times, want 3", stub.closeCalls)
	}
}

// TestGoroutineCountCountsTheGoroutines checks the helper of the leak check.
func TestGoroutineCountCountsTheGoroutines(t *testing.T) {
	before := goroutineCount()
	done := make(chan struct{})
	go func() {
		defer close(done)
	}()
	<-done
	after := goroutineCount()
	if after > before+1 {
		t.Errorf("the goroutine count went from %d to %d, want at most %d", before, after, before+1)
	}
	if goroutineDump() == "" {
		t.Error("the stack dump is empty")
	}
}
