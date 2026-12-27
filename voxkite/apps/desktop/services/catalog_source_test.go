package services

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/wake"
)

const testCatalogURL = "https://example.com/updates.json"

// The production URL checks run unchanged. Only the test transport dials a
// loopback TLS server, using its private test CA and example.com certificate.
type catalogFixture struct {
	mu           sync.Mutex
	cfg          RuntimeConfig
	key          string
	signer       ed25519.PrivateKey
	transport    http.RoundTripper
	data, sig    []byte
	status, hits int
	entry        model.Entry
}

func catalogSourceEntry(id, version string) model.Entry {
	return model.Entry{
		ID: id, Version: version, Task: "asr", Provider: "test", Quantization: "int8", Format: "onnx",
		License: "sample terms", LicenseURL: "https://example.invalid/license", SourceURL: "https://example.invalid/upstream", SourceCommit: "test-1",
		Evidence: "offline fixture", VerifiedAt: "2026-01-01T00:00:00Z", VerifiedBy: "test", Verification: model.VerificationVerified,
		NativeCompat: []string{"offline"}, Capabilities: []string{"asr"},
		Files:          []model.FileEntry{{RelativePath: "weights.onnx", Size: 7, SHA256: strings.Repeat("a", 64)}},
		Archive:        &model.Archive{URL: "https://example.invalid/remote", Size: 7, SHA256: strings.Repeat("b", 64)},
		Redistribution: model.PermissionAllowed, CommercialUse: model.PermissionAllowed,
	}
}

func newCatalogFixture(t *testing.T) *catalogFixture {
	t.Helper()
	t.Setenv("VOXKITE_CATALOG_UPDATE_FILE", "")
	t.Setenv("VOXKITE_CATALOG_UPDATE_PUBLIC_KEY", "")
	dir := t.TempDir()
	catalogPath := filepath.Join(dir, "base-catalog.json")
	base, err := json.Marshal(model.Catalog{SchemaVersion: 1, Entries: []model.Entry{catalogSourceEntry("local-speech", "v9")}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalogPath, base, 0600); err != nil {
		t.Fatal(err)
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &catalogFixture{
		cfg:    RuntimeConfig{CatalogPath: catalogPath, DataDir: dir, ModelCacheDir: filepath.Join(dir, "models"), VoxkiteConfigDir: filepath.Join(dir, "config")},
		key:    hex.EncodeToString(public),
		signer: private,
		entry:  catalogSourceEntry("signed-extra", "v1"),
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.hits++
		if r.Method != http.MethodGet || r.Host != "example.com" || r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if f.status != 0 {
			w.Header().Set("Location", testCatalogURL)
			w.WriteHeader(f.status)
			return
		}
		switch r.URL.Path {
		case "/updates.json":
			_, _ = w.Write(f.data)
		case "/updates.json.sig":
			_, _ = w.Write(f.sig)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	tr := srv.Client().Transport.(*http.Transport).Clone()
	tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	f.transport = tr
	t.Cleanup(tr.CloseIdleConnections)
	return f
}

func (f *catalogFixture) open() *ModelService {
	rt := newRuntimeService(f.cfg, f.key)
	rt.catalog.transport = f.transport
	return NewModelService(ModelServiceOptions{Runtime: rt})
}
func (f *catalogFixture) publish(t *testing.T, entries ...model.Entry) {
	t.Helper()
	data, err := json.Marshal(model.Catalog{SchemaVersion: 1, Entries: append([]model.Entry{}, entries...)})
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.status = 0
	f.data = data
	f.sig = []byte(hex.EncodeToString(ed25519.Sign(f.signer, data)) + "\n")
}
func (f *catalogFixture) requests() int { f.mu.Lock(); defer f.mu.Unlock(); return f.hits }

func TestCatalogSourceManualOnly(t *testing.T) {
	f := newCatalogFixture(t)
	s := f.open()
	initial, err := s.GetCatalogSource()
	if err != nil || initial.URL != defaultCatalogURL || !strings.HasPrefix(initial.URL, "https://") || initial.Pending != 0 {
		t.Fatalf("initial %+v %v", initial, err)
	}
	key, err := hex.DecodeString(catalogPublisherKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		t.Fatal("invalid publisher pin")
	}
	for _, invalid := range []string{"http://example.com/test.json", "https://example.com/", "https://example.com/test.json?key=x", "https://example.com/test.json#extra", "https://user@example.com/catalog.json", "https://localhost/catalog.json", "https://127.0.0.1/catalog.json", "https://[::1]/catalog.json", "https://192.168.1.1/catalog.json"} {
		if _, err := s.SaveCatalogSource(invalid); err == nil {
			t.Fatalf("accepted invalid address %s", invalid)
		}
	}
	if _, err := s.SaveCatalogSource(testCatalogURL); err != nil {
		t.Fatal(err)
	}
	s = f.open()
	if state, err := s.GetCatalogSource(); err != nil || state.URL != testCatalogURL || f.requests() != 0 {
		t.Fatalf("save triggered a fetch or was lost: %+v %v", state, err)
	}
	f.publish(t)
	out, err := s.RefreshCatalog(t.Context())
	if err != nil || out.Added != 0 || out.Pending != 0 || f.requests() != 2 {
		t.Fatalf("empty update: %+v %v", out, err)
	}
	if got := f.open().catalogPath; got != f.cfg.CatalogPath {
		t.Fatalf("empty update changed catalog %s", got)
	}
	if state, err := s.SaveCatalogSource(""); err != nil || state.URL != initial.URL || f.requests() != 2 {
		t.Fatalf("restore default: %+v %v", state, err)
	}
}

func TestCatalogSourceCumulativeAndLastGood(t *testing.T) {
	f := newCatalogFixture(t)
	s := f.open()
	if _, err := s.SaveCatalogSource(testCatalogURL); err != nil {
		t.Fatal(err)
	}
	f.publish(t, f.entry)
	check := func(s *ModelService, added, pending int) {
		t.Helper()
		state, err := s.RefreshCatalog(t.Context())
		if err != nil || state.Added != added || state.Pending != pending {
			t.Fatalf("state %+v, %v; want added=%d pending=%d", state, err, added, pending)
		}
	}
	check(s, 1, 1)
	if _, ok := s.installer.loadCatalogMeta()[f.entry.ID]; ok {
		t.Fatal("refresh changed active snapshot")
	}
	check(s, 0, 1)
	prior := f.open()
	if _, ok := prior.installer.loadCatalogMeta()[f.entry.ID]; !ok {
		t.Fatal("restart ignored signed overlay")
	}
	check(prior, 0, 0)
	if _, err := os.Stat(f.cfg.ModelCacheDir); !os.IsNotExist(err) {
		t.Fatal("refresh touched model files")
	}
	unchanged := func() {
		t.Helper()
		if _, err := prior.RefreshCatalog(t.Context()); err == nil {
			t.Fatal("bad update accepted")
		}
		if p := f.open().catalogPath; p != prior.catalogPath {
			t.Fatalf("last good lost: %s", p)
		}
	}
	f.mu.Lock()
	f.sig = []byte("invalid")
	f.mu.Unlock()
	unchanged()
	f.publish(t)
	unchanged()
	changed := f.entry
	changed.Version = "v10"
	f.publish(t, changed)
	unchanged()
	other := f.entry
	other.ID = "extra-two"
	other.CommercialUse = model.PermissionUnknown
	f.publish(t, f.entry, other)
	unchanged()
	f.mu.Lock()
	f.status = http.StatusFound
	f.mu.Unlock()
	before := f.requests()
	unchanged()
	if f.requests() != before+1 {
		t.Fatal("followed redirect")
	}
	f.mu.Lock()
	f.status = 0
	f.data = bytes.Repeat([]byte(" "), model.MaxCatalogUpdateBytes+1)
	f.mu.Unlock()
	unchanged()
	f.publish(t, f.entry)
	f.mu.Lock()
	f.sig = bytes.Repeat([]byte(" "), model.MaxCatalogSignatureBytes+1)
	f.mu.Unlock()
	unchanged()
	other.CommercialUse = model.PermissionAllowed
	f.publish(t, f.entry, other)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := prior.RefreshCatalog(ctx); err == nil {
		t.Fatal("canceled refresh succeeded")
	}
	check(prior, 1, 1)
	next := f.open()
	for _, id := range []string{"local-speech", f.entry.ID, other.ID} {
		if _, ok := next.installer.loadCatalogMeta()[id]; !ok {
			t.Fatalf("missing %s", id)
		}
	}
	check(next, 0, 0)
	f.publish(t, f.entry)
	if _, err := next.RefreshCatalog(t.Context()); err != errCatalogRollback {
		t.Fatalf("rollback removing prior addition: %v", err)
	}
	if got := f.open().catalogPath; got != next.catalogPath {
		t.Fatal("rollback replaced last good snapshot")
	}
}

func TestCatalogSourceRejectsMainlineOnlyFields(t *testing.T) {
	f := newCatalogFixture(t)
	s := f.open()
	if _, err := s.SaveCatalogSource(testCatalogURL); err != nil {
		t.Fatal(err)
	}
	f.publish(t, f.entry)
	if _, err := s.RefreshCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	prior := f.open()
	injected := f.entry
	injected.ID = "signed-previous"
	injected.PreviousManifestSHA256 = strings.Repeat("c", 64)
	f.publish(t, f.entry, injected)
	if _, err := prior.RefreshCatalog(t.Context()); err != errCatalogInvalid {
		t.Fatalf("previous_manifest_sha256 injection: %v", err)
	}
	spoof := f.entry
	spoof.ID = wake.ModelID
	f.publish(t, f.entry, spoof)
	if _, err := prior.RefreshCatalog(t.Context()); err != errCatalogInvalid {
		t.Fatalf("wake model ID impersonation: %v", err)
	}
	reopened := f.open()
	if reopened.catalogPath != prior.catalogPath {
		t.Fatal("rejected update replaced last good snapshot")
	}
	meta := reopened.installer.loadCatalogMeta()
	for _, id := range []string{injected.ID, spoof.ID} {
		if _, ok := meta[id]; ok {
			t.Fatalf("rejected entry %q became active", id)
		}
	}
}

func TestCatalogSourceRealManagedRestart(t *testing.T) {
	f := newCatalogFixture(t)
	bin, worker, catalog := buildRealVoxkiteBinary(t)
	f.cfg.VoxkiteBinary, f.cfg.WorkerBinary, f.cfg.CatalogPath = bin, worker, catalog
	port, err := allocateLoopbackPort()
	if err != nil {
		t.Fatal(err)
	}
	f.cfg.ExternalPort = port
	f.publish(t, f.entry)
	s := f.open()
	if _, err := s.SaveCatalogSource(testCatalogURL); err != nil {
		t.Fatal(err)
	}
	first, err := s.runtime.StartManaged(false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.runtime.ShutdownUI(true) })
	state, err := s.RefreshCatalog(t.Context())
	if err != nil || state.Pending != 1 || s.runtime.currentSnapshot().PID != first.PID {
		t.Fatalf("interrupted active daemon: %+v %v", state, err)
	}
	// A surviving daemon does not take a new catalog just because the UI closed.
	reopened := f.open()
	if _, err := reopened.runtime.Connect(); err != nil {
		t.Fatal(err)
	}
	if reopened.runtime.managedCatalogPath != s.runtime.cfg.CatalogPath {
		t.Fatalf("discovered daemon catalog path %q, want %q", reopened.runtime.managedCatalogPath, s.runtime.cfg.CatalogPath)
	}
	state, err = reopened.GetCatalogSource()
	if err != nil || !state.RestartService {
		t.Fatalf("old daemon not detected %+v, %v", state, err)
	}
	reopened.runtime.ShutdownUI(false)
	if _, err := s.runtime.StopManaged(); err != nil {
		t.Fatal(err)
	}
	after := f.open()
	if _, err := after.runtime.StartManaged(false); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { after.runtime.ShutdownUI(true) })
	models, err := after.ListCatalog(true)
	if err != nil {
		t.Fatal(err)
	}
	state, err = after.GetCatalogSource()
	if err != nil || state.Pending != 0 || state.RestartService || f.requests() != 2 {
		t.Fatalf("post-restart %+v %v", state, err)
	}
	for _, item := range models {
		if item.ID == f.entry.ID && item.Version == f.entry.Version && !item.InstalledOnDisk && !item.DefaultForAbility && !item.ApprovedForBasic {
			return
		}
	}
	t.Fatal("advanced catalog did not show the signed, uninstalled model")
}

// Opt-in only: fetch the public signed catalog and its detached signature.
// Never contacts model hosts or starts a daemon; all state lives in t.TempDir().
func TestCatalogSourcePublisherSmoke(t *testing.T) {
	if os.Getenv("VOXKITE_TEST_CATALOG_PUBLISHER") != "1" {
		t.Skip("public catalog smoke is opt-in")
	}
	t.Setenv("VOXKITE_CATALOG_UPDATE_FILE", "")
	t.Setenv("VOXKITE_CATALOG_UPDATE_PUBLIC_KEY", "")
	root := t.TempDir()
	cfg := RuntimeConfig{DataDir: root, CatalogPath: filepath.Join("..", "..", "..", "models", "catalog.json"), ModelCacheDir: filepath.Join(root, "cache"), VoxkiteConfigDir: filepath.Join(root, "config")}
	s := NewModelService(ModelServiceOptions{Runtime: NewRuntimeService(cfg)})
	out, err := s.RefreshCatalog(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if out.URL != defaultCatalogURL || out.Added != out.Pending {
		t.Fatalf("unexpected source state %+v", out)
	}
	next := NewModelService(ModelServiceOptions{Runtime: NewRuntimeService(cfg)})
	state, err := next.GetCatalogSource()
	if err != nil || state.Active != out.Added || state.CacheRejected {
		t.Fatalf("reopen %+v, %v", state, err)
	}
	t.Logf("verified signed catalog at compiled source: added=%d, pending=%d, active after reopen=%d", out.Added, out.Pending, state.Active)
}

func TestCatalogSourceReverifyCacheAndOfflinePolicy(t *testing.T) {
	f := newCatalogFixture(t)
	s := f.open()
	if _, err := s.SaveCatalogSource(testCatalogURL); err != nil {
		t.Fatal(err)
	}
	f.publish(t, f.entry)
	if _, err := s.RefreshCatalog(t.Context()); err != nil {
		t.Fatal(err)
	}
	active := f.open()
	if active.catalogPath == f.cfg.CatalogPath {
		t.Fatal("no overlay applied")
	}
	// A different signing key cannot grant the new source trust.
	_, alternative, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.sig = []byte(hex.EncodeToString(ed25519.Sign(alternative, f.data)))
	f.mu.Unlock()
	if _, err := active.RefreshCatalog(t.Context()); err != errCatalogInvalid {
		t.Fatalf("wrong publisher: %v", err)
	}
	if f.open().catalogPath != active.catalogPath {
		t.Fatal("failed fetch lost the prior snapshot")
	}
	// Cache damage cannot grant trust to a previously generated effective JSON.
	if err := os.WriteFile(filepath.Join(f.cfg.DataDir, "catalog-updates", "current.json"), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	recovered := f.open()
	state, err := recovered.GetCatalogSource()
	if err != nil || !state.CacheRejected || recovered.catalogPath != f.cfg.CatalogPath {
		t.Fatalf("bad local cache %+v %v", state, err)
	}
	f.publish(t, f.entry)
	if state, err = recovered.RefreshCatalog(t.Context()); err != nil || state.CacheRejected || state.Pending != 1 {
		t.Fatalf("repair: %+v %v", state, err)
	}
	if f.open().catalogPath != active.catalogPath {
		t.Fatal("cache failed to recover")
	}
	requests := f.requests()
	t.Setenv("VOXKITE_CATALOG_UPDATE_FILE", filepath.Join(f.cfg.DataDir, "offline.json"))
	manual := f.open()
	state, err = manual.GetCatalogSource()
	if err != nil || !state.Manual || manual.catalogPath != f.cfg.CatalogPath {
		t.Fatalf("override: %+v %v", state, err)
	}
	if _, err := manual.RefreshCatalog(t.Context()); err != errCatalogManual || f.requests() != requests {
		t.Fatal("offline override fetched remote catalog")
	}
}
