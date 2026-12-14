//go:build native

package rewriter

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
)

// TestNativeCleanupPathsResolveTheRealRuntime checks that the paths of the
// managed mode are resolved on this machine.
//
// The test skips when the runtime or the model is not installed: it never
// fails and it never downloads anything.
func TestNativeCleanupPathsResolveTheRealRuntime(t *testing.T) {
	cache, err := os.UserCacheDir()
	if err != nil {
		t.Skipf("the cache directory is not available: %v", err)
	}
	modelPath := filepath.Join(cache, "voxkite", "models", "llm", "Qwen3-0.6B-Q4_K_M.gguf")
	if _, err := os.Stat(modelPath); err != nil {
		t.Skipf("the test model is not installed: %v", err)
	}
	catalog, err := model.Load(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	cleanup := config.TextCleanupConfig{Provider: "llamacpp", Model: "qwen3-0.6b-q4-k-m"}
	paths, err := cleanupPaths(cleanup, catalog, filepath.Join(cache, "voxkite", "models"))
	if err != nil {
		t.Fatalf("the paths of the managed mode cannot be resolved: %v", err)
	}
	t.Logf("runtime: %s", paths.RuntimeDir)
	t.Logf("model: %s", paths.ModelPath)
	if _, err := os.Stat(filepath.Join(paths.RuntimeDir, "llama-server")); err != nil {
		t.Fatalf("the runtime directory holds no server: %v", err)
	}
	if _, err := os.Stat(paths.ModelPath); err != nil {
		t.Fatalf("the model file is missing: %v", err)
	}
}
