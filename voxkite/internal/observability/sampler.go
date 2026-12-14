package observability

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Metric names published by the Sampler.
const (
	// NameProcessRSSBytes holds the resident set size of the process in bytes.
	NameProcessRSSBytes = "voxkite_process_rss_bytes"
	// NameProcessCPUSecondsTotal accumulates the CPU time consumed by the
	// process since the sampler started.
	NameProcessCPUSecondsTotal = "voxkite_process_cpu_seconds_total"
	// NameProcessSampleErrorsTotal counts the failed process samples.
	NameProcessSampleErrorsTotal = "voxkite_process_sample_errors_total"
)

// ProcSample is one reading of the process resource usage.
type ProcSample struct {
	// At is the time the reading was taken.
	At time.Time
	// RSSBytes is the resident set size of the process in bytes.
	RSSBytes int64
	// CPUTime is the CPU time the process consumed so far.
	CPUTime time.Duration
}

// ProcStats reads the resource usage of a process.
//
// Implementations must return an error instead of a zero value when the
// reading fails: a caller must be able to tell "no data" from "zero usage".
type ProcStats interface {
	// Sample returns one reading of the process resource usage.
	Sample() (ProcSample, error)
}

// NewPSProcStats returns a ProcStats that reads the process resource usage
// with the "ps" command.
//
// It runs "ps -o rss=,time= -p <pid>" and parses the resident set size (in
// kilobytes) and the accumulated CPU time. The CPU time may use the
// "m:ss.cc", "hh:mm:ss" or "d-hh:mm:ss" formats. A failing command, empty
// output or unparsable numbers yield an error.
func NewPSProcStats(pid int) ProcStats {
	return &psProcStats{pid: pid}
}

// NewSelfProcStats returns a ProcStats that reads the resource usage of the
// calling process.
func NewSelfProcStats() ProcStats {
	return NewPSProcStats(os.Getpid())
}

type psProcStats struct {
	pid int
}

// Sample implements ProcStats.
func (p *psProcStats) Sample() (ProcSample, error) {
	out, err := exec.Command("ps", "-o", "rss=,time=", "-p", strconv.Itoa(p.pid)).Output()
	if err != nil {
		return ProcSample{}, speech.WrapError(speech.CodeInternal, err, "observability: ps failed for pid %d", p.pid)
	}
	fields := strings.Fields(string(out))
	if len(fields) != 2 {
		return ProcSample{}, speech.NewError(speech.CodeInternal, "observability: unexpected ps output for pid %d", p.pid)
	}
	rssKB, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return ProcSample{}, speech.WrapError(speech.CodeInternal, err, "observability: unparsable rss for pid %d", p.pid)
	}
	if rssKB < 0 {
		return ProcSample{}, speech.NewError(speech.CodeInternal, "observability: negative rss for pid %d", p.pid)
	}
	cpuTime, err := parsePSTime(fields[1])
	if err != nil {
		return ProcSample{}, speech.WrapError(speech.CodeInternal, err, "observability: unparsable cpu time for pid %d", p.pid)
	}
	return ProcSample{
		At:       time.Now(),
		RSSBytes: rssKB * 1024,
		CPUTime:  cpuTime,
	}, nil
}

// parsePSTime parses the CPU time column of the ps command. It accepts the
// "m:ss.cc", "hh:mm:ss" and "d-hh:mm:ss" formats.
func parsePSTime(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("observability: empty cpu time")
	}
	days := 0
	if i := strings.Index(s, "-"); i >= 0 {
		d, err := strconv.Atoi(s[:i])
		if err != nil {
			return 0, fmt.Errorf("observability: unparsable day count in cpu time")
		}
		if d < 0 {
			return 0, fmt.Errorf("observability: negative day count in cpu time")
		}
		days = d
		s = s[i+1:]
	}
	parts := strings.Split(s, ":")
	var hours, minutes int
	var seconds float64
	var err error
	switch len(parts) {
	case 2:
		if minutes, err = strconv.Atoi(parts[0]); err != nil {
			return 0, fmt.Errorf("observability: unparsable minute count in cpu time")
		}
		if seconds, err = strconv.ParseFloat(parts[1], 64); err != nil {
			return 0, fmt.Errorf("observability: unparsable second count in cpu time")
		}
	case 3:
		if hours, err = strconv.Atoi(parts[0]); err != nil {
			return 0, fmt.Errorf("observability: unparsable hour count in cpu time")
		}
		if minutes, err = strconv.Atoi(parts[1]); err != nil {
			return 0, fmt.Errorf("observability: unparsable minute count in cpu time")
		}
		if seconds, err = strconv.ParseFloat(parts[2], 64); err != nil {
			return 0, fmt.Errorf("observability: unparsable second count in cpu time")
		}
	default:
		return 0, fmt.Errorf("observability: unsupported cpu time format")
	}
	if hours < 0 || minutes < 0 || seconds < 0 {
		return 0, fmt.Errorf("observability: negative component in cpu time")
	}
	total := float64(hours*3600+minutes*60) + seconds
	return time.Duration(total*float64(time.Second)) + time.Duration(days)*24*time.Hour, nil
}

// Sampler periodically publishes the resource usage of a process.
//
// A Sampler is safe for concurrent use.
type Sampler struct {
	reg      *Registry
	stats    ProcStats
	interval time.Duration
	clk      clock.Clock

	mu      sync.Mutex
	started bool
	last    ProcSample
	hasLast bool
	prevCPU time.Duration
	hasPrev bool

	stopCh   chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup
}

// NewSampler returns a Sampler that publishes the resource usage of stats
// every interval into reg.
//
// The interval must be positive, otherwise the call fails with
// *speech.Error(CodeInvalidArgument). The clock drives the sampling period
// and must not be nil.
func NewSampler(reg *Registry, stats ProcStats, interval time.Duration, clk clock.Clock) (*Sampler, error) {
	if interval <= 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "observability: sampler interval must be positive")
	}
	if reg == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "observability: sampler needs a registry")
	}
	if stats == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "observability: sampler needs process stats")
	}
	if clk == nil {
		return nil, speech.NewError(speech.CodeInvalidArgument, "observability: sampler needs a clock")
	}
	return &Sampler{
		reg:      reg,
		stats:    stats,
		interval: interval,
		clk:      clk,
		stopCh:   make(chan struct{}),
	}, nil
}

// Start launches the sampling goroutine. Calling Start on a running sampler
// does nothing.
func (s *Sampler) Start() {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.mu.Unlock()

	s.wg.Add(1)
	go s.run()
}

// Stop stops the sampling goroutine and waits for it to exit. Calling Stop
// more than once is allowed.
func (s *Sampler) Stop() {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.wg.Wait()
}

// Last returns the most recent successful sample. The second result is false
// when no sample succeeded yet.
func (s *Sampler) Last() (ProcSample, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.last, s.hasLast
}

// run samples until the sampler is stopped.
func (s *Sampler) run() {
	defer s.wg.Done()
	for {
		timer := s.clk.NewTimer(s.interval)
		select {
		case <-s.stopCh:
			timer.Stop()
			return
		case <-timer.C():
			timer.Stop()
		}
		s.sample()
	}
}

// sample takes one reading and publishes it.
func (s *Sampler) sample() {
	sample, err := s.stats.Sample()
	if err != nil {
		s.reg.Counter(NameProcessSampleErrorsTotal).Inc()
		return
	}
	s.reg.Gauge(NameProcessRSSBytes).Set(float64(sample.RSSBytes))
	cpu := s.reg.Counter(NameProcessCPUSecondsTotal)

	s.mu.Lock()
	prev, hasPrev := s.prevCPU, s.hasPrev
	s.prevCPU = sample.CPUTime
	s.hasPrev = true
	s.last = sample
	s.hasLast = true
	s.mu.Unlock()

	if hasPrev {
		if delta := sample.CPUTime - prev; delta > 0 {
			cpu.Add(delta.Seconds())
		}
	}
}
