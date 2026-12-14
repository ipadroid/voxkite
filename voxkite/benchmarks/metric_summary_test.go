package benchmarks

import (
	"math"
	"reflect"
	"strings"
	"testing"
)

func TestSummarizeMetricsGroupsAndOrders(t *testing.T) {
	samples := []benchmarkSample{{"z", true, 9}, {"a", true, 4}, {"a", false, 3}, {"z", false, 8}, {"a", false, 1}, {"a", true, 2}}
	original := append([]benchmarkSample(nil), samples...)
	got, err := summarizeMetrics(samples)
	if err != nil {
		t.Fatal(err)
	}
	want := []metricSummary{
		{"a", false, sampleSummary{2, 1, 1, 3, 3}},
		{"a", true, sampleSummary{2, 2, 2, 4, 4}},
		{"z", false, sampleSummary{1, 8, 8, 8, 8}},
		{"z", true, sampleSummary{1, 9, 9, 9, 9}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
	if !reflect.DeepEqual(samples, original) {
		t.Fatalf("input changed: %#v", samples)
	}
	again, err := summarizeMetrics(samples)
	if err != nil || !reflect.DeepEqual(got, again) {
		t.Fatalf("nondeterministic: %#v, %v", again, err)
	}
}

func TestSummarizeMetricsNearestRankAndName(t *testing.T) {
	var samples []benchmarkSample
	for i := 20; i >= 1; i-- {
		samples = append(samples, benchmarkSample{" metric ", false, float64(i)})
	}
	got, err := summarizeMetrics(samples)
	if err != nil {
		t.Fatal(err)
	}
	want := []metricSummary{{" metric ", false, sampleSummary{20, 1, 10, 19, 20}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestSummarizeMetricsRejectsInvalid(t *testing.T) {
	tests := []struct {
		name     string
		samples  []benchmarkSample
		contains []string
	}{
		{"empty", nil, nil},
		{"empty name", []benchmarkSample{{"valid", false, 1}, {"", false, 1}}, nil},
		{"blank name", []benchmarkSample{{"valid", false, 1}, {" \t\n", true, 1}}, nil},
		{"negative after valid group", []benchmarkSample{{"first", false, 1}, {"second", false, -1}}, []string{"second", "cold"}},
		{"nan", []benchmarkSample{{"valid", false, 1}, {"bad", true, math.NaN()}}, []string{"bad", "warm"}},
		{"positive infinity", []benchmarkSample{{"bad", true, math.Inf(1)}}, []string{"bad", "warm"}},
		{"negative infinity", []benchmarkSample{{"bad", false, math.Inf(-1)}}, []string{"bad", "cold"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := summarizeMetrics(tt.samples)
			if err == nil || got != nil {
				t.Fatalf("got %#v, %v; want nil and error", got, err)
			}
			for _, part := range tt.contains {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("error %q lacks %q", err, part)
				}
			}
		})
	}
}
