//go:build windows

package model

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

const lockSupported = true

// All callers lock the same byte at offset zero, without blocking in the OS.
func flockTry(f *os.File, shared bool) (bool, error) {
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if !shared {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	var offset windows.Overlapped
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &offset)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}

func flockUnlock(f *os.File) error {
	var offset windows.Overlapped
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &offset)
}
