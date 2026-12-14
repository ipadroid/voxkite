package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type serveRewriteResult struct {
	Raw        string   `json:"raw_text"`
	Normalized string   `json:"normalized_text"`
	Rewritten  string   `json:"rewritten_text"`
	Selected   string   `json:"selected_text"`
	Warnings   []string `json:"warnings"`
}

func TestServeSharedRewrite(t *testing.T) {
	workerPath := filepath.Join(t.TempDir(), "voxkite-worker")
	build := exec.Command("go", "build", "-o", workerPath, "../voxkite-worker")
	build.Env = append(os.Environ(), "GOPROXY=off", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build worker: %v\n%s", err, output)
	}
	audio, err := os.ReadFile(writeWAV(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"embedded", "worker"} {
		t.Run(mode, func(t *testing.T) {
			for _, provider := range []string{"llamacpp", "openai", "agent", "disabled", "denied", "malformed", "managed", "local-model"} {
				t.Run(provider, func(t *testing.T) {
					testServeRewrite(t, mode, workerPath, provider, audio)
				})
			}
		})
	}
}

func testServeRewrite(t *testing.T, mode, workerPath, provider string, audio []byte) {
	const original = "今天天气很好"
	const privateDetail = "private-endpoint-detail"
	var forward http.Handler
	if provider == "local-model" {
		endpoint := os.Getenv("VOXKITE_S06_02_LOCAL_ENDPOINT")
		if endpoint == "" {
			t.Skip("set VOXKITE_S06_02_LOCAL_ENDPOINT to opt into a running local llama-server")
		}
		target, err := url.Parse(endpoint)
		if err != nil || target.Scheme != "http" || target.Hostname() != "127.0.0.1" || target.User != nil || target.Path != "" || target.RawQuery != "" || target.Fragment != "" {
			t.Fatal("expected a loopback http://127.0.0.1:port endpoint")
		}
		forward = httputil.NewSingleHostReverseProxy(target)
	}

	var calls atomic.Int32
	var fail atomic.Bool
	var hold atomic.Bool
	entered, release := make(chan struct{}, 1), make(chan struct{})
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected provider request: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if hold.Load() {
			select {
			case entered <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		if fail.Load() {
			http.Error(w, privateDetail, http.StatusInternalServerError)
			return
		}
		if forward != nil {
			forward.ServeHTTP(w, r)
			return
		}
		var body struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 2 || body.Messages[1].Role != "user" {
			t.Errorf("invalid provider request: %v", err)
			http.Error(w, "invalid provider request", http.StatusBadRequest)
			return
		}
		_, input, found := strings.Cut(body.Messages[1].Content, "<transcript>\n")
		input, _, ended := strings.Cut(input, "\n</transcript>")
		if !found || !ended || input == "" {
			t.Error("provider request missing transcript")
			http.Error(w, "missing transcript", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if _, err := fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, input+"."); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(fake.Close)

	cleanup := fmt.Sprintf("provider: llamacpp\n    endpoint: %s", fake.URL)
	switch provider {
	case "openai", "agent":
		cleanup = fmt.Sprintf("provider: %s\n    endpoint: %s/v1\n    allow_local_endpoint: true\n    allowed_hosts: [127.0.0.1]\n    allowed_ports: [%d]", provider, fake.URL, portOfURL(t, fake.URL))
	case "denied":
		cleanup = fmt.Sprintf("provider: openai\n    endpoint: %s/v1", fake.URL)
	case "malformed":
		cleanup = fmt.Sprintf("provider: llamacpp\n    endpoint: 'invalid://%s%%'\n    allow_cloud: true", privateDetail)
	case "managed":
		cleanup = "provider: llamacpp"
	}
	dir := t.TempDir()
	configPath := filepath.Join(dir, "config.yaml")
	data := fmt.Sprintf("text:\n  cleanup:\n    enabled: %t\n    timeout: 20s\n    %s\n", provider != "disabled", cleanup)
	if err := os.WriteFile(configPath, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}

	logs := &syncLogBuffer{}
	opts := serveRuntimeOptions{
		Mode: mode, WorkerPath: workerPath, Logger: slog.New(slog.NewTextHandler(logs, nil)),
		Environment: environmentOptions{ConfigPath: configPath, CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: filepath.Join(dir, "cache"), ASRProvider: "mock", VADProvider: "mock"},
	}
	rw := &s06Rewriter{}
	if provider == "managed" {
		opts.cleanupFactory = func(config.TextCleanupConfig, cleanupProviderSeams) (cleanupRewriter, error) { return rw, nil }
	}
	base, token, rt, stop := startServeRewrite(t, dir, opts)
	client := &http.Client{Timeout: 24 * time.Second}
	t.Cleanup(client.CloseIdleConnections)
	send := func(path, contentType string, body io.Reader) (int, serveRewriteResult, string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, base+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", contentType)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		payload, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		if err := res.Body.Close(); err != nil {
			t.Fatal(err)
		}
		var result serveRewriteResult
		if res.StatusCode == http.StatusOK {
			if err := json.Unmarshal(payload, &result); err != nil {
				t.Fatal(err)
			}
		}
		return res.StatusCode, result, string(payload)
	}
	transcribe := func(mode, purpose string) serveRewriteResult {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for key, value := range map[string]string{"model": mockASRModelID, "response_format": "voxkite_verbose", "mode": mode, "purpose": purpose} {
			if err := form.WriteField(key, value); err != nil {
				t.Fatal(err)
			}
		}
		part, err := form.CreateFormFile("file", "fixture.wav")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(audio); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		status, result, bodyText := send("/v1/audio/transcriptions", form.FormDataContentType(), &body)
		if status != http.StatusOK || result.Raw == "" {
			t.Fatalf("%s/%s transcription: %d %s", mode, purpose, status, bodyText)
		}
		return result
	}
	rewrite := func() (int, serveRewriteResult, string) {
		return send("/v1/text/rewrite", "application/json", strings.NewReader(`{"text":"`+original+`","mode":"smart"}`))
	}

	raw := transcribe("raw", "general")
	assessment := transcribe("raw", "assessment")
	for _, result := range []serveRewriteResult{raw, assessment} {
		if result.Selected != result.Raw || result.Normalized != "" || result.Rewritten != "" {
			t.Fatalf("raw policy changed the transcript: %+v", result)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("raw or assessment called the provider")
	}

	switch provider {
	case "disabled", "denied", "malformed":
		smart := transcribe("smart", "general")
		status, _, payload := rewrite()
		if smart.Selected != smart.Raw || smart.Rewritten != "" || status != 503 || !strings.Contains(payload, "UNAVAILABLE") || calls.Load() != 0 {
			t.Fatalf("unavailable cleanup: smart=%+v HTTP=%d %s calls=%d", smart, status, payload, calls.Load())
		}
	case "managed":
		smart := transcribe("smart", "general")
		status, result, payload := rewrite()
		if mode == "worker" && runtime.GOOS == "darwin" {
			if smart.Rewritten != "" || status != 503 || !strings.Contains(payload, "UNAVAILABLE") {
				t.Fatalf("missing managed model: smart=%+v HTTP=%d %s", smart, status, payload)
			}
			break
		}
		if status != 200 || result.Raw != original || result.Rewritten == "" || (mode == "worker" && smart.Rewritten != "") || (mode == "embedded" && smart.Rewritten == "") {
			t.Fatalf("managed compatibility: smart=%+v HTTP=%d %s", smart, status, payload)
		}
	default:
		smart := transcribe("smart", "general")
		if smart.Rewritten == "" || smart.Selected != smart.Rewritten || calls.Load() != 1 {
			t.Fatalf("smart transcript=%+v calls=%d", smart, calls.Load())
		}
		status, result, payload := rewrite()
		if status != 200 || result.Raw != original || result.Rewritten == "" || result.Selected != result.Rewritten || calls.Load() != 2 {
			t.Fatalf("standalone rewrite: %d %s calls=%d", status, payload, calls.Load())
		}
		if provider != "local-model" && (smart.Rewritten != smart.Normalized+"." || result.Rewritten != original+".") {
			t.Fatalf("provider output missing: smart=%+v standalone=%+v", smart, result)
		}
		// A direct HTTP processor would bypass the runtime's heavy lane and
		// in Worker mode would also bypass the negotiated stdio capability.
		if any(rt.processor) != any(rt.Runtime) {
			t.Fatal("standalone rewrite bypasses the runtime")
		}
		if mode == "worker" && rt.rewriter != nil {
			t.Fatal("the parent constructed a provider owned by the Worker")
		}
		fail.Store(true)
		smart = transcribe("smart", "general")
		status, result, payload = rewrite()
		if smart.Selected != smart.Raw || smart.Rewritten != "" || len(smart.Warnings) == 0 ||
			status != 200 || result.Selected != original || result.Rewritten != "" || len(result.Warnings) == 0 || calls.Load() != 4 || strings.Contains(payload, privateDetail) {
			t.Fatalf("provider failure: smart=%+v HTTP=%d %s calls=%d", smart, status, payload, calls.Load())
		}
	}

	if provider == "llamacpp" {
		fail.Store(false)
		hold.Store(true)
		checkSharedRewriteLane(t, rt, audio, entered, release, &calls)
	}

	stop()
	if rt.ready() {
		t.Fatal("runtime is ready after shutdown")
	}
	if _, err := os.Stat(rt.configTemp); !os.IsNotExist(err) {
		t.Fatalf("temporary configuration after shutdown: %v", err)
	}
	if provider == "managed" {
		wantCloses := 1
		if mode == "worker" && runtime.GOOS == "darwin" {
			wantCloses = 0
		}
		if rw.closes != wantCloses {
			t.Fatalf("managed provider closed %d times, want %d", rw.closes, wantCloses)
		}
	}
	logText := logs.String()
	if strings.Contains(logText, privateDetail) {
		t.Fatalf("provider detail leaked to logs: %s", logText)
	}
	if mode == "embedded" && (provider == "denied" || provider == "malformed") && !strings.Contains(logText, "the text cleanup is not available") {
		t.Fatalf("missing cleanup diagnostic: %s", logText)
	}
}

func checkSharedRewriteLane(t *testing.T, rt *serveRuntime, audio []byte, entered <-chan struct{}, release chan<- struct{}, calls *atomic.Int32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		result, err := rt.Transcribe(ctx, speech.TranscribeRequest{Model: mockASRModelID, Mode: speech.ModeSmart, Audio: bytes.NewReader(audio)})
		if err == nil && result.RewrittenText == "" {
			err = errors.New("missing rewrite after releasing the Smart provider")
		}
		done <- err
	}()
	defer func() {
		close(release)
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Error(ctx.Err())
		}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("Smart transcription did not reach the provider")
	}
	before := calls.Load()
	queued, cancelQueued := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancelQueued()
	_, err := rt.processor.Process(queued, transcript.Input{Text: "queued", Mode: speech.ModeSmart})
	if speech.CodeOf(err) != speech.CodeDeadlineExceeded || calls.Load() != before {
		t.Fatalf("standalone rewrite overlapped Smart transcription: calls=%d before=%d error=%v", calls.Load(), before, err)
	}
}

func startServeRewrite(t *testing.T, dir string, opts serveRuntimeOptions) (base, token string, rt *serveRuntime, stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	tokenFile := filepath.Join(dir, "credentials.json")
	go func() {
		done <- serve(ctx, serveOptions{host: "127.0.0.1", tokenFile: tokenFile, runtime: opts,
			constructed: func(r *serveRuntime) { rt = r }, listening: func(addr string) { ready <- addr }})
	}()
	stopped := false
	stop = func() {
		t.Helper()
		cancel()
		if stopped {
			return
		}
		stopped = true
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve shutdown: %v", err)
			}
		case <-time.After(8 * time.Second):
			t.Error("serve shutdown timed out")
		}
	}
	t.Cleanup(stop)
	select {
	case address := <-ready:
		base = "http://" + address
	case err := <-done:
		stopped = true
		t.Fatalf("serve startup: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("serve startup timed out")
	}
	data, err := os.ReadFile(tokenFile)
	if err != nil {
		t.Fatal(err)
	}
	tokens, err := parseServeCredentials(data)
	if err != nil {
		t.Fatal(err)
	}
	return base, tokens["inference"], rt, stop
}
