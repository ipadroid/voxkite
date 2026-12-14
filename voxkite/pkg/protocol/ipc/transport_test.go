package ipc

import (
	"bytes"
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// A transport connection must be closable, otherwise the framing cannot
// release the underlying connection and a blocked write would hang the
// shutdown of the worker.
var _ io.ReadWriteCloser = (PeerConn)(nil)

// The stdio transport is available on every platform.
var _ Transport = (*StdioTransport)(nil)

// TestStdioTransportCarriesFrames checks that the standard input and the
// standard output carry the frames of the wire contract.
func TestStdioTransportCarriesFrames(t *testing.T) {
	env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
	if err != nil {
		t.Fatalf("cannot build the envelope: %v", err)
	}
	env.RequestID = "req-1"

	var in bytes.Buffer
	if err := WriteJSONFrame(&in, env); err != nil {
		t.Fatalf("cannot build the frame: %v", err)
	}

	var out bytes.Buffer
	transport := NewStdioTransport(StdioTransportOptions{
		In:  &in,
		Out: &out,
	})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	conn, err := listener.Accept(context.Background())
	if err != nil {
		t.Fatalf("cannot accept: %v", err)
	}

	frame, err := ReadFrame(conn)
	if err != nil {
		t.Fatalf("cannot read the frame: %v", err)
	}
	got, err := DecodeJSON(frame)
	if err != nil {
		t.Fatalf("cannot decode the frame: %v", err)
	}
	if got.RequestID != "req-1" {
		t.Fatalf("the frame holds the request id %q, want %q", got.RequestID, "req-1")
	}

	answer, err := protocol.NewEnvelope(protocol.CmdPong, nil)
	if err != nil {
		t.Fatalf("cannot build the envelope: %v", err)
	}
	answer.RequestID = "req-2"
	if err := WriteJSONFrame(conn, answer); err != nil {
		t.Fatalf("cannot write the frame: %v", err)
	}
	written, err := ReadFrame(bytes.NewReader(out.Bytes()))
	if err != nil {
		t.Fatalf("cannot read the written frame: %v", err)
	}
	writtenEnvelope, err := DecodeJSON(written)
	if err != nil {
		t.Fatalf("cannot decode the written frame: %v", err)
	}
	if writtenEnvelope.RequestID != "req-2" {
		t.Fatalf("the written frame holds the request id %q, want %q",
			writtenEnvelope.RequestID, "req-2")
	}
}

// TestStdioTransportReportsItsOwnPeer checks the peer of the standard
// input and the standard output.
func TestStdioTransportReportsItsOwnPeer(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{
		In:  bytes.NewReader(nil),
		Out: io.Discard,
	})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	conn, err := listener.Accept(context.Background())
	if err != nil {
		t.Fatalf("cannot accept: %v", err)
	}
	peer, err := conn.Peer()
	if err != nil {
		t.Fatalf("cannot read the peer: %v", err)
	}
	if peer.UID != os.Getuid() {
		t.Fatalf("the peer holds the user id %d, want %d", peer.UID, os.Getuid())
	}
	if peer.PID != os.Getpid() {
		t.Fatalf("the peer holds the process id %d, want %d", peer.PID, os.Getpid())
	}
}

// TestStdioTransportCannotDial checks that the standard input and the
// standard output have no client side.
func TestStdioTransportCannotDial(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{})
	if _, err := transport.Dial(context.Background()); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("the dial returned %v, want an UNSUPPORTED error", err)
	}
}

// TestStdioConnCloseIsIdempotent checks that the connection of the standard
// input can be closed more than once.
func TestStdioConnCloseIsIdempotent(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{
		In:  bytes.NewReader(nil),
		Out: io.Discard,
	})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	conn, err := listener.Accept(context.Background())
	if err != nil {
		t.Fatalf("cannot accept: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("cannot close the connection: %v", err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("cannot close the connection twice: %v", err)
	}
	if _, err := conn.Write([]byte("x")); err != io.ErrClosedPipe {
		t.Fatalf("the write returned %v, want a closed pipe error", err)
	}
	if _, err := conn.Read(make([]byte, 1)); err != io.ErrClosedPipe {
		t.Fatalf("the read returned %v, want a closed pipe error", err)
	}
}

// TestStdioListenerAcceptsOnlyOneConnection checks that the standard input
// carries a single connection.
func TestStdioListenerAcceptsOnlyOneConnection(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{
		In:  bytes.NewReader(nil),
		Out: io.Discard,
	})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	if _, err := listener.Accept(context.Background()); err != nil {
		t.Fatalf("cannot accept: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err = listener.Accept(ctx)
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("the accept returned %v, want a CANCELED error", err)
	}
}

// TestStdioListenerAddr checks the address of the standard input.
func TestStdioListenerAddr(t *testing.T) {
	transport := NewStdioTransport(StdioTransportOptions{})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()
	if listener.Addr() != "stdio" {
		t.Fatalf("the listener holds the address %q, want %q", listener.Addr(), "stdio")
	}
}

// TestTransportContextError checks the mapping of a context error.
func TestTransportContextError(t *testing.T) {
	if speech.CodeOf(transportContextError(context.Canceled)) != speech.CodeCanceled {
		t.Fatal("a cancelled context is not mapped to CANCELED")
	}
	if speech.CodeOf(transportContextError(context.DeadlineExceeded)) != speech.CodeDeadlineExceeded {
		t.Fatal("an expired deadline is not mapped to DEADLINE_EXCEEDED")
	}
	if speech.CodeOf(transportContextError(io.ErrUnexpectedEOF)) != speech.CodeInternal {
		t.Fatal("an unknown error is not mapped to INTERNAL")
	}
}
