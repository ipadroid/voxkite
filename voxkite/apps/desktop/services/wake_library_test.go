package services

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/internal/wake"
)

func newWakeLibraryTestService(t *testing.T) (*DictationService, *RuntimeService, *preferences.Manager, string) {
	t.Helper()
	root := t.TempDir()
	mgr, err := preferences.NewManager(root)
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeService(RuntimeConfig{ModelCacheDir: root})
	svc := NewDictationService(NewSpeechService(rt, nil), nil, NewPreferenceService(mgr, &fakePermissionChecker{}), platform.Adapter{})
	t.Cleanup(func() {
		if err := svc.Close(); err != nil {
			t.Error(err)
		}
	})
	return svc, rt, mgr, root
}

// Use a per-test copy of an explicitly supplied, read-only fixture.
func copyWakeFixture(t *testing.T, svc *DictationService) {
	t.Helper()
	src := os.Getenv("VOXKITE_WAKE_MODEL")
	if src == "" {
		t.Skip("set VOXKITE_WAKE_MODEL")
	}
	dst := svc.wakeDir()
	if err := os.MkdirAll(dst, 0700); err != nil {
		t.Fatal(err)
	}
	for name := range wake.Sizes() {
		data, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWakeLibraryDetailMissingValidDamagedAndSync(t *testing.T) {
	svc, _, _, _ := newWakeLibraryTestService(t)

	var wakeEvents int
	svc.SetEmitFunc(func(eventName string, _ any) {
		if eventName == "dictation.wake" {
			wakeEvents++
		}
	})

	// 1. 缺失状态
	d := svc.wakeLibraryDetail()
	if d.ID != wake.ModelID || d.Version != wake.Version {
		t.Fatalf("unexpected identity: %s@%s", d.ID, d.Version)
	}
	if d.Task != AbilityKWS || d.AbilityGroup != AbilityKWS {
		t.Fatalf("unexpected task/group: %s/%s", d.Task, d.AbilityGroup)
	}
	if len(d.Capabilities) != 2 || d.Capabilities[0] != "zh" || d.Capabilities[1] != "en" {
		t.Fatalf("unexpected capabilities: %v", d.Capabilities)
	}
	if d.License != "unknown" || d.CommercialUse != "unknown" || d.Redistribution != "unknown" {
		t.Fatalf("license must remain unknown: %+v", d.CatalogModelItem)
	}
	if d.Verification == "verified" {
		t.Fatalf("verification must not claim license verification: %q", d.Verification)
	}
	if !d.ApprovedForBasic {
		t.Fatal("expected ApprovedForBasic true")
	}
	if d.DownloadURL != wakeURL || d.SourceURL != wakeURL || d.ArchiveSizeBytes != wake.ArchiveSize || d.SHA256 != wake.ArchiveSHA256 {
		t.Fatalf("unexpected archive metadata: url=%q size=%d sha=%q", d.SourceURL, d.ArchiveSizeBytes, d.SHA256)
	}
	if len(d.Files) != len(wake.Sizes()) {
		t.Fatalf("expected %d files, got %d", len(wake.Sizes()), len(d.Files))
	}
	var expectedTotal int64
	for _, f := range d.Files {
		expectedTotal += wake.Sizes()[f.RelativePath]
		if f.SHA256 != wake.FileHash(f.RelativePath) || f.Size != wake.Sizes()[f.RelativePath] {
			t.Fatalf("file metadata mismatch: %+v", f)
		}
	}
	if d.TotalFileBytes != expectedTotal {
		t.Fatalf("expected totalFileBytes=%d, got %d", expectedTotal, d.TotalFileBytes)
	}
	if d.Integrity != "missing" || d.State != "ABSENT" || d.InstalledOnDisk {
		t.Fatalf("unexpected missing state: integrity=%s state=%s installed=%v", d.Integrity, d.State, d.InstalledOnDisk)
	}
	if d.CanLoad || d.CanUnload || d.AutoLoad || d.CanDelete {
		t.Fatalf("unexpected flags on missing: load=%v unload=%v auto=%v del=%v", d.CanLoad, d.CanUnload, d.AutoLoad, d.CanDelete)
	}
	if runtime.GOOS == "darwin" && !d.Downloadable {
		t.Fatal("missing wake model should be downloadable on darwin")
	}
	if wakeEvents != 0 {
		t.Fatalf("detail query must not emit dictation.wake event loop, got %d", wakeEvents)
	}

	// 2. 复制真实模型 -> valid / INSTALLED
	copyWakeFixture(t, svc)
	// 先模拟缓存中的旧 status.Installed = false
	svc.wake.mu.Lock()
	svc.wake.status = WakeStatus{Phase: "off", Installed: false, ZHPhrase: wake.Chinese, ENPhrase: wake.English}
	svc.wake.mu.Unlock()

	d = svc.wakeLibraryDetail()
	if d.Integrity != "valid" || d.State != "INSTALLED" || !d.InstalledOnDisk {
		t.Fatalf("unexpected valid state: integrity=%s state=%s installed=%v", d.Integrity, d.State, d.InstalledOnDisk)
	}
	if !d.CanDelete || d.Downloadable || d.DiskSizeBytes != expectedTotal {
		t.Fatalf("unexpected valid flags: canDelete=%v downloadable=%v disk=%d", d.CanDelete, d.Downloadable, d.DiskSizeBytes)
	}
	if !svc.GetWakeStatus().Installed {
		t.Fatal("expected GetWakeStatus().Installed synced to true")
	}
	if wakeEvents != 0 {
		t.Fatalf("detail sync must not emit dictation.wake, got %d", wakeEvents)
	}

	// 3. listening 时为 READY；error 且文件完整时仍为 INSTALLED（监听与文件分开）
	svc.wake.mu.Lock()
	svc.wake.status.Phase = "listening"
	svc.wake.status.Enabled = true
	svc.wake.mu.Unlock()
	d = svc.wakeLibraryDetail()
	if d.State != "READY" || d.WakePhase != "listening" || !d.WakeEnabled || d.CanDelete {
		t.Fatalf("unexpected listening state: state=%s phase=%s enabled=%v canDelete=%v", d.State, d.WakePhase, d.WakeEnabled, d.CanDelete)
	}

	svc.wake.mu.Lock()
	svc.wake.status.Phase = "paused"
	svc.wake.status.Reason = "playback"
	svc.wake.status.Enabled = true
	svc.wake.mu.Unlock()
	d = svc.wakeLibraryDetail()
	if d.State != "INSTALLED" || d.WakePhase != "paused" || d.WakeReason != "playback" || d.CanDelete {
		t.Fatalf("paused enabled model must remain INSTALLED and not deletable: state=%s phase=%s canDelete=%v", d.State, d.WakePhase, d.CanDelete)
	}

	// 4. 损坏文件 -> 每次重校验 SHA-256，检测到 damaged / FAILED，同步 Installed=false 且可重装
	svc.wake.mu.Lock()
	svc.wake.status.Phase = "off"
	svc.wake.status.Reason = ""
	svc.wake.status.Enabled = false
	svc.wake.mu.Unlock()
	if err := os.WriteFile(filepath.Join(svc.wakeDir(), wake.Tokens), []byte("corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	d = svc.wakeLibraryDetail()
	if d.Integrity != "damaged" || d.State != "FAILED" || d.InstalledOnDisk {
		t.Fatalf("expected damaged/FAILED, got integrity=%s state=%s installed=%v", d.Integrity, d.State, d.InstalledOnDisk)
	}
	if !d.CanDelete {
		t.Fatal("damaged disabled model should be deletable for cleanup")
	}
	if runtime.GOOS == "darwin" && !d.Downloadable {
		t.Fatal("damaged wake model should be re-downloadable")
	}
	if svc.GetWakeStatus().Installed {
		t.Fatal("expected GetWakeStatus().Installed synced to false on corruption")
	}
	if wakeEvents != 0 {
		t.Fatalf("detail sync must not emit dictation.wake, got %d", wakeEvents)
	}
}

func TestWakeLibraryInstallCancelAndProgress(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("wake install is darwin-only")
	}
	svc, _, _, _ := newWakeLibraryTestService(t)

	var (
		mu     sync.Mutex
		events []ModelProgressEvent
	)
	svc.wake.progress = func(ev ModelProgressEvent) {
		// 回调中直接读取状态与详情，确认无死锁
		svc.GetWakeStatus()
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	var startOnce sync.Once
	started := make(chan struct{})
	release := make(chan struct{})
	svc.wake.downloadFn = func(ctx context.Context, _ string, onProgress func(done, total int64)) error {
		onProgress(1024, wake.ArchiveSize)
		startOnce.Do(func() { close(started) })
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-release:
			return errors.New("simulated failure")
		}
	}

	ref, err := svc.installWakeLibrary()
	if err != nil {
		t.Fatalf("installWakeLibrary failed: %v", err)
	}
	if ref.OperationID == "" || ref.ModelID != wake.ModelID || ref.Stage != ModelStageDownloading {
		t.Fatalf("unexpected ref: %+v", ref)
	}
	<-started

	// 安装中不能重复安装，不能删除，不能切目录
	if _, err := svc.installWakeLibrary(); err == nil {
		t.Fatal("expected concurrent install to be rejected")
	}
	if _, err := svc.deleteWakeLibrary(); err == nil {
		t.Fatal("expected delete during install to be rejected")
	}
	if _, err := svc.lockWakeDirectory(); err == nil {
		t.Fatal("expected dir lock during install to be rejected")
	}

	// 错误 ID 不能误取消
	if err := svc.cancelWakeLibrary("stale-op-id"); err == nil {
		t.Fatal("expected stale cancel ID to fail")
	}
	if svc.GetWakeStatus().Phase != "installing" {
		t.Fatal("stale cancel must not stop active install")
	}

	// 详情中的 ActiveOperation 来自当前安装
	d := svc.wakeLibraryDetail()
	if d.ActiveOperation == nil || d.ActiveOperation.OperationID != ref.OperationID || d.CanDelete {
		t.Fatalf("unexpected installing detail: op=%+v canDelete=%v", d.ActiveOperation, d.CanDelete)
	}

	// 正确 ID 取消
	if err := svc.cancelWakeLibrary(ref.OperationID); err != nil {
		t.Fatalf("cancelWakeLibrary failed: %v", err)
	}

	mu.Lock()
	last := events[len(events)-1]
	mu.Unlock()
	if last.OperationID != ref.OperationID || last.Stage != ModelStageCancelled {
		t.Fatalf("expected cancelled event, got %+v", last)
	}

	// 再次安装：必须生成新的唯一 ID，且失败时发送 failed 事件
	close(release)
	ref2, err := svc.installWakeLibrary()
	if err != nil {
		t.Fatalf("second installWakeLibrary failed: %v", err)
	}
	if ref2.OperationID == ref.OperationID {
		t.Fatal("expected unique operation IDs across installs")
	}
	select {
	case <-svc.wake.done:
	case <-time.After(5 * time.Second):
		t.Fatal("missing failure event")
	}
	mu.Lock()
	last = events[len(events)-1]
	mu.Unlock()
	if last.OperationID != ref2.OperationID || last.Stage != ModelStageFailed {
		t.Fatalf("expected failed event for second install, got %+v", last)
	}
	if d := svc.wakeLibraryDetail(); d.ActiveOperation != nil || d.WakeReason != "download" {
		t.Fatal("failed operation still active or missing retry reason")
	}
}

func TestWakeLibraryDeleteSafetyAndExternalReadOnly(t *testing.T) {
	svc, rt, mgr, root := newWakeLibraryTestService(t)
	copyWakeFixture(t, svc)

	// 自定义口令，删除后必须保留
	p := wake.Defaults()
	p.ZH.Wake = "测试唤醒词"
	if err := mgr.SetVoicePhrases(p); err != nil {
		t.Fatal(err)
	}

	// 启用（含暂停）拒删
	svc.wake.mu.Lock()
	svc.wake.status = WakeStatus{Phase: "paused", Enabled: true, Installed: true, ZHPhrase: p.ZH.Wake, ENPhrase: p.EN.Wake}
	svc.wake.mu.Unlock()
	if _, err := svc.deleteWakeLibrary(); err == nil {
		t.Fatal("expected delete refused while paused/enabled")
	}

	// 外部连接只读：拒删、拒装、拒取消
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipExternal
	rt.mu.Unlock()
	svc.wake.mu.Lock()
	svc.wake.status.Phase = "off"
	svc.wake.status.Enabled = false
	svc.wake.mu.Unlock()
	if _, err := svc.deleteWakeLibrary(); err == nil {
		t.Fatal("expected delete refused under external ownership")
	}
	if _, err := svc.installWakeLibrary(); err == nil {
		t.Fatal("expected install refused under external ownership")
	}
	if err := svc.cancelWakeLibrary("any"); err == nil {
		t.Fatal("expected cancel refused under external ownership")
	}
	if d := svc.wakeLibraryDetail(); d.CanDelete || d.Downloadable {
		t.Fatalf("external mode must be read-only: canDelete=%v downloadable=%v", d.CanDelete, d.Downloadable)
	}

	// 切回托管模式，在模型目录放一个无关文件
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipManaged
	rt.mu.Unlock()
	keepFile := filepath.Join(svc.wakeDir(), "keep-me.txt")
	if err := os.WriteFile(keepFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := svc.deleteWakeLibrary()
	if err != nil {
		t.Fatalf("deleteWakeLibrary failed: %v", err)
	}
	if !res.Removed || res.ModelID != wake.ModelID || res.Version != wake.Version {
		t.Fatalf("unexpected delete result: %+v", res)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("unrelated file must be preserved: %v", err)
	}
	st := svc.GetWakeStatus()
	if st.Installed || st.ZHPhrase != p.ZH.Wake {
		t.Fatalf("delete must refresh status and preserve phrases: %+v", st)
	}

	// 父级目录符号链接保护：拒绝删除且不跟随符号链接
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, wake.Tokens)
	if err := os.WriteFile(outsideFile, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	symRoot := filepath.Join(root, "sym-cache")
	if err := os.MkdirAll(symRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	symParent := filepath.Join(symRoot, wake.ModelID)
	targetParent := t.TempDir()
	targetVersion := filepath.Join(targetParent, wake.Version)
	if err := os.MkdirAll(targetVersion, 0o700); err != nil {
		t.Fatal(err)
	}
	targetToken := filepath.Join(targetVersion, wake.Tokens)
	if err := os.WriteFile(targetToken, []byte("do-not-delete"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetParent, symParent); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	rt.cfg.ModelCacheDir = symRoot
	rt.mu.Unlock()
	if _, err := svc.deleteWakeLibrary(); err == nil {
		t.Fatal("expected delete to refuse symlinked parent directory")
	}
	if _, err := os.Stat(targetToken); err != nil {
		t.Fatalf("symlink target file must not be deleted: %v", err)
	}
	if err := installWakeArchive(context.Background(), strings.NewReader("bad"), filepath.Join(symParent, wake.Version)); err == nil {
		t.Fatal("expected installWakeArchive to refuse symlinked parent directory")
	}

	// 文件级符号链接保护：拒绝删除且不跟随
	realRoot := t.TempDir()
	realDir := filepath.Join(realRoot, wake.ModelID, wake.Version)
	if err := os.MkdirAll(realDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(realDir, wake.Tokens)); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	rt.cfg.ModelCacheDir = realRoot
	rt.mu.Unlock()
	if _, err := svc.deleteWakeLibrary(); err == nil {
		t.Fatal("expected delete to refuse symlinked model file")
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("file symlink target must not be deleted: %v", err)
	}
}

func TestWakeLibraryLockDirectory(t *testing.T) {
	svc, rt, _, _ := newWakeLibraryTestService(t)
	copyWakeFixture(t, svc)

	// 启用时拒绝切换目录
	svc.wake.mu.Lock()
	svc.wake.status = WakeStatus{Phase: "paused", Enabled: true, Installed: true}
	svc.wake.mu.Unlock()
	if _, err := svc.lockWakeDirectory(); err == nil {
		t.Fatal("expected lockWakeDirectory refused while enabled")
	}

	// 关闭后允许锁定，解锁前刷新发布新目录状态
	svc.wake.mu.Lock()
	svc.wake.status = WakeStatus{Phase: "off", Enabled: false, Installed: true}
	svc.wake.mu.Unlock()

	var published []WakeStatus
	svc.SetEmitFunc(func(eventName string, payload any) {
		if eventName == "dictation.wake" {
			if st, ok := payload.(WakeStatus); ok {
				published = append(published, st)
			}
		}
	})

	unlock, err := svc.lockWakeDirectory()
	if err != nil {
		t.Fatalf("lockWakeDirectory failed: %v", err)
	}
	newDir := t.TempDir()
	rt.mu.Lock()
	rt.cfg.ModelCacheDir = newDir
	rt.mu.Unlock()
	unlock()
	unlock() // 幂等

	if svc.GetWakeStatus().Installed {
		t.Fatal("expected Installed=false after switching to empty directory")
	}
	if len(published) != 1 || published[0].Installed {
		t.Fatalf("expected published refresh for new directory, got %+v", published)
	}
}
