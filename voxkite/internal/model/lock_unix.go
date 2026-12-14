//go:build unix

package model

import (
	"os"
	"syscall"
)

// lockSupported reports whether the platform offers advisory file locks.
const lockSupported = true

// flockTry tries to acquire an advisory lock on f without
// blocking.
//
// It reports whether the lock was acquired. A busy lock is not an error.
func flockTry(f *os.File, shared bool) (bool, error) {
	mode := syscall.LOCK_EX
	if shared {
		mode = syscall.LOCK_SH
	}
	err := syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB)
	switch {
	case err == nil:
		return true, nil
	case err == syscall.EWOULDBLOCK, err == syscall.EAGAIN:
		return false, nil
	default:
		return false, err
	}
}

// flockUnlock releases the advisory lock on f.
func flockUnlock(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
}
