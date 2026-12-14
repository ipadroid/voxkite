package workerhost

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// fakeRuntime is a runtime of the tests.
//
// The runtime never touches a native library: the tests of the host only
// need a runtime that answers with the sessions that the test prepared.
type fakeRuntime struct {
	// mu guards the fields below.
	mu sync.Mutex
	// sessions holds the sessions that the runtime opened.
	sessions []*fakeSession
	// newSession creates a session. A nil function creates a session that
	// answers immediately.
	newSession func(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error)
	// capabilities are the capabilities of the runtime.
	capabilities speech.Capabilities
	// capsErr is the error of the capabilities.
	capsErr error
}

// newFakeRuntime creates a runtime for the tests.
func newFakeRuntime() *fakeRuntime {
	return &fakeRuntime{
		capabilities: speech.Capabilities{
			Mode: "embedded",
			Models: []speech.ModelCapabilities{{
				ID:        "fake-model",
				Task:      "asr",
				Streaming: speech.StreamingOffline,
			}},
			VAD: speech.VADCapabilities{NativeSegmentation: true, SampleRate: 16000},
		},
	}
}

// Start prepares the runtime.
func (r *fakeRuntime) Start(context.Context) error { return nil }

// Transcribe is not supported by the test runtime.
func (r *fakeRuntime) Transcribe(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, speech.NewError(speech.CodeUnsupported, "the test runtime cannot transcribe")
}

// NewSession opens a session of the test runtime.
func (r *fakeRuntime) NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	if r.newSession != nil {
		return r.newSession(ctx, cfg)
	}
	sess := newFakeSession()
	r.mu.Lock()
	r.sessions = append(r.sessions, sess)
	r.mu.Unlock()
	return sess, nil
}

// Synthesize is not supported by the test runtime.
func (r *fakeRuntime) Synthesize(context.Context, speech.SynthesizeRequest) (speech.AudioStream, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "the test runtime cannot synthesize")
}

// Capabilities reports the capabilities of the test runtime.
func (r *fakeRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	return r.capabilities, r.capsErr
}

// Close stops the test runtime.
func (r *fakeRuntime) Close() error { return nil }

// fakeSession is a session of the test runtime.
type fakeSession struct {
	// events carries the events of the session.
	events chan speech.Event
	// mu guards the fields below.
	mu sync.Mutex
	// feeds holds the frames that the session received.
	feeds []speech.AudioFrame
	// finish answers a finish command. A nil function answers with an
	// empty transcript.
	finish func(ctx context.Context) (speech.Transcript, error)
	// cancel answers a cancel command.
	cancel func() error
	// closed records that the session was closed.
	closed bool
	// canceled records that the session was canceled.
	canceled bool
	// seq numbers the events of the session.
	seq uint64
}

// newFakeSession creates a session of the test runtime.
func newFakeSession() *fakeSession {
	return &fakeSession{events: make(chan speech.Event, 64)}
}

// Feed records the frame of the session.
func (s *fakeSession) Feed(_ context.Context, frame speech.AudioFrame) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feeds = append(s.feeds, frame)
	return nil
}

// Events returns the events of the session.
func (s *fakeSession) Events() <-chan speech.Event { return s.events }

// Finish ends the session.
func (s *fakeSession) Finish(ctx context.Context) (speech.Transcript, error) {
	s.mu.Lock()
	finish := s.finish
	s.mu.Unlock()

	var (
		transcript speech.Transcript
		err        error
	)
	if finish != nil {
		transcript, err = finish(ctx)
	} else {
		transcript = speech.Transcript{RawText: "test", SelectedText: "test", Mode: speech.ModeRaw}
	}
	s.emit(speech.Event{Type: speech.EventSessionCompleted, Payload: transcript})
	s.closeEvents()
	return transcript, err
}

// Cancel ends the session.
func (s *fakeSession) Cancel() error {
	s.mu.Lock()
	cancel := s.cancel
	s.canceled = true
	s.mu.Unlock()

	if cancel != nil {
		if err := cancel(); err != nil {
			return err
		}
	}
	s.emit(speech.Event{Type: speech.EventSessionCanceled, Payload: speech.SessionCanceledPayload{}})
	s.closeEvents()
	return nil
}

// Close releases the session.
func (s *fakeSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.mu.Unlock()
	s.closeEvents()
	return nil
}

// feedCount returns the number of frames that the session received.
func (s *fakeSession) feedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.feeds)
}

// wasCanceled reports whether the session was canceled.
func (s *fakeSession) wasCanceled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.canceled
}

// emit delivers an event of the session.
func (s *fakeSession) emit(ev speech.Event) {
	s.mu.Lock()
	s.seq++
	ev.Seq = s.seq
	ev.SessionID = "test-session"
	s.mu.Unlock()

	defer func() {
		// The channel may be closed already when the session was canceled
		// and finished at the same time.
		_ = recover()
	}()
	s.events <- ev
}

// closeEvents closes the channel of the events.
func (s *fakeSession) closeEvents() {
	defer func() {
		_ = recover()
	}()
	close(s.events)
}

// pipeConn is one end of a pair of pipes.
type pipeConn struct {
	// r is the read end of the pipe.
	r *os.File
	// w is the write end of the pipe.
	w *os.File
	// mu guards the closed flag.
	mu sync.Mutex
	// closed records that the connection was closed.
	closed bool
}

// Read reads from the pipe.
func (c *pipeConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// Write writes into the pipe.
func (c *pipeConn) Write(p []byte) (int, error) { return c.w.Write(p) }

// Close closes both ends of the pipe.
func (c *pipeConn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	c.mu.Unlock()

	err := c.r.Close()
	if closeErr := c.w.Close(); err == nil {
		err = closeErr
	}
	return err
}

// fakePeerConn is a connection of a test transport.
type fakePeerConn struct {
	io.ReadWriteCloser
	// peer holds the credentials of the peer.
	peer ipc.PeerInfo
	// peerErr is the error of the credentials.
	peerErr error
}

// Peer returns the credentials of the peer.
func (c *fakePeerConn) Peer() (ipc.PeerInfo, error) { return c.peer, c.peerErr }

// testPeer is the supervisor side of a connection of the tests.
type testPeer struct {
	// client frames the writes and the reads of the peer.
	client *ipc.Conn
	// frames carries the frames that the host sent.
	frames chan ipc.Frame
	// serveErr carries the error of the host.
	serveErr chan error
	// cancel stops the host.
	cancel context.CancelFunc
}

// startTestHost serves a host on a pipe and returns the peer side of it.
//
// The peer belongs to the current user, so the host accepts it.
func startTestHost(t *testing.T, h *Host) *testPeer {
	t.Helper()

	peer := startTestHostWithPeer(t, h, ipc.PeerInfo{UID: currentTestUID(t)})
	return peer
}

// startTestHostWithPeer serves a host on a pipe with the given credentials.
func startTestHostWithPeer(t *testing.T, h *Host, info ipc.PeerInfo) *testPeer {
	t.Helper()

	clientRead, serverWrite, err := os.Pipe()
	if err != nil {
		t.Fatalf("the pipe of the test cannot be created: %v", err)
	}
	serverRead, clientWrite, err := os.Pipe()
	if err != nil {
		t.Fatalf("the pipe of the test cannot be created: %v", err)
	}

	server := &fakePeerConn{
		ReadWriteCloser: &pipeConn{r: serverRead, w: serverWrite},
		peer:            info,
	}
	client := ipc.NewConn(&pipeConn{r: clientRead, w: clientWrite}, 0)

	ctx, cancel := context.WithCancel(context.Background())
	peer := &testPeer{
		client:   client,
		frames:   make(chan ipc.Frame, 256),
		serveErr: make(chan error, 1),
		cancel:   cancel,
	}

	go func() {
		peer.serveErr <- h.Serve(ctx, server)
	}()

	go func() {
		for {
			frame, err := client.ReadFrame()
			if err != nil {
				close(peer.frames)
				return
			}
			peer.frames <- frame
		}
	}()

	t.Cleanup(func() {
		cancel()
		_ = client.Close()
	})
	return peer
}

// currentTestUID returns the user id of the current process.
func currentTestUID(t *testing.T) int {
	t.Helper()
	uid, err := currentUserID()
	if err != nil {
		t.Fatalf("the user id of the process is not available: %v", err)
	}
	return uid
}

// send writes one envelope to the host.
func (p *testPeer) send(t *testing.T, env protocol.Envelope) {
	t.Helper()
	if err := p.client.SendJSON(env); err != nil {
		t.Fatalf("the envelope could not be sent: %v", err)
	}
}

// sendCommand writes one command to the host.
func (p *testPeer) sendCommand(t *testing.T, requestID, typ string, payload any, generation uint64) {
	t.Helper()
	env, err := protocol.NewEnvelope(typ, payload)
	if err != nil {
		t.Fatalf("the command cannot be built: %v", err)
	}
	env.RequestID = requestID
	env.Generation = generation
	p.send(t, env)
}

// sendSessionCommand writes one command that belongs to a session.
func (p *testPeer) sendSessionCommand(t *testing.T, requestID, typ, sessionID string, payload any) {
	t.Helper()
	env, err := protocol.NewEnvelope(typ, payload)
	if err != nil {
		t.Fatalf("the command cannot be built: %v", err)
	}
	env.RequestID = requestID
	env.SessionID = sessionID
	p.send(t, env)
}

// syncBuffer is a buffer that the test and the worker may write at the same
// time.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends the bytes to the buffer.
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

// Len returns the number of bytes of the buffer.
func (b *syncBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Len()
}

// next returns the next frame of the host.
func (p *testPeer) next(t *testing.T) ipc.Frame {
	t.Helper()
	select {
	case frame, ok := <-p.frames:
		if !ok {
			t.Fatal("the connection of the host ended")
		}
		return frame
	case <-time.After(5 * time.Second):
		t.Fatal("the host did not answer in time")
		return ipc.Frame{}
	}
}

// nextEnvelope returns the next envelope of the host.
func (p *testPeer) nextEnvelope(t *testing.T) protocol.Envelope {
	t.Helper()
	frame := p.next(t)
	if frame.Kind != ipc.KindJSON {
		t.Fatalf("the host sent a frame of the kind %d, want a JSON frame", frame.Kind)
	}
	env, err := ipc.DecodeJSON(frame)
	if err != nil {
		t.Fatalf("the host sent an invalid envelope: %v", err)
	}
	return env
}

// nextEnvelopeOfType returns the next envelope of the given type.
//
// The envelopes of the other types are skipped.
func (p *testPeer) nextEnvelopeOfType(t *testing.T, typ string) protocol.Envelope {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case frame, ok := <-p.frames:
			if !ok {
				t.Fatalf("the connection of the host ended before the envelope %q", typ)
			}
			if frame.Kind != ipc.KindJSON {
				continue
			}
			env, err := ipc.DecodeJSON(frame)
			if err != nil {
				t.Fatalf("the host sent an invalid envelope: %v", err)
			}
			if env.Type == typ {
				return env
			}
		case <-deadline:
			t.Fatalf("the host did not send the envelope %q in time", typ)
			return protocol.Envelope{}
		}
	}
}

// waitError returns the error of the host.
func (p *testPeer) waitError(t *testing.T) error {
	t.Helper()
	select {
	case err := <-p.serveErr:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("the host did not end in time")
		return nil
	}
}

// hello performs the handshake of the peer.
func (p *testPeer) hello(t *testing.T, requestID string, major, minor int, capabilities []string, generation uint64) protocol.Envelope {
	t.Helper()
	p.sendCommand(t, requestID, protocol.CmdHello, protocol.HelloPayload{
		ProtocolMajor: major,
		ProtocolMinor: minor,
		Nonce:         "nonce",
		Capabilities:  capabilities,
		Transport:     "test",
		Peer:          "test",
	}, generation)
	return p.nextEnvelopeOfType(t, protocol.CmdHelloAck)
}
