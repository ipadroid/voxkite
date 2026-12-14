//go:build windows

package workerhost

import (
	"os/user"
	"strconv"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// currentUserID returns the local identifier of the user of the current
// process.
//
// On Windows the user id of a peer is the local identifier of the security
// identifier of its user, so the identifier of the security identifier of
// the current user is the value that a peer of the same user carries.
//
// The value is only used to compare the peer with the current user, never as
// a number that means something across the machines (ADR 0001-L).
func currentUserID() (int, error) {
	current, err := user.Current()
	if err != nil {
		return 0, speech.WrapError(speech.CodeInternal, err,
			"workerhost: cannot read the user of the process")
	}
	// The user id of the current user is a security identifier on Windows,
	// for example S-1-5-21-...-1001. Its last sub authority is the local
	// identifier of the user.
	idx := strings.LastIndex(current.Uid, "-")
	if idx < 0 || idx == len(current.Uid)-1 {
		return 0, speech.NewError(speech.CodeInternal,
			"workerhost: the user of the process has no local identifier")
	}
	rid, err := strconv.Atoi(current.Uid[idx+1:])
	if err != nil {
		return 0, speech.WrapError(speech.CodeInternal, err,
			"workerhost: the local identifier of the user is not a number")
	}
	return rid, nil
}
