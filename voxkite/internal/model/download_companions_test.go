package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestDownloadCompanions(t *testing.T) {
	model, license := []byte("model bytes"), []byte("license bytes")
	var requests atomic.Int32
	var mode atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if mode.Load() == 3 {
			select {
			case <-time.After(150 * time.Millisecond):
			case <-r.Context().Done():
				return
			}
		}
		if r.URL.Path == "/model" {
			_, _ = w.Write(model)
			return
		}
		switch mode.Load() {
		case 1:
			_, _ = w.Write([]byte("wrong content"))
		case 2:
			<-r.Context().Done()
		default:
			_, _ = w.Write(license)
		}
	}))
	defer srv.Close()
	newEntry := func(t *testing.T) Entry {
		e := downloadTestEntry(t, "companion", "v1", srv.URL+"/model", model, []downloadTestFile{{"weights/model", model}, {"docs/LICENSE", license}})
		raw := fmt.Sprintf(`{"url":%q,"size":%d,"sha256":%q,"companions":[{"relative_path":"docs/LICENSE","url":%q}]}`, e.Archive.URL, e.Archive.Size, e.Archive.SHA256, srv.URL+"/license")
		if err := json.Unmarshal([]byte(raw), e.Archive); err != nil {
			t.Fatal(err)
		}
		return e
	}
	t.Run("install and old marker", func(t *testing.T) {
		requests.Store(0)
		store := downloadTestStore(t)
		e := newEntry(t)
		d, _ := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
		if err := d.Pull(context.Background(), e); err != nil {
			t.Fatal(err)
		}
		if err := store.Verify(context.Background(), e); err != nil {
			t.Fatal(err)
		}
		if err := d.Pull(context.Background(), e); err != nil {
			t.Fatal(err)
		}
		if requests.Load() != 2 {
			t.Fatalf("requests: %d", requests.Load())
		}
		downloadTestAssertClean(t, store)
	})
	t.Run("total limit", func(t *testing.T) {
		requests.Store(0)
		store := downloadTestStore(t)
		e := newEntry(t)
		d, _ := NewDownloader(DownloadOptions{Store: store, Client: srv.Client(), Limits: DownloadLimits{MaxBytes: int64(len(model) + len(license) - 1)}})
		if err := d.Pull(context.Background(), e); speech.CodeOf(err) != speech.CodeResourceExhausted {
			t.Fatalf("got %v", err)
		}
		if requests.Load() != 0 || store.Exists(e) {
			t.Fatal("requested or installed")
		}
	})
	t.Run("invalid mapping", func(t *testing.T) {
		for _, comps := range []string{`[]`, `[{"relative_path":"docs/LICENSE","url":"https://example.com/a"},{"relative_path":"docs/LICENSE","url":"https://example.com/b"}]`, `[{"relative_path":"../LICENSE","url":"https://example.com/a"}]`, `[{"relative_path":"docs/LICENSE","url":"http://example.com/a"}]`} {
			e := newEntry(t)
			raw := fmt.Sprintf(`{"url":%q,"size":%d,"sha256":%q,"companions":%s}`, e.Archive.URL, e.Archive.Size, e.Archive.SHA256, comps)
			if err := json.Unmarshal([]byte(raw), e.Archive); err != nil {
				t.Fatal(err)
			}
			store := downloadTestStore(t)
			d, _ := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
			requests.Store(0)
			if err := d.Pull(context.Background(), e); err == nil {
				t.Fatalf("accepted %s", comps)
			}
			if requests.Load() != 0 || store.Exists(e) {
				t.Fatalf("requested or installed for %s", comps)
			}
		}
	})
	t.Run("later checksum failure", func(t *testing.T) {
		mode.Store(1)
		requests.Store(0)
		defer mode.Store(0)
		store := downloadTestStore(t)
		e := newEntry(t)
		d, _ := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
		if err := d.Pull(context.Background(), e); err == nil {
			t.Fatal("accepted corrupt license")
		}
		if store.Exists(e) || requests.Load() != 2 {
			t.Fatalf("installed or companion not fetched, requests=%d", requests.Load())
		}
		downloadTestAssertClean(t, store)
	})
	t.Run("cancel companion", func(t *testing.T) {
		mode.Store(2)
		defer mode.Store(0)
		store := downloadTestStore(t)
		e := newEntry(t)
		d, _ := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		if err := d.Pull(ctx, e); speech.CodeOf(err) != speech.CodeDeadlineExceeded {
			t.Fatalf("got %v", err)
		}
		if store.Exists(e) {
			t.Fatal("installed")
		}
		downloadTestAssertClean(t, store)
	})
	t.Run("whole download timeout", func(t *testing.T) {
		mode.Store(3)
		defer mode.Store(0)
		store := downloadTestStore(t)
		e := newEntry(t)
		d, _ := NewDownloader(DownloadOptions{Store: store, Client: srv.Client(), Limits: DownloadLimits{Timeout: 250 * time.Millisecond}})
		if err := d.Pull(context.Background(), e); speech.CodeOf(err) != speech.CodeDeadlineExceeded {
			t.Fatalf("got %v", err)
		}
		if store.Exists(e) {
			t.Fatal("installed")
		}
		downloadTestAssertClean(t, store)
	})
	t.Run("ambiguous primary", func(t *testing.T) {
		store := downloadTestStore(t)
		e := newEntry(t)
		e.Files = append(e.Files, FileEntry{RelativePath: "duplicate", Size: int64(len(model)), SHA256: downloadTestSHA256(model)})
		d, _ := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
		requests.Store(0)
		if err := d.Pull(context.Background(), e); err == nil || requests.Load() != 0 {
			t.Fatalf("ambiguous mapping accepted: %v", err)
		}
	})
	t.Run("existing directory import", func(t *testing.T) {
		store := downloadTestStore(t)
		e := newEntry(t)
		src := t.TempDir()
		for _, f := range e.Files {
			p := filepath.Join(src, filepath.FromSlash(f.RelativePath))
			if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
				t.Fatal(err)
			}
			b := model
			if f.RelativePath == "docs/LICENSE" {
				b = license
			}
			if err := os.WriteFile(p, b, 0600); err != nil {
				t.Fatal(err)
			}
		}
		old := e
		archive := *e.Archive
		archive.Companions = nil
		old.Archive = &archive
		if err := store.Import(context.Background(), old, src); err != nil {
			t.Fatal(err)
		}
		requests.Store(0)
		d, _ := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
		if err := d.Pull(context.Background(), e); err != nil {
			t.Fatal(err)
		}
		if requests.Load() != 0 {
			t.Fatal("downloaded existing install")
		}
	})
}

func TestDownloadCompanionRedirectDowngrade(t *testing.T) {
	model, license := []byte("model"), []byte("license")
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("insecure redirect followed") }))
	defer plain.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/model" {
			_, _ = w.Write(model)
			return
		}
		http.Redirect(w, r, plain.URL, http.StatusFound)
	}))
	defer srv.Close()
	e := downloadTestEntry(t, "companion", "v1", srv.URL+"/model", model, []downloadTestFile{{"model", model}, {"LICENSE", license}})
	e.Archive.Companions = []Companion{{RelativePath: "LICENSE", URL: srv.URL + "/license"}}
	client := srv.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return nil }
	store := downloadTestStore(t)
	d, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Pull(context.Background(), e); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("got %v", err)
	}
	if store.Exists(e) {
		t.Fatal("installed")
	}
	downloadTestAssertClean(t, store)
}

func TestCatalogRejectsInvalidCompanion(t *testing.T) {
	e := downloadTestEntry(t, "companion", "v1", "https://example.com/model", []byte("model"), []downloadTestFile{{"model", []byte("model")}, {"LICENSE", []byte("license")}})
	for _, c := range [][]Companion{
		{{RelativePath: "../LICENSE", URL: "https://example.com/license"}},
		{{RelativePath: "missing", URL: "https://example.com/license"}},
		{{RelativePath: "LICENSE", URL: "http://example.com/license"}},
		{{RelativePath: "LICENSE", URL: "https://example.com/license"}, {RelativePath: "LICENSE", URL: "https://example.com/license"}},
	} {
		e.Archive.Companions = c
		if err := (&Catalog{Entries: []Entry{e}}).catalogValidate(); err == nil {
			t.Fatalf("accepted %#v", c)
		}
	}
}
