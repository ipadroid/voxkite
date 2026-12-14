//go:build unix

package main

import (
	"os"
	"syscall"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// saveStreams saves the standard output and the standard error of the process.
//
// The redirection of the native output replaces the file descriptors 1 and 2,
// so the worker saves copies of them before the redirection: the frames of the
// protocol travel over the saved standard output and the logs travel over the
// saved standard error.
func saveStreams() (frames *os.File, logs *os.File, err error) {
	out, err := dupFile(syscall.Stdout, "voxkite-frames")
	if err != nil {
		return nil, nil, err
	}
	errFd, err := dupFile(syscall.Stderr, "voxkite-logs")
	if err != nil {
		_ = out.Close()
		return nil, nil, err
	}
	return out, errFd, nil
}

// dupFile copies a file descriptor of the process into a new file.
func dupFile(fd int, name string) (*os.File, error) {
	dup, err := syscall.Dup(fd)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInternal, err,
			"the worker cannot save the file descriptor %d", fd)
	}
	return os.NewFile(uintptr(dup), name), nil
}
