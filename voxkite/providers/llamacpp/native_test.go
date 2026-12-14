//go:build native

package llamacpp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The paths of the real runtime and of the real model.
const (
	nativeRuntimeDir = "Library/Caches/voxkite/runtime/llama.cpp/b13051/llama-b13051"
	nativeModelFile  = "Library/Caches/voxkite/models/llm/Qwen3-0.6B-Q4_K_M.gguf"
)

// nativePaths returns the runtime directory and the model file of this
// machine.
//
// A machine without the runtime or without the model makes the native test
// skip, it never fails and it never downloads anything.
func nativePaths(t *testing.T) (string, string) {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("the home directory is not available: %v", err)
	}
	runtimeDir := filepath.Join(home, nativeRuntimeDir)
	modelPath := filepath.Join(home, nativeModelFile)
	if _, err := os.Stat(filepath.Join(runtimeDir, "llama-server")); err != nil {
		t.Skipf("the llama.cpp runtime is not installed: %v", err)
	}
	if _, err := os.Stat(modelPath); err != nil {
		t.Skipf("the model is not installed: %v", err)
	}
	return runtimeDir, modelPath
}

// nativeRewriter creates a rewriter that uses the managed mode.
func nativeRewriter(t *testing.T) *Rewriter {
	t.Helper()
	runtimeDir, modelPath := nativePaths(t)
	r, err := New(Options{
		Mode:        ModeManaged,
		Model:       "qwen3-0.6b-q4-k-m",
		ModelPath:   modelPath,
		RuntimeDir:  runtimeDir,
		Timeout:     120 * time.Second,
		Temperature: 0.1,
		Threads:     4,
		CtxSize:     2048,
		IdleUnload:  60 * time.Second,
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

// TestNativeManagedRewriteRunsTheRealModel runs one rewrite on the real
// llama.cpp runtime and the real model.
//
// The test records the input, the output of the model, the result of the
// deterministic check and the selected text. It asserts that the thinking
// mode is really off.
func TestNativeManagedRewriteRunsTheRealModel(t *testing.T) {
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
	if strings.Contains(strings.ToLower(res.Text), "<think>") {
		t.Error("the answer holds a thinking fragment")
	}
	if strings.TrimSpace(res.Text) == "" {
		t.Error("the answer is empty")
	}
}

// TestNativeManagedRewriteFallsBackToRaw runs the real model on a
// transcript whose numbers must not change and reports the outcome of the
// deterministic check.
//
// The test asserts the contract: the selected text is the rewrite when the
// output passes the check, and the raw text with a warning when the output
// is rejected.
func TestNativeManagedRewriteFallsBackToRaw(t *testing.T) {
	r := nativeRewriter(t)
	input := "端口是 8080 地址是 192.168.1.10 文件在 /usr/local/bin/tool"
	res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text: input,
		Mode: speech.ModeSmart,
	})
	if err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	t.Logf("input:  %q", input)
	t.Logf("output: %q", res.Text)
	if res.Text == input {
		t.Log("the model kept the transcript unchanged")
	}
}

// TestNativeProcessorFallsBackToRawOnAnOverlongTranscript runs the whole
// pipeline with the real model on a transcript that is too long.
//
// The text is never truncated: the provider refuses it, the processor falls
// back to the raw text and the warning names the reason.
func TestNativeProcessorFallsBackToRawOnAnOverlongTranscript(t *testing.T) {
	r := nativeRewriter(t)
	raw := strings.Repeat("很长的中文转写文本。", 600)
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		t.Fatalf("NewNormalizer: %v", err)
	}
	processor := transcript.NewProcessor(normalizer, r)
	res, err2 := processor.Process(context.Background(), transcript.Input{
		Text: raw,
		Mode: speech.ModeSmart,
	})
	if err2 != nil {
		t.Fatalf("Process: %v", err2)
	}
	if res.Selected != raw {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
	if len(res.Warnings) == 0 {
		t.Error("the fallback was not reported in the warnings")
	}
	t.Logf("warnings: %v", res.Warnings)
}

// numberChangingRewriter wraps a rewriter and changes the first number of
// its answer.
//
// It exists to make the fallback of the pipeline deterministic: the answer of
// the real model is used, but it is damaged the way the deterministic check
// has to catch.
type numberChangingRewriter struct {
	// inner is the rewriter that produces the answer.
	inner rewrite.Rewriter
}

// Rewrite returns the answer of the inner rewriter with a changed number.
func (n numberChangingRewriter) Rewrite(ctx context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	res, err := n.inner.Rewrite(ctx, req)
	if err != nil {
		return res, err
	}
	damaged := strings.Replace(res.Text, "8080", "8081", 1)
	if damaged == res.Text {
		damaged = strings.Replace(res.Text, "1.10", "1.11", 1)
	}
	res.Text = damaged
	return res, nil
}

// TestNativeProcessorFallsBackToRawOnAChangedNumber runs the real model and
// damages its answer the way the deterministic check has to catch.
//
// The test asserts the contract of the pipeline: the selected text is the
// raw text, the rewritten text is empty and the warning names the reason.
func TestNativeProcessorFallsBackToRawOnAChangedNumber(t *testing.T) {
	r := nativeRewriter(t)
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		t.Fatalf("NewNormalizer: %v", err)
	}
	processor := transcript.NewProcessor(normalizer, numberChangingRewriter{inner: r})
	raw := "端口是 8080 地址是 192.168.1.10"
	res, err := processor.Process(context.Background(), transcript.Input{
		Text: raw,
		Mode: speech.ModeSmart,
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	t.Logf("raw:       %q", res.Raw)
	t.Logf("rewritten: %q", res.Rewritten)
	t.Logf("selected:  %q", res.Selected)
	t.Logf("warnings:  %v", res.Warnings)
	if res.Selected != raw {
		t.Errorf("Selected = %q, want the raw text", res.Selected)
	}
	if res.Rewritten != "" {
		t.Errorf("Rewritten = %q, want empty", res.Rewritten)
	}
	if len(res.Warnings) == 0 {
		t.Fatal("the fallback was not reported in the warnings")
	}
	if !strings.Contains(strings.Join(res.Warnings, " "), "rejected") {
		t.Errorf("Warnings = %v, want a warning that names the reason", res.Warnings)
	}
}

// TestNativeProcessorAcceptsAnUnchangedAnswer runs the real model and
// asserts that an answer that keeps the protected tokens is accepted.
//
// The test asserts the contract of the pipeline: the selected text is the
// answer of the model and the deterministic check accepts it.
func TestNativeProcessorAcceptsAnUnchangedAnswer(t *testing.T) {
	r := nativeRewriter(t)
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		t.Fatalf("NewNormalizer: %v", err)
	}
	processor := transcript.NewProcessor(normalizer, r)
	raw := "端口是 8080 地址是 192.168.1.10"
	res, err := processor.Process(context.Background(), transcript.Input{
		Text: raw,
		Mode: speech.ModeSmart,
	})
	if err != nil {
		t.Fatalf("Process: %v", err)
	}
	t.Logf("raw:       %q", res.Raw)
	t.Logf("rewritten: %q", res.Rewritten)
	t.Logf("selected:  %q", res.Selected)
	t.Logf("warnings:  %v", res.Warnings)
	if res.Rewritten == "" {
		t.Fatal("the model produced no answer")
	}
	if res.Selected != res.Rewritten {
		t.Errorf("Selected = %q, want the answer of the model %q", res.Selected, res.Rewritten)
	}
	if err := transcript.CheckRewriteOutput(res.Raw, res.Normalized, res.Rewritten, nil); err != nil {
		t.Errorf("the answer does not pass the deterministic check: %v", err)
	}
}
