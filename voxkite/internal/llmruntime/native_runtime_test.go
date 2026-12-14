//go:build native

package llmruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// nativeRuntimeDir returns the directory of the installed runtime of this
// machine. It reports an empty string when the runtime is not installed.
func nativeRuntimeDir() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	dir := filepath.Join(base, "voxkite", "runtime", "llama.cpp", Build, "llama-"+Build)
	if _, err := os.Stat(filepath.Join(dir, ServerEntrypoint)); err != nil {
		return ""
	}
	return dir
}

// nativeModelPath returns the path of the test model of this machine. It
// reports an empty string when the model is missing.
func nativeModelPath() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return ""
	}
	path := filepath.Join(base, "voxkite", "models", "llm", "Qwen3-0.6B-Q4_K_M.gguf")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// nativeChatMessage is one message of the chat completion probe.
type nativeChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// nativeChatRequest is the request of the chat completion probe.
type nativeChatRequest struct {
	Model      string              `json:"model"`
	Messages   []nativeChatMessage `json:"messages"`
	MaxTokens  int                 `json:"max_tokens"`
	ChatFormat string              `json:"chat_format"`
}

// nativeChatResponse is the response of the chat completion probe.
type nativeChatResponse struct {
	Choices []struct {
		Message struct {
			Content          string  `json:"content"`
			ReasoningContent *string `json:"reasoning_content"`
		} `json:"message"`
	} `json:"choices"`
}

// TestTheManagedRuntimeServesTheRealModel starts the real llama-server
// through the managed supervisor and verifies the runtime behaviour against
// the real model.
//
// The test skips when the runtime or the model is not installed.
func TestTheManagedRuntimeServesTheRealModel(t *testing.T) {
	runtimeDir := nativeRuntimeDir()
	if runtimeDir == "" {
		t.Skip("the llama.cpp runtime is not installed, the native acceptance is skipped")
	}
	modelPath := nativeModelPath()
	if modelPath == "" {
		t.Skip("the test model is not installed, the native acceptance is skipped")
	}

	logPath := filepath.Join(t.TempDir(), "llama-server.log")
	supervisor, err := NewSupervisor(SupervisorOptions{
		InstallDir: runtimeDir,
		ModelPath:  modelPath,
		Port:       18099,
		IdleUnload: 15 * time.Second,
		LogFile:    logPath,
	})
	if err != nil {
		t.Fatalf("cannot create the supervisor: %v", err)
	}
	defer func() {
		if err := supervisor.Close(); err != nil {
			t.Errorf("cannot close the supervisor: %v", err)
		}
	}()

	client := &http.Client{Timeout: 120 * time.Second}

	// Cold start: the first request starts the server.
	start := time.Now()
	endpoint, err := supervisor.Acquire(context.Background())
	if err != nil {
		t.Fatalf("cannot start the managed llama-server: %v", err)
	}
	coldStart := time.Since(start)
	t.Logf("cold start (process start to healthy server): %s", coldStart)

	if endpoint.BaseURL != "http://127.0.0.1:18099" {
		t.Fatalf("the endpoint holds the base url %q", endpoint.BaseURL)
	}

	// The health endpoint answers.
	health := fetchJSON(t, client, http.MethodGet, endpoint.BaseURL+"/health", endpoint.APIKey, nil)
	t.Logf("health: %s", health)
	if !strings.Contains(health, "ok") {
		t.Fatalf("the health endpoint holds %q", health)
	}

	// The props endpoint is readable.
	props := fetchJSON(t, client, http.MethodGet, endpoint.BaseURL+"/props", endpoint.APIKey, nil)
	t.Logf("props: %s", truncate(props, 600))
	if !strings.Contains(props, "total_slots") {
		t.Fatalf("the props endpoint holds no total_slots: %s", truncate(props, 600))
	}
	if !strings.Contains(props, Build) {
		t.Fatalf("the props endpoint holds no build info: %s", truncate(props, 600))
	}

	// The chat completion answers and the thinking mode is disabled.
	request := nativeChatRequest{
		Model:     "local",
		MaxTokens: 64,
		Messages: []nativeChatMessage{
			{Role: "user", Content: "把「明天早上九点开会」改写成正式书面语，只输出改写结果。"},
		},
	}
	body, err := json.Marshal(request)
	if err != nil {
		t.Fatalf("cannot encode the chat request: %v", err)
	}
	raw := fetchJSON(t, client, http.MethodPost, endpoint.BaseURL+"/v1/chat/completions", endpoint.APIKey, body)
	t.Logf("chat completion: %s", truncate(raw, 800))

	var response nativeChatResponse
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatalf("cannot decode the chat response: %v", err)
	}
	if len(response.Choices) == 0 {
		t.Fatalf("the chat response holds no choice: %s", truncate(raw, 800))
	}
	message := response.Choices[0].Message
	if message.Content == "" {
		t.Fatal("the chat response holds no content")
	}
	if message.ReasoningContent != nil && strings.TrimSpace(*message.ReasoningContent) != "" {
		t.Fatalf("the chat response holds the reasoning content %q", *message.ReasoningContent)
	}
	if strings.Contains(message.Content, "<think>") {
		t.Fatalf("the chat response holds a think block: %q", message.Content)
	}

	// The server listens on the loopback interface only.
	assertLoopbackOnly(t, 18099)

	if err := supervisor.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}

	// The idle timeout unloads the server.
	idleStart := time.Now()
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) && supervisor.Running() {
		time.Sleep(200 * time.Millisecond)
	}
	if supervisor.Running() {
		t.Fatal("the managed server was not unloaded after the idle timeout")
	}
	t.Logf("idle unload after %s", time.Since(idleStart))

	// The next request starts the server again.
	reloadStart := time.Now()
	if _, err := supervisor.Acquire(context.Background()); err != nil {
		t.Fatalf("cannot start the managed llama-server again: %v", err)
	}
	t.Logf("reload after the idle unload: %s", time.Since(reloadStart))
	if !supervisor.Running() {
		t.Fatal("the managed server does not run after the reload")
	}
	if err := supervisor.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
}

// newNativeClient returns the HTTP client of the native probes.
func newNativeClient() *http.Client {
	return &http.Client{Timeout: 120 * time.Second}
}

// fetchJSON performs a request against the managed server and returns the
// body of the answer.
func fetchJSON(t *testing.T, client *http.Client, method, url, apiKey string, body []byte) string {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("cannot build the request %s: %v", url, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("the request %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	payload := make([]byte, 0, 4096)
	buf := make([]byte, 4096)
	for {
		n, err := resp.Body.Read(buf)
		payload = append(payload, buf[:n]...)
		if err != nil {
			break
		}
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the request %s answered with the status %d: %s", url, resp.StatusCode, string(payload))
	}
	return string(payload)
}

// assertLoopbackOnly verifies that the port is only bound on the loopback
// interface.
func assertLoopbackOnly(t *testing.T, port int) {
	t.Helper()
	listeners, err := exec.Command("lsof", "-nP", "-iTCP", "-sTCP:LISTEN").CombinedOutput()
	if err != nil {
		t.Skipf("lsof cannot list the listening sockets: %v", err)
	}
	found := false
	for _, line := range strings.Split(string(listeners), "\n") {
		if !strings.Contains(line, fmt.Sprintf(":%d", port)) {
			continue
		}
		found = true
		if !strings.Contains(line, "127.0.0.1") && !strings.Contains(line, "[::1]") {
			t.Fatalf("the managed server listens on a routable address: %s", line)
		}
	}
	if !found {
		t.Fatalf("the port %d is not listed by lsof", port)
	}
	t.Logf("lsof reports the port %d on the loopback interface only", port)
}

// truncate shortens a payload for the log output.
func truncate(payload string, limit int) string {
	if len(payload) <= limit {
		return payload
	}
	return payload[:limit] + "..."
}
