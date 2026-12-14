package benchmarks

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func goodAudit() *longSessionAudit {
	a := &longSessionAudit{seconds: 30, frames: 300, samples: 480000}
	for _, n := range []int64{1600, 160000, 320000, 465600} {
		a.event(speech.Event{Type: speech.EventAudioAccepted, Payload: speech.AudioAcceptedPayload{AcceptedSamples: n}})
	}
	for i := 0; i < 3; i++ {
		a.event(speech.Event{Type: speech.EventTranscriptFinal, Payload: speech.Segment{SegmentID: i + 1, StartSample: int64(i) * 160000, EndSample: int64(i)*160000 + 100000, Text: "speech"}})
	}
	a.event(speech.Event{Type: speech.EventSessionCompleted, Payload: speech.Transcript{Segments: append([]speech.Segment(nil), a.finals...)}})
	return a
}

func TestLongSessionAudit(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*longSessionAudit)
		bad    bool
	}{
		{"success", func(*longSessionAudit) {}, false},
		{"missing frame", func(a *longSessionAudit) { a.frames-- }, true},
		{"missing samples", func(a *longSessionAudit) { a.samples-- }, true},
		{"missing progress", func(a *longSessionAudit) { a.progress = nil }, true},
		{"backward progress", func(a *longSessionAudit) { a.progress[2] = 1 }, true},
		{"stale progress", func(a *longSessionAudit) { a.progress = a.progress[:3] }, true},
		{"invalid progress type", func(a *longSessionAudit) { a.event(speech.Event{Type: speech.EventAudioAccepted, Payload: 1}) }, true},
		{"missing block", func(a *longSessionAudit) { a.finals = a.finals[:2]; a.terminal.Segments = a.terminal.Segments[:2] }, true},
		{"duplicate id", func(a *longSessionAudit) { a.finals[1].SegmentID = 1 }, true},
		{"empty text", func(a *longSessionAudit) { a.finals[1].Text = " " }, true},
		{"overlap", func(a *longSessionAudit) { a.finals[1].StartSample = 1 }, true},
		{"invalid range", func(a *longSessionAudit) { a.finals[1].EndSample = 480001 }, true},
		{"invalid final type", func(a *longSessionAudit) { a.event(speech.Event{Type: speech.EventTranscriptFinal, Payload: 1}) }, true},
		{"terminal mismatch", func(a *longSessionAudit) { a.terminal.Segments = nil }, true},
		{"terminal type", func(a *longSessionAudit) { a.event(speech.Event{Type: speech.EventSessionCompleted, Payload: 1}) }, true},
		{"progress after completion", func(a *longSessionAudit) {
			a.event(speech.Event{Type: speech.EventAudioAccepted, Payload: speech.AudioAcceptedPayload{AcceptedSamples: 480000}})
		}, true},
		{"cross block", func(a *longSessionAudit) {
			a.finals = []speech.Segment{{SegmentID: 1, StartSample: 0, EndSample: 480000, Text: "speech"}}
			a.terminal.Segments = a.finals
		}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := goodAudit()
			tc.mutate(a)
			finish := speech.Transcript{Segments: append([]speech.Segment(nil), a.finals...)}
			err := a.validate(finish)
			if (err != nil) != tc.bad {
				t.Fatalf("validate error = %v", err)
			}
		})
	}
	a := goodAudit()
	if a.validate(speech.Transcript{}) == nil {
		t.Fatal("finish mismatch accepted")
	}
	a = goodAudit()
	a.seconds = 31
	a.frames = 310
	a.samples = 496000
	a.progress[len(a.progress)-1] = 481600
	if err := a.validate(speech.Transcript{Segments: a.finals}); err != nil {
		t.Fatalf("partial tail: %v", err)
	}
}

type auditSession struct {
	speech.Session
	events chan speech.Event
	count  int
}

func (s *auditSession) Events() <-chan speech.Event                       { return s.events }
func (s *auditSession) Feed(_ context.Context, f speech.AudioFrame) error { s.count++; return nil }
func (s *auditSession) Finish(context.Context) (speech.Transcript, error) {
	a := goodAudit()
	for _, n := range a.progress {
		s.events <- speech.Event{Type: speech.EventAudioAccepted, Payload: speech.AudioAcceptedPayload{AcceptedSamples: n}}
	}
	for _, seg := range a.finals {
		s.events <- speech.Event{Type: speech.EventTranscriptFinal, Payload: seg}
	}
	s.events <- speech.Event{Type: speech.EventSessionCompleted, Payload: a.terminal}
	close(s.events)
	return a.terminal, nil
}
func (s *auditSession) Close() error { return nil }

type auditRuntime struct {
	speech.Runtime
	s *auditSession
}

func (r auditRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return r.s, nil
}
func TestLongSessionAuditTimingWiring(t *testing.T) {
	f := speech.FormatPCM16Mono16k
	frames := make([]speech.AudioFrame, 299)
	for i := range frames {
		frames[i] = speech.AudioFrame{Format: f, Data: make([]byte, 3200), StartSample: int64(i * 1600)}
	}
	s := &auditSession{events: make(chan speech.Event, 10)}
	c := &pacedClock{t: time.Unix(1, 0)}
	a := &longSessionAudit{seconds: 30}
	_, err := measurePacedSessionFinishAudited(context.Background(), auditRuntime{s: s}, speech.SessionConfig{}, frames, c, a)
	if err == nil || s.count != 299 {
		t.Fatalf("missing feed not detected: feeds=%d err=%v", s.count, err)
	}
}
