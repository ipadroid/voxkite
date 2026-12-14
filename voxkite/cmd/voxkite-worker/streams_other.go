//go:build !unix

package main

import (
	"os"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// saveStreams always fails, because the platform does not offer the
// duplication of the file descriptors of the standard output and the standard
// error.
//
// The worker needs the copies, because the redirection of the native output
// replaces the file descriptors 1 and 2 of the process. Without the copies
// the frames of the protocol would end up in the log of the native libraries,
// so the worker refuses to serve a connection on such a platform instead of
// risking a broken frame stream.
func saveStreams() (*os.File, *os.File, error) {
	return nil, nil, speech.NewError(speech.CodeUnsupported,
		"the platform does not support the redirection of the standard output and the standard error, so the worker cannot protect the frame stream")
}
