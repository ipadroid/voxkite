package services

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testParakeetModelID = "parakeet-tdt-0.6b-v3-int8"

// newParakeetFakeSvc 构造仅提供目录/状态的假 Daemon 与受管 Runtime，供视图回显测试。
func newParakeetFakeSvc(t *testing.T, ownership Ownership) (*ModelService, *RuntimeService) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": testParakeetModelID, "version": "v3", "provider": "sherpa-onnx", "task": "asr", "verification": "unverified", "capabilities": []string{"offline"}},
					{"id": "sensevoice-int8", "version": "2024-07-17", "provider": "sherpa-onnx", "task": "asr", "verification": "verified", "capabilities": []string{"offline"}},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/models/") && strings.HasSuffix(r.URL.Path, "/status"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/status")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "state": "ABSENT", "ref_count": 0})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	rt := NewRuntimeService(RuntimeConfig{
		DataDir:       filepath.Join(t.TempDir(), "data"),
		ModelCacheDir: t.TempDir(),
	})
	rt.mu.Lock()
	rt.client = client
	rt.snapshot.Ownership = ownership
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Endpoint = srv.URL
	rt.mu.Unlock()

	svc := NewModelService(ModelServiceOptions{Runtime: rt})
	return svc, rt
}

func parakeetViewFlags(t *testing.T, svc *ModelService) (parakeet bool, other bool) {
	t.Helper()
	items, err := svc.ListCatalog(true)
	if err != nil {
		t.Fatalf("ListCatalog: %v", err)
	}
	foundParakeet, foundOther := false, false
	for _, it := range items {
		switch it.ID {
		case testParakeetModelID:
			foundParakeet = true
			parakeet = it.LocalParakeetEnabled
		case "sensevoice-int8":
			foundOther = true
			other = it.LocalParakeetEnabled
		}
	}
	if !foundParakeet || !foundOther {
		t.Fatalf("catalog missing expected models: %+v", items)
	}
	return parakeet, other
}

func TestLocalParakeetAuthorizationMarkerExactContentPermSymlinkAndRemove(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "data")
	if readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("missing marker must not authorize")
	}

	if err := writeLocalParakeetAuthorization(dataDir); err != nil {
		t.Fatalf("writeLocalParakeetAuthorization: %v", err)
	}
	path := parakeetAuthorizationPath(dataDir)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	if string(raw) != testParakeetModelID+"\n" {
		t.Fatalf("marker content = %q, want exact %q", string(raw), testParakeetModelID+"\n")
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat marker: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("marker perm = %o, want 0600", info.Mode().Perm())
	}
	if !readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("valid marker must authorize")
	}

	// 内容不精确（坏文件）不授权。
	if err := os.WriteFile(path, []byte(testParakeetModelID), 0o600); err != nil {
		t.Fatal(err)
	}
	if readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("marker without trailing newline must not authorize")
	}
	if err := os.WriteFile(path, []byte("other-model\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("marker with wrong content must not authorize")
	}

	// 关闭/撤销时移除标记。
	if err := removeLocalParakeetAuthorization(dataDir); err != nil {
		t.Fatalf("removeLocalParakeetAuthorization: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("marker should be removed, stat err=%v", err)
	}
	if readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("removed marker must not authorize")
	}

	// 符号链接即使指向精确内容也拒绝，且写入不得跟随链接改动目标。
	target := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(target, []byte(testParakeetModelID+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatalf("symlink marker: %v", err)
	}
	if readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("symlink marker must not authorize")
	}
	if err := writeLocalParakeetAuthorization(dataDir); err == nil {
		t.Fatalf("writing authorization over a symlink must be rejected")
	}
	targetRaw, err := os.ReadFile(target)
	if err != nil || string(targetRaw) != testParakeetModelID+"\n" {
		t.Fatalf("symlink target must be untouched: %q err=%v", string(targetRaw), err)
	}
	// 撤销可移除链接本身而不跟随。
	if err := removeLocalParakeetAuthorization(dataDir); err != nil {
		t.Fatalf("remove symlink marker: %v", err)
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("symlink marker should be removed, lstat err=%v", err)
	}
}

func TestManagedServeConfigParakeetOnlyWhenAuthorized(t *testing.T) {
	dataDir := t.TempDir()

	path, err := writeManagedServeConfigWithPerformanceParakeet(dataDir, true, 300, false, "", false)
	if err != nil {
		t.Fatalf("write config without parakeet: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if strings.Contains(content, "local_parakeet") || strings.Contains(content, "parakeet_disable_itn") {
		t.Fatalf("unauthorized config must not mention parakeet flags:\n%s", content)
	}
	if strings.Contains(content, "allow_unverified") {
		t.Fatalf("config must never set allow_unverified:\n%s", content)
	}

	path, err = writeManagedServeConfigWithPerformanceParakeet(dataDir, true, 300, false, "", true)
	if err != nil {
		t.Fatalf("write config with parakeet: %v", err)
	}
	raw, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content = string(raw)
	if !strings.Contains(content, "models:\n  local_parakeet: true\n  parakeet_disable_itn: true\n") {
		t.Fatalf("authorized config missing exact parakeet models section:\n%s", content)
	}
	if strings.Contains(content, "allow_unverified") {
		t.Fatalf("config must never set allow_unverified:\n%s", content)
	}
	if strings.Contains(content, "\n  itn:") || strings.Contains(content, "\nasr:") {
		t.Fatalf("config must not set global asr.itn:\n%s", content)
	}
}

func TestLocalParakeetViewOnlyWhenThisManagedServiceEnabled(t *testing.T) {
	cases := []struct {
		name         string
		ownership    Ownership
		active       bool
		writeFile    bool
		wantParakeet bool
	}{
		{name: "default off without file", ownership: OwnershipManaged, wantParakeet: false},
		{name: "file alone does not fake active managed", ownership: OwnershipManaged, writeFile: true, wantParakeet: false},
		{name: "active managed exact model", ownership: OwnershipManaged, active: true, writeFile: true, wantParakeet: true},
		{name: "external session never fakes", ownership: OwnershipExternal, active: true, writeFile: true, wantParakeet: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, rt := newParakeetFakeSvc(t, tc.ownership)
			if tc.writeFile {
				if err := writeLocalParakeetAuthorization(rt.cfg.DataDir); err != nil {
					t.Fatalf("seed marker: %v", err)
				}
			}
			rt.mu.Lock()
			rt.localParakeetActive = tc.active
			rt.mu.Unlock()

			parakeet, other := parakeetViewFlags(t, svc)
			if parakeet != tc.wantParakeet {
				t.Fatalf("parakeet LocalParakeetEnabled = %v, want %v", parakeet, tc.wantParakeet)
			}
			if other {
				t.Fatalf("non-parakeet model must never be marked enabled")
			}
			detail, err := svc.GetModelDetail(testParakeetModelID)
			if err != nil {
				t.Fatalf("GetModelDetail: %v", err)
			}
			if detail.LocalParakeetEnabled != tc.wantParakeet {
				t.Fatalf("detail LocalParakeetEnabled = %v, want %v", detail.LocalParakeetEnabled, tc.wantParakeet)
			}
		})
	}
}

func TestSetLocalParakeetEnabledExternalAndDisconnectedRejected(t *testing.T) {
	// 外部服务：拒绝、不改文件、不杀进程（即使标记文件已存在）。
	svc, rt := newParakeetFakeSvc(t, OwnershipExternal)
	if err := writeLocalParakeetAuthorization(rt.cfg.DataDir); err != nil {
		t.Fatal(err)
	}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt.mu.Lock()
	rt.snapshot.PID = pid
	rt.cmdDone = done
	rt.mu.Unlock()

	if err := svc.SetLocalParakeetEnabled(false); err == nil || d07ErrorCode(t, err) != "FORBIDDEN" {
		t.Fatalf("external SetLocalParakeetEnabled(false) err=%v, want FORBIDDEN", err)
	}
	if err := svc.SetLocalParakeetEnabled(true); err == nil || d07ErrorCode(t, err) != "FORBIDDEN" {
		t.Fatalf("external SetLocalParakeetEnabled(true) err=%v, want FORBIDDEN", err)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("external child was killed")
	}
	if !readLocalParakeetAuthorization(rt.cfg.DataDir) {
		t.Fatalf("external rejection must not change existing marker")
	}
	parakeet, _ := parakeetViewFlags(t, svc)
	if parakeet {
		t.Fatalf("external session must not fake LocalParakeetEnabled from file")
	}

	// 断连（无所有权）：拒绝且不落盘。
	dataDir := filepath.Join(t.TempDir(), "data")
	rtNone := NewRuntimeService(RuntimeConfig{DataDir: dataDir, ModelCacheDir: t.TempDir()})
	svcNone := NewModelService(ModelServiceOptions{Runtime: rtNone})
	for _, enabled := range []bool{true, false} {
		if err := svcNone.SetLocalParakeetEnabled(enabled); err == nil || d07ErrorCode(t, err) != "UNAVAILABLE" {
			t.Fatalf("disconnected SetLocalParakeetEnabled(%v) err=%v, want UNAVAILABLE", enabled, err)
		}
	}
	if _, err := os.Stat(parakeetAuthorizationPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("disconnected rejection must not create marker, stat err=%v", err)
	}
}

func TestSetLocalParakeetEnabledProbeFailureNoChangeNoKill(t *testing.T) {
	fake := &d07FakeServer{mode: "missing", leases: 0}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)
	svc := NewModelService(ModelServiceOptions{Runtime: rt})

	err := svc.SetLocalParakeetEnabled(true)
	if err == nil || d07ErrorCode(t, err) != "UNAVAILABLE" {
		t.Fatalf("probe failure err=%v, want UNAVAILABLE", err)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("probe failure killed child")
	}
	if readLocalParakeetAuthorization(rt.cfg.DataDir) {
		t.Fatalf("probe failure must roll back marker")
	}
	if rt.isLocalParakeetActive() {
		t.Fatalf("probe failure must not claim active")
	}
}

func TestSetLocalParakeetEnabledStartFailureRollsBackMarker(t *testing.T) {
	mkSvc := func(t *testing.T, seedAuthorized bool) (*ModelService, *RuntimeService, int) {
		t.Helper()
		fake := &d07FakeServer{leases: 0}
		pid, done, cleanup := d07SpawnFakeChild(t)
		t.Cleanup(cleanup)
		rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)
		rt.mu.Lock()
		rt.cfg.VoxkiteBinary = filepath.Join(t.TempDir(), "missing-voxkite-binary")
		rt.cfg.WorkerBinary = ""
		rt.cfg.CatalogPath = filepath.Join(t.TempDir(), "catalog.json")
		rt.cfg.ModelCacheDir = filepath.Join(t.TempDir(), "model-cache")
		rt.mu.Unlock()
		if seedAuthorized {
			if err := writeLocalParakeetAuthorization(rt.cfg.DataDir); err != nil {
				t.Fatal(err)
			}
		}
		return NewModelService(ModelServiceOptions{Runtime: rt}), rt, pid
	}

	t.Run("enable rollback removes marker", func(t *testing.T) {
		svc, rt, _ := mkSvc(t, false)
		err := svc.SetLocalParakeetEnabled(true)
		if err == nil || d07ErrorCode(t, err) != "UNAVAILABLE" {
			t.Fatalf("start failure err=%v, want UNAVAILABLE", err)
		}
		if readLocalParakeetAuthorization(rt.cfg.DataDir) {
			t.Fatalf("failed enable must roll back marker to absent")
		}
		if rt.isLocalParakeetActive() {
			t.Fatalf("failed enable must not claim active")
		}
	})

	t.Run("disable rollback restores marker", func(t *testing.T) {
		svc, rt, _ := mkSvc(t, true)
		err := svc.SetLocalParakeetEnabled(false)
		if err == nil || d07ErrorCode(t, err) != "UNAVAILABLE" {
			t.Fatalf("start failure err=%v, want UNAVAILABLE", err)
		}
		if !readLocalParakeetAuthorization(rt.cfg.DataDir) {
			t.Fatalf("failed disable must roll back marker to authorized")
		}
		raw, readErr := os.ReadFile(parakeetAuthorizationPath(rt.cfg.DataDir))
		if readErr != nil || string(raw) != testParakeetModelID+"\n" {
			t.Fatalf("rolled back marker content = %q err=%v", string(raw), readErr)
		}
		if rt.isLocalParakeetActive() {
			t.Fatalf("failed disable must not claim active (no service running)")
		}
	})
}

func TestSetLocalParakeetEnabledBusyRetryPersistenceAndRevokeWithRealDaemon(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	fake := &d07FakeServer{leases: 2}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)
	// Register before assertions so a failed restart check cannot orphan a test daemon.
	defer func() {
		rt.ShutdownUI(false)
		if snap := rt.currentSnapshot(); snap.PID > 0 && snap.PID != pid && snap.Ownership == OwnershipManaged {
			if _, err := rt.ForceStopManaged(); err != nil {
				t.Errorf("cleanup test daemon: %v", err)
			}
		}
	}()
	// d07FakeRuntime 使用随机 DataDir；保留其 DataDir 以便断言标记文件位置。
	dataDir := rt.cfg.DataDir
	rt.mu.Lock()
	rt.cfg.VoxkiteBinary = bin
	rt.cfg.WorkerBinary = workerBin
	rt.cfg.CatalogPath = catalogPath
	rt.cfg.ModelCacheDir = filepath.Join(t.TempDir(), "model-cache")
	rt.cfg.KeepModelsResident = false
	rt.snapshot.KeepModelsResident = false
	rt.mu.Unlock()
	svc := NewModelService(ModelServiceOptions{Runtime: rt})

	if rt.isLocalParakeetActive() || readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("default must be off")
	}

	// BUSY：不改标记、不杀进程、不谎报生效。
	err := svc.SetLocalParakeetEnabled(true)
	if err == nil || d07ErrorCode(t, err) != "BUSY" {
		t.Fatalf("busy enable err=%v, want BUSY", err)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("BUSY killed child")
	}
	if readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("BUSY must not leave marker written")
	}
	if rt.isLocalParakeetActive() {
		t.Fatalf("BUSY must not claim active")
	}

	// 同值重试（租约释放后）：真正停机检查、切换并重启受管服务。
	fake.setLeases(0)
	if err := svc.SetLocalParakeetEnabled(true); err != nil {
		t.Fatalf("retry enable: %v", err)
	}
	if isProcessAlive(pid) {
		t.Fatalf("retry did not stop fake child")
	}
	snap := rt.currentSnapshot()
	if snap.Ownership != OwnershipManaged || snap.PID <= 0 || snap.PID == pid {
		t.Fatalf("retry did not start real managed daemon: %+v", snap)
	}
	if !rt.isLocalParakeetActive() {
		t.Fatalf("successful enable must be active for this managed service")
	}
	if !readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("successful enable must persist marker")
	}
	raw, readErr := os.ReadFile(parakeetAuthorizationPath(dataDir))
	if readErr != nil || string(raw) != testParakeetModelID+"\n" {
		t.Fatalf("marker content = %q err=%v", string(raw), readErr)
	}
	info, statErr := os.Stat(parakeetAuthorizationPath(dataDir))
	if statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("marker perm err=%v info=%v", statErr, info)
	}
	cfgRaw, readErr := os.ReadFile(filepath.Join(dataDir, "managed-serve.yaml"))
	if readErr != nil {
		t.Fatalf("read managed-serve.yaml: %v", readErr)
	}
	if !strings.Contains(string(cfgRaw), "models:\n  local_parakeet: true\n  parakeet_disable_itn: true\n") {
		t.Fatalf("managed config missing parakeet section:\n%s", cfgRaw)
	}
	if strings.Contains(string(cfgRaw), "allow_unverified") || strings.Contains(string(cfgRaw), "\n  itn:") {
		t.Fatalf("managed config must not set allow_unverified/global itn:\n%s", cfgRaw)
	}

	// 列表与详情仅对精确 ID 回显。
	parakeetEnabled, otherEnabled := parakeetViewFlags(t, svc)
	if !parakeetEnabled || otherEnabled {
		t.Fatalf("view after enable: parakeet=%v other=%v, want true/false", parakeetEnabled, otherEnabled)
	}
	detail, err := svc.GetModelDetail(testParakeetModelID)
	if err != nil {
		t.Fatalf("GetModelDetail after enable: %v", err)
	}
	if !detail.LocalParakeetEnabled {
		t.Fatalf("detail after enable must echo LocalParakeetEnabled=true")
	}

	// 同值再次设置：已生效则不重启。
	pidAfterEnable := rt.currentSnapshot().PID
	if err := svc.SetLocalParakeetEnabled(true); err != nil {
		t.Fatalf("same-value enable: %v", err)
	}
	if got := rt.currentSnapshot().PID; got != pidAfterEnable {
		t.Fatalf("same-value enable restarted service: pid %d -> %d", pidAfterEnable, got)
	}

	// 保留服务退出后重开桌面，应能直接撤销已生效的授权。
	reopened := NewRuntimeService(rt.cfg)
	defer reopened.ShutdownUI(false)
	if snap, err := reopened.StartManaged(false); err != nil || snap.PID != pidAfterEnable || !reopened.isLocalParakeetActive() {
		t.Fatalf("reconnected managed daemon lost active authorization: pid=%d err=%v", snap.PID, err)
	}

	// 持久化：停服后新建 RuntimeService（同 DataDir）启动应从标记恢复授权配置。
	if _, err := rt.StopManaged(); err != nil {
		t.Fatalf("stop after enable: %v", err)
	}
	rt2 := NewRuntimeService(RuntimeConfig{
		DataDir:          dataDir,
		VoxkiteConfigDir: filepath.Join(t.TempDir(), "cfg2"),
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(t.TempDir(), "model-cache2"),
		StartupTimeout:   15 * time.Second,
	})
	if _, err := rt2.StartManaged(false); err != nil {
		t.Fatalf("restart from persisted marker: %v", err)
	}
	defer func() {
		rt2.ShutdownUI(false)
		if _, err := rt2.ForceStopManaged(); err != nil {
			t.Errorf("cleanup restarted test daemon: %v", err)
		}
	}()
	if !rt2.isLocalParakeetActive() {
		t.Fatalf("persisted marker startup must activate parakeet for this managed service")
	}
	cfgRaw, readErr = os.ReadFile(filepath.Join(dataDir, "managed-serve.yaml"))
	if readErr != nil || !strings.Contains(string(cfgRaw), "local_parakeet: true") {
		t.Fatalf("persisted startup config missing parakeet: %v\n%s", readErr, cfgRaw)
	}
	svc2 := NewModelService(ModelServiceOptions{Runtime: rt2})

	// 撤销：移除标记、重启且不再重载/启用 Parakeet。
	pidBeforeRevoke := rt2.currentSnapshot().PID
	if err := svc2.SetLocalParakeetEnabled(false); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if readLocalParakeetAuthorization(dataDir) {
		t.Fatalf("revoke must remove authorization")
	}
	if rt2.isLocalParakeetActive() {
		t.Fatalf("revoke must not claim active")
	}
	snap2 := rt2.currentSnapshot()
	if snap2.PID <= 0 || snap2.PID == pidBeforeRevoke || snap2.Ownership != OwnershipManaged {
		t.Fatalf("revoke did not restart managed service: %+v", snap2)
	}
	cfgRaw, readErr = os.ReadFile(filepath.Join(dataDir, "managed-serve.yaml"))
	if readErr != nil {
		t.Fatalf("read config after revoke: %v", readErr)
	}
	if strings.Contains(string(cfgRaw), "local_parakeet") || strings.Contains(string(cfgRaw), "parakeet_disable_itn") {
		t.Fatalf("config after revoke must not enable parakeet:\n%s", cfgRaw)
	}
	parakeetEnabled, _ = parakeetViewFlags(t, svc2)
	if parakeetEnabled {
		t.Fatalf("view after revoke must be false")
	}

	// 撤销后同值设置不重启。
	pidAfterRevoke := rt2.currentSnapshot().PID
	if err := svc2.SetLocalParakeetEnabled(false); err != nil {
		t.Fatalf("same-value revoke: %v", err)
	}
	if got := rt2.currentSnapshot().PID; got != pidAfterRevoke {
		t.Fatalf("same-value revoke restarted service: pid %d -> %d", pidAfterRevoke, got)
	}
}
