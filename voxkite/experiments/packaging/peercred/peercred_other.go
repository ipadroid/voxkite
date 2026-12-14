//go:build !darwin

package main

import (
	"fmt"
	"net"
)

// peerCredentialsSupported reports whether the platform reports the
// credentials of the peer of a Unix domain socket.
//
// Only macOS is implemented in this experiment. The transport of the
// product uses SO_PEERCRED on Linux and the process token on Windows.
const peerCredentialsSupported = false

// readLocalPeerCred reads the credential of the peer of conn.
func readLocalPeerCred(conn *net.UnixConn) (peerCredential, error) {
	return peerCredential{}, fmt.Errorf("this platform does not report the credentials of a socket peer")
}

// peerEID reads the effective user id and the effective group id of the
// peer of conn.
func peerEID(conn *net.UnixConn) (int, int, error) {
	return 0, 0, fmt.Errorf("this platform does not report the credentials of a socket peer")
}
