package worker

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheFinishDrainsQueuedAudio guards the loss of admitted audio reported
// in evidence/G16-1.md.
func TestTheFinishDrainsQueuedAudio(t *testing.T) {
	skipWithoutWorker(t)

	spawner := &workerSpawner{}
	s, _ := newSupervisor(t, spawner, nil)
	startSupervisor(t, s)
	rt, _ := newBorrowedRuntime(t, s)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	sess, err := rt.NewSession(ctx, sessionConfig())
	if err != nil {
		t.Fatalf("the session was not opened: %v", err)
	}
	collector := newEventCollector(sess)

	// Send finish immediately after the last Feed returns, while audio
	// may still be queued on the worker.
	const frames = 6
	pcm := loudPCM(feedSamples)
	for i := 0; i < frames; i++ {
		err := sess.Feed(ctx, speech.AudioFrame{
			Format:      speech.FormatPCM16Mono16k,
			Data:        pcm,
			StartSample: int64(i * feedSamples),
		})
		if err != nil {
			t.Fatalf("the frame %d was not admitted: %v", i, err)
		}
	}
	if _, err := sess.Finish(ctx); err != nil {
		t.Fatalf("the session did not finish: %v", err)
	}
	events := collector.wait(t)
	if err := sess.Close(); err != nil {
		t.Errorf("the session did not close: %v", err)
	}

	want := int64(frames * feedSamples)
	if admitted := acceptedSamples(events); admitted != want {
		t.Errorf("the session admitted %d samples, want %d", admitted, want)
	}
	if n := countEvents(events, speech.EventSessionCompleted); n != 1 {
		t.Errorf("the session delivered %d completed events, want 1", n)
	}
	if n := countEvents(events, speech.EventError) + countEvents(events, speech.EventSessionCanceled); n != 0 {
		t.Errorf("the session delivered %d error or canceled events, want 0", n)
	}
	if len(events) == 0 || events[len(events)-1].Type != speech.EventSessionCompleted {
		t.Error("the last event must be session.completed")
	}
}
