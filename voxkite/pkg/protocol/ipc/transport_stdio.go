package ipc

import (
	"context"
	"io"
	"os"
	"sync/atomic"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// StdioTransportOptions configures a StdioTransport.
type StdioTransportOptions struct {
	// In is the reader of the transport. A nil reader selects os.Stdin.
	In io.Reader
	// Out is the writer of the transport. A nil writer selects os.Stdout.
	Out io.Writer
}

// StdioTransport carries worker traffic over the inherited standard input
// and the inherited standard output of the process.
//
// The transport is meant for development and tests only; it is not a
// production default. The standard output of a worker belongs to the frame
// protocol, so the native libraries of a worker must redirect their own
// output to the standard error.
type StdioTransport struct {
	in  io.Reader
	out io.Writer
}

// NewStdioTransport creates a transport over the standard input and the
// standard output of the process.
func NewStdioTransport(opts StdioTransportOptions) *StdioTransport {
	in := opts.In
	if in == nil {
		in = os.Stdin
	}
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	return &StdioTransport{in: in, out: out}
}

// Listen returns the listener of the standard input and the standard output.
//
// The standard input carries a single connection, so the listener hands it
// out once and then waits for a cancelled context.
func (t *StdioTransport) Listen(ctx context.Context) (Listener, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, transportContextError(err)
	}
	return &stdioListener{conn: &stdioConn{in: t.in, out: t.out}}, nil
}

// Dial always fails.
//
// The standard input and the standard output of the current process are not
// a connection to a peer, so the supervisor side of the transport does not
// exist.
func (t *StdioTransport) Dial(ctx context.Context) (PeerConn, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"the stdio transport cannot dial, it only serves the inherited standard input")
}

// stdioListener hands out the single connection of the standard input.
type stdioListener struct {
	conn PeerConn
	// accepted records that the connection was handed out.
	accepted atomic.Bool
}

// Accept returns the connection of the standard input.
//
// The second call waits for a cancelled context and then fails.
func (l *stdioListener) Accept(ctx context.Context) (PeerConn, error) {
	if l.accepted.CompareAndSwap(false, true) {
		return l.conn, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	<-ctx.Done()
	return nil, transportContextError(ctx.Err())
}

// Addr returns the name of the transport.
func (l *stdioListener) Addr() string {
	return "stdio"
}

// Close closes the connection of the standard input.
//
// The standard input and the standard output of the process stay open, so
// the logs of the process are not lost.
func (l *stdioListener) Close() error {
	return l.conn.Close()
}

// stdioConn is the connection of the standard input and the standard output.
type stdioConn struct {
	in  io.Reader
	out io.Writer
	// closed records that the connection was closed.
	closed atomic.Bool
}

// Read reads from the standard input.
func (c *stdioConn) Read(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return c.in.Read(p)
}

// Write writes to the standard output.
func (c *stdioConn) Write(p []byte) (int, error) {
	if c.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	return c.out.Write(p)
}

// Close closes the connection.
//
// The standard input and the standard output of the process stay open.
func (c *stdioConn) Close() error {
	c.closed.Store(true)
	return nil
}

// Peer returns the credentials of the process itself.
func (c *stdioConn) Peer() (PeerInfo, error) {
	return PeerInfo{UID: os.Getuid(), PID: os.Getpid()}, nil
}
