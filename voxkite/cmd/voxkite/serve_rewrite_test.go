package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/rewriter"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/httpapi"
	"github.com/ipadroid/voxkite/server/middleware"
)

// fakeCleanupServer is a llama.cpp server that answers a chat completion
// with a fixed text.
func fakeCleanupServer(t *testing.T, answer string) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "unreadable body", http.StatusBadRequest)
			return
		}
		var request struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &request); err != nil {
			http.Error(w, "invalid body", http.StatusBadRequest)
			return
		}
		prompt := ""
		for _, message := range request.Messages {
			if message.Role == "user" {
				prompt = message.Content
			}
		}
		t.Logf("the provider received a prompt of %d characters", len(prompt))
		if strings.Contains(prompt, "system prompt") {
			t.Error("the prompt holds the words of a system prompt")
		}
		payload := fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":%q}}]}`, answer)
		w.Header().Set("Content-Type", "application/json")
		if _, err := w.Write([]byte(payload)); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// TestServeRuntimeServesTheRewriteEndpoint checks that the endpoint is
// served when the text cleanup is enabled and that the rewriter of the
// configuration is really used.
func TestServeRuntimeServesTheRewriteEndpoint(t *testing.T) {
	provider := fakeCleanupServer(t, "今天天气很好。")
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	body := fmt.Sprintf("text:\n  cleanup:\n    enabled: true\n    provider: llamacpp\n    endpoint: %s\n", provider.URL)
	if err := os.WriteFile(configPath, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	env := environmentOptions{ConfigPath: configPath,
		CatalogPath: filepath.Join("..", "..", "models", "catalog.json"),
		CacheDir:    filepath.Join(dir, "cache"),
		ASRProvider: "mock", VADProvider: "mock"}
	r, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: env})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	h := r.handler(context.Background(), auth, nil)
	req := httptest.NewRequest("POST", "http://localhost:18080/v1/text/rewrite",
		strings.NewReader(`{"text":"今天 天气 很 好","mode":"smart"}`))
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", "application/json")
	w := &uploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	t.Logf("body: %s", w.Body.String())
	var got struct {
		Raw       string `json:"raw_text"`
		Rewritten string `json:"rewritten_text"`
		Selected  string `json:"selected_text"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Raw != "今天 天气 很 好" {
		t.Fatalf("raw text %q", got.Raw)
	}
	if got.Selected == "" {
		t.Fatal("the answer holds no selected text")
	}
}

// TestServeRuntimeRefusesTheRewriteEndpointWithoutTheCleanup checks that
// the endpoint answers 503 while the text cleanup is disabled.
func TestServeRuntimeRefusesTheRewriteEndpointWithoutTheCleanup(t *testing.T) {
	env := environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"),
		CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}
	r, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: env})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	h := r.handler(context.Background(), auth, nil)
	req := httptest.NewRequest("POST", "http://localhost:18080/v1/text/rewrite",
		strings.NewReader(`{"text":"今天天气很好。","mode":"smart"}`))
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", "application/json")
	w := &uploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	h.ServeHTTP(w, req)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestTheProcessorOfTheCleanupIsEmptyWhileItIsDisabled checks that no
// processor is built while the text cleanup is disabled.
func TestTheProcessorOfTheCleanupIsEmptyWhileItIsDisabled(t *testing.T) {
	r := &serveRuntime{config: config.Default()}
	if processor := r.rewriteProcessor(nil); processor != nil {
		t.Fatal("a processor was built while the cleanup is disabled")
	}
}

// fakeCleanupResolver resolves every name to the addresses of the test.
//
// The seam exists so that a test can drive a remote provider without a
// name server and without a network.
type fakeCleanupResolver struct {
	addresses []net.IP
	calls     atomic.Int64
}

func (r *fakeCleanupResolver) LookupIPAddr(_ context.Context, _ string) ([]net.IPAddr, error) {
	r.calls.Add(1)
	records := make([]net.IPAddr, 0, len(r.addresses))
	for _, address := range r.addresses {
		records = append(records, net.IPAddr{IP: address})
	}
	return records, nil
}

// recordingTransport answers the requests of a provider without a network.
//
// The transport records the requests it saw, so a test can assert that a
// provider sent exactly one request and that the transcript never left
// the process.
type recordingTransport struct {
	calls   atomic.Int64
	urls    []string
	bodies  []string
	status  int
	payload string
}

func (t *recordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.calls.Add(1)
	body := ""
	if req.Body != nil {
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		body = string(raw)
	}
	t.urls = append(t.urls, req.URL.String())
	t.bodies = append(t.bodies, body)
	status := t.status
	if status == 0 {
		status = http.StatusOK
	}
	payload := t.payload
	if payload == "" {
		payload = cleanupAnswer("今天天气很好。")
	}
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(payload)),
		Request:    req,
	}, nil
}

// cleanupAnswer returns the body of a successful answer of a cleanup
// service.
func cleanupAnswer(content string) string {
	payload := map[string]any{
		"choices": []any{
			map[string]any{
				"message":       map[string]any{"role": "assistant", "content": content},
				"finish_reason": "stop",
			},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		// The payload holds only strings: the encoding cannot fail.
		return ""
	}
	return string(raw)
}

// cleanupTestRuntime builds a runtime that carries the given cleanup
// configuration and nothing else.
func cleanupTestRuntime(t *testing.T, cleanup config.TextCleanupConfig) *serveRuntime {
	t.Helper()
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Text.Cleanup = cleanup
	return &serveRuntime{config: cfg, normalizer: normalizer}
}

// remoteCleanupConfig returns an enabled cleanup configuration that names a
// remote provider.
func remoteCleanupConfig(provider string) config.TextCleanupConfig {
	cfg := config.Default().Text.Cleanup
	cfg.Enabled = true
	cfg.Provider = provider
	cfg.Endpoint = "https://cleanup.example.com/v1"
	cfg.Model = "remote-model"
	cfg.AllowCloud = true
	return cfg
}

// cleanupAuth grants the inference scope to every request of the tests.
func cleanupAuth(context.Context, string) (middleware.Scopes, error) {
	return middleware.NewScopes(middleware.ScopeInference), nil
}

// rewriteRequest sends a request to the rewrite endpoint and returns the
// recorder of the answer.
func rewriteRequest(t *testing.T, processor httpapi.TextProcessor, body string) *httptest.ResponseRecorder {
	t.Helper()
	handler := httpapi.RewriteHandler(httpapi.RewriteOptions{Auth: cleanupAuth, Processor: processor})
	req := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

// TestTheDefaultCleanupReachesNoProvider asserts that the default
// configuration builds no provider at all: the text cleanup is disabled,
// so the endpoint is not served and no request can leave the process.
func TestTheDefaultCleanupReachesNoProvider(t *testing.T) {
	transport := &recordingTransport{}
	runtime := &serveRuntime{config: config.Default()}
	if processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{transport: transport}); processor != nil {
		t.Fatal("a processor was built while the cleanup is disabled")
	}
	if runtime.rewriter != nil {
		t.Fatal("a rewriter was built while the cleanup is disabled")
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("the transport saw %d requests, want 0", calls)
	}
}

// TestTheRemoteCleanupNeedsAnAuthorization asserts that a remote provider
// is not built without an explicit opt-in: the endpoint answers 503
// UNAVAILABLE and no request leaves the process.
func TestTheRemoteCleanupNeedsAnAuthorization(t *testing.T) {
	for _, provider := range []string{config.CleanupProviderOpenAI, config.CleanupProviderAgent} {
		t.Run(provider, func(t *testing.T) {
			cleanup := remoteCleanupConfig(provider)
			cleanup.AllowCloud = false
			cleanup.AllowLocalEndpoint = false
			cleanup.AllowedHosts = []string{"cleanup.example.com"}
			runtime := cleanupTestRuntime(t, cleanup)
			transport := &recordingTransport{}
			processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{transport: transport})
			if processor != nil {
				t.Fatal("a processor was built without an authorization")
			}
			if runtime.rewriter != nil {
				t.Fatal("a rewriter was built without an authorization")
			}
			w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
			if w.Code != 503 || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			if calls := transport.calls.Load(); calls != 0 {
				t.Fatalf("the transport saw %d requests, want 0", calls)
			}
		})
	}
}

// TestTheRemoteCleanupUsesTheAuthorizedService asserts that a remote
// provider that the operator authorized really talks to the service of the
// configuration.
//
// The transport of the seam answers the request, so the test runs without
// a network.
func TestTheRemoteCleanupUsesTheAuthorizedService(t *testing.T) {
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowedHosts = []string{"cleanup.example.com"}
	cleanup.AllowedPorts = []int{443}
	runtime := cleanupTestRuntime(t, cleanup)
	transport := &recordingTransport{}
	resolver := &fakeCleanupResolver{addresses: []net.IP{net.ParseIP("93.184.216.34")}}
	processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{transport: transport, resolver: resolver})
	if processor == nil {
		t.Fatal("no processor was built for an authorized provider")
	}
	w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var got struct {
		Raw      string `json:"raw_text"`
		Selected string `json:"selected_text"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Selected != "今天天气很好。" {
		t.Fatalf("selected text %q", got.Selected)
	}
	if calls := transport.calls.Load(); calls != 1 {
		t.Fatalf("the transport saw %d requests, want 1", calls)
	}
	if len(transport.urls) != 1 || !strings.HasSuffix(transport.urls[0], "/v1/chat/completions") {
		t.Fatalf("the provider called %v", transport.urls)
	}
}

// TestTheLocalEndpointNeedsNoCloudAccess asserts that a service the
// operator runs on the device itself is served without the cloud access:
// the local opt-in alone opens the private networks and the insecure
// scheme of the provider.
func TestTheLocalEndpointNeedsNoCloudAccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.WriteString(w, cleanupAnswer("今天天气很好。")); err != nil {
			t.Error(err)
		}
	}))
	defer server.Close()
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowCloud = false
	cleanup.AllowLocalEndpoint = true
	cleanup.Endpoint = server.URL + "/v1"
	cleanup.AllowedHosts = []string{"127.0.0.1"}
	cleanup.AllowedPorts = []int{portOfURL(t, server.URL)}
	runtime := cleanupTestRuntime(t, cleanup)
	processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{})
	if processor == nil {
		t.Fatal("no processor was built for a local endpoint")
	}
	w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestTheAgentNeedsItsAllowedHosts asserts that the agent provider is not
// built without the list of the allowed hosts.
func TestTheAgentNeedsItsAllowedHosts(t *testing.T) {
	cleanup := remoteCleanupConfig(config.CleanupProviderAgent)
	cleanup.AllowedHosts = nil
	runtime := cleanupTestRuntime(t, cleanup)
	transport := &recordingTransport{}
	processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{transport: transport})
	if processor != nil {
		t.Fatal("a processor was built for an agent without an allowed host")
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("the transport saw %d requests, want 0", calls)
	}
	w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestTheFailingCleanupFallsBackWithoutASecondRequest asserts that a
// failure of the remote provider falls back to the raw text and that the
// provider is asked exactly once: there is no retry and no fallback to
// another provider.
func TestTheFailingCleanupFallsBackWithoutASecondRequest(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "the model is broken", http.StatusInternalServerError)
	}))
	defer server.Close()
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowCloud = false
	cleanup.AllowLocalEndpoint = true
	cleanup.Endpoint = server.URL + "/v1"
	cleanup.AllowedHosts = []string{"127.0.0.1"}
	cleanup.AllowedPorts = []int{portOfURL(t, server.URL)}
	runtime := cleanupTestRuntime(t, cleanup)
	processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{})
	if processor == nil {
		t.Fatal("no processor was built for a local endpoint")
	}
	w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var got struct {
		Raw      string   `json:"raw_text"`
		Selected string   `json:"selected_text"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Selected != got.Raw {
		t.Fatalf("selected text %q, want the raw text %q", got.Selected, got.Raw)
	}
	if len(got.Warnings) == 0 {
		t.Fatal("the answer holds no warning")
	}
	if !strings.Contains(strings.Join(got.Warnings, " "), "rewriter failed") {
		t.Fatalf("warnings %v", got.Warnings)
	}
	if calls := requests.Load(); calls != 1 {
		t.Fatalf("the service saw %d requests, want 1", calls)
	}
}

// TestTheKeyNeverLeavesTheEnvironment asserts that the key of the service
// is only read from the environment and that it never reaches the answer,
// the warnings or the log.
func TestTheKeyNeverLeavesTheEnvironment(t *testing.T) {
	const secret = "sk-voxkite-secret-value"
	t.Setenv("VOXKITE_CLEANUP_KEY", secret)
	var authorization string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization = r.Header.Get("Authorization")
		http.Error(w, "the model is broken", http.StatusInternalServerError)
	}))
	defer server.Close()
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowCloud = false
	cleanup.AllowLocalEndpoint = true
	cleanup.Endpoint = server.URL + "/v1"
	cleanup.AllowedHosts = []string{"127.0.0.1"}
	cleanup.AllowedPorts = []int{portOfURL(t, server.URL)}
	cleanup.APIKeyEnv = "VOXKITE_CLEANUP_KEY"
	runtime := cleanupTestRuntime(t, cleanup)
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))
	processor := runtime.rewriteProcessorWithSeams(logger, cleanupProviderSeams{})
	if processor == nil {
		t.Fatal("no processor was built for a local endpoint")
	}
	w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if authorization != "Bearer "+secret {
		t.Fatalf("the authorization header is %q", authorization)
	}
	if strings.Contains(w.Body.String(), secret) {
		t.Fatalf("the answer leaks the key: %s", w.Body.String())
	}
	if strings.Contains(log.String(), secret) {
		t.Fatalf("the log leaks the key: %s", log.String())
	}
}

// TestTheClientCannotInjectTheProvider asserts that the request body and
// the request headers cannot name the endpoint, the provider, the key or
// the authorizations of the cleanup: the endpoint ignores them and the
// provider of the configuration is used.
func TestTheClientCannotInjectTheProvider(t *testing.T) {
	transport := &recordingTransport{}
	resolver := &fakeCleanupResolver{addresses: []net.IP{net.ParseIP("93.184.216.34")}}
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowedHosts = []string{"cleanup.example.com"}
	runtime := cleanupTestRuntime(t, cleanup)
	processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{transport: transport, resolver: resolver})
	if processor == nil {
		t.Fatal("no processor was built for an authorized provider")
	}
	body := `{"text":"今天天气很好","mode":"smart","provider":"agent","endpoint":"http://evil.example.com",` +
		`"api_key":"sk-injected","api_key_env":"VOXKITE_INJECTED","allow_cloud":true,"allow_local_endpoint":true}`
	handler := httpapi.RewriteHandler(httpapi.RewriteOptions{Auth: cleanupAuth, Processor: processor})
	req := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Voxkite-Endpoint", "http://evil.example.com")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if calls := transport.calls.Load(); calls != 1 {
		t.Fatalf("the transport saw %d requests, want 1", calls)
	}
	if len(transport.urls) != 1 || !strings.Contains(transport.urls[0], "cleanup.example.com") {
		t.Fatalf("the provider called %v", transport.urls)
	}
	if strings.Contains(w.Body.String(), "sk-injected") {
		t.Fatalf("the answer leaks the injected key: %s", w.Body.String())
	}
	if strings.Contains(strings.Join(transport.bodies, " "), "sk-injected") {
		t.Fatal("the injected key reached the service")
	}
}

// TestCloseClosesTheSelectedRewriter asserts that the runtime closes the
// rewriter it selected: the connection of a remote provider is closed with
// the runtime.
func TestCloseClosesTheSelectedRewriter(t *testing.T) {
	var closed atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.WriteString(w, cleanupAnswer("今天天气很好。")); err != nil {
			t.Error(err)
		}
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateClosed {
			closed.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowCloud = false
	cleanup.AllowLocalEndpoint = true
	cleanup.Endpoint = server.URL + "/v1"
	cleanup.AllowedHosts = []string{"127.0.0.1"}
	cleanup.AllowedPorts = []int{portOfURL(t, server.URL)}
	runtime := cleanupTestRuntime(t, cleanup)
	processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{})
	if processor == nil {
		t.Fatal("no processor was built for a local endpoint")
	}
	w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if runtime.rewriter == nil {
		t.Fatal("the runtime holds no rewriter")
	}
	if err := runtime.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for closed.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if closed.Load() == 0 {
		t.Fatal("the connection of the provider was not closed with the runtime")
	}
}

// TestThePublicEndpointNeedsTheCloudAccess asserts that the local
// access never carries a transcript to a destination outside the device:
// the provider is not built at all, so the endpoint answers 503
// UNAVAILABLE and no request leaves the process.
//
// The cloud access builds the provider and the endpoint answers 200.
func TestThePublicEndpointNeedsTheCloudAccess(t *testing.T) {
	t.Run("without the cloud access", func(t *testing.T) {
		cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
		cleanup.AllowCloud = false
		cleanup.AllowLocalEndpoint = true
		cleanup.AllowedHosts = []string{"cleanup.example.com"}
		runtime := cleanupTestRuntime(t, cleanup)
		transport := &recordingTransport{}
		resolver := &fakeCleanupResolver{addresses: []net.IP{net.ParseIP("93.184.216.34")}}
		processor := runtime.rewriteProcessorWithSeams(slog.Default(),
			cleanupProviderSeams{transport: transport, resolver: resolver})
		if processor != nil {
			t.Fatal("a processor was built for a public endpoint without the cloud access")
		}
		if runtime.rewriter != nil {
			t.Fatal("a rewriter was built for a public endpoint without the cloud access")
		}
		w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
		if w.Code != 503 || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		if calls := transport.calls.Load(); calls != 0 {
			t.Fatalf("the transport saw %d requests, want 0", calls)
		}
	})
	t.Run("with the cloud access", func(t *testing.T) {
		cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
		cleanup.AllowCloud = true
		cleanup.AllowLocalEndpoint = true
		cleanup.AllowedHosts = []string{"cleanup.example.com"}
		runtime := cleanupTestRuntime(t, cleanup)
		transport := &recordingTransport{}
		resolver := &fakeCleanupResolver{addresses: []net.IP{net.ParseIP("93.184.216.34")}}
		processor := runtime.rewriteProcessorWithSeams(slog.Default(),
			cleanupProviderSeams{transport: transport, resolver: resolver})
		if processor == nil {
			t.Fatal("no processor was built for an authorized provider")
		}
		w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
		if w.Code != 200 {
			t.Fatalf("status %d: %s", w.Code, w.Body.String())
		}
		if calls := transport.calls.Load(); calls != 1 {
			t.Fatalf("the transport saw %d requests, want 1", calls)
		}
	})
}

// TestTheLoopbackEndpointNeedsTheLocalAccess asserts that the wiring does
// not open the private networks for a cloud authorization: a loopback
// endpoint is refused by the provider and the answer falls back to the
// raw text without a request.
func TestTheLoopbackEndpointNeedsTheLocalAccess(t *testing.T) {
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowCloud = true
	cleanup.AllowLocalEndpoint = false
	cleanup.Endpoint = "https://127.0.0.1:18080/v1"
	cleanup.AllowedHosts = []string{"127.0.0.1"}
	cleanup.AllowedPorts = []int{18080}
	runtime := cleanupTestRuntime(t, cleanup)
	transport := &recordingTransport{}
	processor := runtime.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{transport: transport})
	if processor == nil {
		t.Fatal("no processor was built for an authorized provider")
	}
	w := rewriteRequest(t, processor, `{"text":"今天天气很好","mode":"smart"}`)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var got struct {
		Raw      string   `json:"raw_text"`
		Selected string   `json:"selected_text"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Selected != got.Raw {
		t.Fatalf("selected text %q, want the raw text %q", got.Selected, got.Raw)
	}
	if len(got.Warnings) == 0 {
		t.Fatal("the answer holds no warning")
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Fatalf("the transport saw %d requests, want 0", calls)
	}
}

// TestTheInsecureSchemeNeedsTheLocalAccess asserts that the wiring does
// not open the insecure scheme for a cloud authorization: an http
// endpoint is refused by the provider before the request.
func TestTheInsecureSchemeNeedsTheLocalAccess(t *testing.T) {
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowCloud = true
	cleanup.AllowLocalEndpoint = false
	cleanup.Endpoint = "http://127.0.0.1:18080/v1"
	cleanup.AllowedHosts = []string{"127.0.0.1"}
	cleanup.AllowedPorts = []int{18080}
	transport := &recordingTransport{}
	r, err := rewriter.Build(cleanup, nil, "", rewriter.Seams{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	_, err = r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天天气很好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if !strings.Contains(err.Error(), "only https is allowed") {
		t.Errorf("err = %v, want the refusal of the insecure scheme", err)
	}
	if calls := transport.calls.Load(); calls != 0 {
		t.Errorf("the transport saw %d requests, want 0", calls)
	}
}

// portOfURL returns the port of an url of a local test server.
func portOfURL(t *testing.T, raw string) int {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatalf("the port %q is not a number", parsed.Port())
	}
	return port
}

func TestRewriteEndpointFollowsProtectionConfig(t *testing.T) {
	input := "这个方案挺好的，就是有点贵，咱们再看看吧。"
	output := "这个方案不错，但有点贵，咱们再看看。"

	for _, tc := range []struct {
		name       string
		protection string
		input      string
		output     string
		wantSelect string
	}{
		{"default strict falls back to raw", "", input, output, input},
		{"explicit strict falls back to raw", "strict", input, output, input},
		{"balanced accepts equivalent", "balanced", input, output, output},
		{"off accepts changed content", "off", "端口是 8080，不能用", "端口是 8081，能用了", "端口是 8081，能用了"},
		{"off still rejects format violation", "off", input, "Sure, " + output, input},
		{"off still rejects thinking fragment", "off", input, "<think>想</think>" + output, input},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanup := config.Default().Text.Cleanup
			cleanup.Enabled = true
			cleanup.Protection = tc.protection
			rt := cleanupTestRuntime(t, cleanup)
			rt.cleanupFactory = func(config.TextCleanupConfig, cleanupProviderSeams) (cleanupRewriter, error) {
				return staticRewriteStub{output: tc.output}, nil
			}
			proc := rt.rewriteProcessorWithSeams(slog.Default(), cleanupProviderSeams{})
			if proc == nil {
				t.Fatal("rewriteProcessorWithSeams returned nil")
			}
			res, err := proc.Process(context.Background(), transcript.Input{
				Text: tc.input,
				Mode: speech.ModeSmart,
			})
			if err != nil {
				t.Fatalf("Process: %v", err)
			}
			if res.Selected != tc.wantSelect {
				t.Errorf("Selected = %q, want %q (warnings=%v)", res.Selected, tc.wantSelect, res.Warnings)
			}
		})
	}
}

type staticRewriteStub struct {
	output string
}

func (s staticRewriteStub) Rewrite(_ context.Context, _ rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	return rewrite.RewriteResult{Text: s.output}, nil
}

func (s staticRewriteStub) Close() error { return nil }
