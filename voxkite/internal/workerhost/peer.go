package workerhost

import (
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// verifyPeer checks that the peer of the connection belongs to the user of
// the worker.
//
// The decision rests on the user id of the peer and never on its process
// id: on macOS the LOCAL_PEERPID socket option reports the process that
// created a socket pair instead of the peer of the connection (ADR 0001-Q).
//
// A platform that does not report the user id of the peer cannot prove that
// the peer is the user of the worker, so the connection is refused.
func verifyPeer(conn ipc.PeerConn) error {
	if conn == nil {
		return speech.NewError(speech.CodeInvalidArgument, "workerhost: the connection is missing")
	}
	info, err := conn.Peer()
	if err != nil {
		return speech.WrapError(speech.CodeInternal, err, "workerhost: cannot read the credentials of the peer")
	}
	if info.UID < 0 {
		return speech.NewError(speech.CodeUnauthenticated,
			"workerhost: the platform does not report the user of the peer")
	}
	expected, err := currentUserID()
	if err != nil {
		return err
	}
	if info.UID != expected {
		return speech.NewError(speech.CodeForbidden,
			"workerhost: the peer belongs to another user")
	}
	return nil
}
