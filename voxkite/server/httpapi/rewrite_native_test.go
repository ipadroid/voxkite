//go:build native

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/providers/llamacpp"
	"github.com/ipadroid/voxkite/server/middleware"
)

// countingServer is the managed llama.cpp server of the native test.
//
// The server counts the acquisitions, so the test can prove that a refused
// request never started the server and never reached the model.
type countingServer struct {
	inner    *llmruntime.Supervisor
	acquires int
	port     int
}

func (s *countingServer) Acquire(ctx context.Context) (llamacpp.Endpoint, error) {
	s.acquires++
	endpoint, err := s.inner.Acquire(ctx)
	if err != nil {
		return llamacpp.Endpoint{}, err
	}
	if port := portOf(endpoint.BaseURL); port != 0 {
		s.port = port
	}
	return llamacpp.Endpoint{BaseURL: endpoint.BaseURL, APIKey: endpoint.APIKey}, nil
}

func (s *countingServer) Release() error { return s.inner.Release() }
func (s *countingServer) Close() error   { return s.inner.Close() }

// portOf returns the port of a base url.
func portOf(baseURL string) int {
	trimmed := strings.TrimPrefix(strings.TrimPrefix(baseURL, "http://"), "https://")
	index := strings.LastIndex(trimmed, ":")
	if index < 0 {
		return 0
	}
	port, err := strconv.Atoi(trimmed[index+1:])
	if err != nil {
		return 0
	}
	return port
}

// nativeRuntimeAndModel returns the directory of the installed llama.cpp
// runtime and the file of the test model.
//
// A machine without the runtime or without the model makes the native test
// skip: it never fails and it never downloads anything.
func nativeRuntimeAndModel(t *testing.T) (string, string) {
	t.Helper()
	installer, err := llmruntime.NewInstaller(llmruntime.InstallerOptions{})
	if err != nil {
		t.Skipf("the runtime manager is not available: %v", err)
	}
	root := installer.Root()
	build, err := llmruntime.ReadCurrent(root)
	if err != nil || build == "" {
		build = llmruntime.Build
	}
	candidates, err := filepath.Glob(filepath.Join(root, build, "*", llmruntime.ServerEntrypoint))
	if err != nil {
		t.Skipf("the runtime directory cannot be read: %v", err)
	}
	runtimeDir := ""
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		runtimeDir = filepath.Dir(candidate)
		break
	}
	if runtimeDir == "" {
		t.Skipf("the llama.cpp runtime is not installed below %q", root)
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Skipf("the cache directory is not available: %v", err)
	}
	modelPath := filepath.Join(cache, "voxkite", "models", "llm", "Qwen3-0.6B-Q4_K_M.gguf")
	if _, err := os.Stat(modelPath); err != nil {
		t.Skipf("the test model is not installed: %v", err)
	}
	return runtimeDir, modelPath
}

// nativeRewriteServer starts the managed llama.cpp server of the native
// test and returns the server and its rewriter.
func nativeRewriteServer(t *testing.T) (*countingServer, *llamacpp.Rewriter) {
	t.Helper()
	runtimeDir, modelPath := nativeRuntimeAndModel(t)
	logPath := filepath.Join(t.TempDir(), "llama-server.log")
	supervisor, err := llmruntime.NewSupervisor(llmruntime.SupervisorOptions{
		InstallDir: runtimeDir,
		ModelPath:  modelPath,
		Host:       llmruntime.DefaultLoopbackHost,
		IdleUnload: 30 * time.Second,
		LogFile:    logPath,
	})
	if err != nil {
		t.Skipf("the managed llama.cpp runtime is not available: %v", err)
	}
	server := &countingServer{inner: supervisor}
	rewriter, err := llamacpp.New(llamacpp.Options{
		Mode:        llamacpp.ModeManaged,
		Model:       "qwen3-0.6b-q4-k-m",
		ModelPath:   modelPath,
		RuntimeDir:  runtimeDir,
		Timeout:     120 * time.Second,
		Temperature: 0.1,
		Threads:     4,
		CtxSize:     2048,
		IdleUnload:  30 * time.Second,
		Server:      server,
	})
	if err != nil {
		if closeErr := supervisor.Close(); closeErr != nil {
			t.Errorf("Close: %v", closeErr)
		}
		t.Skipf("the managed rewriter is not available: %v", err)
	}
	return server, rewriter
}

// nativeRewriteHandler builds the handler of the native test.
func nativeRewriteHandler(t *testing.T, rewriter *llamacpp.Rewriter) http.Handler {
	t.Helper()
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		t.Fatalf("NewNormalizer: %v", err)
	}
	processor := transcript.NewProcessor(normalizer, rewriter)
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	return RewriteHandler(RewriteOptions{Auth: auth, Processor: processor})
}

// nativeRequest sends a request to the handler of the native test.
func nativeRequest(t *testing.T, h http.Handler, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer native")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

// TestNativeRewriteEndpointRunsTheRealModel runs the endpoint with the real
// llama.cpp runtime and the real model.
//
// The test records the status, the answer and the selected text of a smart
// request and of a rewrite request with a style. It proves that a refused
// request never starts the server and never reaches the model, that the
// assessment policy refuses the request and that the thinking mode of the
// model is really off.
func TestNativeRewriteEndpointRunsTheRealModel(t *testing.T) {
	server, rewriter := nativeRewriteServer(t)
	h := nativeRewriteHandler(t, rewriter)

	t.Run("smart", func(t *testing.T) {
		w := nativeRequest(t, h, `{"text":"今天 天气 很 好 我们 去 公园 吧","mode":"smart"}`)
		t.Logf("status: %d", w.Code)
		t.Logf("body: %s", w.Body.String())
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var got struct {
			Raw        string   `json:"raw_text"`
			Normalized string   `json:"normalized_text"`
			Rewritten  string   `json:"rewritten_text"`
			Selected   string   `json:"selected_text"`
			Warnings   []string `json:"warnings"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		t.Logf("selected: %q", got.Selected)
		if got.Raw == "" {
			t.Fatal("the answer holds no raw text")
		}
		if got.Selected == "" {
			t.Fatal("the answer holds no selected text")
		}
		if strings.Contains(strings.ToLower(got.Selected), "<think>") {
			t.Error("the answer holds a thinking fragment")
		}
	})

	t.Run("rewrite with a style", func(t *testing.T) {
		w := nativeRequest(t, h, `{"text":"今天 天气 很 好 我们 去 公园 吧","mode":"rewrite","style":"casual"}`)
		t.Logf("status: %d", w.Code)
		t.Logf("body: %s", w.Body.String())
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		var got struct {
			Selected string   `json:"selected_text"`
			Warnings []string `json:"warnings"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		t.Logf("selected: %q", got.Selected)
		t.Logf("warnings: %v", got.Warnings)
		if strings.Contains(strings.ToLower(got.Selected), "<think>") {
			t.Error("the answer holds a thinking fragment")
		}
	})

	t.Run("an unknown style reaches no model", func(t *testing.T) {
		before := server.acquires
		w := nativeRequest(t, h, `{"text":"今天天气很好。","mode":"rewrite","style":"verbose"}`)
		t.Logf("status: %d", w.Code)
		t.Logf("body: %s", w.Body.String())
		if w.Code != 400 || !strings.Contains(w.Body.String(), "INVALID_ARGUMENT") {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		if server.acquires != before {
			t.Fatalf("the request reached the server: %d acquisitions", server.acquires)
		}
		t.Logf("acquisitions of the server: %d", server.acquires)
	})

	t.Run("the assessment policy reaches no model", func(t *testing.T) {
		before := server.acquires
		w := nativeRequest(t, h, `{"text":"今天天气很好。","mode":"smart","purpose":"assessment"}`)
		t.Logf("status: %d", w.Code)
		t.Logf("body: %s", w.Body.String())
		if w.Code != 422 || !strings.Contains(w.Body.String(), "ASSESSMENT_POLICY") {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		if server.acquires != before {
			t.Fatalf("the request reached the server: %d acquisitions", server.acquires)
		}
		t.Logf("acquisitions of the server: %d", server.acquires)
	})

	t.Run("the thinking mode is off", func(t *testing.T) {
		endpoint, err := server.inner.Acquire(context.Background())
		if err != nil {
			t.Fatalf("Acquire: %v", err)
		}
		defer func() {
			if err := server.inner.Release(); err != nil {
				t.Errorf("Release: %v", err)
			}
		}()
		body := `{"model":"local","max_tokens":64,"messages":[{"role":"user","content":"把「明天早上九点开会」改写成正式书面语，只输出改写结果。"}]}`
		raw, err := nativeChat(endpoint.BaseURL, endpoint.APIKey, body)
		if err != nil {
			t.Fatalf("the chat completion failed: %v", err)
		}
		t.Logf("chat completion: %s", raw)
		var answer struct {
			Choices []struct {
				Message struct {
					Content          string  `json:"content"`
					ReasoningContent *string `json:"reasoning_content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(raw), &answer); err != nil {
			t.Fatal(err)
		}
		if len(answer.Choices) == 0 {
			t.Fatal("the answer holds no choice")
		}
		message := answer.Choices[0].Message
		if message.ReasoningContent != nil && strings.TrimSpace(*message.ReasoningContent) != "" {
			t.Fatalf("the model produced a reasoning content: %q", *message.ReasoningContent)
		}
		if strings.Contains(strings.ToLower(message.Content), "<think>") {
			t.Fatalf("the model produced a thinking fragment: %q", message.Content)
		}
	})

	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
		if server.port != 0 {
			out, err := exec.Command("pgrep", "-f", fmt.Sprintf("llama-server.*%d", server.port)).CombinedOutput()
			if err == nil {
				t.Fatalf("a llama-server is still running on the port %d: %s", server.port, out)
			}
			t.Logf("no llama-server runs on the port %d", server.port)
		}
	})
}

// nativeChat sends a chat completion to the managed server.
func nativeChat(baseURL, apiKey, body string) (string, error) {
	client := &http.Client{Timeout: 120 * time.Second}
	req, err := http.NewRequest("POST", baseURL+"/v1/chat/completions", strings.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("the server answered with the status %d", resp.StatusCode)
	}
	return string(payload), nil
}
