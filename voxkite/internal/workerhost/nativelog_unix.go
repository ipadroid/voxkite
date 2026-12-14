//go:build unix

package workerhost

import (
	"os"
	"syscall"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// savedStreams holds the file descriptors of the standard output and the
// standard error before the redirection.
type savedStreams struct {
	// out is the saved standard output.
	out int
	// err is the saved standard error.
	err int
}

// redirectStreams points the standard output and the standard error of the
// process at w.
//
// The native libraries write to the file descriptors 1 and 2, so the
// redirection works on the level of the descriptors and not on the level of
// the Go variables.
func redirectStreams(w *os.File) (*savedStreams, error) {
	out, err := syscall.Dup(syscall.Stdout)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInternal, err, "cannot save the standard output")
	}
	errFd, err := syscall.Dup(syscall.Stderr)
	if err != nil {
		_ = syscall.Close(out)
		return nil, speech.WrapError(speech.CodeInternal, err, "cannot save the standard error")
	}

	if err := syscall.Dup2(int(w.Fd()), syscall.Stdout); err != nil {
		_ = syscall.Close(out)
		_ = syscall.Close(errFd)
		return nil, speech.WrapError(speech.CodeInternal, err, "cannot redirect the standard output")
	}
	if err := syscall.Dup2(int(w.Fd()), syscall.Stderr); err != nil {
		_ = syscall.Dup2(out, syscall.Stdout)
		_ = syscall.Close(out)
		_ = syscall.Close(errFd)
		return nil, speech.WrapError(speech.CodeInternal, err, "cannot redirect the standard error")
	}
	return &savedStreams{out: out, err: errFd}, nil
}

// restore puts the standard output and the standard error of the process
// back.
func (s *savedStreams) restore() error {
	if s == nil {
		return nil
	}
	var problems []error
	if s.out > 0 {
		if err := syscall.Dup2(s.out, syscall.Stdout); err != nil {
			problems = append(problems, speech.WrapError(speech.CodeInternal, err, "cannot restore the standard output"))
		}
		if err := syscall.Close(s.out); err != nil {
			problems = append(problems, speech.WrapError(speech.CodeInternal, err, "cannot close the saved standard output"))
		}
		s.out = 0
	}
	if s.err > 0 {
		if err := syscall.Dup2(s.err, syscall.Stderr); err != nil {
			problems = append(problems, speech.WrapError(speech.CodeInternal, err, "cannot restore the standard error"))
		}
		if err := syscall.Close(s.err); err != nil {
			problems = append(problems, speech.WrapError(speech.CodeInternal, err, "cannot close the saved standard error"))
		}
		s.err = 0
	}
	return joinErrors(problems)
}

// dupStderr returns a copy of the standard error of the process.
//
// The copy keeps the log of the worker out of the redirected stream, so the
// log of the worker cannot feed itself.
func dupStderr() (*os.File, error) {
	fd, err := syscall.Dup(syscall.Stderr)
	if err != nil {
		return nil, speech.WrapError(speech.CodeInternal, err, "cannot copy the standard error")
	}
	return os.NewFile(uintptr(fd), "voxkite-native-log"), nil
}
