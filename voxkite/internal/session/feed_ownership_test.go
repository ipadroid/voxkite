package session

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

type observedContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *observedContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func feedResult(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("feed did not return")
		return nil
	}
}

func waitQueued(t *testing.T, s *Session) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for len(s.cmds) == 0 {
		select {
		case <-deadline:
			t.Fatal("feed was not queued")
		default:
			runtime.Gosched()
		}
	}
}

func TestFeedWithdrawQueuedBuffer(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	var once sync.Once
	engine.onAudio = func(context.Context, Sink, AudioChunk) error {
		once.Do(func() { close(entered); <-release })
		return nil
	}
	engine.mu.Unlock()
	first := make(chan error, 1)
	go func() { first <- s.Feed(context.Background(), pcmFrame(1)) }()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	frame := pcmFrame(16)
	result := make(chan error, 1)
	go func() { result <- s.Feed(ctx, frame) }()
	waitQueued(t, s)
	cancel()
	if err := feedResult(t, result); speech.CodeOf(err) != speech.CodeCanceled {
		t.Errorf("queued feed: %v", err)
	}
	for i := range frame.Data {
		frame.Data[i] = 0xff
	}
	close(release)
	if err := feedResult(t, first); err != nil {
		t.Fatal(err)
	}
	// A subsequent command is a barrier proving the actor passed the withdrawn feed.
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	if got := engine.chunkCount(); got != 1 {
		t.Fatalf("engine received %d chunks, want 1", got)
	}
	s.mu.Lock()
	accepted := s.accepted
	s.mu.Unlock()
	if accepted != 1 {
		t.Fatalf("accepted samples = %d, want 1", accepted)
	}
}

func TestFeedClaimedWaitsForActorResult(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	engine.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- s.Feed(ctx, pcmFrame(7)) }()
	<-entered
	cancel()
	// Actor is still inside Audio: a caller cannot safely report cancellation.
	select {
	case err := <-result:
		t.Errorf("claimed feed returned before actor result: %v", err)
	default:
	}
	close(release)
	if err := feedResult(t, result); err != nil {
		t.Fatalf("claimed feed: %v", err)
	}
	s.mu.Lock()
	accepted := s.accepted
	s.mu.Unlock()
	if accepted != 7 {
		t.Fatalf("accepted samples = %d, want 7", accepted)
	}
}

func TestFeedAfterActorStoppedDoesNotRetainCommand(t *testing.T) {
	s, _, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	<-s.actorDone
	for i := 0; i < 100; i++ {
		if err := s.Feed(context.Background(), pcmFrame(1)); speech.CodeOf(err) != speech.CodeCanceled {
			t.Fatalf("feed: %v", err)
		}
	}
	if got := len(s.cmds); got != 0 {
		t.Fatalf("stopped actor retained %d commands", got)
	}
}

func TestFeedQueuedAtTerminalIsRefusedAndDrained(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	engine.mu.Unlock()
	first := make(chan error, 1)
	go func() { first <- s.Feed(context.Background(), pcmFrame(3)) }()
	<-entered
	cancelCmd := command{kind: cmdCancel, reply: make(chan error, 1)}
	s.cmds <- cancelCmd
	result := make(chan error, 1)
	go func() { result <- s.Feed(context.Background(), pcmFrame(9)) }()
	deadline := time.After(2 * time.Second)
	for len(s.cmds) != 2 {
		select {
		case <-deadline:
			t.Fatal("feed was not queued behind cancel")
		default:
			runtime.Gosched()
		}
	}
	close(release)
	if err := feedResult(t, first); err != nil {
		t.Fatal(err)
	}
	if err := <-cancelCmd.reply; err != nil {
		t.Fatal(err)
	}
	if err := feedResult(t, result); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("queued feed: %v", err)
	}
	<-s.actorDone
	if got := engine.chunkCount(); got != 1 {
		t.Fatalf("chunks = %d, want 1", got)
	}
	if got := len(s.cmds); got != 0 {
		t.Fatalf("retained commands = %d", got)
	}
	s.mu.Lock()
	accepted := s.accepted
	s.mu.Unlock()
	if accepted != 3 {
		t.Fatalf("accepted samples = %d, want 3", accepted)
	}
}

func TestFeedFullMailboxCancellation(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	engine.mu.Unlock()
	first := make(chan error, 1)
	go func() { first <- s.Feed(context.Background(), pcmFrame(2)) }()
	<-entered
	for i := 0; i < cap(s.cmds); i++ {
		s.cmds <- command{kind: cmdPartial}
	}
	base, cancel := context.WithCancel(context.Background())
	ctx := &observedContext{Context: base, waiting: make(chan struct{})}
	result := make(chan error, 1)
	go func() { result <- s.Feed(ctx, pcmFrame(5)) }()
	<-ctx.waiting
	cancel()
	if err := feedResult(t, result); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("feed: %v", err)
	}
	close(release)
	if err := feedResult(t, first); err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	if got := engine.chunkCount(); got != 1 {
		t.Fatalf("chunks = %d, want 1", got)
	}
}
