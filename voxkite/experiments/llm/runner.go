package llm

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ThinkingReport records whether the reasoning of the model was really off.
type ThinkingReport struct {
	ReasoningContentPresent bool   `json:"reasoning_content_present"`
	ReasoningContent        string `json:"reasoning_content"`
	ContainsThinkTag        bool   `json:"contains_think_tag"`
	Disabled                bool   `json:"disabled"`
}

// SampleResult holds the raw measurements and the verdict of one sample.
type SampleResult struct {
	SampleID   string         `json:"sample_id"`
	Dimension  string         `json:"dimension"`
	RawText    string         `json:"raw_text"`
	Output     string         `json:"output"`
	Passed     bool           `json:"passed"`
	Evaluation Evaluation     `json:"evaluation"`
	Chat       ChatMetrics    `json:"chat"`
	Stream     *StreamMetrics `json:"stream,omitempty"`
	Thinking   ThinkingReport `json:"thinking"`
}

// RunOptions holds the parameters of one benchmark pass.
type RunOptions struct {
	Client  *Client
	Model   string
	Samples []Sample
	Request RequestOptions
	// MeasureStream runs a second, streaming request per sample to measure
	// the time to the first token.
	MeasureStream bool
}

// RunSamples sends every sample to the server and scores the answers.
func RunSamples(ctx context.Context, opts RunOptions) ([]SampleResult, error) {
	if opts.Client == nil {
		return nil, errors.New("a client is required")
	}
	results := make([]SampleResult, 0, len(opts.Samples))
	for _, sample := range opts.Samples {
		request := BuildChatRequest(opts.Model, sample.RawText, opts.Request)
		chat, err := opts.Client.Chat(ctx, request)
		if err != nil {
			return nil, fmt.Errorf("sample %q: %w", sample.ID, err)
		}
		result := SampleResult{
			SampleID:  sample.ID,
			Dimension: sample.Dimension,
			RawText:   sample.RawText,
			Output:    chat.Content,
			Chat:      chat,
		}
		if chat.ReasoningContentPresent {
			result.Thinking.ReasoningContentPresent = true
			result.Thinking.ReasoningContent = chat.ReasoningContent
		}
		if strings.Contains(chat.Content, "<think>") || strings.Contains(chat.Content, "</think>") {
			result.Thinking.ContainsThinkTag = true
		}
		if opts.MeasureStream {
			stream, err := opts.Client.ChatStream(ctx, request)
			if err != nil {
				return nil, fmt.Errorf("sample %q: stream: %w", sample.ID, err)
			}
			result.Stream = &stream
			if stream.ReasoningContentPresent {
				result.Thinking.ReasoningContentPresent = true
				result.Thinking.ReasoningContent = stream.ReasoningContent
			}
			if stream.ContainsThinkTag {
				result.Thinking.ContainsThinkTag = true
			}
		}
		result.Thinking.Disabled = result.Thinking.ReasoningContent == "" && !result.Thinking.ContainsThinkTag
		result.Evaluation = Evaluate(sample, chat.Content)
		result.Passed = result.Evaluation.Passed
		results = append(results, result)
	}
	return results, nil
}

// DimensionStat holds the pass rate of one dimension.
type DimensionStat struct {
	Dimension string  `json:"dimension"`
	Total     int     `json:"total"`
	Passed    int     `json:"passed"`
	PassRate  float64 `json:"pass_rate"`
}

// Aggregate computes the pass rate of every dimension.
func Aggregate(results []SampleResult) []DimensionStat {
	var order []string
	byDimension := map[string]*DimensionStat{}
	for _, result := range results {
		stat, ok := byDimension[result.Dimension]
		if !ok {
			stat = &DimensionStat{Dimension: result.Dimension}
			byDimension[result.Dimension] = stat
			order = append(order, result.Dimension)
		}
		stat.Total++
		if result.Passed {
			stat.Passed++
		}
	}
	out := make([]DimensionStat, 0, len(order))
	for _, dimension := range order {
		stat := byDimension[dimension]
		if stat.Total > 0 {
			stat.PassRate = float64(stat.Passed) / float64(stat.Total)
		}
		out = append(out, *stat)
	}
	return out
}

// PassRateExcluding computes the pass rate of the results while ignoring the
// named check.
//
// The benchmark uses it to separate the verdict on invented content from the
// verdict on over-editing: the hallucination check also fires when a model
// replaces a wording by an equivalent one that introduces new characters.
func PassRateExcluding(results []SampleResult, checkName string) float64 {
	if len(results) == 0 {
		return 0
	}
	passed := 0
	for _, result := range results {
		ok := true
		for _, check := range result.Evaluation.Checks {
			if check.Name == checkName {
				continue
			}
			if !check.Passed {
				ok = false
				break
			}
		}
		if ok {
			passed++
		}
	}
	return float64(passed) / float64(len(results))
}

// Median returns the median of the values. It returns zero for an empty set.
func Median(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	middle := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[middle]
	}
	return (sorted[middle-1] + sorted[middle]) / 2
}
