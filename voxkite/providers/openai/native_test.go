//go:build native

package openai

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The paths of the real runtime and of the real model.
const (
	nativeRuntimeDir = "Library/Caches/voxkite/runtime/llama.cpp/b13051/llama-b13051"
	nativeModelFile  = "Library/Caches/voxkite/models/llm/Qwen3-0.6B-Q4_K_M.gguf"
	// nativeModelSHA256 is the checksum of the model of this test.
	nativeModelSHA256 = "ac2d97712095a558e31573f62f466a3f9d93990898b0ec79d7c974c1780d524a"
	// nativeAPIKeyEnv is the environment variable that holds the key of
	// the server.
	nativeAPIKeyEnv = "LLAMA_API_KEY"
)

// nativeServer is the server of the native tests of this package.
//
// The tests share one server: the model is loaded once and the process is
// stopped before the package leaves.
var nativeServer *nativeProcess

// TestMain starts the local llama-server and stops it again.
//
// A machine without the runtime or without the model makes the native
// tests skip: nothing is downloaded and no process is started.
func TestMain(m *testing.M) {
	code := runTests(m)
	os.Exit(code)
}

// runTests runs the tests of the package with a running server.
func runTests(m *testing.M) int {
	server, err := startNativeServer()
	if err != nil {
		if err == errNativeSkipped {
			fmt.Println("SKIP: the llama.cpp runtime or the model is not available")
			return 0
		}
		fmt.Printf("cannot start the llama-server: %v\n", err)
		return 1
	}
	nativeServer = server
	defer server.stop()
	return m.Run()
}

// errNativeSkipped marks a machine without the runtime or the model.
var errNativeSkipped = fmt.Errorf("the native runtime is not available")

// nativeProcess is the local llama-server of the native tests.
type nativeProcess struct {
	cmd     *exec.Cmd
	logFile string
	port    int
}

// nativePaths returns the runtime directory and the model file of this
// machine.
func nativePaths() (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", errNativeSkipped
	}
	runtimeDir := filepath.Join(home, nativeRuntimeDir)
	modelPath := filepath.Join(home, nativeModelFile)
	if _, err := os.Stat(filepath.Join(runtimeDir, "llama-server")); err != nil {
		return "", "", errNativeSkipped
	}
	if _, err := os.Stat(modelPath); err != nil {
		return "", "", errNativeSkipped
	}
	return runtimeDir, modelPath, nil
}

// startNativeServer starts a llama-server on a free loopback port.
func startNativeServer() (*nativeProcess, error) {
	runtimeDir, modelPath, err := nativePaths()
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("cannot reserve a port: %w", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		return nil, fmt.Errorf("cannot release the port: %w", err)
	}
	key := "native-test-key"
	// The key is set in the environment of the test as well, so the
	// provider reads it from the same variable the server got it from.
	if err := os.Setenv(nativeAPIKeyEnv, key); err != nil {
		return nil, fmt.Errorf("cannot set the api key of the server: %w", err)
	}
	cmd := exec.Command(filepath.Join(runtimeDir, "llama-server"),
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--reasoning", "off",
		"-c", "2048",
		"-t", "4",
		"-np", "1",
		"-ngl", "0",
		"-m", modelPath,
	)
	cmd.Dir = runtimeDir
	cmd.Env = append(os.Environ(), nativeAPIKeyEnv+"="+key)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	logFile, err := os.CreateTemp("", "voxkite-llama-server-*.log")
	if err != nil {
		return nil, fmt.Errorf("cannot create the log file: %w", err)
	}
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return nil, fmt.Errorf("cannot start the llama-server: %w", err)
	}
	server := &nativeProcess{cmd: cmd, logFile: logFile.Name(), port: port}
	endpoint := fmt.Sprintf("http://127.0.0.1:%d/v1", port)
	if err := waitForHealth(endpoint, 120*time.Second); err != nil {
		server.stop()
		out, _ := os.ReadFile(logFile.Name())
		return nil, fmt.Errorf("the llama-server did not become ready: %w\n%s", err, out)
	}
	return server, nil
}

// stop terminates the server of the test.
//
// Only the process group of this test is stopped: no process of another
// test is touched.
func (p *nativeProcess) stop() {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGTERM)
	done := make(chan struct{})
	go func() {
		_, _ = p.cmd.Process.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
		<-done
	}
	if p.logFile != "" {
		_ = os.Remove(p.logFile)
	}
}

// waitForHealth waits until the server answers on its health endpoint.
func waitForHealth(endpoint string, timeout time.Duration) error {
	health := strings.TrimSuffix(endpoint, "/v1") + "/health"
	client := &http.Client{Timeout: 2 * time.Second}
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		resp, err := client.Get(health)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
			lastErr = fmt.Errorf("the health endpoint answered with %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		time.Sleep(250 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("the server did not answer in %s", timeout)
	}
	return lastErr
}

// nativeRewriter builds a rewriter that talks to the local server.
//
// The loopback address, the scheme http and the port are permitted on
// purpose: the test runs against a local server and never against a
// cloud service.
func nativeRewriter(t *testing.T) *Rewriter {
	t.Helper()
	if nativeServer == nil {
		t.Skip("the llama-server is not available")
	}
	endpoint := nativeServer.endpoint()
	port := nativeServer.port
	r, err := New(Options{
		Endpoint:             endpoint,
		Model:                "qwen3-0.6b-q4-k-m",
		APIKeyEnv:            nativeAPIKeyEnv,
		AllowNetwork:         true,
		AllowPrivateNetworks: true,
		AllowInsecureHTTP:    true,
		AllowedHosts:         []string{"127.0.0.1"},
		AllowedPorts:         []int{port},
		Timeout:              120 * time.Second,
		Temperature:          0.1,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return r
}

// endpoint returns the endpoint of the server.
func (p *nativeProcess) endpoint() string {
	return fmt.Sprintf("http://127.0.0.1:%d/v1", p.port)
}

// TestNativeOpenAICompatibleEndpointRunsTheRealModel runs one rewrite
// against the local llama-server on its OpenAI compatible endpoint.
//
// The test proves the protocol path of the provider: the request reaches
// the real server, the real model answers and the answer is adopted.
func TestNativeOpenAICompatibleEndpointRunsTheRealModel(t *testing.T) {
	r := nativeRewriter(t)
	input := "今天 天气 很 好 我们 去 公园 吧"
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: input,
		Mode: speech.ModeSmart,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	t.Logf("input:  %q", input)
	t.Logf("output: %q", res.Text)
	if strings.TrimSpace(res.Text) == "" {
		t.Error("the answer is empty")
	}
	if res.Text == input {
		t.Log("the model kept the transcript unchanged")
	}
	if res.Provider != ProviderName {
		t.Errorf("Provider = %q, want %q", res.Provider, ProviderName)
	}
}

// TestNativeOpenAICompatibleEndpointRunsTheCasualStyle asserts that the
// casual style reaches the real server.
func TestNativeOpenAICompatibleEndpointRunsTheCasualStyle(t *testing.T) {
	r := nativeRewriter(t)
	input := "今天 天气 很 好 我们 去 公园 吧"
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:  input,
		Mode:  speech.ModeRewrite,
		Style: rewrite.StyleCasual,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	t.Logf("input:  %q", input)
	t.Logf("output: %q", res.Text)
	if strings.TrimSpace(res.Text) == "" {
		t.Error("the answer is empty")
	}
}

// TestNativeOpenAICompatibleEndpointRefusesAnUnknownStyle asserts that an
// unknown style is refused before any request reaches the server.
func TestNativeOpenAICompatibleEndpointRefusesAnUnknownStyle(t *testing.T) {
	r := nativeRewriter(t)
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:  "今天天气很好。",
		Mode:  speech.ModeRewrite,
		Style: rewrite.Style("verbose"),
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("code = %v, want INVALID_ARGUMENT", code)
	}
	if res.Text != "今天天气很好。" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	t.Logf("err: %v", err)
}

// TestNativeOpenAICompatibleEndpointKeepsTheThinkingModeOff asserts that
// the real model does not think: the provider refuses an answer that
// carries a reasoning content, so a successful rewrite is the proof.
func TestNativeOpenAICompatibleEndpointKeepsTheThinkingModeOff(t *testing.T) {
	r := nativeRewriter(t)
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: "今天天气很好",
		Mode: speech.ModeSmart,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	t.Logf("output: %q", res.Text)
	if strings.Contains(strings.ToLower(res.Text), "<think>") {
		t.Error("the answer holds a thinking fragment")
	}
	if strings.Contains(strings.ToLower(res.Text), "</think>") {
		t.Error("the answer holds the end of a thinking fragment")
	}
}

// TestNativeOpenAICompatibleEndpointTimeout asserts that the timeout of the
// request ends the request.
func TestNativeOpenAICompatibleEndpointTimeout(t *testing.T) {
	r := nativeRewriter(t)
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:    "今天天气很好",
		Mode:    speech.ModeSmart,
		Timeout: time.Millisecond,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	code := speech.CodeOf(err)
	if code != speech.CodeDeadlineExceeded && code != speech.CodeCanceled {
		t.Errorf("code = %v, want DEADLINE_EXCEEDED", code)
	}
	if res.Text != "今天天气很好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	t.Logf("err: %v", err)
}

// TestNativeOpenAICompatibleEndpointCancellation asserts that a cancelled
// request ends with a cancel error.
func TestNativeOpenAICompatibleEndpointCancellation(t *testing.T) {
	r := nativeRewriter(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := r.Rewrite(ctx, rewrite.RewriteRequest{
		Text: "今天天气很好",
		Mode: speech.ModeSmart,
	})
	if err == nil {
		t.Fatal("Rewrite succeeded, want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeCanceled {
		t.Errorf("code = %v, want CANCELED", code)
	}
	if res.Text != "今天天气很好" {
		t.Errorf("Text = %q, want the original text", res.Text)
	}
	t.Logf("err: %v", err)
}

// TestNativeTheModelChecksumIsTheFrozenOne asserts that the model of the
// native test is the model the task names.
func TestNativeTheModelChecksumIsTheFrozenOne(t *testing.T) {
	_, modelPath, err := nativePaths()
	if err != nil {
		t.Skip("the llama.cpp runtime is not available")
	}
	sum, err := fileSHA256(modelPath)
	if err != nil {
		t.Fatalf("cannot read the model: %v", err)
	}
	if sum != nativeModelSHA256 {
		t.Errorf("the checksum of the model = %q, want %q", sum, nativeModelSHA256)
	}
}

// fileSHA256 returns the checksum of a file.
func fileSHA256(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}
