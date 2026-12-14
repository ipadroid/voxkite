package observability

import (
	"math"
	"sync"
	"testing"
)

func nan() float64    { return math.NaN() }
func posInf() float64 { return math.Inf(1) }
func negInf() float64 { return math.Inf(-1) }

func TestConcurrentMetricUpdates(t *testing.T) {
	r := NewRegistry()
	c := r.Counter("voxkite_test_events_total")
	g := r.Gauge("voxkite_test_queue_depth")
	h := r.Histogram("voxkite_test_seconds")

	const goroutines = 16
	const iterations = 1000

	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				c.Inc()
				g.Add(1)
				h.Observe(0.01)
			}
		}()
	}
	wg.Wait()

	want := float64(goroutines * iterations)
	if got := c.Value(); got != want {
		t.Fatalf("counter value = %v, want %v", got, want)
	}
	if got := g.Value(); got != want {
		t.Fatalf("gauge value = %v, want %v", got, want)
	}
	if got := h.Count(); got != uint64(goroutines*iterations) {
		t.Fatalf("histogram count = %d, want %d", got, goroutines*iterations)
	}
}

func TestConcurrentRegistryAccess(t *testing.T) {
	r := NewRegistry()
	var wg sync.WaitGroup
	wg.Add(16)
	for i := 0; i < 16; i++ {
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				c := r.Counter("voxkite_test_events_total", Label{"kind", string(rune('a' + i%4))})
				c.Inc()
				r.Gauge("voxkite_test_queue_depth").Set(float64(j))
				r.Snapshot()
			}
		}(i)
	}
	wg.Wait()
}
