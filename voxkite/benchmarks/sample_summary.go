package benchmarks

import (
	"errors"
	"math"
	"sort"
)

// sampleSummary aggregates benchmark samples that belong to the same metric and
// the same run state. The min, percentiles and max retain the input unit.
type sampleSummary struct {
	count int
	min   float64
	p50   float64
	p95   float64
	max   float64
}

// summarizeSamples computes count, min, max and the nearest-rank P50/P95 of the
// given samples.
//
// Percentiles use the nearest-rank definition: after sorting the samples in
// ascending order and numbering them from one, the q-quantile is the sample at
// rank ceil(n*q). With n=20 that gives P50 = rank 10 and P95 = rank 19, which
// distinguishes nearest-rank from linear interpolation (10.5 and 19.05).
// With one sample, the min, percentiles and max all equal that sample.
//
// The input slice is copied before sorting, so the caller's slice is never
// modified.
//
// An empty sample set, a NaN, an infinity or a negative value is rejected with
// an error and a zero summary; zero is a valid sample.
func summarizeSamples(samples []float64) (sampleSummary, error) {
	if len(samples) == 0 {
		return sampleSummary{}, errors.New("summarize samples: no samples")
	}
	ordered := make([]float64, len(samples))
	copy(ordered, samples)
	for _, v := range ordered {
		if math.IsNaN(v) {
			return sampleSummary{}, errors.New("summarize samples: NaN sample")
		}
		if math.IsInf(v, 0) {
			return sampleSummary{}, errors.New("summarize samples: infinite sample")
		}
		if v < 0 {
			return sampleSummary{}, errors.New("summarize samples: negative sample")
		}
	}
	sort.Float64s(ordered)

	n := len(ordered)
	return sampleSummary{
		count: n,
		min:   ordered[0],
		p50:   ordered[nearestRank(n, 50)-1],
		p95:   ordered[nearestRank(n, 95)-1],
		max:   ordered[n-1],
	}, nil
}

// nearestRank returns the one-based rank of the sample at the nearest-rank
// position for the quantile q/100, i.e. rank ceil(n*q/100) counted from one.
// Split n before multiplying so the arithmetic fits in int for q in [1, 100].
func nearestRank(n, q int) int {
	return (n/100)*q + ((n%100)*q+99)/100
}
