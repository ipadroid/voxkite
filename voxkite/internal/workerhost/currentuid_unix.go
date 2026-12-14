//go:build unix

package workerhost

import "os"

// currentUserID returns the user id of the current process.
//
// On unix it is the real user id of the process, which is the value that the
// LOCAL_PEERCRED socket option of macOS and the SO_PEERCRED socket option of
// Linux report for the peer of a connection.
func currentUserID() (int, error) {
	return os.Getuid(), nil
}
