package model

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// downloadTestFile is one file of a model manifest.
type downloadTestFile struct {
	name string
	data []byte
}

// downloadTestSHA256 returns the hex SHA-256 digest of b.
func downloadTestSHA256(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// downloadTestTarGz builds a gzipped tar archive that holds the given files.
func downloadTestTarGz(t *testing.T, files []downloadTestFile) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range files {
		hdr := &tar.Header{
			Name:     f.name,
			Mode:     0o600,
			Size:     int64(len(f.data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("cannot write the tar header of %q: %v", f.name, err)
		}
		if _, err := tw.Write(f.data); err != nil {
			t.Fatalf("cannot write the tar body of %q: %v", f.name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("cannot close the tar writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("cannot close the gzip writer: %v", err)
	}
	return buf.Bytes()
}

// downloadTestEntry builds a verified catalog entry for the given files.
//
// The archive digest covers archiveBytes and the file manifest covers the
// content of every model file.
func downloadTestEntry(t *testing.T, id, version, archiveURL string, archiveBytes []byte, files []downloadTestFile) Entry {
	t.Helper()
	manifest := make([]FileEntry, 0, len(files))
	for _, f := range files {
		manifest = append(manifest, FileEntry{
			RelativePath: f.name,
			Size:         int64(len(f.data)),
			SHA256:       downloadTestSHA256(f.data),
		})
	}
	return Entry{
		ID:             id,
		Version:        version,
		Provider:       "test",
		Task:           "asr",
		Format:         "onnx",
		Quantization:   "int8",
		Files:          manifest,
		Archive:        &Archive{URL: archiveURL, Size: int64(len(archiveBytes)), SHA256: downloadTestSHA256(archiveBytes)},
		License:        "Apache-2.0",
		LicenseURL:     "https://example.invalid/license",
		Redistribution: PermissionAllowed,
		CommercialUse:  PermissionAllowed,
		SourceURL:      "https://example.invalid/source",
		SourceCommit:   "v1",
		Capabilities:   []string{"asr"},
		NativeCompat:   []string{"darwin-amd64"},
		Verification:   VerificationVerified,
		VerifiedAt:     "2026-12-06T00:00:00Z",
		VerifiedBy:     "test",
		Evidence:       "evidence/G12-4.md",
	}
}

// downloadTestStore creates a store in a temporary directory.
func downloadTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewStore(StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("cannot create the store: %v", err)
	}
	return store
}

// downloadTestServer serves body over TLS and counts the requests.
func downloadTestServer(t *testing.T, body []byte) (*httptest.Server, *http.Client, *int64) {
	t.Helper()
	var requests int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&requests, 1)
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv, srv.Client(), &requests
}

// downloadTestLeftovers lists the files of the store root that belong to a
// download. A finished download must leave no temporary file behind.
func downloadTestLeftovers(t *testing.T, store *Store) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(store.Root(), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		base := d.Name()
		if strings.HasPrefix(base, ".download-") || strings.HasSuffix(base, ".partial") {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("cannot walk the store root: %v", err)
	}
	return found
}

// downloadTestAssertClean fails when the store root holds leftovers.
func downloadTestAssertClean(t *testing.T, store *Store) {
	t.Helper()
	if leftovers := downloadTestLeftovers(t, store); len(leftovers) > 0 {
		t.Fatalf("the download left %d temporary entries: %v", len(leftovers), leftovers)
	}
}

// TestDownloadPullInstallsArchive pulls a gzipped tar archive and checks that
// the model is installed and verified.
func TestDownloadPullInstallsArchive(t *testing.T) {
	model := []byte("model weights")
	archive := downloadTestTarGz(t, []downloadTestFile{{name: "model.onnx", data: model}})
	srv, client, requests := downloadTestServer(t, archive)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.tar.gz", archive,
		[]downloadTestFile{{name: "model.onnx", data: model}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	if err := downloader.Pull(context.Background(), entry); err != nil {
		t.Fatalf("the pull failed: %v", err)
	}
	if got := atomic.LoadInt64(requests); got != 1 {
		t.Fatalf("the server answered %d requests, want 1", got)
	}
	if err := store.Verify(context.Background(), entry); err != nil {
		t.Fatalf("the installed model does not verify: %v", err)
	}
	path, err := store.Path(entry, "model.onnx")
	if err != nil {
		t.Fatalf("the installed file is missing: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read the installed file: %v", err)
	}
	if !bytes.Equal(got, model) {
		t.Fatalf("the installed file holds %q, want %q", got, model)
	}
	downloadTestAssertClean(t, store)
}

// TestDownloadPullInstallsSingleFile pulls an artifact that is a single model
// file and not an archive, as the silero-vad entry of the catalog.
func TestDownloadPullInstallsSingleFile(t *testing.T) {
	model := []byte("single onnx model")
	srv, client, requests := downloadTestServer(t, model)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "silero-vad", "v5", srv.URL+"/silero_vad.onnx", model,
		[]downloadTestFile{{name: "silero_vad.onnx", data: model}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	if err := downloader.Pull(context.Background(), entry); err != nil {
		t.Fatalf("the pull failed: %v", err)
	}
	if got := atomic.LoadInt64(requests); got != 1 {
		t.Fatalf("the server answered %d requests, want 1", got)
	}
	if err := store.Verify(context.Background(), entry); err != nil {
		t.Fatalf("the installed model does not verify: %v", err)
	}
	path, err := store.Path(entry, "silero_vad.onnx")
	if err != nil {
		t.Fatalf("the installed file is missing: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("cannot read the installed file: %v", err)
	}
	if !bytes.Equal(got, model) {
		t.Fatalf("the installed file holds %q, want %q", got, model)
	}
	downloadTestAssertClean(t, store)
}

// TestDownloadPullInstallsSingleFileInSubdirectory pulls a single file model
// whose manifest path holds a subdirectory.
func TestDownloadPullInstallsSingleFileInSubdirectory(t *testing.T) {
	model := []byte("nested onnx model")
	srv, client, _ := downloadTestServer(t, model)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "silero-vad", "v5", srv.URL+"/silero_vad.onnx", model,
		[]downloadTestFile{{name: "model/silero_vad.onnx", data: model}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	if err := downloader.Pull(context.Background(), entry); err != nil {
		t.Fatalf("the pull failed: %v", err)
	}
	if err := store.Verify(context.Background(), entry); err != nil {
		t.Fatalf("the installed model does not verify: %v", err)
	}
	if _, err := store.Path(entry, "model/silero_vad.onnx"); err != nil {
		t.Fatalf("the installed file is missing: %v", err)
	}
	downloadTestAssertClean(t, store)
}

// TestDownloadPullRefusesUnverifiedEntry checks that the verification gate
// refuses the download before any request is sent.
func TestDownloadPullRefusesUnverifiedEntry(t *testing.T) {
	model := []byte("model")
	srv, client, requests := downloadTestServer(t, model)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", model,
		[]downloadTestFile{{name: "model.onnx", data: model}})
	entry.Verification = VerificationUnverified

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeForbidden {
		t.Fatalf("the pull returned %v, want a FORBIDDEN error", err)
	}
	if got := atomic.LoadInt64(requests); got != 0 {
		t.Fatalf("the server answered %d requests, want 0", got)
	}
}

// TestDownloadPullRefusesBlockedEntry checks that a blocked entry is refused.
func TestDownloadPullRefusesBlockedEntry(t *testing.T) {
	model := []byte("model")
	srv, client, requests := downloadTestServer(t, model)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", model,
		[]downloadTestFile{{name: "model.onnx", data: model}})
	entry.Verification = VerificationBlocked
	entry.BlockedReason = "the upstream artifact was withdrawn"

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeForbidden {
		t.Fatalf("the pull returned %v, want a FORBIDDEN error", err)
	}
	if got := atomic.LoadInt64(requests); got != 0 {
		t.Fatalf("the server answered %d requests, want 0", got)
	}
}

// TestDownloadPullRefusesNonHTTPScheme checks that only http and https are
// accepted.
func TestDownloadPullRefusesNonHTTPScheme(t *testing.T) {
	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", "ftp://example.invalid/model.onnx",
		[]byte("model"), []downloadTestFile{{name: "model.onnx", data: []byte("model")}})

	downloader, err := NewDownloader(DownloadOptions{Store: store})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the pull returned %v, want an INVALID_ARGUMENT error", err)
	}
	if !strings.Contains(err.Error(), "http") {
		t.Fatalf("the error %q does not name the accepted schemes", err)
	}
}

// TestDownloadPullRefusesPlaintextHTTPOutsideLoopback checks that a plain
// http url of a remote host is refused.
func TestDownloadPullRefusesPlaintextHTTPOutsideLoopback(t *testing.T) {
	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", "http://example.invalid/model.onnx",
		[]byte("model"), []downloadTestFile{{name: "model.onnx", data: []byte("model")}})

	downloader, err := NewDownloader(DownloadOptions{Store: store})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the pull returned %v, want an INVALID_ARGUMENT error", err)
	}
}

// TestDownloadAllowsLoopbackPlaintextHTTP checks that a plain http url of a
// loopback host is accepted. The catalog gate of Pull only accepts https, so
// the test drives the download without the gate.
func TestDownloadAllowsLoopbackPlaintextHTTP(t *testing.T) {
	model := []byte("model")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(model)
	}))
	defer srv.Close()

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", model,
		[]downloadTestFile{{name: "model.onnx", data: model}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	if err := downloader.pullUnchecked(context.Background(), entry); err != nil {
		t.Fatalf("the pull failed: %v", err)
	}
	if err := store.Verify(context.Background(), entry); err != nil {
		t.Fatalf("the installed model does not verify: %v", err)
	}
}

// TestDownloadRefusesChecksumMismatch checks that a wrong digest refuses the
// install and cleans the temporary files.
func TestDownloadRefusesChecksumMismatch(t *testing.T) {
	served := []byte("the wrong content")
	srv, client, _ := downloadTestServer(t, served)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", served,
		[]downloadTestFile{{name: "model.onnx", data: []byte("the expected content")}})
	entry.Archive.SHA256 = downloadTestSHA256([]byte("the expected content"))

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the pull returned %v, want an INVALID_ARGUMENT error", err)
	}
	if store.Exists(entry) {
		t.Fatal("the model was installed although the digest does not match")
	}
	downloadTestAssertClean(t, store)
}

// TestDownloadRefusesSizeMismatch checks that a wrong size refuses the
// install.
func TestDownloadRefusesSizeMismatch(t *testing.T) {
	served := []byte("short")
	srv, client, _ := downloadTestServer(t, served)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", served,
		[]downloadTestFile{{name: "model.onnx", data: []byte("short")}})
	entry.Archive.Size = 99

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the pull returned %v, want an INVALID_ARGUMENT error", err)
	}
	if store.Exists(entry) {
		t.Fatal("the model was installed although the size does not match")
	}
	downloadTestAssertClean(t, store)
}

// TestDownloadRefusesOversizedArtifact checks that the size limit refuses the
// download before the request is sent.
func TestDownloadRefusesOversizedArtifact(t *testing.T) {
	model := []byte("model")
	srv, client, requests := downloadTestServer(t, model)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", model,
		[]downloadTestFile{{name: "model.onnx", data: model}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client, Limits: DownloadLimits{MaxBytes: 1}})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("the pull returned %v, want a RESOURCE_EXHAUSTED error", err)
	}
	if got := atomic.LoadInt64(requests); got != 0 {
		t.Fatalf("the server answered %d requests, want 0", got)
	}
}

// TestDownloadMapsServerErrors checks the error code of a failing server.
func TestDownloadMapsServerErrors(t *testing.T) {
	cases := []struct {
		name   string
		status int
		want   speech.Code
	}{
		{name: "not found", status: http.StatusNotFound, want: speech.CodeInvalidArgument},
		{name: "server error", status: http.StatusInternalServerError, want: speech.CodeUnavailable},
		{name: "too many requests", status: http.StatusTooManyRequests, want: speech.CodeUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			store := downloadTestStore(t)
			entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", []byte("model"),
				[]downloadTestFile{{name: "model.onnx", data: []byte("model")}})

			downloader, err := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
			if err != nil {
				t.Fatalf("cannot create the downloader: %v", err)
			}
			err = downloader.Pull(context.Background(), entry)
			if speech.CodeOf(err) != tc.want {
				t.Fatalf("the pull returned %v, want the code %s", err, tc.want)
			}
			downloadTestAssertClean(t, store)
		})
	}
}

// TestDownloadCancelCleansUp checks that a cancelled download removes its
// temporary files and reports the cancellation.
func TestDownloadCancelCleansUp(t *testing.T) {
	body := []byte("model")
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-release
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	defer releaseFn()

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", body,
		[]downloadTestFile{{name: "model.onnx", data: body}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- downloader.Pull(ctx, entry) }()
	<-started
	cancel()
	err = <-errCh
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("the pull returned %v, want a CANCELED error", err)
	}
	if store.Exists(entry) {
		t.Fatal("the model was installed although the download was cancelled")
	}
	downloadTestAssertClean(t, store)
}

// TestDownloadConcurrentPullDownloadsOnce checks that concurrent pulls of the
// same model and version download the artifact only once.
func TestDownloadConcurrentPullDownloadsOnce(t *testing.T) {
	body := []byte("model")
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	var requests int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&requests, 1)
		once.Do(func() { close(started) })
		<-release
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	defer releaseFn()

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", body,
		[]downloadTestFile{{name: "model.onnx", data: body}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}

	const workers = 8
	var ready sync.WaitGroup
	ready.Add(workers)
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			ready.Done()
			errCh <- downloader.Pull(context.Background(), entry)
		}()
	}
	ready.Wait()
	<-started
	// The remaining workers join the running download while it is blocked.
	time.Sleep(200 * time.Millisecond)
	releaseFn()

	for i := 0; i < workers; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("the pull failed: %v", err)
		}
	}
	if got := atomic.LoadInt64(&requests); got != 1 {
		t.Fatalf("the server answered %d requests, want 1", got)
	}
	if err := store.Verify(context.Background(), entry); err != nil {
		t.Fatalf("the installed model does not verify: %v", err)
	}
}

// TestDownloadConcurrentPullSharesOneFailure checks that concurrent pulls
// that fail share the single request and the single error.
func TestDownloadConcurrentPullSharesOneFailure(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	var releaseOnce sync.Once
	releaseFn := func() { releaseOnce.Do(func() { close(release) }) }
	var requests int64
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&requests, 1)
		once.Do(func() { close(started) })
		<-release
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	defer releaseFn()

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", []byte("model"),
		[]downloadTestFile{{name: "model.onnx", data: []byte("model")}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}

	const workers = 8
	var ready sync.WaitGroup
	ready.Add(workers)
	errCh := make(chan error, workers)
	for i := 0; i < workers; i++ {
		go func() {
			ready.Done()
			errCh <- downloader.Pull(context.Background(), entry)
		}()
	}
	ready.Wait()
	<-started
	time.Sleep(200 * time.Millisecond)
	releaseFn()

	var first string
	for i := 0; i < workers; i++ {
		err := <-errCh
		if speech.CodeOf(err) != speech.CodeUnavailable {
			t.Fatalf("the pull returned %v, want an UNAVAILABLE error", err)
		}
		if i == 0 {
			first = err.Error()
			continue
		}
		if err.Error() != first {
			t.Fatalf("the pull returned the error %q, want the shared error %q", err, first)
		}
	}
	if got := atomic.LoadInt64(&requests); got != 1 {
		t.Fatalf("the server answered %d requests, want 1", got)
	}
}

// TestDownloadPullIsIdempotent checks that a second pull of an installed
// model does not download the artifact again.
func TestDownloadPullIsIdempotent(t *testing.T) {
	body := []byte("model")
	srv, client, requests := downloadTestServer(t, body)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", body,
		[]downloadTestFile{{name: "model.onnx", data: body}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := downloader.Pull(context.Background(), entry); err != nil {
			t.Fatalf("the pull %d failed: %v", i, err)
		}
	}
	if got := atomic.LoadInt64(requests); got != 1 {
		t.Fatalf("the server answered %d requests, want 1", got)
	}
}

// TestDownloadRefusesRedirectToPlaintextHTTP checks that a redirect from
// https to plain http is refused.
func TestDownloadRefusesRedirectToPlaintextHTTP(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("model"))
	}))
	defer plain.Close()

	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/model.onnx", http.StatusFound)
	}))
	defer srv.Close()

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", []byte("model"),
		[]downloadTestFile{{name: "model.onnx", data: []byte("model")}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: srv.Client()})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the pull returned %v, want an INVALID_ARGUMENT error", err)
	}
}

// TestDownloadRefusesTooManyRedirects checks that the redirect budget is
// enforced.
func TestDownloadRefusesTooManyRedirects(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/model.onnx", http.StatusFound)
	}))
	defer srv.Close()

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", []byte("model"),
		[]downloadTestFile{{name: "model.onnx", data: []byte("model")}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: srv.Client(), Limits: DownloadLimits{MaxRedirects: 2}})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	err = downloader.Pull(context.Background(), entry)
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("the pull returned %v, want an UNAVAILABLE error", err)
	}
}

// TestDownloadRefusesCanceledContextBeforeStart checks that a cancelled
// context is reported before any request is sent.
func TestDownloadRefusesCanceledContextBeforeStart(t *testing.T) {
	body := []byte("model")
	srv, client, requests := downloadTestServer(t, body)

	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "sensevoice", "v1", srv.URL+"/model.onnx", body,
		[]downloadTestFile{{name: "model.onnx", data: body}})

	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatalf("cannot create the downloader: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = downloader.Pull(ctx, entry)
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("the pull returned %v, want a CANCELED error", err)
	}
	if got := atomic.LoadInt64(requests); got != 0 {
		t.Fatalf("the server answered %d requests, want 0", got)
	}
}

// TestNewDownloaderRefusesMissingStore checks the argument validation.
func TestNewDownloaderRefusesMissingStore(t *testing.T) {
	if _, err := NewDownloader(DownloadOptions{}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("the constructor returned %v, want an INVALID_ARGUMENT error", err)
	}
}

func TestDownloadPullStripPrefix(t *testing.T) {
	model := []byte("model weights")
	archive := writeGzip(t, writeTar(t, []archiveEntry{{name: "pkg/", typeflag: tar.TypeDir}, {name: "pkg/model.onnx", body: string(model)}, {name: "pkg/export.py", body: "helper"}}))
	srv, client, _ := downloadTestServer(t, archive)
	store := downloadTestStore(t)
	entry := downloadTestEntry(t, "demo", "v1", srv.URL+"/model.tar.gz", archive, []downloadTestFile{{name: "model.onnx", data: model}})
	entry.Archive.StripPrefix = "pkg"
	entry.Archive.ExcludePaths = []string{"export.py"}
	downloader, err := NewDownloader(DownloadOptions{Store: store, Client: client})
	if err != nil {
		t.Fatal(err)
	}
	if err := downloader.Pull(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	if err := store.Verify(context.Background(), entry); err != nil {
		t.Fatal(err)
	}
	downloadTestAssertClean(t, store)
}
