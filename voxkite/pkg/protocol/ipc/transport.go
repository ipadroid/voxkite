package ipc

import (
	"context"
	"errors"
	"io"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// PeerInfo describes the peer of a transport connection.
//
// The user id is the local user id of the peer process on unix and the local
// identifier (RID) of the user on Windows. It is -1 when the platform does
// not report it.
type PeerInfo struct {
	// UID is the user id of the peer process.
	UID int
	// PID is the process id of the peer process. It is 0 when the platform
	// does not report it.
	//
	// The value describes the peer of a connected socket, which is what every
	// transport of this package hands out. On macOS the value comes from the
	// LOCAL_PEERPID socket option, which reports the process that created the
	// pair on a socket pair instead of the peer (measured in G00C-3,
	// evidence/G00C-3.md). Access decisions must rest on UID, never on PID.
	PID int
}

// PeerConn is one connection of a transport.
//
// A PeerConn is an io.ReadWriteCloser, so it can be handed to NewConn. The
// framing closes the underlying connection when the framing connection is
// closed, so a transport must never return a connection that cannot be
// closed.
type PeerConn interface {
	io.ReadWriteCloser
	// Peer returns the credentials of the peer of the connection.
	Peer() (PeerInfo, error)
}

// Listener accepts the connections of a transport.
type Listener interface {
	// Accept waits for the next connection of the peer.
	//
	// A cancelled context ends the wait with a CANCELED error.
	Accept(ctx context.Context) (PeerConn, error)
	// Addr returns the address the listener listens on.
	Addr() string
	// Close stops the listener and releases its resources. It is
	// idempotent.
	Close() error
}

// Transport creates the two endpoints of a worker connection.
//
// The three transports of the wire contract are a Unix domain socket (uds),
// a Windows named pipe (namedpipe) and the inherited standard input and
// output (stdio). The framing is the same for all of them.
type Transport interface {
	// Listen creates the worker side of the transport.
	Listen(ctx context.Context) (Listener, error)
	// Dial creates the supervisor side of the transport.
	Dial(ctx context.Context) (PeerConn, error)
}

// transportContextError maps a context error to the typed error of the
// contract.
func transportContextError(err error) error {
	switch {
	case errors.Is(err, context.Canceled):
		return speech.NewError(speech.CodeCanceled, "the operation was canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return speech.NewError(speech.CodeDeadlineExceeded, "the operation timed out")
	default:
		return speech.WrapError(speech.CodeInternal, err, "the operation failed")
	}
}
