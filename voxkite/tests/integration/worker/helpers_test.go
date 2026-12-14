package worker

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

// mockASRModelID is the identifier of the mock recognition model of the
// worker. The worker runs with the mock providers, so the model of a session
// must name the mock model.
const mockASRModelID = "mock-asr"

// The audio of the tests.
const (
	// feedSamples is the number of samples of one frame of audio. It is one
	// second of audio at the rate of the worker, so every frame of a
	// session is admitted and reported: the number of the admitted samples
	// of the last audio.accepted event is then the number of the samples
	// that were fed.
	feedSamples = 16000
	// feedFrames is the number of frames of audio that a session of the
	// tests receives.
	feedFrames = 3
)

// newSupervisor returns a supervisor that starts the real worker binary.
//
// The heartbeat is far away, so the frames of a test are deterministic: only
// the test of the heartbeat moves it. The spawner may be nil, in which case
// the supervisor starts the worker with the process of the operating system.
func newSupervisor(t *testing.T, spawner wk.Spawner, mutate func(*wk.Options)) (*wk.Supervisor, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	opts := wk.Options{
		Spec: wk.Spec{
			Binary: workerBinary,
			Args:   []string{"--mock"},
		},
		Spawner: spawner,
		// The heartbeat is far away: a test that wants it sets its own
		// interval.
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  time.Hour,
		StartupTimeout:    10 * time.Second,
		BackoffBase:       200 * time.Millisecond,
		JitterFraction:    0,
		// The shutdown timeout is short: a worker that leaves at once is
		// not delayed by it, and a worker that cannot be reached any more
		// (after a handover) does not hold the test.
		ShutdownTimeout: 2 * time.Second,
		// The log of the supervisor is kept, so a test can check that it
		// holds no transcript and no path of the host.
		Logger: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	}
	if mutate != nil {
		mutate(&opts)
	}
	s, err := wk.New(opts)
	if err != nil {
		t.Fatalf("wk.New error = %v; want nil", err)
	}
	return s, logs
}

// startSupervisor starts a supervisor and stops it at the end of the test.
func startSupervisor(t *testing.T, s *wk.Supervisor) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("the supervisor did not start: %v", err)
	}
	t.Cleanup(func() { stopSupervisor(t, s) })
}

// stopSupervisor stops a supervisor.
//
// The supervisor waits for the shutdown timeout of the worker, so the call
// gets a deadline of its own.
func stopSupervisor(t *testing.T, s *wk.Supervisor) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Errorf("the supervisor did not stop: %v", err)
	}
}

// waitFor waits until cond holds.
//
// It fails the test when the condition does not hold within the deadline.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// newBorrowedRuntime returns a runtime that talks over the connection of the
// supervisor.
//
// The connection is handed over: the supervisor stops reading the frames of
// the worker, so the runtime is the only reader of the connection.
func newBorrowedRuntime(t *testing.T, s *wk.Supervisor) (*wk.Runtime, uint64) {
	t.Helper()
	conn, generation, err := s.Conn()
	if err != nil {
		t.Fatalf("the connection was not handed over: %v", err)
	}
	if conn == nil {
		t.Fatal("the supervisor handed over no connection")
	}
	rt, err := wk.NewRuntime(wk.RuntimeOptions{Conn: conn, Generation: generation})
	if err != nil {
		t.Fatalf("wk.NewRuntime error = %v; want nil", err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("the runtime did not close: %v", err)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("the runtime did not start: %v", err)
	}
	return rt, generation
}

// loudPCM returns PCM16 samples that the mock detector reads as speech.
//
// The amplitude is high enough to pass the energy threshold of the mock
// detector, so the session produces a segment and the mock recognition model
// returns a synthetic transcript.
func loudPCM(samples int) []byte {
	pcm := make([]byte, samples*2)
	for i := 0; i < samples; i++ {
		binary.LittleEndian.PutUint16(pcm[i*2:], 0x4000)
	}
	return pcm
}

// sessionConfig returns the configuration of a session of the tests.
func sessionConfig() speech.SessionConfig {
	return speech.SessionConfig{
		Model:    mockASRModelID,
		Language: "auto",
		Mode:     speech.ModeRaw,
		Purpose:  speech.PurposeGeneral,
	}
}

// eventCollector collects the events of a session.
//
// The events are collected while the session runs, so a test can wait for a
// state of the session without losing the events that come after it.
type eventCollector struct {
	// mu guards the events.
	mu sync.Mutex
	// events holds the events that arrived so far.
	events []speech.Event
	// done is closed when the channel of the events ended.
	done chan struct{}
}

// newEventCollector returns a collector of the events of a session.
func newEventCollector(sess speech.Session) *eventCollector {
	c := &eventCollector{done: make(chan struct{})}
	go func() {
		defer close(c.done)
		for ev := range sess.Events() {
			c.mu.Lock()
			c.events = append(c.events, ev)
			c.mu.Unlock()
		}
	}()
	return c
}

// all returns the events that arrived so far.
func (c *eventCollector) all() []speech.Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]speech.Event, len(c.events))
	copy(out, c.events)
	return out
}

// wait waits until the channel of the events ended.
func (c *eventCollector) wait(t *testing.T) []speech.Event {
	t.Helper()
	select {
	case <-c.done:
		return c.all()
	case <-time.After(30 * time.Second):
		t.Fatal("the events of the session did not end")
		return nil
	}
}

// countEvents counts the events of the given type.
//
// The helper counts all of them: a test that only looks at the first match
// misses a duplicated event (ADR 0001-U).
func countEvents(events []speech.Event, typ speech.EventType) int {
	count := 0
	for _, ev := range events {
		if ev.Type == typ {
			count++
		}
	}
	return count
}

// eventsOfType returns the events of the given type.
func eventsOfType(events []speech.Event, typ speech.EventType) []speech.Event {
	var out []speech.Event
	for _, ev := range events {
		if ev.Type == typ {
			out = append(out, ev)
		}
	}
	return out
}

// acceptedSamples returns the number of samples the last audio.accepted event
// of the session reports.
//
// It returns zero when the session reported no admitted audio.
func acceptedSamples(events []speech.Event) int64 {
	accepted := eventsOfType(events, speech.EventAudioAccepted)
	if len(accepted) == 0 {
		return 0
	}
	payload, ok := accepted[len(accepted)-1].Payload.(speech.AudioAcceptedPayload)
	if !ok {
		return 0
	}
	return payload.AcceptedSamples
}

// startupDiagnostics reports only lifecycle flags and frame counts, never frame contents.
// Frame counts show what the relays observed, not proof of delivery to the peer.
func startupDiagnostics(spawner *workerSpawner, handshakeComplete, handoverComplete, runtimeStarted bool) string {
	p := spawner.last()
	hello, ack := 0, 0
	if p != nil {
		hello = len(p.sentOfType(protocol.CmdHello))
		ack = len(p.receivedOfType(protocol.CmdHelloAck))
	}
	return fmt.Sprintf("process_started=%t hello=%d hello_ack=%d handshake_complete=%t handover_complete=%t runtime_started=%t", p != nil, hello, ack, handshakeComplete, handoverComplete, runtimeStarted)
}
