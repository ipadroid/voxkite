package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func fakeLLMServer(t *testing.T, reply func(raw string) string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		raw := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				raw = m.Content
			}
		}
		body := map[string]any{
			"choices": []any{map[string]any{
				"message":       map[string]any{"role": "assistant", "content": reply(raw)},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{"prompt_tokens": 90, "completion_tokens": 12, "total_tokens": 102},
			"timings": map[string]any{
				"cache_n": 0, "prompt_n": 90, "prompt_ms": 500,
				"prompt_per_second": 180, "predicted_n": 12, "predicted_ms": 300,
				"predicted_per_second": 40,
			},
		}
		b, _ := json.Marshal(body)
		fmt.Fprint(w, string(b))
	}))
}

func TestRunSamplesScoresEverySample(t *testing.T) {
	srv := fakeLLMServer(t, func(raw string) string { return "改好的文本。" })
	defer srv.Close()

	samples := []Sample{
		{ID: "a", Dimension: DimHallucination, RawText: "原始", MustKeep: []string{"原始"}},
		{ID: "b", Dimension: DimHallucination, RawText: "第二条", MustKeep: []string{"第二条"}},
	}
	results, err := RunSamples(context.Background(), RunOptions{
		Client:  NewClient(srv.URL, 10*time.Second),
		Samples: samples,
		Request: DefaultRequestOptions(),
	})
	if err != nil {
		t.Fatalf("RunSamples: %v", err)
	}
	if len(results) != len(samples) {
		t.Fatalf("results = %d, want %d", len(results), len(samples))
	}
	for _, r := range results {
		if r.Chat.Content != "改好的文本。" {
			t.Errorf("sample %q content = %q", r.SampleID, r.Chat.Content)
		}
		if r.Chat.Usage.PromptTokens != 90 {
			t.Errorf("sample %q usage = %+v", r.SampleID, r.Chat.Usage)
		}
		if r.Chat.Timings.PredictedPerSecond != 40 {
			t.Errorf("sample %q timings = %+v", r.SampleID, r.Chat.Timings)
		}
		if !r.Thinking.Disabled {
			t.Errorf("sample %q reports thinking as enabled", r.SampleID)
		}
		if r.Passed {
			t.Errorf("sample %q passed although the model dropped the required text", r.SampleID)
		}
	}
}

func TestRunSamplesReportsPassingSamples(t *testing.T) {
	srv := fakeLLMServer(t, func(raw string) string { return raw + "。" })
	defer srv.Close()

	samples := []Sample{{ID: "a", Dimension: DimHallucination, RawText: "原始"}}
	results, err := RunSamples(context.Background(), RunOptions{
		Client:  NewClient(srv.URL, 10*time.Second),
		Samples: samples,
		Request: DefaultRequestOptions(),
	})
	if err != nil {
		t.Fatalf("RunSamples: %v", err)
	}
	if !results[0].Passed {
		t.Fatalf("sample failed: %v", results[0].Evaluation.FailureReasons)
	}
}

func TestAggregateComputesDimensionPassRates(t *testing.T) {
	results := []SampleResult{
		{SampleID: "a", Dimension: DimHallucination, Passed: true},
		{SampleID: "b", Dimension: DimHallucination, Passed: false},
		{SampleID: "c", Dimension: DimFillerDedup, Passed: true},
	}
	stats := Aggregate(results)
	if len(stats) != 2 {
		t.Fatalf("stats = %d, want 2", len(stats))
	}
	byDim := map[string]DimensionStat{}
	for _, s := range stats {
		byDim[s.Dimension] = s
	}
	hall := byDim[DimHallucination]
	if hall.Total != 2 || hall.Passed != 1 {
		t.Errorf("hallucination stats = %+v, want 2 total and 1 passed", hall)
	}
	if hall.PassRate != 0.5 {
		t.Errorf("pass rate = %v, want 0.5", hall.PassRate)
	}
	filler := byDim[DimFillerDedup]
	if filler.PassRate != 1 {
		t.Errorf("pass rate = %v, want 1", filler.PassRate)
	}
}

func TestMedianHelper(t *testing.T) {
	got := Median([]float64{3, 1, 2})
	if got != 2 {
		t.Errorf("median = %v, want 2", got)
	}
	if got := Median(nil); got != 0 {
		t.Errorf("median of an empty set = %v, want 0", got)
	}
}
