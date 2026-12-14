package model

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// The identifiers of the LLM entries of the shipped catalog.
const (
	llmQwen3Q4KMID  = "qwen3-0.6b-q4-k-m"
	llmQwen25Q4KMID = "qwen2.5-0.5b-instruct-q4-k-m"
	llmQwen3Q80ID   = "qwen3-0.6b-q8_0"
)

// llmFrozenEntry is the frozen fact of one LLM entry.
//
// The values are the size, the digest and the upstream commit that the
// evidence of G20-0 and G20-3 recorded. The test compares the shipped
// catalog against them, so a catalog that drifts from the verified models
// fails the build.
type llmFrozenEntry struct {
	id           string
	version      string
	quantization string
	relativePath string
	size         int64
	sha256       string
	archiveURL   string
	sourceURL    string
	sourceCommit string
	licenseURL   string
	evidencePath string
}

// llmFrozenEntries are the three LLM entries of the shipped catalog.
var llmFrozenEntries = []llmFrozenEntry{
	{
		id:           llmQwen3Q4KMID,
		version:      "50968a4468ef4233ed78cd7c3de230dd1d61a56b",
		quantization: "Q4_K_M",
		relativePath: "Qwen3-0.6B-Q4_K_M.gguf",
		size:         396705472,
		sha256:       "ac2d97712095a558e31573f62f466a3f9d93990898b0ec79d7c974c1780d524a",
		archiveURL:   "https://huggingface.co/unsloth/Qwen3-0.6B-GGUF/resolve/50968a4468ef4233ed78cd7c3de230dd1d61a56b/Qwen3-0.6B-Q4_K_M.gguf",
		sourceURL:    "https://huggingface.co/unsloth/Qwen3-0.6B-GGUF",
		sourceCommit: "50968a4468ef4233ed78cd7c3de230dd1d61a56b",
		licenseURL:   "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/blob/23749fefcc72300e3a2ad315e1317431b06b590a/LICENSE",
		evidencePath: "evidence/G20-0.md",
	},
	{
		id:           llmQwen25Q4KMID,
		version:      "9217f5db79a29953eb74d5343926648285ec7e67",
		quantization: "Q4_K_M",
		relativePath: "qwen2.5-0.5b-instruct-q4_k_m.gguf",
		size:         491400032,
		sha256:       "74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db",
		archiveURL:   "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/qwen2.5-0.5b-instruct-q4_k_m.gguf",
		sourceURL:    "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF",
		sourceCommit: "9217f5db79a29953eb74d5343926648285ec7e67",
		licenseURL:   "https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/blob/9217f5db79a29953eb74d5343926648285ec7e67/LICENSE",
		evidencePath: "evidence/G20-0.md",
	},
	{
		id:           llmQwen3Q80ID,
		version:      "23749fefcc72300e3a2ad315e1317431b06b590a",
		quantization: "Q8_0",
		relativePath: "Qwen3-0.6B-Q8_0.gguf",
		size:         639446688,
		sha256:       "9465e63a22add5354d9bb4b99e90117043c7124007664907259bd16d043bb031",
		archiveURL:   "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/resolve/23749fefcc72300e3a2ad315e1317431b06b590a/Qwen3-0.6B-Q8_0.gguf",
		sourceURL:    "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF",
		sourceCommit: "23749fefcc72300e3a2ad315e1317431b06b590a",
		licenseURL:   "https://huggingface.co/Qwen/Qwen3-0.6B-GGUF/blob/23749fefcc72300e3a2ad315e1317431b06b590a/LICENSE",
		evidencePath: "evidence/G20-0.md",
	},
}

// TestShippedCatalogHoldsTheFrozenLLMEntries checks that the shipped catalog
// holds the three LLM entries and that every field of them is the frozen
// fact: the size, the digest, the upstream commit and the archive address.
//
// The test is deterministic: it reads the catalog of the repository and does
// not need the network, a model or a runtime.
func TestShippedCatalogHoldsTheFrozenLLMEntries(t *testing.T) {
	catalog := loadShippedCatalog(t)
	for _, want := range llmFrozenEntries {
		entry, ok := catalog.Find(want.id, want.version)
		if !ok {
			t.Errorf("the catalog holds no model %q version %q", want.id, want.version)
			continue
		}
		if entry.Task != "llm" {
			t.Errorf("the task of %q is %q, want %q", want.id, entry.Task, "llm")
		}
		if entry.Format != "gguf" {
			t.Errorf("the format of %q is %q, want %q", want.id, entry.Format, "gguf")
		}
		if entry.Provider != "llama.cpp" {
			t.Errorf("the provider of %q is %q, want %q", want.id, entry.Provider, "llama.cpp")
		}
		if entry.Quantization != want.quantization {
			t.Errorf("the quantization of %q is %q, want %q", want.id, entry.Quantization, want.quantization)
		}
		if entry.SourceURL != want.sourceURL {
			t.Errorf("the source_url of %q is %q, want %q", want.id, entry.SourceURL, want.sourceURL)
		}
		if entry.SourceCommit != want.sourceCommit {
			t.Errorf("the source_commit of %q is %q, want %q", want.id, entry.SourceCommit, want.sourceCommit)
		}
		if entry.License != "Apache-2.0" {
			t.Errorf("the license of %q is %q, want %q", want.id, entry.License, "Apache-2.0")
		}
		if entry.LicenseURL != want.licenseURL {
			t.Errorf("the license_url of %q is %q, want %q", want.id, entry.LicenseURL, want.licenseURL)
		}
		if entry.Evidence != want.evidencePath {
			t.Errorf("the evidence of %q is %q, want %q", want.id, entry.Evidence, want.evidencePath)
		}
		if entry.Verification != VerificationVerified {
			t.Errorf("the verification of %q is %q, want %q", want.id, entry.Verification, VerificationVerified)
		}
		if entry.Redistribution != PermissionRestricted {
			t.Errorf("the redistribution of %q is %q, want %q", want.id, entry.Redistribution, PermissionRestricted)
		}
		if entry.CommercialUse != PermissionAllowed {
			t.Errorf("the commercial_use of %q is %q, want %q", want.id, entry.CommercialUse, PermissionAllowed)
		}
		if len(entry.Files) != 1 {
			t.Errorf("the manifest of %q holds %d files, want 1", want.id, len(entry.Files))
			continue
		}
		file := entry.Files[0]
		if file.RelativePath != want.relativePath {
			t.Errorf("the relative_path of %q is %q, want %q", want.id, file.RelativePath, want.relativePath)
		}
		if file.Size != want.size {
			t.Errorf("the size of %q is %d, want %d", want.id, file.Size, want.size)
		}
		if file.SHA256 != want.sha256 {
			t.Errorf("the sha256 of %q is %q, want %q", want.id, file.SHA256, want.sha256)
		}
		if entry.Archive == nil {
			t.Errorf("the entry %q has no archive", want.id)
			continue
		}
		if entry.Archive.URL != want.archiveURL {
			t.Errorf("the archive url of %q is %q, want %q", want.id, entry.Archive.URL, want.archiveURL)
		}
		if entry.Archive.Size != want.size {
			t.Errorf("the archive size of %q is %d, want %d", want.id, entry.Archive.Size, want.size)
		}
		if entry.Archive.SHA256 != want.sha256 {
			t.Errorf("the archive sha256 of %q is %q, want %q", want.id, entry.Archive.SHA256, want.sha256)
		}
		if err := entry.CheckDownload(Policy{}); err != nil {
			t.Errorf("the entry %q may not be downloaded: %v", want.id, err)
		}
		if err := entry.CheckDistribute(Policy{}); err != nil {
			t.Errorf("the entry %q may not be distributed: %v", want.id, err)
		}
	}
}

// TestShippedCatalogHoldsNoDuplicateLLMEntry checks that the LLM entries
// have a unique identifier and a unique version.
func TestShippedCatalogHoldsNoDuplicateLLMEntry(t *testing.T) {
	catalog := loadShippedCatalog(t)
	seen := make(map[string]bool, len(catalog.Entries))
	for _, e := range catalog.Entries {
		key := e.ID + "@" + e.Version
		if seen[key] {
			t.Errorf("the catalog holds the model %q version %q twice", e.ID, e.Version)
		}
		seen[key] = true
	}
	for _, want := range llmFrozenEntries {
		if !seen[want.id+"@"+want.version] {
			t.Errorf("the catalog holds no model %q version %q", want.id, want.version)
		}
	}
}

// TestLLMEntriesMatchTheLocalCache checks the file manifest of the LLM
// entries against the local model cache.
//
// The cache of the G20-0 task holds the models in a flat directory, not in
// the layout of MODEL-MANAGER.md. The test therefore looks for the file in
// both layouts and skips when it finds neither: the layout is the decision
// of the orchestrator, not of this test.
func TestLLMEntriesMatchTheLocalCache(t *testing.T) {
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		t.Skip("VOXKITE_MODEL_CACHE is not set")
	}
	catalog := loadShippedCatalog(t)
	for _, want := range llmFrozenEntries {
		if _, ok := catalog.Find(want.id, want.version); !ok {
			t.Fatalf("the catalog holds no model %q version %q", want.id, want.version)
		}
		path := llmLocalCachePath(root, want.id, want.version, want.relativePath)
		if path == "" {
			t.Skipf("the model cache holds no file %q of %q in any known layout", want.relativePath, want.id)
		}
		stat, err := os.Stat(path)
		if err != nil {
			t.Errorf("the model cache has no file %q: %v", path, err)
			continue
		}
		if stat.Size() != want.size {
			t.Errorf("the file %q has the size %d, want %d", path, stat.Size(), want.size)
		}
		digest, err := llmFileDigest(path)
		if err != nil {
			t.Errorf("the digest of %q: %v", path, err)
			continue
		}
		if digest != want.sha256 {
			t.Errorf("the file %q has the sha256 %s, want %s", path, digest, want.sha256)
		}
	}
}

// llmLocalCachePath returns the path of a cached model file.
//
// The test looks for the layout of MODEL-MANAGER.md first and then for the
// flat layout of the G20-0 cache. It returns an empty string when the file
// is in neither.
func llmLocalCachePath(root, id, version, relativePath string) string {
	candidates := []string{
		filepath.Join(root, id, version, filepath.FromSlash(relativePath)),
		filepath.Join(root, "llm", filepath.FromSlash(relativePath)),
		filepath.Join(root, filepath.FromSlash(relativePath)),
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// llmFileDigest computes the SHA-256 digest of a file.
func llmFileDigest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
