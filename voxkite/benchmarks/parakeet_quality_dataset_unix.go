//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package benchmarks

import "syscall"

// Refuse a FIFO or final symlink substituted between Lstat and OpenFile.
const parakeetDatasetOpenFlags = syscall.O_NONBLOCK | syscall.O_NOFOLLOW
