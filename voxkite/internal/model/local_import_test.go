package model

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func localWrite(t *testing.T, name string, content []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, content, 0600); err != nil {
		t.Fatal(err)
	}
}

func localPackage(t *testing.T) (*Catalog, string, []byte) {
	t.Helper()
	e, dir := storeTestEntry(t, "sample", "v2", []storeTestFile{{"model.onnx", "model-bytes"}, {"lex/tokens.txt", "token-bytes"}})
	raw := writeGzip(t, writeTar(t, []archiveEntry{{name: "p/model.onnx", body: "model-bytes"}, {name: "p/lex/tokens.txt", body: "token-bytes"}, {name: "p/notes.txt", body: "auxiliary"}}))
	e.Archive = &Archive{URL: "https://example.invalid/sample.tar.gz", Size: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), StripPrefix: "p", ExcludePaths: []string{"notes.txt"}}
	localWrite(t, filepath.Join(dir, "notes.txt"), []byte("auxiliary"))
	return &Catalog{SchemaVersion: 1, Entries: []Entry{e}}, dir, raw
}

func TestLocalImportDiscoveryAndApproval(t *testing.T) {
	ctx := t.Context()
	catalog, dir, raw := localPackage(t)
	e := catalog.Entries[0]
	inbox := t.TempDir()
	cache := filepath.Join(t.TempDir(), "new-store")
	localWrite(t, filepath.Join(inbox, "renamed.bin"), raw)
	localWrite(t, filepath.Join(inbox, "other.bin"), raw)
	localWrite(t, filepath.Join(inbox, "unknown.onnx"), []byte("unrecognized"))
	if err := os.Rename(dir, filepath.Join(inbox, "unpacked")); err != nil {
		t.Fatal(err)
	}
	r, err := DiscoverImports(ctx, catalog, cache, inbox)
	if err != nil || len(r) != 1 || r[0].Entry.ID != e.ID || r[0].Installed {
		t.Fatalf("discovery: %+v %v", r, err)
	}
	if _, err := os.Stat(cache); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("discovery wrote to cache: %v", err)
	}
	store, err := NewStore(StoreOptions{Root: cache})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.InstallImport(ctx, catalog, r[0], false); err != nil {
		t.Fatal(err)
	}
	if err := store.Verify(ctx, e); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store.Dir(e.ID, e.Version), "notes.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unlisted file published")
	}
	before, err := os.Stat(store.Dir(e.ID, e.Version))
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"unpacked", "renamed.bin"} {
		a, err := DiscoverImports(ctx, catalog, cache, filepath.Join(inbox, input))
		if err != nil || len(a) != 1 || !a[0].Installed {
			t.Fatalf("rescan %s: %+v %v", input, a, err)
		}
		if err := store.InstallImport(ctx, catalog, a[0], false); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.Stat(store.Dir(e.ID, e.Version))
	if err != nil || !os.SameFile(before, after) {
		t.Fatal("replaced existing model")
	}
}

func TestLocalImportRejectChangedBytesAndManifest(t *testing.T) {
	for _, mode := range []string{"directory", "archive", "approval", "staging"} {
		t.Run(mode, func(t *testing.T) {
			catalog, dir, raw := localPackage(t)
			store := storeTestNew(t)
			e := catalog.Entries[0]
			path := dir
			if mode != "directory" {
				path = filepath.Join(t.TempDir(), "sample.tar.gz")
				localWrite(t, path, raw)
			}
			if mode == "staging" {
				catalog.Entries[0].Files[0].SHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte("different")))
			}
			r, err := DiscoverImports(t.Context(), catalog, store.Root(), path)
			if err != nil || len(r) != 1 {
				t.Fatalf("preview %v: %+v", err, r)
			}
			switch mode {
			case "directory":
				localWrite(t, filepath.Join(dir, "model.onnx"), []byte("model-xxxxx"))
			case "archive":
				raw[len(raw)-1] ^= 1
				localWrite(t, path, raw)
			case "approval":
				catalog.Entries[0].License = "New terms"
			}
			if err := store.InstallImport(t.Context(), catalog, r[0], false); err == nil {
				t.Fatal("accepted changed source or changed catalog")
			}
			for _, target := range []string{store.Dir(e.ID, e.Version), store.StagingDir(e.ID, e.Version)} {
				if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("left partial installation in %s", target)
				}
			}
			if mode == "directory" || mode == "archive" {
				r, err = DiscoverImports(t.Context(), catalog, store.Root(), path)
				if err != nil || len(r) != 0 {
					t.Fatalf("accepted wrong SHA on rescan: %+v %v", r, err)
				}
			}
		})
	}
}

func TestLocalImportArchiveAndUnpackedFolder(t *testing.T) {
	for _, kind := range []string{"archive", "folder"} {
		t.Run(kind, func(t *testing.T) {
			catalog, dir, raw := localPackage(t)
			store := storeTestNew(t)
			if kind == "archive" {
				dir = filepath.Join(t.TempDir(), "new-name")
				localWrite(t, dir, raw)
			}
			r, err := DiscoverImports(t.Context(), catalog, store.Root(), dir)
			if err != nil || len(r) != 1 {
				t.Fatalf("preview %v: %+v", err, r)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if err := store.InstallImport(ctx, catalog, r[0], false); !errors.Is(err, speech.ErrCanceled) {
				t.Fatalf("cancel: %v", err)
			}
			if err := store.InstallImport(t.Context(), catalog, r[0], false); err != nil {
				t.Fatal(err)
			}
			if err := store.Verify(t.Context(), catalog.Entries[0]); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestLocalImportSingleFileAndCompanion(t *testing.T) {
	e, _ := storeTestEntry(t, "voice", "v3", []storeTestFile{{"vad.onnx", "weights"}, {"LICENSE", "terms"}})
	e.Archive = &Archive{URL: "https://example.invalid/voice", Size: e.Files[0].Size, SHA256: e.Files[0].SHA256, Companions: []Companion{{RelativePath: "LICENSE", URL: "https://example.invalid/terms"}}}
	store := storeTestNew(t)
	path := filepath.Join(t.TempDir(), "renamed.onnx")
	localWrite(t, path, []byte("weights"))
	catalog := &Catalog{Entries: []Entry{e}}
	r, err := DiscoverImports(t.Context(), catalog, store.Root(), path)
	if err != nil || len(r) != 0 {
		t.Fatalf("missing companion: %v %+v", err, r)
	}
	localWrite(t, filepath.Join(filepath.Dir(path), "LICENSE"), []byte("terms"))
	r, err = DiscoverImports(t.Context(), catalog, store.Root(), path)
	if err != nil || len(r) != 1 {
		t.Fatalf("preview: %v %+v", err, r)
	}
	if err := store.InstallImport(t.Context(), catalog, r[0], false); err != nil {
		t.Fatal(err)
	}
	if err := store.Verify(t.Context(), e); err != nil {
		t.Fatal(err)
	}

}

func TestLocalImportSuppressesRedundantPull(t *testing.T) {
	catalog, _, body := localPackage(t)
	srv, client, count := downloadTestServer(t, body)
	catalog.Entries[0].Archive.URL = srv.URL + "/sample.tar.gz"
	store := storeTestNew(t)
	path := filepath.Join(t.TempDir(), "renamed")
	localWrite(t, path, body)
	r, err := DiscoverImports(t.Context(), catalog, store.Root(), path)
	if err != nil || len(r) != 1 {
		t.Fatal("preview", err)
	}
	if err := store.InstallImport(t.Context(), catalog, r[0], false); err != nil {
		t.Fatal(err)
	}
	d, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Pull(t.Context(), catalog.Entries[0]); err != nil {
		t.Fatal(err)
	}
	if n := atomic.LoadInt64(count); n != 0 {
		t.Fatalf("%d requests after local install", n)
	}
}

func TestLocalImportRevalidatesApproval(t *testing.T) {
	catalog, src, _ := localPackage(t)
	store := storeTestNew(t)
	for _, state := range []Verification{VerificationUnverified, VerificationBlocked} {
		catalog.Entries[0].Verification = state
		r, err := DiscoverImports(t.Context(), catalog, store.Root(), src)
		if err != nil || len(r) != 1 {
			t.Fatal("preview", err)
		}
		if err := store.InstallImport(t.Context(), catalog, r[0], state == VerificationBlocked); !errors.Is(err, speech.ErrForbidden) {
			t.Fatal("policy bypass", err)
		}
	}
}
