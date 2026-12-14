package session

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func deadlineSession(t *testing.T) (*Session, *mock.FakeClock) {
	t.Helper()
	clk := mock.NewFakeClock(time.Unix(0, 0))
	s, _, _ := newTestSession(t, func(o *Options) {
		o.Clock = clk
		o.MaxSessionDuration = 10 * time.Second
		o.SessionIdleTimeout = 3 * time.Second
	})
	<-s.Events()
	return s, clk
}

func expectDeadline(t *testing.T, s *Session) {
	t.Helper()
	select {
	case <-s.finished:
	case <-time.After(time.Second):
		t.Fatal("deadline did not terminate session")
	}
	_, err := s.Finish(context.Background())
	if speech.CodeOf(err) != speech.CodeDeadlineExceeded {
		t.Fatalf("outcome = %v", err)
	}
}

func TestSessionDeadlines(t *testing.T) {
	t.Run("idle", func(t *testing.T) { s, clk := deadlineSession(t); clk.Advance(3 * time.Second); expectDeadline(t, s) })
	t.Run("activity and empty", func(t *testing.T) {
		s, clk := deadlineSession(t)
		clk.Advance(2 * time.Second)
		if err := s.Feed(context.Background(), pcmFrame(1)); err != nil {
			t.Fatal(err)
		}
		clk.Advance(2 * time.Second)
		if err := s.Feed(context.Background(), pcmFrame(0)); err != nil {
			t.Fatal(err)
		}
		clk.Advance(time.Second)
		expectDeadline(t, s)
	})
	t.Run("drain wall", func(t *testing.T) {
		s, clk := deadlineSession(t)
		result := make(chan error, 1)
		go func() { _, err := s.Finish(context.Background()); result <- err }()
		for s.State() != speech.StateDraining {
			time.Sleep(time.Millisecond)
		}
		clk.Advance(4 * time.Second)
		if s.isTerminal() {
			t.Fatal("idle applied in drain")
		}
		clk.Advance(6 * time.Second)
		expectDeadline(t, s)
		if err := <-result; speech.CodeOf(err) != speech.CodeDeadlineExceeded {
			t.Fatalf("finish = %v", err)
		}
	})
}

func TestDeadlineRejectedFrameAndContext(t *testing.T) {
	clk := mock.NewFakeClock(time.Unix(0, 0))
	budget := testBudget(t, 2)
	engine := newFakeEngine()
	ctx, cancel := context.WithCancel(context.Background())
	s, err := New(ctx, Options{ID: "ctx", Config: speech.SessionConfig{Format: speech.FormatPCM16Mono16k}, Budget: mustSession(t, budget, "ctx"), Clock: clk, MaxSessionDuration: 10 * time.Second, SessionIdleTimeout: 3 * time.Second, Engine: func(_ context.Context, sink Sink) (Engine, error) { engine.sink = sink; return engine, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	<-s.Events()
	cancel()
	clk.Advance(2 * time.Second)
	if err := s.Feed(context.Background(), pcmFrame(2)); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("rejected feed = %v", err)
	}
	clk.Advance(time.Second)
	expectDeadline(t, s)
}

func TestDeadlineWakesBlockedDeliveryAndFullMailbox(t *testing.T) {
	clk := mock.NewFakeClock(time.Unix(0, 0))
	s, _, _ := newTestSession(t, func(o *Options) {
		o.Clock = clk
		o.EventBuffer = 1
		o.MaxSessionDuration = 10 * time.Second
		o.SessionIdleTimeout = 3 * time.Second
		o.SlowConsumerTimeout = time.Hour
	})
	// session.created occupies the only event slot; accepted delivery blocks the actor.
	result := make(chan error, 1)
	go func() { result <- s.Feed(context.Background(), pcmFrame(1)) }()
	deadline := time.After(time.Second)
	for clk.PendingTimers() < 3 {
		select {
		case <-deadline:
			t.Fatal("event delivery did not block")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	for i := 0; i < cap(s.cmds); i++ {
		s.cmds <- command{kind: cmdSpeech}
	}
	clk.Advance(3 * time.Second)
	// Free a slot for the terminal event.
	<-s.Events()
	expectDeadline(t, s)
	if err := <-result; err != nil {
		t.Fatalf("claimed feed = %v", err)
	}
	var terminal int
	for ev := range s.Events() {
		if ev.Type == speech.EventError {
			terminal++
		}
	}
	if terminal != 1 {
		t.Fatalf("terminal events = %d", terminal)
	}
}

func TestDeadlineDuringClaimedAudio(t *testing.T) {
	s, clk := deadlineSession(t)
	entered, release := make(chan struct{}), make(chan struct{})
	e := s.engine.(*fakeEngine)
	e.mu.Lock()
	e.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	e.mu.Unlock()
	result := make(chan error, 1)
	go func() { result <- s.Feed(context.Background(), pcmFrame(1)) }()
	<-entered
	clk.Advance(3 * time.Second)
	if e.cancelCount() != 0 {
		t.Fatal("canceled engine during audio")
	}
	close(release)
	if err := <-result; err != nil {
		t.Fatalf("claimed feed = %v", err)
	}
	expectDeadline(t, s)
}

func TestWallDeadlineBeforeSynchronousCompletion(t *testing.T) {
	s, clk := deadlineSession(t)
	e := s.engine.(*fakeEngine)
	e.mu.Lock()
	e.onFlush = func(ctx context.Context, sink Sink) error {
		clk.Advance(10 * time.Second)
		sink.Complete(speech.Transcript{})
		return nil
	}
	e.mu.Unlock()
	_, err := s.Finish(context.Background())
	if speech.CodeOf(err) != speech.CodeDeadlineExceeded {
		t.Fatalf("finish = %v", err)
	}
	expectDeadline(t, s)
}
