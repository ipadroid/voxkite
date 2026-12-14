//go:build unix

package ipc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Defaults of the Unix domain socket transport.
const (
	// DefaultUDSDirectoryMode is the mode of the directory that holds the
	// socket file.
	DefaultUDSDirectoryMode fs.FileMode = 0o700
	// DefaultUDSSocketMode is the mode of the socket file.
	DefaultUDSSocketMode fs.FileMode = 0o600
)

// udsSocketNameBytes is the number of random bytes of a generated socket
// file name.
const udsSocketNameBytes = 12

// udsAcceptPoll is the interval between two attempts to accept a connection.
// The interval lets a cancelled context end the wait.
const udsAcceptPoll = 100 * time.Millisecond

// udsDialTimeout is the timeout of the probe that decides whether a socket
// file belongs to a live server.
const udsDialTimeout = 200 * time.Millisecond

// UDSTransportOptions configures a UDSTransport.
type UDSTransportOptions struct {
	// SocketPath is the path of the socket file. An empty path selects a
	// generated path in the runtime directory.
	//
	// A path that does not fit into the socket address of the platform is
	// moved into a short fallback directory. The file name is never
	// truncated.
	SocketPath string
	// Directory is the directory that holds the socket file. It is only
	// used when SocketPath is empty. An empty directory selects the
	// runtime directory of the platform.
	Directory string
	// ExpectedUID is the user id a peer must have. Zero selects the user
	// of the current process.
	ExpectedUID int
	// AllowOtherUsers accepts a peer whose user differs from ExpectedUID.
	// It is false by default.
	AllowOtherUsers bool
}

// UDSTransport carries worker traffic over a Unix domain socket.
//
// The socket file lives in a directory of mode 0700 that belongs to the
// current user and the socket file itself has mode 0600. A connection whose
// peer is not the expected user is closed at once.
type UDSTransport struct {
	socketPath      string
	directory       string
	expectedUID     int
	allowOtherUsers bool
}

// NewUDSTransport creates a Unix domain socket transport.
//
// The path of the socket file is resolved when the transport is created, so
// a caller can read it before it listens. A path that does not fit into the
// socket address of the platform is moved into a short fallback directory.
//
// An empty expected user id selects the user of the current process.
func NewUDSTransport(opts UDSTransportOptions) (*UDSTransport, error) {
	expected := opts.ExpectedUID
	if expected == 0 {
		expected = os.Getuid()
	}
	path, dir, err := udsResolvePath(opts)
	if err != nil {
		return nil, err
	}
	return &UDSTransport{
		socketPath:      path,
		directory:       dir,
		expectedUID:     expected,
		allowOtherUsers: opts.AllowOtherUsers,
	}, nil
}

// SocketPath returns the resolved path of the socket file.
func (t *UDSTransport) SocketPath() string {
	return t.socketPath
}

// Directory returns the directory that holds the socket file.
func (t *UDSTransport) Directory() string {
	return t.directory
}

// Listen creates the worker side of the transport.
//
// The directory of the socket file is created with mode 0700 and the socket
// file with mode 0600. A stale socket file is removed, a socket file that a
// live server still serves is refused.
func (t *UDSTransport) Listen(ctx context.Context) (Listener, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, transportContextError(err)
	}
	if !peerCredentialsSupported {
		return nil, speech.NewError(speech.CodeUnsupported,
			"the platform does not report the credentials of a socket peer")
	}
	if err := udsEnsureDirectory(t.directory); err != nil {
		return nil, err
	}
	if err := udsRemoveStaleSocket(t.socketPath); err != nil {
		return nil, err
	}
	ln, err := net.Listen("unix", t.socketPath)
	if err != nil {
		return nil, speech.WrapError(speech.CodeUnavailable, err, "cannot listen on the socket")
	}
	if err := os.Chmod(t.socketPath, DefaultUDSSocketMode); err != nil {
		ln.Close()
		return nil, speech.WrapError(speech.CodeInternal, err, "cannot set the mode of the socket")
	}
	unixListener, ok := ln.(*net.UnixListener)
	if !ok {
		ln.Close()
		return nil, speech.NewError(speech.CodeInternal, "the socket listener has an unexpected type")
	}
	return &udsListener{UnixListener: unixListener, transport: t}, nil
}

// Dial creates the supervisor side of the transport.
//
// The credentials of the server are checked, so a socket that belongs to
// another user is refused.
func (t *UDSTransport) Dial(ctx context.Context) (PeerConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, transportContextError(err)
	}
	if !peerCredentialsSupported {
		return nil, speech.NewError(speech.CodeUnsupported,
			"the platform does not report the credentials of a socket peer")
	}
	dialer := net.Dialer{}
	raw, err := dialer.DialContext(ctx, "unix", t.socketPath)
	if err != nil {
		return nil, speech.WrapError(speech.CodeUnavailable, err, "cannot connect to the socket")
	}
	unixConn, ok := raw.(*net.UnixConn)
	if !ok {
		raw.Close()
		return nil, speech.NewError(speech.CodeInternal, "the socket connection has an unexpected type")
	}
	peer, err := peerCredential(unixConn)
	if err != nil {
		unixConn.Close()
		return nil, err
	}
	if !t.allowedPeer(peer) {
		unixConn.Close()
		return nil, speech.NewError(speech.CodeForbidden,
			"the socket %q is served by the user %d, want the user %d",
			t.socketPath, peer.UID, t.expectedUID)
	}
	return &udsConn{UnixConn: unixConn, peer: peer}, nil
}

// allowedPeer reports whether a peer may use the transport.
func (t *UDSTransport) allowedPeer(peer PeerInfo) bool {
	if t.allowOtherUsers {
		return true
	}
	if peer.UID < 0 {
		return false
	}
	return peer.UID == t.expectedUID
}

// udsListener accepts the connections of a Unix domain socket.
type udsListener struct {
	*net.UnixListener
	transport *UDSTransport
	// rejected counts the connections that were closed because their peer
	// was not allowed.
	rejected atomic.Int64
}

// Accept waits for the next connection.
//
// A connection whose peer is not the expected user is closed at once and
// does not reach the caller. The number of refused connections is available
// through Rejected.
func (l *udsListener) Accept(ctx context.Context) (PeerConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, transportContextError(err)
		}
		_ = l.UnixListener.SetDeadline(time.Now().Add(udsAcceptPoll))
		raw, err := l.UnixListener.Accept()
		if err != nil {
			if udsIsTimeout(err) {
				continue
			}
			return nil, transportAcceptError(err)
		}
		unixConn, ok := raw.(*net.UnixConn)
		if !ok {
			raw.Close()
			continue
		}
		peer, err := peerCredential(unixConn)
		if err != nil {
			unixConn.Close()
			l.rejected.Add(1)
			continue
		}
		if !l.transport.allowedPeer(peer) {
			unixConn.Close()
			l.rejected.Add(1)
			continue
		}
		return &udsConn{UnixConn: unixConn, peer: peer}, nil
	}
}

// Rejected returns the number of connections that were closed because their
// peer was not allowed.
func (l *udsListener) Rejected() int64 {
	return l.rejected.Load()
}

// Addr returns the path of the socket file.
func (l *udsListener) Addr() string {
	return l.transport.socketPath
}

// Close stops the listener and removes the socket file.
//
// It is idempotent.
func (l *udsListener) Close() error {
	err := l.UnixListener.Close()
	_ = os.Remove(l.transport.socketPath)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot close the socket listener")
	}
	return nil
}

// udsConn is one connection of a Unix domain socket.
type udsConn struct {
	*net.UnixConn
	peer PeerInfo
}

// Peer returns the credentials of the peer of the connection.
func (c *udsConn) Peer() (PeerInfo, error) {
	return c.peer, nil
}

// udsResolvePath resolves the path of the socket file and the directory that
// holds it.
//
// A path that does not fit into the socket address of the platform is moved
// into a short fallback directory. The file name is never truncated.
func udsResolvePath(opts UDSTransportOptions) (string, string, error) {
	dir := opts.Directory
	path := opts.SocketPath
	if path == "" {
		if dir == "" {
			dir = udsDefaultDirectory()
		}
		name, err := udsRandomName()
		if err != nil {
			return "", "", err
		}
		path = filepath.Join(dir, name)
	} else {
		dir = filepath.Dir(path)
	}
	if !udsPathFits(path) {
		fallback := udsFallbackDirectory()
		candidate := filepath.Join(fallback, filepath.Base(path))
		if !udsPathFits(candidate) {
			return "", "", speech.NewError(speech.CodeInvalidArgument,
				"the socket path %q does not fit into a socket address", path)
		}
		path = candidate
		dir = fallback
	}
	return path, dir, nil
}

// udsPathFits reports whether the path fits into the socket address of the
// platform.
//
// The address of a Unix domain socket holds the path and a terminating zero
// byte, so the path may use one byte less than the size of the address.
func udsPathFits(path string) bool {
	return len(path) < maxSunPathBytes
}

// udsDefaultDirectory returns the runtime directory of the platform.
//
// The directory belongs to the current user and has mode 0700.
func udsDefaultDirectory() string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); dir != "" {
		return filepath.Join(dir, "voxkite")
	}
	return filepath.Join(os.TempDir(), "voxkite-"+strconv.Itoa(os.Getuid()))
}

// udsFallbackDirectory returns the short directory that holds a socket whose
// path does not fit into a socket address.
func udsFallbackDirectory() string {
	return filepath.Join(os.TempDir(), "vx-"+strconv.Itoa(os.Getuid()))
}

// udsRandomName returns the name of a generated socket file.
func udsRandomName() (string, error) {
	buf := make([]byte, udsSocketNameBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", speech.WrapError(speech.CodeInternal, err, "cannot generate a socket file name")
	}
	return hex.EncodeToString(buf) + ".sock", nil
}

// udsEnsureDirectory creates the directory that holds the socket file and
// checks that it belongs to the current user.
func udsEnsureDirectory(dir string) error {
	if err := os.MkdirAll(dir, DefaultUDSDirectoryMode); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot create the socket directory")
	}
	info, err := os.Stat(dir)
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot read the socket directory")
	}
	if !info.IsDir() {
		return speech.NewError(speech.CodeInvalidArgument,
			"the socket directory %q is not a directory", dir)
	}
	if !udsOwnedByCurrentUser(info) {
		return speech.NewError(speech.CodeForbidden,
			"the socket directory %q does not belong to the current user", dir)
	}
	if err := os.Chmod(dir, DefaultUDSDirectoryMode); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot set the mode of the socket directory")
	}
	return nil
}

// udsOwnedByCurrentUser reports whether the file belongs to the current
// user.
func udsOwnedByCurrentUser(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return false
	}
	return int(stat.Uid) == os.Getuid()
}

// udsRemoveStaleSocket removes a socket file that no live server serves.
//
// A socket file of a live server is refused, so two workers cannot take the
// same socket.
func udsRemoveStaleSocket(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return speech.WrapError(speech.CodeInternal, err, "cannot read the socket path")
	}
	if info.Mode()&os.ModeSocket == 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"the socket path %q exists and is not a socket", path)
	}
	if conn, dialErr := net.DialTimeout("unix", path, udsDialTimeout); dialErr == nil {
		conn.Close()
		return speech.NewError(speech.CodeUnavailable,
			"the socket %q is already served", path)
	}
	if err := os.Remove(path); err != nil {
		return speech.WrapError(speech.CodeInternal, err, "cannot remove the stale socket")
	}
	return nil
}

// udsIsTimeout reports whether err is the timeout of an accept.
func udsIsTimeout(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// transportAcceptError maps an accept error to the typed error of the
// contract.
func transportAcceptError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, net.ErrClosed) {
		return speech.NewError(speech.CodeUnavailable, "the listener is closed")
	}
	return speech.WrapError(speech.CodeUnavailable, err, "cannot accept a connection")
}
