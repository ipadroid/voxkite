package llamacpp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func newTestChatService(t *testing.T, handler http.HandlerFunc, resolve func(context.Context, string) (string, error)) (*ChatService, map[string]*demoFakeServer, *sync.Mutex) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	svc, err := NewChatService(ChatOptions{
		RuntimeDir:   "/rt",
		IdleUnload:   30 * time.Second,
		ResolveModel: resolve,
	})
	if err != nil {
		t.Fatalf("NewChatService: %v", err)
	}
	var mu sync.Mutex
	fakes := map[string]*demoFakeServer{}
	svc.newServer = func(o Options) (Server, error) {
		mu.Lock()
		defer mu.Unlock()
		f := fakes[o.Model]
		if f == nil {
			f = &demoFakeServer{endpoint: Endpoint{BaseURL: srv.URL, APIKey: "chat-key"}}
			fakes[o.Model] = f
		}
		return f, nil
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc, fakes, &mu
}

func TestChatServiceCompleteSwitchAndReuse(t *testing.T) {
	resolved := map[string]int{}
	var captured struct {
		Model       string        `json:"model"`
		Messages    []ChatMessage `json:"messages"`
		Temperature *float64      `json:"temperature"`
		TopP        *float64      `json:"top_p"`
		MaxTokens   int           `json:"max_tokens"`
		Stop        []string      `json:"stop"`
		Stream      bool          `json:"stream"`
	}
	svc, fakes, fakesMu := newTestChatService(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer chat-key" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&captured); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-123","model":%q,"created":1700000001,"choices":[{"index":0,"message":{"role":"assistant","content":"reply:%s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`, captured.Model, captured.Model)
	}, func(_ context.Context, id string) (string, error) {
		if id != "model-a" && id != "model-b" {
			return "", speech.NewError(speech.CodeModelNotFound, "model not found")
		}
		resolved[id]++
		return "/models/" + id + ".gguf", nil
	})

	temp := 0.3
	topP := 0.9
	ctx := context.Background()
	resp, err := svc.Complete(ctx, ChatRequest{
		Model:       "model-a",
		Messages:    []ChatMessage{{Role: "system", Content: "sys"}, {Role: "user", Content: "hi"}},
		Temperature: &temp,
		TopP:        &topP,
		MaxTokens:   128,
		Stop:        []string{"END"},
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.ID != "chatcmpl-123" || resp.Model != "model-a" || resp.Created != 1700000001 || resp.Content != "reply:model-a" || resp.FinishReason != "stop" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.Usage.PromptTokens != 10 || resp.Usage.CompletionTokens != 5 || resp.Usage.TotalTokens != 15 {
		t.Fatalf("unexpected usage: %+v", resp.Usage)
	}
	if captured.Stream || captured.MaxTokens != 128 || len(captured.Messages) != 2 || captured.Temperature == nil || *captured.Temperature != 0.3 || captured.TopP == nil || *captured.TopP != 0.9 || len(captured.Stop) != 1 || captured.Stop[0] != "END" {
		t.Fatalf("unexpected captured request: %+v", captured)
	}

	// 同模型复用，不再重复 ResolveModel
	if _, err := svc.Complete(ctx, ChatRequest{Model: "model-a", Messages: []ChatMessage{{Role: "user", Content: "again"}}}); err != nil {
		t.Fatalf("Complete reuse: %v", err)
	}
	if resolved["model-a"] != 1 {
		t.Fatalf("expected model-a resolved once, got %d", resolved["model-a"])
	}

	// 切换模型应关闭旧模型服务
	if resp, err := svc.Complete(ctx, ChatRequest{Model: "model-b", Messages: []ChatMessage{{Role: "user", Content: "switch"}}}); err != nil || resp.Content != "reply:model-b" {
		t.Fatalf("switch failed: %+v %v", resp, err)
	}
	fakesMu.Lock()
	fa := fakes["model-a"]
	fakesMu.Unlock()
	fa.mu.Lock()
	closesA := fa.closes
	fa.mu.Unlock()
	if closesA != 1 {
		t.Fatalf("expected model-a closed once on switch, got %d", closesA)
	}

	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close idempotent: %v", err)
	}
}

func TestChatServiceStream(t *testing.T) {
	var sawIncludeUsage bool
	svc, _, _ := newTestChatService(t, func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		if so, ok := raw["stream_options"].(map[string]any); ok {
			if inc, ok := so["include_usage"].(bool); ok && inc {
				sawIncludeUsage = true
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		chunks := []string{
			`data: {"id":"chatcmpl-s1","model":"qwen3-0.6b-q4-k-m","created":1700000010,"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
			`data: {"id":"chatcmpl-s1","model":"qwen3-0.6b-q4-k-m","created":1700000010,"choices":[{"index":0,"delta":{"content":"你好"},"finish_reason":null}]}`,
			`data: {"id":"chatcmpl-s1","model":"qwen3-0.6b-q4-k-m","created":1700000010,"choices":[{"index":0,"delta":{"content":"，世界"},"finish_reason":null}]}`,
			`data: {"id":"chatcmpl-s1","model":"qwen3-0.6b-q4-k-m","created":1700000010,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			`data: {"id":"chatcmpl-s1","model":"qwen3-0.6b-q4-k-m","created":1700000010,"choices":[],"usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12}}`,
			`data: [DONE]`,
		}
		for _, c := range chunks {
			_, _ = fmt.Fprintf(w, "%s\n\n", c)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}, func(_ context.Context, id string) (string, error) {
		return "/models/" + id + ".gguf", nil
	})

	var deltas []ChatStreamDelta
	resp, err := svc.Stream(context.Background(), ChatRequest{
		Model:    "qwen3-0.6b-q4-k-m",
		Messages: []ChatMessage{{Role: "user", Content: "hi"}},
	}, func(d ChatStreamDelta) error {
		deltas = append(deltas, d)
		return nil
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if !sawIncludeUsage {
		t.Fatalf("expected stream_options.include_usage=true")
	}
	if resp.ID != "chatcmpl-s1" || resp.Content != "你好，世界" || resp.FinishReason != "stop" {
		t.Fatalf("unexpected stream response: %+v", resp)
	}
	if resp.Usage.PromptTokens != 8 || resp.Usage.CompletionTokens != 4 || resp.Usage.TotalTokens != 12 {
		t.Fatalf("unexpected stream usage: %+v", resp.Usage)
	}
	var joined strings.Builder
	for _, d := range deltas {
		joined.WriteString(d.Content)
	}
	if joined.String() != "你好，世界" {
		t.Fatalf("joined deltas = %q, want 你好，世界", joined.String())
	}
}

func TestChatServiceValidationAndErrors(t *testing.T) {
	if _, err := NewChatService(ChatOptions{}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("expected invalid argument for nil resolver, got %v", err)
	}

	svc, fakes, fakesMu := newTestChatService(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream error", http.StatusInternalServerError)
	}, func(_ context.Context, id string) (string, error) {
		if id == "missing" {
			return "", speech.NewError(speech.CodeModelNotFound, "model not found")
		}
		return "/models/" + id + ".gguf", nil
	})

	if _, err := svc.Complete(context.Background(), ChatRequest{Model: "", Messages: []ChatMessage{{Role: "user", Content: "hi"}}}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("empty model: %v", err)
	}
	if _, err := svc.Complete(context.Background(), ChatRequest{Model: "m1", Messages: nil}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("empty messages: %v", err)
	}
	if _, err := svc.Complete(context.Background(), ChatRequest{Model: "missing", Messages: []ChatMessage{{Role: "user", Content: "hi"}}}); speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("missing model: %v", err)
	}
	if _, err := svc.Complete(context.Background(), ChatRequest{Model: "m1", Messages: []ChatMessage{{Role: "user", Content: "hi"}}}); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("upstream 500: %v", err)
	}

	// 验证取消时退役当前 server
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.Complete(ctx, ChatRequest{Model: "m1", Messages: []ChatMessage{{Role: "user", Content: "hi"}}}); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled: %v", err)
	}

	// 验证 onDelta 返回错误时中断流式
	svc2, _, _ := newTestChatService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"id\":\"1\",\"choices\":[{\"delta\":{\"content\":\"abc\"}}]}\n\n")
	}, func(_ context.Context, id string) (string, error) {
		return "/models/" + id + ".gguf", nil
	})
	sentinel := errors.New("client aborted")
	if _, err := svc2.Stream(context.Background(), ChatRequest{Model: "m1", Messages: []ChatMessage{{Role: "user", Content: "hi"}}}, func(ChatStreamDelta) error {
		return sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("expected sentinel error, got %v", err)
	}

	_ = svc.Close()
	if _, err := svc.Complete(context.Background(), ChatRequest{Model: "m1", Messages: []ChatMessage{{Role: "user", Content: "hi"}}}); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("after close: %v", err)
	}
	fakesMu.Lock()
	_ = fakes
	fakesMu.Unlock()
}

func TestChatServiceConcurrentSerialization(t *testing.T) {
	var inFlight atomic.Int32
	var maxInFlight atomic.Int32
	svc, _, _ := newTestChatService(t, func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		for {
			prev := maxInFlight.Load()
			if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		inFlight.Add(-1)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"c1","model":%q,"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`, req.Model)
	}, func(_ context.Context, id string) (string, error) {
		return "/models/" + id + ".gguf", nil
	})

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			modelID := "model-a"
			if idx%2 == 1 {
				modelID = "model-b"
			}
			resp, err := svc.Complete(context.Background(), ChatRequest{
				Model:    modelID,
				Messages: []ChatMessage{{Role: "user", Content: "ping"}},
			})
			if err != nil || resp.Content != "ok" {
				t.Errorf("concurrent %d: resp=%+v err=%v", idx, resp, err)
			}
		}(i)
	}
	wg.Wait()
	if maxInFlight.Load() != 1 {
		t.Fatalf("expected serialized execution (maxInFlight=1), got %d", maxInFlight.Load())
	}
}

func TestChatServiceLoadStatusUnloadLifecycle(t *testing.T) {
	inFlightStarted := make(chan struct{})
	inFlightRelease := make(chan struct{})
	var closeOnce sync.Once
	svc, fakes, fakesMu := newTestChatService(t, func(w http.ResponseWriter, r *http.Request) {
		closeOnce.Do(func() { close(inFlightStarted) })
		<-inFlightRelease
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"c1","model":"model-a","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
	}, func(_ context.Context, id string) (string, error) {
		if id != "model-a" {
			return "", speech.NewError(speech.CodeModelNotFound, "model not found")
		}
		return "/models/" + id + ".gguf", nil
	})

	ctx := context.Background()
	// 初始未加载应为 ABSENT。
	state, refCount, loadedAt, lastUsed := svc.Status("model-a")
	if state != "ABSENT" || refCount != 0 || !loadedAt.IsZero() || !lastUsed.IsZero() {
		t.Fatalf("initial status = (%q, %d, %v, %v), want ABSENT", state, refCount, loadedAt, lastUsed)
	}

	// 加载不存在的模型应失败且保持 ABSENT。
	if err := svc.Load(ctx, "missing"); speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("Load(missing) = %v, want CodeModelNotFound", err)
	}
	if st, _, _, _ := svc.Status("missing"); st != "ABSENT" {
		t.Fatalf("Status(missing) = %q, want ABSENT", st)
	}

	// 正常加载 model-a，Status 应为 READY。
	if err := svc.Load(ctx, "model-a"); err != nil {
		t.Fatalf("Load(model-a): %v", err)
	}
	state, refCount, loadedAt, lastUsed = svc.Status("model-a")
	if state != "READY" || refCount != 0 || loadedAt.IsZero() || lastUsed.IsZero() {
		t.Fatalf("loaded status = (%q, %d, %v, %v), want READY with timestamps", state, refCount, loadedAt, lastUsed)
	}
	// 其他模型仍为 ABSENT。
	if st, _, _, _ := svc.Status("other"); st != "ABSENT" {
		t.Fatalf("Status(other) = %q, want ABSENT", st)
	}

	// 重复加载同一模型应幂等复用，不关闭已有实例。
	if err := svc.Load(ctx, "model-a"); err != nil {
		t.Fatalf("Load(model-a) idempotent: %v", err)
	}
	fakesMu.Lock()
	fa := fakes["model-a"]
	fakesMu.Unlock()
	fa.mu.Lock()
	if fa.closes != 0 || fa.acquires != 2 || fa.releases != 2 {
		t.Fatalf("unexpected server lifecycle counts: acquires=%d releases=%d closes=%d", fa.acquires, fa.releases, fa.closes)
	}
	fa.mu.Unlock()

	// 推理请求进行中时，Unload 应返回 CodeModelNotReady，不中断推理。
	done := make(chan error, 1)
	go func() {
		_, err := svc.Complete(ctx, ChatRequest{
			Model:    "model-a",
			Messages: []ChatMessage{{Role: "user", Content: "hi"}},
		})
		done <- err
	}()
	<-inFlightStarted
	if err := svc.Unload(ctx, "model-a"); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("Unload while in use = %v, want CodeModelNotReady", err)
	}
	close(inFlightRelease)
	if err := <-done; err != nil {
		t.Fatalf("in-flight Complete: %v", err)
	}

	// 请求结束后 Unload 应成功关闭实例并将状态重置为 ABSENT。
	if err := svc.Unload(ctx, "model-a"); err != nil {
		t.Fatalf("Unload(model-a): %v", err)
	}
	fa.mu.Lock()
	if fa.closes != 1 {
		t.Fatalf("expected server closed once on Unload, got %d", fa.closes)
	}
	fa.mu.Unlock()
	state, refCount, loadedAt, lastUsed = svc.Status("model-a")
	if state != "ABSENT" || refCount != 0 || !loadedAt.IsZero() || !lastUsed.IsZero() {
		t.Fatalf("unloaded status = (%q, %d, %v, %v), want ABSENT", state, refCount, loadedAt, lastUsed)
	}

	// 重复 Unload 应幂等返回 nil。
	if err := svc.Unload(ctx, "model-a"); err != nil {
		t.Fatalf("Unload idempotent: %v", err)
	}
}
