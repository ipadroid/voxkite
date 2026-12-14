package observability

import (
	"math"
	"sync"
	"sync/atomic"
)

// defaultLatencyBuckets holds the default histogram bucket upper bounds in
// seconds. It is never mutated in place; DefaultLatencyBuckets returns copies.
var defaultLatencyBuckets = []float64{
	0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 300,
}

// DefaultLatencyBuckets returns the default histogram bucket upper bounds in
// seconds: 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60
// and 300. The returned slice is a fresh copy on every call.
func DefaultLatencyBuckets() []float64 {
	out := make([]float64, len(defaultLatencyBuckets))
	copy(out, defaultLatencyBuckets)
	return out
}

// Counter is a monotonically increasing metric. Its value is updated with
// atomic operations, so a counter may be shared between goroutines.
//
// A Counter obtained from Registry.Counter is always safe for concurrent use.
// The zero value and the shared no-op counter discard every update.
type Counter struct {
	name    string
	labels  []Label
	bits    atomic.Uint64
	invalid *Counter
	noop    bool
}

// Inc increments the counter by one.
func (c *Counter) Inc() {
	if c == nil || c.noop {
		return
	}
	c.add(1)
}

// Add increments the counter by delta.
//
// A negative, NaN or infinite delta is discarded and counted in
// voxkite_metrics_invalid_total: a counter never decreases and never holds a
// value that cannot be exported.
func (c *Counter) Add(delta float64) {
	if c == nil || c.noop {
		return
	}
	if math.IsNaN(delta) || math.IsInf(delta, 0) || delta < 0 {
		c.reportInvalid()
		return
	}
	c.add(delta)
}

// Value returns the current counter value.
func (c *Counter) Value() float64 {
	if c == nil || c.noop {
		return 0
	}
	return math.Float64frombits(c.bits.Load())
}

func (c *Counter) add(delta float64) {
	for {
		old := c.bits.Load()
		next := math.Float64frombits(old) + delta
		if c.bits.CompareAndSwap(old, math.Float64bits(next)) {
			return
		}
	}
}

func (c *Counter) reportInvalid() {
	if c.invalid != nil {
		c.invalid.Inc()
	}
}

// Gauge is a metric that can go up and down. Its value is updated with atomic
// operations, so a gauge may be shared between goroutines.
//
// A Gauge obtained from Registry.Gauge is always safe for concurrent use.
// The zero value and the shared no-op gauge discard every update.
type Gauge struct {
	name    string
	labels  []Label
	bits    atomic.Uint64
	invalid *Counter
	noop    bool
}

// Set replaces the gauge value.
//
// A NaN or infinite value is discarded and counted in
// voxkite_metrics_invalid_total.
func (g *Gauge) Set(v float64) {
	if g == nil || g.noop {
		return
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		g.reportInvalid()
		return
	}
	g.bits.Store(math.Float64bits(v))
}

// Add adds delta to the gauge value. A negative delta is allowed.
//
// A NaN or infinite delta is discarded and counted in
// voxkite_metrics_invalid_total.
func (g *Gauge) Add(delta float64) {
	if g == nil || g.noop {
		return
	}
	if math.IsNaN(delta) || math.IsInf(delta, 0) {
		g.reportInvalid()
		return
	}
	for {
		old := g.bits.Load()
		next := math.Float64frombits(old) + delta
		if g.bits.CompareAndSwap(old, math.Float64bits(next)) {
			return
		}
	}
}

// Value returns the current gauge value.
func (g *Gauge) Value() float64 {
	if g == nil || g.noop {
		return 0
	}
	return math.Float64frombits(g.bits.Load())
}

func (g *Gauge) reportInvalid() {
	if g.invalid != nil {
		g.invalid.Inc()
	}
}

// Histogram records the distribution of observed values in fixed buckets.
//
// A Histogram obtained from Registry.Histogram is always safe for concurrent
// use. The zero value and the shared no-op histogram discard every
// observation.
type Histogram struct {
	name    string
	labels  []Label
	invalid *Counter
	noop    bool

	mu     sync.Mutex
	bounds []float64
	counts []uint64
	count  uint64
	sum    float64
}

// Observe records one observation.
//
// A NaN or infinite observation is discarded and counted in
// voxkite_metrics_invalid_total.
func (h *Histogram) Observe(v float64) {
	if h == nil || h.noop {
		return
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		h.reportInvalid()
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.count++
	h.sum += v
	idx := sortSearchFloat64(h.bounds, v)
	if idx < len(h.counts) {
		h.counts[idx]++
	}
}

// Count returns the number of recorded observations.
func (h *Histogram) Count() uint64 {
	if h == nil || h.noop {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.count
}

// Sum returns the sum of all recorded observations.
func (h *Histogram) Sum() float64 {
	if h == nil || h.noop {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sum
}

// Buckets returns the bucket upper bounds in ascending order together with
// their cumulative observation counts. The returned slice is a fresh copy.
func (h *Histogram) Buckets() []Bucket {
	if h == nil || h.noop {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([]Bucket, len(h.bounds))
	var cumulative uint64
	for i, bound := range h.bounds {
		cumulative += h.counts[i]
		out[i] = Bucket{UpperBound: bound, CumulativeCount: cumulative}
	}
	return out
}

// Quantile returns the estimated q-quantile of the recorded observations.
//
// The estimate interpolates linearly inside the bucket that holds the
// requested rank. A q outside [0,1] and an empty histogram both return 0.
func (h *Histogram) Quantile(q float64) float64 {
	if h == nil || h.noop {
		return 0
	}
	if math.IsNaN(q) || q < 0 || q > 1 {
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.count == 0 {
		return 0
	}
	target := q * float64(h.count)
	if target <= 0 {
		return 0
	}
	prevBound := 0.0
	var prevCount uint64
	for i, bound := range h.bounds {
		cumulative := prevCount + h.counts[i]
		if float64(cumulative) >= target {
			if cumulative == prevCount {
				return bound
			}
			frac := (target - float64(prevCount)) / float64(cumulative-prevCount)
			return prevBound + (bound-prevBound)*frac
		}
		prevBound = bound
		prevCount = cumulative
	}
	// Observations above the largest bucket: report the largest bound.
	return prevBound
}

func (h *Histogram) reportInvalid() {
	if h.invalid != nil {
		h.invalid.Inc()
	}
}

// sortSearchFloat64 returns the index of the first element of a that is
// greater than or equal to v, or len(a) when no such element exists.
// The slice a must be sorted in ascending order.
func sortSearchFloat64(a []float64, v float64) int {
	lo, hi := 0, len(a)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if a[mid] < v {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo
}
