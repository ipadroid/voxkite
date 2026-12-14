package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
)

func TestModelsPull(t *testing.T) {
	data := []byte("synthetic model")
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	var requests atomic.Int32
	started := make(chan struct{}, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path == "/cancel" {
			started <- struct{}{}
			<-r.Context().Done()
			return
		}
		_, _ = w.Write(data)
	}))
	defer server.Close()
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	catalog := filepath.Join(dir, "catalog.json")
	entry := func(version string, verification model.Verification, path, hash string) model.Entry {
		return model.Entry{ID: "sample", Version: version, Task: "vad", Provider: "example", Quantization: "none", LicenseURL: "https://example.org/license", SourceURL: "https://example.org/source", SourceCommit: "v1", NativeCompat: []string{"test"}, Capabilities: []string{"test"}, VerifiedAt: "2024-01-01T00:00:00Z", VerifiedBy: "test", Evidence: "test", Verification: verification, Files: []model.FileEntry{{RelativePath: "model.bin", Size: int64(len(data)), SHA256: digest}}, Archive: &model.Archive{URL: server.URL + path, Size: int64(len(data)), SHA256: hash}}
	}
	write := func(entries ...model.Entry) {
		t.Helper()
		b, err := json.Marshal(model.Catalog{SchemaVersion: 1, Entries: entries})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(catalog, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := func(extra ...string) []string { return append(extra, "--catalog", catalog, "--model-cache", cache) }
	invoke := func(ctx context.Context, client *http.Client, a ...string) (int, string, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		code := runModelsWith(ctx, client, a, &out, &stderr)
		return code, out.String(), stderr.String()
	}
	unverified := entry("v1", model.VerificationUnverified, "/model", digest)
	write(unverified, entry("v2", model.VerificationVerified, "/model", digest))
	for _, a := range [][]string{{"models", "pull"}, {"models", "pull", "sample", "--unknown"}, {"models", "pull", "sample", "--format", "bad"}, {"models", "pull", "sample"}} {
		var out, stderr bytes.Buffer
		code := run(args(a...), &out, &stderr)
		if code == 0 || out.Len() != 0 {
			t.Fatalf("%v: %d %q %q", a, code, out.String(), stderr.String())
		}
	}
	var blockedOut, blockedErr bytes.Buffer
	blockedArgs := args("models", "pull", "sample", "--version", "v1")
	if code := run(blockedArgs, &blockedOut, &blockedErr); code != exitFailure || blockedOut.Len() != 0 || !strings.Contains(blockedErr.String(), "FORBIDDEN") {
		t.Fatalf("unverified pull: %d %q %q", code, blockedOut.String(), blockedErr.String())
	}
	if requests.Load() != 0 {
		t.Fatal("rejected command made request")
	}
	configPath := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(configPath, []byte("models:\n  allow_unverified: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := invoke(context.Background(), server.Client(), args("pull", "sample", "--version", "v1", "--config", configPath)...)
	if code != 0 || !strings.Contains(out, "installed=yes") || requests.Load() != 1 {
		t.Fatalf("configured policy: %d %q %q requests=%d", code, out, stderr, requests.Load())
	}
	if err := os.RemoveAll(cache); err != nil {
		t.Fatal(err)
	}
	requests.Store(0)
	write(entry("v1", model.VerificationVerified, "/model", digest))
	code, out, stderr = invoke(context.Background(), server.Client(), args("pull", "sample", "--format", "json")...)
	var result struct {
		ID        string `json:"id"`
		Version   string `json:"version"`
		Installed bool   `json:"installed"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &result) != nil || result.ID != "sample" || result.Version != "v1" || !result.Installed {
		t.Fatalf("pull %d %q %q", code, out, stderr)
	}
	store, err := model.NewStore(model.StoreOptions{Root: cache})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Verify(context.Background(), entry("v1", model.VerificationVerified, "/model", digest)); err != nil {
		t.Fatal(err)
	}
	code, out, stderr = invoke(context.Background(), server.Client(), args("pull", "sample")...)
	if code != 0 || !strings.Contains(out, "installed=yes") || requests.Load() != 1 {
		t.Fatalf("repeat %d %q %q requests=%d", code, out, stderr, requests.Load())
	}
	var errorOut bytes.Buffer
	if code = runModelsWith(context.Background(), server.Client(), args("pull", "sample"), brokenModelOutput{}, &errorOut); code == 0 {
		t.Fatal("output error ignored")
	}
	bad := entry("bad", model.VerificationVerified, "/model", fmt.Sprintf("%x", sha256.Sum256([]byte("wrong"))))
	write(bad)
	code, out, stderr = invoke(context.Background(), server.Client(), args("pull", "sample")...)
	if code == 0 || out != "" || store.Exists(bad) {
		t.Fatalf("bad checksum %d %q %q", code, out, stderr)
	}
	cancelEntry := entry("cancel", model.VerificationVerified, "/cancel", digest)
	write(cancelEntry)
	deadline, stop := context.WithTimeout(context.Background(), 5*time.Second)
	defer stop()
	ctx, cancel := context.WithCancel(deadline)
	defer cancel()
	done := make(chan int, 1)
	go func() { code, _, _ := invoke(ctx, server.Client(), args("pull", "sample")...); done <- code }()
	select {
	case <-started:
	case <-deadline.Done():
		t.Fatal("download did not reach the server")
	}
	cancel()
	select {
	case code := <-done:
		if code == 0 || store.Exists(cancelEntry) {
			t.Fatal("cancel did not fail cleanly")
		}
	case <-deadline.Done():
		t.Fatal("download did not stop after cancellation")
	}
	matches, err := filepath.Glob(filepath.Join(cache, "sample", ".download-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("staging remains: %v %v", matches, err)
	}
}
