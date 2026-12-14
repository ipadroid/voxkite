package session

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// fakeEngine is a deterministic engine for the tests. It records what the
// session handed to it and never performs any real work.
type fakeEngine struct {
	mu sync.Mutex

	sink         Sink
	chunks       [][]byte
	starts       []int64
	flushes      int
	cancels      int
	closes       int
	segmentation speech.Segmentation
	streaming    speech.Streaming

	// onAudio is called for every chunk. It may report an error.
	onAudio func(ctx context.Context, sink Sink, chunk AudioChunk) error
	// onFlush is called by Flush. It may report an error.
	onFlush func(ctx context.Context, sink Sink) error
}

// newFakeEngine returns a fake engine with the default capabilities.
func newFakeEngine() *fakeEngine {
	return &fakeEngine{
		segmentation: speech.SegmentationCustom,
		streaming:    speech.StreamingSimulated,
	}
}

// Segmentation returns the segmentation authority of the fake engine.
func (f *fakeEngine) Segmentation() speech.Segmentation { return f.segmentation }

// Streaming returns the streaming behaviour of the fake engine.
func (f *fakeEngine) Streaming() speech.Streaming { return f.streaming }

// Audio records the chunk.
func (f *fakeEngine) Audio(ctx context.Context, chunk AudioChunk) error {
	f.mu.Lock()
	f.chunks = append(f.chunks, append([]byte(nil), chunk.Data...))
	f.starts = append(f.starts, chunk.StartSample)
	onAudio := f.onAudio
	f.mu.Unlock()
	if onAudio != nil {
		return onAudio(ctx, f.sink, chunk)
	}
	return nil
}

// Flush counts the flushes.
func (f *fakeEngine) Flush(ctx context.Context) error {
	f.mu.Lock()
	f.flushes++
	onFlush := f.onFlush
	f.mu.Unlock()
	if onFlush != nil {
		return onFlush(ctx, f.sink)
	}
	return nil
}

// Cancel counts the cancels.
func (f *fakeEngine) Cancel() {
	f.mu.Lock()
	f.cancels++
	f.mu.Unlock()
}

// Close counts the closes.
func (f *fakeEngine) Close() error {
	f.mu.Lock()
	f.closes++
	f.mu.Unlock()
	return nil
}

// chunkCount returns the number of chunks the engine received.
func (f *fakeEngine) chunkCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.chunks)
}

// flushCount returns the number of flushes.
func (f *fakeEngine) flushCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.flushes
}

// cancelCount returns the number of cancels.
func (f *fakeEngine) cancelCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cancels
}

// closeCount returns the number of closes.
func (f *fakeEngine) closeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closes
}

// testBudget builds a budget with a generous session cap.
func testBudget(t *testing.T, sessionBytes int64) *resource.Budget {
	t.Helper()
	budget, err := resource.NewBudget(resource.Options{
		TotalBytes:         1 << 20,
		MaxSessionBytes:    sessionBytes,
		ProviderCopyFactor: 1.0,
	})
	if err != nil {
		t.Fatalf("new budget: %v", err)
	}
	t.Cleanup(func() {
		if err := budget.Close(); err != nil {
			t.Errorf("close budget: %v", err)
		}
	})
	return budget
}

// newTestSession builds a session with a fake engine.
func newTestSession(t *testing.T, tweak func(*Options)) (*Session, *fakeEngine, *resource.Budget) {
	t.Helper()
	budget := testBudget(t, 1<<18)
	engine := newFakeEngine()
	opts := Options{
		ID:     "session-1",
		Config: speech.SessionConfig{Model: "mock", Format: speech.FormatPCM16Mono16k},
		Budget: mustSession(t, budget, "session-1"),
		Engine: func(ctx context.Context, sink Sink) (Engine, error) {
			engine.sink = sink
			return engine, nil
		},
	}
	if tweak != nil {
		tweak(&opts)
	}
	s, err := New(context.Background(), opts)
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, engine, budget
}

// mustSession returns the session budget of the test budget.
func mustSession(t *testing.T, budget *resource.Budget, id string) *resource.SessionBudget {
	t.Helper()
	sb, err := budget.Session(id)
	if err != nil {
		t.Fatalf("session budget: %v", err)
	}
	return sb
}

// pcmFrame builds a PCM16 mono frame of n samples.
func pcmFrame(n int) speech.AudioFrame {
	data := make([]byte, 2*n)
	for i := 0; i < n; i++ {
		data[2*i] = byte(i)
		data[2*i+1] = 0
	}
	return speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: data}
}

// nextEvent reads the next event of the session.
func nextEvent(t *testing.T, s *Session) speech.Event {
	t.Helper()
	select {
	case ev, ok := <-s.Events():
		if !ok {
			t.Fatal("the event channel is closed")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("no event arrived")
	}
	return speech.Event{}
}

// drainEvents reads every event until the channel is closed.
func drainEvents(s *Session) []speech.Event {
	var out []speech.Event
	for ev := range s.Events() {
		out = append(out, ev)
	}
	return out
}

func TestNewRejectsInvalidOptions(t *testing.T) {
	budget := testBudget(t, 1<<18)
	tests := []struct {
		name string
		opts Options
		code speech.Code
	}{
		{
			name: "empty id",
			opts: Options{Config: speech.SessionConfig{Format: speech.FormatPCM16Mono16k}},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "nil budget",
			opts: Options{ID: "s"},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "nil engine",
			opts: Options{ID: "s", Budget: mustSession(t, budget, "s")},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "invalid format",
			opts: Options{
				ID:     "s",
				Config: speech.SessionConfig{Format: speech.AudioFormat{Encoding: "pcm_u8", SampleRate: 16000, Channels: 1}},
				Budget: mustSession(t, budget, "s"),
				Engine: func(context.Context, Sink) (Engine, error) { return newFakeEngine(), nil },
			},
			code: speech.CodeInvalidArgument,
		},
		{
			name: "assessment with a non raw mode",
			opts: Options{
				ID:     "s",
				Config: speech.SessionConfig{Mode: speech.ModeFast, Purpose: speech.PurposeAssessment, Format: speech.FormatPCM16Mono16k},
				Budget: mustSession(t, budget, "s"),
				Engine: func(context.Context, Sink) (Engine, error) { return newFakeEngine(), nil },
			},
			code: speech.CodeAssessmentPolicy,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(context.Background(), tc.opts)
			if err == nil {
				t.Fatal("expected an error")
			}
			if got := speech.CodeOf(err); got != tc.code {
				t.Fatalf("code = %s, want %s (err=%v)", got, tc.code, err)
			}
		})
	}
}

func TestSessionCreatedIsTheFirstEvent(t *testing.T) {
	s, _, _ := newTestSession(t, nil)
	ev := nextEvent(t, s)
	if ev.Type != speech.EventSessionCreated {
		t.Fatalf("type = %s, want %s", ev.Type, speech.EventSessionCreated)
	}
	if ev.Seq != 1 {
		t.Fatalf("seq = %d, want 1", ev.Seq)
	}
	if ev.SessionID != s.ID() {
		t.Fatalf("session id = %q, want %q", ev.SessionID, s.ID())
	}
	payload, ok := ev.Payload.(speech.SessionCreatedPayload)
	if !ok {
		t.Fatalf("payload = %T, want speech.SessionCreatedPayload", ev.Payload)
	}
	if payload.Segmentation != speech.SegmentationCustom {
		t.Errorf("segmentation = %s, want %s", payload.Segmentation, speech.SegmentationCustom)
	}
	if payload.Streaming != speech.StreamingSimulated {
		t.Errorf("streaming = %s, want %s", payload.Streaming, speech.StreamingSimulated)
	}
	if payload.SampleRate != 16000 {
		t.Errorf("sample rate = %d, want 16000", payload.SampleRate)
	}
}

func TestFeedAdmitsAndCopiesTheAudio(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	frame := pcmFrame(160)
	if err := s.Feed(context.Background(), frame); err != nil {
		t.Fatalf("feed: %v", err)
	}
	// The caller reuses its buffer: the session must hold a copy.
	for i := range frame.Data {
		frame.Data[i] = 0xff
	}

	engine.mu.Lock()
	chunks := engine.chunks
	starts := engine.starts
	engine.mu.Unlock()
	if len(chunks) != 1 {
		t.Fatalf("chunks = %d, want 1", len(chunks))
	}
	if starts[0] != 0 {
		t.Errorf("start sample = %d, want 0", starts[0])
	}
	original := pcmFrame(160).Data
	for i := range original {
		if chunks[0][i] != original[i] {
			t.Fatalf("the engine received the reused buffer at byte %d", i)
		}
	}
}

func TestFeedRefusesWhenTheBudgetIsExhausted(t *testing.T) {
	budget := testBudget(t, 1024)
	engine := newFakeEngine()
	sb := mustSession(t, budget, "session-1")
	s, err := New(context.Background(), Options{
		ID:     "session-1",
		Config: speech.SessionConfig{Format: speech.FormatPCM16Mono16k},
		Budget: sb,
		Engine: func(ctx context.Context, sink Sink) (Engine, error) {
			engine.sink = sink
			return engine, nil
		},
	})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer func() { _ = s.Close() }()
	_ = nextEvent(t, s)

	frame := pcmFrame(4096)
	err = s.Feed(context.Background(), frame)
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeBackpressure {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeBackpressure, err)
	}
	if engine.chunkCount() != 0 {
		t.Fatalf("the engine received %d chunks, want 0", engine.chunkCount())
	}
	if used := sb.Used(); used != 0 {
		t.Fatalf("the session holds %d bytes, want 0", used)
	}
	s.mu.Lock()
	accepted := s.accepted
	s.mu.Unlock()
	if accepted != 0 {
		t.Fatalf("accepted samples = %d, want 0", accepted)
	}
	// The session is still usable: a frame that fits is admitted.
	if err := s.Feed(context.Background(), pcmFrame(100)); err != nil {
		t.Fatalf("feed: %v", err)
	}
	if engine.chunkCount() != 1 {
		t.Fatalf("chunks = %d, want 1", engine.chunkCount())
	}
}

func TestFeedRefusesAnInvalidFrame(t *testing.T) {
	s, _, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	odd := speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: []byte{1, 2, 3}}
	if err := s.Feed(context.Background(), odd); err == nil {
		t.Fatal("expected an error")
	} else if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
		t.Fatalf("code = %s, want %s", got, speech.CodeInvalidArgument)
	}

	other := speech.AudioFrame{Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 8000, Channels: 1}, Data: []byte{1, 2}}
	if err := s.Feed(context.Background(), other); err == nil {
		t.Fatal("expected an error")
	} else if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
		t.Fatalf("code = %s, want %s", got, speech.CodeInvalidArgument)
	}
}

func TestEventSequenceIsMonotonic(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	created := nextEvent(t, s)
	last := created.Seq

	engine.mu.Lock()
	engine.onAudio = func(ctx context.Context, sink Sink, chunk AudioChunk) error {
		sink.Speech(true, chunk.StartSample)
		return nil
	}
	engine.mu.Unlock()

	for i := 0; i < 3; i++ {
		if err := s.Feed(context.Background(), pcmFrame(1600)); err != nil {
			t.Fatalf("feed: %v", err)
		}
	}
	if err := s.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	for _, ev := range drainEvents(s) {
		if ev.Seq != last+1 {
			t.Fatalf("seq = %d after %d, want %d", ev.Seq, last, last+1)
		}
		last = ev.Seq
	}
	if last == created.Seq {
		t.Fatal("no event was emitted")
	}
}

func TestFinishReturnsTheTranscriptAndCompletesTheSession(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	engine.mu.Lock()
	engine.onFlush = func(ctx context.Context, sink Sink) error {
		sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, StartSample: 0, EndSample: 160, Text: "hello"})
		sink.Complete(speech.Transcript{
			RawText:      "hello",
			SelectedText: "hello",
			Mode:         speech.ModeRaw,
			Purpose:      speech.PurposeGeneral,
			Segments:     []speech.Segment{{SegmentID: 1, Revision: 1, Text: "hello"}},
			Warnings:     []string{},
		})
		return nil
	}
	engine.mu.Unlock()

	transcript, err := s.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	if transcript.RawText != "hello" {
		t.Fatalf("raw text = %q, want %q", transcript.RawText, "hello")
	}
	if s.State() != speech.StateCompleted {
		t.Fatalf("state = %s, want %s", s.State(), speech.StateCompleted)
	}

	events := drainEvents(s)
	if len(events) == 0 {
		t.Fatal("no event was emitted")
	}
	last := events[len(events)-1]
	if last.Type != speech.EventSessionCompleted {
		t.Fatalf("last event = %s, want %s", last.Type, speech.EventSessionCompleted)
	}
	if _, ok := last.Payload.(speech.Transcript); !ok {
		t.Fatalf("payload = %T, want speech.Transcript", last.Payload)
	}
}

func TestFinishIsIdempotent(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	engine.mu.Lock()
	engine.onFlush = func(ctx context.Context, sink Sink) error {
		sink.Complete(speech.Transcript{RawText: "x", SelectedText: "x", Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral})
		return nil
	}
	engine.mu.Unlock()

	first, err := s.Finish(context.Background())
	if err != nil {
		t.Fatalf("finish: %v", err)
	}
	second, err := s.Finish(context.Background())
	if err != nil {
		t.Fatalf("second finish: %v", err)
	}
	if first.RawText != second.RawText {
		t.Fatalf("the transcripts differ: %q and %q", first.RawText, second.RawText)
	}
	if engine.flushCount() != 1 {
		t.Fatalf("flushes = %d, want 1", engine.flushCount())
	}
}

func TestFinishAfterCancelReportsTheCancel(t *testing.T) {
	s, _, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	if err := s.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if _, err := s.Finish(context.Background()); err == nil {
		t.Fatal("expected an error")
	} else if got := speech.CodeOf(err); got != speech.CodeCanceled {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeCanceled, err)
	}
}

func TestTerminalEventIsEmittedExactlyOnce(t *testing.T) {
	s, _, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	if err := s.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	if err := s.Cancel(); err != nil {
		t.Fatalf("second cancel: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	terminals := 0
	for _, ev := range drainEvents(s) {
		switch ev.Type {
		case speech.EventSessionCanceled, speech.EventSessionCompleted:
			terminals++
		case speech.EventError:
			if payload, ok := ev.Payload.(speech.ErrorPayload); ok && payload.Terminal {
				terminals++
			}
		}
	}
	if terminals != 1 {
		t.Fatalf("terminal events = %d, want 1", terminals)
	}
	if s.State() != speech.StateCanceled {
		t.Fatalf("state = %s, want %s", s.State(), speech.StateCanceled)
	}
}

func TestCloseCancelsAnUnfinishedSession(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if s.State() != speech.StateCanceled {
		t.Fatalf("state = %s, want %s", s.State(), speech.StateCanceled)
	}
	if engine.cancelCount() != 1 {
		t.Fatalf("cancels = %d, want 1", engine.cancelCount())
	}
	if engine.closeCount() != 1 {
		t.Fatalf("closes = %d, want 1", engine.closeCount())
	}
	// Close is idempotent.
	if err := s.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if engine.closeCount() != 1 {
		t.Fatalf("closes = %d, want 1", engine.closeCount())
	}
}

func TestCloseReleasesTheBudget(t *testing.T) {
	budget := testBudget(t, 1<<18)
	sb := mustSession(t, budget, "session-1")
	engine := newFakeEngine()
	s, err := New(context.Background(), Options{
		ID:     "session-1",
		Config: speech.SessionConfig{Format: speech.FormatPCM16Mono16k},
		Budget: sb,
		Engine: func(ctx context.Context, sink Sink) (Engine, error) {
			engine.sink = sink
			return engine, nil
		},
	})
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	_ = nextEvent(t, s)
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := sb.Reserve(16, resource.CategoryRing); err == nil {
		t.Fatal("the released session budget still accepts a reservation")
	} else if got := speech.CodeOf(err); got != speech.CodeCanceled {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeCanceled, err)
	}
}

func TestSlowConsumerEndsTheSession(t *testing.T) {
	grace := terminalEventGrace
	terminalEventGrace = 50 * time.Millisecond
	defer func() { terminalEventGrace = grace }()

	s, _, _ := newTestSession(t, func(o *Options) {
		o.EventBuffer = 1
		o.SlowConsumerTimeout = 20 * time.Millisecond
	})
	// The consumer never reads: the second event cannot be delivered.
	if err := s.Feed(context.Background(), pcmFrame(1600)); err != nil {
		t.Fatalf("feed: %v", err)
	}

	deadline := time.After(3 * time.Second)
	for s.State() != speech.StateFailed {
		select {
		case <-deadline:
			t.Fatalf("state = %s, want %s", s.State(), speech.StateFailed)
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestOutOfOrderFinalEndsTheSession(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	engine.mu.Lock()
	engine.onAudio = func(ctx context.Context, sink Sink, chunk AudioChunk) error {
		_ = sink.Segment(speech.Segment{SegmentID: 2, Revision: 1, Text: "second"})
		_ = sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "first"})
		return nil
	}
	engine.mu.Unlock()

	if err := s.Feed(context.Background(), pcmFrame(160)); err != nil {
		t.Fatalf("feed: %v", err)
	}

	deadline := time.After(3 * time.Second)
	for s.State() != speech.StateFailed {
		select {
		case <-deadline:
			t.Fatalf("state = %s, want %s", s.State(), speech.StateFailed)
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}

func TestFeedAfterFinishIsRefused(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	engine.mu.Lock()
	engine.onFlush = func(ctx context.Context, sink Sink) error {
		sink.Complete(speech.Transcript{RawText: "", SelectedText: "", Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral})
		return nil
	}
	engine.mu.Unlock()

	if _, err := s.Finish(context.Background()); err != nil {
		t.Fatalf("finish: %v", err)
	}
	err := s.Feed(context.Background(), pcmFrame(160))
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeCanceled {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeCanceled, err)
	}
}

func TestFinishStopsTheWaitWhenTheContextExpires(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	engine.mu.Lock()
	engine.onFlush = func(ctx context.Context, sink Sink) error {
		return nil
	}
	engine.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	_, err := s.Finish(ctx)
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeDeadlineExceeded {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeDeadlineExceeded, err)
	}
	// The session is not canceled: the deadline only stopped the wait.
	if s.State() == speech.StateCanceled {
		t.Fatal("the session was canceled")
	}
}

func TestConcurrentFeedFinishAndCancel(t *testing.T) {
	s, _, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = s.Feed(context.Background(), pcmFrame(160))
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		_, _ = s.Finish(context.Background())
	}()
	wg.Add(1)
	go func() {
		defer wg.Done()
		_ = s.Cancel()
	}()
	wg.Wait()
	_ = s.Close()

	terminals := 0
	for _, ev := range drainEvents(s) {
		switch ev.Type {
		case speech.EventSessionCanceled, speech.EventSessionCompleted:
			terminals++
		case speech.EventError:
			if payload, ok := ev.Payload.(speech.ErrorPayload); ok && payload.Terminal {
				terminals++
			}
		}
	}
	if terminals > 1 {
		t.Fatalf("terminal events = %d, want at most 1", terminals)
	}
}

func TestNoGoroutineLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	for i := 0; i < 20; i++ {
		s, _, _ := newTestSession(t, nil)
		_ = nextEvent(t, s)
		if err := s.Feed(context.Background(), pcmFrame(160)); err != nil {
			t.Fatalf("feed: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		drainEvents(s)
	}
	// The goroutines of the closed sessions need a moment to return.
	for i := 0; i < 100; i++ {
		if runtime.NumGoroutine() <= before+2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("goroutines grew from %d to %d", before, runtime.NumGoroutine())
}

func TestStateTransitions(t *testing.T) {
	tests := []struct {
		name string
		// steps are the calls made on the session, in order.
		steps []string
		want  speech.SessionState
	}{
		{
			name:  "a new session stays new",
			steps: []string{},
			want:  speech.StateNew,
		},
		{
			name:  "the first feed activates the session",
			steps: []string{"feed"},
			want:  speech.StateActive,
		},
		{
			name:  "a finish of an empty session completes it",
			steps: []string{"finish"},
			want:  speech.StateCompleted,
		},
		{
			name:  "a feed then a finish completes the session",
			steps: []string{"feed", "finish"},
			want:  speech.StateCompleted,
		},
		{
			name:  "a cancel of a new session cancels it",
			steps: []string{"cancel"},
			want:  speech.StateCanceled,
		},
		{
			name:  "a cancel of an active session cancels it",
			steps: []string{"feed", "cancel"},
			want:  speech.StateCanceled,
		},
		{
			name:  "a cancel after a finish keeps the session completed",
			steps: []string{"finish", "cancel"},
			want:  speech.StateCompleted,
		},
		{
			name:  "a feed after a finish keeps the session completed",
			steps: []string{"finish", "feed"},
			want:  speech.StateCompleted,
		},
		{
			name:  "a close of an active session cancels it",
			steps: []string{"feed", "close"},
			want:  speech.StateCanceled,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, engine, _ := newTestSession(t, nil)
			_ = nextEvent(t, s)
			engine.mu.Lock()
			engine.onFlush = func(ctx context.Context, sink Sink) error {
				sink.Complete(speech.Transcript{Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral})
				return nil
			}
			engine.mu.Unlock()

			for _, step := range tc.steps {
				switch step {
				case "feed":
					_ = s.Feed(context.Background(), pcmFrame(160))
				case "finish":
					_, _ = s.Finish(context.Background())
				case "cancel":
					_ = s.Cancel()
				case "close":
					_ = s.Close()
				}
			}
			if got := s.State(); got != tc.want {
				t.Fatalf("state = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestSessionErrorCarriesTheCode(t *testing.T) {
	s, _, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	if err := s.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	_, err := s.Finish(context.Background())
	var typed *speech.Error
	if !errors.As(err, &typed) {
		t.Fatalf("error = %v, want a *speech.Error", err)
	}
	if typed.Code != speech.CodeCanceled {
		t.Fatalf("code = %s, want %s", typed.Code, speech.CodeCanceled)
	}
}

// TestDrainAnswersTheIdempotentCommands checks that a session that already
// reached its terminal state still answers Close and Cancel: closing a
// finished session must not report a refusal and must release its resources.
func TestDrainAnswersTheIdempotentCommands(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	if err := s.Cancel(); err != nil {
		t.Fatalf("cancel: %v", err)
	}
	select {
	case <-s.actorDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the actor did not leave after the terminal state")
	}

	closeCmd := command{kind: cmdClose, reply: make(chan error, 1)}
	cancelCmd := command{kind: cmdCancel, reply: make(chan error, 1)}
	feedCmd := command{kind: cmdFeed, reply: make(chan error, 1)}
	s.cmds <- closeCmd
	s.cmds <- cancelCmd
	s.cmds <- feedCmd
	s.drainCommands()

	if err := <-closeCmd.reply; err != nil {
		t.Fatalf("the drain refused the close of a finished session: %v", err)
	}
	if err := <-cancelCmd.reply; err != nil {
		t.Fatalf("the drain refused the cancel of a finished session: %v", err)
	}
	if got := speech.CodeOf(<-feedCmd.reply); got != speech.CodeCanceled {
		t.Fatalf("code of the refused feed = %s, want %s", got, speech.CodeCanceled)
	}
	if engine.closeCount() != 1 {
		t.Fatalf("closes = %d, want 1", engine.closeCount())
	}
}

func TestCloseRetriesBudgetAfterRealLeaseReturns(t *testing.T) {
	released := make(chan struct{})
	s, engine, _ := newTestSession(t, func(o *Options) { o.OnReleased = func() { close(released) } })
	lease, err := s.budget.Reserve(16, resource.CategoryPending)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("first close: %v", err)
	}
	select {
	case <-released:
		t.Fatal("released with active lease")
	default:
	}
	lease.Release()
	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("settlement did not run")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if engine.closeCount() != 1 {
		t.Fatalf("engine closed %d times", engine.closeCount())
	}
}

type closeErrorEngine struct {
	*fakeEngine
	err error
}

func (e *closeErrorEngine) Close() error {
	return errors.Join(e.fakeEngine.Close(), e.err)
}

func TestClosePreservesEngineErrorAcrossBudgetSettlement(t *testing.T) {
	sentinel := errors.New("engine close failed")
	s, _, _ := newTestSession(t, func(o *Options) {
		o.Engine = func(_ context.Context, sink Sink) (Engine, error) {
			engine := newFakeEngine()
			engine.sink = sink
			return &closeErrorEngine{fakeEngine: engine, err: sentinel}, nil
		}
	})
	lease, err := s.budget.Reserve(16, resource.CategoryPending)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); !errors.Is(err, sentinel) || speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("first close: %v", err)
	}
	lease.Release()
	if err := s.Close(); !errors.Is(err, sentinel) {
		t.Fatalf("retry lost engine error: %v", err)
	}
}

type deferredCloseEngine struct {
	*fakeEngine
	done chan struct{}
	err  error
}

func (e *deferredCloseEngine) Close() error {
	select {
	case <-e.done:
		return e.err
	default:
		return nil
	}
}
func (e *deferredCloseEngine) CloseDone() <-chan struct{} { return e.done }

func TestReleaseWaitsForEngineSettlement(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		holdAudio bool
	}{
		{name: "success"},
		{name: "pending-audio", holdAudio: true},
		{name: "failure", err: errors.New("deferred close failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			released := make(chan struct{})
			engine := &deferredCloseEngine{fakeEngine: newFakeEngine(), done: make(chan struct{}), err: tc.err}
			var settle sync.Once
			finish := func() { settle.Do(func() { close(engine.done) }) }
			t.Cleanup(finish)
			s, _, _ := newTestSession(t, func(o *Options) {
				o.OnReleased = func() { close(released) }
				o.Engine = func(_ context.Context, sink Sink) (Engine, error) { engine.sink = sink; return engine, nil }
			})
			var lease speech.BufferLease
			if tc.holdAudio {
				var err error
				lease, err = s.budget.Reserve(16, resource.CategoryPending)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(lease.Release)
			}
			if err := s.Close(); speech.CodeOf(err) != speech.CodeDeadlineExceeded || (tc.holdAudio && !errors.Is(err, speech.ErrResourceExhausted)) {
				t.Fatalf("pending close = %v, want DEADLINE_EXCEEDED", err)
			}
			select {
			case <-released:
				t.Fatal("released before engine settled")
			default:
			}
			finish()
			if lease != nil {
				lease.Release()
			}
			select {
			case <-released:
			case <-time.After(time.Second):
				t.Fatal("settlement did not release session")
			}
			if err := s.Close(); !errors.Is(err, tc.err) || (tc.err == nil && err != nil) {
				t.Fatalf("settled close = %v, want %v", err, tc.err)
			}
		})
	}
}
