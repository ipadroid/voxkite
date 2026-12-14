package worker

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

// TestTheRealWorkerServesASessionOverItsPipes checks the whole chain of the
// worker over real pipes.
//
// The supervisor starts the real binary of the worker, the handshake runs over
// the standard input and the standard output of the process, and the runtime
// opens a session, feeds audio and waits for the end of the session.
//
// The test asserts that the audio of the session was admitted completely: the
// number of admitted samples is the number of the samples that were fed, so
// no audio was lost on the way to the worker.
func TestTheRealWorkerServesASessionOverItsPipes(t *testing.T) {
	skipWithoutWorker(t)

	spawner := &workerSpawner{}
	s, _ := newSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	if got := s.State(); got != wk.StateReady {
		t.Fatalf("State() = %v; want %v", got, wk.StateReady)
	}
	if got := s.Generation(); got != 1 {
		t.Fatalf("Generation() = %d; want 1", got)
	}

	rt, generation := newBorrowedRuntime(t, s)
	if generation != s.Generation() {
		t.Fatalf("the runtime uses the generation %d; want %d", generation, s.Generation())
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sess, err := rt.NewSession(ctx, sessionConfig())
	if err != nil {
		t.Fatalf("the session was not opened: %v", err)
	}
	collector := newEventCollector(sess)

	pcm := loudPCM(feedSamples)
	for i := 0; i < feedFrames; i++ {
		err := sess.Feed(ctx, speech.AudioFrame{
			Format:      speech.FormatPCM16Mono16k,
			Data:        pcm,
			StartSample: int64(i * feedSamples),
		})
		if err != nil {
			t.Fatalf("the frame %d was not admitted: %v", i, err)
		}
	}

	// The session reports the admitted audio. The test waits for the report
	// before it ends the session, so the audio is in the session when the
	// session is flushed.
	want := int64(feedFrames * feedSamples)
	waitFor(t, "the admission of the audio", func() bool {
		return acceptedSamples(collector.all()) == want
	})

	transcript, err := sess.Finish(ctx)
	if err != nil {
		t.Fatalf("the session did not finish: %v", err)
	}
	events := collector.wait(t)
	if err := sess.Close(); err != nil {
		t.Errorf("the session did not close: %v", err)
	}

	t.Logf("the worker sent %d events: %v", len(events), eventTypes(events))
	t.Logf("the transcript of the mock worker is %q", transcript.RawText)
	if p := spawner.last(); p != nil {
		t.Logf("the supervisor sent %d audio frames, the worker sent %d", p.countAudioFrames(), p.audioReceived)
		t.Logf("the log of the worker is %q", p.stderrLog())
	}

	if got := countEvents(events, speech.EventSessionCreated); got != 1 {
		t.Errorf("the session sent %d created events; want 1", got)
	}
	if got := countEvents(events, speech.EventSessionCompleted); got != 1 {
		t.Errorf("the session sent %d completed events; want 1", got)
	}
	if got := countEvents(events, speech.EventError); got != 0 {
		t.Errorf("the session sent %d error events; want 0", got)
	}
	if len(events) == 0 {
		t.Fatal("the session sent no event")
	}
	if last := events[len(events)-1].Type; last != speech.EventSessionCompleted {
		t.Errorf("the last event of the session is %q; want %q", last, speech.EventSessionCompleted)
	}

	// Every sample that was fed was admitted: the worker did not lose
	// audio on the way.
	if got := acceptedSamples(events); got != want {
		t.Errorf("the session admitted %d samples; want %d", got, want)
	}

	if transcript.RawText == "" {
		t.Error("the transcript of the session is empty; want the text of the mock worker")
	}
}

// eventTypes returns the types of the events, for the output of a test.
func eventTypes(events []speech.Event) []string {
	out := make([]string, 0, len(events))
	for _, ev := range events {
		out = append(out, string(ev.Type))
	}
	return out
}
