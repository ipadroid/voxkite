//go:build aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris

package observability

import (
	"syscall"
	"time"
)

// selfCPUTime returns the CPU time the calling process consumed so far.
//
// The reading covers the user and the system time of the process and its
// threads. It does not include reaped child processes, so a sampling loop
// that never forks cannot charge its own overhead to the caller.
func selfCPUTime() (time.Duration, error) {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		return 0, err
	}
	return rusageCPUTime(usage), nil
}

// rusageCPUTime converts the user and the system time of a resource usage
// value into a duration.
func rusageCPUTime(usage syscall.Rusage) time.Duration {
	return time.Duration(usage.Utime.Sec)*time.Second + time.Duration(usage.Utime.Usec)*time.Microsecond +
		time.Duration(usage.Stime.Sec)*time.Second + time.Duration(usage.Stime.Usec)*time.Microsecond
}
