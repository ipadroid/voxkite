package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestStoreRejectsInstalledSymlinks(t *testing.T) {
	for _, component := range []string{"file", "parent", "marker", "version"} {
		t.Run(component, func(t *testing.T) {
			s := storeTestNew(t)
			entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"sub/model.onnx", "model"}})
			if err := s.Import(context.Background(), entry, src); err != nil {
				t.Fatal(err)
			}
			dir := s.Dir(entry.ID, entry.Version)
			var victim string
			switch component {
			case "file":
				victim = filepath.Join(dir, "sub/model.onnx")
			case "parent":
				victim = filepath.Join(dir, "sub")
			case "marker":
				victim = filepath.Join(dir, storeMarkerName)
			case "version":
				victim = dir
			}
			saved := victim + ".saved"
			if err := os.Rename(victim, saved); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.Base(saved), victim); err != nil {
				t.Skipf("symlink unavailable: %v", err)
			}
			if err := s.Verify(context.Background(), entry); !errors.Is(err, speech.ErrModelNotReady) {
				t.Errorf("Verify = %v, want MODEL_NOT_READY", err)
			}
			if component != "marker" {
				if _, err := s.Path(entry, "sub/model.onnx"); err == nil {
					t.Error("Path accepted symlink")
				}
			}
		})
	}
}

func TestStoreImportRejectsSymlinkSource(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model"}})
	link := filepath.Join(t.TempDir(), "source")
	if err := os.Symlink(src, link); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := s.Import(context.Background(), entry, link); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("Import = %v, want INVALID_ARGUMENT", err)
	}
	if s.Exists(entry) {
		t.Fatal("published install")
	}
}

func TestStoreImportPreservesExistingUnmarkedDirectory(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model"}})
	dir := s.Dir(entry.ID, entry.Version)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sentinel := filepath.Join(dir, "keep")
	if err := os.WriteFile(sentinel, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(context.Background(), entry, src); err == nil {
		t.Fatal("Import replaced an existing directory")
	}
	if b, err := os.ReadFile(sentinel); err != nil || string(b) != "original" {
		t.Fatalf("old content = %q, %v", b, err)
	}
}

type storeCancelAfterChecks struct {
	context.Context
	cancel context.CancelFunc
	checks int
	limit  int
}

func (c *storeCancelAfterChecks) Err() error {
	c.checks++
	if c.checks == c.limit {
		c.cancel()
	}
	return c.Context.Err()
}

func TestStoreVerifyCancellationDuringHash(t *testing.T) {
	s := storeTestNew(t)
	data := strings.Repeat("0123456789abcdef", 262144)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", data}})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatal(err)
	}
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &storeCancelAfterChecks{Context: base, cancel: cancel, limit: 12}
	if err := s.Verify(ctx, entry); !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("Verify = %v after %d checks; want CANCELED", err, ctx.checks)
	}
}

func TestStoreImportArchiveCancellationCleansStaging(t *testing.T) {
	s := storeTestNew(t)
	body := strings.Repeat("x", 4<<20)
	entry, _ := storeTestEntry(t, "demo", "v1", []storeTestFile{{"large.bin", body}})
	entry.Archive = &Archive{StripPrefix: "pkg"}
	archive := writeArchive(t, "none", []archiveEntry{{name: "pkg/large.bin", body: body}})
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &storeCancelAfterChecks{Context: base, cancel: cancel, limit: 20}
	err := s.Import(ctx, entry, archive)
	if !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("Import = %v after %d checks", err, ctx.checks)
	}
	if s.Exists(entry) {
		t.Fatal("cancelled install was published")
	}
	if _, err := os.Lstat(s.StagingDir(entry.ID, entry.Version)); !os.IsNotExist(err) {
		t.Fatalf("staging remains: %v", err)
	}
}

func TestStoreImportRejectsSourceMarker(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model"}})
	if err := os.WriteFile(filepath.Join(src, storeMarkerName), []byte("fake"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.Import(context.Background(), entry, src); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("Import = %v", err)
	}
	if s.Exists(entry) {
		t.Fatal("published install with source marker")
	}
}

func TestStoreRejectsInRootFileSymlink(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"a.onnx", "model"}, {"b.onnx", "model"}})
	if err := s.Import(context.Background(), entry, src); err != nil {
		t.Fatal(err)
	}
	dir := s.Dir(entry.ID, entry.Version)
	if err := os.Remove(filepath.Join(dir, "a.onnx")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("b.onnx", filepath.Join(dir, "a.onnx")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := s.Verify(context.Background(), entry); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("Verify = %v", err)
	}
	if _, err := s.Path(entry, "a.onnx"); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("Path = %v", err)
	}
}

type storeCancelWhenMarker struct {
	context.Context
	cancel   context.CancelFunc
	marker   string
	observed bool
}

func (c *storeCancelWhenMarker) Err() error {
	if _, err := os.Lstat(c.marker); err == nil {
		c.observed = true
		c.cancel()
	}
	return c.Context.Err()
}

func TestStoreCancellationAfterStagedMarkerBeforePublish(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", "model"}})
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &storeCancelWhenMarker{Context: base, cancel: cancel, marker: filepath.Join(s.StagingDir(entry.ID, entry.Version), storeMarkerName)}
	if err := s.Import(ctx, entry, src); !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("Import = %v, want CANCELED", err)
	}
	if !ctx.observed {
		t.Fatal("staged marker was not observed")
	}
	if s.Exists(entry) {
		t.Fatal("cancelled install was published")
	}
	if _, err := os.Lstat(s.StagingDir(entry.ID, entry.Version)); !os.IsNotExist(err) {
		t.Fatalf("staging remains: %v", err)
	}
}

type storeCancelDuringCopy struct {
	context.Context
	cancel   context.CancelFunc
	path     string
	observed bool
}

func (c *storeCancelDuringCopy) Err() error {
	if info, err := os.Stat(c.path); err == nil && info.Size() >= 128<<10 {
		c.observed = true
		c.cancel()
	}
	return c.Context.Err()
}
func TestStoreDirectoryCopyCancellation(t *testing.T) {
	s := storeTestNew(t)
	entry, src := storeTestEntry(t, "demo", "v1", []storeTestFile{{"model.onnx", strings.Repeat("x", 4<<20)}})
	base, cancel := context.WithCancel(context.Background())
	defer cancel()
	ctx := &storeCancelDuringCopy{Context: base, cancel: cancel, path: filepath.Join(s.StagingDir(entry.ID, entry.Version), "model.onnx")}
	if err := s.Import(ctx, entry, src); !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("Import = %v", err)
	}
	if !ctx.observed {
		t.Fatal("copy progress not observed")
	}
	if s.Exists(entry) {
		t.Fatal("cancelled copy published marker")
	}
	if _, err := os.Lstat(s.StagingDir(entry.ID, entry.Version)); !os.IsNotExist(err) {
		t.Fatalf("staging remains: %v", err)
	}
}
