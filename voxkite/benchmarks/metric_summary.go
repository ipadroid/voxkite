package benchmarks

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

type benchmarkSample struct {
	metric string
	warm   bool
	value  float64
}

type metricSummary struct {
	metric string
	warm   bool
	sampleSummary
}

// summarizeMetrics groups samples by their exact metric name and run state.
// It returns no partial results if any group is invalid.
func summarizeMetrics(samples []benchmarkSample) ([]metricSummary, error) {
	if len(samples) == 0 {
		return nil, errors.New("summarize metrics: no samples")
	}
	type key struct {
		metric string
		warm   bool
	}
	groups := make(map[key][]float64)
	for _, sample := range samples {
		if strings.TrimSpace(sample.metric) == "" {
			return nil, errors.New("summarize metrics: blank metric name")
		}
		k := key{sample.metric, sample.warm}
		groups[k] = append(groups[k], sample.value)
	}
	keys := make([]key, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].metric != keys[j].metric {
			return keys[i].metric < keys[j].metric
		}
		return !keys[i].warm && keys[j].warm
	})
	result := make([]metricSummary, 0, len(keys))
	for _, k := range keys {
		summary, err := summarizeSamples(groups[k])
		if err != nil {
			state := "cold"
			if k.warm {
				state = "warm"
			}
			return nil, fmt.Errorf("summarize metric %q (%s): %w", k.metric, state, err)
		}
		result = append(result, metricSummary{k.metric, k.warm, summary})
	}
	return result, nil
}
