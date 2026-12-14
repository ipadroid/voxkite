package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestModelsRemove(t *testing.T) {
	dir := t.TempDir()
	cache := filepath.Join(dir, "cache")
	catalog := filepath.Join(dir, "catalog.json")
	source := filepath.Join(dir, "source")
	if err := os.Mkdir(source, 0700); err != nil {
		t.Fatal(err)
	}
	data := []byte("synthetic model")
	if err := os.WriteFile(filepath.Join(source, "model.bin"), data, 0600); err != nil {
		t.Fatal(err)
	}
	entry := model.Entry{ID: "sample", Version: "v1", Task: "vad", Provider: "example", SourceURL: "https://example.org/source", Evidence: "local provenance", Verification: model.VerificationUnverified, Files: []model.FileEntry{{RelativePath: "model.bin", Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}}}
	other := entry
	other.Version = "v2"
	writeCatalog := func(entries ...model.Entry) {
		t.Helper()
		b, err := json.Marshal(model.Catalog{SchemaVersion: 1, Entries: entries})
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(catalog, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	store, err := model.NewStore(model.StoreOptions{Root: cache})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []model.Entry{entry, other} {
		if err = store.Import(context.Background(), e, source); errors.Is(err, speech.ErrUnsupported) {
			t.Skip("file locking unsupported")
		} else if err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(ctx context.Context, args ...string) (int, string, string) {
		t.Helper()
		var out, stderr bytes.Buffer
		args = append(args, "--catalog", catalog, "--model-cache", cache)
		code := runModelsWith(ctx, nil, args, &out, &stderr)
		return code, out.String(), stderr.String()
	}
	writeCatalog(entry, other)
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"remove", "sample"}, exitUsage, "INVALID_ARGUMENT"},
		{[]string{"remove", "sample", "--version", "missing"}, exitFailure, "MODEL_NOT_FOUND"},
		{[]string{"remove", "missing"}, exitFailure, "MODEL_NOT_FOUND"},
		{[]string{"remove", "sample", "--format", "bad"}, exitUsage, "format"},
		{[]string{"remove"}, exitUsage, "Usage"},
		{[]string{"remove", "sample", "extra"}, exitUsage, "Usage"},
	} {
		code, out, errText := invoke(context.Background(), tc.args...)
		if code != tc.code || out != "" || !strings.Contains(errText, tc.want) {
			t.Fatalf("%v: %d %q %q", tc.args, code, out, errText)
		}
	}
	var helpOut, helpErr bytes.Buffer
	if code := runModelsWith(context.Background(), nil, []string{"help"}, &helpOut, &helpErr); code != exitOK || !strings.Contains(helpOut.String(), "models remove") {
		t.Fatalf("help: %d %q", code, helpOut.String())
	}
	helpOut.Reset()
	helpErr.Reset()
	if code := runModelsWith(context.Background(), nil, []string{"remove", "--help"}, &helpOut, &helpErr); code != exitOK || !strings.Contains(helpErr.String(), "models remove") {
		t.Fatalf("remove help: %d %q", code, helpErr.String())
	}
	lockStore, err := model.NewStore(model.StoreOptions{Root: cache})
	if err != nil {
		t.Fatal(err)
	}
	release, err := lockStore.LockShared(context.Background(), entry.ID, entry.Version)
	if errors.Is(err, speech.ErrUnsupported) {
		t.Skip("file locking unsupported")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	assertIntact := func() {
		t.Helper()
		for _, name := range []string{".installed", "model.bin"} {
			if _, err := os.Stat(filepath.Join(store.Dir(entry.ID, entry.Version), name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	var busyOut, busyErr bytes.Buffer
	code := runModels([]string{"remove", "sample", "--version", "v1", "--catalog", catalog, "--model-cache", cache}, &busyOut, &busyErr)
	out, errText := busyOut.String(), busyErr.String()
	if code != exitFailure || out != "" || !strings.Contains(errText, "RESOURCE_EXHAUSTED") {
		t.Fatalf("busy: %d %q %q", code, out, errText)
	}
	assertIntact()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	code, out, errText = invoke(ctx, "remove", "sample", "--version", "v1")
	if code != exitFailure || out != "" || !strings.Contains(errText, "CANCELED") {
		t.Fatalf("pre-canceled: %d %q %q", code, out, errText)
	}
	assertIntact()
	ctx, cancel = context.WithCancel(context.Background())
	timer := time.AfterFunc(30*time.Millisecond, cancel)
	code, out, errText = invoke(ctx, "remove", "sample", "--version", "v1")
	timer.Stop()
	cancel()
	if code != exitFailure || out != "" || !strings.Contains(errText, "CANCELED") {
		t.Fatalf("waiting canceled: %d %q %q", code, out, errText)
	}
	assertIntact()
	release()
	code, out, errText = invoke(context.Background(), "remove", "sample", "--version", "v1", "--format", "json")
	var result struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Removed bool   `json:"removed"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &result) != nil || result.ID != "sample" || result.Version != "v1" || !result.Removed {
		t.Fatalf("json: %d %q %q", code, out, errText)
	}
	if store.Exists(entry) || !store.Exists(other) {
		t.Fatal("incorrect installed state")
	}
	if _, err = os.Stat(filepath.Join(cache, "sample", "v1.lock")); err != nil {
		t.Fatal(err)
	}
	code, out, errText = invoke(context.Background(), "remove", "sample", "--version", "v1")
	if code != exitFailure || out != "" || !strings.Contains(errText, "MODEL_NOT_FOUND") {
		t.Fatalf("uninstalled: %d %q %q", code, out, errText)
	}
	writeCatalog(other)
	code, out, errText = invoke(context.Background(), "remove", "sample")
	if code != 0 || out != "sample v2  removed=yes\n" || store.Exists(other) {
		t.Fatalf("text: %d %q %q", code, out, errText)
	}
}
