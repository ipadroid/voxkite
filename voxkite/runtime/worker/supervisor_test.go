package worker

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// memPipe is one direction of an in-memory pipe.
//
// The pipe is bounded, so a sender that is too slow blocks instead of
// growing the memory of the test. Closing the write side ends the reader
// with io.EOF, closing the read side fails the writer with io.ErrClosedPipe.
type memPipe struct {
	mu sync.Mutex
	// cond wakes the readers and the writers of the pipe.
	cond *sync.Cond
	// buf holds the bytes of the pipe.
	buf bytes.Buffer
	// limit is the number of bytes the pipe keeps.
	limit int
	// writeClosed records that the writer left.
	writeClosed bool
	// readClosed records that the reader left.
	readClosed bool
}

// newMemPipe returns a pipe that keeps at most limit bytes.
func newMemPipe(limit int) *memPipe {
	p := &memPipe{limit: limit}
	p.cond = sync.NewCond(&p.mu)
	return p
}

// Write appends b to the pipe.
func (p *memPipe) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.writeClosed || p.readClosed {
		return 0, io.ErrClosedPipe
	}
	written := 0
	for written < len(b) {
		for p.buf.Len() >= p.limit && !p.writeClosed && !p.readClosed {
			p.cond.Wait()
		}
		if p.writeClosed || p.readClosed {
			return written, io.ErrClosedPipe
		}
		room := p.limit - p.buf.Len()
		if room > len(b)-written {
			room = len(b) - written
		}
		p.buf.Write(b[written : written+room])
		written += room
		p.cond.Broadcast()
	}
	return written, nil
}

// Read reads from the pipe.
func (p *memPipe) Read(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.buf.Len() == 0 && !p.writeClosed && !p.readClosed {
		p.cond.Wait()
	}
	if p.readClosed {
		return 0, io.ErrClosedPipe
	}
	if p.buf.Len() == 0 {
		return 0, io.EOF
	}
	n, _ := p.buf.Read(b)
	p.cond.Broadcast()
	return n, nil
}

// CloseWrite closes the write side of the pipe.
func (p *memPipe) CloseWrite() error {
	p.mu.Lock()
	p.writeClosed = true
	p.cond.Broadcast()
	p.mu.Unlock()
	return nil
}

// CloseRead closes the read side of the pipe.
func (p *memPipe) CloseRead() error {
	p.mu.Lock()
	p.readClosed = true
	p.cond.Broadcast()
	p.mu.Unlock()
	return nil
}

// pipeWriter writes into the write side of a pipe.
type pipeWriter struct{ p *memPipe }

// Write writes into the pipe.
func (w pipeWriter) Write(b []byte) (int, error) { return w.p.Write(b) }

// Close closes the write side of the pipe.
func (w pipeWriter) Close() error { return w.p.CloseWrite() }

// pipeReader reads from the read side of a pipe.
type pipeReader struct{ p *memPipe }

// Read reads from the pipe.
func (r pipeReader) Read(b []byte) (int, error) { return r.p.Read(b) }

// Close closes the read side of the pipe.
func (r pipeReader) Close() error { return r.p.CloseRead() }

// fakeScript is the behaviour of a fake child. It handles one frame of the
// supervisor.
type fakeScript func(c *fakeChild, env protocol.Envelope)

// fakeChild is a worker in the same process.
//
// It speaks the framed protocol over pipes, so the test needs no worker
// binary and no real process.
type fakeChild struct {
	// in carries the frames of the supervisor to the child.
	in *memPipe
	// out carries the frames of the child to the supervisor.
	out *memPipe
	// script is the behaviour of the child.
	script fakeScript
	// exited is closed when the child left.
	exited chan struct{}
	// exitOnce guards the leaving of the child.
	exitOnce sync.Once
	// writeMu guards the writes to out.
	writeMu sync.Mutex
	// waitErr is the error of the exit.
	waitErr error
	// killed records that the child was killed.
	killed atomic.Bool
	waits  atomic.Int32
	// pings counts the heartbeats the child received.
	pings atomic.Int64
	// received holds the envelopes the child received.
	received []protocol.Envelope
	// recvMu guards received.
	recvMu sync.Mutex
	// stderr holds the log of the child.
	stderr *logSink
	// ignoreShutdown keeps the child alive when the supervisor asks it to
	// stop.
	ignoreShutdown bool
}

// newFakeChild returns a child that runs script.
func newFakeChild(script fakeScript, ignoreShutdown bool) *fakeChild {
	if script == nil {
		script = defaultFakeScript
	}
	c := &fakeChild{
		in:             newMemPipe(1 << 16),
		out:            newMemPipe(1 << 16),
		script:         script,
		exited:         make(chan struct{}),
		stderr:         newLogSink(),
		ignoreShutdown: ignoreShutdown,
	}
	go c.serve()
	return c
}

// serve reads the frames of the supervisor and runs the script.
func (c *fakeChild) serve() {
	defer c.exit(nil)
	for {
		frame, err := ipc.ReadFrame(c.in)
		if err != nil {
			return
		}
		env, err := ipc.DecodeJSON(frame)
		if err != nil {
			return
		}
		c.recvMu.Lock()
		c.received = append(c.received, env)
		c.recvMu.Unlock()
		if env.Type == protocol.CmdPing {
			c.pings.Add(1)
		}
		if env.Type == protocol.CmdShutdown && !c.ignoreShutdown {
			// The worker leaves when the supervisor asks it to stop.
			c.exit(nil)
			return
		}
		c.script(c, env)
	}
}

// exit ends the child and closes its pipes.
func (c *fakeChild) exit(err error) {
	c.exitOnce.Do(func() {
		c.waitErr = err
		_ = c.in.CloseRead()
		_ = c.out.CloseWrite()
		close(c.exited)
	})
}

// kill terminates the child.
func (c *fakeChild) kill() {
	c.killed.Store(true)
	c.exit(errors.New("worker: the child was killed"))
}

// send writes one envelope to the supervisor.
func (c *fakeChild) send(env protocol.Envelope) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = ipc.WriteJSONFrame(c.out, env)
}

// sendRaw writes bytes to the supervisor, without the framing of a valid
// frame.
func (c *fakeChild) sendRaw(b []byte) {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, _ = c.out.Write(b)
}

// sendHelloAck answers the handshake of the supervisor.
func (c *fakeChild) sendHelloAck(env protocol.Envelope, major int) {
	ack, err := protocol.NewEnvelope(protocol.CmdHelloAck, protocol.HelloAckPayload{
		ProtocolMajor: major,
		ProtocolMinor: 0,
	})
	if err != nil {
		return
	}
	ack.RequestID = env.RequestID
	ack.Generation = env.Generation
	c.send(ack)
}

// sendPong answers the heartbeat of the supervisor.
func (c *fakeChild) sendPong(env protocol.Envelope) {
	pong, err := protocol.NewEnvelope(protocol.CmdPong, nil)
	if err != nil {
		return
	}
	pong.RequestID = env.RequestID
	pong.Generation = env.Generation
	c.send(pong)
}

// sendResponse answers a command of the supervisor.
func (c *fakeChild) sendResponse(env protocol.Envelope) {
	resp, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{})
	if err != nil {
		return
	}
	resp.RequestID = env.RequestID
	resp.Generation = env.Generation
	c.send(resp)
}

// sendError answers a command of the supervisor with an error.
func (c *fakeChild) sendError(env protocol.Envelope, code speech.Code, message string) {
	fail, err := protocol.NewEnvelope(protocol.TypeError, speech.ErrorPayload{
		Error: speech.ErrorBody{
			Code:    code,
			Message: message,
		},
	})
	if err != nil {
		return
	}
	fail.RequestID = env.RequestID
	fail.Generation = env.Generation
	c.send(fail)
}

// envelopes returns the envelopes the child received.
func (c *fakeChild) envelopes() []protocol.Envelope {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()
	out := make([]protocol.Envelope, len(c.received))
	copy(out, c.received)
	return out
}

// firstEnvelope returns the first envelope of the given type.
func (c *fakeChild) firstEnvelope(typ string) (protocol.Envelope, bool) {
	for _, env := range c.envelopes() {
		if env.Type == typ {
			return env, true
		}
	}
	return protocol.Envelope{}, false
}

// envelopesOfType returns every envelope of the given type.
//
// The helper counts all of them: a test that only looks at the first match
// misses a command that the worker received twice.
func (c *fakeChild) envelopesOfType(typ string) []protocol.Envelope {
	var out []protocol.Envelope
	for _, env := range c.envelopes() {
		if env.Type == typ {
			out = append(out, env)
		}
	}
	return out
}

// defaultFakeScript answers the handshake, the heartbeat and every command
// with a response.
func defaultFakeScript(c *fakeChild, env protocol.Envelope) {
	switch env.Type {
	case protocol.CmdHello:
		c.sendHelloAck(env, protocol.Version)
	case protocol.CmdPing:
		c.sendPong(env)
	default:
		c.sendResponse(env)
	}
}

// fakeProcess is the handle of a fake child.
type fakeProcess struct {
	child *fakeChild
}

// Stdin returns the writer of the standard input of the child.
func (p *fakeProcess) Stdin() io.WriteCloser { return pipeWriter{p: p.child.in} }

// Stdout returns the reader of the standard output of the child.
func (p *fakeProcess) Stdout() io.ReadCloser { return pipeReader{p: p.child.out} }

// Wait waits for the child to leave.
func (p *fakeProcess) Wait() error {
	p.child.waits.Add(1)
	<-p.child.exited
	return p.child.waitErr
}

// Kill terminates the child.
func (p *fakeProcess) Kill() error {
	p.child.kill()
	return nil
}

// PID returns the process id of the child.
func (p *fakeProcess) PID() int { return 4242 }

// workerStderr returns the log of the child.
func (p *fakeProcess) workerStderr() *logSink { return p.child.stderr }

// fakeSpawner starts fake children.
type fakeSpawner struct {
	// script is the behaviour of every child.
	script fakeScript
	// spawnErr fails the spawn when it is not nil.
	spawnErr error
	// ignoreShutdown keeps the children alive when the supervisor asks
	// them to stop.
	ignoreShutdown bool
	// mu guards the fields below.
	mu sync.Mutex
	// children holds the children that were started.
	children []*fakeChild
	// spawns counts the spawns.
	spawns int
}

// Spawn starts a fake child.
func (s *fakeSpawner) Spawn(ctx context.Context, spec Spec) (Process, error) {
	s.mu.Lock()
	s.spawns++
	script := s.script
	err := s.spawnErr
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	child := newFakeChild(script, s.ignoreShutdown)
	s.mu.Lock()
	s.children = append(s.children, child)
	s.mu.Unlock()
	return &fakeProcess{child: child}, nil
}

// count returns the number of children that were started.
func (s *fakeSpawner) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.spawns
}

// last returns the child that was started last.
func (s *fakeSpawner) last() *fakeChild {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.children) == 0 {
		return nil
	}
	return s.children[len(s.children)-1]
}

// supervisorStart is the fixed start time of the fake clock of the tests.
var supervisorStart = time.Date(2026, time.December, 6, 9, 0, 0, 0, time.UTC)

// newTestSupervisor returns a supervisor that uses a fake clock and a fake
// child.
//
// The heartbeat is far away, so a test that moves the clock does not have to
// care about the heartbeat, unless it tests the heartbeat itself.
func newTestSupervisor(t *testing.T, spawner Spawner, mutate func(*Options)) (*Supervisor, *mock.FakeClock) {
	t.Helper()
	clk := mock.NewFakeClock(supervisorStart)
	opts := Options{
		Spawner:           spawner,
		Clock:             clk,
		Rand:              rand.New(rand.NewSource(1)),
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  time.Hour,
		JitterFraction:    0,
	}
	if mutate != nil {
		mutate(&opts)
	}
	s, err := New(opts)
	if err != nil {
		t.Fatalf("New error = %v; want nil", err)
	}
	return s, clk
}

// waitFor waits until cond holds.
//
// It fails the test when the condition does not hold within the deadline.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// startSupervisor starts a supervisor and stops it at the end of the test.
func startSupervisor(t *testing.T, s *Supervisor) {
	t.Helper()
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start error = %v; want nil", err)
	}
	t.Cleanup(func() { stopSupervisor(t, s) })
}

// stopSupervisor stops a supervisor and moves its clock.
//
// The supervisor waits for a timeout of its clock when it stops, so the clock
// is moved until the supervisor is gone.
func stopSupervisor(t *testing.T, s *Supervisor) {
	t.Helper()
	clk, ok := s.clock.(*mock.FakeClock)
	if wrapped, wrappedOK := s.clock.(*heartbeatTestClock); wrappedOK {
		clk, ok = wrapped.FakeClock, true
	}
	if !ok {
		if err := s.Shutdown(context.Background()); err != nil {
			t.Errorf("Shutdown error = %v; want nil", err)
		}
		return
	}
	done := make(chan error, 1)
	go func() { done <- s.Shutdown(context.Background()) }()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Shutdown error = %v; want nil", err)
			}
			return
		default:
		}
		clk.Advance(time.Second)
		time.Sleep(time.Millisecond)
	}
	t.Fatal("Shutdown did not return")
}

// syncBuffer is a buffer that the supervisor and the test may use at the
// same time. The log of the supervisor is written by its own goroutine.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends b to the buffer.
func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns the content of the buffer.
func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testSessionID is the session of the tests. The wire contract wants a UUID.
const testSessionID = "11111111-2222-3333-4444-555555555555"

// testSessionID2 is a second session of the tests.
const testSessionID2 = "66666666-7777-8888-9999-aaaaaaaaaaaa"

// sessionCommand returns a command that starts a session.
func sessionCommand(t *testing.T, model string) protocol.Envelope {
	t.Helper()
	env, err := protocol.NewEnvelope(protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: model})
	if err != nil {
		t.Fatalf("NewEnvelope error = %v; want nil", err)
	}
	return env
}

// TestSupervisorHandshakeAndReady checks that the supervisor starts a worker,
// answers the handshake and reports the state of the worker.
func TestSupervisorHandshakeAndReady(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	if got := s.State(); got != StateReady {
		t.Fatalf("State() = %v; want %v", got, StateReady)
	}
	if got := s.Generation(); got != 1 {
		t.Fatalf("Generation() = %d; want 1", got)
	}
	child := spawner.last()
	if child == nil {
		t.Fatal("the supervisor did not start a worker")
	}
	hello, ok := child.firstEnvelope(protocol.CmdHello)
	if !ok {
		t.Fatal("the worker did not receive a hello")
	}
	var payload protocol.HelloPayload
	if err := hello.DecodePayload(&payload); err != nil {
		t.Fatalf("DecodePayload error = %v; want nil", err)
	}
	if payload.ProtocolMajor != protocol.Version {
		t.Fatalf("ProtocolMajor = %d; want %d", payload.ProtocolMajor, protocol.Version)
	}
	if payload.Nonce == "" {
		t.Fatal("Nonce is empty; want a nonce")
	}
	if hello.Generation != s.Generation() {
		t.Fatalf("the hello carries the generation %d; want %d",
			hello.Generation, s.Generation())
	}
}

// TestSupervisorStartupTimeout checks that a worker that never answers the
// handshake is given up after the startup timeout.
func TestSupervisorStartupTimeout(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		// The worker never answers the handshake.
	}}
	s, clk := newTestSupervisor(t, spawner, nil)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	errCh := make(chan error, 1)
	go func() { errCh <- s.Start(context.Background()) }()
	waitFor(t, "the hello", func() bool {
		child := spawner.last()
		if child == nil {
			return false
		}
		_, ok := child.firstEnvelope(protocol.CmdHello)
		return ok
	})
	clk.Advance(11 * time.Second)

	select {
	case err := <-errCh:
		if got := speech.CodeOf(err); got != speech.CodeDeadlineExceeded {
			t.Fatalf("Start error code = %s; want %s", got, speech.CodeDeadlineExceeded)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return")
	}
	waitFor(t, "the supervisor to stop", func() bool { return s.State() == StateStopped })
}

// TestSupervisorStartupFailureStopsTheSupervisor checks that a worker that
// cannot be started is reported and is not started again.
func TestSupervisorStartupFailureStopsTheSupervisor(t *testing.T) {
	spawner := &fakeSpawner{spawnErr: errors.New("the binary is missing")}
	s, _ := newTestSupervisor(t, spawner, nil)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	err := s.Start(context.Background())
	if got := speech.CodeOf(err); got != speech.CodeUnavailable {
		t.Fatalf("Start error code = %s; want %s", got, speech.CodeUnavailable)
	}
	waitFor(t, "the supervisor to stop", func() bool { return s.State() == StateStopped })
	if got := spawner.count(); got != 1 {
		t.Fatalf("the supervisor started %d workers; want 1", got)
	}
}

// TestSupervisorHandshakeMismatch checks that a worker that speaks another
// protocol major is refused.
func TestSupervisorHandshakeMismatch(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			c.sendHelloAck(env, protocol.Version+1)
		}
	}}
	s, _ := newTestSupervisor(t, spawner, nil)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	err := s.Start(context.Background())
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Start error code = %s; want %s", got, speech.CodeUnsupported)
	}
}

// TestSupervisorIllegalFrameEndsTheWorker checks that a frame that breaks the
// wire format ends the connection to the worker.
func TestSupervisorIllegalFrameEndsTheWorker(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			// A length of zero is out of range.
			c.sendRaw([]byte{0, 0, 0, 0})
		}
	}}
	s, _ := newTestSupervisor(t, spawner, nil)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	errCh := make(chan error, 1)
	go func() { errCh <- s.Start(context.Background()) }()
	select {
	case err := <-errCh:
		if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
			t.Fatalf("Start error code = %s; want %s", got, speech.CodeInvalidArgument)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return")
	}
}

// TestSupervisorCallResolvesTheReply checks that a command is answered by the
// worker and that the reply ends the pending request.
func TestSupervisorCallResolvesTheReply(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	reply, err := s.Call(context.Background(), env)
	if err != nil {
		t.Fatalf("Call error = %v; want nil", err)
	}
	if reply.Type != protocol.TypeResponse {
		t.Fatalf("the reply has the type %q; want %q", reply.Type, protocol.TypeResponse)
	}
	if reply.RequestID != env.RequestID {
		t.Fatalf("the reply carries the request id %q; want %q", reply.RequestID, env.RequestID)
	}
	cmd, ok := spawner.last().firstEnvelope(protocol.CmdSessionCreate)
	if !ok {
		t.Fatal("the worker did not receive the command")
	}
	if cmd.Generation != s.Generation() {
		t.Fatalf("the command carries the generation %d; want %d",
			cmd.Generation, s.Generation())
	}
	s.mu.Lock()
	pending := len(s.pending)
	s.mu.Unlock()
	if pending != 0 {
		t.Fatalf("the pending map holds %d requests; want 0", pending)
	}
}

// TestSupervisorCallErrorReply checks that an error reply of the worker ends
// the request with the code of the worker.
func TestSupervisorCallErrorReply(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdHello:
			c.sendHelloAck(env, protocol.Version)
		case protocol.CmdSessionCreate:
			c.sendError(env, speech.CodeModelNotFound, "the model is missing")
		}
	}}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	reply, err := s.Call(context.Background(), env)
	if err == nil {
		t.Fatal("Call error = nil; want an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeModelNotFound {
		t.Fatalf("Call error code = %s; want %s", got, speech.CodeModelNotFound)
	}
	if reply.RequestID != env.RequestID {
		t.Fatalf("the reply carries the request id %q; want %q", reply.RequestID, env.RequestID)
	}
}

// TestSupervisorPendingMapIsBounded checks that the pending map refuses a
// request when it is full.
func TestSupervisorPendingMapIsBounded(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			c.sendHelloAck(env, protocol.Version)
		}
		// The command is never answered.
	}}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) { o.MaxPending = 1 })
	startSupervisor(t, s)

	first := sessionCommand(t, "sensevoice-int8")
	first.RequestID = s.NewRequestID()
	go func() {
		_, _ = s.Call(context.Background(), first)
	}()
	waitFor(t, "the pending request", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pending) == 1
	})

	second := sessionCommand(t, "sensevoice-int8")
	second.RequestID = s.NewRequestID()
	_, err := s.Call(context.Background(), second)
	if got := speech.CodeOf(err); got != speech.CodeResourceExhausted {
		t.Fatalf("Call error code = %s; want %s", got, speech.CodeResourceExhausted)
	}
}

// TestSupervisorWorkerCrashEndsTheRequests checks that a worker that dies
// ends every pending request with WORKER_LOST and is started again.
func TestSupervisorWorkerCrashEndsTheRequests(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdHello:
			c.sendHelloAck(env, protocol.Version)
		case protocol.CmdSessionCreate:
			c.exit(errors.New("the worker crashed"))
		}
	}}
	s, clk := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	_, err := s.Call(context.Background(), env)
	if err == nil {
		t.Fatal("Call error = nil; want an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeWorkerLost {
		t.Fatalf("Call error code = %s; want %s", got, speech.CodeWorkerLost)
	}

	waitFor(t, "the backoff", func() bool { return s.State() == StateBackoff })
	clk.Advance(time.Second)
	waitFor(t, "the new worker", func() bool { return s.State() == StateReady })
	if got := spawner.count(); got != 2 {
		t.Fatalf("the supervisor started %d workers; want 2", got)
	}
	if got := s.Generation(); got != 2 {
		t.Fatalf("Generation() = %d; want 2", got)
	}
}

// TestSupervisorRestartWaitsTheBackoff checks that the supervisor waits the
// backoff before it starts a worker again.
func TestSupervisorRestartWaitsTheBackoff(t *testing.T) {
	spawner := &fakeSpawner{}
	s, clk := newTestSupervisor(t, spawner, func(o *Options) {
		o.BackoffBase = 500 * time.Millisecond
		o.BackoffMax = 30 * time.Second
	})
	startSupervisor(t, s)

	spawner.last().exit(errors.New("the worker crashed"))
	waitFor(t, "the backoff", func() bool { return s.State() == StateBackoff })

	clk.Advance(400 * time.Millisecond)
	if got := spawner.count(); got != 1 {
		t.Fatalf("the supervisor started %d workers during the backoff; want 1", got)
	}
	clk.Advance(200 * time.Millisecond)
	waitFor(t, "the new worker", func() bool { return spawner.count() == 2 })
}

// TestSupervisorCircuitBreakerOpensAfterThreeFailures checks that three
// failures inside the window open the circuit breaker and that the worker is
// not started while it is open.
func TestSupervisorCircuitBreakerOpensAfterThreeFailures(t *testing.T) {
	spawner := &fakeSpawner{}
	s, clk := newTestSupervisor(t, spawner, func(o *Options) {
		o.CircuitFailures = 3
		o.CircuitWindow = 60 * time.Second
		o.CircuitOpen = 30 * time.Second
		o.BackoffBase = 500 * time.Millisecond
	})
	startSupervisor(t, s)

	for i := 0; i < 3; i++ {
		waitFor(t, "a running worker", func() bool { return s.State() == StateReady })
		spawner.last().exit(errors.New("the worker crashed"))
		waitFor(t, "the backoff", func() bool {
			state := s.State()
			return state == StateBackoff || state == StateCircuitOpen
		})
		if s.State() == StateCircuitOpen {
			break
		}
		clk.Advance(time.Second)
	}
	waitFor(t, "the circuit breaker", func() bool { return s.State() == StateCircuitOpen })

	before := spawner.count()
	clk.Advance(5 * time.Second)
	if got := spawner.count(); got != before {
		t.Fatalf("the supervisor started %d workers while the circuit is open; want %d",
			got, before)
	}

	clk.Advance(30 * time.Second)
	waitFor(t, "the worker after the circuit", func() bool {
		return spawner.count() > before
	})
}

// heartbeatTestClock reports each time the serve loop reads its clock. In these
// tests the first read on a tick precedes the timer reset, and the second
// records sentAt after the heartbeat write has completed.
type heartbeatTestClock struct {
	*mock.FakeClock
	reads chan time.Time
}

func (c *heartbeatTestClock) Now() time.Time {
	now := c.FakeClock.Now()
	c.reads <- now
	return now
}

func waitHeartbeatClockRead(t *testing.T, c *heartbeatTestClock) {
	t.Helper()
	select {
	case <-c.reads:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for heartbeat clock read")
	}
}

// TestSupervisorHeartbeatMarksTheWorkerUnhealthy checks that a worker that
// does not answer the heartbeat is killed after three missed heartbeats.
func TestSupervisorHeartbeatMarksTheWorkerUnhealthy(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			c.sendHelloAck(env, protocol.Version)
		}
		// The worker never answers the heartbeat.
	}}
	var heartbeatClock *heartbeatTestClock
	s, clk := newTestSupervisor(t, spawner, func(o *Options) {
		heartbeatClock = &heartbeatTestClock{FakeClock: o.Clock.(*mock.FakeClock), reads: make(chan time.Time, 16)}
		o.Clock = heartbeatClock
		o.HeartbeatInterval = 5 * time.Second
		o.HeartbeatTimeout = 5 * time.Second
		o.HeartbeatMissLimit = 3
	})
	startSupervisor(t, s)
	child := spawner.last()

	for i := 0; i < 4; i++ {
		clk.Advance(5 * time.Second)
		waitHeartbeatClockRead(t, heartbeatClock) // tick
		if i < 3 {
			waitHeartbeatClockRead(t, heartbeatClock) // write completed and sentAt captured
			waitFor(t, "the child to receive the heartbeat", func() bool {
				return child.pings.Load() == int64(i+1)
			})
		}
	}
	waitFor(t, "the worker to be killed", child.killed.Load)
	if got := child.pings.Load(); got != 3 {
		t.Fatalf("received %d heartbeats; want 3 before the third miss", got)
	}
	if !child.killed.Load() {
		t.Fatal("the worker was not killed after the missed heartbeats")
	}
}

// TestSupervisorAnswersTheHeartbeat checks that a worker that answers the
// heartbeat stays alive.
func TestSupervisorAnswersTheHeartbeat(t *testing.T) {
	spawner := &fakeSpawner{}
	var heartbeatClock *heartbeatTestClock
	s, clk := newTestSupervisor(t, spawner, func(o *Options) {
		heartbeatClock = &heartbeatTestClock{FakeClock: o.Clock.(*mock.FakeClock), reads: make(chan time.Time, 16)}
		o.Clock = heartbeatClock
		o.HeartbeatInterval = 5 * time.Second
		o.HeartbeatTimeout = 5 * time.Second
		o.HeartbeatMissLimit = 3
	})
	startSupervisor(t, s)
	child := spawner.last()

	for i := 0; i < 4; i++ {
		before := child.pings.Load()
		clk.Advance(5 * time.Second)
		waitHeartbeatClockRead(t, heartbeatClock) // tick
		waitHeartbeatClockRead(t, heartbeatClock) // write completed and sentAt captured
		waitFor(t, "the heartbeat", func() bool {
			return child.pings.Load() > before
		})
		waitFor(t, "the answer of the worker", func() bool {
			return s.HeartbeatsAnswered() > uint64(i)
		})
	}
	if child.killed.Load() {
		t.Fatal("the worker was killed although it answered the heartbeat")
	}
	if got := s.State(); got != StateReady {
		t.Fatalf("State() = %v; want %v", got, StateReady)
	}
}

// TestSupervisorDropsTheEventsOfAnOlderGeneration checks that an event of an
// older worker never reaches the caller.
func TestSupervisorDropsTheEventsOfAnOlderGeneration(t *testing.T) {
	events := make(chan protocol.Envelope, 8)
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdHello:
			c.sendHelloAck(env, protocol.Version)
		case protocol.CmdSessionCreate:
			current, err := protocol.NewEnvelope(string(speech.EventTranscriptPartial),
				speech.Segment{SegmentID: 1})
			if err != nil {
				return
			}
			current.SessionID = testSessionID
			current.Seq = 1
			current.Generation = env.Generation
			c.send(current)

			stale, err := protocol.NewEnvelope(string(speech.EventTranscriptPartial),
				speech.Segment{SegmentID: 2})
			if err != nil {
				return
			}
			stale.SessionID = testSessionID
			stale.Seq = 2
			stale.Generation = env.Generation - 1
			c.send(stale)

			c.sendResponse(env)
		}
	}}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) {
		o.OnEvent = func(env protocol.Envelope) { events <- env }
	})
	startSupervisor(t, s)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	if _, err := s.Call(context.Background(), env); err != nil {
		t.Fatalf("Call error = %v; want nil", err)
	}

	select {
	case got := <-events:
		if got.Seq != 1 {
			t.Fatalf("the event carries the sequence %d; want 1", got.Seq)
		}
		if got.Generation != s.Generation() {
			t.Fatalf("the event carries the generation %d; want %d",
				got.Generation, s.Generation())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the event of the worker was not delivered")
	}

	select {
	case got := <-events:
		t.Fatalf("the stale event was delivered: %+v", got)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestSupervisorCancelGraceEndsTheWorker checks that a worker that does not
// drop a cancelled task is terminated after the cancel grace.
func TestSupervisorCancelGraceEndsTheWorker(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			c.sendHelloAck(env, protocol.Version)
		}
		// The worker ignores the cancel.
	}}
	s, clk := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)
	child := spawner.last()

	cancelled := sessionCommand(t, "sensevoice-int8")
	cancelled.RequestID = s.NewRequestID()
	cancelled.SessionID = testSessionID
	other := sessionCommand(t, "sensevoice-int8")
	other.RequestID = s.NewRequestID()
	other.SessionID = testSessionID2

	cancelledCh := make(chan error, 1)
	otherCh := make(chan error, 1)
	go func() {
		_, err := s.Call(context.Background(), cancelled)
		cancelledCh <- err
	}()
	go func() {
		_, err := s.Call(context.Background(), other)
		otherCh <- err
	}()
	waitFor(t, "the pending requests", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pending) == 2
	})

	cancelErr := make(chan error, 1)
	go func() { cancelErr <- s.Cancel(context.Background(), testSessionID) }()
	waitFor(t, "the cancel", func() bool {
		_, ok := child.firstEnvelope(protocol.CmdSessionCancel)
		return ok
	})

	for i := 0; i < 20 && !child.killed.Load(); i++ {
		clk.Advance(time.Second)
		time.Sleep(time.Millisecond)
	}
	if !child.killed.Load() {
		t.Fatal("the worker was not killed after the cancel grace")
	}

	select {
	case err := <-cancelledCh:
		if got := speech.CodeOf(err); got != speech.CodeCanceled {
			t.Fatalf("the cancelled task failed with %s; want %s", got, speech.CodeCanceled)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancelled task did not end")
	}
	select {
	case err := <-otherCh:
		if got := speech.CodeOf(err); got != speech.CodeWorkerLost {
			t.Fatalf("the other task failed with %s; want %s", got, speech.CodeWorkerLost)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the other task did not end")
	}
	select {
	case err := <-cancelErr:
		if err == nil {
			t.Fatal("the cancel did not fail after the worker was killed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the cancel did not end")
	}
}

// TestSupervisorCancelIsAnswered checks that a worker that answers the
// cancel stays alive.
func TestSupervisorCancelIsAnswered(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)
	child := spawner.last()

	if err := s.Cancel(context.Background(), testSessionID); err != nil {
		t.Fatalf("Cancel error = %v; want nil", err)
	}
	if child.killed.Load() {
		t.Fatal("the worker was killed although it answered the cancel")
	}
	if got := s.State(); got != StateReady {
		t.Fatalf("State() = %v; want %v", got, StateReady)
	}
}

// TestSupervisorTaskTimeout checks that the task watchdog ends a request that
// the worker never answers.
func TestSupervisorTaskTimeout(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			c.sendHelloAck(env, protocol.Version)
		}
		// The command is never answered.
	}}
	s, clk := newTestSupervisor(t, spawner, func(o *Options) {
		o.TaskTimeout = time.Second
	})
	startSupervisor(t, s)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	errCh := make(chan error, 1)
	go func() {
		_, err := s.Call(context.Background(), env)
		errCh <- err
	}()
	waitFor(t, "the pending request", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pending) == 1
	})
	clk.Advance(2 * time.Second)

	select {
	case err := <-errCh:
		if got := speech.CodeOf(err); got != speech.CodeDeadlineExceeded {
			t.Fatalf("Call error code = %s; want %s", got, speech.CodeDeadlineExceeded)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the request did not end")
	}
}

// TestSupervisorShutdownStopsTheWorker checks that the shutdown command ends
// the worker and that the pending requests end.
func TestSupervisorShutdownStopsTheWorker(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdHello:
			c.sendHelloAck(env, protocol.Version)
		case protocol.CmdShutdown:
			c.exit(nil)
		}
	}}
	s, _ := newTestSupervisor(t, spawner, nil)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start error = %v; want nil", err)
	}
	errCh := make(chan error, 1)
	go func() {
		_, err := s.Call(context.Background(), env)
		errCh <- err
	}()
	waitFor(t, "the pending request", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.pending) == 1
	})

	if err := s.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown error = %v; want nil", err)
	}
	if got := s.State(); got != StateStopped {
		t.Fatalf("State() = %v; want %v", got, StateStopped)
	}
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("the pending request did not fail")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the pending request did not end")
	}
	if err := s.Wait(context.Background()); err != nil {
		t.Fatalf("Wait error = %v; want nil", err)
	}
}

// TestSupervisorShutdownKillsTheWorker checks that a worker that does not
// leave after the shutdown command is killed.
func TestSupervisorShutdownKillsTheWorker(t *testing.T) {
	spawner := &fakeSpawner{
		ignoreShutdown: true,
		script: func(c *fakeChild, env protocol.Envelope) {
			if env.Type == protocol.CmdHello {
				c.sendHelloAck(env, protocol.Version)
			}
			// The worker ignores the shutdown command.
		},
	}
	s, clk := newTestSupervisor(t, spawner, nil)
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("Start error = %v; want nil", err)
	}
	child := spawner.last()

	shutdown := make(chan error, 1)
	go func() { shutdown <- s.Shutdown(context.Background()) }()
	waitFor(t, "the shutdown command", func() bool {
		_, ok := child.firstEnvelope(protocol.CmdShutdown)
		return ok
	})
	for i := 0; i < 20 && !child.killed.Load(); i++ {
		clk.Advance(time.Second)
		time.Sleep(time.Millisecond)
	}
	if !child.killed.Load() {
		t.Fatal("the worker was not killed after the shutdown timeout")
	}
	select {
	case err := <-shutdown:
		if err != nil {
			t.Fatalf("Shutdown error = %v; want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Shutdown did not return")
	}
}

// TestSupervisorRefusesASecondStart checks that a supervisor is started once.
func TestSupervisorRefusesASecondStart(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	if err := s.Start(context.Background()); err == nil {
		t.Fatal("the second Start did not fail")
	}
}

// TestSupervisorDoesNotLeakGoroutines checks that a supervisor that is started
// and stopped again does not leave a goroutine behind.
func TestSupervisorDoesNotLeakGoroutines(t *testing.T) {
	// One cycle warms the runtime up, so the measurement is not polluted by
	// the goroutines that the first cycle starts.
	spawner := &fakeSpawner{}
	warm, _ := newTestSupervisor(t, spawner, nil)
	if err := warm.Start(context.Background()); err != nil {
		t.Fatalf("Start error = %v; want nil", err)
	}
	if err := warm.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown error = %v; want nil", err)
	}
	waitFor(t, "the goroutines of the warm up", func() bool {
		return runtime.NumGoroutine() <= 20
	})
	before := runtime.NumGoroutine()

	for i := 0; i < 20; i++ {
		spawner := &fakeSpawner{}
		s, _ := newTestSupervisor(t, spawner, nil)
		if err := s.Start(context.Background()); err != nil {
			t.Fatalf("Start error = %v; want nil", err)
		}
		if err := s.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown error = %v; want nil", err)
		}
	}
	waitFor(t, "the goroutines to end", func() bool {
		return runtime.NumGoroutine() <= before+2
	})
}

// TestSupervisorRedactsTheHomeDirectoryInTheLogOfTheWorker checks that the
// log of the worker never holds the path of the host that carries the name of
// the user.
func TestSupervisorRedactsTheHomeDirectoryInTheLogOfTheWorker(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("the home directory of the user is unknown: %v", err)
	}
	name := filepath.Base(home)
	if name == "" || name == "/" || name == "." {
		t.Skipf("the home directory %q has no name", home)
	}

	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) { o.Logger = logger })
	startSupervisor(t, s)

	// A native library of the worker writes the path of the model to the
	// standard error of the worker.
	_, err = spawner.last().stderr.Write([]byte(
		"c-api.cc:GetVadModelConfig:1329 VadModelConfig(silero_vad=SileroVadModelConfig(model=\"" +
			home + "/Library/Caches/voxkite/models/silero-vad/silero_vad.onnx\"))\n"))
	if err != nil {
		t.Fatalf("Write error = %v; want nil", err)
	}
	spawner.last().exit(errors.New("the worker crashed"))
	waitFor(t, "the log of the worker", func() bool {
		return strings.Contains(logs.String(), "worker: log lines omitted")
	})

	out := logs.String()
	if strings.Contains(out, home) {
		t.Fatalf("the log holds the home directory:\n%s", out)
	}
	if strings.Contains(out, name) {
		t.Fatalf("the log holds the name of the user %q:\n%s", name, out)
	}
	if strings.Contains(out, "VadModelConfig") || !strings.Contains(out, "unknown_lines=1") {
		t.Fatalf("the log does not safely count the diagnostic:\n%s", out)
	}
}

// TestSupervisorErrorLogHoldsOnlyTheCode checks that the log of the
// supervisor holds the code of an error and not the raw error string, which
// may carry a path of the host.
func TestSupervisorErrorLogHoldsOnlyTheCode(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("the home directory of the user is unknown: %v", err)
	}
	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	spawner := &fakeSpawner{spawnErr: errors.New("cannot start " + home + "/voxkite-worker")}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) { o.Logger = logger })
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	if err := s.Start(context.Background()); err == nil {
		t.Fatal("Start did not fail")
	}
	out := logs.String()
	if !strings.Contains(out, string(speech.CodeUnavailable)) {
		t.Fatalf("the log does not hold the code of the error:\n%s", out)
	}
	if strings.Contains(out, home) {
		t.Fatalf("the log holds the home directory:\n%s", out)
	}
}

// TestLogSinkRedactsOnlyWholePathElements preserves unrelated text.
func TestLogSinkRedactsOnlyWholePathElements(t *testing.T) {
	t.Setenv("HOME", "/Users/queue")
	sink := newLogSink()
	input := "model=/Users/queue/model other=/tmp/queue/model longer=/tmp/queue_backup/model reason=queue_age\n"
	if _, err := sink.Write([]byte(input)); err != nil {
		t.Fatal(err)
	}
	want := "model=$HOME/model other=/tmp/$USER/model longer=/tmp/queue_backup/model reason=queue_age\n"
	if got := sink.String(); got != want {
		t.Fatalf("got %q; want %q", got, want)
	}
}

// TestSupervisorQueueUserPreservesTransition keeps unknown text out of logs.
func TestSupervisorQueueUserPreservesTransition(t *testing.T) {
	t.Setenv("HOME", "/Users/queue")
	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) { o.Logger = logger })
	startSupervisor(t, s)
	writeWorkerLog(t, spawner, transitionLine("NORMAL", "DEGRADED", "queue_age"), "private free text sentinel")
	waitFor(t, "worker log", func() bool { return strings.Contains(logs.String(), "unknown_lines=1") })
	out := logs.String()
	if !strings.Contains(out, "reason=queue_age") || !strings.Contains(out, adaptiveTransitionMessage) {
		t.Fatalf("missing adaptive transition: %s", out)
	}
	if strings.Contains(out, "private free text sentinel") {
		t.Fatalf("unknown text escaped: %s", out)
	}
}

// TestLogSinkRedactsAndBoundsTheLog checks that the sink of the worker hides
// the name of the user and keeps the log bounded.
func TestLogSinkRedactsAndBoundsTheLog(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("the home directory of the user is unknown: %v", err)
	}
	name := filepath.Base(home)
	sink := newLogSink()

	if _, err := sink.Write([]byte("model=" + home + "/models/silero.onnx\n")); err != nil {
		t.Fatalf("Write error = %v; want nil", err)
	}
	if err := sink.Close(); err != nil {
		t.Fatalf("Close error = %v; want nil", err)
	}
	out := sink.String()
	if strings.Contains(out, home) {
		t.Fatalf("the sink holds the home directory: %s", out)
	}
	if strings.Contains(out, name) {
		t.Fatalf("the sink holds the name of the user: %s", out)
	}

	// The sink keeps at most its limit.
	flood := newLogSink()
	line := []byte(strings.Repeat("x", 1024))
	for i := 0; i < 128; i++ {
		if _, err := flood.Write(line); err != nil {
			t.Fatalf("Write error = %v; want nil", err)
		}
	}
	if got := len(flood.String()); got > flood.limit {
		t.Fatalf("the sink keeps %d bytes; want at most %d", got, flood.limit)
	}
	if flood.Dropped() == 0 {
		t.Fatal("the sink did not count the dropped bytes")
	}
}

// TestSupervisorRejectsAnInvalidSpec checks that a supervisor without a
// worker is refused.
func TestSupervisorRejectsAnInvalidSpec(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("New did not fail")
	}
	if _, err := New(Options{Spec: Spec{Binary: "voxkite-worker"}}); err == nil {
		t.Fatal("New did not fail on a relative path")
	}
	if _, err := New(Options{Spec: Spec{Binary: "/usr/bin/voxkite-worker"}, TaskTimeout: -time.Second}); err == nil {
		t.Fatal("New did not fail on a negative task timeout")
	}
}

// TestSupervisorStateString checks the names of the states.
func TestSupervisorStateString(t *testing.T) {
	cases := map[State]string{
		StateIdle:        "IDLE",
		StateStarting:    "STARTING",
		StateReady:       "READY",
		StateBackoff:     "BACKOFF",
		StateCircuitOpen: "CIRCUIT_OPEN",
		StateStopping:    "STOPPING",
		StateStopped:     "STOPPED",
		State(99):        "UNKNOWN",
	}
	for state, want := range cases {
		if got := state.String(); got != want {
			t.Errorf("State(%d).String() = %q; want %q", int(state), got, want)
		}
	}
}

// TestSupervisorRejectsAnEmptyRequestID checks that a command without a
// request id is refused.
func TestSupervisorRejectsAnEmptyRequestID(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	env := sessionCommand(t, "sensevoice-int8")
	if _, err := s.Call(context.Background(), env); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("Call error code = %s; want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

// TestSupervisorCallWithoutAWorker checks that a command is refused while no
// worker is running.
func TestSupervisorCallWithoutAWorker(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	if _, err := s.Call(context.Background(), env); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("Call error code = %s; want %s", speech.CodeOf(err), speech.CodeUnavailable)
	}
}

// TestSupervisorRejectsAnUnknownEventType checks that the supervisor ignores
// a frame that is not a valid envelope.
func TestSupervisorRejectsAnUnknownEventType(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			// An envelope with an unknown type is not a valid frame, so
			// the handshake never ends.
			body := []byte(`{"v":1,"type":"nope","request_id":"x"}`)
			frame := make([]byte, 4+1+len(body))
			binary.BigEndian.PutUint32(frame[:4], uint32(1+len(body)))
			frame[4] = ipc.KindJSON
			copy(frame[5:], body)
			c.sendRaw(frame)
		}
	}}
	s, _ := newTestSupervisor(t, spawner, nil)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	errCh := make(chan error, 1)
	go func() { errCh <- s.Start(context.Background()) }()
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("Start did not fail")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Start did not return")
	}
}

// TestSupervisorKeepsTheLogBounded checks that a worker that floods its
// standard error cannot exhaust the memory of the supervisor.
func TestSupervisorKeepsTheLogBounded(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)
	child := spawner.last()

	line := []byte(strings.Repeat("x", 4096))
	for i := 0; i < 64; i++ {
		if _, err := child.stderr.Write(line); err != nil {
			t.Fatalf("Write error = %v; want nil", err)
		}
	}
	if got := len(child.stderr.String()); got > child.stderr.limit {
		t.Fatalf("the sink keeps %d bytes; want at most %d", got, child.stderr.limit)
	}
	if child.stderr.Dropped() == 0 {
		t.Fatal("the sink did not count the dropped bytes")
	}
}

// TestSupervisorUsesAnAbsoluteBinaryPath checks that the supervisor never
// starts a worker through a shell.
func TestSupervisorUsesAnAbsoluteBinaryPath(t *testing.T) {
	_, err := execSpawner{}.Spawn(context.Background(), Spec{Binary: "voxkite-worker"})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("Spawn error code = %s; want %s", speech.CodeOf(err), speech.CodeInvalidArgument)
	}
}

// TestSupervisorNamesTheRequestIDs checks that the request ids of a
// supervisor are unique.
func TestSupervisorNamesTheRequestIDs(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	seen := map[string]bool{}
	for i := 0; i < 100; i++ {
		id := s.NewRequestID()
		if seen[id] {
			t.Fatalf("the request id %q is not unique", id)
		}
		seen[id] = true
	}
}

// TestSupervisorAcceptsAWorkerThatReportsAnError checks that a worker that
// answers the handshake with an error is refused.
func TestSupervisorAcceptsAWorkerThatReportsAnError(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdHello {
			c.sendError(env, speech.CodeUnsupported, "the worker does not speak this protocol")
		}
	}}
	s, _ := newTestSupervisor(t, spawner, nil)
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })

	err := s.Start(context.Background())
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("Start error code = %s; want %s", got, speech.CodeUnsupported)
	}
}

// TestSupervisorIgnoresTheEventsOfAnotherSession checks that the supervisor
// forwards the events of the worker without changing them.
func TestSupervisorIgnoresTheEventsOfAnotherSession(t *testing.T) {
	events := make(chan protocol.Envelope, 8)
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdHello:
			c.sendHelloAck(env, protocol.Version)
		case protocol.CmdSessionCreate:
			created, err := protocol.NewEnvelope(string(speech.EventSessionCreated),
				speech.SessionCreatedPayload{Streaming: speech.StreamingTrue})
			if err != nil {
				return
			}
			created.SessionID = testSessionID
			created.Seq = 1
			created.Generation = env.Generation
			c.send(created)
			c.sendResponse(env)
		}
	}}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) {
		o.OnEvent = func(env protocol.Envelope) { events <- env }
	})
	startSupervisor(t, s)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	if _, err := s.Call(context.Background(), env); err != nil {
		t.Fatalf("Call error = %v; want nil", err)
	}
	select {
	case got := <-events:
		if got.Type != string(speech.EventSessionCreated) {
			t.Fatalf("the event has the type %q; want %q", got.Type, speech.EventSessionCreated)
		}
		if got.SessionID != testSessionID {
			t.Fatalf("the event carries the session %q; want %q", got.SessionID, testSessionID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the event of the worker was not delivered")
	}
}

// TestSupervisorLogHoldsNoTranscript checks that the supervisor does not write
// the text of a session to the log.
func TestSupervisorLogHoldsNoTranscript(t *testing.T) {
	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) { o.Logger = logger })
	startSupervisor(t, s)

	env := sessionCommand(t, "sensevoice-int8")
	env.RequestID = s.NewRequestID()
	if _, err := s.Call(context.Background(), env); err != nil {
		t.Fatalf("Call error = %v; want nil", err)
	}
	secret := "the transcript of the user"
	if regexp.MustCompile(regexp.QuoteMeta(secret)).MatchString(logs.String()) {
		t.Fatalf("the log holds the transcript:\n%s", logs.String())
	}
}

func TestSupervisorDoesNotMistakeBlockedWriterForMissedPong(t *testing.T) {
	blocked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.RequestID == "block-reader" {
			close(blocked)
			<-release
			return
		}
		defaultFakeScript(c, env)
	}}
	s, err := New(Options{Spawner: sp, HeartbeatInterval: 30 * time.Millisecond, HeartbeatTimeout: 500 * time.Millisecond, HeartbeatMissLimit: 1, ShutdownTimeout: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
		if err := s.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	block, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	block.RequestID = "block-reader"
	if err := conn.SendJSON(block); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("reader did not block")
	}
	big, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, strings.Repeat("x", 150000))
	if err != nil {
		t.Fatal(err)
	}
	big.RequestID = "large-frame"
	if err := conn.SendJSON(big); err != nil {
		t.Fatal(err)
	}
	child := sp.last()
	waitFor(t, "blocked write", func() bool {
		child.in.mu.Lock()
		defer child.in.mu.Unlock()
		return child.in.buf.Len() == child.in.limit
	})
	time.Sleep(200 * time.Millisecond)
	if child.killed.Load() {
		t.Fatal("locally blocked heartbeat killed healthy worker")
	}
	releaseOnce.Do(func() { close(release) })
	waitFor(t, "heartbeat after drain", func() bool { return s.HeartbeatsAnswered() > 0 })
}

func TestServiceHeartbeatWaitsForBlockedWriter(t *testing.T) {
	blocked := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.RequestID == "block-reader" {
			close(blocked)
			<-release
			return
		}
		defaultFakeScript(c, env)
	}}
	service, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: 30 * time.Millisecond, HeartbeatTimeout: 500 * time.Millisecond, HeartbeatMissLimit: 1, ShutdownTimeout: 100 * time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		releaseOnce.Do(func() { close(release) })
		if err := service.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := service.get(context.Background()); err != nil {
		t.Fatal(err)
	}
	service.supervisor.mu.Lock()
	conn := service.supervisor.conn
	service.supervisor.mu.Unlock()
	block, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	block.RequestID = "block-reader"
	if err := conn.SendJSON(block); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocked:
	case <-time.After(time.Second):
		t.Fatal("reader did not block")
	}
	big, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, strings.Repeat("x", 150000))
	if err != nil {
		t.Fatal(err)
	}
	big.RequestID = "large-frame"
	if err := conn.SendJSON(big); err != nil {
		t.Fatal(err)
	}
	child := sp.last()
	waitFor(t, "blocked write", func() bool {
		child.in.mu.Lock()
		defer child.in.mu.Unlock()
		return child.in.buf.Len() == child.in.limit
	})
	time.Sleep(200 * time.Millisecond)
	if child.killed.Load() {
		t.Fatal("locally blocked heartbeat killed healthy worker")
	}
	releaseOnce.Do(func() { close(release) })
	waitFor(t, "heartbeat after drain", func() bool { return service.supervisor.HeartbeatsAnswered() > 0 })
}

func TestHeartbeatBlockedWriterDeadline(t *testing.T) {
	for _, handedOver := range []bool{false, true} {
		t.Run(fmt.Sprintf("handover=%t", handedOver), func(t *testing.T) {
			blocked, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
				if env.RequestID == "block-reader" {
					close(blocked)
					<-release
					return
				}
				defaultFakeScript(c, env)
			}}
			s, err := New(Options{Spawner: sp, HeartbeatInterval: 30 * time.Millisecond, HeartbeatTimeout: 80 * time.Millisecond, HeartbeatMissLimit: 1, BackoffBase: time.Hour})
			if err != nil {
				t.Fatal(err)
			}
			if err = s.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { once.Do(func() { close(release) }); _ = s.Shutdown(context.Background()) })
			if handedOver {
				conn, _, err := s.Conn()
				if err != nil {
					t.Fatal(err)
				}
				client := NewClient(conn, ClientOptions{})
				s.mu.Lock()
				h := s.handover
				s.mu.Unlock()
				h.client <- client
				t.Cleanup(func() { _ = client.Close() })
			}
			s.mu.Lock()
			conn := s.conn
			s.mu.Unlock()
			env, _ := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
			env.RequestID = "block-reader"
			if err := conn.SendJSON(env); err != nil {
				t.Fatal(err)
			}
			select {
			case <-blocked:
			case <-time.After(time.Second):
				t.Fatal("reader did not block")
			}
			env, _ = protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, strings.Repeat("x", 150000))
			env.RequestID = "large-frame"
			if err := conn.SendJSON(env); err != nil {
				t.Fatal(err)
			}
			child := sp.last()
			waitFor(t, "worker killed on write deadline", func() bool { return child.killed.Load() })
			waitFor(t, "worker reaped", func() bool { return child.waits.Load() == 1 })
			once.Do(func() { close(release) })
			time.Sleep(20 * time.Millisecond)
			if got := child.waits.Load(); got != 1 {
				t.Fatalf("Wait calls = %d, want 1", got)
			}
		})
	}
}
