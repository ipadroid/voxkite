//go:build darwin

package services

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/internal/wake"
)

func newWakeCatalog(t *testing.T) (*ModelService, *DictationService) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Method != "GET" {
			t.Errorf("unexpected daemon operation: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"models": []any{}}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(srv.Close)
	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "test-inference", Admin: "test-admin"})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeService(RuntimeConfig{ModelCacheDir: t.TempDir()})
	pref := NewPreferenceService(mgr, &fakePermissionChecker{})
	d := NewDictationService(NewSpeechService(rt, nil), nil, pref, platform.Adapter{})
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	installer := NewModelInstaller(ModelInstallerOptions{ClientProvider: func() (*RuntimeClient, error) { return client, nil }})
	svc := NewModelService(ModelServiceOptions{Runtime: rt, Preferences: pref, Installer: installer, Wake: d})
	return svc, d
}

func TestModelServiceWakeLocalCatalog(t *testing.T) {
	s, d := newWakeCatalog(t)
	for _, advanced := range []bool{false, true} {
		items, err := s.ListCatalog(advanced)
		if err != nil || len(items) != 1 {
			t.Fatalf("catalog: %v %v", items, err)
		}
		m := items[0]
		if m.ID != wake.ModelID || m.AbilityGroup != AbilityKWS || m.Task != "kws" || m.Integrity != "missing" || m.State != "ABSENT" || m.CanLoad || m.CanDelete || m.CanUnload || m.AutoLoad || !m.Downloadable {
			t.Fatalf("missing entry: %+v", m)
		}
	}
	if _, err := s.LoadModel(wake.ModelID); err == nil {
		t.Fatal("generic load would bypass consent")
	}
	if _, err := s.UnloadModel(wake.ModelID); err == nil {
		t.Fatal("generic unload allowed")
	}
	if _, err := s.SetAutoLoadModel(wake.ModelID, true); err == nil {
		t.Fatal("generic autoload allowed")
	}
	if d.GetWakeStatus().Enabled || len(s.GetAutoLoadModels()) != 0 {
		t.Fatal("unexpected change to consent")
	}
	dir := d.wakeDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, wake.Tokens), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	m, err := s.GetModelDetail(wake.ModelID)
	if err != nil || m.Integrity != "damaged" || m.State != "FAILED" || !m.Downloadable || m.InstalledOnDisk || len(m.Files) != 5 {
		t.Fatalf("broken: %+v %v", m, err)
	}
	for _, file := range m.Files {
		if file.SHA256 == "" || file.SHA256 != wake.FileHash(file.RelativePath) || file.Size != wake.Sizes()[file.RelativePath] {
			t.Fatal(file)
		}
	}
	if m.TotalFileBytes != 8779104 || m.ArchiveSizeBytes != wake.ArchiveSize || m.SHA256 != wake.ArchiveSHA256 {
		t.Fatal("release metadata mismatch")
	}
	st, err := s.GetModelStatus(wake.ModelID)
	if err != nil || st.State != m.State || st.Task != "kws" {
		t.Fatalf("%+v %v", st, err)
	}
	rt := s.runtime
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipExternal
	rt.mu.Unlock()
	if _, err := s.DeleteModel(wake.ModelID); err == nil {
		t.Fatal("external delete allowed")
	}
	if m, err := s.GetModelDetail(wake.ModelID); err != nil || m.Downloadable || m.CanDelete {
		t.Fatalf("external actions enabled: %+v %v", m, err)
	}
}

func TestModelServiceWakeRuntimeProjection(t *testing.T) {
	s, d := newWakeCatalog(t)
	rt := s.runtime
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipManaged
	rt.snapshot.ConnState = ConnConnected
	rt.mu.Unlock()
	d.publishWake(WakeStatus{Phase: "listening", Enabled: true, Installed: true})
	snap := rt.Snapshot()
	if len(snap.Models) != 1 || snap.Models[0].ID != wake.ModelID || snap.Models[0].RefCount != 1 || snap.Resources.LoadedModels != 1 {
		t.Fatalf("listener missing: %+v", snap.Models)
	}
	view, err := s.GetResourceOverview()
	if err != nil || !reflect.DeepEqual(view.InUseModelIDs, []string{wake.ModelID}) || view.LoadedModels != 1 || view.IdleLoadedModels != 0 {
		t.Fatalf("%+v %v", view, err)
	}
	if ids := rt.collectModelsToReloadLocked(); len(ids) != 0 {
		t.Fatalf("desktop listener leaked into daemon restart: %v", ids)
	}
	d.publishWake(WakeStatus{Phase: "paused", Enabled: true, Installed: true})
	if len(rt.Snapshot().Models) != 0 {
		t.Fatal("paused listener still loaded")
	}
}

// The fixture is read-only. All destructive operations target a new test root.
func TestModelServiceWakeExistingInstall(t *testing.T) {
	s, d := newWakeCatalog(t)
	root := s.runtime.GetModelCacheDir()
	dir := d.wakeDir()
	if dir != filepath.Join(root, wake.ModelID, wake.Version) {
		t.Fatal("unexpected model path")
	}
	copyWakeFixture(t, d)
	models, err := s.ListCatalog(true)
	if err != nil || len(models) != 1 || !models[0].InstalledOnDisk || models[0].Integrity != "valid" || models[0].DiskSizeBytes != 8779104 || !models[0].CanDelete || models[0].State != "INSTALLED" {
		t.Fatalf("existing model: %+v %v", models, err)
	}
	if _, err := s.SetModelDirectory(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if d.GetWakeStatus().Installed {
		t.Fatal("cached install survived a directory switch")
	}
	if _, err := s.SetModelDirectory(root); err != nil {
		t.Fatal(err)
	}
	if !d.GetWakeStatus().Installed {
		t.Fatal("existing install lost after switching back")
	}
	file := filepath.Join(dir, wake.Tokens)
	tokens, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	tokens[0] ^= 1
	if err := os.WriteFile(file, tokens, 0600); err != nil {
		t.Fatal(err)
	}
	m, err := s.GetModelDetail(wake.ModelID)
	if err != nil || m.Integrity != "damaged" || d.GetWakeStatus().Installed {
		t.Fatalf("same-size corruption not detected: %s %v", m.Integrity, err)
	}
	tokens[0] ^= 1
	if err := os.WriteFile(file, tokens, 0600); err != nil {
		t.Fatal(err)
	}
	if m, err = s.GetModelDetail(wake.ModelID); err != nil || m.Integrity != "valid" || !d.GetWakeStatus().Installed {
		t.Fatal("repair not reflected in both views")
	}
	if err := d.SetVoiceCommands("zh"); err != nil {
		t.Fatal(err)
	}
	p := wake.Defaults()
	p.ZH.Finish = "完成输入"
	if result := d.SetVoicePhrases(p); result.Error != "" {
		t.Fatal(result.Error)
	}
	if st := d.SetWakeEnabled(true); !st.Enabled {
		t.Fatal(st)
	}
	if _, err := s.DeleteModel(wake.ModelID); err == nil {
		t.Fatal("deleted while enabled")
	}
	if _, err := s.SetModelDirectory(t.TempDir()); err == nil {
		t.Fatal("changed directory while enabled")
	}
	if st := d.SetWakeEnabled(false); st.Enabled {
		t.Fatal("disable failed")
	}
	keep := filepath.Join(dir, "user-note")
	if err := os.WriteFile(keep, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	del, err := s.DeleteModel(wake.ModelID)
	if err != nil || !del.Removed || del.ModelID != wake.ModelID {
		t.Fatalf("delete: %+v %v", del, err)
	}
	if data, err := os.ReadFile(keep); err != nil || string(data) != "keep" {
		t.Fatal("non-model file changed")
	}
	if d.GetWakeStatus().Installed || d.GetVoicePhrases().Current != p {
		t.Fatal("stale status or lost phrases")
	}
	if item, err := s.GetModelDetail(wake.ModelID); err != nil || item.Integrity != "missing" || !item.Downloadable || item.CanDelete {
		t.Fatalf("post-delete: %s %v", item.Integrity, err)
	}
}

// Exercise both bridge entry points against the same pinned release in a
// private model root. Block one response until cancellation to check ownership.
func TestModelServiceWakeBridgeOperations(t *testing.T) {
	path := os.Getenv("VOXKITE_WAKE_ARCHIVE")
	if path == "" {
		t.Skip("set VOXKITE_WAKE_ARCHIVE")
	}
	s, d := newWakeCatalog(t)
	finished := make(chan ModelProgressEvent, 8)
	started := make(chan struct{}, 1)
	s.SetProgressCallback(func(ev ModelProgressEvent) {
		if ev.ModelID != wake.ModelID || ev.OperationID == "" {
			t.Errorf("bad progress id: %+v", ev)
		}
		if isTerminalStage(ev.Stage) {
			finished <- ev
		}
	})
	await := func(stage string) ModelProgressEvent {
		t.Helper()
		select {
		case event := <-finished:
			if event.Stage != stage {
				t.Fatalf("expected %s, got %+v", stage, event)
			}
			return event
		case <-time.After(150 * time.Second):
			t.Fatal("missing terminal progress event")
		}
		return ModelProgressEvent{}
	}
	d.wake.downloadFn = func(ctx context.Context, dir string, progress func(int64, int64)) error {
		started <- struct{}{}
		<-ctx.Done()
		return ctx.Err()
	}
	if st := d.InstallWakeModel(); st.Phase != "installing" {
		t.Fatal("shortcut did not start download", st)
	}
	select {
	case <-started:
	case <-time.After(4 * time.Second):
		t.Fatal("missing request")
	}
	item, err := s.GetModelDetail(wake.ModelID)
	if err != nil || item.ActiveOperation == nil || item.CanDelete || item.WakePhase != "installing" {
		t.Fatalf("missing shared operation %v %v", item.ActiveOperation, err)
	}
	id := item.ActiveOperation.OperationID
	if _, err := s.DeleteModel(wake.ModelID); err == nil {
		t.Fatal("delete allowed during install")
	}
	if err := s.CancelInstall("unrelated"); err == nil || d.GetWakeStatus().Phase != "installing" {
		t.Fatal("stale cancel affected active installation")
	}
	if err := s.CancelInstall(id); err != nil {
		t.Fatal(err)
	}
	if final := await(ModelStageCancelled); final.OperationID != id {
		t.Fatal("different operation cancelled")
	}
	d.wake.downloadFn = func(ctx context.Context, dir string, progress func(int64, int64)) error {
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		return installWakeArchiveWithProgress(ctx, f, dir, progress)
	}
	ref, err := s.InstallModel(wake.ModelID, true)
	if err != nil || ref.OperationID == id {
		t.Fatalf("retry %v %v", ref, err)
	}
	if final := await(ModelStageCompleted); final.OperationID != ref.OperationID {
		t.Fatal("unexpected completion")
	}
	if st := d.GetWakeStatus(); !st.Installed || st.Enabled || st.Phase != "off" {
		t.Fatal("installation changed microphone consent or failed to refresh")
	}
	if detail, err := s.GetModelDetail(wake.ModelID); err != nil || detail.Integrity != "valid" || detail.ActiveOperation != nil {
		t.Fatalf("invalid final state %s %v", detail.Integrity, err)
	}
}
