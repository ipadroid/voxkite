package worker

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

// TestTwoConcurrentSessionsOnOneWorker checks the concurrency of one worker.
//
// Two sessions of the same runtime run at the same time over the same real
// pipe. The test asserts that neither of them loses audio: every session
// admits exactly the samples that were fed to it, and both sessions reach a
// terminal state.
//
// The worker of v1 has one heavy slot, so the segments of the two sessions
// share it. The test records the order of the terminal events, so the
// observed scheduling is written down in the evidence of the task.
func TestTwoConcurrentSessionsOnOneWorker(t *testing.T) {
	skipWithoutWorker(t)

	spawner := &workerSpawner{}
	s, _ := newSupervisor(t, spawner, nil)
	var handshakeComplete, handoverComplete, runtimeStarted bool
	defer func() {
		if t.Failed() {
			t.Log(startupDiagnostics(spawner, handshakeComplete, handoverComplete, runtimeStarted))
		}
	}()
	startSupervisor(t, s)
	handshakeComplete = true
	conn, generation, err := s.Conn()
	if err != nil {
		t.Fatalf("the connection was not handed over: %v", err)
	}
	if conn == nil {
		t.Fatal("the supervisor handed over no connection")
	}
	handoverComplete = true
	rt, err := wk.NewRuntime(wk.RuntimeOptions{Conn: conn, Generation: generation})
	if err != nil {
		t.Fatalf("wk.NewRuntime error = %v; want nil", err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("the runtime did not close: %v", err)
		}
	})
	startCtx, startCancel := context.WithTimeout(context.Background(), 30*time.Second)
	err = rt.Start(startCtx)
	startCancel()
	if err != nil {
		t.Fatalf("the runtime did not start: %v", err)
	}
	runtimeStarted = true

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()

	// sessionOutcome is the result of one concurrent session.
	type sessionOutcome struct {
		// index is the number of the session.
		index int
		// sessionID is the id of the session.
		sessionID string
		// transcript is the transcript of the session.
		transcript speech.Transcript
		// admitted is the number of samples the session admitted.
		admitted int64
		// events are the events of the session.
		events []speech.Event
		// err is the failure of the session.
		err error
	}

	results := make(chan sessionOutcome, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			outcome := sessionOutcome{index: index}

			sess, err := rt.NewSession(ctx, sessionConfig())
			if err != nil {
				outcome.err = fmt.Errorf("the session was not opened: %w", err)
				results <- outcome
				return
			}
			collector := newEventCollector(sess)

			pcm := loudPCM(feedSamples)
			for j := 0; j < feedFrames; j++ {
				err := sess.Feed(ctx, speech.AudioFrame{
					Format:      speech.FormatPCM16Mono16k,
					Data:        pcm,
					StartSample: int64(j * feedSamples),
				})
				if err != nil {
					outcome.err = fmt.Errorf("the frame %d was not admitted: %w", j, err)
					results <- outcome
					return
				}
			}

			// The session waits for the admission of its audio before it is
			// finished, so the audio is in the session when it is flushed.
			want := int64(feedFrames * feedSamples)
			deadline := time.Now().Add(30 * time.Second)
			for time.Now().Before(deadline) {
				if acceptedSamples(collector.all()) == want {
					break
				}
				time.Sleep(2 * time.Millisecond)
			}

			transcript, err := sess.Finish(ctx)
			outcome.transcript = transcript
			outcome.err = err
			outcome.events = collector.wait(t)
			outcome.admitted = acceptedSamples(outcome.events)
			if len(outcome.events) > 0 {
				outcome.sessionID = outcome.events[0].SessionID
			}
			if err := sess.Close(); err != nil && outcome.err == nil {
				outcome.err = fmt.Errorf("the session did not close: %w", err)
			}
			results <- outcome
		}(i)
	}
	wg.Wait()
	close(results)

	outcomes := make([]sessionOutcome, 0, 2)
	for outcome := range results {
		outcomes = append(outcomes, outcome)
	}
	if len(outcomes) != 2 {
		t.Fatalf("the worker served %d sessions; want 2", len(outcomes))
	}

	want := int64(feedFrames * feedSamples)
	ids := make(map[string]bool, 2)
	for _, outcome := range outcomes {
		if outcome.err != nil {
			t.Errorf("the session %d failed: %v", outcome.index, outcome.err)
			continue
		}
		if outcome.admitted != want {
			t.Errorf("the session %d admitted %d samples; want %d: audio was lost", outcome.index, outcome.admitted, want)
		}
		if got := countEvents(outcome.events, speech.EventSessionCompleted); got != 1 {
			t.Errorf("the session %d sent %d completed events; want 1", outcome.index, got)
		}
		if outcome.transcript.RawText == "" {
			t.Errorf("the session %d has an empty transcript", outcome.index)
		}
		if outcome.sessionID == "" {
			t.Errorf("the session %d has no session id", outcome.index)
		}
		if ids[outcome.sessionID] {
			t.Errorf("the sessions share the session id %q", outcome.sessionID)
		}
		ids[outcome.sessionID] = true
		// The events of a session carry the id of that session: the two
		// sessions never mix.
		for _, ev := range outcome.events {
			if ev.SessionID != outcome.sessionID {
				t.Errorf("the session %d received the event %q of the session %q", outcome.index, ev.Type, ev.SessionID)
			}
		}
		t.Logf("the session %d (%s) admitted %d samples and returned %q",
			outcome.index, outcome.sessionID, outcome.admitted, outcome.transcript.RawText)
	}
}

// TestTwoConcurrentClientsOnOneConnection checks that two clients of the same
// connection never take the reply of each other.
//
// The supervisor is the only reader of the connection of the worker, so the
// two clients are two callers of the supervisor. Every reply must reach the
// request that asked for it.
func TestTwoConcurrentClientsOnOneConnection(t *testing.T) {
	skipWithoutWorker(t)

	s, _ := newSupervisor(t, nil, nil)
	startSupervisor(t, s)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	const clients = 2
	type callOutcome struct {
		requestID string
		reply     protocol.Envelope
		err       error
	}
	results := make(chan callOutcome, clients)
	var wg sync.WaitGroup
	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			env := capabilitiesCommand(t, s)
			reply, err := s.Call(ctx, env)
			results <- callOutcome{requestID: env.RequestID, reply: reply, err: err}
		}()
	}
	wg.Wait()
	close(results)

	seen := make(map[string]bool, clients)
	for outcome := range results {
		if outcome.err != nil {
			t.Errorf("the request %q failed: %v", outcome.requestID, outcome.err)
			continue
		}
		if outcome.reply.RequestID != outcome.requestID {
			t.Errorf("the reply carries the request id %q; want %q", outcome.reply.RequestID, outcome.requestID)
		}
		if outcome.reply.Type != protocol.TypeResponse {
			t.Errorf("the reply of the request %q has the type %q; want %q",
				outcome.requestID, outcome.reply.Type, protocol.TypeResponse)
		}
		if seen[outcome.reply.RequestID] {
			t.Errorf("the request %q was answered twice", outcome.requestID)
		}
		seen[outcome.reply.RequestID] = true
	}
	if len(seen) != clients {
		t.Errorf("%d clients were answered; want %d", len(seen), clients)
	}
}

// TestASecondRuntimeCannotShareTheWorkerOfTheFirst checks the shape of the
// connection of a worker.
//
// A worker process serves one connection over its standard input and its
// standard output, and a connection has exactly one reader (ADR 0001-Z). Two
// runtimes therefore cannot talk to the same worker process: the transport of
// the worker has no side that dials.
//
// The test asserts the two facts that make the shape: the standard input and
// the standard output of a worker cannot be dialed, and the worker accepts
// its single connection only once.
func TestASecondRuntimeCannotShareTheWorkerOfTheFirst(t *testing.T) {
	skipWithoutWorker(t)

	// The transport of the worker cannot dial: there is no second
	// connection to the same worker process.
	transport := ipc.NewStdioTransport(ipc.StdioTransportOptions{})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := transport.Dial(ctx); err == nil {
		t.Fatal("the standard input and the standard output of the worker dialed a peer")
	} else if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Errorf("the dial failed with %q; want %q", got, speech.CodeUnsupported)
	}

	// The worker accepts its single connection only once: the second accept
	// waits for the end of the context.
	listener, err := transport.Listen(ctx)
	if err != nil {
		t.Fatalf("the listener of the standard input cannot be created: %v", err)
	}
	defer func() { _ = listener.Close() }()

	conn, err := listener.Accept(ctx)
	if err != nil {
		t.Fatalf("the connection was not accepted: %v", err)
	}
	if conn == nil {
		t.Fatal("the listener accepted no connection")
	}

	waitCtx, waitCancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer waitCancel()
	if _, err := listener.Accept(waitCtx); err == nil {
		t.Error("the worker accepted a second connection")
	} else if got := speech.CodeOf(err); got != speech.CodeUnavailable && got != speech.CodeDeadlineExceeded {
		t.Logf("the second accept failed with %q", got)
	}
}

// TestTheWorkerServesOneConnectionOnly checks that the worker of the tests
// really serves a single connection.
//
// The worker received exactly one hello and answered it: a second connection
// would have needed a second handshake.
func TestTheWorkerServesOneConnectionOnly(t *testing.T) {
	skipWithoutWorker(t)

	spawner := &workerSpawner{}
	s, _ := newSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	worker := spawner.last()
	if worker == nil {
		t.Fatal("the supervisor did not start a worker")
	}
	if got := len(worker.sentOfType(protocol.CmdHello)); got != 1 {
		t.Errorf("the worker received %d hello commands; want 1", got)
	}
	if got := len(worker.receivedOfType(protocol.CmdHelloAck)); got != 1 {
		t.Errorf("the worker answered %d handshakes; want 1", got)
	}
}
