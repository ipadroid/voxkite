package services

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func newMockRuntimeWithServer(t *testing.T, handler http.Handler) (*RuntimeService, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	client, err := NewRuntimeClient(srv.URL, TokenPair{
		Inference: "test-inference-token",
		Admin:     "test-admin-token",
	})
	if err != nil {
		t.Fatalf("NewRuntimeClient failed: %v", err)
	}

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          t.TempDir(),
		VoxkiteConfigDir: t.TempDir(),
	})
	rt.mu.Lock()
	rt.client = client
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Ownership = OwnershipManaged
	rt.snapshot.Endpoint = srv.URL
	rt.snapshot.Healthy = true
	rt.snapshot.Ready = true
	rt.mu.Unlock()

	return rt, srv
}

func TestRewriteDefaultAndRawFastZeroLLM(t *testing.T) {
	var normalizeCalls atomic.Int32
	var rewriteCalls atomic.Int32

	rt, _ := newMockRuntimeWithServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/text/normalize":
			normalizeCalls.Add(1)
			var req struct {
				Text string `json:"text"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"raw_text":        req.Text,
				"normalized_text": "我们今天先把 Redis 连接池修一下。",
				"changes": []map[string]any{
					{
						"rule_id":    "punct-1",
						"start_byte": 0,
						"end_byte":   2,
						"before":     "redis",
						"after":      "Redis",
					},
				},
			})
		case "/v1/text/rewrite":
			rewriteCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	svc := NewRewriteService(rt)

	// 1. Raw 模式：零 HTTP、零 LLM 调用
	rawRes, err := svc.ProcessText(ProcessTextRequest{
		Text: "嗯 我们今天先把 redis 连接池修一下",
		Mode: TextModeRaw,
	})
	if err != nil {
		t.Fatalf("raw mode failed: %v", err)
	}
	if rawRes.ActualMode != TextModeRaw || rawRes.SelectedText != "嗯 我们今天先把 redis 连接池修一下" || rawRes.LLMInvoked {
		t.Fatalf("unexpected raw result: %+v", rawRes)
	}
	if normalizeCalls.Load() != 0 || rewriteCalls.Load() != 0 {
		t.Fatalf("raw mode should make 0 HTTP calls, got normalize=%d rewrite=%d", normalizeCalls.Load(), rewriteCalls.Load())
	}

	// 2. 默认模式（空 Mode）应自动映射为 Fast，且绝对不调用 LLM
	defRes, err := svc.ProcessText(ProcessTextRequest{
		Text: "我们今天先把 redis 连接池修一下",
	})
	if err != nil {
		t.Fatalf("default mode failed: %v", err)
	}
	if defRes.RequestedMode != TextModeFast || defRes.ActualMode != TextModeFast || defRes.LLMInvoked {
		t.Fatalf("unexpected default mode result: %+v", defRes)
	}
	if defRes.SelectedText != "我们今天先把 Redis 连接池修一下。" || len(defRes.Changes) != 1 {
		t.Fatalf("unexpected normalized output: %+v", defRes)
	}

	// 3. 显式 Fast 模式：零 LLM 调用
	fastRes, err := svc.ProcessText(ProcessTextRequest{
		Text: "我们今天先把 redis 连接池修一下",
		Mode: TextModeFast,
	})
	if err != nil {
		t.Fatalf("fast mode failed: %v", err)
	}
	if fastRes.ActualMode != TextModeFast || fastRes.LLMInvoked {
		t.Fatalf("unexpected fast result: %+v", fastRes)
	}
	if normalizeCalls.Load() != 2 || rewriteCalls.Load() != 0 {
		t.Fatalf("expected normalize=2, rewrite=0, got normalize=%d rewrite=%d", normalizeCalls.Load(), rewriteCalls.Load())
	}
}

func TestRewriteSmartAndRewriteSuccessAndProtectedTerms(t *testing.T) {
	var rewriteCalls atomic.Int32

	rt, _ := newMockRuntimeWithServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/text/rewrite" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		rewriteCalls.Add(1)
		var req struct {
			Text  string `json:"text"`
			Mode  string `json:"mode"`
			Style string `json:"style"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		if req.Style == "concise" {
			// 模拟模型丢失保护词 Redis
			_ = json.NewEncoder(w).Encode(map[string]any{
				"raw_text":        req.Text,
				"normalized_text": "我们今天修复 Redis 的 42 个连接。",
				"rewritten_text":  "今天修复连接问题。",
				"selected_text":   "今天修复连接问题。",
				"warnings":        []string{},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"raw_text":        req.Text,
			"normalized_text": "我们今天修复 Redis 的 42 个连接。",
			"rewritten_text":  "今日我们将修复 Redis 的 42 个连接。",
			"selected_text":   "今日我们将修复 Redis 的 42 个连接。",
			"warnings":        []string{},
		})
	}))

	svc := NewRewriteService(rt)

	// 正常 Rewrite 模式
	okRes, err := svc.ProcessText(ProcessTextRequest{
		Text:           "我们今天修复 redis 的 42 个连接",
		Mode:           TextModeRewrite,
		Style:          "formal",
		ProtectedTerms: []string{"Redis", "42"},
	})
	if err != nil {
		t.Fatalf("rewrite formal failed: %v", err)
	}
	if okRes.ActualMode != TextModeRewrite || !okRes.LLMInvoked || okRes.FallbackReason != "" {
		t.Fatalf("unexpected okRes: %+v", okRes)
	}

	// 保护词丢失 -> 自动安全回退至 Fast（NormalizedText）并保留 RawText
	fbRes, err := svc.ProcessText(ProcessTextRequest{
		Text:           "我们今天修复 Redis 的 42 个连接",
		Mode:           TextModeRewrite,
		Style:          "concise",
		ProtectedTerms: []string{"Redis", "42"},
	})
	if err != nil {
		t.Fatalf("protected term fallback returned error: %v", err)
	}
	if fbRes.ActualMode != TextModeFast || fbRes.SelectedText != "我们今天修复 Redis 的 42 个连接。" {
		t.Fatalf("expected fallback to fast normalized text, got %+v", fbRes)
	}
	if fbRes.RawText != "我们今天修复 Redis 的 42 个连接" || fbRes.FallbackReason == "" || len(fbRes.Warnings) == 0 {
		t.Fatalf("expected raw text and fallback metadata, got %+v", fbRes)
	}
	if rewriteCalls.Load() != 2 {
		t.Fatalf("expected 2 rewrite calls, got %d", rewriteCalls.Load())
	}
}

func TestRewriteFallbackOnTimeoutAndUnavailable(t *testing.T) {
	rt, _ := newMockRuntimeWithServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/text/normalize":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"raw_text":        "原始文本",
				"normalized_text": "规范化文本。",
			})
		case "/v1/text/rewrite":
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			// 若带 x-timeout 或超时场景：睡 200ms 触发 40ms 超时；否则返回 503
			time.Sleep(150 * time.Millisecond)
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]string{
					"code":    "UNAVAILABLE",
					"message": "llm model not loaded",
				},
			})
		}
	}))

	svc := NewRewriteService(rt)

	// 1. 超时回退至 Fast，保留 RawText，标注 ActualMode 与 FallbackReason
	timeoutRes, err := svc.ProcessText(ProcessTextRequest{
		Text:      "原始文本",
		Mode:      TextModeSmart,
		TimeoutMs: 40,
	})
	if err != nil {
		t.Fatalf("timeout fallback should not return error, got %v", err)
	}
	if timeoutRes.ActualMode != TextModeFast || timeoutRes.SelectedText != "规范化文本。" || timeoutRes.RawText != "原始文本" {
		t.Fatalf("unexpected timeout fallback result: %+v", timeoutRes)
	}
	if timeoutRes.FallbackReason == "" || len(timeoutRes.Warnings) == 0 {
		t.Fatalf("expected fallback reason and warnings, got %+v", timeoutRes)
	}

	// 2. 后端 503 回退至 Fast
	unavailRes, err := svc.ProcessText(ProcessTextRequest{
		Text:      "原始文本",
		Mode:      TextModeRewrite,
		TimeoutMs: 1000,
	})
	if err != nil {
		t.Fatalf("503 fallback should not return error, got %v", err)
	}
	if unavailRes.ActualMode != TextModeFast || unavailRes.FallbackReason == "" {
		t.Fatalf("expected 503 fallback metadata, got %+v", unavailRes)
	}

	// 3. 服务未连接时：Smart 安全回退为 RawText，Fast 返回 UNAVAILABLE 错误
	disconnectedRT := NewRuntimeService(RuntimeConfig{DataDir: t.TempDir(), VoxkiteConfigDir: t.TempDir()})
	disconnSvc := NewRewriteService(disconnectedRT)

	smartDisconn, err := disconnSvc.ProcessText(ProcessTextRequest{Text: "保留原文", Mode: TextModeSmart})
	if err != nil {
		t.Fatalf("smart disconnected should safe-fallback, got err: %v", err)
	}
	if smartDisconn.ActualMode != TextModeRaw || smartDisconn.SelectedText != "保留原文" || smartDisconn.FallbackReason == "" {
		t.Fatalf("unexpected disconnected smart fallback: %+v", smartDisconn)
	}

	if _, fastErr := disconnSvc.ProcessText(ProcessTextRequest{Text: "保留原文", Mode: TextModeFast}); fastErr == nil {
		t.Fatalf("expected fast mode to return UNAVAILABLE when disconnected")
	}
}

func TestRewriteCancelTask(t *testing.T) {
	started := make(chan struct{})
	done := make(chan struct{})
	rt, _ := newMockRuntimeWithServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/text/rewrite" {
			close(started)
			select {
			case <-r.Context().Done():
			case <-done:
			}
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(func() { close(done) })

	svc := NewRewriteService(rt)
	errCh := make(chan error, 1)
	go func() {
		_, err := svc.ProcessText(ProcessTextRequest{
			TaskID:    "task-cancel-1",
			Text:      "测试取消文本",
			Mode:      TextModeSmart,
			TimeoutMs: 5000,
		})
		errCh <- err
	}()

	<-started
	if ok := svc.Cancel("task-cancel-1"); !ok {
		t.Fatalf("expected Cancel(task-cancel-1) to return true")
	}

	err := <-errCh
	var se *ServiceError
	if !errors.As(err, &se) || se.Code != "CANCELLED" {
		t.Fatalf("expected CANCELLED ServiceError, got %v", err)
	}
}

func TestRewriteGetCapabilities(t *testing.T) {
	rt, _ := newMockRuntimeWithServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz", "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{
						"id":           "qwen3-0.6b-q4-k-m",
						"task":         "llm",
						"verification": "verified",
					},
				},
			})
		case "/v1/models/qwen3-0.6b-q4-k-m/status":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    "qwen3-0.6b-q4-k-m",
				"state": "loaded",
			})
		case "/v1/system/resources":
			_ = json.NewEncoder(w).Encode(map[string]any{"audio_budget": map[string]any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))

	svc := NewRewriteService(rt)
	caps := svc.GetCapabilities()
	if caps.DefaultMode != TextModeFast || !caps.ServiceConnected || !caps.LLMAvailable || caps.LLMModelID != "qwen3-0.6b-q4-k-m" {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if len(caps.Styles) != 4 {
		t.Fatalf("expected 4 rewrite styles, got %d", len(caps.Styles))
	}
}

func TestRewriteRealVoxkiteServeIntegration(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          filepath.Join(tmp, "desktop-data"),
		VoxkiteConfigDir: filepath.Join(tmp, "voxkite-cfg"),
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		StartupTimeout:   15 * time.Second,
	})
	if _, err := rt.StartManaged(false); err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}
	defer func() {
		_, _ = rt.StopManaged()
	}()

	svc := NewRewriteService(rt)

	// 1. 真实连接 voxkite serve 执行 Fast (/v1/text/normalize)
	fastRes, err := svc.ProcessText(ProcessTextRequest{
		Text: "  hello   voxkite  ",
		Mode: TextModeFast,
	})
	if err != nil {
		t.Fatalf("real /v1/text/normalize failed: %v", err)
	}
	if fastRes.ActualMode != TextModeFast || fastRes.LLMInvoked || fastRes.RawText != "  hello   voxkite  " {
		t.Fatalf("unexpected real fast result: %+v", fastRes)
	}

	// 2. 真实连接 voxkite serve 执行 Smart (/v1/text/rewrite)：无 LLM 加载时应返回 503 并安全回退至 Fast
	smartRes, err := svc.ProcessText(ProcessTextRequest{
		Text: "  hello   voxkite  ",
		Mode: TextModeSmart,
	})
	if err != nil {
		t.Fatalf("real /v1/text/rewrite fallback returned error: %v", err)
	}
	if smartRes.ActualMode != TextModeFast || smartRes.FallbackReason == "" || smartRes.RawText != "  hello   voxkite  " {
		t.Fatalf("expected safe fallback to fast on real voxkite serve, got %+v", smartRes)
	}
}
