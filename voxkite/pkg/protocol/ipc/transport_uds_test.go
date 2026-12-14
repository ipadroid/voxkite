//go:build unix

package ipc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The Unix domain socket transport implements the transport contract.
var _ Transport = (*UDSTransport)(nil)

// udsTestTransport creates a transport whose socket lives in a short
// directory.
func udsTestTransport(t *testing.T, opts UDSTransportOptions) *UDSTransport {
	t.Helper()
	if opts.Directory == "" {
		dir, err := os.MkdirTemp("", "vx")
		if err != nil {
			t.Fatalf("cannot create the socket directory: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		opts.Directory = dir
	}
	transport, err := NewUDSTransport(opts)
	if err != nil {
		t.Fatalf("cannot create the transport: %v", err)
	}
	return transport
}

const udsTestTimeout = 2 * time.Second

// udsTestDeadline bounds socket I/O, including the framing writer goroutine.
func udsTestDeadline(conn PeerConn) error {
	socket, ok := conn.(*udsConn)
	if !ok {
		return fmt.Errorf("unexpected connection type %T", conn)
	}
	return socket.SetDeadline(time.Now().Add(udsTestTimeout))
}

type udsAcceptResult struct {
	conn PeerConn
	err  error
}

// udsTestAccept starts one accept and guarantees that it is stopped and joined.
func udsTestAccept(t *testing.T, listener Listener) chan udsAcceptResult {
	t.Helper()
	results := make(chan udsAcceptResult, 1)
	go func() {
		conn, err := listener.Accept(context.Background())
		results <- udsAcceptResult{conn: conn, err: err}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		select {
		case result := <-results:
			if result.conn != nil {
				_ = result.conn.Close()
			}
		case <-time.After(udsTestTimeout):
			t.Error("accept did not stop after listener close")
		}
	})
	return results
}

// udsReadFrame reports an early peer failure when a read fails, and preserves
// the completion result for cleanup to join the peer.
func udsReadFrame(framed *Conn, done chan error) (Frame, error) {
	frame, err := framed.ReadFrame()
	if err == nil {
		return frame, nil
	}
	select {
	case peerErr := <-done:
		done <- peerErr
		if peerErr != nil {
			return frame, fmt.Errorf("read frame: %w; peer: %w", err, peerErr)
		}
		return frame, err
	case <-time.After(udsTestTimeout):
		return frame, fmt.Errorf("read frame: %w; peer did not finish", err)
	}
}

// TestUDSTransportListensAndDials checks the round trip over a Unix domain
// socket and the credential of the peer.
func TestUDSTransportListensAndDials(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	results := udsTestAccept(t, listener)

	client, err := transport.Dial(context.Background())
	if err != nil {
		t.Fatalf("cannot dial: %v", err)
	}
	defer client.Close()

	var result udsAcceptResult
	select {
	case result = <-results:
		results <- result
	case <-time.After(udsTestTimeout):
		t.Fatal("accept did not return")
	}
	if result.err != nil {
		t.Fatalf("cannot accept: %v", result.err)
	}
	if err := udsTestDeadline(client); err != nil {
		t.Fatal(err)
	}
	if err := udsTestDeadline(result.conn); err != nil {
		t.Fatal(err)
	}

	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatalf("cannot write: %v", err)
	}
	buf := make([]byte, 4)
	if _, err := io.ReadFull(result.conn, buf); err != nil {
		t.Fatalf("cannot read: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("the peer read %q, want %q", buf, "ping")
	}

	peer, err := client.Peer()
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

// TestUDSSocketPermissions checks the mode of the socket file and the mode of
// the directory that holds it.
func TestUDSSocketPermissions(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	socketInfo, err := os.Stat(transport.SocketPath())
	if err != nil {
		t.Fatalf("cannot stat the socket: %v", err)
	}
	if socketInfo.Mode().Perm() != DefaultUDSSocketMode {
		t.Fatalf("the socket holds the mode %o, want %o", socketInfo.Mode().Perm(), DefaultUDSSocketMode)
	}
	dirInfo, err := os.Stat(transport.Directory())
	if err != nil {
		t.Fatalf("cannot stat the socket directory: %v", err)
	}
	if dirInfo.Mode().Perm() != DefaultUDSDirectoryMode {
		t.Fatalf("the socket directory holds the mode %o, want %o",
			dirInfo.Mode().Perm(), DefaultUDSDirectoryMode)
	}
}

// TestUDSTransportRefusesOtherUserOnTheServer checks that a connection of
// another user is closed at once.
func TestUDSTransportRefusesOtherUserOnTheServer(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{ExpectedUID: os.Getuid() + 1})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	results := udsTestAccept(t, listener)

	// A raw client bypasses the check of the transport.
	raw, err := net.DialTimeout("unix", transport.SocketPath(), udsTestTimeout)
	if err != nil {
		t.Fatalf("cannot connect to the socket: %v", err)
	}
	defer raw.Close()
	if err := raw.SetDeadline(time.Now().Add(udsTestTimeout)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1)
	if _, err := raw.Read(buf); err == nil {
		t.Fatal("the connection of the other user was not closed")
	} else if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
		t.Fatalf("waiting for rejection: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-results:
		results <- result
		if result.conn != nil {
			t.Fatal("rejected peer was accepted")
		}
		if result.err == nil {
			t.Fatal("accept returned no error after listener close")
		}
	case <-time.After(udsTestTimeout):
		t.Fatal("accept did not stop")
	}
	uds, ok := listener.(*udsListener)
	if !ok {
		t.Fatalf("the listener has the type %T, want a udsListener", listener)
	}
	if uds.Rejected() != 1 {
		t.Fatalf("the listener refused %d connections, want 1", uds.Rejected())
	}
}

// TestUDSTransportRefusesOtherUserOnTheClient checks that a socket of
// another user is refused.
func TestUDSTransportRefusesOtherUserOnTheClient(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	other := udsTestTransport(t, UDSTransportOptions{
		SocketPath:  transport.SocketPath(),
		ExpectedUID: os.Getuid() + 1,
	})
	conn, err := other.Dial(context.Background())
	if err == nil {
		conn.Close()
		t.Fatal("the dial of the other user was not refused")
	}
	if speech.CodeOf(err) != speech.CodeForbidden {
		t.Fatalf("the dial returned %v, want a FORBIDDEN error", err)
	}
}

// TestUDSTransportFallsBackOnLongPath checks that a path that does not fit
// into a socket address is moved into a short directory without truncating
// the file name.
func TestUDSTransportFallsBackOnLongPath(t *testing.T) {
	long := filepath.Join(os.TempDir(), strings.Repeat("d", 200), "worker.sock")
	transport, err := NewUDSTransport(UDSTransportOptions{SocketPath: long})
	if err != nil {
		t.Fatalf("cannot create the transport: %v", err)
	}
	if len(transport.SocketPath()) >= maxSunPathBytes {
		t.Fatalf("the socket path holds %d bytes, want less than %d",
			len(transport.SocketPath()), maxSunPathBytes)
	}
	if filepath.Base(transport.SocketPath()) != "worker.sock" {
		t.Fatalf("the socket path holds the name %q, want %q",
			filepath.Base(transport.SocketPath()), "worker.sock")
	}
	if transport.Directory() != udsFallbackDirectory() {
		t.Fatalf("the socket directory is %q, want %q", transport.Directory(), udsFallbackDirectory())
	}
}

// TestUDSTransportRefusesUnsatisfiablePath checks that a path that does not
// fit into a socket address even after the fallback is refused.
func TestUDSTransportRefusesUnsatisfiablePath(t *testing.T) {
	long := filepath.Join(os.TempDir(), strings.Repeat("d", 100), strings.Repeat("e", 200))
	_, err := NewUDSTransport(UDSTransportOptions{SocketPath: long})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the constructor returned %v, want an INVALID_ARGUMENT error", err)
	}
}

// TestUDSTransportRefusesALiveSocket checks that a socket that a live server
// serves is not taken over.
func TestUDSTransportRefusesALiveSocket(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	second := udsTestTransport(t, UDSTransportOptions{SocketPath: transport.SocketPath()})
	if _, err := second.Listen(context.Background()); err == nil {
		t.Fatal("the second listener took the socket of the first one")
	}
}

// TestUDSTransportAcceptStopsOnCanceledContext checks that a cancelled
// context ends the wait for a connection.
func TestUDSTransportAcceptStopsOnCanceledContext(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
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

// TestUDSTransportDialRefusesAMissingSocket checks the error of a socket that
// no server serves.
func TestUDSTransportDialRefusesAMissingSocket(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
	if _, err := transport.Dial(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("the dial returned %v, want an UNAVAILABLE error", err)
	}
}

// TestUDSTransportCarriesFrames checks that the frames of the wire contract
// run over a Unix domain socket.
func TestUDSTransportCarriesFrames(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	defer listener.Close()

	serverDone := make(chan error, 1)
	go func() {
		serverDone <- func() error {
			conn, err := listener.Accept(context.Background())
			if err != nil {
				return err
			}
			if err := udsTestDeadline(conn); err != nil {
				_ = conn.Close()
				return err
			}
			framed := NewConn(conn, 0)
			defer framed.Close()
			env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
			if err != nil {
				return err
			}
			env.RequestID = "server-1"
			if err := framed.SendJSON(env); err != nil {
				return err
			}
			frame, err := framed.ReadFrame()
			if err != nil {
				return err
			}
			got, err := DecodeJSON(frame)
			if err != nil {
				return err
			}
			if got.RequestID != "client-1" {
				return speech.NewError(speech.CodeInternal, "the server read the request id %q, want %q", got.RequestID, "client-1")
			}
			return nil
		}()
	}()

	t.Cleanup(func() {
		_ = listener.Close()
		select {
		case <-serverDone:
		case <-time.After(udsTestTimeout):
			t.Error("frame server did not stop")
		}
	})
	client, err := transport.Dial(context.Background())
	if err != nil {
		t.Fatalf("cannot dial: %v", err)
	}
	if err := udsTestDeadline(client); err != nil {
		_ = client.Close()
		t.Fatal(err)
	}
	framed := NewConn(client, 0)
	defer framed.Close()

	frame, err := udsReadFrame(framed, serverDone)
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
	// The reply acknowledges that the server's queued frame was read before close.
	env, err := protocol.NewEnvelope(protocol.CmdPing, nil)
	if err != nil {
		t.Fatalf("cannot build the envelope: %v", err)
	}
	env.RequestID = "client-1"
	if err := framed.SendJSON(env); err != nil {
		t.Fatalf("cannot send the frame: %v", err)
	}
	select {
	case err := <-serverDone:
		serverDone <- err
		if err != nil {
			t.Fatalf("the server failed: %v", err)
		}
	case <-time.After(udsTestTimeout):
		t.Fatal("frame server did not finish")
	}
}

// TestUDSTransportRemovesTheSocketOnClose checks that the socket file is
// removed when the listener is closed.
func TestUDSTransportRemovesTheSocketOnClose(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatalf("cannot listen: %v", err)
	}
	if _, err := os.Stat(transport.SocketPath()); err != nil {
		t.Fatalf("the socket does not exist: %v", err)
	}
	if err := listener.Close(); err != nil {
		t.Fatalf("cannot close the listener: %v", err)
	}
	if _, err := os.Stat(transport.SocketPath()); err == nil {
		t.Fatal("the socket file survived the close of the listener")
	}
}

// TestUDSEarlyPeerFailure verifies that an early server error closes the socket
// and reaches the client without waiting for the I/O deadline.
func TestUDSEarlyPeerFailure(t *testing.T) {
	transport := udsTestTransport(t, UDSTransportOptions{})
	listener, err := transport.Listen(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("injected server failure before frame")
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept(context.Background())
		if err != nil {
			done <- err
			return
		}
		if err := conn.Close(); err != nil {
			done <- err
			return
		}
		done <- want
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		select {
		case <-done:
		case <-time.After(udsTestTimeout):
			t.Error("server did not stop")
		}
	})
	client, err := transport.Dial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := udsTestDeadline(client); err != nil {
		_ = client.Close()
		t.Fatal(err)
	}
	framed := NewConn(client, 0)
	defer framed.Close()
	_, err = udsReadFrame(framed, done)
	if !errors.Is(err, want) {
		t.Fatalf("read error = %v, want injected peer failure", err)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		t.Fatalf("read waited for deadline: %v", err)
	}
	select {
	case err := <-done:
		done <- err
		if !errors.Is(err, want) {
			t.Fatalf("server error = %v, want %v", err, want)
		}
	case <-time.After(udsTestTimeout):
		t.Fatal("server failure was not reported")
	}
}
