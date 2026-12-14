//go:build !unix && !windows

package model

import "os"

// lockSupported reports whether the platform offers advisory file locks.
//
// The model store refuses to lock on unsupported platforms.
const lockSupported = false

// flockTry always fails on a platform without advisory file locks.
func flockTry(f *os.File, shared bool) (bool, error) {
	return false, errLockUnsupported
}

// flockUnlock is a no-op on a platform without advisory file locks.
func flockUnlock(f *os.File) error {
	return nil
}
