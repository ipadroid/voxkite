//go:build darwin

package ipc

import (
	"net"
	"syscall"
	"unsafe"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// peerCredentialsSupported reports whether the platform reports the
// credentials of the peer of a Unix domain socket.
//
// macOS reports them through the LOCAL_PEERCRED socket option.
const peerCredentialsSupported = true

// maxSunPathBytes is the size of the sun_path field of a socket address,
// including the terminating zero byte. A macOS socket address holds 104
// bytes, so a path may use 103 bytes.
const maxSunPathBytes = 104

// The local socket options of macOS.
const (
	// solLocal is the socket option level of the local options.
	solLocal = 0
	// localPeerCred returns the credential of the peer of a connected
	// Unix domain socket.
	localPeerCred = 0x001
	// localPeerPID returns the process id of the peer of a connected
	// Unix domain socket.
	localPeerPID = 0x002
)

// darwinUcred is the Darwin struct ucred.
//
// It is the credential structure of the LOCAL_PEERCRED socket option.
type darwinUcred struct {
	// Version is the version of the credential structure.
	Version uint32
	// UID is the user id of the peer.
	UID uint32
	// NGroups is the number of groups of the peer.
	NGroups uint32
	// Groups holds the groups of the peer.
	Groups [16]uint32
}

// peerCredential returns the credential of the peer of conn.
//
// The user id comes from the LOCAL_PEERCRED socket option, the process id
// from the LOCAL_PEERPID socket option. A platform that does not report the
// process id still reports the user id.
func peerCredential(conn *net.UnixConn) (PeerInfo, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return PeerInfo{}, speech.WrapError(speech.CodeInternal, err, "cannot read the socket handle")
	}
	var (
		info    PeerInfo
		credErr error
	)
	controlErr := raw.Control(func(fd uintptr) {
		var cred darwinUcred
		size := uint32(unsafe.Sizeof(cred))
		_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, solLocal, localPeerCred,
			uintptr(unsafe.Pointer(&cred)), uintptr(unsafe.Pointer(&size)), 0)
		if errno != 0 {
			credErr = speech.WrapError(speech.CodeInternal, errno, "cannot read the peer credential")
			return
		}
		info.UID = int(cred.UID)

		var pid int32
		size = uint32(unsafe.Sizeof(pid))
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, solLocal, localPeerPID,
			uintptr(unsafe.Pointer(&pid)), uintptr(unsafe.Pointer(&size)), 0)
		if errno != 0 {
			// The process id is optional, the user id decides the access.
			return
		}
		info.PID = int(pid)
	})
	if controlErr != nil {
		return PeerInfo{}, speech.WrapError(speech.CodeInternal, controlErr, "cannot read the socket handle")
	}
	if credErr != nil {
		return PeerInfo{}, credErr
	}
	return info, nil
}
