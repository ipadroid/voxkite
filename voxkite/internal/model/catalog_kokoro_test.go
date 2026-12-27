package model

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// kokoroCatalogPath is the repository relative path of the shipped catalog.
const kokoroCatalogPath = "../../models/catalog.json"

// kokoroModelID is the model identifier of the Kokoro TTS entry. It must be
// identical to the identifier the providers/sherpa package measures.
const kokoroModelID = "kokoro-int8-multi-lang-v1_1"

// kokoroVersion is the version of the Kokoro TTS entry.
const kokoroVersion = "v1_1"

// kokoroArchiveSHA256 is the digest the upstream lock records for the
// published archive.
const kokoroArchiveSHA256 = "6ea79a9e7384721688b715d0fd4075a057559ca98e82b17760ead993918c777c"

// kokoroArchiveSize is the size the upstream lock records for the published
// archive.
const kokoroArchiveSize = 147082503

// loadShippedCatalog parses the catalog that ships with the repository.
func loadShippedCatalog(t *testing.T) *Catalog {
	t.Helper()
	catalog, err := Load(kokoroCatalogPath)
	if err != nil {
		t.Fatalf("load the shipped catalog: %v", err)
	}
	return catalog
}

// TestShippedCatalogHasTheKokoroEntry checks that the shipped catalog holds
// the Kokoro TTS entry and that the entry passes the download gate.
//
// The test does not depend on the environment: it only reads the catalog.
func TestShippedCatalogHasTheKokoroEntry(t *testing.T) {
	catalog := loadShippedCatalog(t)
	entry, ok := catalog.Find(kokoroModelID, "")
	if !ok {
		t.Fatalf("the catalog holds no model %q", kokoroModelID)
	}
	if entry.Version != kokoroVersion {
		t.Errorf("the version is %q, want %q", entry.Version, kokoroVersion)
	}
	if entry.Task != "tts" {
		t.Errorf("the task is %q, want %q", entry.Task, "tts")
	}
	if entry.Provider != "sherpa-onnx" {
		t.Errorf("the provider is %q, want %q", entry.Provider, "sherpa-onnx")
	}
	if entry.Format != "onnx" {
		t.Errorf("the format is %q, want %q", entry.Format, "onnx")
	}
	if entry.Quantization != "int8" {
		t.Errorf("the quantization is %q, want %q", entry.Quantization, "int8")
	}
	if entry.Verification != VerificationVerified {
		t.Errorf("the verification is %q, want %q", entry.Verification, VerificationVerified)
	}
	if err := entry.CheckDownload(Policy{}); err != nil {
		t.Errorf("the entry may not be downloaded: %v", err)
	}
	if len(entry.Files) == 0 {
		t.Fatal("the file manifest is empty")
	}
	for _, f := range entry.Files {
		if !catalogValidSHA256(f.SHA256) {
			t.Errorf("the file %q has no valid sha256", f.RelativePath)
		}
		if f.Size <= 0 {
			t.Errorf("the file %q has the size %d", f.RelativePath, f.Size)
		}
	}
	if entry.Archive == nil {
		t.Fatal("the entry has no archive")
	}
	if !catalogValidHTTPSURL(entry.Archive.URL) {
		t.Errorf("the archive url %q is not a valid https url", entry.Archive.URL)
	}
	if !catalogValidSHA256(entry.Archive.SHA256) {
		t.Errorf("the archive has no valid sha256")
	}
	if entry.Archive.SHA256 != kokoroArchiveSHA256 {
		t.Errorf("the archive digest is %q, want %q", entry.Archive.SHA256, kokoroArchiveSHA256)
	}
	if entry.Archive.Size != kokoroArchiveSize {
		t.Errorf("the archive size is %d, want %d", entry.Archive.Size, kokoroArchiveSize)
	}
}

// TestShippedCatalogHoldsExpectedEntries checks that the Kokoro entry and
// the expected model identifiers remain in order.
func TestShippedCatalogHoldsExpectedEntries(t *testing.T) {
	catalog := loadShippedCatalog(t)
	ids := make([]string, 0, len(catalog.Entries))
	for _, e := range catalog.Entries {
		ids = append(ids, e.ID)
	}
	want := []string{"sensevoice-int8", "silero-vad", kokoroModelID, "kokoro-multi-lang-v1_1", llmQwen3Q4KMID, llmQwen25Q4KMID, llmQwen3Q80ID, "qwen3.5-0.8b-q4-k-m", "qwen3-embedding-0.6b-q8_0", "qwen3-embedding-0.6b-q4_k_m", "embeddinggemma-300m-q8_0", "parakeet-tdt-0.6b-v3-int8", "zipformer-streaming-zh-en", "x-asr-zipformer-zh-en-punct-int8", "x-asr-160ms-streaming-zipformer-zh-en-punct-int8", "x-asr-480ms-streaming-zipformer-zh-en-punct-int8", "ct-transformer-zh-en-int8"}
	if len(ids) != len(want) {
		t.Fatalf("the catalog holds %d entries (%v), want %d", len(ids), ids, len(want))
	}
	for i, id := range want {
		if ids[i] != id {
			t.Errorf("the entry %d is %q, want %q", i, ids[i], id)
		}
	}
}

// TestKokoroEntryMatchesTheLocalCache checks the file manifest of the Kokoro
// entry against the local model cache.
//
// The test needs the model cache. It skips when the cache is not available.
func TestKokoroEntryMatchesTheLocalCache(t *testing.T) {
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		t.Skip("VOXKITE_MODEL_CACHE is not set")
	}
	dir := filepath.Join(root, kokoroModelID)
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Skipf("the model cache holds no %q directory", kokoroModelID)
	}
	catalog := loadShippedCatalog(t)
	entry, ok := catalog.Find(kokoroModelID, kokoroVersion)
	if !ok {
		t.Fatalf("the catalog holds no model %q version %q", kokoroModelID, kokoroVersion)
	}
	var actual []FileEntry
	for _, f := range entry.Files {
		path := filepath.Join(dir, filepath.FromSlash(f.RelativePath))
		stat, err := os.Stat(path)
		if err != nil {
			t.Errorf("the model cache has no file %q: %v", f.RelativePath, err)
			continue
		}
		digest, err := kokoroFileDigest(path)
		if err != nil {
			t.Errorf("the digest of %q: %v", f.RelativePath, err)
			continue
		}
		actual = append(actual, FileEntry{RelativePath: f.RelativePath, Size: stat.Size(), SHA256: digest})
	}
	if sum := manifestSHA256(actual); sum != manifestSHA256(entry.Files) && sum != entry.PreviousManifestSHA256 {
		t.Fatalf("cache differs from both pinned manifests: %s", sum)
	}
}

// kokoroFileDigest computes the SHA-256 digest of a file.
func kokoroFileDigest(path string) (string, error) {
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
