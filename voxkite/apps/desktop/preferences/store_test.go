package preferences

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPreferencesDefaultsAndRestartPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	// 验证目录权限 0700
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("stat dir: %v", err)
	}
	if perm := info.Mode().Perm(); perm != DirPermission {
		t.Fatalf("dir perm = %o, want %o", perm, DirPermission)
	}

	// 验证安全与隐私默认值
	def := mgr.GetPreferences()
	if def.TextProcessing.DefaultMode != "fast" {
		t.Fatalf("DefaultMode = %q, want fast", def.TextProcessing.DefaultMode)
	}
	if def.Privacy.SaveAudio || def.Privacy.TelemetryEnabled || def.Privacy.CloudSyncEnabled {
		t.Fatalf("privacy flags must default to false: %+v", def.Privacy)
	}
	if mgr.GetHistoryConfig().Enabled {
		t.Fatalf("history must default to disabled")
	}

	// 修改配置并尝试传入危险隐私开关，应强制被归一化为 false
	def.General.Language = "en"
	def.General.KeepDaemonOnExit = false
	def.Performance.Profile = "eco"
	def.Performance.IdleUnloadSeconds = 120
	def.Privacy.SaveAudio = true
	def.Privacy.TelemetryEnabled = true
	def.Privacy.CloudSyncEnabled = true

	saved, err := mgr.SavePreferences(def)
	if err != nil {
		t.Fatalf("SavePreferences failed: %v", err)
	}
	if saved.Privacy.SaveAudio || saved.Privacy.TelemetryEnabled || saved.Privacy.CloudSyncEnabled {
		t.Fatalf("privacy invariant violated after save: %+v", saved.Privacy)
	}

	// 验证文件权限 0600
	prefFile := filepath.Join(dir, preferencesFileName)
	finfo, err := os.Stat(prefFile)
	if err != nil {
		t.Fatalf("stat pref file: %v", err)
	}
	if perm := finfo.Mode().Perm(); perm != FilePermission {
		t.Fatalf("file perm = %o, want %o", perm, FilePermission)
	}

	// 模拟重启重建 Manager
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager reload failed: %v", err)
	}
	got := mgr2.GetPreferences()
	if got.General.Language != "en" || got.General.KeepDaemonOnExit || got.Performance.Profile != "eco" || got.Performance.IdleUnloadSeconds != 120 {
		t.Fatalf("reloaded prefs mismatch: %+v", got)
	}
}

func TestVocabularyCRUDConflictAndApply(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	// 空词拒绝
	if _, err := mgr.UpsertTerm(VocabularyTerm{Source: " ", Target: "Voxkite", Enabled: true}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty source, got %v", err)
	}
	if _, err := mgr.UpsertTerm(VocabularyTerm{Source: "voice kite", Target: "", Enabled: true}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty target, got %v", err)
	}

	// 超过 64 runes 拒绝
	tooLong := strings.Repeat("字", 65)
	if _, err := mgr.UpsertTerm(VocabularyTerm{Source: tooLong, Target: "OK", Enabled: true}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for >64 runes, got %v", err)
	}

	// 新增词条
	t1, err := mgr.UpsertTerm(VocabularyTerm{
		Source:        "whisper kit",
		Target:        "WhisperKit",
		Scope:         "global",
		CaseSensitive: false,
		Enabled:       true,
		Note:          "SDK 专有名词",
	})
	if err != nil {
		t.Fatalf("UpsertTerm t1 failed: %v", err)
	}
	if t1.ID == "" {
		t.Fatalf("expected generated ID")
	}

	// 同 Scope 大小写不敏感重复冲突拒绝
	if _, err := mgr.UpsertTerm(VocabularyTerm{
		Source:  "Whisper Kit",
		Target:  "Other",
		Scope:   "global",
		Enabled: true,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate source, got %v", err)
	}

	// 实时替换生效
	out, changes := mgr.ApplyEnabledTerms("use whisper kit now", "")
	if out != "use WhisperKit now" || len(changes) != 1 {
		t.Fatalf("ApplyEnabledTerms got (%q, %d), want (%q, 1)", out, len(changes), "use WhisperKit now")
	}

	// 停用词条后不再生效
	if _, err := mgr.ToggleTerm(t1.ID, false); err != nil {
		t.Fatalf("ToggleTerm false failed: %v", err)
	}
	out2, _ := mgr.ApplyEnabledTerms("use whisper kit now", "")
	if out2 != "use whisper kit now" {
		t.Fatalf("disabled term still applied: %q", out2)
	}

	// 重新启用并编辑更新
	t1.Target = "VoxkiteSDK"
	t1.Enabled = true
	if _, err := mgr.UpsertTerm(t1); err != nil {
		t.Fatalf("UpsertTerm update failed: %v", err)
	}

	// 重启持久性
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	list := mgr2.ListTerms("voxkite")
	if len(list) != 1 || list[0].Target != "VoxkiteSDK" {
		t.Fatalf("unexpected reloaded terms: %+v", list)
	}

	// 删除词条
	if err := mgr2.DeleteTerm(t1.ID); err != nil {
		t.Fatalf("DeleteTerm failed: %v", err)
	}
	if len(mgr2.ListTerms("")) != 0 {
		t.Fatalf("expected 0 terms after delete")
	}
}

func TestHistoryDisabledByDefaultAndLifecycle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	// 默认关闭：AppendHistory 严格跳过且不创建 history.json
	res, err := mgr.AppendHistory(AppendHistoryRequest{
		Text:   "秘密语音内容",
		Mode:   "fast",
		Source: "dictation",
	})
	if err != nil {
		t.Fatalf("AppendHistory failed: %v", err)
	}
	if !res.Skipped || res.Saved {
		t.Fatalf("expected history skipped when disabled, got %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dir, historyFileName)); !os.IsNotExist(err) {
		t.Fatalf("history.json must not exist while history is disabled")
	}

	// 显式开启历史
	cfg, err := mgr.SetHistoryEnabled(true, false)
	if err != nil || !cfg.Enabled {
		t.Fatalf("SetHistoryEnabled(true) failed: cfg=%+v err=%v", cfg, err)
	}

	res1, err := mgr.AppendHistory(AppendHistoryRequest{
		Text:      "部署到生产集群",
		Mode:      "fast",
		Source:    "dictation",
		TargetApp: "Terminal",
	})
	if err != nil || !res1.Saved || res1.Item == nil {
		t.Fatalf("AppendHistory 1 failed: %+v err=%v", res1, err)
	}

	res2, err := mgr.AppendHistory(AppendHistoryRequest{
		Text:   "检查模型下载状态",
		Mode:   "smart",
		Source: "asr",
	})
	if err != nil || !res2.Saved {
		t.Fatalf("AppendHistory 2 failed: %+v err=%v", res2, err)
	}

	// 搜索与重启持久性
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatalf("reload failed: %v", err)
	}
	if items := mgr2.SearchHistory("集群"); len(items) != 1 || items[0].ID != res1.Item.ID {
		t.Fatalf("SearchHistory mismatch: %+v", items)
	}

	// 单条删除
	if err := mgr2.DeleteHistoryItem(res1.Item.ID); err != nil {
		t.Fatalf("DeleteHistoryItem failed: %v", err)
	}
	if items := mgr2.SearchHistory(""); len(items) != 1 {
		t.Fatalf("expected 1 item after delete, got %d", len(items))
	}

	// 关闭历史且不清除已有记录 -> 停止新记录但保留旧记录
	if _, err := mgr2.SetHistoryEnabled(false, false); err != nil {
		t.Fatalf("SetHistoryEnabled(false, false) failed: %v", err)
	}
	res3, err := mgr2.AppendHistory(AppendHistoryRequest{Text: "关闭后不应写入"})
	if err != nil || !res3.Skipped {
		t.Fatalf("expected skipped after disable, got %+v err=%v", res3, err)
	}
	if items := mgr2.SearchHistory(""); len(items) != 1 {
		t.Fatalf("expected 1 preserved item, got %d", len(items))
	}

	// 全部清除
	if err := mgr2.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory failed: %v", err)
	}
	if items := mgr2.SearchHistory(""); len(items) != 0 {
		t.Fatalf("expected 0 items after clear, got %d", len(items))
	}
}

func TestHistoryRetentionPruning(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	baseNow := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	mgr.nowFn = func() time.Time { return baseNow.Add(-10 * 24 * time.Hour) }

	if _, err := mgr.SetHistoryEnabled(true, false); err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	if _, err := mgr.AppendHistory(AppendHistoryRequest{Text: "10天前的旧记录"}); err != nil {
		t.Fatalf("append old failed: %v", err)
	}

	mgr.nowFn = func() time.Time { return baseNow }
	if _, err := mgr.AppendHistory(AppendHistoryRequest{Text: "今天的记录"}); err != nil {
		t.Fatalf("append new failed: %v", err)
	}

	// 设置保留 7 天，旧记录应被立即清理
	if _, err := mgr.SetHistoryRetention(7, 100); err != nil {
		t.Fatalf("SetHistoryRetention failed: %v", err)
	}
	items := mgr.SearchHistory("")
	if len(items) != 1 || items[0].Text != "今天的记录" {
		t.Fatalf("expected only today's item after pruning, got %+v", items)
	}
}

func TestPermissionsProbeAndWhitelist(t *testing.T) {
	checker := NewPermissionChecker()
	summary := checker.CheckAll()

	validStates := map[PermissionState]bool{
		StateGranted:       true,
		StateDenied:        true,
		StateNotDetermined: true,
		StateRestricted:    true,
		StateUnknown:       true,
	}
	for _, st := range []PermissionStatus{summary.Microphone, summary.Accessibility, summary.InputMonitoring} {
		if !validStates[st.State] {
			t.Fatalf("invalid permission state %q for %s", st.State, st.Kind)
		}
		if runtime.GOOS == "darwin" && st.SettingsURL == "" {
			t.Fatalf("darwin permission %s missing SettingsURL", st.Kind)
		}
	}

	// 非白名单 URL / 未知权限类型必须拒绝
	if err := checker.OpenSettings(PermissionKind("https://evil.example.com")); !errors.Is(err, ErrForbiddenURL) {
		t.Fatalf("expected ErrForbiddenURL for arbitrary url, got %v", err)
	}
	if err := checker.OpenSettings(PermissionKind("screen_recording")); !errors.Is(err, ErrForbiddenURL) {
		t.Fatalf("expected ErrForbiddenURL for unsupported kind, got %v", err)
	}

	if runtime.GOOS == "darwin" {
		var openedURL string
		var prompted []PermissionKind
		dc := &DarwinPermissionChecker{
			openCmd: func(url string) error {
				openedURL = url
				return nil
			},
			promptCmd: func(kind PermissionKind) {
				prompted = append(prompted, kind)
			},
		}
		if err := dc.OpenSettings(PermissionMicrophone); err != nil {
			t.Fatalf("OpenSettings microphone failed: %v", err)
		}
		if openedURL != "x-apple.systempreferences:com.apple.preference.security?Privacy_Microphone" {
			t.Fatalf("unexpected openedURL: %q", openedURL)
		}
		if len(prompted) != 1 || prompted[0] != PermissionMicrophone {
			t.Fatalf("expected promptCmd to be called with microphone, got %v", prompted)
		}
	}
}

func TestPreferencesModelCacheDirPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	def := mgr.GetPreferences()
	if def.General.ModelCacheDir != "" {
		t.Fatalf("expected default ModelCacheDir to be empty, got %q", def.General.ModelCacheDir)
	}

	customDir := filepath.Join(t.TempDir(), "models", "sub", "..")
	def.General.ModelCacheDir = "  " + customDir + "  "
	saved, err := mgr.SavePreferences(def)
	if err != nil {
		t.Fatalf("SavePreferences failed: %v", err)
	}
	expected := filepath.Clean(customDir)
	if saved.General.ModelCacheDir != expected {
		t.Fatalf("ModelCacheDir = %q, want %q", saved.General.ModelCacheDir, expected)
	}

	// 重启后应保持自定义模型目录
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager reload failed: %v", err)
	}
	if got := mgr2.GetPreferences().General.ModelCacheDir; got != expected {
		t.Fatalf("reloaded ModelCacheDir = %q, want %q", got, expected)
	}

	// 恢复默认（空串）
	saved.General.ModelCacheDir = "   "
	reset, err := mgr2.SavePreferences(saved)
	if err != nil {
		t.Fatalf("SavePreferences reset failed: %v", err)
	}
	if reset.General.ModelCacheDir != "" {
		t.Fatalf("expected reset ModelCacheDir to be empty, got %q", reset.General.ModelCacheDir)
	}
}

func TestPreferencesFontSizeAndServicePortValidation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	def := mgr.GetPreferences()
	if def.General.FontSize != DefaultFontSize {
		t.Fatalf("default FontSize = %d, want %d", def.General.FontSize, DefaultFontSize)
	}
	if def.General.ServicePort != 0 {
		t.Fatalf("default ServicePort = %d, want 0", def.General.ServicePort)
	}

	// 合法字号与自定义端口持久化
	def.General.FontSize = 20
	def.General.ServicePort = 19981
	saved, err := mgr.SavePreferences(def)
	if err != nil {
		t.Fatalf("SavePreferences failed: %v", err)
	}
	if saved.General.FontSize != 20 || saved.General.ServicePort != 19981 {
		t.Fatalf("unexpected saved values: %+v", saved.General)
	}

	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager reload failed: %v", err)
	}
	reloaded := mgr2.GetPreferences()
	if reloaded.General.FontSize != 20 || reloaded.General.ServicePort != 19981 {
		t.Fatalf("reloaded values mismatch: %+v", reloaded.General)
	}

	// 超出范围或未设置的 FontSize 应回退默认 17
	for _, invalidFont := range []int{0, 10, 14, 23, 30} {
		reloaded.General.FontSize = invalidFont
		normalized, err := mgr2.SavePreferences(reloaded)
		if err != nil {
			t.Fatalf("SavePreferences(FontSize=%d) unexpected err: %v", invalidFont, err)
		}
		if normalized.General.FontSize != DefaultFontSize {
			t.Fatalf("FontSize=%d normalized to %d, want %d", invalidFont, normalized.General.FontSize, DefaultFontSize)
		}
	}

	// 非法 ServicePort 应返回 ErrInvalidArgument
	for _, invalidPort := range []int{-1, 80, 1023, 65536} {
		bad := reloaded
		bad.General.ServicePort = invalidPort
		if _, err := mgr2.SavePreferences(bad); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("expected ErrInvalidArgument for ServicePort=%d, got %v", invalidPort, err)
		}
	}

	// 0 表示恢复默认端口
	reloaded.General.ServicePort = 0
	resetPort, err := mgr2.SavePreferences(reloaded)
	if err != nil {
		t.Fatalf("SavePreferences(ServicePort=0) failed: %v", err)
	}
	if resetPort.General.ServicePort != 0 {
		t.Fatalf("ServicePort = %d, want 0", resetPort.General.ServicePort)
	}
}

func TestAutoLoadModelsAndKeepResidentPersistence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	def := mgr.GetPreferences()
	if def.General.KeepModelsResident {
		t.Fatalf("KeepModelsResident should default to false")
	}
	if len(def.General.AutoLoadModels) != 0 {
		t.Fatalf("AutoLoadModels should default to empty, got %v", def.General.AutoLoadModels)
	}

	// 验证去重、空格裁剪、过滤空字符串以及 KeepModelsResident 持久化
	def.General.AutoLoadModels = []string{"  sensevoice-int8 ", "", "kokoro-int8-multi-lang-v1_1", "sensevoice-int8", "  "}
	def.General.KeepModelsResident = true
	saved, err := mgr.SavePreferences(def)
	if err != nil {
		t.Fatalf("SavePreferences failed: %v", err)
	}
	wantModels := []string{"sensevoice-int8", "kokoro-int8-multi-lang-v1_1"}
	if len(saved.General.AutoLoadModels) != len(wantModels) ||
		saved.General.AutoLoadModels[0] != wantModels[0] ||
		saved.General.AutoLoadModels[1] != wantModels[1] {
		t.Fatalf("AutoLoadModels = %v, want %v", saved.General.AutoLoadModels, wantModels)
	}
	if !saved.General.KeepModelsResident {
		t.Fatalf("expected KeepModelsResident = true")
	}

	// 重启后重新加载验证持久化
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager reload failed: %v", err)
	}
	reloaded := mgr2.GetPreferences()
	if !reloaded.General.KeepModelsResident {
		t.Fatalf("reloaded KeepModelsResident = false, want true")
	}
	if len(reloaded.General.AutoLoadModels) != 2 || reloaded.General.AutoLoadModels[0] != "sensevoice-int8" {
		t.Fatalf("reloaded AutoLoadModels = %v, want %v", reloaded.General.AutoLoadModels, wantModels)
	}
}

// --- D09 回归（审查 04）：过期历史不可复活（启动/定期/延长期限前按旧期限原子清理） ---

type fakeHistoryClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeHistoryClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeHistoryClock) Set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func (c *fakeHistoryClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func readHistoryFileText(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, historyFileName))
	if err != nil {
		t.Fatalf("read history.json: %v", err)
	}
	return string(data)
}

func TestHistoryExpiredNeverResurrectsAfterPermanentExtension(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	if mgr.GetHistoryConfig().Enabled {
		t.Fatalf("history must default to disabled")
	}
	clock := &fakeHistoryClock{now: time.Now().UTC().Add(-10 * 24 * time.Hour)}
	mgr.nowFn = clock.Now

	if _, err := mgr.SetHistoryEnabled(true, false); err != nil {
		t.Fatalf("enable history: %v", err)
	}
	if _, err := mgr.SetHistoryRetention(7, 100); err != nil {
		t.Fatalf("set retention 7d: %v", err)
	}
	if _, err := mgr.AppendHistory(AppendHistoryRequest{Text: "过期不应复活的历史文本"}); err != nil {
		t.Fatalf("append history: %v", err)
	}
	if got := mgr.SearchHistory("复活"); len(got) != 1 {
		t.Fatalf("expected 1 item before expiry, got %d", len(got))
	}

	// 第 8 天（相对条目已 8 天、保留期 7 天）：查询为空。
	clock.Advance(8 * 24 * time.Hour)
	if got := mgr.SearchHistory(""); len(got) != 0 {
		t.Fatalf("expected 0 items after expiry, got %d", len(got))
	}

	// 延长期限为永久（0 天）绝不能恢复已过期条目，且磁盘必须已原子清理。
	if _, err := mgr.SetHistoryRetention(0, 100); err != nil {
		t.Fatalf("extend retention to permanent: %v", err)
	}
	if got := mgr.SearchHistory("复活"); len(got) != 0 {
		t.Fatalf("expired history resurrected after permanent extension: %+v", got)
	}
	if text := readHistoryFileText(t, dir); strings.Contains(text, "过期不应复活的历史文本") {
		t.Fatalf("expired history still persisted on disk after extension:\n%s", text)
	}

	// 启动清理：新建 Manager 后过期条目仍不可见且磁盘已清理。
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatalf("reload manager: %v", err)
	}
	mgr2.nowFn = clock.Now
	if got := mgr2.SearchHistory(""); len(got) != 0 {
		t.Fatalf("expired history visible after reload, got %+v", got)
	}
}

func TestHistoryStartupPrunePersistsToDisk(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	clock := &fakeHistoryClock{now: time.Now().UTC().Add(-10 * 24 * time.Hour)}
	mgr.nowFn = clock.Now
	if _, err := mgr.SetHistoryEnabled(true, false); err != nil {
		t.Fatalf("enable history: %v", err)
	}
	if _, err := mgr.SetHistoryRetention(7, 100); err != nil {
		t.Fatalf("set retention: %v", err)
	}
	if _, err := mgr.AppendHistory(AppendHistoryRequest{Text: "启动时应清理的历史"}); err != nil {
		t.Fatalf("append history: %v", err)
	}

	// 模拟重启：第 9 天新建 Manager 时必须按旧期限清理并原子落盘。
	clock.Advance(9 * 24 * time.Hour)
	mgr2, err := NewManager(dir)
	if err != nil {
		t.Fatalf("reload manager: %v", err)
	}
	mgr2.nowFn = clock.Now
	if got := mgr2.SearchHistory("启动时"); len(got) != 0 {
		t.Fatalf("expired history survived startup, got %+v", got)
	}
	if text := readHistoryFileText(t, dir); strings.Contains(text, "启动时应清理的历史") {
		t.Fatalf("startup prune did not persist to disk:\n%s", text)
	}
}

func TestHistoryPruneFailureVisibleAndNoResurrection(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	clock := &fakeHistoryClock{now: time.Now().UTC().Add(-10 * 24 * time.Hour)}
	mgr.nowFn = clock.Now
	if _, err := mgr.SetHistoryEnabled(true, false); err != nil {
		t.Fatalf("enable history: %v", err)
	}
	if _, err := mgr.SetHistoryRetention(7, 100); err != nil {
		t.Fatalf("set retention: %v", err)
	}
	if _, err := mgr.AppendHistory(AppendHistoryRequest{Text: "写入失败时也不应复活"}); err != nil {
		t.Fatalf("append history: %v", err)
	}
	clock.Advance(8 * 24 * time.Hour)

	// 注入落盘失败：history.json 替换为目录，原子 Rename 必然失败。
	histPath := filepath.Join(dir, historyFileName)
	if err := os.Remove(histPath); err != nil {
		t.Fatalf("remove history file: %v", err)
	}
	if err := os.Mkdir(histPath, DirPermission); err != nil {
		t.Fatalf("mkdir history path: %v", err)
	}
	defer os.RemoveAll(histPath)

	if _, err := mgr.SetHistoryRetention(0, 100); err == nil {
		t.Fatalf("expected visible error when prune persistence fails")
	}
	if cfg := mgr.GetHistoryConfig(); cfg.RetentionDays != 7 {
		t.Fatalf("retention changed despite prune failure: %+v", cfg)
	}
	if got := mgr.SearchHistory("写入失败"); len(got) != 0 {
		t.Fatalf("expired history visible after failed prune: %+v", got)
	}
	if err := mgr.HistoryCleanupError(); err == nil {
		t.Fatalf("expected HistoryCleanupError to be visible after failed prune")
	}
	if err := mgr.PruneExpiredHistory(); err == nil || mgr.HistoryCleanupError() == nil {
		t.Fatal("重试仍无法落盘时清理错误不应消失")
	}
	if err := os.Remove(histPath); err != nil {
		t.Fatal(err)
	}
	if err := mgr.PruneExpiredHistory(); err != nil || mgr.HistoryCleanupError() != nil {
		t.Fatalf("恢复写权限后应完成清理: %v", err)
	}
	if info, err := os.Stat(histPath); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("重试后未落盘: %v", err)
	}
}

func TestHistoryPeriodicPrunerWithFakeClockAndStop(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	clock := &fakeHistoryClock{now: time.Now().UTC().Add(-10 * 24 * time.Hour)}
	mgr.nowFn = clock.Now
	if _, err := mgr.SetHistoryEnabled(true, false); err != nil {
		t.Fatalf("enable history: %v", err)
	}
	if _, err := mgr.SetHistoryRetention(7, 100); err != nil {
		t.Fatalf("set retention: %v", err)
	}
	if _, err := mgr.AppendHistory(AppendHistoryRequest{Text: "定期清理应删除的历史"}); err != nil {
		t.Fatalf("append history: %v", err)
	}

	mgr.StartHistoryPruner(5 * time.Millisecond)
	defer mgr.StopHistoryPruner()

	clock.Advance(8 * 24 * time.Hour)
	// 轮询磁盘直至定时器真正完成清理并原子落盘（仅查询过滤为空不算完成）。
	deadline := time.Now().Add(3 * time.Second)
	persisted := false
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(filepath.Join(dir, historyFileName))
		if err == nil && !strings.Contains(string(data), "定期清理应删除的历史") {
			persisted = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !persisted {
		t.Fatalf("periodic prune did not persist to disk within deadline")
	}
	if got := mgr.SearchHistory("定期清理"); len(got) != 0 {
		t.Fatalf("periodic pruner did not remove expired history: %+v", got)
	}

	// 停止定时器必须可重复调用且不阻塞。
	mgr.StopHistoryPruner()
	mgr.StopHistoryPruner()
}

func TestRewriteProtectionDefaultsValidationAndLegacySave(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}

	// 1. 默认值必须为 strict
	def := mgr.GetPreferences()
	if def.TextProcessing.RewriteProtection != "strict" {
		t.Fatalf("default RewriteProtection = %q, want strict", def.TextProcessing.RewriteProtection)
	}

	// 2. 老配置 JSON 缺 rewriteProtection 字段，加载后视为 strict
	legacyJSON := `{"version":1,"textProcessing":{"defaultMode":"smart"}}`
	if err := os.WriteFile(filepath.Join(dir, preferencesFileName), []byte(legacyJSON), FilePermission); err != nil {
		t.Fatalf("write legacy json: %v", err)
	}
	mgrLegacy, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager legacy reload failed: %v", err)
	}
	if got := mgrLegacy.GetPreferences().TextProcessing.RewriteProtection; got != "strict" {
		t.Fatalf("legacy RewriteProtection = %q, want strict", got)
	}

	// 3. 保存 balanced 并重启恢复
	p := mgrLegacy.GetPreferences()
	p.TextProcessing.RewriteProtection = "balanced"
	saved, err := mgrLegacy.SavePreferences(p)
	if err != nil {
		t.Fatalf("SavePreferences(balanced) failed: %v", err)
	}
	if saved.TextProcessing.RewriteProtection != "balanced" {
		t.Fatalf("saved RewriteProtection = %q, want balanced", saved.TextProcessing.RewriteProtection)
	}
	mgrReloaded, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager reload balanced failed: %v", err)
	}
	if got := mgrReloaded.GetPreferences().TextProcessing.RewriteProtection; got != "balanced" {
		t.Fatalf("reloaded RewriteProtection = %q, want balanced", got)
	}

	// 4. 旧偏好保存（缺 rewriteProtection 字段，即空值）不可误重置已选 balanced
	legacySave := mgrReloaded.GetPreferences()
	legacySave.General.Language = "en"
	legacySave.TextProcessing.RewriteProtection = ""
	savedLegacy, err := mgrReloaded.SavePreferences(legacySave)
	if err != nil {
		t.Fatalf("SavePreferences(missing rewriteProtection) failed: %v", err)
	}
	if savedLegacy.TextProcessing.RewriteProtection != "balanced" {
		t.Fatalf("legacy save overwrote balanced to %q", savedLegacy.TextProcessing.RewriteProtection)
	}
	if got := mgrReloaded.GetPreferences().TextProcessing.RewriteProtection; got != "balanced" {
		t.Fatalf("mgr RewriteProtection after legacy save = %q, want balanced", got)
	}

	// 5. 显式切回 strict 可正常生效
	backStrict := mgrReloaded.GetPreferences()
	backStrict.TextProcessing.RewriteProtection = "strict"
	savedStrict, err := mgrReloaded.SavePreferences(backStrict)
	if err != nil {
		t.Fatalf("SavePreferences(strict) failed: %v", err)
	}
	if savedStrict.TextProcessing.RewriteProtection != "strict" {
		t.Fatalf("saved strict = %q, want strict", savedStrict.TextProcessing.RewriteProtection)
	}

	// 5b. 显式保存 off 并重启重读；旧偏好缺字段不覆盖 off
	offPrefs := mgrReloaded.GetPreferences()
	offPrefs.TextProcessing.RewriteProtection = RewriteProtectionOff
	savedOff, err := mgrReloaded.SavePreferences(offPrefs)
	if err != nil {
		t.Fatalf("SavePreferences(off) failed: %v", err)
	}
	if savedOff.TextProcessing.RewriteProtection != RewriteProtectionOff {
		t.Fatalf("saved RewriteProtection = %q, want off", savedOff.TextProcessing.RewriteProtection)
	}
	mgrOffReloaded, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager reload off failed: %v", err)
	}
	if got := mgrOffReloaded.GetPreferences().TextProcessing.RewriteProtection; got != RewriteProtectionOff {
		t.Fatalf("reloaded RewriteProtection = %q, want off", got)
	}
	legacyOff := mgrOffReloaded.GetPreferences()
	legacyOff.General.Language = "zh-CN"
	legacyOff.TextProcessing.RewriteProtection = ""
	savedLegacyOff, err := mgrOffReloaded.SavePreferences(legacyOff)
	if err != nil {
		t.Fatalf("SavePreferences(missing rewriteProtection) from off failed: %v", err)
	}
	if savedLegacyOff.TextProcessing.RewriteProtection != RewriteProtectionOff {
		t.Fatalf("legacy save overwrote off to %q", savedLegacyOff.TextProcessing.RewriteProtection)
	}

	// 6. 未知值拒绝（SavePreferences 与磁盘加载均拒绝）
	bad := mgrReloaded.GetPreferences()
	bad.TextProcessing.RewriteProtection = "loose"
	if _, err := mgrReloaded.SavePreferences(bad); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("SavePreferences(unknown) err = %v, want ErrInvalidArgument", err)
	}
	badJSON := `{"version":1,"textProcessing":{"defaultMode":"fast","rewriteProtection":"relaxed"}}`
	if err := os.WriteFile(filepath.Join(dir, preferencesFileName), []byte(badJSON), FilePermission); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if _, err := NewManager(dir); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("NewManager(unknown rewriteProtection) err = %v, want ErrInvalidArgument", err)
	}
}

func TestD03_CaptionPunctuationPreferences(t *testing.T) {
	dir := t.TempDir()
	mgr, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	if got := mgr.GetPreferences().Audio.CaptionPunctuation; got != "auto" {
		t.Fatalf("default CaptionPunctuation = %q, want auto", got)
	}

	// 兼容旧配置 JSON（缺失 captionPunctuation 字段），加载时缺省为 auto
	legacyJSON := `{"version":1,"audio":{"inputDeviceId":"","outputDeviceId":"","autoGain":false}}`
	if err := os.WriteFile(filepath.Join(dir, preferencesFileName), []byte(legacyJSON), FilePermission); err != nil {
		t.Fatalf("write legacy json: %v", err)
	}
	mgrLegacy, err := NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager legacy reload failed: %v", err)
	}
	if got := mgrLegacy.GetPreferences().Audio.CaptionPunctuation; got != "auto" {
		t.Fatalf("legacy CaptionPunctuation = %q, want auto", got)
	}

	// 合法值 raw / accurate / auto 均可保存并持久化恢复
	for _, val := range []string{"raw", "accurate", "auto"} {
		p := mgrLegacy.GetPreferences()
		p.Audio.CaptionPunctuation = val
		saved, err := mgrLegacy.SavePreferences(p)
		if err != nil {
			t.Fatalf("SavePreferences(%q) failed: %v", val, err)
		}
		if saved.Audio.CaptionPunctuation != val {
			t.Fatalf("saved CaptionPunctuation = %q, want %q", saved.Audio.CaptionPunctuation, val)
		}
		reloaded, err := NewManager(dir)
		if err != nil {
			t.Fatalf("NewManager reload(%q) failed: %v", val, err)
		}
		if got := reloaded.GetPreferences().Audio.CaptionPunctuation; got != val {
			t.Fatalf("reloaded CaptionPunctuation = %q, want %q", got, val)
		}
	}

	// 非法非空值拒绝（保存与加载均拒绝）
	for _, badVal := range []string{"smart", "AUTO", "none", "invalid"} {
		bad := mgrLegacy.GetPreferences()
		bad.Audio.CaptionPunctuation = badVal
		if _, err := mgrLegacy.SavePreferences(bad); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("SavePreferences(%q) err = %v, want ErrInvalidArgument", badVal, err)
		}
	}
	badJSON := `{"version":1,"audio":{"captionPunctuation":"smart"}}`
	if err := os.WriteFile(filepath.Join(dir, preferencesFileName), []byte(badJSON), FilePermission); err != nil {
		t.Fatalf("write bad json: %v", err)
	}
	if _, err := NewManager(dir); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("NewManager(unknown captionPunctuation) err = %v, want ErrInvalidArgument", err)
	}
}
