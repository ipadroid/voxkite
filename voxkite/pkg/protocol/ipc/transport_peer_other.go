//go:build unix && !darwin && !linux

package ipc

import (
	"net"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// peerCredentialsSupported reports whether the platform reports the
// credentials of the peer of a Unix domain socket.
//
// Only macOS and Linux are supported; the socket transport refuses to work
// on the other unix systems, because a connection whose peer is unknown
// cannot be trusted.
const peerCredentialsSupported = false

// maxSunPathBytes is the size of the sun_path field of a socket address,
// including the terminating zero byte.
const maxSunPathBytes = 104

// peerCredential always fails, because the platform does not report the
// credentials of a socket peer.
func peerCredential(conn *net.UnixConn) (PeerInfo, error) {
	return PeerInfo{}, speech.NewError(speech.CodeUnsupported,
		"the platform does not report the credentials of a socket peer")
}
