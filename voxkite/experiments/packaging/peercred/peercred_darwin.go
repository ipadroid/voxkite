//go:build darwin

package main

import (
	"fmt"
	"net"
	"syscall"
	"unsafe"
)

// The probe calls the getpeereid function of the C library of macOS. The
// function is not a raw system call, so it is reached through cgo.

// #include <sys/types.h>
// #include <unistd.h>
//
// static int voxkite_getpeereid(int fd, unsigned int *euid, unsigned int *egid) {
// 	return getpeereid(fd, euid, egid);
// }
import "C"

// peerCredentialsSupported reports whether the platform reports the
// credentials of the peer of a Unix domain socket.
//
// macOS reports them through the LOCAL_PEERCRED socket option.
const peerCredentialsSupported = true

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

// xucred is the credential structure of the LOCAL_PEERCRED socket option.
type xucred struct {
	// Version is the version of the structure.
	Version uint32
	// UID is the user id of the peer.
	UID uint32
	// NGroups is the number of groups of the peer.
	NGroups uint32
	// Groups holds the groups of the peer.
	Groups [16]uint32
}

// readLocalPeerCred reads the credential of the peer of conn with the
// LOCAL_PEERCRED socket option of macOS.
//
// The user id comes from the credential itself, the process id from the
// separate LOCAL_PEERPID socket option.
func readLocalPeerCred(conn *net.UnixConn) (peerCredential, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return peerCredential{}, fmt.Errorf("cannot read the socket handle: %w", err)
	}
	var (
		cred    peerCredential
		credErr error
	)
	controlErr := raw.Control(func(fd uintptr) {
		var value xucred
		size := uint32(unsafe.Sizeof(value))
		_, _, errno := syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, solLocal, localPeerCred,
			uintptr(unsafe.Pointer(&value)), uintptr(unsafe.Pointer(&size)), 0)
		if errno != 0 {
			credErr = fmt.Errorf("cannot read the peer credential: %w", errno)
			return
		}
		cred.UID = int(value.UID)
		cred.NGroups = int(value.NGroups)

		var pid int32
		size = uint32(unsafe.Sizeof(pid))
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, solLocal, localPeerPID,
			uintptr(unsafe.Pointer(&pid)), uintptr(unsafe.Pointer(&size)), 0)
		if errno != 0 {
			// The process id is optional, the user id decides the access.
			return
		}
		cred.PID = int(pid)
	})
	if controlErr != nil {
		return peerCredential{}, fmt.Errorf("cannot read the socket handle: %w", controlErr)
	}
	if credErr != nil {
		return peerCredential{}, credErr
	}
	return cred, nil
}

// peerEID reads the effective user id and the effective group id of the
// peer of conn with the getpeereid function of the C library.
func peerEID(conn *net.UnixConn) (int, int, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, 0, fmt.Errorf("cannot read the socket handle: %w", err)
	}
	var (
		euid    int
		egid    int
		peerErr error
	)
	controlErr := raw.Control(func(fd uintptr) {
		var user, group C.uint
		if C.voxkite_getpeereid(C.int(fd), &user, &group) != 0 {
			peerErr = fmt.Errorf("getpeereid failed")
			return
		}
		euid = int(user)
		egid = int(group)
	})
	if controlErr != nil {
		return 0, 0, fmt.Errorf("cannot read the socket handle: %w", controlErr)
	}
	if peerErr != nil {
		return 0, 0, peerErr
	}
	return euid, egid, nil
}
