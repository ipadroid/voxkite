package ipc

import (
	"context"
	"io"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The named pipe transport implements the transport contract.
var _ Transport = (*NamedPipeTransport)(nil)

// TestNamedPipeTransport checks the named pipe transport.
//
// The named pipe transport only works on Windows. On every other platform
// the test is skipped and does not count towards the acceptance of the
// transport.
func TestNamedPipeTransport(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the named pipe transport requires Windows, this platform is " + runtime.GOOS)
	}

	transport, err := NewNamedPipeTransport(NamedPipeTransportOptions{})
	if err != nil {
		t.Fatalf("cannot create the transport: %v", err)
	}
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	type accepted struct {
		conn PeerConn
		err  error
	}
	results := make(chan accepted, 1)
	go func() {
		conn, err := listener.Accept(context.Background())
		results <- accepted{conn: conn, err: err}
	}()

	client, err := transport.Dial(context.Background())
	if err != nil {
		t.Fatalf("cannot dial: %v", err)
	}
	defer client.Close()

	result := <-results
	if result.err != nil {
		t.Fatalf("cannot accept: %v", result.err)
	}
	defer result.conn.Close()

	env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
	if err != nil {
		t.Fatalf("cannot build the envelope: %v", err)
	}
	env.RequestID = "req-1"
	if err := WriteJSONFrame(client, env); err != nil {
		t.Fatalf("cannot write the frame: %v", err)
	}
	frame, err := ReadFrame(result.conn)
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

	peer, err := client.Peer()
	if err != nil {
		t.Fatalf("cannot read the peer: %v", err)
	}
	if peer.PID == 0 {
		t.Fatal("the peer does not report a process id")
	}
}

// TestNamedPipeTransportIsUnavailable checks that the named pipe transport
// reports that it is unavailable on a platform without named pipes.
func TestNamedPipeTransportIsUnavailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the named pipe transport is available on Windows")
	}
	if _, err := NewNamedPipeTransport(NamedPipeTransportOptions{}); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("the constructor returned %v, want an UNSUPPORTED error", err)
	}
}

// TestNamedPipeTransportCarriesFrames checks that the frames of the wire
// contract run over a named pipe.
func TestNamedPipeTransportCarriesFrames(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the named pipe transport requires Windows, this platform is " + runtime.GOOS)
	}

	transport, err := NewNamedPipeTransport(NamedPipeTransportOptions{})
	if err != nil {
		t.Fatalf("cannot create the transport: %v", err)
	}
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	serverDone := make(chan error, 1)
	go func() {
		conn, err := listener.Accept(context.Background())
		if err != nil {
			serverDone <- err
			return
		}
		framed := NewConn(conn, 0)
		defer framed.Close()

		env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
		if err != nil {
			serverDone <- err
			return
		}
		env.RequestID = "server-1"
		if err := framed.SendJSON(env); err != nil {
			serverDone <- err
			return
		}
		frame, err := framed.ReadFrame()
		if err != nil {
			serverDone <- err
			return
		}
		got, err := DecodeJSON(frame)
		if err != nil {
			serverDone <- err
			return
		}
		if got.RequestID != "client-1" {
			serverDone <- speech.NewError(speech.CodeInternal,
				"the server read the request id %q, want %q", got.RequestID, "client-1")
			return
		}
		serverDone <- nil
	}()

	client, err := transport.Dial(context.Background())
	if err != nil {
		t.Fatalf("cannot dial: %v", err)
	}
	framed := NewConn(client, 0)
	defer framed.Close()

	env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
	if err != nil {
		t.Fatalf("cannot build the envelope: %v", err)
	}
	env.RequestID = "client-1"
	if err := framed.SendJSON(env); err != nil {
		t.Fatalf("cannot send the frame: %v", err)
	}
	frame, err := framed.ReadFrame()
	if err != nil {
		t.Fatalf("cannot read the frame: %v", err)
	}
	got, err := DecodeJSON(frame)
	if err != nil {
		t.Fatalf("cannot decode the frame: %v", err)
	}
	if got.RequestID != "server-1" {
		t.Fatalf("the client read the request id %q, want %q", got.RequestID, "server-1")
	}
	if err := <-serverDone; err != nil {
		t.Fatalf("the server failed: %v", err)
	}
}

// TestNamedPipeListenerAcceptStopsOnCanceledContext checks that a cancelled
// context ends the wait for a client.
func TestNamedPipeListenerAcceptStopsOnCanceledContext(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the named pipe transport requires Windows, this platform is " + runtime.GOOS)
	}
	transport, err := NewNamedPipeTransport(NamedPipeTransportOptions{})
	if err != nil {
		t.Fatalf("cannot create the transport: %v", err)
	}
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := listener.Accept(ctx); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("the accept returned %v, want a CANCELED error", err)
	}
}

// TestNamedPipeConnCloseIsIdempotent checks that the connection of a named
// pipe can be closed more than once.
func TestNamedPipeConnCloseIsIdempotent(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the named pipe transport requires Windows, this platform is " + runtime.GOOS)
	}
	transport, err := NewNamedPipeTransport(NamedPipeTransportOptions{})
	if err != nil {
		t.Fatalf("cannot create the transport: %v", err)
	}
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	go func() {
		_, _ = listener.Accept(context.Background())
	}()
	client, err := transport.Dial(context.Background())
	if err != nil {
		t.Fatalf("cannot dial: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("cannot close the connection: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("cannot close the connection twice: %v", err)
	}
	if _, err := client.Write([]byte("x")); err != io.ErrClosedPipe {
		t.Fatalf("the write returned %v, want a closed pipe error", err)
	}
}

// TestNamedPipeUsesTheProcessOfTheClient checks that the client of a named
// pipe is the current process.
func TestNamedPipeUsesTheProcessOfTheClient(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("the named pipe transport requires Windows, this platform is " + runtime.GOOS)
	}
	transport, err := NewNamedPipeTransport(NamedPipeTransportOptions{})
	if err != nil {
		t.Fatalf("cannot create the transport: %v", err)
	}
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	go func() {
		_, _ = listener.Accept(context.Background())
	}()
	client, err := transport.Dial(context.Background())
	if err != nil {
		t.Fatalf("cannot dial: %v", err)
	}
	defer client.Close()

	peer, err := client.Peer()
	if err != nil {
		t.Fatalf("cannot read the peer: %v", err)
	}
	if peer.PID != os.Getpid() {
		t.Fatalf("the peer holds the process id %d, want %d", peer.PID, os.Getpid())
	}
	time.Sleep(10 * time.Millisecond)
}
