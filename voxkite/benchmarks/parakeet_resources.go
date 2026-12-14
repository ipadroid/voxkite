package benchmarks

import (
	"fmt"
	"sort"
	"time"
)

type resourceSample struct {
	modelID  string
	threads  int
	phase    string
	elapsed  time.Duration
	audio    time.Duration
	rssBytes int64
	success  bool
}

type resourceStats struct {
	elapsedNanoseconds sampleSummary
	rtf                sampleSummary // Dimensionless elapsed / audio duration.
	rssBytes           sampleSummary
}

type resourceGroup struct {
	modelID            string
	threads            int
	phase              string
	attempts, failures int
	stats              *resourceStats // nil when there are no successful samples.
}

// aggregateResources validates and groups synthetic samples without modifying them.
// Successful elapsed durations are summarized in nanoseconds and RSS in bytes.
func aggregateResources(samples []resourceSample) ([]resourceGroup, error) {
	type key struct {
		modelID string
		threads int
		phase   string
	}
	type accumulator struct {
		group             resourceGroup
		elapsed, rtf, rss []float64
	}
	groups := make(map[key]*accumulator)
	for i, s := range samples {
		if s.modelID != "sensevoice-int8" && s.modelID != "parakeet-tdt-0.6b-v3-int8" {
			return nil, fmt.Errorf("sample %d: invalid model ID", i)
		}
		if s.threads <= 0 {
			return nil, fmt.Errorf("sample %d: invalid thread count", i)
		}
		if s.phase != "cold" && s.phase != "warm" {
			return nil, fmt.Errorf("sample %d: invalid phase", i)
		}
		if s.success && (s.elapsed < 0 || s.audio <= 0 || s.rssBytes < 0) {
			return nil, fmt.Errorf("sample %d: invalid successful measurements", i)
		}
		k := key{s.modelID, s.threads, s.phase}
		g := groups[k]
		if g == nil {
			g = &accumulator{group: resourceGroup{modelID: s.modelID, threads: s.threads, phase: s.phase}}
			groups[k] = g
		}
		g.group.attempts++
		if !s.success {
			g.group.failures++
			continue
		}
		g.elapsed = append(g.elapsed, float64(s.elapsed))
		g.rtf = append(g.rtf, float64(s.elapsed)/float64(s.audio))
		g.rss = append(g.rss, float64(s.rssBytes))
	}
	keys := make([]key, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].modelID != keys[j].modelID {
			return keys[i].modelID < keys[j].modelID
		}
		if keys[i].threads != keys[j].threads {
			return keys[i].threads < keys[j].threads
		}
		return keys[i].phase < keys[j].phase
	})
	result := make([]resourceGroup, 0, len(keys))
	for _, k := range keys {
		g := groups[k]
		if len(g.elapsed) != 0 {
			elapsed, err := summarizeSamples(g.elapsed)
			if err != nil {
				return nil, fmt.Errorf("elapsed summary: %w", err)
			}
			rtf, err := summarizeSamples(g.rtf)
			if err != nil {
				return nil, fmt.Errorf("RTF summary: %w", err)
			}
			rss, err := summarizeSamples(g.rss)
			if err != nil {
				return nil, fmt.Errorf("RSS summary: %w", err)
			}
			g.group.stats = &resourceStats{elapsed, rtf, rss}
		}
		result = append(result, g.group)
	}
	return result, nil
}
