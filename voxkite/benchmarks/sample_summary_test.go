package benchmarks

import (
	"math"
	"reflect"
	"testing"
)

func TestNearestRankLargeCount(t *testing.T) {
	if got, want := nearestRank(math.MaxInt, 50), math.MaxInt/2+1; got != want {
		t.Errorf("median rank = %d, want %d", got, want)
	}
	if got := nearestRank(math.MaxInt, 100); got != math.MaxInt {
		t.Errorf("maximum rank = %d, want %d", got, math.MaxInt)
	}
}

func TestSummarizeSamplesSingle(t *testing.T) {
	got, err := summarizeSamples([]float64{5})
	if err != nil {
		t.Fatalf("summarizeSamples: %v", err)
	}
	want := sampleSummary{count: 1, min: 5, p50: 5, p95: 5, max: 5}
	if got != want {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
}

func TestSummarizeSamplesUnsortedKeepsInputImmutable(t *testing.T) {
	input := []float64{3, 1, 2}
	original := append([]float64(nil), input...)

	got, err := summarizeSamples(input)
	if err != nil {
		t.Fatalf("summarizeSamples: %v", err)
	}
	want := sampleSummary{count: 3, min: 1, p50: 2, p95: 3, max: 3}
	if got != want {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
	if !reflect.DeepEqual(input, original) {
		t.Fatalf("input mutated: got %v, want %v", input, original)
	}
}

func TestSummarizeSamplesDuplicates(t *testing.T) {
	got, err := summarizeSamples([]float64{2, 2, 2, 5})
	if err != nil {
		t.Fatalf("summarizeSamples: %v", err)
	}
	// nearest-rank: rank(p50)=ceil(4*0.50)=2 -> 2; rank(p95)=ceil(4*0.95)=4 -> 5
	want := sampleSummary{count: 4, min: 2, p50: 2, p95: 5, max: 5}
	if got != want {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
}

func TestSummarizeSamplesNearestRankDistinguishesFromInterpolation(t *testing.T) {
	// Twenty distinct samples 1..20 in scrambled order.
	input := []float64{
		11, 3, 20, 7, 1, 14, 9, 17, 2, 6,
		19, 4, 12, 8, 15, 5, 18, 10, 16, 13,
	}
	got, err := summarizeSamples(input)
	if err != nil {
		t.Fatalf("summarizeSamples: %v", err)
	}
	// nearest-rank: p50 = sorted[ceil(20*0.50)-1] = sorted[9] = 10,
	// p95 = sorted[ceil(20*0.95)-1] = sorted[18] = 19.
	// Linear interpolation would yield 10.5 and 19.05 instead.
	want := sampleSummary{count: 20, min: 1, p50: 10, p95: 19, max: 20}
	if got != want {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
}

func TestSummarizeSamplesZeroIsValid(t *testing.T) {
	got, err := summarizeSamples([]float64{0, 1})
	if err != nil {
		t.Fatalf("summarizeSamples: %v", err)
	}
	want := sampleSummary{count: 2, min: 0, p50: 0, p95: 1, max: 1}
	if got != want {
		t.Fatalf("summary = %+v, want %+v", got, want)
	}
}

func TestSummarizeSamplesRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name    string
		samples []float64
	}{
		{name: "empty", samples: nil},
		{name: "empty slice", samples: []float64{}},
		{name: "nan", samples: []float64{1, math.NaN(), 2}},
		{name: "positive inf", samples: []float64{1, math.Inf(1), 2}},
		{name: "negative inf", samples: []float64{math.Inf(-1), 1}},
		{name: "negative", samples: []float64{1, -0.5, 2}},
		{name: "negative only", samples: []float64{-1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := summarizeSamples(tc.samples)
			if err == nil {
				t.Fatalf("expected error, got summary %+v", got)
			}
			if got != (sampleSummary{}) {
				t.Fatalf("expected zero summary on error, got %+v", got)
			}
		})
	}
}

func TestSummarizeSamplesInvalidInputLeavesCallerSliceUnchanged(t *testing.T) {
	input := []float64{3, math.NaN(), 1}
	original := append([]float64(nil), input...)

	if _, err := summarizeSamples(input); err == nil {
		t.Fatal("expected error")
	}
	if !sameFloats(input, original) {
		t.Fatalf("input mutated: got %v, want %v", input, original)
	}
}

// sameFloats compares two float slices element-wise, treating NaN as equal to
// NaN (reflect.DeepEqual does not).
func sameFloats(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.IsNaN(a[i]) && math.IsNaN(b[i]) {
			continue
		}
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
