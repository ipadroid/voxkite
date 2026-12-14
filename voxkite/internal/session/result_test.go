package session

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestHeavyResultDoesNotWaitForActorMailbox(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	engine.mu.Unlock()
	feed := make(chan error, 1)
	go func() { feed <- s.Feed(context.Background(), pcmFrame(1)) }()
	<-entered
	for i := 0; i < cap(s.cmds); i++ {
		s.cmds <- command{kind: cmdPartial}
	}
	sched, err := scheduler.New(scheduler.Options{HeavySlots: 1, LightSlots: 1, MaxHeavyQueue: 2, MaxLightQueue: 1, AgingInterval: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sched.Close(context.Background()) }()
	started := make(chan struct{})
	handle, err := sched.Submit(context.Background(), scheduler.Task{ID: "result", Lane: scheduler.LaneHeavy, Run: func(context.Context) error {
		close(started)
		return engine.sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "final"})
	}})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	blocked := false
	select {
	case <-handle.Done():
		if err := handle.Err(); err != nil {
			t.Error(err)
		}
	case <-time.After(250 * time.Millisecond):
		blocked = true
	}
	close(release)
	if err := feedResult(t, feed); err != nil {
		t.Error(err)
	}
	<-handle.Done()
	if blocked {
		t.Fatal("heavy task waited for the full actor mailbox")
	}
}

func TestResultSlotsStayReservedUntilConsumedAndAreReclaimed(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	engine.mu.Unlock()
	feed := make(chan error, 1)
	go func() { feed <- s.Feed(context.Background(), pcmFrame(1)) }()
	<-entered
	slots := make([]ResultSlot, 0, cap(s.results))
	for i := 0; i < cap(s.results); i++ {
		slot, err := s.sink.ReserveResult()
		if err != nil {
			close(release)
			t.Fatal(err)
		}
		if err := slot.Publish(func(Sink) {}); err != nil {
			close(release)
			t.Fatal(err)
		}
		slots = append(slots, slot)
	}
	slots[0].Release()
	if _, err := s.sink.ReserveResult(); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Errorf("published reservation was released early: %v", err)
	}
	s.sink.Fail(speech.NewError(speech.CodeInternal, "first"))
	s.sink.Fail(speech.NewError(speech.CodeUnavailable, "second"))
	close(release)
	if err := feedResult(t, feed); err != nil {
		t.Errorf("feed: %v", err)
	}
	<-s.actorDone
	s.resultMu.Lock()
	retained := len(s.resultSlots)
	s.resultMu.Unlock()
	if retained != 0 || len(s.results) != 0 {
		t.Fatalf("retained slots=%d batches=%d", retained, len(s.results))
	}
	if got := s.terminalError(); speech.CodeOf(got) != speech.CodeInternal {
		t.Fatalf("terminal = %v, want first fatal", got)
	}
	var accepted int64
	for ev := range s.Events() {
		if p, ok := ev.Payload.(speech.AudioAcceptedPayload); ok {
			accepted = p.AcceptedSamples
		}
	}
	if accepted != 1 {
		t.Fatalf("accepted samples = %d, want 1 before fatal", accepted)
	}
}

func TestResultBatchOrderAndCapacityRelease(t *testing.T) {
	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	engine.mu.Unlock()
	feed := make(chan error, 1)
	go func() { feed <- s.Feed(context.Background(), pcmFrame(5)) }()
	<-entered
	first, err := s.sink.ReserveResult()
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	second, err := s.sink.ReserveResult()
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	if err := first.Publish(func(sink Sink) { _ = sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "final"}) }); err != nil {
		close(release)
		t.Fatal(err)
	}
	if err := second.Publish(func(sink Sink) {
		sink.Corrected(speech.TranscriptCorrectedPayload{Text: "corrected"})
		sink.Complete(speech.Transcript{SelectedText: "corrected"})
	}); err != nil {
		close(release)
		t.Fatal(err)
	}
	close(release)
	if err := feedResult(t, feed); err != nil {
		t.Fatal(err)
	}
	var kinds []speech.EventType
	for ev := range s.Events() {
		kinds = append(kinds, ev.Type)
	}
	want := []speech.EventType{speech.EventAudioAccepted, speech.EventTranscriptFinal, speech.EventTranscriptCorrected, speech.EventSessionCompleted}
	if len(kinds) != len(want) {
		t.Fatalf("events = %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("events = %v", kinds)
		}
	}
	<-s.actorDone
	s.resultMu.Lock()
	retained := len(s.resultSlots)
	s.resultMu.Unlock()
	if retained != 0 {
		t.Fatalf("retained slots = %d", retained)
	}
}

func TestCancelAndFatalWakeWithFullQueues(t *testing.T) {
	for _, fatal := range []bool{false, true} {
		name := "cancel"
		if fatal {
			name = "fatal"
		}
		t.Run(name, func(t *testing.T) {
			s, engine, _ := newTestSession(t, nil)
			_ = nextEvent(t, s)
			entered, release := make(chan struct{}), make(chan struct{})
			engine.mu.Lock()
			engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
			engine.mu.Unlock()
			feed := make(chan error, 1)
			go func() { feed <- s.Feed(context.Background(), pcmFrame(1)) }()
			<-entered
			for i := 0; i < cap(s.cmds); i++ {
				s.cmds <- command{kind: cmdPartial}
			}
			for i := 0; i < cap(s.results); i++ {
				slot, err := s.sink.ReserveResult()
				if err != nil {
					close(release)
					t.Fatal(err)
				}
				if err := slot.Publish(func(Sink) {}); err != nil {
					close(release)
					t.Fatal(err)
				}
			}
			stopped := make(chan struct{})
			if fatal {
				s.sink.Fail(speech.NewError(speech.CodeInternal, "fatal"))
				close(stopped)
			} else {
				go func() { _ = s.Cancel(); close(stopped) }()
			}
			close(release)
			if err := feedResult(t, feed); err != nil {
				t.Error(err)
			}
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("termination blocked by full queues")
			}
			select {
			case <-s.actorDone:
			case <-time.After(2 * time.Second):
				t.Fatal("actor did not stop")
			}
			s.resultMu.Lock()
			n := len(s.resultSlots)
			s.resultMu.Unlock()
			if n != 0 || len(s.results) != 0 {
				t.Fatalf("retained reservations=%d queue=%d", n, len(s.results))
			}
		})
	}
}

func TestCancelWakesSlowEventDelivery(t *testing.T) {
	s, _, _ := newTestSession(t, func(o *Options) { o.EventBuffer = 1; o.SlowConsumerTimeout = time.Second })
	slot, err := s.sink.ReserveResult()
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	if err := slot.Publish(func(sink Sink) {
		close(entered)
		_ = sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "final"})
	}); err != nil {
		t.Fatal(err)
	}
	<-entered
	canceled := make(chan struct{})
	go func() { _ = s.Cancel(); close(canceled) }()
	<-s.cancelWake
	created := nextEvent(t, s)
	if created.Type != speech.EventSessionCreated {
		t.Fatalf("first event = %s", created.Type)
	}
	var last uint64 = created.Seq
	for ev := range s.Events() {
		if ev.Seq != last+1 {
			t.Fatalf("sequence gap after %d: %d", last, ev.Seq)
		}
		last = ev.Seq
	}
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel did not complete")
	}
}

func TestFinalTextBudget(t *testing.T) {
	for _, mode := range []string{"synchronous", "reserved"} {
		t.Run(mode, func(t *testing.T) {
			s, engine, _ := newTestSession(t, func(o *Options) { o.MaxFinalTextBytes = 6 })
			_ = nextEvent(t, s)
			apply := func(sink Sink) {
				_ = sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "你", Language: "en"})
				_ = sink.Segment(speech.Segment{SegmentID: 2, Revision: 1, Text: "x"})
				_ = sink.Segment(speech.Segment{SegmentID: 3, Revision: 1, Text: "secret"})
				_ = sink.Segment(speech.Segment{SegmentID: 4, Revision: 1, Text: "later"})
				sink.Complete(speech.Transcript{RawText: "later"})
			}
			if mode == "synchronous" {
				engine.mu.Lock()
				engine.onAudio = func(ctx context.Context, sink Sink, _ AudioChunk) error { apply(OperationSink(ctx, sink)); return nil }
				engine.mu.Unlock()
			} else {
				entered, release := make(chan struct{}), make(chan struct{})
				engine.mu.Lock()
				engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
				engine.mu.Unlock()
				feed := make(chan error, 1)
				go func() { feed <- s.Feed(context.Background(), pcmFrame(1)) }()
				<-entered
				slot, err := s.sink.ReserveResult()
				if err != nil {
					close(release)
					t.Fatal(err)
				}
				if err := slot.Publish(apply); err != nil {
					close(release)
					t.Fatal(err)
				}
				close(release)
				if err := feedResult(t, feed); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "synchronous" {
				if err := s.Feed(context.Background(), pcmFrame(1)); err != nil {
					t.Fatal(err)
				}
			}
			var events []speech.Event
			for ev := range s.Events() {
				events = append(events, ev)
			}
			want := []speech.EventType{speech.EventAudioAccepted, speech.EventTranscriptFinal, speech.EventTranscriptFinal, speech.EventError}
			if len(events) != len(want) {
				t.Fatalf("events = %+v", events)
			}
			for i, ev := range events {
				if ev.Type != want[i] || ev.Seq != uint64(i+2) {
					t.Fatalf("event %d = %+v", i, ev)
				}
			}
			if p := events[0].Payload.(speech.AudioAcceptedPayload); p.AcceptedSamples != 1 {
				t.Fatalf("accepted = %d", p.AcceptedSamples)
			}
			if p := events[1].Payload.(speech.Segment); p.Text != "你" || p.Language != "en" {
				t.Fatalf("first = %+v", p)
			}
			if p := events[2].Payload.(speech.Segment); p.Text != "x" {
				t.Fatalf("second = %+v", p)
			}
			p := events[3].Payload.(speech.ErrorPayload)
			if !p.Terminal || p.Error.Code != speech.CodeResourceExhausted || strings.Contains(p.Error.Message, "secret") {
				t.Fatalf("terminal = %+v", p)
			}
			if s.lastSegmentID != 2 || speech.CodeOf(s.terminalError()) != speech.CodeResourceExhausted {
				t.Fatalf("last ID = %d, error = %v", s.lastSegmentID, s.terminalError())
			}
		})
	}
}

func TestFinalTextBudgetDefaultAndNegative(t *testing.T) {
	budget := testBudget(t, 1<<18)
	sb := mustSession(t, budget, "negative")
	_, err := New(context.Background(), Options{ID: "negative", Config: speech.SessionConfig{Format: speech.FormatPCM16Mono16k}, Budget: sb, Engine: func(context.Context, Sink) (Engine, error) { return newFakeEngine(), nil }, MaxFinalTextBytes: -1})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("negative limit: %v", err)
	}
	if err := sb.Release(); err != nil {
		t.Fatal(err)
	}

	s, engine, _ := newTestSession(t, nil)
	_ = nextEvent(t, s)
	engine.mu.Lock()
	engine.onAudio = func(ctx context.Context, sink Sink, _ AudioChunk) error {
		op := OperationSink(ctx, sink)
		_ = op.Segment(speech.Segment{SegmentID: 1, Text: strings.Repeat("a", 1<<20)})
		_ = op.Segment(speech.Segment{SegmentID: 2, Text: "b"})
		return nil
	}
	engine.mu.Unlock()
	if err := s.Feed(context.Background(), pcmFrame(1)); err != nil {
		t.Fatal(err)
	}
	var kinds []speech.EventType
	for ev := range s.Events() {
		kinds = append(kinds, ev.Type)
	}
	if len(kinds) != 3 || kinds[0] != speech.EventAudioAccepted || kinds[1] != speech.EventTranscriptFinal || kinds[2] != speech.EventError || speech.CodeOf(s.terminalError()) != speech.CodeResourceExhausted {
		t.Fatalf("events = %v, error = %v", kinds, s.terminalError())
	}
}

func TestFinalBudgetValidatesOrderFirst(t *testing.T) {
	s, engine, _ := newTestSession(t, func(o *Options) { o.MaxFinalTextBytes = 1 })
	_ = nextEvent(t, s)
	engine.mu.Lock()
	engine.onAudio = func(ctx context.Context, sink Sink, _ AudioChunk) error {
		op := OperationSink(ctx, sink)
		_ = op.Segment(speech.Segment{SegmentID: 2, Text: "a"})
		_ = op.Segment(speech.Segment{SegmentID: 1, Text: "too long"})
		return nil
	}
	engine.mu.Unlock()
	if err := s.Feed(context.Background(), pcmFrame(1)); err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	if got := speech.CodeOf(s.terminalError()); got != speech.CodeInternal {
		t.Fatalf("error = %s, want ordering error", got)
	}
}

func TestFinalBudgetDoesNotLimitOtherPayloads(t *testing.T) {
	s, engine, _ := newTestSession(t, func(o *Options) { o.MaxFinalTextBytes = 1; o.Config.Preview = true })
	_ = nextEvent(t, s)
	engine.mu.Lock()
	engine.onAudio = func(ctx context.Context, sink Sink, _ AudioChunk) error {
		op := OperationSink(ctx, sink)
		_ = op.Partial(speech.Segment{SegmentID: 1, Revision: 1, Text: "preview"})
		op.Corrected(speech.TranscriptCorrectedPayload{Text: "corrected"})
		_ = op.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "a"})
		op.Complete(speech.Transcript{RawText: "complete payload"})
		return nil
	}
	engine.mu.Unlock()
	if err := s.Feed(context.Background(), pcmFrame(1)); err != nil {
		t.Fatal(err)
	}
	var kinds []speech.EventType
	for ev := range s.Events() {
		kinds = append(kinds, ev.Type)
	}
	want := []speech.EventType{speech.EventAudioAccepted, speech.EventTranscriptPartial, speech.EventTranscriptCorrected, speech.EventTranscriptFinal, speech.EventSessionCompleted}
	if len(kinds) != len(want) {
		t.Fatalf("events = %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("events = %v", kinds)
		}
	}
}

func TestCompleteTranscriptPayloadLimits(t *testing.T) {
	const limit = 8 << 20
	large := strings.Repeat("x", limit)
	tests := []struct {
		name       string
		transcript speech.Transcript
		valid      bool
	}{
		{"exact bytes", speech.Transcript{RawText: large}, true},
		{"duplicate fields count separately", speech.Transcript{RawText: large, SelectedText: large}, false},
		{"raw", speech.Transcript{RawText: large + "x"}, false},
		{"normalized", speech.Transcript{NormalizedText: large + "x"}, false},
		{"rewritten", speech.Transcript{RewrittenText: large + "x"}, false},
		{"selected", speech.Transcript{SelectedText: large + "x"}, false},
		{"mode", speech.Transcript{Mode: speech.Mode(large + "x")}, false},
		{"purpose", speech.Transcript{Purpose: speech.Purpose(large + "x")}, false},
		{"segment text", speech.Transcript{Segments: []speech.Segment{{Text: large + "x"}}}, false},
		{"segment language", speech.Transcript{Segments: []speech.Segment{{Language: large + "x"}}}, false},
		{"warning", speech.Transcript{Warnings: []string{large + "x"}}, false},
		{"utf8 bytes", speech.Transcript{RawText: large[:limit-2] + "你"}, false},
		{"segment count boundary", speech.Transcript{Segments: make([]speech.Segment, 8192)}, true},
		{"segment count exceeded", speech.Transcript{Segments: make([]speech.Segment, 8193)}, false},
		{"warning count boundary", speech.Transcript{Warnings: make([]string, 512)}, true},
		{"warning count exceeded", speech.Transcript{Warnings: make([]string, 513)}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, engine, _ := newTestSession(t, nil)
			_ = nextEvent(t, s)
			engine.mu.Lock()
			engine.onFlush = func(ctx context.Context, sink Sink) error {
				sink.Complete(tc.transcript)
				sink.Complete(speech.Transcript{RawText: "later"})
				return nil
			}
			engine.mu.Unlock()
			got, err := s.Finish(context.Background())
			events := drainEvents(s)
			if len(events) != 1 {
				t.Fatalf("events = %d, want one terminal", len(events))
			}
			if tc.valid {
				if err != nil || s.State() != speech.StateCompleted || events[0].Type != speech.EventSessionCompleted {
					t.Fatalf("finish error=%v state=%v event=%v", err, s.State(), events[0].Type)
				}
				if got.RawText != tc.transcript.RawText || len(got.Segments) != len(tc.transcript.Segments) || len(got.Warnings) != len(tc.transcript.Warnings) {
					t.Fatal("result changed")
				}
			} else {
				if speech.CodeOf(err) != speech.CodeResourceExhausted || s.State() != speech.StateFailed || events[0].Type != speech.EventError {
					t.Fatalf("finish error=%v state=%v event=%v", err, s.State(), events[0].Type)
				}
				p := events[0].Payload.(speech.ErrorPayload)
				if !p.Terminal || p.Error.Code != speech.CodeResourceExhausted || p.Error.Message != "session: transcript payload exceeds limit" {
					t.Fatalf("error payload = %+v", p)
				}
				if got.RawText != "" || len(got.Segments) != 0 || len(got.Warnings) != 0 {
					t.Fatal("rejected result retained")
				}
			}
		})
	}
}

func TestWeightedResultReservations(t *testing.T) {
	s := &Session{id: "test", results: make(chan *resultSlot, 2), resultSlots: make(map[*resultSlot]struct{}), maxPendingResultBytes: 10}
	k := &sink{s: s}
	check := func(n int, want speech.Code) {
		t.Helper()
		_, err := k.ReserveResultBytes(n)
		if speech.CodeOf(err) != want {
			t.Fatalf("reserve %d: %v, want %s", n, err, want)
		}
	}
	check(-1, speech.CodeInvalidArgument)
	check(11, speech.CodeResourceExhausted)
	a, err := k.ReserveResultBytes(6)
	if err != nil {
		t.Fatal(err)
	}
	check(5, speech.CodeBackpressure)
	b, err := k.ReserveResult()
	if err != nil {
		t.Fatal(err)
	}
	check(1, speech.CodeBackpressure)
	b.Release()
	b.Release()
	b, err = k.ReserveResultBytes(4)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Publish(func(Sink) {}); err != nil {
		t.Fatal(err)
	}
	b.Release()
	a.Release()
	a.Release()
	check(7, speech.CodeBackpressure)
	(<-s.results).consumed()
	c, err := k.ReserveResultBytes(10)
	if err != nil {
		t.Fatal(err)
	}
	c.Release()
	unpublished, err := k.ReserveResultBytes(3)
	if err != nil {
		t.Fatal(err)
	}
	s.closeResults()
	unpublished.Release()
	if s.pendingResultBytes != 0 || len(s.resultSlots) != 0 {
		t.Fatal("close retained reservation")
	}
	check(0, speech.CodeCanceled)
}

func TestWeightedResultsConcurrentAndTerminal(t *testing.T) {
	s, engine, _ := newTestSession(t, func(o *Options) { o.MaxPendingResultBytes = 8 })
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	engine.mu.Unlock()
	feed := make(chan error, 1)
	go func() { feed <- s.Feed(context.Background(), pcmFrame(1)) }()
	<-entered
	var wg sync.WaitGroup
	slots := make(chan ResultSlot, 32)
	for i := 0; i < cap(slots); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			slot, err := s.sink.ReserveResultBytes(1)
			if err == nil {
				slots <- slot
			} else if speech.CodeOf(err) != speech.CodeBackpressure {
				t.Errorf("reserve: %v", err)
			}
		}()
	}
	wg.Wait()
	close(slots)
	if len(slots) != 8 {
		t.Errorf("successful reservations = %d, want 8", len(slots))
	}
	for slot := range slots {
		if err := slot.Publish(func(Sink) {}); err != nil {
			t.Error(err)
		}
		slot.Release()
	}
	s.sink.Fail(speech.NewError(speech.CodeInternal, "first"))
	s.sink.Fail(speech.NewError(speech.CodeUnavailable, "second"))
	close(release)
	if err := feedResult(t, feed); err != nil {
		t.Error(err)
	}
	<-s.actorDone
	s.resultMu.Lock()
	remaining, count := s.pendingResultBytes, len(s.resultSlots)
	s.resultMu.Unlock()
	if remaining != 0 || count != 0 || len(s.results) != 0 || speech.CodeOf(s.terminalError()) != speech.CodeInternal {
		t.Fatalf("bytes=%d slots=%d queue=%d error=%v", remaining, count, len(s.results), s.terminalError())
	}
}

func TestPendingResultBytesOptions(t *testing.T) {
	budget := testBudget(t, 1<<18)
	sb := mustSession(t, budget, "negative-result")
	_, err := New(context.Background(), Options{ID: "negative-result", Config: speech.SessionConfig{Format: speech.FormatPCM16Mono16k}, Budget: sb, Engine: func(context.Context, Sink) (Engine, error) { return newFakeEngine(), nil }, MaxPendingResultBytes: -1})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("negative: %v", err)
	}
	if err := sb.Release(); err != nil {
		t.Fatal(err)
	}
	s, _, _ := newTestSession(t, nil)
	slot, err := s.sink.ReserveResultBytes(16 << 20)
	if err != nil {
		t.Fatal(err)
	}
	slot.Release()
	if _, err := s.sink.ReserveResultBytes((16 << 20) + 1); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("default limit: %v", err)
	}
}

func TestWeightedResultActorConsumption(t *testing.T) {
	s, _, _ := newTestSession(t, func(o *Options) { o.MaxPendingResultBytes = 9 })
	_ = nextEvent(t, s)
	ran := make(chan struct{})
	slot, err := s.sink.ReserveResultBytes(9)
	if err != nil {
		t.Fatal(err)
	}
	if err := slot.Publish(func(Sink) { close(ran) }); err != nil {
		t.Fatal(err)
	}
	<-ran
	// A subsequent result is processed only after the actor refunds the first.
	done := make(chan struct{})
	deadline := time.Now().Add(2 * time.Second)
	for {
		if time.Now().After(deadline) {
			t.Fatal("actor did not refund consumed result")
		}
		next, err := s.sink.ReserveResultBytes(9)
		if err == nil {
			if err := next.Publish(func(Sink) { close(done) }); err != nil {
				t.Fatal(err)
			}
			break
		}
		if speech.CodeOf(err) != speech.CodeBackpressure {
			t.Fatal(err)
		}
		runtime.Gosched()
	}
	<-done
}

func TestDirectSinkAccountsBlockedResults(t *testing.T) {
	s, engine, _ := newTestSession(t, func(o *Options) { o.MaxPendingResultBytes = 8 })
	_ = nextEvent(t, s)
	entered, release := make(chan struct{}), make(chan struct{})
	engine.mu.Lock()
	engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
	engine.mu.Unlock()
	feed := make(chan error, 1)
	go func() { feed <- s.Feed(context.Background(), pcmFrame(1)) }()
	<-entered
	if err := s.sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "你", Language: "en"}); err != nil {
		t.Fatal(err)
	}
	if err := s.sink.Partial(speech.Segment{Text: "four"}); err != nil {
		t.Fatal(err)
	}
	s.resultMu.Lock()
	bytes, count := s.pendingResultBytes, len(s.resultSlots)
	s.resultMu.Unlock()
	if bytes != 5 || count != 1 {
		close(release)
		t.Fatalf("pending bytes=%d slots=%d, want 5 and 1", bytes, count)
	}
	if err := s.sink.Segment(speech.Segment{Text: "four"}); speech.CodeOf(err) != speech.CodeBackpressure {
		close(release)
		t.Fatalf("segment: %v", err)
	}
	close(release)
	if err := feedResult(t, feed); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.resultMu.Lock()
		n := s.pendingResultBytes
		s.resultMu.Unlock()
		if n == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("result not refunded")
		}
		runtime.Gosched()
	}
	s.closeResults()
	if err := s.sink.Partial(speech.Segment{}); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("closed partial: %v", err)
	}
}

func TestDirectSinkTerminalPayloadLimits(t *testing.T) {
	cases := []struct {
		name string
		send func(*sink)
		want speech.Code
	}{
		{"corrected bytes", func(k *sink) {
			k.Corrected(speech.TranscriptCorrectedPayload{Text: strings.Repeat("x", 4<<20), Warnings: []string{"x"}})
		}, speech.CodeResourceExhausted},
		{"corrected warnings", func(k *sink) { k.Corrected(speech.TranscriptCorrectedPayload{Warnings: make([]string, 257)}) }, speech.CodeResourceExhausted},
		{"complete limit", func(k *sink) { k.Complete(speech.Transcript{Warnings: make([]string, 513)}) }, speech.CodeResourceExhausted},
		{"corrected budget", func(k *sink) {
			k.Corrected(speech.TranscriptCorrectedPayload{Text: "你好", Mode: speech.Mode("a"), Warnings: []string{"bc"}})
		}, speech.CodeResourceExhausted},
		{"complete budget", func(k *sink) {
			k.Complete(speech.Transcript{RawText: "你好", Segments: []speech.Segment{{Language: "eng"}}})
		}, speech.CodeResourceExhausted},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, engine, _ := newTestSession(t, func(o *Options) { o.MaxPendingResultBytes = 8 })
			_ = nextEvent(t, s)
			entered, release := make(chan struct{}), make(chan struct{})
			engine.mu.Lock()
			engine.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-release; return nil }
			engine.mu.Unlock()
			feed := make(chan error, 1)
			go func() { feed <- s.Feed(context.Background(), pcmFrame(1)) }()
			<-entered
			tc.send(s.sink)
			close(release)
			_ = feedResult(t, feed)
			select {
			case <-s.actorDone:
			case <-time.After(2 * time.Second):
				t.Fatal("terminal failure not delivered")
			}
			if got := speech.CodeOf(s.terminalError()); got != tc.want {
				t.Fatalf("terminal code=%s, want %s", got, tc.want)
			}
			s.resultMu.Lock()
			defer s.resultMu.Unlock()
			if s.pendingResultBytes != 0 || len(s.resultSlots) != 0 {
				t.Fatal("terminal retained reservations")
			}
		})
	}
}

func TestDirectSinkPayloadSizes(t *testing.T) {
	cases := []struct {
		name string
		send func(*sink)
		want int
	}{
		{"partial", func(k *sink) { _ = k.Partial(speech.Segment{Text: "你", Language: "en"}) }, 5},
		{"speech", func(k *sink) { k.Speech(true, 1) }, 0},
		{"corrected", func(k *sink) {
			k.Corrected(speech.TranscriptCorrectedPayload{Text: "你", Mode: speech.Mode("ab"), Warnings: []string{"好", "z"}})
		}, 9},
		{"complete", func(k *sink) {
			k.Complete(speech.Transcript{RawText: "你", NormalizedText: "a", RewrittenText: "b", SelectedText: "c", Mode: speech.Mode("d"), Purpose: speech.Purpose("e"), Segments: []speech.Segment{{Text: "好", Language: "en"}}, Warnings: []string{"w"}})
		}, 14},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Session{id: "test", results: make(chan *resultSlot, 2), fatal: make(chan error, 1), resultSlots: make(map[*resultSlot]struct{}), maxPendingResultBytes: 32}
			tc.send(&sink{s: s})
			if s.pendingResultBytes != tc.want || len(s.resultSlots) != 1 {
				t.Fatalf("bytes=%d slots=%d, want %d and 1", s.pendingResultBytes, len(s.resultSlots), tc.want)
			}
			s.closeResults()
			if s.pendingResultBytes != 0 || len(s.resultSlots) != 0 {
				t.Fatal("close did not refund")
			}
		})
	}
	size, ok := correctedSize(speech.TranscriptCorrectedPayload{Text: strings.Repeat("x", 4<<20), Warnings: make([]string, 256)})
	if !ok || size != 4<<20 {
		t.Fatalf("corrected boundary size=%d valid=%v", size, ok)
	}
}
