//go:build linux

package ipc

import (
	"net"
	"syscall"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// peerCredentialsSupported reports whether the platform reports the
// credentials of the peer of a Unix domain socket.
//
// Linux reports them through the SO_PEERCRED socket option.
const peerCredentialsSupported = true

// maxSunPathBytes is the size of the sun_path field of a socket address,
// including the terminating zero byte. A Linux socket address holds 108
// bytes, so a path may use 107 bytes.
const maxSunPathBytes = 108

// peerCredential returns the credential of the peer of conn.
//
// The user id and the process id come from the SO_PEERCRED socket option.
func peerCredential(conn *net.UnixConn) (PeerInfo, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return PeerInfo{}, speech.WrapError(speech.CodeInternal, err, "cannot read the socket handle")
	}
	var (
		cred    *syscall.Ucred
		credErr error
	)
	controlErr := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if controlErr != nil {
		return PeerInfo{}, speech.WrapError(speech.CodeInternal, controlErr, "cannot read the socket handle")
	}
	if credErr != nil {
		return PeerInfo{}, speech.WrapError(speech.CodeInternal, credErr, "cannot read the peer credential")
	}
	return PeerInfo{UID: int(cred.Uid), PID: int(cred.Pid)}, nil
}
