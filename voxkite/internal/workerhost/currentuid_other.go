//go:build !unix && !windows

package workerhost

import "github.com/ipadroid/voxkite/pkg/speech"

// currentUserID always fails, because the platform does not offer a user id
// that can be compared with the user id of a peer.
func currentUserID() (int, error) {
	return 0, speech.NewError(speech.CodeUnsupported,
		"workerhost: the platform does not report the user of the process")
}
