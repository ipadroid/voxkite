package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Client talks to one llama.cpp server over the loopback interface.
type Client struct {
	BaseURL    string
	HTTPClient *http.Client
}

// NewClient returns a client for the given base URL.
func NewClient(baseURL string, timeout time.Duration) *Client {
	return &Client{
		BaseURL:    strings.TrimRight(baseURL, "/"),
		HTTPClient: &http.Client{Timeout: timeout},
	}
}

// Usage holds the token accounting of a response.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	CachedTokens     int `json:"cached_tokens"`
}

// Timings holds the server side timings of a response.
type Timings struct {
	CacheN             int     `json:"cache_n"`
	PromptN            int     `json:"prompt_n"`
	PromptMS           float64 `json:"prompt_ms"`
	PromptPerSecond    float64 `json:"prompt_per_second"`
	PredictedN         int     `json:"predicted_n"`
	PredictedMS        float64 `json:"predicted_ms"`
	PredictedPerSecond float64 `json:"predicted_per_second"`
}

// Props holds the fields of /props the benchmark records.
type Props struct {
	TotalSlots                int    `json:"total_slots"`
	BuildInfo                 string `json:"build_info"`
	ModelPath                 string `json:"model_path"`
	ChatTemplate              string `json:"chat_template"`
	DefaultGenerationSettings struct {
		NCtx   int            `json:"n_ctx"`
		Params map[string]any `json:"params"`
	} `json:"default_generation_settings"`
}

// ChatMetrics holds the measurements of one non streaming request.
type ChatMetrics struct {
	Content                 string  `json:"content"`
	ReasoningContentPresent bool    `json:"reasoning_content_present"`
	ReasoningContent        string  `json:"reasoning_content"`
	FinishReason            string  `json:"finish_reason"`
	Usage                   Usage   `json:"usage"`
	Timings                 Timings `json:"timings"`
	DurationMS              float64 `json:"duration_ms"`
	HTTPStatus              int     `json:"http_status"`
}

// StreamMetrics holds the measurements of one streaming request.
type StreamMetrics struct {
	Content                 string  `json:"content"`
	ReasoningContentPresent bool    `json:"reasoning_content_present"`
	ReasoningContent        string  `json:"reasoning_content"`
	ContainsThinkTag        bool    `json:"contains_think_tag"`
	TTFTMS                  float64 `json:"ttft_ms"`
	FirstByteMS             float64 `json:"first_byte_ms"`
	DurationMS              float64 `json:"duration_ms"`
	Chunks                  int     `json:"chunks"`
	Timings                 Timings `json:"timings"`
}

// chatResponse is the decoded body of a non streaming answer.
type chatResponse struct {
	Choices []struct {
		Message struct {
			Role             string  `json:"role"`
			Content          string  `json:"content"`
			ReasoningContent *string `json:"reasoning_content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		TotalTokens         int `json:"total_tokens"`
		PromptTokensDetails struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Timings Timings `json:"timings"`
}

// streamChunk is the decoded body of one server sent event.
type streamChunk struct {
	Choices []struct {
		Delta struct {
			Role             string  `json:"role"`
			Content          string  `json:"content"`
			ReasoningContent *string `json:"reasoning_content"`
		} `json:"delta"`
	} `json:"choices"`
	Timings *Timings `json:"timings"`
}

// Health returns the body of the health endpoint.
func (c *Client) Health(ctx context.Context) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/health", nil)
	if err != nil {
		return "", fmt.Errorf("build health request: %w", err)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("health request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read health response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("health returned status %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	return string(body), nil
}

// Props returns the properties of the running server.
func (c *Client) Props(ctx context.Context) (Props, error) {
	var props Props
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/props", nil)
	if err != nil {
		return props, fmt.Errorf("build props request: %w", err)
	}
	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return props, fmt.Errorf("props request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return props, fmt.Errorf("read props response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return props, fmt.Errorf("props returned status %d: %s", resp.StatusCode, truncate(string(body), 200))
	}
	if err := json.Unmarshal(body, &props); err != nil {
		return props, fmt.Errorf("decode props response: %w", err)
	}
	return props, nil
}

// Chat runs one non streaming chat completion.
func (c *Client) Chat(ctx context.Context, request ChatRequest) (ChatMetrics, error) {
	var metrics ChatMetrics
	body, err := json.Marshal(request)
	if err != nil {
		return metrics, fmt.Errorf("encode chat request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return metrics, fmt.Errorf("build chat request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")

	start := time.Now()
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return metrics, fmt.Errorf("chat request: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return metrics, fmt.Errorf("read chat response: %w", err)
	}
	metrics.DurationMS = float64(time.Since(start).Microseconds()) / 1000
	metrics.HTTPStatus = resp.StatusCode
	if resp.StatusCode != http.StatusOK {
		return metrics, fmt.Errorf("chat returned status %d: %s", resp.StatusCode, truncate(string(raw), 200))
	}

	var payload chatResponse
	if err := json.Unmarshal(raw, &payload); err != nil {
		return metrics, fmt.Errorf("decode chat response: %w", err)
	}
	if len(payload.Choices) == 0 {
		return metrics, fmt.Errorf("chat response carries no choice")
	}
	choice := payload.Choices[0]
	metrics.Content = choice.Message.Content
	metrics.FinishReason = choice.FinishReason
	if choice.Message.ReasoningContent != nil {
		metrics.ReasoningContentPresent = true
		metrics.ReasoningContent = *choice.Message.ReasoningContent
	}
	metrics.Usage = Usage{
		PromptTokens:     payload.Usage.PromptTokens,
		CompletionTokens: payload.Usage.CompletionTokens,
		TotalTokens:      payload.Usage.TotalTokens,
		CachedTokens:     payload.Usage.PromptTokensDetails.CachedTokens,
	}
	metrics.Timings = payload.Timings
	return metrics, nil
}

// ChatStream runs one streaming chat completion and measures the time to the
// first token that carries content.
func (c *Client) ChatStream(ctx context.Context, request ChatRequest) (StreamMetrics, error) {
	var metrics StreamMetrics
	request.Stream = true
	body, err := json.Marshal(request)
	if err != nil {
		return metrics, fmt.Errorf("encode stream request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return metrics, fmt.Errorf("build stream request: %w", err)
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")

	start := time.Now()
	resp, err := c.HTTPClient.Do(httpReq)
	if err != nil {
		return metrics, fmt.Errorf("stream request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return metrics, fmt.Errorf("stream returned status %d: %s", resp.StatusCode, truncate(string(body), 200))
	}

	var content, reasoning strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	firstByte := false
	ttftSet := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		if !firstByte {
			metrics.FirstByteMS = float64(time.Since(start).Microseconds()) / 1000
			firstByte = true
		}
		var chunk streamChunk
		if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
			continue
		}
		metrics.Chunks++
		for _, choice := range chunk.Choices {
			if choice.Delta.Content != "" {
				if !ttftSet {
					metrics.TTFTMS = float64(time.Since(start).Microseconds()) / 1000
					ttftSet = true
				}
				content.WriteString(choice.Delta.Content)
			}
			if choice.Delta.ReasoningContent != nil {
				metrics.ReasoningContentPresent = true
				reasoning.WriteString(*choice.Delta.ReasoningContent)
			}
		}
		if chunk.Timings != nil {
			metrics.Timings = *chunk.Timings
		}
	}
	if err := scanner.Err(); err != nil {
		return metrics, fmt.Errorf("read stream: %w", err)
	}
	metrics.Content = content.String()
	metrics.ReasoningContent = reasoning.String()
	metrics.ContainsThinkTag = strings.Contains(metrics.Content, "<think>") || strings.Contains(metrics.Content, "</think>")
	metrics.DurationMS = float64(time.Since(start).Microseconds()) / 1000
	return metrics, nil
}

// truncate shortens a value for an error message.
func truncate(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "..."
}
