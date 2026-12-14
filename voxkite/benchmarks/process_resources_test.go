package benchmarks

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	vclock "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/observability"
)

type resourceFake struct {
	samples []observability.ProcSample
	err     error
	calls   int
}

func (f *resourceFake) Sample() (observability.ProcSample, error) {
	f.calls++
	if f.err != nil {
		return observability.ProcSample{}, f.err
	}
	s := f.samples[0]
	f.samples = f.samples[1:]
	return s, nil
}

type resourceClock struct {
	sleeps int
	err    error
	cancel context.CancelFunc
}

func (c *resourceClock) Now() time.Time                      { return time.Time{} }
func (c *resourceClock) NewTimer(time.Duration) vclock.Timer { return nil }
func (c *resourceClock) Sleep(ctx context.Context, d time.Duration) error {
	c.sleeps++
	if c.cancel != nil {
		c.cancel()
	}
	if c.err != nil {
		return c.err
	}
	return ctx.Err()
}
func sample(sec int, rss int64, cpu time.Duration) observability.ProcSample {
	return observability.ProcSample{At: time.Unix(int64(sec), 0), RSSBytes: rss, CPUTime: cpu}
}
func TestProcessResourcesAggregation(t *testing.T) {
	a := &resourceFake{samples: []observability.ProcSample{sample(1, 100, 0), sample(2, 10, time.Second), sample(3, 20, 2*time.Second)}}
	b := &resourceFake{samples: []observability.ProcSample{sample(10, 10, 0), sample(12, 100, time.Second), sample(14, 30, 2*time.Second)}}
	c := &resourceClock{}
	got, err := sampleProcessResources(context.Background(), []observability.ProcStats{a, b}, 3, time.Second, c)
	if err != nil || got.peakRSSBytes != 110 || got.steadyRSSBytes != 50 || got.cpuPercent != 150 {
		t.Fatalf("got %+v, %v", got, err)
	}
	if c.sleeps != 2 || a.calls != 3 || b.calls != 3 {
		t.Fatalf("calls: sleeps %d, samples %d %d", c.sleeps, a.calls, b.calls)
	}
}

func TestProcessResourcesNonComparableSampler(t *testing.T) {
	// The wrapper type is comparable, but this particular value is not.
	type taggedSampler struct {
		observability.ProcStats
		tags any
	}
	stats := taggedSampler{
		ProcStats: &resourceFake{samples: []observability.ProcSample{
			sample(1, 100, 0), sample(2, 200, 500*time.Millisecond),
		}},
		tags: []string{"test"},
	}
	got, err := sampleProcessResources(context.Background(), []observability.ProcStats{stats}, 2, time.Second, &resourceClock{})
	if err != nil || got != (processResources{peakRSSBytes: 200, steadyRSSBytes: 200, cpuPercent: 50}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}
func TestProcessResourcesErrors(t *testing.T) {
	boom := errors.New("sample failed")
	base := sample(1, 1, 0)
	cases := []struct {
		name     string
		stats    []observability.ProcStats
		rounds   int
		interval time.Duration
		clk      *resourceClock
		ctx      context.Context
	}{
		{"empty", nil, 2, time.Second, &resourceClock{}, context.Background()},
		{"rounds", []observability.ProcStats{&resourceFake{}}, 1, time.Second, &resourceClock{}, context.Background()},
		{"interval", []observability.ProcStats{&resourceFake{}}, 2, 0, &resourceClock{}, context.Background()},
		{"nil sampler", []observability.ProcStats{nil}, 2, time.Second, &resourceClock{}, context.Background()},
		{"sampler error", []observability.ProcStats{&resourceFake{err: boom}}, 2, time.Second, &resourceClock{}, context.Background()},
		{"negative rss", []observability.ProcStats{&resourceFake{samples: []observability.ProcSample{sample(1, -1, 0)}}}, 2, time.Second, &resourceClock{}, context.Background()},
		{"negative cpu", []observability.ProcStats{&resourceFake{samples: []observability.ProcSample{sample(1, 1, -1)}}}, 2, time.Second, &resourceClock{}, context.Background()},
		{"time regression", []observability.ProcStats{&resourceFake{samples: []observability.ProcSample{base, base}}}, 2, time.Second, &resourceClock{}, context.Background()},
		{"cpu regression", []observability.ProcStats{&resourceFake{samples: []observability.ProcSample{sample(1, 1, 2), sample(2, 1, 1)}}}, 2, time.Second, &resourceClock{}, context.Background()},
		{"overflow", []observability.ProcStats{&resourceFake{samples: []observability.ProcSample{sample(1, math.MaxInt64, 0)}}, &resourceFake{samples: []observability.ProcSample{base}}}, 2, time.Second, &resourceClock{}, context.Background()},
		{"sleep error", []observability.ProcStats{&resourceFake{samples: []observability.ProcSample{base}}}, 2, time.Second, &resourceClock{err: boom}, context.Background()},
		{"nil clock", []observability.ProcStats{&resourceFake{}}, 2, time.Second, nil, context.Background()},
		{"nil context", []observability.ProcStats{&resourceFake{}}, 2, time.Second, &resourceClock{}, nil},
	}
	dup := &resourceFake{}
	cases = append(cases, struct {
		name     string
		stats    []observability.ProcStats
		rounds   int
		interval time.Duration
		clk      *resourceClock
		ctx      context.Context
	}{"duplicate", []observability.ProcStats{dup, dup}, 2, time.Second, &resourceClock{}, context.Background()})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := sampleProcessResources(tc.ctx, tc.stats, tc.rounds, tc.interval, tc.clk)
			if err == nil || got != (processResources{}) {
				t.Fatalf("got %+v, %v", got, err)
			}
		})
	}
}
func TestProcessResourcesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	c := &resourceClock{cancel: cancel}
	f := &resourceFake{samples: []observability.ProcSample{sample(1, 1, 0)}}
	got, err := sampleProcessResources(ctx, []observability.ProcStats{f}, 2, time.Second, c)
	if !errors.Is(err, context.Canceled) || got != (processResources{}) || f.calls != 1 {
		t.Fatalf("got %+v, %v, calls %d", got, err, f.calls)
	}
}

// idleCPUFake serves prepared CPU time readings.
type idleCPUFake struct {
	samples []observability.CPUTimeSample
	err     error
	calls   int
}

func (f *idleCPUFake) SampleCPUTime() (observability.CPUTimeSample, error) {
	f.calls++
	if f.err != nil {
		return observability.CPUTimeSample{}, f.err
	}
	if len(f.samples) == 0 {
		return observability.CPUTimeSample{}, errors.New("no more cpu samples")
	}
	s := f.samples[0]
	f.samples = f.samples[1:]
	return s, nil
}

// idleClock advances its own time on every sleep.
type idleClock struct {
	now    time.Time
	sleeps int
	err    error
}

func (c *idleClock) Now() time.Time                      { return c.now }
func (c *idleClock) NewTimer(time.Duration) vclock.Timer { return nil }
func (c *idleClock) Sleep(ctx context.Context, d time.Duration) error {
	c.sleeps++
	if c.err != nil {
		return c.err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c.now = c.now.Add(d)
	return nil
}

func cpuSample(sec int, cpu time.Duration) observability.CPUTimeSample {
	return observability.CPUTimeSample{At: time.Unix(int64(sec), 0), CPUTime: cpu}
}

func TestIdleCPUWindowsMeasurement(t *testing.T) {
	cpu := &idleCPUFake{samples: []observability.CPUTimeSample{
		cpuSample(0, 0), cpuSample(10, 300*time.Millisecond), cpuSample(20, 600*time.Millisecond), cpuSample(30, 900*time.Millisecond),
		cpuSample(30, 900*time.Millisecond), cpuSample(40, 1200*time.Millisecond), cpuSample(50, 1500*time.Millisecond), cpuSample(60, 1800*time.Millisecond),
	}}
	rss := &resourceFake{samples: []observability.ProcSample{
		sample(1, 100, 0), sample(2, 200, 0),
		sample(3, 300, 0), sample(4, 400, 0),
	}}
	clk := &idleClock{now: time.Unix(0, 0)}
	windows, err := measureIdleCPUWindows(context.Background(), cpu, rss, 2, 30*time.Second, 10*time.Second, 0.5, clk)
	if err != nil {
		t.Fatalf("measureIdleCPUWindows: %v", err)
	}
	if len(windows) != 2 {
		t.Fatalf("got %d windows, want 2", len(windows))
	}
	for i, w := range windows {
		if w.Index != i {
			t.Fatalf("window %d has index %d", i, w.Index)
		}
		if w.Duration != 30*time.Second {
			t.Fatalf("window %d has duration %v, want 30s", i, w.Duration)
		}
		if math.Abs(w.RawCPUPercent-3) > 1e-9 {
			t.Fatalf("window %d has raw %v, want 3", i, w.RawCPUPercent)
		}
		if math.Abs(w.NetCPUPercent-2.5) > 1e-9 {
			t.Fatalf("window %d has net %v, want 2.5", i, w.NetCPUPercent)
		}
	}
	if windows[0].PeakRSSBytes != 200 || windows[1].PeakRSSBytes != 400 {
		t.Fatalf("peak rss: %d %d", windows[0].PeakRSSBytes, windows[1].PeakRSSBytes)
	}
	if cpu.calls != 8 || rss.calls != 4 {
		t.Fatalf("calls: cpu %d rss %d", cpu.calls, rss.calls)
	}
	if clk.sleeps != 6 {
		t.Fatalf("sleeps: %d", clk.sleeps)
	}
}

func TestIdleCPUWindowsNetIsFlooredAtZero(t *testing.T) {
	cpu := &idleCPUFake{samples: []observability.CPUTimeSample{
		cpuSample(0, 0), cpuSample(30, 300*time.Millisecond),
	}}
	rss := &resourceFake{samples: []observability.ProcSample{sample(1, 100, 0), sample(2, 100, 0)}}
	clk := &idleClock{now: time.Unix(0, 0)}
	windows, err := measureIdleCPUWindows(context.Background(), cpu, rss, 1, 30*time.Second, 30*time.Second, 5, clk)
	if err != nil {
		t.Fatalf("measureIdleCPUWindows: %v", err)
	}
	if windows[0].NetCPUPercent != 0 {
		t.Fatalf("net %v, want 0", windows[0].NetCPUPercent)
	}
}

func TestIdleCPUWindowsErrors(t *testing.T) {
	boom := errors.New("sample failed")
	valid := func() (*idleCPUFake, *resourceFake, *idleClock) {
		return &idleCPUFake{samples: []observability.CPUTimeSample{cpuSample(0, 0), cpuSample(10, 0), cpuSample(20, 0), cpuSample(30, 0)}},
			&resourceFake{samples: []observability.ProcSample{sample(1, 1, 0), sample(2, 1, 0)}},
			&idleClock{now: time.Unix(0, 0)}
	}
	cases := []struct {
		name    string
		cpu     *idleCPUFake
		rss     *resourceFake
		windows int
		window  time.Duration
		step    time.Duration
		over    float64
		clk     *idleClock
		ctx     context.Context
	}{
		{"nil context", nil, nil, 1, time.Second, time.Second, 0, nil, nil},
		{"nil clock", nil, nil, 1, time.Second, time.Second, 0, nil, context.Background()},
		{"nil cpu", nil, nil, 1, time.Second, time.Second, 0, nil, context.Background()},
		{"nil rss", nil, nil, 1, time.Second, time.Second, 0, nil, context.Background()},
		{"windows", nil, nil, 0, time.Second, time.Second, 0, nil, context.Background()},
		{"window", nil, nil, 1, 0, time.Second, 0, nil, context.Background()},
		{"interval", nil, nil, 1, time.Second, 0, 0, nil, context.Background()},
		{"overhead nan", nil, nil, 1, time.Second, time.Second, math.NaN(), nil, context.Background()},
		{"overhead negative", nil, nil, 1, time.Second, time.Second, -1, nil, context.Background()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := measureIdleCPUWindows(tc.ctx, tc.cpu, tc.rss, tc.windows, tc.window, tc.step, tc.over, tc.clk)
			if err == nil || got != nil {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
	cpu, rss, clk := valid()
	if _, err := measureIdleCPUWindows(context.Background(), cpu, rss, 1, 30*time.Second, 10*time.Second, 0, clk); err != nil {
		t.Fatalf("valid arguments rejected: %v", err)
	}

	failing := []struct {
		name string
		cpu  *idleCPUFake
		rss  *resourceFake
		clk  *idleClock
	}{
		{"cpu error", &idleCPUFake{err: boom}, &resourceFake{samples: []observability.ProcSample{sample(1, 1, 0)}}, &idleClock{now: time.Unix(0, 0)}},
		{"rss error", &idleCPUFake{samples: []observability.CPUTimeSample{cpuSample(0, 0)}}, &resourceFake{err: boom}, &idleClock{now: time.Unix(0, 0)}},
		{"negative cpu", &idleCPUFake{samples: []observability.CPUTimeSample{cpuSample(0, -1)}}, &resourceFake{samples: []observability.ProcSample{sample(1, 1, 0)}}, &idleClock{now: time.Unix(0, 0)}},
		{"negative rss", &idleCPUFake{samples: []observability.CPUTimeSample{cpuSample(0, 0)}}, &resourceFake{samples: []observability.ProcSample{sample(1, -1, 0)}}, &idleClock{now: time.Unix(0, 0)}},
		{"cpu regression", &idleCPUFake{samples: []observability.CPUTimeSample{cpuSample(0, 0), cpuSample(10, time.Second), cpuSample(20, 0)}}, &resourceFake{samples: []observability.ProcSample{sample(1, 1, 0), sample(2, 1, 0)}}, &idleClock{now: time.Unix(0, 0)}},
		{"sleep error", &idleCPUFake{samples: []observability.CPUTimeSample{cpuSample(0, 0)}}, &resourceFake{samples: []observability.ProcSample{sample(1, 1, 0)}}, &idleClock{now: time.Unix(0, 0), err: boom}},
	}
	for _, tc := range failing {
		t.Run(tc.name, func(t *testing.T) {
			got, err := measureIdleCPUWindows(context.Background(), tc.cpu, tc.rss, 1, 30*time.Second, 10*time.Second, 0, tc.clk)
			if err == nil || got != nil {
				t.Fatalf("got %v, %v", got, err)
			}
		})
	}
}

func TestIdleCPUWindowsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cpu := &idleCPUFake{samples: []observability.CPUTimeSample{cpuSample(0, 0)}}
	rss := &resourceFake{samples: []observability.ProcSample{sample(1, 1, 0)}}
	got, err := measureIdleCPUWindows(ctx, cpu, rss, 1, 30*time.Second, 10*time.Second, 0, &idleClock{now: time.Unix(0, 0)})
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
}

// TestIdleCPUWindowsRejectsAShortWindow pins the guarantee that a window
// covers at least the requested length. The clock of the sampler may run past
// the deadline while the last CPU reading is older; such a window must not
// produce a number.
func TestIdleCPUWindowsRejectsAShortWindow(t *testing.T) {
	cpu := &idleCPUFake{samples: []observability.CPUTimeSample{
		cpuSample(0, 0), cpuSample(10, 300*time.Millisecond), cpuSample(20, 600*time.Millisecond), cpuSample(25, 750*time.Millisecond),
	}}
	rss := &resourceFake{samples: []observability.ProcSample{sample(1, 100, 0), sample(2, 200, 0)}}
	clk := &idleClock{now: time.Unix(0, 0)}
	got, err := measureIdleCPUWindows(context.Background(), cpu, rss, 1, 30*time.Second, 10*time.Second, 0, clk)
	if err == nil || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
	if !strings.Contains(err.Error(), "want at least") {
		t.Fatalf("error %v does not come from the window length check", err)
	}
}

// TestIdleCPUWindowsRejectsCPUGoingBackwards pins the guard against a CPU
// time reading that is older than the previous one: every other input of this
// fixture is valid, so the regression check is the only guard that can fail.
func TestIdleCPUWindowsRejectsCPUGoingBackwards(t *testing.T) {
	cpu := &idleCPUFake{samples: []observability.CPUTimeSample{
		cpuSample(0, 0), cpuSample(10, time.Second), cpuSample(20, 0), cpuSample(30, time.Second),
	}}
	rss := &resourceFake{samples: []observability.ProcSample{sample(1, 100, 0), sample(2, 200, 0)}}
	clk := &idleClock{now: time.Unix(0, 0)}
	got, err := measureIdleCPUWindows(context.Background(), cpu, rss, 1, 30*time.Second, 10*time.Second, 0, clk)
	if err == nil || got != nil {
		t.Fatalf("got %v, %v", got, err)
	}
	if !strings.Contains(err.Error(), "backwards") {
		t.Fatalf("error %v does not come from the cpu regression check", err)
	}
}
