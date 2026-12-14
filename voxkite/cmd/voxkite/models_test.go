package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
)

type brokenModelOutput struct{}

func (brokenModelOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestModelsCLI(t *testing.T) {
	dir := t.TempDir()
	data := []byte{0, 1, 2, 3}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	entry := func(id, version string) model.Entry {
		return model.Entry{ID: id, Version: version, Task: "asr", Provider: "example", Verification: model.VerificationUnverified, Evidence: "test", Files: []model.FileEntry{{RelativePath: "model.bin", Size: int64(len(data)), SHA256: digest}}}
	}
	entries := []model.Entry{entry("zeta", "v1"), entry("alpha", "v2"), entry("alpha", "v1")}
	catalog := filepath.Join(dir, "catalog.json")
	b, err := json.Marshal(model.Catalog{SchemaVersion: 1, Entries: entries})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(catalog, b, 0600); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "source")
	if err = os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(src, "model.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(dir, "cache")
	store, err := model.NewStore(model.StoreOptions{Root: cache})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Import(context.Background(), entries[2], src); err != nil {
		t.Fatal(err)
	}
	invoke := func(args ...string) (int, string, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		args = append(args, "--catalog", catalog, "--model-cache", cache)
		code := run(args, &out, &stderr)
		return code, out.String(), stderr.String()
	}
	code, out, stderr := invoke("models", "list", "--format", "json")
	if code != 0 {
		t.Fatalf("list: %d %s", code, stderr)
	}
	var list struct {
		Models []struct {
			ID           string `json:"id"`
			Version      string `json:"version"`
			Task         string `json:"task"`
			Provider     string `json:"provider"`
			Verification string `json:"verification"`
			Installed    bool   `json:"installed"`
		} `json:"models"`
	}
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Models) != 3 || list.Models[0].ID != "alpha" || list.Models[0].Version != "v1" || !list.Models[0].Installed || list.Models[0].Task != "asr" || list.Models[0].Provider != "example" || list.Models[0].Verification != "unverified" || list.Models[1].Version != "v2" || list.Models[1].Installed || list.Models[2].ID != "zeta" {
		t.Fatalf("list: %s", out)
	}
	code, out, stderr = invoke("models", "verify", "alpha")
	if code != 2 || out != "" || !strings.Contains(stderr, "--version") {
		t.Fatalf("ambiguous: %d %q %q", code, out, stderr)
	}
	code, out, stderr = invoke("models", "verify", "alpha", "--version", "v2")
	if code != 1 || out != "" || !strings.Contains(stderr, "MODEL_NOT_FOUND") {
		t.Fatalf("missing: %d %q %q", code, out, stderr)
	}
	code, out, stderr = invoke("models", "verify", "unknown")
	if code != 1 || out != "" || !strings.Contains(stderr, "MODEL_NOT_FOUND") {
		t.Fatalf("unknown: %d %q %q", code, out, stderr)
	}
	code, out, stderr = invoke("models", "verify", "alpha", "--version", "v1", "--format", "json")
	if code != 0 {
		t.Fatalf("verify: %d %q", code, stderr)
	}
	var verified struct {
		ID       string `json:"id"`
		Version  string `json:"version"`
		Verified bool   `json:"verified"`
	}
	if err = json.Unmarshal([]byte(out), &verified); err != nil || verified.ID != "alpha" || verified.Version != "v1" || !verified.Verified {
		t.Fatalf("verify: %s %v", out, err)
	}
	path := filepath.Join(store.Dir("alpha", "v1"), "model.bin")
	damaged := []byte{3, 2, 1, 0}
	if err = os.WriteFile(path, damaged, 0600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr = invoke("models", "verify", "alpha", "--version", "v1")
	if code != 1 || out != "" || !strings.Contains(stderr, "MODEL_NOT_READY") {
		t.Fatalf("damaged: %d %q %q", code, out, stderr)
	}
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, damaged) {
		t.Fatalf("file changed: %v %v", got, err)
	}
	code, out, stderr = invoke("models", "list", "--format", "json")
	if code != 0 || !strings.Contains(out, `"installed": true`) {
		t.Fatalf("marker after damage: %d %q %q", code, out, stderr)
	}
}

func TestModelsUsage(t *testing.T) {
	for _, tc := range []struct {
		args     []string
		code     int
		contains string
	}{
		{[]string{"models"}, 2, "Usage:"}, {[]string{"models", "--help"}, 0, "Usage:"}, {[]string{"models", "list", "--help"}, 0, "Usage:"}, {[]string{"models", "verify", "--help"}, 0, "Usage:"}, {[]string{"models", "list", "--format", "bad"}, 2, "format"}, {[]string{"models", "list", "--unknown"}, 2, "flag"}, {[]string{"models", "verify"}, 2, "Usage:"}, {[]string{"models", "other"}, 2, "Usage:"},
	} {
		t.Run(strings.Join(tc.args, "_"), func(t *testing.T) {
			var out, err bytes.Buffer
			code := run(tc.args, &out, &err)
			if code != tc.code || !strings.Contains(out.String()+err.String(), tc.contains) {
				t.Fatalf("%d %q %q", code, out.String(), err.String())
			}
		})
	}
}

func TestModelsEmptyAndUnique(t *testing.T) {
	dir := t.TempDir()
	catalog := filepath.Join(dir, "catalog.json")
	cache := filepath.Join(dir, "cache")
	writeCatalog := func(entries []model.Entry) {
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
	writeCatalog(nil)
	code, out, stderr := invoke("models", "list", "--format", "json")
	if code != 0 || !strings.Contains(out, `"models": []`) {
		t.Fatalf("empty: %d %q %q", code, out, stderr)
	}
	data := []byte("unique")
	e := model.Entry{ID: "single", Version: "v1", Task: "vad", Provider: "example", Evidence: "test", Files: []model.FileEntry{{RelativePath: "model.bin", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}}
	writeCatalog([]model.Entry{e})
	src := filepath.Join(dir, "source")
	if err := os.Mkdir(src, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "model.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	store, err := model.NewStore(model.StoreOptions{Root: cache})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Import(context.Background(), e, src); err != nil {
		t.Fatal(err)
	}
	code, out, stderr = invoke("models", "verify", "single")
	if code != 0 || !strings.Contains(out, "single v1") || !strings.Contains(out, "verified=yes") {
		t.Fatalf("unique: %d %q %q", code, out, stderr)
	}
	code, out, stderr = invoke("models", "list")
	if code != 0 || !strings.Contains(out, "task=vad") || !strings.Contains(out, "installed=yes") || !strings.Contains(out, "verification=unverified") {
		t.Fatalf("text: %d %q %q", code, out, stderr)
	}
	for _, args := range [][]string{{"models", "list"}, {"models", "verify", "single"}} {
		args = append(args, "--catalog", catalog, "--model-cache", cache)
		var stderr bytes.Buffer
		if code := run(args, brokenModelOutput{}, &stderr); code != exitFailure || !strings.Contains(stderr.String(), io.ErrClosedPipe.Error()) {
			t.Errorf("%v: got exit %d and %q after writing to a closed pipe", args[:2], code, stderr.String())
		}
	}
}

func TestModelsListRejectsUnsafeVersion(t *testing.T) {
	dir := t.TempDir()
	catalog := filepath.Join(dir, "catalog.json")
	data, err := json.Marshal(model.Catalog{Entries: []model.Entry{{ID: "model", Version: "../outside", Task: "asr"}}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(catalog, data, 0600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := run([]string{"models", "list", "--catalog", catalog, "--model-cache", filepath.Join(dir, "cache")}, &out, &stderr)
	if code != exitUsage || out.Len() != 0 || !strings.Contains(stderr.String(), "unsafe version") {
		t.Fatalf("%d %q %q", code, out.String(), stderr.String())
	}
}
