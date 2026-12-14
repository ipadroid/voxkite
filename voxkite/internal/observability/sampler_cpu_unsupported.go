//go:build !(aix || darwin || dragonfly || freebsd || linux || netbsd || openbsd || solaris)

package observability

import (
	"errors"
	"time"
)

// selfCPUTime reports that the platform has no resource usage interface.
//
// The error keeps a caller from treating an unsupported platform as a process
// that consumes no CPU time.
func selfCPUTime() (time.Duration, error) {
	return 0, errors.New("observability: self cpu time is not supported on this platform")
}
