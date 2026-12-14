package ipc

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// newPipeConn returns a Conn over one end of an in-memory full duplex pipe
// together with the peer end, which the test reads from.
func newPipeConn(t *testing.T, sendQueue int) (*Conn, net.Conn) {
	t.Helper()
	local, peer := net.Pipe()
	conn := NewConn(local, sendQueue)
	t.Cleanup(func() {
		conn.Close()
		peer.Close()
	})
	return conn, peer
}

// sessionIDFor derives a stable 16 byte session UUID from n.
func sessionIDFor(n int) [16]byte {
	var id [16]byte
	for i := range id {
		id[i] = byte(n*16 + i)
	}
	return id
}

// pingEnvelope builds a valid command envelope.
func pingEnvelope(requestID string) protocol.Envelope {
	return protocol.Envelope{V: protocol.Version, Type: protocol.CmdPing, RequestID: requestID}
}

// waitForGoroutines waits until the number of goroutines drops to at most
// base, or fails the test after a timeout.
func waitForGoroutines(t *testing.T, base int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= base {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutine leak: baseline %d, now %d", base, runtime.NumGoroutine())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestConnConcurrentSendAndReceive(t *testing.T) {
	conn, peer := newPipeConn(t, 1024)

	const goroutines = 8
	const perGoroutine = 100

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < perGoroutine; i++ {
				if i%2 == 0 {
					env := protocol.Envelope{
						V:         protocol.Version,
						Type:      protocol.CmdSessionCreate,
						RequestID: fmt.Sprintf("g%d-i%d", g, i),
					}
					if err := conn.SendJSON(env); err != nil {
						t.Errorf("SendJSON: %v", err)
						return
					}
					continue
				}
				a := AudioFrame{
					SessionID:   sessionIDFor(g),
					Seq:         uint64(i),
					StartSample: uint64(i) * 320,
					PCM:         []byte{byte(i), byte(i + 1), byte(i + 2), byte(i + 3)},
				}
				if err := conn.SendAudio(a); err != nil {
					t.Errorf("SendAudio: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	jsonSeen := map[string]int{}
	audioSeen := map[[16]byte]int{}
	for n := 0; n < goroutines*perGoroutine; n++ {
		f, err := ReadFrame(peer)
		if err != nil {
			t.Fatalf("ReadFrame %d: %v", n, err)
		}
		switch f.Kind {
		case KindJSON:
			env, err := DecodeJSON(f)
			if err != nil {
				t.Fatalf("DecodeJSON %d: %v", n, err)
			}
			jsonSeen[env.RequestID]++
		case KindAudio:
			if len(f.Audio.PCM) != 4 {
				t.Fatalf("frame %d: pcm length = %d, want 4", n, len(f.Audio.PCM))
			}
			if len(f.Audio.PCM)%2 != 0 {
				t.Fatalf("frame %d: pcm length %d is odd", n, len(f.Audio.PCM))
			}
			audioSeen[f.Audio.SessionID]++
		default:
			t.Fatalf("frame %d: unknown kind %d", n, f.Kind)
		}
	}

	for g := 0; g < goroutines; g++ {
		for i := 0; i < perGoroutine; i += 2 {
			id := fmt.Sprintf("g%d-i%d", g, i)
			if jsonSeen[id] != 1 {
				t.Errorf("JSON frame %q arrived %d times, want 1", id, jsonSeen[id])
			}
		}
		if audioSeen[sessionIDFor(g)] != perGoroutine/2 {
			t.Errorf("goroutine %d: %d audio frames arrived, want %d", g, audioSeen[sessionIDFor(g)], perGoroutine/2)
		}
	}
}

func TestConnBackpressure(t *testing.T) {
	conn, peer := newPipeConn(t, 2)
	env := pingEnvelope("bp")

	// The peer does not read, so the writer goroutine blocks on the first
	// frame and the queue fills up.
	accepted := 0
	var backpressure error
	for i := 0; i < 100; i++ {
		err := conn.SendJSON(env)
		if err == nil {
			accepted++
			continue
		}
		if codeOf(err) != speech.CodeBackpressure {
			t.Fatalf("send %d: code = %q, want %q", i, codeOf(err), speech.CodeBackpressure)
		}
		backpressure = err
		break
	}
	if backpressure == nil {
		t.Fatal("expected a backpressure error")
	}
	if accepted < 2 {
		t.Fatalf("only %d frames were accepted, want at least 2", accepted)
	}

	// The frames that were accepted must not be dropped.
	for i := 0; i < accepted; i++ {
		if _, err := ReadFrame(peer); err != nil {
			t.Fatalf("read accepted frame %d: %v", i, err)
		}
	}

	// Draining the peer frees the queue again.
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := conn.SendJSON(env)
		if err == nil {
			break
		}
		if codeOf(err) != speech.CodeBackpressure {
			t.Fatalf("send after drain: code = %q, want %q", codeOf(err), speech.CodeBackpressure)
		}
		if time.Now().After(deadline) {
			t.Fatal("sending did not recover after the queue was drained")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConnWriteError(t *testing.T) {
	writeErr := errors.New("pipe is broken")
	conn := NewConn(&brokenRW{err: writeErr}, 4)
	t.Cleanup(func() { conn.Close() })

	if err := conn.SendJSON(pingEnvelope("we")); err != nil {
		t.Fatalf("SendJSON: %v", err)
	}

	select {
	case <-conn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the writer goroutine did not exit")
	}

	if got := conn.WriteError(); !errors.Is(got, writeErr) {
		t.Fatalf("WriteError = %v, want %v", got, writeErr)
	}

	err := conn.SendJSON(pingEnvelope("we2"))
	if err == nil {
		t.Fatal("expected an error after a write failure")
	}
	if got := codeOf(err); got != speech.CodeUnavailable {
		t.Fatalf("code = %q, want %q", got, speech.CodeUnavailable)
	}
}

func TestConnCloseIsIdempotent(t *testing.T) {
	base := runtime.NumGoroutine()

	local, peer := net.Pipe()
	defer peer.Close()
	conn := NewConn(local, 4)

	if err := conn.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	second := conn.Close()
	if second != nil {
		t.Fatalf("second Close = %v, want nil", second)
	}

	if err := conn.SendJSON(pingEnvelope("c")); err == nil {
		t.Fatal("expected an error after Close")
	} else if got := codeOf(err); got != speech.CodeUnavailable {
		t.Fatalf("code = %q, want %q", got, speech.CodeUnavailable)
	}
	if err := conn.SendAudio(AudioFrame{PCM: []byte{1, 2}}); err == nil {
		t.Fatal("expected an error after Close")
	} else if got := codeOf(err); got != speech.CodeUnavailable {
		t.Fatalf("code = %q, want %q", got, speech.CodeUnavailable)
	}

	if _, err := conn.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadFrame after Close: err = %v, want io.EOF", err)
	}

	select {
	case <-conn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the writer goroutine did not exit")
	}
	waitForGoroutines(t, base)
}

func TestConnSendCopiesPayload(t *testing.T) {
	conn, peer := newPipeConn(t, 4)

	pcm := []byte{0x11, 0x22, 0x33, 0x44}
	a := AudioFrame{SessionID: sessionIDFor(3), Seq: 5, StartSample: 6, PCM: pcm}
	if err := conn.SendAudio(a); err != nil {
		t.Fatalf("SendAudio: %v", err)
	}
	payload := []byte(`{"n":1}`)
	env := protocol.Envelope{V: protocol.Version, Type: protocol.CmdRuntimeCapabilities, RequestID: "copy", Payload: payload}
	if err := conn.SendJSON(env); err != nil {
		t.Fatalf("SendJSON: %v", err)
	}

	// Mutate the caller owned buffers after the frames were queued.
	for i := range pcm {
		pcm[i] = 0xff
	}
	for i := range payload {
		payload[i] = 'x'
	}

	f, err := ReadFrame(peer)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Kind != KindAudio {
		t.Fatalf("kind = %d, want %d", f.Kind, KindAudio)
	}
	wantPCM := []byte{0x11, 0x22, 0x33, 0x44}
	if !bytes.Equal(f.Audio.PCM, wantPCM) {
		t.Fatalf("pcm = %x, want %x", f.Audio.PCM, wantPCM)
	}
	if f.Audio.Seq != 5 || f.Audio.StartSample != 6 {
		t.Fatalf("audio header changed: seq = %d, start_sample = %d", f.Audio.Seq, f.Audio.StartSample)
	}

	f, err = ReadFrame(peer)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if f.Kind != KindJSON {
		t.Fatalf("kind = %d, want %d", f.Kind, KindJSON)
	}
	if !bytes.Contains(f.JSON, []byte(`{"n":1}`)) {
		t.Fatalf("json payload = %q, want the original payload", f.JSON)
	}
}

func TestConnReadFrameRejectsInvalidInput(t *testing.T) {
	raw := []byte{0, 0, 0, 2, 9, 0}
	local, peer := net.Pipe()
	defer peer.Close()
	conn := NewConn(local, 4)
	t.Cleanup(func() { conn.Close() })

	go func() {
		peer.Write(raw)
	}()

	_, err := conn.ReadFrame()
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := codeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("code = %q, want %q", got, speech.CodeUnsupported)
	}
}

// brokenRW is a ReadWriter whose writes always fail.
type brokenRW struct {
	err error
}

func (b *brokenRW) Read(p []byte) (int, error) { return 0, io.EOF }

func (b *brokenRW) Write(p []byte) (int, error) { return 0, b.err }

type observedWriteConn struct {
	net.Conn
	started chan struct{}
	once    sync.Once
}

func (c *observedWriteConn) Write(p []byte) (int, error) {
	c.once.Do(func() { close(c.started) })
	return c.Conn.Write(p)
}

func TestConnBudgetIncludesBlockedWriter(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	rw := &observedWriteConn{Conn: local, started: make(chan struct{})}
	conn := NewConn(rw, 1)
	defer conn.Close()
	audio := AudioFrame{PCM: []byte{1, 2}}
	if err := conn.SendAudio(audio); err != nil {
		t.Fatal(err)
	}
	select {
	case <-rw.started:
	case <-time.After(time.Second):
		t.Fatal("writer did not start")
	}
	if err := conn.SendAudio(audio); codeOf(err) != speech.CodeBackpressure {
		t.Fatalf("second audio: %v; want backpressure while first frame writes", err)
	}
}

func TestConnByteBudgetAndControlPriority(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	rw := &observedWriteConn{Conn: local, started: make(chan struct{})}
	c := NewConn(rw, 16)
	defer c.Close()
	pcm := make([]byte, MaxFrameBytes-1-AudioHeaderBytes)
	pcm = pcm[:len(pcm)&^1]
	for i := 0; i < 4; i++ {
		if err := c.SendAudio(AudioFrame{Seq: uint64(i + 1), PCM: pcm}); err != nil {
			t.Fatalf("audio %d: %v", i, err)
		}
		if i == 0 {
			select {
			case <-rw.started:
			case <-time.After(time.Second):
				t.Fatal("writer did not start")
			}
		}
	}
	if err := c.SendAudio(AudioFrame{PCM: []byte{0, 0}}); codeOf(err) != speech.CodeBackpressure {
		t.Fatalf("byte limit: %v", err)
	}
	done, err := c.SendHeartbeat(pingEnvelope("control"))
	if err != nil {
		t.Fatalf("heartbeat with full data budget: %v", err)
	}
	select {
	case <-done:
		t.Fatal("heartbeat acknowledged before write")
	default:
	}
	f, err := ReadFrame(peer)
	if err != nil || f.Kind != KindAudio || f.Audio.Seq != 1 {
		t.Fatalf("first frame: %+v %v", f, err)
	}
	f, err = ReadFrame(peer)
	if err != nil || f.Kind != KindJSON {
		t.Fatalf("second frame: %+v %v", f, err)
	}
	env, err := DecodeJSON(f)
	if err != nil || env.RequestID != "control" {
		t.Fatalf("control: %+v %v", env, err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("heartbeat write not confirmed")
	}
	for i := 2; i <= 4; i++ {
		f, err = ReadFrame(peer)
		if err != nil || f.Kind != KindAudio || f.Audio.Seq != uint64(i) {
			t.Fatalf("FIFO frame %d: %+v %v", i, f, err)
		}
	}
}

func TestConnCloseUnblocksAndRejectsQueuedHeartbeat(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	rw := &observedWriteConn{Conn: local, started: make(chan struct{})}
	c := NewConn(rw, 2)
	if err := c.SendAudio(AudioFrame{PCM: []byte{0, 0}}); err != nil {
		t.Fatal(err)
	}
	<-rw.started
	done, err := c.SendHeartbeat(pingEnvelope("queued"))
	if err != nil {
		t.Fatal(err)
	}
	closed := make(chan error, 1)
	go func() { closed <- c.Close() }()
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("close blocked")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("dropped heartbeat reported success")
		}
	case <-time.After(time.Second):
		t.Fatal("missing failure")
	}
	if err := c.SendAudio(AudioFrame{PCM: []byte{0, 0}}); codeOf(err) != speech.CodeUnavailable {
		t.Fatalf("send after close: %v", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.normalCount != 0 || c.controlCount != 0 || c.normalBytes != 0 || c.controlBytes != 0 {
		t.Fatal("queue retained budget after close")
	}
}

func TestConnControlDoesNotReorderSessionCommands(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	rw := &observedWriteConn{Conn: local, started: make(chan struct{})}
	c := NewConn(rw, 4)
	defer c.Close()
	audio := AudioFrame{PCM: []byte{0, 0}, Seq: 1}
	if err := c.SendAudio(audio); err != nil {
		t.Fatal(err)
	}
	<-rw.started
	finish, err := protocol.NewEnvelope(protocol.CmdSessionFinish, nil)
	if err != nil {
		t.Fatal(err)
	}
	finish.RequestID = "finish"
	cancel, err := protocol.NewEnvelope(protocol.CmdSessionCancel, nil)
	if err != nil {
		t.Fatal(err)
	}
	cancel.RequestID = "cancel"
	if err := c.SendJSON(finish); err != nil {
		t.Fatal(err)
	}
	if err := c.SendJSON(cancel); err != nil {
		t.Fatal(err)
	}
	pong, err := protocol.NewEnvelope(protocol.CmdPong, nil)
	if err != nil {
		t.Fatal(err)
	}
	pong.RequestID = "pong"
	if err := c.SendJSON(pong); err != nil {
		t.Fatal(err)
	}
	f, err := ReadFrame(peer)
	if err != nil || f.Kind != KindAudio {
		t.Fatalf("first: %+v %v", f, err)
	}
	for _, id := range []string{"pong", "finish", "cancel"} {
		f, err = ReadFrame(peer)
		if err != nil {
			t.Fatal(err)
		}
		env, err := DecodeJSON(f)
		if err != nil || env.RequestID != id {
			t.Fatalf("expected %s, got %+v %v", id, env, err)
		}
	}
}

func TestConnConcurrentCloseAndSend(t *testing.T) {
	local, peer := net.Pipe()
	defer peer.Close()
	c := NewConn(local, 8)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				err := c.SendAudio(AudioFrame{PCM: []byte{0, 0}})
				if err != nil && codeOf(err) != speech.CodeBackpressure && codeOf(err) != speech.CodeUnavailable {
					t.Errorf("send: %v", err)
					return
				}
			}
		}()
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if err := c.SendJSON(pingEnvelope("after-close")); codeOf(err) != speech.CodeUnavailable {
		t.Fatalf("send after close: %v", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.normalCount != 0 || c.controlCount != 0 || c.normalBytes != 0 || c.controlBytes != 0 {
		t.Fatal("reservations retained after close")
	}
}
