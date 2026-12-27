package services

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
)

func desktopImportService(t *testing.T, verification model.Verification) (*ModelService, model.Entry, string) {
	t.Helper()
	root := t.TempDir()
	inbox := filepath.Join(root, "store", "imports")
	if err := os.MkdirAll(inbox, 0700); err != nil {
		t.Fatal(err)
	}
	raw := []byte("test local model")
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	if err := tw.WriteHeader(&tar.Header{Name: "weights.onnx", Size: int64(len(raw)), Mode: 0600}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	e := model.Entry{ID: "local-speech", Version: "v9", Task: "asr", Provider: "test", Quantization: "int8", Format: "onnx",
		License: "sample terms", LicenseURL: "https://example.invalid/license", SourceURL: "https://example.invalid/upstream", SourceCommit: "test-1",
		Evidence: "offline fixture", VerifiedAt: "2026-01-01T00:00:00Z", VerifiedBy: "test", Verification: verification,
		NativeCompat: []string{"offline"}, Capabilities: []string{"asr"}, Files: []model.FileEntry{{RelativePath: "weights.onnx", Size: int64(len(raw)), SHA256: fmt.Sprintf("%x", sha256.Sum256(raw))}},
		Archive: &model.Archive{URL: "https://example.invalid/remote", Size: int64(b.Len()), SHA256: fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))}}
	if verification == model.VerificationBlocked {
		e.BlockedReason = "test"
	}
	catalog := filepath.Join(root, "catalog.json")
	data, err := json.Marshal(model.Catalog{SchemaVersion: 1, Entries: []model.Entry{e}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalog, data, 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(inbox, "renamed.tar")
	if err := os.WriteFile(source, b.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	svc := NewModelService(ModelServiceOptions{CatalogPath: catalog, ModelCacheDir: filepath.Join(root, "store"), ImportPicker: func() (string, error) { return source, nil }})
	return svc, e, source
}

func TestModelImportPreviewInstallAndRescan(t *testing.T) {
	svc, e, source := desktopImportService(t, model.VerificationVerified)
	ctx := t.Context()
	if _, err := svc.PreviewImports(ctx, source); err == nil {
		t.Fatal("arbitrary UI path accepted")
	}
	p, err := svc.PreviewImports(ctx, "inbox")
	if err != nil || p.Location != filepath.Dir(source) || len(p.Items) != 1 {
		t.Fatalf("preview %+v: %v", p, err)
	}
	row := p.Items[0]
	if row.ID != e.ID || !row.Allowed || row.Installed || row.License != e.License || !row.CommercialWarning {
		t.Fatalf("incorrect UI item: %+v", row)
	}
	if err := svc.ImportModel(ctx, row.Token, false); err == nil {
		t.Fatal("installed without consent")
	}
	if _, err := os.Stat(filepath.Join(svc.effectiveCacheDir(), e.ID)); !os.IsNotExist(err) {
		t.Fatal("preview wrote model store")
	}
	p, err = svc.PreviewImports(ctx, "choose")
	if err != nil || p.Location != source || len(p.Items) != 1 {
		t.Fatalf("choose %+v: %v", p, err)
	}
	if err := svc.ImportModel(ctx, row.Token, true); err == nil {
		t.Fatal("stale token accepted")
	}
	if err := svc.ImportModel(ctx, p.Items[0].Token, true); err != nil {
		t.Fatal(err)
	}
	store, err := model.NewStore(model.StoreOptions{Root: svc.effectiveCacheDir()})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Verify(ctx, e); err != nil {
		t.Fatal(err)
	}
	p, err = svc.PreviewImports(ctx, "rescan")
	if err != nil || p.Location != source || len(p.Items) != 1 || !p.Items[0].Installed {
		t.Fatalf("rescan %+v: %v", p, err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatal("source changed", err)
	}
}

func TestModelImportPolicyAndInvalidation(t *testing.T) {
	for _, test := range []struct {
		name         string
		verification model.Verification
		ownership    Ownership
		allow, ok    bool
	}{
		{"unverified", model.VerificationUnverified, OwnershipManaged, false, false},
		{"managed-experiment", model.VerificationUnverified, OwnershipManaged, true, true},
		{"blocked", model.VerificationBlocked, OwnershipManaged, true, false},
		{"external", model.VerificationVerified, OwnershipExternal, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			svc, _, _ := desktopImportService(t, test.verification)
			svc.runtime = &RuntimeService{allowLocalUnverified: test.allow, snapshot: RuntimeSnapshot{Ownership: test.ownership}}
			p, err := svc.PreviewImports(t.Context(), "inbox")
			if err != nil || len(p.Items) != 1 || p.Items[0].Allowed != test.ok {
				t.Fatalf("preview %+v: %v", p, err)
			}
			if err := svc.ImportModel(t.Context(), p.Items[0].Token, true); (err == nil) != test.ok {
				t.Fatalf("install: %v", err)
			}
		})
	}
	svc, _, source := desktopImportService(t, model.VerificationVerified)
	p, err := svc.PreviewImports(t.Context(), "choose")
	if err != nil || len(p.Items) != 1 {
		t.Fatal(err)
	}
	if err := os.WriteFile(source, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportModel(t.Context(), p.Items[0].Token, true); err == nil {
		t.Fatal("changed archive installed")
	}
	p, err = svc.PreviewImports(t.Context(), "rescan")
	if err != nil || len(p.Items) != 0 {
		t.Fatalf("unknown file shown as a model: %+v, %v", p, err)
	}
}

// This uses a real managed daemon and a temporary catalog with synthetic data.
// No native weight load or model download is requested.
func TestModelImportManagedInventory(t *testing.T) {
	fixture, e, _ := desktopImportService(t, model.VerificationVerified)
	bin, worker, catalogPath := buildRealVoxkiteBinary(t)
	catalog, err := model.Load(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Entries = append(catalog.Entries, e)
	data, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fixture.catalogPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	port, err := allocateLoopbackPort()
	if err != nil {
		t.Fatal(err)
	}
	tmp := t.TempDir()
	rt := NewRuntimeService(RuntimeConfig{ExternalPort: port, DataDir: filepath.Join(tmp, "desktop"), VoxkiteConfigDir: filepath.Join(tmp, "cfg"),
		VoxkiteBinary: bin, WorkerBinary: worker, CatalogPath: fixture.catalogPath, ModelCacheDir: fixture.modelCacheDir})
	if _, err := rt.StartManaged(false); err != nil {
		t.Fatal(err)
	}
	defer rt.ShutdownUI(true)
	s := NewModelService(ModelServiceOptions{Runtime: rt})
	check := func(want bool) {
		t.Helper()
		list, err := s.ListCatalog(true)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range list {
			if m.ID != e.ID {
				continue
			}
			if m.InstalledOnDisk != want || isLoadedState(m.State) || want && m.State != "INSTALLED" {
				t.Fatalf("installed=%v state=%s want installed=%v", m.InstalledOnDisk, m.State, want)
			}
			return
		}
		t.Fatal("missing catalog row")
	}
	p, err := s.PreviewImports(t.Context(), "inbox")
	if err != nil || len(p.Items) != 1 {
		t.Fatalf("preview %+v %v", p, err)
	}
	check(false)
	if err := s.ImportModel(t.Context(), p.Items[0].Token, true); err != nil {
		t.Fatal(err)
	}
	check(true)
}

func TestModelImportExplicitInboxAndCacheChange(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "my-models")
	var opened string
	svc := NewModelService(ModelServiceOptions{ModelCacheDir: cache, OpenInbox: func(path string) error { opened = path; return nil }})
	p, err := svc.PreviewImports(t.Context(), "inbox")
	if err != nil || len(p.Items) != 0 || p.Location != filepath.Join(cache, "imports") {
		t.Fatalf("empty inbox: %+v %v", p, err)
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("scan created inbox without explicit request")
	}
	if err := svc.OpenImportInbox(); err != nil || opened != p.Location {
		t.Fatalf("open %q: %v", opened, err)
	}
	if info, err := os.Stat(opened); err != nil || !info.IsDir() {
		t.Fatal("inbox not created")
	}
	svc, _, _ = desktopImportService(t, model.VerificationVerified)
	p, err = svc.PreviewImports(t.Context(), "inbox")
	if err != nil || len(p.Items) != 1 {
		t.Fatal(err)
	}
	if _, err = svc.SetModelDirectory(cache); err != nil {
		t.Fatal(err)
	}
	if err := svc.ImportModel(t.Context(), p.Items[0].Token, true); err == nil {
		t.Fatal("stale approval after cache change")
	}
}

func TestModelImportRejectsWakeModelAndDirectoryRace(t *testing.T) {
	// 唤醒模型由桌面语音控制单独管理，不能经本地导入入口覆盖。
	svc, e, _ := desktopImportService(t, model.VerificationVerified)
	svc.dictation = &DictationService{}
	e.ID = "kws-zipformer-zh-en-int8"
	if svc.importAllowed(e) {
		t.Fatal("wake model should not be importable via local model import")
	}

	// 导入会话持锁期间切换目录必须返回 BUSY，避免竞态。
	svc.imports.mu.Lock()
	_, err := svc.SetModelDirectory(t.TempDir())
	svc.imports.mu.Unlock()
	if err == nil {
		t.Fatal("expected BUSY when changing directory during active import")
	}
}
