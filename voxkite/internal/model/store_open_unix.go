//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package model

import (
	"os"
	"syscall"
)

// A nonblocking, no-follow open avoids a raced FIFO or final symlink.
func storeOpenFileNoFollow(root *os.Root, name string) (*os.File, error) {
	return root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
}
