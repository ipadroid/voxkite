package benchmarks

import (
	"context"
	"errors"
	"testing"
	"time"

	vclock "github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/observability"
)

type workloadTimer struct{ ch chan time.Time }

func (t *workloadTimer) C() <-chan time.Time      { return t.ch }
func (t *workloadTimer) Stop() bool               { return true }
func (t *workloadTimer) Reset(time.Duration) bool { return true }

type workloadClock struct {
	timer *workloadTimer
	ready chan struct{}
}

func (c *workloadClock) Now() time.Time                             { return time.Time{} }
func (c *workloadClock) NewTimer(time.Duration) vclock.Timer        { close(c.ready); return c.timer }
func (c *workloadClock) Sleep(context.Context, time.Duration) error { return nil }

type workloadStats struct {
	samples []observability.ProcSample
	calls   chan int
	fail    int
	n       int
}

func (s *workloadStats) Sample() (observability.ProcSample, error) {
	s.n++
	if s.calls != nil {
		s.calls <- s.n
	}
	if s.n == s.fail {
		return observability.ProcSample{}, errors.New("sample failed")
	}
	return s.samples[s.n-1], nil
}
func workloadSamples() []observability.ProcSample {
	base := time.Unix(1, 0)
	return []observability.ProcSample{{At: base, RSSBytes: 10, CPUTime: time.Second}, {At: base.Add(time.Second), RSSBytes: 30, CPUTime: 2 * time.Second}, {At: base.Add(2 * time.Second), RSSBytes: 20, CPUTime: 4 * time.Second}}
}
func workloadTestClock() *workloadClock {
	return &workloadClock{timer: &workloadTimer{ch: make(chan time.Time)}, ready: make(chan struct{})}
}
func TestProcessWorkloadWindow(t *testing.T) {
	c := workloadTestClock()
	s := &workloadStats{samples: workloadSamples(), calls: make(chan int)}
	started := make(chan struct{})
	finish := make(chan struct{})
	done := make(chan struct{})
	var got processResources
	var count int
	var err error
	go func() {
		got, count, err = sampleProcessWorkload(context.Background(), s, time.Second, c, func(context.Context) error { close(started); <-finish; return nil })
		close(done)
	}()
	if <-s.calls != 1 {
		t.Fatal("missing baseline")
	}
	<-started
	<-c.ready
	c.timer.ch <- time.Time{}
	if <-s.calls != 2 {
		t.Fatal("missing periodic sample")
	}
	close(finish)
	if <-s.calls != 3 {
		t.Fatal("missing final sample")
	}
	<-done
	if err != nil || count != 1 || got.peakRSSBytes != 30 || got.steadyRSSBytes != 20 || got.cpuPercent != 150 {
		t.Fatalf("got %+v count=%d err=%v", got, count, err)
	}
}
func TestProcessWorkloadFailures(t *testing.T) {
	t.Run("baseline", func(t *testing.T) {
		s := &workloadStats{fail: 1}
		called := false
		got, n, err := sampleProcessWorkload(context.Background(), s, time.Second, workloadTestClock(), func(context.Context) error { called = true; return nil })
		if err == nil || called || got != (processResources{}) || n != 0 {
			t.Fatal(got, n, err, called)
		}
	})
	for _, cancelCase := range []bool{false, true} {
		t.Run(map[bool]string{false: "sampling", true: "cancel"}[cancelCase], func(t *testing.T) {
			c := workloadTestClock()
			s := &workloadStats{samples: workloadSamples(), fail: 2}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := make(chan struct{})
			exited := make(chan struct{})
			done := make(chan struct{})
			var got processResources
			var n int
			var err error
			go func() {
				got, n, err = sampleProcessWorkload(ctx, s, time.Second, c, func(ctx context.Context) error { close(started); <-ctx.Done(); close(exited); return ctx.Err() })
				close(done)
			}()
			<-started
			<-c.ready
			if cancelCase {
				cancel()
			} else {
				c.timer.ch <- time.Time{}
			}
			<-done
			select {
			case <-exited:
			default:
				t.Fatal("work not joined")
			}
			if err == nil || got != (processResources{}) || n != 0 {
				t.Fatal(got, n, err)
			}
		})
	}
	t.Run("work", func(t *testing.T) {
		s := &workloadStats{samples: workloadSamples()}
		got, n, err := sampleProcessWorkload(context.Background(), s, time.Second, workloadTestClock(), func(context.Context) error { return errors.New("work") })
		if err == nil || got != (processResources{}) || n != 0 {
			t.Fatal(got, n, err)
		}
	})
	t.Run("time reversal", func(t *testing.T) {
		samples := workloadSamples()
		samples[1].At = samples[0].At
		s := &workloadStats{samples: samples}
		got, n, err := sampleProcessWorkload(context.Background(), s, time.Second, workloadTestClock(), func(context.Context) error { return nil })
		if err == nil || got != (processResources{}) || n != 0 {
			t.Fatal(got, n, err)
		}
	})
}
