package worker

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

// TestTheHandoverGivesTheConnectionToTheRuntime checks the handover of the
// connection on the real pipes of a real worker.
//
// The test asserts the three conditions of ADR 0001-Z:
//
//   - the worker receives exactly one hello: the runtime uses the connection
//     of the supervisor as it is and sends no second handshake;
//   - there is exactly one reader: the supervisor forwards no event of the
//     session, every event of the session reaches the runtime;
//   - the runtime reports the loss of the worker and writes no more to the
//     connection of the dead worker.
func TestTheHandoverGivesTheConnectionToTheRuntime(t *testing.T) {
	skipWithoutHandoverWorker(t)

	spawner := &workerSpawner{}
	var mu sync.Mutex
	var forwarded []protocol.Envelope
	s, _ := newSupervisor(t, spawner, func(opts *wk.Options) {
		opts.OnEvent = func(env protocol.Envelope) {
			mu.Lock()
			defer mu.Unlock()
			forwarded = append(forwarded, env)
		}
	})
	startSupervisor(t, s)

	worker := spawner.last()
	if worker == nil {
		t.Fatal("the supervisor did not start a worker")
	}

	// The handover wakes the reader of the supervisor with a ping.
	rt, generation := newBorrowedRuntime(t, s)
	if generation != 1 {
		t.Fatalf("the runtime uses the generation %d; want 1", generation)
	}

	// The worker received exactly one hello: the runtime did not repeat the
	// handshake.
	if got := len(worker.sentOfType(protocol.CmdHello)); got != 1 {
		t.Errorf("the worker received %d hello commands; want 1", got)
	}
	// The heartbeat of the supervisor is far away, so the only ping is the
	// one of the handover: the supervisor stopped serving the worker.
	if got := len(worker.sentOfType(protocol.CmdPing)); got != 1 {
		t.Errorf("the supervisor sent %d ping commands; want 1 (the ping of the handover)", got)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// The session of the runtime runs over the connection of the supervisor.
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
	want := int64(feedFrames * feedSamples)
	waitFor(t, "the admission of the audio", func() bool {
		return acceptedSamples(collector.all()) == want
	})
	if _, err := sess.Finish(ctx); err != nil {
		t.Fatalf("the session did not finish: %v", err)
	}
	events := collector.wait(t)
	if err := sess.Close(); err != nil {
		t.Errorf("the session did not close: %v", err)
	}

	if got := countEvents(events, speech.EventSessionCreated); got != 1 {
		t.Errorf("the session sent %d created events; want 1", got)
	}
	if got := countEvents(events, speech.EventSessionCompleted); got != 1 {
		t.Errorf("the session sent %d completed events; want 1", got)
	}
	if got := acceptedSamples(events); got != want {
		t.Errorf("the session admitted %d samples; want %d", got, want)
	}

	// The supervisor forwarded no event of the session: the runtime was the
	// only reader of the connection.
	mu.Lock()
	count := len(forwarded)
	mu.Unlock()
	if count != 0 {
		t.Errorf("the supervisor forwarded %d events; want 0: the supervisor stole a frame of the runtime", count)
	}

	// The worker dies: the runtime reports the loss and writes no more to the
	// connection of the dead worker.
	if err := killProcess(worker.PID()); err != nil {
		t.Fatalf("the worker was not killed: %v", err)
	}
	waitFor(t, "the restart of the worker", func() bool {
		return spawner.count() == 2 && s.Generation() == 2
	})

	before := worker.countSentFrames()
	if _, err := rt.Capabilities(ctx); err == nil {
		t.Fatal("the runtime answered the capabilities although the worker was lost")
	} else if got := speech.CodeOf(err); got != speech.CodeWorkerLost {
		t.Errorf("the runtime failed with %q; want %q", got, speech.CodeWorkerLost)
	}
	after := worker.countSentFrames()
	if after != before {
		t.Errorf("the runtime sent %d frames to the dead worker; want 0", after-before)
	}
}

func TestTheHandoverRecoversFromTimeout(t *testing.T) {
	skipWithoutHandoverWorker(t)

	spawner := &workerSpawner{}
	spawner.dropPing.Store(true)
	s, _ := newSupervisor(t, spawner, func(opts *wk.Options) {
		opts.StartupTimeout = 2 * time.Second
	})
	startSupervisor(t, s)
	first := spawner.last()

	assertFailedHandover(t, s, speech.CodeDeadlineExceeded)
	if got := len(first.sentOfType(protocol.CmdPing)); got != 1 {
		t.Errorf("generation 1 saw %d wake pings; want 1", got)
	}
	if got := len(first.receivedOfType(protocol.CmdPong)); got != 0 {
		t.Errorf("generation 1 sent %d pongs; want 0", got)
	}

	spawner.dropPing.Store(false)
	assertRecoveredHandover(t, s, spawner, first)
}

func TestTheHandoverRecoversFromBrokenInputPipe(t *testing.T) {
	skipWithoutHandoverWorker(t)

	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := readEnd.Close(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := writeEnd.Close(); err != nil {
			t.Error(err)
		}
	})
	spawner := &failHandoverWriteSpawner{brokenPipe: writeEnd}
	s, _ := newSupervisor(t, spawner, func(opts *wk.Options) {
		opts.StartupTimeout = 2 * time.Second
	})
	startSupervisor(t, s)
	first := spawner.last()

	// Redirect writes after the handshake to a broken OS pipe. The real
	// worker's stdin stays open, so it cannot exit on its own from stdin EOF.
	spawner.fail.Store(true)
	assertFailedHandover(t, s, speech.CodeUnavailable)
	if got := len(first.sentOfType(protocol.CmdPing)); got != 0 {
		t.Errorf("generation 1 saw %d wake pings; want 0", got)
	}
	assertRecoveredHandover(t, s, &spawner.workerSpawner, first)
}

func TestTheHandoverReportsStderrWrittenAfterTransfer(t *testing.T) {
	skipWithoutHandoverWorker(t)

	// The production spawner collects stderr independently of the IPC reader.
	s, logs := newSupervisor(t, nil, nil)
	startSupervisor(t, s)
	rt, _ := newBorrowedRuntime(t, s)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cfg := sessionConfig()
	cfg.Model = "voxkite-g14-4-missing-model"
	if _, err := rt.NewSession(ctx, cfg); speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("NewSession = %v; want MODEL_NOT_FOUND", err)
	}

	stopSupervisor(t, s)
	const omission = "worker: log lines omitted"
	waitFor(t, "retirement diagnostic", func() bool { return strings.Contains(logs.String(), omission) })
	out := logs.String()
	if got := strings.Count(out, omission); got != 1 {
		t.Fatalf("supervisor logged %d omission summaries; want 1", got)
	}
	_, summary, _ := strings.Cut(out, omission+"\" ")
	var unknown int
	if _, err := fmt.Sscanf(summary, "unknown_lines=%d", &unknown); err != nil || unknown < 2 {
		t.Errorf("supervisor omitted %d unknown lines (%v); want startup and post-handover logs", unknown, err)
	}
	for _, private := range []string{
		"worker: the log of the worker",
		"the session could not be created",
		"code=MODEL_NOT_FOUND",
		cfg.Model,
	} {
		if strings.Contains(out, private) {
			t.Errorf("supervisor log contains worker-supplied text %q", private)
		}
	}
	assertNoPrivateText(t, "the supervisor log", out, "")
}

func skipWithoutHandoverWorker(t *testing.T) {
	t.Helper()
	skipWithoutWorker(t)
	if _, err := listChildren(os.Getpid()); err != nil {
		t.Skipf("real worker process tests require a Unix process table: %v", err)
	}
}

func assertFailedHandover(t *testing.T, s *wk.Supervisor, code speech.Code) {
	t.Helper()
	conn, generation, err := s.Conn()
	if conn != nil || generation != 0 || speech.CodeOf(err) != code {
		t.Fatalf("Conn = %p, %d, %v; want nil, 0, %s", conn, generation, err, code)
	}
}

func assertRecoveredHandover(t *testing.T, s *wk.Supervisor, spawner *workerSpawner, first *workerProcess) {
	t.Helper()
	if got := len(first.sentOfType(protocol.CmdHello)); got != 1 {
		t.Errorf("generation 1 saw %d hello commands; want 1", got)
	}
	waitFor(t, "generation 2 to become ready after the failed handover", func() bool {
		return s.Generation() == 2 && s.State() == wk.StateReady
	})
	if got := spawner.count(); got != 2 {
		t.Errorf("the supervisor spawned %d workers; want 2", got)
	}
	second := spawner.last()
	if second.PID() == first.PID() {
		t.Error("the supervisor did not start a new worker process")
	}
	children, err := listChildren(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	live := 0
	for _, child := range children {
		if child.pid == first.PID() {
			t.Errorf("the failed generation still has a child process (%s)", child.stat)
		}
		if child.pid == second.PID() && !child.zombie() {
			live++
		}
	}
	if live != 1 {
		t.Errorf("found %d live processes for generation 2; want 1", live)
	}

	// Supervisor work resumes before the retry gives the reader to Runtime.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := capabilitiesCommand(t, s)
	if reply, err := s.Call(ctx, cmd); err != nil || reply.RequestID != cmd.RequestID || reply.Generation != 2 {
		t.Fatalf("generation 2 supervisor reply = %+v, %v", reply, err)
	}
	rt, generation := newBorrowedRuntime(t, s)
	if generation != 2 {
		t.Fatalf("the runtime borrowed generation %d; want 2", generation)
	}
	if _, err := rt.Capabilities(ctx); err != nil {
		t.Fatalf("the retry received an unusable connection: %v", err)
	}

	for typ, want := range map[string]int{
		protocol.CmdHello:               1,
		protocol.CmdPing:                1,
		protocol.CmdRuntimeCapabilities: 2,
	} {
		if got := len(second.sentOfType(typ)); got != want {
			t.Errorf("generation 2 received %d %s commands; want %d", got, typ, want)
		}
	}
}

type failHandoverWriteSpawner struct {
	workerSpawner
	fail       atomic.Bool
	brokenPipe *os.File
}

func (s *failHandoverWriteSpawner) Spawn(ctx context.Context, spec wk.Spec) (wk.Process, error) {
	proc, err := s.workerSpawner.Spawn(ctx, spec)
	if err != nil || s.count() != 1 {
		return proc, err
	}
	return failedHandoverProcess{
		Process: proc,
		stdin: &failedHandoverInput{
			WriteCloser: proc.Stdin(),
			fail:        &s.fail,
			brokenPipe:  s.brokenPipe,
		},
	}, nil
}

type failedHandoverProcess struct {
	wk.Process
	stdin io.WriteCloser
}

func (p failedHandoverProcess) Stdin() io.WriteCloser { return p.stdin }

type failedHandoverInput struct {
	io.WriteCloser
	fail       *atomic.Bool
	brokenPipe *os.File
}

func (w *failedHandoverInput) Write(p []byte) (int, error) {
	if w.fail.Load() {
		return w.brokenPipe.Write(p)
	}
	return w.WriteCloser.Write(p)
}
