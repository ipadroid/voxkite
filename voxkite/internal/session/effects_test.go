package session

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestSynchronousCallbackWithFullMailbox(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, proceed := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(ctx context.Context, sink Sink, chunk AudioChunk) error {
		close(entered)
		<-proceed
		OperationSink(ctx, sink).Speech(true, chunk.StartSample)
		return nil
	}
	engine.mu.Unlock()
	result := make(chan error, 1)
	go func() { result <- s.Feed(context.Background(), pcmFrame(1)) }()
	<-entered
	for i := 0; i < cap(s.cmds); i++ {
		s.cmds <- command{kind: cmdPartial}
	}
	close(proceed)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		<-s.cmds // release the blocked callback for cleanup
		<-result
		t.Fatal("synchronous callback blocked on the actor mailbox")
	}
}

func TestClaimedFeedDoesNotPassCancellationToEngine(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, proceed := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(ctx context.Context, sink Sink, chunk AudioChunk) error {
		close(entered)
		<-proceed
		return ctx.Err()
	}
	engine.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- s.Feed(ctx, pcmFrame(9)) }()
	<-entered
	cancel()
	close(proceed)
	if err := feedResult(t, result); err != nil {
		t.Fatalf("claimed feed: %v", err)
	}
	s.mu.Lock()
	accepted := s.accepted
	s.mu.Unlock()
	if accepted != 9 {
		t.Fatalf("accepted = %d", accepted)
	}
}

func TestSynchronousFlushEffectsWithFullMailbox(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, proceed := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onFlush = func(ctx context.Context, sink Sink) error {
		close(entered)
		<-proceed
		op := OperationSink(ctx, sink)
		op.Corrected(speech.TranscriptCorrectedPayload{Text: "corrected", Mode: speech.ModeFast})
		op.Complete(speech.Transcript{SelectedText: "corrected"})
		return nil
	}
	engine.mu.Unlock()
	result := make(chan error, 1)
	go func() { _, err := s.Finish(context.Background()); result <- err }()
	<-entered
	for i := 0; i < cap(s.cmds); i++ {
		s.cmds <- command{kind: cmdPartial}
	}
	close(proceed)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		<-s.cmds
		<-result
		t.Fatal("flush callback blocked on the actor mailbox")
	}
	var corrected, completed int
	for ev := range s.Events() {
		if ev.Type == speech.EventTranscriptCorrected {
			corrected++
		}
		if ev.Type == speech.EventSessionCompleted {
			if corrected != 1 {
				t.Fatal("completion preceded correction")
			}
			completed++
		}
	}
	if corrected != 1 || completed != 1 {
		t.Fatalf("corrected=%d completed=%d", corrected, completed)
	}
}

func TestSynchronousFailWithFullMailbox(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, proceed := make(chan struct{}), make(chan struct{})
	failure := speech.NewError(speech.CodeInternal, "engine failure")
	engine.mu.Lock()
	engine.onAudio = func(ctx context.Context, sink Sink, chunk AudioChunk) error {
		close(entered)
		<-proceed
		OperationSink(ctx, sink).Fail(failure)
		return nil
	}
	engine.mu.Unlock()
	result := make(chan error, 1)
	go func() { result <- s.Feed(context.Background(), pcmFrame(4)) }()
	<-entered
	for i := 0; i < cap(s.cmds); i++ {
		s.cmds <- command{kind: cmdPartial}
	}
	close(proceed)
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(250 * time.Millisecond):
		<-s.cmds
		<-result
		t.Fatal("synchronous failure blocked on the actor mailbox")
	}
	accepted, failures := int64(0), 0
	for ev := range s.Events() {
		if p, ok := ev.Payload.(speech.AudioAcceptedPayload); ok {
			accepted = p.AcceptedSamples
		}
		if p, ok := ev.Payload.(speech.ErrorPayload); ok && p.Terminal {
			if accepted != 4 || p.Error.Code != speech.CodeInternal {
				t.Fatalf("terminal = %+v after accepted=%d", p, accepted)
			}
			failures++
		}
	}
	if accepted != 4 || failures != 1 {
		t.Fatalf("accepted=%d failures=%d", accepted, failures)
	}
}
