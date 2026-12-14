//go:build native

package llamacpp

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestNativeManagedDualModelSmoke is opt-in and never downloads its inputs.
// Successful Rewrite also verifies the provider's stop and reasoning checks.
func TestNativeManagedDualModelSmoke(t *testing.T) {
	keys := []string{"VOXKITE_E04B_RUNTIME", "VOXKITE_E04B_QWEN35", "VOXKITE_E04B_QWEN3"}
	values := make([]string, len(keys))
	configured := false
	for i, key := range keys {
		values[i] = os.Getenv(key)
		configured = configured || values[i] != ""
	}
	if !configured {
		t.Skip("set VOXKITE_E04B_RUNTIME, VOXKITE_E04B_QWEN35 and VOXKITE_E04B_QWEN3 to run the native smoke")
	}
	for i, key := range keys {
		if values[i] == "" {
			t.Fatalf("%s must be set when the smoke test is configured", key)
		}
		path := values[i]
		if i == 0 {
			path = filepath.Join(path, "llama-server")
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("%s input: %v", key, err)
		}
		if !info.Mode().IsRegular() {
			t.Fatalf("%s input is not a regular file", key)
		}
	}
	for _, tc := range []struct{ name, model, path string }{
		{"qwen3_before", "qwen3-0.6b-q4-k-m", values[2]},
		{"qwen35", "qwen3.5-0.8b-q4-k-m", values[1]},
		{"qwen3_after", "qwen3-0.6b-q4-k-m", values[2]},
	} {
		if !t.Run(tc.name, func(t *testing.T) {
			r, err := New(Options{Mode: ModeManaged, Model: tc.model, ModelPath: tc.path,
				RuntimeDir: values[0], Timeout: 120 * time.Second, Threads: 4, CtxSize: 2048})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			t.Cleanup(func() {
				if err := r.Close(); err != nil {
					t.Errorf("Close: %v", err)
				}
			})
			res, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{Text: "今天 天气 很 好", Mode: speech.ModeSmart})
			if err != nil {
				t.Fatalf("Rewrite: %v", err)
			}
			text := strings.ToLower(strings.TrimSpace(res.Text))
			if text == "" || strings.Contains(text, "<think>") || strings.Contains(text, "</think>") {
				t.Fatal("rewrite is empty or contains a thinking tag")
			}
		}) {
			t.FailNow()
		}
	}
}
