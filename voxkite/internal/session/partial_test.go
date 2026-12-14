package session

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestPartialOrderingAndFinal(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "preview"}[enabled], func(t *testing.T) {
			s, e, _ := newTestSession(t, func(o *Options) { o.Config.Preview = enabled })
			_ = nextEvent(t, s)
			send := func(id, rev int) {
				t.Helper()
				if err := e.sink.Partial(speech.Segment{SegmentID: id, Revision: rev, Text: "preview"}); err != nil {
					t.Fatal(err)
				}
			}
			send(0, 1)
			send(1, 0)
			send(1, 1)
			send(1, 1)
			send(1, 2)
			send(1, 1)
			send(3, 1)
			send(2, 9)
			if err := e.sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "final"}); err != nil {
				t.Fatal(err)
			}
			send(3, 2)
			send(1, 3)
			if err := e.sink.Segment(speech.Segment{SegmentID: 3, Revision: 1, Text: "final3"}); err != nil {
				t.Fatal(err)
			}
			send(3, 3)
			e.sink.Complete(speech.Transcript{RawText: "final final3"})
			events := drainEvents(s)
			var got []speech.Segment
			var finals []speech.Segment
			var types []speech.EventType
			var last uint64 = 1
			for _, ev := range events {
				if ev.SessionID != s.ID() || ev.Seq <= last {
					t.Fatalf("invalid event identity/sequence: %+v", ev)
				}
				last = ev.Seq
				types = append(types, ev.Type)
				if ev.Type == speech.EventTranscriptPartial {
					got = append(got, ev.Payload.(speech.Segment))
				}
				if ev.Type == speech.EventTranscriptFinal {
					finals = append(finals, ev.Payload.(speech.Segment))
				}
			}
			want := []speech.Segment{{SegmentID: 1, Revision: 1, Text: "preview"}, {SegmentID: 1, Revision: 2, Text: "preview"}, {SegmentID: 3, Revision: 1, Text: "preview"}, {SegmentID: 3, Revision: 2, Text: "preview"}}
			if !enabled {
				want = nil
			}
			if len(got) != len(want) {
				t.Fatalf("partials = %+v, want %+v; events %v", got, want, types)
			}
			for i := range want {
				if got[i] != want[i] {
					t.Fatalf("partials = %+v, want %+v", got, want)
				}
			}
			wantTypes := []speech.EventType{speech.EventTranscriptFinal, speech.EventTranscriptFinal, speech.EventSessionCompleted}
			if enabled {
				wantTypes = []speech.EventType{
					speech.EventTranscriptPartial, speech.EventTranscriptPartial, speech.EventTranscriptPartial,
					speech.EventTranscriptFinal, speech.EventTranscriptPartial, speech.EventTranscriptFinal,
					speech.EventSessionCompleted,
				}
			}
			if !reflect.DeepEqual(types, wantTypes) {
				t.Fatalf("event types = %v, want %v", types, wantTypes)
			}
			wantFinals := []speech.Segment{{SegmentID: 1, Revision: 1, Text: "final"}, {SegmentID: 3, Revision: 1, Text: "final3"}}
			if !reflect.DeepEqual(finals, wantFinals) {
				t.Fatalf("finals = %+v, want %+v", finals, wantFinals)
			}
			transcript, err := s.Finish(context.Background())
			if err != nil || transcript.RawText != "final final3" {
				t.Fatalf("finish: %+v %v", transcript, err)
			}
		})
	}
}

func TestPartialAfterCancel(t *testing.T) {
	s, e, _ := newTestSession(t, func(o *Options) { o.Config.Preview = true })
	_ = nextEvent(t, s)
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	<-s.actorDone
	if err := e.sink.Partial(speech.Segment{SegmentID: 1, Revision: 1}); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("partial after release: %v", err)
	}
	events := drainEvents(s)
	if len(events) != 1 || events[0].Type != speech.EventSessionCanceled {
		t.Fatalf("events: %+v", events)
	}
}

func TestPartialEventCongestion(t *testing.T) {
	s, e, _ := newTestSession(t, func(o *Options) {
		o.Config.Preview = true
		o.EventBuffer = 1
		o.SlowConsumerTimeout = 40 * time.Millisecond
	})
	// The created event occupies the sole slot; an empty Feed is an actor barrier.
	if err := e.sink.Partial(speech.Segment{SegmentID: 1, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k}); err != nil {
		t.Fatalf("barrier: %v", err)
	}
	if ev := nextEvent(t, s); ev.Type != speech.EventSessionCreated {
		t.Fatalf("created: %+v", ev)
	}
	if err := e.sink.Segment(speech.Segment{SegmentID: 1, Revision: 1, Text: "final"}); err != nil {
		t.Fatal(err)
	}
	ev := nextEvent(t, s)
	if ev.Type != speech.EventTranscriptFinal || ev.Seq != 3 {
		t.Fatalf("final: %+v", ev)
	}
	e.sink.Complete(speech.Transcript{RawText: "final"})
	ev = nextEvent(t, s)
	if ev.Type != speech.EventSessionCompleted {
		t.Fatalf("terminal: %+v", ev)
	}
}

func TestPartialMailboxCongestion(t *testing.T) {
	s, e, _ := newTestSession(t, func(o *Options) { o.Config.Preview = true })
	_ = nextEvent(t, s)
	entered := make(chan struct{})
	unblock := make(chan struct{})
	var unblockOnce sync.Once
	release := func() { unblockOnce.Do(func() { close(unblock) }) }
	t.Cleanup(release)
	e.mu.Lock()
	e.onAudio = func(context.Context, Sink, AudioChunk) error { close(entered); <-unblock; return nil }
	e.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- s.Feed(context.Background(), pcmFrame(1)) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("actor did not begin processing audio")
	}
	for i := 0; i < cap(s.cmds); i++ {
		if err := e.sink.Partial(speech.Segment{SegmentID: 1, Revision: i + 1}); err != nil {
			t.Fatal(err)
		}
	}
	result := make(chan error, 1)
	go func() { result <- e.sink.Partial(speech.Segment{SegmentID: 1, Revision: 1000}) }()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("partial blocked on full mailbox")
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// Drain queued events before cleanup can deliver cancellation.
	go func() {
		for range s.Events() {
		}
	}()
}
