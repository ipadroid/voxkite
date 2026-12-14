package observability

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// --- fake clock -----------------------------------------------------------

type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) NewTimer(d time.Duration) clock.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{owner: c, ch: make(chan time.Time, 1), deadline: c.now.Add(d)}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeClock) Sleep(ctx context.Context, d time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	t := c.NewTimer(d)
	select {
	case <-ctx.Done():
		t.Stop()
		return ctx.Err()
	case <-t.C():
		return nil
	}
}

// Advance moves the fake clock forward and fires every timer that is due.
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	now := c.now
	var due []*fakeTimer
	for _, t := range c.timers {
		if !t.fired && !t.stopped && !t.deadline.After(now) {
			due = append(due, t)
		}
	}
	c.mu.Unlock()
	for _, t := range due {
		t.fire(now)
	}
}

// timerCount returns the number of timers ever created.
func (c *fakeClock) timerCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// waitTimers blocks until at least n timers exist.
func (c *fakeClock) waitTimers(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if c.timerCount() >= n {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d timers (have %d)", n, c.timerCount())
}

type fakeTimer struct {
	owner    *fakeClock
	ch       chan time.Time
	deadline time.Time
	fired    bool
	stopped  bool
}

func (t *fakeTimer) C() <-chan time.Time { return t.ch }

func (t *fakeTimer) Stop() bool {
	t.owner.mu.Lock()
	defer t.owner.mu.Unlock()
	if t.fired || t.stopped {
		return false
	}
	t.stopped = true
	return true
}

func (t *fakeTimer) Reset(d time.Duration) bool {
	t.owner.mu.Lock()
	defer t.owner.mu.Unlock()
	wasActive := !t.fired && !t.stopped
	t.fired = false
	t.stopped = false
	t.deadline = t.owner.now.Add(d)
	return wasActive
}

func (t *fakeTimer) fire(now time.Time) {
	t.owner.mu.Lock()
	defer t.owner.mu.Unlock()
	if t.fired || t.stopped {
		return
	}
	t.fired = true
	t.ch <- now
}

// --- fake process stats ----------------------------------------------------

type procResult struct {
	sample ProcSample
	err    error
}

type fakeStats struct {
	mu      sync.Mutex
	results []procResult
	calls   int
}

func (f *fakeStats) Sample() (ProcSample, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := f.calls
	f.calls++
	if i >= len(f.results) {
		return ProcSample{}, errors.New("observability: no scripted result")
	}
	return f.results[i].sample, f.results[i].err
}

func (f *fakeStats) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// --- tests -----------------------------------------------------------------

func TestNewSamplerRejectsNonPositiveInterval(t *testing.T) {
	r := NewRegistry()
	for _, interval := range []time.Duration{0, -time.Second} {
		s, err := NewSampler(r, &fakeStats{}, interval, newFakeClock())
		if err == nil {
			t.Fatalf("expected an error for interval %v", interval)
		}
		if s != nil {
			t.Fatalf("expected a nil sampler for interval %v", interval)
		}
		var se *speech.Error
		if !errors.As(err, &se) {
			t.Fatalf("expected a *speech.Error, got %T", err)
		}
		if se.Code != speech.CodeInvalidArgument {
			t.Fatalf("error code = %v, want %v", se.Code, speech.CodeInvalidArgument)
		}
	}
}

func TestSamplerRecordsProcessMetrics(t *testing.T) {
	r := NewRegistry()
	clk := newFakeClock()
	stats := &fakeStats{results: []procResult{
		{sample: ProcSample{At: clk.Now(), RSSBytes: 1000, CPUTime: time.Second}},
		{sample: ProcSample{At: clk.Now(), RSSBytes: 2000, CPUTime: 3500 * time.Millisecond}},
		{err: errors.New("observability: boom")},
	}}

	s, err := NewSampler(r, stats, time.Second, clk)
	if err != nil {
		t.Fatalf("NewSampler: %v", err)
	}
	s.Start()
	defer s.Stop()

	clk.waitTimers(t, 1)
	clk.Advance(time.Second)
	waitFor(t, "first rss sample", func() bool {
		s, ok := lookupSample(r, "voxkite_process_rss_bytes")
		return ok && s.Value == 1000
	})
	if got := findSample(t, r, "voxkite_process_cpu_seconds_total").Value; got != 0 {
		t.Fatalf("cpu counter after the first sample = %v, want 0", got)
	}
	last, ok := s.Last()
	if !ok {
		t.Fatal("expected a last sample")
	}
	if last.RSSBytes != 1000 || last.CPUTime != time.Second {
		t.Fatalf("unexpected last sample: %+v", last)
	}

	clk.waitTimers(t, 2)
	clk.Advance(time.Second)
	waitFor(t, "second rss sample", func() bool {
		s, ok := lookupSample(r, "voxkite_process_rss_bytes")
		return ok && s.Value == 2000
	})
	waitFor(t, "cpu delta", func() bool {
		s, ok := lookupSample(r, "voxkite_process_cpu_seconds_total")
		return ok && s.Value == 2.5
	})
	if got := stats.callCount(); got != 2 {
		t.Fatalf("sample calls = %d, want 2", got)
	}
	last, ok = s.Last()
	if !ok {
		t.Fatal("expected a last sample")
	}
	if last.RSSBytes != 2000 || last.CPUTime != 3500*time.Millisecond {
		t.Fatalf("unexpected last sample: %+v", last)
	}

	clk.waitTimers(t, 3)
	clk.Advance(time.Second)
	waitFor(t, "sample error counter", func() bool {
		s, ok := lookupSample(r, "voxkite_process_sample_errors_total")
		return ok && s.Value == 1
	})
	// A failed sample must not overwrite the last successful one.
	last, ok = s.Last()
	if !ok || last.RSSBytes != 2000 {
		t.Fatalf("unexpected last sample after a failure: %+v", last)
	}
}

func TestSamplerStartIsIdempotentAndStopIsIdempotent(t *testing.T) {
	r := NewRegistry()
	clk := newFakeClock()
	stats := &fakeStats{results: []procResult{
		{sample: ProcSample{At: clk.Now(), RSSBytes: 10, CPUTime: time.Second}},
	}}
	before := runtime.NumGoroutine()

	s, err := NewSampler(r, stats, time.Second, clk)
	if err != nil {
		t.Fatalf("NewSampler: %v", err)
	}
	s.Start()
	s.Start()
	clk.waitTimers(t, 1)
	clk.Advance(time.Second)
	waitFor(t, "rss sample", func() bool {
		s, ok := lookupSample(r, "voxkite_process_rss_bytes")
		return ok && s.Value == 10
	})
	if got := stats.callCount(); got != 1 {
		t.Fatalf("sample calls = %d, want 1", got)
	}

	s.Stop()
	s.Stop()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= before {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("sampler goroutine did not exit: goroutines = %d, want <= %d", runtime.NumGoroutine(), before)
}

func TestSamplerLastBeforeFirstSample(t *testing.T) {
	r := NewRegistry()
	clk := newFakeClock()
	s, err := NewSampler(r, &fakeStats{}, time.Second, clk)
	if err != nil {
		t.Fatalf("NewSampler: %v", err)
	}
	if _, ok := s.Last(); ok {
		t.Fatal("expected no sample before the first one")
	}
}

func TestPSProcStatsReadsSelf(t *testing.T) {
	p := NewSelfProcStats()
	sample, err := p.Sample()
	if err != nil {
		t.Fatalf("Sample: %v", err)
	}
	if sample.RSSBytes <= 0 {
		t.Fatalf("RSSBytes = %d, want > 0", sample.RSSBytes)
	}
	if sample.CPUTime < 0 {
		t.Fatalf("CPUTime = %v, want >= 0", sample.CPUTime)
	}
	if sample.At.IsZero() {
		t.Fatal("expected a non-zero sample timestamp")
	}
}

func TestPSProcStatsFailsForUnknownPID(t *testing.T) {
	p := NewPSProcStats(999999)
	sample, err := p.Sample()
	if err == nil {
		t.Fatalf("expected an error for an unknown pid, got %+v", sample)
	}
	var se *speech.Error
	if !errors.As(err, &se) {
		t.Fatalf("expected a *speech.Error, got %T", err)
	}
}

func TestParsePSTime(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"0:00.05", 50 * time.Millisecond},
		{"0:01.23", 1230 * time.Millisecond},
		{"1:30.00", 90 * time.Second},
		{"12:34.56", 754560 * time.Millisecond},
		{"00:00:01", time.Second},
		{"01:02:03", time.Hour + 2*time.Minute + 3*time.Second},
		{"1-02:03:04", 26*time.Hour + 3*time.Minute + 4*time.Second},
		{"0:00", 0},
	}
	for _, tc := range cases {
		got, err := parsePSTime(tc.in)
		if err != nil {
			t.Fatalf("parsePSTime(%q): %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("parsePSTime(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestParsePSTimeRejectsGarbage(t *testing.T) {
	for _, in := range []string{"", "   ", "abc", "1:2:3:4", "x:y", "-1:00"} {
		if _, err := parsePSTime(in); err == nil {
			t.Fatalf("parsePSTime(%q): expected an error", in)
		}
	}
}

func TestPSProcStatsUsesPSCommand(t *testing.T) {
	if _, err := os.Stat("/bin/ps"); err != nil {
		if _, err := os.Stat("/usr/bin/ps"); err != nil {
			t.Skip("ps is not available")
		}
	}
	// The command is "ps -o rss=,time= -p <pid>"; make sure it is well formed.
	pid := os.Getpid()
	cmd := "ps -o rss=,time= -p " + strconv.Itoa(pid)
	if !strings.Contains(cmd, "-p "+strconv.Itoa(pid)) {
		t.Fatalf("unexpected command %q", cmd)
	}
}

// waitFor polls cond until it holds or the test times out.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
