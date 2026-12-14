package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

type fakeLLMChatRuntime struct {
	lastReq  LLMChatRequest
	resp     LLMChatResponse
	deltas   []LLMStreamDelta
	err      error
	delay    time.Duration
	complete int
	stream   int
}

func (f *fakeLLMChatRuntime) Complete(ctx context.Context, req LLMChatRequest) (LLMChatResponse, error) {
	f.complete++
	f.lastReq = req
	if f.err != nil {
		return LLMChatResponse{}, f.err
	}
	return f.resp, nil
}

func (f *fakeLLMChatRuntime) Stream(ctx context.Context, req LLMChatRequest, onDelta func(LLMStreamDelta) error) (LLMChatResponse, error) {
	f.stream++
	f.lastReq = req
	if f.err != nil {
		return LLMChatResponse{}, f.err
	}
	for _, d := range f.deltas {
		if f.delay > 0 {
			select {
			case <-time.After(f.delay):
			case <-ctx.Done():
				return LLMChatResponse{}, ctx.Err()
			}
		}
		if onDelta != nil {
			if err := onDelta(d); err != nil {
				return LLMChatResponse{}, err
			}
		}
	}
	return f.resp, nil
}

func llmTestHandler(llm LLMChatRuntime, uploadTimeout time.Duration) http.Handler {
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		switch token {
		case "inference":
			return middleware.NewScopes(middleware.ScopeInference), nil
		case "admin":
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		default:
			return nil, speech.ErrUnauthenticated
		}
	}
	return ServiceHandler(ServiceOptions{
		AllowedHosts:           []string{"example.test"},
		AllowedOrigins:         []string{"https://app.test"},
		Auth:                   auth,
		AudioUploadReadTimeout: uploadTimeout,
		LLM:                    llm,
	})
}

func llmDoRequest(h http.Handler, method, path, token, contentType, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://example.test"+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestLLMOpenAIAuthAndAvailability(t *testing.T) {
	paths := []string{
		ChatCompletionsPath,
		openAIChatCompletionsPath,
		ResponsesPath,
		openAIResponsesPath,
	}

	hNil := llmTestHandler(nil, 0)
	for _, path := range paths {
		if w := llmDoRequest(hNil, http.MethodPost, path, "", "application/json", `{}`); w.Code != http.StatusUnauthorized {
			t.Fatalf("%s no token: got %d, want 401", path, w.Code)
		}
		if w := llmDoRequest(hNil, http.MethodPost, path, "admin", "application/json", `{}`); w.Code != http.StatusForbidden {
			t.Fatalf("%s admin scope: got %d, want 403", path, w.Code)
		}
		body := `{"model":"qwen3-0.6b-q4-k-m","messages":[{"role":"user","content":"hi"}]}`
		if strings.HasSuffix(path, "/responses") {
			body = `{"model":"qwen3-0.6b-q4-k-m","input":"hi"}`
		}
		if w := llmDoRequest(hNil, http.MethodPost, path, "inference", "application/json", body); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s nil runtime: got %d, want 503 (%s)", path, w.Code, w.Body.String())
		}
	}

	hMissing := llmTestHandler(&fakeLLMChatRuntime{err: speech.NewError(speech.CodeModelNotFound, "model not found")}, 0)
	for _, path := range paths {
		body := `{"model":"missing","messages":[{"role":"user","content":"hi"}]}`
		if strings.HasSuffix(path, "/responses") {
			body = `{"model":"missing","input":"hi"}`
		}
		w := llmDoRequest(hMissing, http.MethodPost, path, "inference", "application/json", body)
		if w.Code != http.StatusNotFound {
			t.Fatalf("%s missing model: got %d, want 404 (%s)", path, w.Code, w.Body.String())
		}
		wantCode := "MODEL_NOT_FOUND"
		if strings.HasPrefix(path, "/openai/") {
			wantCode = "model_not_found"
		}
		if !strings.Contains(w.Body.String(), wantCode) {
			t.Fatalf("%s expected %s in body: %s", path, wantCode, w.Body.String())
		}
	}
}

func TestLLMOpenAIValidation(t *testing.T) {
	h := llmTestHandler(&fakeLLMChatRuntime{}, 0)

	if w := llmDoRequest(h, http.MethodGet, ChatCompletionsPath, "inference", "application/json", ""); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET method: got %d", w.Code)
	}
	if w := llmDoRequest(h, http.MethodPost, ChatCompletionsPath, "inference", "text/plain", `{}`); w.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("bad content type: got %d", w.Code)
	}

	badChatBodies := []string{
		`{`,
		`{"model":"","messages":[{"role":"user","content":"hi"}]}`,
		`{"model":"m","messages":[]}`,
		`{"model":"m","messages":[{"role":"tool","content":"hi"}]}`,
		`{"model":"m","messages":[{"role":"user","content":123}]}`,
		`{"model":"m","messages":[{"role":"user","content":[{"type":"image_url","url":"x"}]}]}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"temperature":3.5}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"top_p":0}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"max_tokens":-1}`,
		`{"model":"m","messages":[{"role":"user","content":"hi"}],"stop":123}`,
	}
	for i, body := range badChatBodies {
		w := llmDoRequest(h, http.MethodPost, ChatCompletionsPath, "inference", "application/json", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("bad chat case %d (%s): got %d, want 400 (%s)", i, body, w.Code, w.Body.String())
		}
	}

	badRespBodies := []string{
		`{"model":"","input":"hi"}`,
		`{"model":"m","input":""}`,
		`{"model":"m","input":[]}`,
		`{"model":"m","input":123}`,
		`{"model":"m","input":"hi","max_output_tokens":0}`,
	}
	for i, body := range badRespBodies {
		w := llmDoRequest(h, http.MethodPost, ResponsesPath, "inference", "application/json", body)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("bad responses case %d (%s): got %d, want 400 (%s)", i, body, w.Code, w.Body.String())
		}
	}
}

func TestChatCompletionsNonStreamAndStream(t *testing.T) {
	for _, path := range []string{ChatCompletionsPath, openAIChatCompletionsPath} {
		t.Run("non-stream"+path, func(t *testing.T) {
			fake := &fakeLLMChatRuntime{
				resp: LLMChatResponse{
					ID:           "chatcmpl-001",
					Model:        "qwen3-0.6b-q4-k-m",
					Created:      1700000000,
					Content:      "你好，有什么可以帮您？",
					FinishReason: "stop",
					Usage:        LLMUsage{PromptTokens: 12, CompletionTokens: 24, TotalTokens: 36},
				},
			}
			h := llmTestHandler(fake, 0)
			body := `{
				"model":"qwen3-0.6b-q4-k-m",
				"messages":[
					{"role":"developer","content":"be concise"},
					{"role":"user","content":[{"type":"text","text":"你好"},{"type":"text","text":"世界"}]}
				],
				"temperature":0.2,
				"top_p":0.95,
				"max_completion_tokens":256,
				"stop":"END"
			}`
			w := llmDoRequest(h, http.MethodPost, path, "inference", "application/json", body)
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if fake.lastReq.MaxTokens != 256 || len(fake.lastReq.Messages) != 2 || fake.lastReq.Messages[1].Content != "你好世界" {
				t.Fatalf("unexpected lastReq: %+v", fake.lastReq)
			}
			if len(fake.lastReq.Stop) != 1 || fake.lastReq.Stop[0] != "END" {
				t.Fatalf("unexpected stop: %v", fake.lastReq.Stop)
			}
			var got struct {
				ID      string `json:"id"`
				Object  string `json:"object"`
				Created int64  `json:"created"`
				Model   string `json:"model"`
				Choices []struct {
					Index   int `json:"index"`
					Message struct {
						Role    string `json:"role"`
						Content string `json:"content"`
					} `json:"message"`
					FinishReason string `json:"finish_reason"`
				} `json:"choices"`
				Usage struct {
					PromptTokens     int `json:"prompt_tokens"`
					CompletionTokens int `json:"completion_tokens"`
					TotalTokens      int `json:"total_tokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if got.ID != "chatcmpl-001" || got.Object != "chat.completion" || got.Created != 1700000000 || got.Model != "qwen3-0.6b-q4-k-m" {
				t.Fatalf("unexpected metadata: %+v", got)
			}
			if len(got.Choices) != 1 || got.Choices[0].Message.Role != "assistant" || got.Choices[0].Message.Content != "你好，有什么可以帮您？" || got.Choices[0].FinishReason != "stop" {
				t.Fatalf("unexpected choices: %+v", got.Choices)
			}
			if got.Usage.PromptTokens != 12 || got.Usage.CompletionTokens != 24 || got.Usage.TotalTokens != 36 {
				t.Fatalf("unexpected usage: %+v", got.Usage)
			}
		})

		t.Run("stream"+path, func(t *testing.T) {
			fake := &fakeLLMChatRuntime{
				deltas: []LLMStreamDelta{
					{ID: "chatcmpl-s1", Model: "qwen3-0.6b-q4-k-m", Created: 1700000001, Role: "assistant", Content: "你"},
					{ID: "chatcmpl-s1", Model: "qwen3-0.6b-q4-k-m", Created: 1700000001, Content: "好"},
				},
				resp: LLMChatResponse{
					ID:           "chatcmpl-s1",
					Model:        "qwen3-0.6b-q4-k-m",
					Created:      1700000001,
					Content:      "你好",
					FinishReason: "stop",
					Usage:        LLMUsage{PromptTokens: 5, CompletionTokens: 2, TotalTokens: 7},
				},
			}
			h := llmTestHandler(fake, 0)
			w := llmDoRequest(h, http.MethodPost, path, "inference", "application/json", `{"model":"qwen3-0.6b-q4-k-m","messages":[{"role":"user","content":"hi"}],"stream":true}`)
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
				t.Fatalf("unexpected Content-Type: %q", ct)
			}
			if cc := w.Header().Get("Cache-Control"); cc != "no-cache" {
				t.Fatalf("unexpected Cache-Control: %q", cc)
			}
			body := w.Body.String()
			if !strings.Contains(body, `"object":"chat.completion.chunk"`) || !strings.Contains(body, `"finish_reason":"stop"`) || !strings.Contains(body, "data: [DONE]") {
				t.Fatalf("unexpected SSE body: %s", body)
			}
		})
	}
}

func TestResponsesNonStreamAndStream(t *testing.T) {
	for _, path := range []string{ResponsesPath, openAIResponsesPath} {
		t.Run("non-stream"+path, func(t *testing.T) {
			fake := &fakeLLMChatRuntime{
				resp: LLMChatResponse{
					ID:           "chatcmpl-r1",
					Model:        "qwen3-0.6b-q4-k-m",
					Created:      1700000100,
					Content:      "这是 Responses API 回复",
					FinishReason: "stop",
					Usage:        LLMUsage{PromptTokens: 12, CompletionTokens: 24, TotalTokens: 36},
				},
			}
			h := llmTestHandler(fake, 0)
			body := `{
				"model":"qwen3-0.6b-q4-k-m",
				"instructions":"用中文回答",
				"input":"你好",
				"max_output_tokens":128
			}`
			w := llmDoRequest(h, http.MethodPost, path, "inference", "application/json", body)
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if len(fake.lastReq.Messages) != 2 || fake.lastReq.Messages[0].Role != "system" || fake.lastReq.Messages[0].Content != "用中文回答" || fake.lastReq.Messages[1].Role != "user" || fake.lastReq.Messages[1].Content != "你好" {
				t.Fatalf("unexpected messages: %+v", fake.lastReq.Messages)
			}
			var got struct {
				ID         string `json:"id"`
				Object     string `json:"object"`
				CreatedAt  int64  `json:"created_at"`
				Status     string `json:"status"`
				Model      string `json:"model"`
				OutputText string `json:"output_text"`
				Output     []struct {
					ID      string `json:"id"`
					Type    string `json:"type"`
					Status  string `json:"status"`
					Role    string `json:"role"`
					Content []struct {
						Type        string `json:"type"`
						Text        string `json:"text"`
						Annotations []any  `json:"annotations"`
					} `json:"content"`
				} `json:"output"`
				Usage struct {
					InputTokens  int `json:"input_tokens"`
					OutputTokens int `json:"output_tokens"`
					TotalTokens  int `json:"total_tokens"`
				} `json:"usage"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(got.ID, "resp_") || got.Object != "response" || got.Status != "completed" || got.Model != "qwen3-0.6b-q4-k-m" || got.OutputText != "这是 Responses API 回复" {
				t.Fatalf("unexpected response: %+v", got)
			}
			if len(got.Output) != 1 || got.Output[0].Type != "message" || got.Output[0].Role != "assistant" || len(got.Output[0].Content) != 1 || got.Output[0].Content[0].Type != "output_text" || got.Output[0].Content[0].Annotations == nil {
				t.Fatalf("unexpected output: %+v", got.Output)
			}
			if got.Usage.InputTokens != 12 || got.Usage.OutputTokens != 24 || got.Usage.TotalTokens != 36 {
				t.Fatalf("unexpected usage: %+v", got.Usage)
			}
		})

		t.Run("stream"+path, func(t *testing.T) {
			fake := &fakeLLMChatRuntime{
				deltas: []LLMStreamDelta{
					{ID: "c1", Model: "qwen3-0.6b-q4-k-m", Created: 1700000101, Role: "assistant", Content: "第一段"},
					{ID: "c1", Model: "qwen3-0.6b-q4-k-m", Created: 1700000101, Content: "第二段"},
				},
				resp: LLMChatResponse{
					ID:           "c1",
					Model:        "qwen3-0.6b-q4-k-m",
					Created:      1700000101,
					Content:      "第一段第二段",
					FinishReason: "stop",
					Usage:        LLMUsage{PromptTokens: 6, CompletionTokens: 8, TotalTokens: 14},
				},
			}
			h := llmTestHandler(fake, 0)
			body := `{"model":"qwen3-0.6b-q4-k-m","input":[{"role":"user","content":[{"type":"input_text","text":"请输出"}]}],"stream":true}`
			w := llmDoRequest(h, http.MethodPost, path, "inference", "application/json", body)
			if w.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			var events []string
			scanner := bufio.NewScanner(strings.NewReader(w.Body.String()))
			for scanner.Scan() {
				line := scanner.Text()
				if strings.HasPrefix(line, "event: ") {
					events = append(events, strings.TrimPrefix(line, "event: "))
				}
			}
			want := []string{
				"response.created",
				"response.output_text.delta",
				"response.output_text.delta",
				"response.output_text.done",
				"response.completed",
			}
			if len(events) != len(want) {
				t.Fatalf("events=%v, want %v\nbody:\n%s", events, want, w.Body.String())
			}
			for i := range want {
				if events[i] != want[i] {
					t.Fatalf("event[%d]=%q, want %q", i, events[i], want[i])
				}
			}
			if !strings.Contains(w.Body.String(), `"output_text":"第一段第二段"`) || !strings.Contains(w.Body.String(), `"total_tokens":14`) {
				t.Fatalf("completed payload missing expected fields: %s", w.Body.String())
			}
		})
	}
}

func TestLLMStreamNotKilledByAudioUploadReadTimeout(t *testing.T) {
	fake := &fakeLLMChatRuntime{
		delay: 45 * time.Millisecond,
		deltas: []LLMStreamDelta{
			{ID: "c1", Model: "qwen3-0.6b-q4-k-m", Created: 1700000200, Role: "assistant", Content: "a"},
			{ID: "c1", Model: "qwen3-0.6b-q4-k-m", Created: 1700000200, Content: "b"},
			{ID: "c1", Model: "qwen3-0.6b-q4-k-m", Created: 1700000200, Content: "c"},
		},
		resp: LLMChatResponse{
			ID:           "c1",
			Model:        "qwen3-0.6b-q4-k-m",
			Created:      1700000200,
			Content:      "abc",
			FinishReason: "stop",
			Usage:        LLMUsage{PromptTokens: 3, CompletionTokens: 3, TotalTokens: 6},
		},
	}
	// AudioUploadReadTimeout 设为 40ms，而整个流式响应耗时 > 135ms，验证实时流式写入不会被误杀。
	h := llmTestHandler(fake, 40*time.Millisecond)
	srv := httptest.NewServer(h)
	defer srv.Close()

	req, err := http.NewRequest(http.MethodPost, srv.URL+ChatCompletionsPath, strings.NewReader(`{"model":"qwen3-0.6b-q4-k-m","messages":[{"role":"user","content":"hi"}],"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "example.test"
	req.Header.Set("Authorization", "Bearer inference")
	req.Header.Set("Content-Type", "application/json")
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	var gotDone bool
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		if scanner.Text() == "data: [DONE]" {
			gotDone = true
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if !gotDone {
		t.Fatalf("expected data: [DONE] in stream")
	}
}
