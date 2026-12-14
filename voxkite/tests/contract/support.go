package contract

import (
	"bytes"
	"math"
	"regexp"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// closeRuntime closes a runtime.
//
// A runtime may report RESOURCE_EXHAUSTED while the resources of a session
// are not back yet (ADR 0001-O): the runtime is closed all the same, the
// resources are just late. The suite retries until they are back instead of
// reading the error as "the runtime is still open".
func closeRuntime(rt speech.Runtime, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := rt.Close()
		if err == nil {
			return nil
		}
		if speech.CodeOf(err) != speech.CodeResourceExhausted {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(closeRetryDelay)
	}
}

// closeSession closes a session.
//
// It treats RESOURCE_EXHAUSTED the way ADR 0001-O prescribes: the resources
// of the session are not back yet, the session itself is closed. The suite
// retries the close and never reads the error as "the session is still open".
func closeSession(sess speech.Session, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := sess.Close()
		if err == nil {
			return nil
		}
		if speech.CodeOf(err) != speech.CodeResourceExhausted {
			return err
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(closeRetryDelay)
	}
}

// recorder reads the events of a session in the background.
type recorder struct {
	// mu guards the fields below.
	mu sync.Mutex
	// events holds the events that were read.
	events []speech.Event
	// closed reports whether the channel of the events was closed.
	closed bool
	// done is closed when the channel of the events was closed.
	done chan struct{}
}

// newRecorder starts the reader of an event channel.
func newRecorder(ch <-chan speech.Event) *recorder {
	r := &recorder{done: make(chan struct{})}
	go func() {
		defer close(r.done)
		for ev := range ch {
			r.mu.Lock()
			r.events = append(r.events, ev)
			r.mu.Unlock()
		}
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
	}()
	return r
}

// wait waits until the channel of the events is closed and returns the events
// that were read.
func (r *recorder) wait(t *testing.T, timeout time.Duration) []speech.Event {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(timeout):
		t.Fatalf("contract: the channel of the events was not closed within %s", timeout)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]speech.Event, len(r.events))
	copy(out, r.events)
	return out
}

// checkEventOrder checks the order of the events of a session.
//
// It checks that the sequence numbers are consecutive and start at one, that
// every event belongs to the same session, that the terminal event was
// emitted exactly once and that it is the last event. It returns the terminal
// event.
func checkEventOrder(t *testing.T, events []speech.Event) speech.Event {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("contract: the session emitted no event")
	}
	if events[0].Type != speech.EventSessionCreated {
		t.Errorf("contract: the first event is %q, want session.created", events[0].Type)
	}
	sessionID := events[0].SessionID
	if sessionID == "" {
		t.Error("contract: the events of the session carry no session id")
	}
	terminals := 0
	for i, ev := range events {
		if ev.Seq != uint64(i+1) {
			t.Errorf("contract: the event %d carries the sequence number %d, want %d", i, ev.Seq, i+1)
		}
		if ev.SessionID != sessionID {
			t.Errorf("contract: the event %d belongs to the session %q, want %q", i, ev.SessionID, sessionID)
		}
		if isTerminal(ev.Type) {
			terminals++
		}
	}
	if terminals != 1 {
		t.Errorf("contract: the session emitted %d terminal events, want exactly one", terminals)
	}
	last := events[len(events)-1]
	if !isTerminal(last.Type) {
		t.Errorf("contract: the last event is %q, want a terminal event", last.Type)
	}
	return last
}

// isTerminal reports whether the type of an event ends a session.
func isTerminal(eventType speech.EventType) bool {
	switch eventType {
	case speech.EventSessionCompleted, speech.EventSessionCanceled, speech.EventError:
		return true
	default:
		return false
	}
}

// finalsOf returns the final segments of a list of events.
func finalsOf(events []speech.Event) []speech.Segment {
	var out []speech.Segment
	for _, ev := range events {
		if ev.Type != speech.EventTranscriptFinal {
			continue
		}
		seg, ok := ev.Payload.(speech.Segment)
		if !ok {
			continue
		}
		out = append(out, seg)
	}
	return out
}

// acceptedSamples returns the cumulative number of admitted samples of a list
// of events.
func acceptedSamples(events []speech.Event) []int64 {
	var out []int64
	for _, ev := range events {
		if ev.Type != speech.EventAudioAccepted {
			continue
		}
		payload, ok := ev.Payload.(speech.AudioAcceptedPayload)
		if !ok {
			continue
		}
		out = append(out, payload.AcceptedSamples)
	}
	return out
}

// sameTranscript reports whether two transcripts describe the same result.
func sameTranscript(a, b speech.Transcript) bool {
	if a.RawText != b.RawText || a.SelectedText != b.SelectedText ||
		a.NormalizedText != b.NormalizedText || a.RewrittenText != b.RewrittenText ||
		a.Mode != b.Mode || a.Purpose != b.Purpose {
		return false
	}
	if len(a.Segments) != len(b.Segments) {
		return false
	}
	for i := range a.Segments {
		if a.Segments[i] != b.Segments[i] {
			return false
		}
	}
	return true
}

// tone returns n samples of a 440 Hz sine wave at the given rate.
func tone(rate, n int) []float32 {
	out := make([]float32, n)
	for i := 0; i < n; i++ {
		out[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/float64(rate)))
	}
	return out
}

// speechSamples returns three seconds of audio at the given rate: a second of
// silence, a second of tone and a second of silence.
func speechSamples(rate int) []float32 {
	out := make([]float32, 0, 3*rate)
	out = append(out, make([]float32, rate)...)
	out = append(out, tone(rate, rate)...)
	out = append(out, make([]float32, rate)...)
	return out
}

// pcm16 converts samples into the bytes of a PCM16 frame.
func pcm16(t *testing.T, samples []float32) []byte {
	t.Helper()
	out, err := audio.Float32ToPCM16(samples, nil)
	if err != nil {
		t.Fatalf("contract: Float32ToPCM16: %v", err)
	}
	return out
}

// speechWAV builds a WAV stream of three seconds at the given rate: a second
// of silence, a second of tone and a second of silence.
func speechWAV(t *testing.T, rate int) []byte {
	t.Helper()
	var buf bytes.Buffer
	writer, err := audio.NewWAVWriter(&buf, rate, 1)
	if err != nil {
		t.Fatalf("contract: NewWAVWriter: %v", err)
	}
	if err := writer.WriteFloat32(speechSamples(rate)); err != nil {
		t.Fatalf("contract: WriteFloat32: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("contract: the Close of the WAV writer: %v", err)
	}
	return buf.Bytes()
}

// goroutineHeader matches the header of a goroutine in a stack dump.
var goroutineHeader = regexp.MustCompile(`(?m)^goroutine \d+ `)

// goroutineCount returns the number of running goroutines.
func goroutineCount() int {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return len(goroutineHeader.FindAll(buf[:n], -1))
		}
		buf = make([]byte, 2*len(buf))
	}
}

// goroutineDump returns the stacks of the running goroutines.
func goroutineDump() string {
	buf := make([]byte, 1<<20)
	for {
		n := runtime.Stack(buf, true)
		if n < len(buf) {
			return string(buf[:n])
		}
		buf = make([]byte, 2*len(buf))
	}
}
