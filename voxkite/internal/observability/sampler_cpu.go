package observability

import (
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// CPUTimeSample is one reading of the accumulated CPU time of a process.
type CPUTimeSample struct {
	// At is the time the reading was taken.
	At time.Time
	// CPUTime is the CPU time the process consumed so far.
	CPUTime time.Duration
}

// CPUTimeStats reads the accumulated CPU time of the calling process.
//
// An implementation must not spawn a child process. The CPU time of a child
// process is charged to its parent, so a sampler that forks or execs charges
// its own overhead to the measured process. The "ps" based ProcStats
// implementations do exactly that, which is why this interface exists
// alongside them.
//
// Implementations must return an error instead of a zero value when the
// reading fails: a caller must be able to tell "no data" from "zero usage".
type CPUTimeStats interface {
	// SampleCPUTime returns one reading of the accumulated CPU time.
	SampleCPUTime() (CPUTimeSample, error)
}

// NewSelfCPUTimeStats returns a CPUTimeStats that reads the CPU time of the
// calling process.
//
// The reading uses the resource usage interface of the operating system and
// spawns no child process, so the sampler does not charge its own overhead to
// the measured process. The resolution is one microsecond, unlike the "ps"
// command that rounds the CPU time to ten milliseconds.
//
// On a platform without a resource usage interface the sampling fails with an
// error instead of returning a zero reading.
func NewSelfCPUTimeStats() CPUTimeStats {
	return &selfCPUTimeStats{}
}

type selfCPUTimeStats struct{}

// SampleCPUTime implements CPUTimeStats.
func (s *selfCPUTimeStats) SampleCPUTime() (CPUTimeSample, error) {
	cpu, err := selfCPUTime()
	if err != nil {
		return CPUTimeSample{}, speech.WrapError(speech.CodeInternal, err, "observability: read self cpu time")
	}
	return CPUTimeSample{At: time.Now(), CPUTime: cpu}, nil
}
