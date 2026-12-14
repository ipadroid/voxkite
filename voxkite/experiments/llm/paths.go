package llm

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// VoxkiteCacheDir returns the cache root of Voxkite on the machine.
func VoxkiteCacheDir() (string, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("locate the user cache directory: %w", err)
	}
	return filepath.Join(root, "voxkite"), nil
}

// DefaultModelsDir returns the directory that holds the candidate models.
func DefaultModelsDir() (string, error) {
	root, err := VoxkiteCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, "models", "llm"), nil
}

// DiscoverRuntimeDir returns the newest installed llama.cpp runtime.
//
// The layout is the one of Voxkite-design/docs/LLM-RUNTIME.md:
// <cache>/voxkite/runtime/llama.cpp/<build>/llama-<build>/llama-server.
func DiscoverRuntimeDir() (string, error) {
	root, err := VoxkiteCacheDir()
	if err != nil {
		return "", err
	}
	base := filepath.Join(root, "runtime", "llama.cpp")
	entries, err := os.ReadDir(base)
	if err != nil {
		return "", fmt.Errorf("read the runtime directory %q: %w", base, err)
	}
	var candidates []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		matches, err := filepath.Glob(filepath.Join(base, entry.Name(), "llama-*", "llama-server"))
		if err != nil {
			continue
		}
		for _, match := range matches {
			candidates = append(candidates, filepath.Dir(match))
		}
	}
	if len(candidates) == 0 {
		return "", fmt.Errorf("no llama.cpp runtime below %q", base)
	}
	sort.Strings(candidates)
	return candidates[len(candidates)-1], nil
}
