package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
)

func TestModelsImport(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	catalog := filepath.Join(dir, "catalog.json")
	source := filepath.Join(dir, "source")
	data := []byte("local synthetic model")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "model.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "model.tar.gz")
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "model.bin", Mode: 0600, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	entry := model.Entry{ID: "sample", Version: "v1", Task: "vad", Provider: "example", SourceURL: "https://example.org/source", Evidence: "local provenance and operator", Verification: model.VerificationUnverified, Files: []model.FileEntry{{RelativePath: "model.bin", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}}
	write := func(entries ...model.Entry) {
		t.Helper()
		b, err := json.Marshal(model.Catalog{SchemaVersion: 1, Entries: entries})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(catalog, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(args ...string) (int, string, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		args = append(args, "--catalog", catalog, "--model-cache", cache)
		code := run(args, &out, &stderr)
		return code, out.String(), stderr.String()
	}
	v2 := entry
	v2.Version = "v2"
	write(entry, v2)
	for _, args := range [][]string{{"models", "import", source}, {"models", "import", source, "--model", "sample"}, {"models", "import", source, "--model", "missing"}, {"models", "import", source, "--model", "sample", "--version", "missing"}} {
		code, out, err := invoke(args...)
		if code == 0 || out != "" || err == "" {
			t.Fatalf("%v: %d %q %q", args, code, out, err)
		}
	}
	code, out, errText := invoke("models", "import", source, "--model", "sample", "--version", "v1", "--format", "json")
	var result struct {
		ID        string `json:"id"`
		Version   string `json:"version"`
		Installed bool   `json:"installed"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &result) != nil || result.ID != "sample" || result.Version != "v1" || !result.Installed {
		t.Fatalf("import: %d %q %q", code, out, errText)
	}
	code, out, errText = invoke("models", "import", source, "--model", "sample", "--version", "v1")
	if code != 0 || !strings.Contains(out, "installed=yes") {
		t.Fatalf("repeat: %d %q %q", code, out, errText)
	}
	code, out, errText = invoke("models", "verify", "sample", "--version", "v1")
	if code != 0 || !strings.Contains(out, "verified=yes") {
		t.Fatalf("verify: %d %q %q", code, out, errText)
	}
	code, out, errText = invoke("models", "import", archive, "--model", "sample", "--version", "v2")
	if code != 0 {
		t.Fatalf("archive: %d %q %q", code, out, errText)
	}
	bad := entry
	bad.Version = "bad"
	bad.Files = append([]model.FileEntry(nil), entry.Files...)
	bad.Files[0].SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("wrong")))
	write(bad)
	code, out, errText = invoke("models", "import", source, "--model", "sample")
	if code == 0 || out != "" || errText == "" {
		t.Fatalf("digest: %d %q %q", code, out, errText)
	}
	if _, err := os.Stat(filepath.Join(cache, "sample", "bad", ".installed")); !os.IsNotExist(err) {
		t.Fatalf("bad install: %v", err)
	}
	write(entry)
	if err := os.WriteFile(filepath.Join(cache, "sample", "v1", "model.bin"), []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, errText = invoke("models", "import", source, "--model", "sample")
	if code == 0 || out != "" {
		t.Fatalf("overwrite: %d %q %q", code, out, errText)
	}
	got, err := os.ReadFile(filepath.Join(cache, "sample", "v1", "model.bin"))
	if err != nil || string(got) != "corrupt" {
		t.Fatalf("overwrote damaged model: %q %v", got, err)
	}
	for _, mutate := range []func(*model.Entry){func(e *model.Entry) { e.Evidence = "" }, func(e *model.Entry) { e.Files = nil }} {
		invalid := entry
		invalid.Version = "invalid"
		mutate(&invalid)
		write(invalid)
		code, out, errText = invoke("models", "import", source, "--model", "sample")
		if code == 0 || out != "" || errText == "" {
			t.Fatalf("missing metadata: %d %q %q", code, out, errText)
		}
	}
	write(v2)
	var stderr bytes.Buffer
	args := []string{"import", source, "--model", "sample", "--version", "v2", "--catalog", catalog, "--model-cache", cache}
	if code := runModelsWith(context.Background(), nil, args, brokenModelOutput{}, &stderr); code == 0 || stderr.Len() == 0 {
		t.Fatalf("output error: %d %q", code, stderr.String())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var canceledOut, canceledErr bytes.Buffer
	if code := runModelsWith(ctx, nil, args, &canceledOut, &canceledErr); code == 0 || canceledOut.Len() != 0 {
		t.Fatalf("cancellation: %d %q %q", code, canceledOut.String(), canceledErr.String())
	}
	urlEntry := entry
	urlEntry.Version = "url"
	write(urlEntry)
	code, out, errText = invoke("models", "import", "https://example.org/model.tar.gz", "--model", "sample", "--version", "url")
	if code == 0 || out != "" || errText == "" {
		t.Fatalf("URL: %d %q %q", code, out, errText)
	}
}
