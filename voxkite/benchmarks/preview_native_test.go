//go:build native

package benchmarks

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

func TestEmbeddedNativeCustomPreview(t *testing.T) {
	fixture := newSessionFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cfg := speech.SessionConfig{Model: sherpa.SenseVoiceModelID, Mode: speech.ModeRaw, Format: fixture.frames[0].Format, Segmentation: speech.SegmentationNative, Preview: true}
	s, err := fixture.rt.NewSession(ctx, cfg)
	if err == nil {
		if closeErr := s.Close(); closeErr != nil {
			t.Fatal("cannot close unexpected native session")
		}
		t.Fatal("native segmentation accepted preview")
	}
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("native preview error code = %v", speech.CodeOf(err))
	}
	cfg.Segmentation = speech.SegmentationCustom
	run := func(preview bool) (speech.Transcript, []speech.Event) {
		t.Helper()
		cfg.Preview = preview
		session, err := fixture.rt.NewSession(ctx, cfg)
		if err != nil {
			t.Fatalf("new custom session: %s", fixture.safeError(err))
		}
		defer func() {
			if err := session.Close(); err != nil {
				t.Error("cannot close session")
			}
		}()
		done := make(chan []speech.Event, 1)
		go func() {
			var events []speech.Event
			for event := range session.Events() {
				events = append(events, event)
			}
			done <- events
		}()
		for _, frame := range fixture.frames {
			if err := session.Feed(ctx, frame); err != nil {
				t.Fatalf("feed: %s", fixture.safeError(err))
			}
			select {
			case <-time.After(100 * time.Millisecond):
			case <-ctx.Done():
				t.Fatal("feed deadline")
			}
		}
		transcript, err := session.Finish(ctx)
		if err != nil {
			t.Fatalf("finish: %s", fixture.safeError(err))
		}
		select {
		case events := <-done:
			return transcript, events
		case <-ctx.Done():
			t.Fatal("event drain deadline")
		}
		return speech.Transcript{}, nil
	}
	with, events := run(true)
	without, control := run(false)
	partials := map[int]speech.Segment{}
	finals := map[int]speech.Segment{}
	completed := 0
	for _, event := range events {
		switch event.Type {
		case speech.EventError, speech.EventSessionCanceled:
			t.Fatal("preview session emitted error or cancellation")
		case speech.EventTranscriptPartial:
			seg, ok := event.Payload.(speech.Segment)
			if !ok || seg.Text == "" || seg.Revision != 1 || seg.EndSample-seg.StartSample != 16000 || completed != 0 {
				t.Fatal("invalid or late partial")
			}
			if _, seen := finals[seg.SegmentID]; seen {
				t.Fatal("partial arrived after its final")
			}
			if _, seen := partials[seg.SegmentID]; seen {
				t.Fatal("segment emitted more than one partial")
			}
			partials[seg.SegmentID] = seg
		case speech.EventTranscriptFinal:
			seg, ok := event.Payload.(speech.Segment)
			if !ok || completed != 0 {
				t.Fatal("invalid or late final")
			}
			if _, seen := finals[seg.SegmentID]; seen {
				t.Fatal("segment emitted more than one final")
			}
			finals[seg.SegmentID] = seg
		case speech.EventSessionCompleted:
			completed++
		}
	}
	if completed != 1 || len(partials) == 0 {
		t.Fatal("expected one completion and at least one nonempty partial")
	}
	for id, seg := range partials {
		final, ok := finals[id]
		if !ok || final.StartSample != seg.StartSample || final.EndSample < seg.EndSample {
			t.Fatal("partial is not a prefix of its corresponding final")
		}
	}
	controlCompleted := 0
	for _, event := range control {
		switch event.Type {
		case speech.EventTranscriptPartial, speech.EventError, speech.EventSessionCanceled:
			t.Fatal("control emitted partial, error or cancellation")
		case speech.EventSessionCompleted:
			controlCompleted++
		}
	}
	if controlCompleted != 1 {
		t.Fatal("expected one completion in control session")
	}
	if with.RawText == "" || with.RawText != without.RawText || !reflect.DeepEqual(with.Segments, without.Segments) {
		t.Fatal("preview changed final raw text or segments")
	}
}
