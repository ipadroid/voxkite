//go:build !unix

package workerhost

import (
	"os"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// savedStreams holds the file descriptors of the standard output and the
// standard error before the redirection.
//
// The redirection of the file descriptors is not implemented on this
// platform.
type savedStreams struct {
	out int
	err int
}

// redirectStreams always fails, because the platform does not offer the
// duplication of the file descriptors of the standard output and the
// standard error.
//
// The worker of a platform without the redirection must not load a native
// library that writes to the standard output, because the standard output
// carries the frames of the standard input and output transport.
func redirectStreams(w *os.File) (*savedStreams, error) {
	return nil, speech.NewError(speech.CodeUnsupported,
		"the platform does not support the redirection of the standard output and the standard error")
}

// restore does nothing, because the platform never redirected the standard
// output and the standard error.
func (s *savedStreams) restore() error {
	return nil
}

// dupStderr returns the standard error of the process.
func dupStderr() (*os.File, error) {
	return os.Stderr, nil
}
