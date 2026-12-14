package model

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// storeTestFile is a file of a test model directory.
type storeTestFile struct {
	name    string
	content string
}

// storeTestEntry builds an entry for the given files and returns the entry
// and the source directory.
func storeTestEntry(t *testing.T, id, version string, files []storeTestFile) (Entry, string) {
	t.Helper()
	dir := t.TempDir()
	entries := make([]FileEntry, 0, len(files))
	for _, f := range files {
		full := filepath.Join(dir, filepath.FromSlash(f.name))
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(f.content), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		sum := sha256.Sum256([]byte(f.content))
		entries = append(entries, FileEntry{
			RelativePath: f.name,
			Size:         int64(len(f.content)),
			SHA256:       hex.EncodeToString(sum[:]),
		})
	}
	entry := Entry{
		ID: id, Version: version, Provider: "sherpa-onnx", Task: "asr",
		Format: "onnx", Quantization: "int8",
		Files:          entries,
		License:        "Apache-2.0",
		LicenseURL:     "https://example.invalid/LICENSE",
		Redistribution: PermissionAllowed, CommercialUse: PermissionAllowed,
		SourceURL:    "https://example.invalid/source",
		SourceCommit: "abc123",
		Capabilities: []string{"streaming:offline"},
		NativeCompat: []string{"sherpa-onnx-go/v2@v2.0.3"},
		Verification: VerificationVerified,
		VerifiedAt:   "2026-12-05T00:00:00Z",
		VerifiedBy:   "G00A",
		Evidence:     "evidence/G00A-2.md",
	}
	return entry, dir
}

// storeTestNew returns a store rooted in a temporary directory.
func storeTestNew(t *testing.T) *Store {
	t.Helper()
	s, err := NewStore(StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s
}

func TestNewStoreRejectsEmptyRoot(t *testing.T) {
	if _, err := NewStore(StoreOptions{}); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("NewStore error = %v, want INVALID_ARGUMENT", err)
	}
}

func TestNewStoreCreatesRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "cache")
	s, err := NewStore(StoreOptions{Root: root})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatalf("stat root: %v", err)
	}
	if !info.IsDir() {
		t.Fatal("root is not a directory")
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Fatalf("root permissions = %o, want 700", perm)
	}
	if s.Root() != root {
		t.Fatalf("Root() = %q, want %q", s.Root(), root)
	}
}

func TestStoreImportDirectory(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{
		{"model.onnx", "model-bytes"},
		{"tokens.txt", "token-bytes"},
	})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatalf("Import: %v", err)
	}
	if !s.Exists(entry) {
		t.Fatal("Exists reported false after Import")
	}
	if err := s.Verify(context.Background(), entry); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	path, err := s.Path(entry, "model.onnx")
	if err != nil {
		t.Fatalf("Path: %v", err)
	}
	if path != filepath.Join(s.Dir("demo", "v1"), "model.onnx") {
		t.Fatalf("Path = %q", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "model-bytes" {
		t.Fatalf("content = %q", data)
	}
	if _, err := os.Stat(s.StagingDir("demo", "v1")); !os.IsNotExist(err) {
		t.Fatal("the staging directory still exists after Import")
	}
}

func TestStoreImportIsIdempotent(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatalf("first Import: %v", err)
	}
	before, err := os.Stat(filepath.Join(s.Dir("demo", "v1"), "model.onnx"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatalf("second Import: %v", err)
	}
	after, err := os.Stat(filepath.Join(s.Dir("demo", "v1"), "model.onnx"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if before.ModTime() != after.ModTime() {
		t.Fatal("the second Import rewrote the installed file")
	}
}

func TestStoreImportRejectsChecksumMismatch(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(t *testing.T, entry *Entry, src string)
		wantMsg string
	}{
		{
			name: "same size different content",
			mutate: func(t *testing.T, entry *Entry, src string) {
				path := filepath.Join(src, "model.onnx")
				if err := os.WriteFile(path, []byte("other-bytes"), 0o600); err != nil {
					t.Fatalf("write: %v", err)
				}
			},
			wantMsg: "sha256",
		},
		{
			name: "different size",
			mutate: func(t *testing.T, entry *Entry, src string) {
				path := filepath.Join(src, "model.onnx")
				if err := os.WriteFile(path, []byte("much-longer-content"), 0o600); err != nil {
					t.Fatalf("write: %v", err)
				}
			},
			wantMsg: "size",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := storeTestNew(t)
			entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
			tc.mutate(t, &entry, src)
			err := s.Import(context.Background(), entry, src)
			if err == nil {
				t.Fatal("Import succeeded unexpectedly")
			}
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatalf("error %v is not INVALID_ARGUMENT", err)
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("error %q does not mention %q", err.Error(), tc.wantMsg)
			}
			if _, err := os.Stat(s.Dir("demo", "v1")); !os.IsNotExist(err) {
				t.Fatal("the install directory exists after a failed Import")
			}
			if _, err := os.Stat(s.StagingDir("demo", "v1")); !os.IsNotExist(err) {
				t.Fatal("the staging directory was not cleaned up")
			}
		})
	}
}

func TestStoreImportRejectsExtraFiles(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	extra := filepath.Join(src, "extra.txt")
	if err := os.WriteFile(extra, []byte("extra"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	err := s.Import(context.Background(), entry, src)
	if err == nil {
		t.Fatal("Import succeeded unexpectedly")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
	if !strings.Contains(err.Error(), "extra.txt") {
		t.Fatalf("error %q does not name the extra file", err.Error())
	}
	if _, err := os.Stat(s.StagingDir("demo", "v1")); !os.IsNotExist(err) {
		t.Fatal("the staging directory was not cleaned up")
	}
}

func TestStoreImportRejectsMissingFiles(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	if err := os.Remove(filepath.Join(src, "model.onnx")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	err := s.Import(context.Background(), entry, src)
	if err == nil {
		t.Fatal("Import succeeded unexpectedly")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
	if !strings.Contains(err.Error(), "model.onnx") {
		t.Fatalf("error %q does not name the missing file", err.Error())
	}
}

func TestStoreImportRefusesUninstalledEntry(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	entry.SourceURL = ""
	entry.Evidence = ""
	err := s.Import(context.Background(), entry, src)
	if err == nil {
		t.Fatal("Import succeeded unexpectedly")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
}

func TestStoreImportRefusesUnsafeVersion(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	entry.Version = "../escape"
	err := s.Import(context.Background(), entry, src)
	if err == nil {
		t.Fatal("Import succeeded unexpectedly")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
}

func TestStoreVerifyDetectsTampering(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{
		{"model.onnx", "model-bytes"},
		{"tokens.txt", "token-bytes"},
	})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatalf("Import: %v", err)
	}
	path := filepath.Join(s.Dir("demo", "v1"), "model.onnx")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	tampered := append([]byte(nil), data...)
	tampered[0] ^= 0xff
	if err := os.WriteFile(path, tampered, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	err = s.Verify(context.Background(), entry)
	if err == nil {
		t.Fatal("Verify succeeded on a tampered file")
	}
	if !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("error %v is not MODEL_NOT_READY", err)
	}
	if !strings.Contains(err.Error(), "model.onnx") {
		t.Fatalf("error %q does not name the tampered file", err.Error())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("Verify removed the tampered file")
	}
}

func TestStoreVerifyWithoutMarker(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatalf("Import: %v", err)
	}
	marker := filepath.Join(s.Dir("demo", "v1"), storeMarkerName)
	if err := os.Remove(marker); err != nil {
		t.Fatalf("remove: %v", err)
	}
	err := s.Verify(context.Background(), entry)
	if err == nil {
		t.Fatal("Verify succeeded without a marker")
	}
	if !errors.Is(err, speech.ErrModelNotFound) {
		t.Fatalf("error %v is not MODEL_NOT_FOUND", err)
	}
}

func TestStoreVerifyOfUninstalledVersion(t *testing.T) {
	s := storeTestNew(t)
	entry, _ := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	err := s.Verify(context.Background(), entry)
	if err == nil {
		t.Fatal("Verify succeeded for an uninstalled version")
	}
	if !errors.Is(err, speech.ErrModelNotFound) {
		t.Fatalf("error %v is not MODEL_NOT_FOUND", err)
	}
}

func TestStorePathRejectsUnsafeRelativePath(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatalf("Import: %v", err)
	}
	for _, rel := range []string{"../escape", "/etc/passwd", `sub\file`, ""} {
		if _, err := s.Path(entry, rel); !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatalf("Path(%q) error = %v, want INVALID_ARGUMENT", rel, err)
		}
	}
	if _, err := s.Path(entry, "missing.txt"); !errors.Is(err, speech.ErrModelNotFound) {
		t.Fatalf("Path error = %v, want MODEL_NOT_FOUND", err)
	}
}

func TestStoreRemove(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatalf("Import: %v", err)
	}
	err := s.Remove(context.Background(), entry, func(id, version string) bool { return true })
	if err == nil {
		t.Fatal("Remove succeeded although the version is in use")
	}
	if !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("error %v is not MODEL_NOT_READY", err)
	}
	if !s.Exists(entry) {
		t.Fatal("Remove deleted an in-use version")
	}
	if err := s.Remove(context.Background(), entry, nil); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if s.Exists(entry) {
		t.Fatal("Exists reported true after Remove")
	}
	if _, err := os.Stat(s.Dir("demo", "v1")); !os.IsNotExist(err) {
		t.Fatal("the install directory exists after Remove")
	}
}

func TestStoreRemoveOfUninstalledVersion(t *testing.T) {
	s := storeTestNew(t)
	entry, _ := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	err := s.Remove(context.Background(), entry, nil)
	if err == nil {
		t.Fatal("Remove succeeded for an uninstalled version")
	}
	if !errors.Is(err, speech.ErrModelNotFound) {
		t.Fatalf("error %v is not MODEL_NOT_FOUND", err)
	}
}

func TestStoreImportArchive(t *testing.T) {
	entries := []archiveEntry{
		{name: "model.onnx", body: "model-bytes"},
		{name: "tokens.txt", body: "token-bytes"},
	}
	for _, compression := range []string{"gzip", "bzip2"} {
		t.Run(compression, func(t *testing.T) {
			s := storeTestNew(t)
			entry, _ := storeTestEntry(t, "demo", "v1", []storeTestFile{
				{"model.onnx", "model-bytes"},
				{"tokens.txt", "token-bytes"},
			})
			path := writeArchive(t, compression, entries)
			if err := s.Import(context.Background(), entry, path); err != nil {
				t.Fatalf("Import: %v", err)
			}
			if err := s.Verify(context.Background(), entry); err != nil {
				t.Fatalf("Verify: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(s.Dir("demo", "v1"), "model.onnx"))
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if string(data) != "model-bytes" {
				t.Fatalf("content = %q", data)
			}
		})
	}
}

func TestStoreImportArchiveRejectsPathTraversal(t *testing.T) {
	s := storeTestNew(t)
	entry, _ := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	path := writeArchive(t, "gzip", []archiveEntry{{name: "../evil", body: "x"}})
	err := s.Import(context.Background(), entry, path)
	if err == nil {
		t.Fatal("Import succeeded unexpectedly")
	}
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("error %v is not INVALID_ARGUMENT", err)
	}
	if _, err := os.Stat(s.StagingDir("demo", "v1")); !os.IsNotExist(err) {
		t.Fatal("the staging directory was not cleaned up")
	}
	if _, err := os.Stat(filepath.Join(s.Root(), "evil")); !os.IsNotExist(err) {
		t.Fatal("the archive escaped the staging directory")
	}
}

func TestStoreImportDoesNotOverwriteTamperedInstall(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatalf("Import: %v", err)
	}
	path := filepath.Join(s.Dir("demo", "v1"), "model.onnx")
	if err := os.WriteFile(path, []byte("tampered"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	err := s.Import(context.Background(), entry, src)
	if err == nil {
		t.Fatal("Import succeeded over a tampered installation")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(data) != "tampered" {
		t.Fatalf("the tampered file was overwritten: %q", data)
	}
}

func TestStoreImportHonoursContextCancellation(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := s.Import(ctx, entry, src)
	if err == nil {
		t.Fatal("Import succeeded with a cancelled context")
	}
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("error %v is not CANCELED", err)
	}
	if _, err := os.Stat(s.StagingDir("demo", "v1")); !os.IsNotExist(err) {
		t.Fatal("the staging directory was not cleaned up")
	}
}

func TestStoreImportRemovesStagingOnCancel(t *testing.T) {
	s := storeTestNew(t)
	files := make([]storeTestFile, 0, 64)
	for i := 0; i < 64; i++ {
		files = append(files, storeTestFile{
			name:    fmt.Sprintf("sub/file%02d.bin", i),
			content: strings.Repeat("x", 4096),
		})
	}
	entry, src := storeTestEntry(t, "demo", "v1", files)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Import(ctx, entry, src); err == nil {
		t.Fatal("Import succeeded with a cancelled context")
	}
	if _, err := os.Stat(s.StagingDir("demo", "v1")); !os.IsNotExist(err) {
		t.Fatal("the staging directory was not cleaned up")
	}
}

func TestStoreImportStopsOnCancellationDuringCopy(t *testing.T) {
	s := storeTestNew(t)
	// A source large enough that the copy is still running when the
	// context is cancelled.
	body := strings.Repeat("x", 8<<20)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{
		{"a.bin", body},
		{"b.bin", body},
		{"c.bin", body},
		{"d.bin", body},
	})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- s.Import(ctx, entry, src)
	}()
	// Wait until the staging directory exists and the copy is under way.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(s.StagingDir("demo", "v1")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("the staging directory did not appear")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	err := <-done
	if err == nil {
		t.Fatal("Import succeeded although the context was cancelled")
	}
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("error %v is not CANCELED", err)
	}
	if _, err := os.Stat(s.StagingDir("demo", "v1")); !os.IsNotExist(err) {
		t.Fatal("the staging directory was not cleaned up")
	}
	if _, err := os.Stat(s.Dir("demo", "v1")); !os.IsNotExist(err) {
		t.Fatal("the install directory exists after a cancelled Import")
	}
}

func TestStoreLockSerializesImports(t *testing.T) {
	root := t.TempDir()
	s1, err := NewStore(StoreOptions{Root: root, LockTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	s2, err := NewStore(StoreOptions{Root: root, LockTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	release, err := s1.Lock(context.Background(), "demo", "v1")
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := s2.Lock(context.Background(), "demo", "v1")
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the second Lock returned before the first was released: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the second Lock failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second Lock did not return after the release")
	}
}

func TestStoreLockDoesNotBlockOtherVersions(t *testing.T) {
	s := storeTestNew(t)
	release, err := s.Lock(context.Background(), "demo", "v1")
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}
	defer release()
	done := make(chan error, 1)
	go func() {
		_, err := s.Lock(context.Background(), "demo", "v2")
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Lock of another version failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the Lock of another version blocked")
	}
}

func TestStoreLockTimeout(t *testing.T) {
	root := t.TempDir()
	s1, err := NewStore(StoreOptions{Root: root, LockTimeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	s2, err := NewStore(StoreOptions{Root: root, LockTimeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	release, err := s1.Lock(context.Background(), "demo", "v1")
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}
	defer release()
	_, err = s2.Lock(context.Background(), "demo", "v1")
	if err == nil {
		t.Fatal("the second Lock succeeded although the lock is held")
	}
	if !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("error %v is not RESOURCE_EXHAUSTED", err)
	}
}

func TestStoreLockCancellation(t *testing.T) {
	root := t.TempDir()
	s1, err := NewStore(StoreOptions{Root: root, LockTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	s2, err := NewStore(StoreOptions{Root: root, LockTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	release, err := s1.Lock(context.Background(), "demo", "v1")
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}
	defer release()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	_, err = s2.Lock(ctx, "demo", "v1")
	if err == nil {
		t.Fatal("the second Lock succeeded although the context was cancelled")
	}
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("error %v is not CANCELED", err)
	}
}

func TestStoreLockReleaseIsIdempotent(t *testing.T) {
	s := storeTestNew(t)
	release, err := s.Lock(context.Background(), "demo", "v1")
	if err != nil {
		t.Fatalf("Lock: %v", err)
	}
	release()
	release()
}

func TestStoreConcurrentImportsOfDifferentVersions(t *testing.T) {
	s := storeTestNew(t)
	const versions = 4
	var wg sync.WaitGroup
	errs := make([]error, versions)
	for i := 0; i < versions; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			entry, src := storeTestEntry(t, "demo", "v"+string(rune('1'+i)), []storeTestFile{
				{"model.onnx", "model-bytes-" + string(rune('1'+i))},
			})
			errs[i] = s.Import(context.Background(), entry, src)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Import of version %d failed: %v", i, err)
		}
	}
	for i := 0; i < versions; i++ {
		entry, _ := storeTestEntry(t, "demo", "v"+string(rune('1'+i)), nil)
		if !s.Exists(entry) {
			t.Fatalf("version %d is not installed", i)
		}
	}
}

func TestStoreConcurrentImportsOfTheSameVersion(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = s.Import(context.Background(), entry, src)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Import %d failed: %v", i, err)
		}
	}
	if err := s.Verify(context.Background(), entry); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestStoreImportStripPrefix(t *testing.T) {
	s := storeTestNew(t)
	entry, source := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	entry.Archive = &Archive{StripPrefix: "pkg", ExcludePaths: []string{"export.py"}}
	path := writeArchive(t, "gzip", []archiveEntry{{name: "pkg/", typeflag: tar.TypeDir}, {name: "pkg/model.onnx", body: "model-bytes"}, {name: "pkg/export.py", body: "helper"}})
	if err := s.Import(context.Background(), entry, path); err != nil {
		t.Fatal(err)
	}
	if err := s.Verify(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	entry.Version = "v2"
	if err := s.Import(context.Background(), entry, source); err != nil {
		t.Fatalf("directory import: %v", err)
	}
	if err := s.Verify(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
}

func TestStoreStripPrefixMismatchLeavesNoInstall(t *testing.T) {
	s := storeTestNew(t)
	entry, _ := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model-bytes"}})
	entry.Archive = &Archive{StripPrefix: "pkg"}
	path := writeArchive(t, "gzip", []archiveEntry{{name: "pkg/model.onnx", body: "bad content"}})
	if err := s.Import(context.Background(), entry, path); err == nil {
		t.Fatal("accepted wrong checksum")
	}
	if s.Exists(entry) {
		t.Fatal("published invalid install")
	}
	if _, err := os.Stat(s.StagingDir(entry.ID, entry.Version)); !os.IsNotExist(err) {
		t.Fatalf("staging remains: %v", err)
	}
}
