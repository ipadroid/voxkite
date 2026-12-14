package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHealthReportsTheServerStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" {
			t.Errorf("path = %q, want /health", r.URL.Path)
		}
		fmt.Fprint(w, "{\"status\":\"ok\"}")
	}))
	defer srv.Close()

	body, err := NewClient(srv.URL, 5*time.Second).Health(context.Background())
	if err != nil {
		t.Fatalf("Health: %v", err)
	}
	if !strings.Contains(body, "ok") {
		t.Errorf("body = %q, want it to mention ok", body)
	}
}

func TestPropsReadsSlotsAndBuildInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "{\"total_slots\":1,\"build_info\":\"b13051-fd214da4e\",\"model_path\":\"/models/a.gguf\",\"default_generation_settings\":{\"n_ctx\":2048}}")
	}))
	defer srv.Close()

	props, err := NewClient(srv.URL, 5*time.Second).Props(context.Background())
	if err != nil {
		t.Fatalf("Props: %v", err)
	}
	if props.TotalSlots != 1 {
		t.Errorf("total slots = %d, want 1", props.TotalSlots)
	}
	if props.BuildInfo != "b13051-fd214da4e" {
		t.Errorf("build info = %q, want b13051-fd214da4e", props.BuildInfo)
	}
}

func TestChatReadsContentUsageAndTimings(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"你好\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":94,\"completion_tokens\":16,\"total_tokens\":110},\"timings\":{\"cache_n\":0,\"prompt_n\":94,\"prompt_ms\":539.011,\"prompt_per_second\":174.39,\"predicted_n\":16,\"predicted_ms\":348.481,\"predicted_per_second\":43.04}}")
	}))
	defer srv.Close()

	m, err := NewClient(srv.URL, 5*time.Second).Chat(context.Background(), ChatRequest{Model: "m", Messages: []Message{{Role: "user", Content: "x"}}})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if m.Content != "你好" {
		t.Errorf("content = %q, want 你好", m.Content)
	}
	if m.Usage.PromptTokens != 94 || m.Usage.CompletionTokens != 16 {
		t.Errorf("usage = %+v, want 94 prompt and 16 completion tokens", m.Usage)
	}
	if m.Timings.PromptPerSecond <= 0 || m.Timings.PredictedPerSecond <= 0 {
		t.Errorf("timings = %+v, want positive token rates", m.Timings)
	}
	if m.ReasoningContentPresent {
		t.Error("reasoning content reported although the server sent none")
	}
}

func TestChatDetectsReasoningContent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "{\"choices\":[{\"message\":{\"role\":\"assistant\",\"content\":\"你好\",\"reasoning_content\":\"thinking hard\"},\"finish_reason\":\"stop\"}]}")
	}))
	defer srv.Close()

	m, err := NewClient(srv.URL, 5*time.Second).Chat(context.Background(), ChatRequest{Model: "m"})
	if err != nil {
		t.Fatalf("Chat: %v", err)
	}
	if !m.ReasoningContentPresent {
		t.Fatal("reasoning content was not detected")
	}
	if m.ReasoningContent != "thinking hard" {
		t.Errorf("reasoning content = %q, want %q", m.ReasoningContent, "thinking hard")
	}
}

func TestChatFailsOnAnErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "{\"error\":\"bad\"}")
	}))
	defer srv.Close()

	if _, err := NewClient(srv.URL, 5*time.Second).Chat(context.Background(), ChatRequest{Model: "m"}); err == nil {
		t.Fatal("Chat accepted an error status")
	}
}

func TestChatStreamMeasuresTimeToFirstToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("the test server does not flush")
			return
		}
		write := func(v any) {
			b, _ := json.Marshal(v)
			fmt.Fprint(w, "data: ", string(b), "\n\n")
			flusher.Flush()
		}
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"role": "assistant"}}}})
		time.Sleep(120 * time.Millisecond)
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "你好"}}}})
		time.Sleep(120 * time.Millisecond)
		write(map[string]any{"choices": []any{map[string]any{"delta": map[string]any{"content": "世界"}}}})
		write(map[string]any{"timings": map[string]any{"predicted_n": 4, "predicted_per_second": 42.5}})
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	s, err := NewClient(srv.URL, 5*time.Second).ChatStream(context.Background(), ChatRequest{Model: "m", Stream: true})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if s.Content != "你好世界" {
		t.Errorf("content = %q, want 你好世界", s.Content)
	}
	if s.TTFTMS < 100 {
		t.Errorf("ttft = %v ms, want at least the 120 ms delay", s.TTFTMS)
	}
	if s.DurationMS < s.TTFTMS {
		t.Errorf("duration %v ms is shorter than the ttft %v ms", s.DurationMS, s.TTFTMS)
	}
	if s.Timings.PredictedPerSecond != 42.5 {
		t.Errorf("predicted per second = %v, want 42.5", s.Timings.PredictedPerSecond)
	}
	if s.Chunks < 3 {
		t.Errorf("chunks = %d, want at least 3", s.Chunks)
	}
}

func TestChatStreamDetectsReasoningAndThinkTags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, _ := w.(http.Flusher)
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"thought\"}}]}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"<think>x</think>hello\"}}]}\n\n")
		flusher.Flush()
		fmt.Fprint(w, "data: [DONE]\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	s, err := NewClient(srv.URL, 5*time.Second).ChatStream(context.Background(), ChatRequest{Model: "m", Stream: true})
	if err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	if !s.ReasoningContentPresent {
		t.Error("reasoning content was not detected in the stream")
	}
	if !s.ContainsThinkTag {
		t.Error("the <think> tag was not detected in the stream")
	}
}
