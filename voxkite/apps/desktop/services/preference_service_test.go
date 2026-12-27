package services

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

type fakePermissionChecker struct {
	opened []preferences.PermissionKind
}

func (f *fakePermissionChecker) CheckMicrophone() preferences.PermissionStatus {
	return preferences.PermissionStatus{Kind: preferences.PermissionMicrophone, State: preferences.StateGranted, Granted: true}
}

func (f *fakePermissionChecker) CheckAccessibility() preferences.PermissionStatus {
	return preferences.PermissionStatus{Kind: preferences.PermissionAccessibility, State: preferences.StateDenied, Granted: false}
}

func (f *fakePermissionChecker) CheckInputMonitoring() preferences.PermissionStatus {
	return preferences.PermissionStatus{Kind: preferences.PermissionInputMonitoring, State: preferences.StateDenied, Granted: false}
}

func (f *fakePermissionChecker) CheckAll() preferences.PermissionSummary {
	return preferences.PermissionSummary{
		Microphone:      f.CheckMicrophone(),
		Accessibility:   f.CheckAccessibility(),
		InputMonitoring: f.CheckInputMonitoring(),
		Platform:        "darwin/test",
	}
}

func (f *fakePermissionChecker) OpenSettings(kind preferences.PermissionKind) error {
	switch kind {
	case preferences.PermissionMicrophone, preferences.PermissionAccessibility, preferences.PermissionInputMonitoring:
		f.opened = append(f.opened, kind)
		return nil
	default:
		return preferences.ErrForbiddenURL
	}
}

func TestPreferenceServiceEndToEnd(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	checker := &fakePermissionChecker{}
	svc := NewPreferenceService(mgr, checker)

	// 1. 默认配置与保存
	prefs, err := svc.GetPreferences()
	if err != nil {
		t.Fatalf("GetPreferences failed: %v", err)
	}
	if prefs.TextProcessing.DefaultMode != "fast" {
		t.Fatalf("DefaultMode = %q, want fast", prefs.TextProcessing.DefaultMode)
	}
	prefs.General.Language = "en"
	saved, err := svc.SavePreferences(prefs)
	if err != nil || saved.General.Language != "en" {
		t.Fatalf("SavePreferences failed: saved=%+v err=%v", saved, err)
	}

	// 2. 词典 CRUD 与实时替换
	term, err := svc.UpsertTerm(preferences.VocabularyTerm{
		Source:  "k8s",
		Target:  "Kubernetes",
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("UpsertTerm failed: %v", err)
	}
	applied, err := svc.ApplyEnabledTerms("deploy to k8s", "")
	if err != nil || applied != "deploy to Kubernetes" {
		t.Fatalf("ApplyEnabledTerms got (%q, %v)", applied, err)
	}
	if _, err := svc.UpsertTerm(preferences.VocabularyTerm{Source: "K8S", Target: "Dup", Enabled: true}); err == nil {
		t.Fatalf("expected conflict error")
	} else {
		var se *ServiceError
		if !errors.As(err, &se) || se.Code != "CONFLICT" {
			t.Fatalf("expected CONFLICT ServiceError, got %v", err)
		}
	}
	if _, err := svc.ToggleTerm(term.ID, false); err != nil {
		t.Fatalf("ToggleTerm failed: %v", err)
	}
	if len(svc.ExportVocabularyRules()) != 0 {
		t.Fatalf("expected 0 enabled rules after toggle off")
	}
	if err := svc.DeleteTerm(term.ID); err != nil {
		t.Fatalf("DeleteTerm failed: %v", err)
	}

	// 3. 历史默认关闭与开启生命周期
	res, err := svc.AppendHistory(preferences.AppendHistoryRequest{Text: "ignored"})
	if err != nil || !res.Skipped {
		t.Fatalf("expected skipped when disabled, got %+v err=%v", res, err)
	}
	if _, err := svc.SetHistoryEnabled(true, false); err != nil {
		t.Fatalf("SetHistoryEnabled failed: %v", err)
	}
	res2, err := svc.AppendHistory(preferences.AppendHistoryRequest{Text: "hello voxkite", Mode: "fast"})
	if err != nil || !res2.Saved {
		t.Fatalf("expected saved when enabled, got %+v err=%v", res2, err)
	}
	items, err := svc.SearchHistory("voxkite")
	if err != nil || len(items) != 1 {
		t.Fatalf("SearchHistory failed: items=%+v err=%v", items, err)
	}
	if err := svc.ClearHistory(); err != nil {
		t.Fatalf("ClearHistory failed: %v", err)
	}

	// 4. 权限检测与受控设置 URL 校验
	perms := svc.GetPermissions()
	if !perms.Microphone.Granted || perms.Accessibility.Granted {
		t.Fatalf("unexpected permissions: %+v", perms)
	}
	if err := svc.OpenSystemPermissionSettings("microphone"); err != nil {
		t.Fatalf("OpenSystemPermissionSettings microphone failed: %v", err)
	}
	if err := svc.OpenSystemPermissionSettings("http://bad.local"); err == nil {
		t.Fatalf("expected error for non-whitelisted kind")
	} else {
		var se *ServiceError
		if !errors.As(err, &se) || se.Code != "FORBIDDEN_URL" {
			t.Fatalf("expected FORBIDDEN_URL ServiceError, got %v", err)
		}
	}
}

// --- D09 回归（审查 17/B8）：性能偏好保存需经统一事务应用，BUSY 时回滚已存偏好且同值可重试 ---

func TestPreferenceServiceSavePerformanceBusyRollbackThenRetry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	svc := NewPreferenceService(mgr, &fakePermissionChecker{})

	var calls int
	var lastSeconds int
	var lastProfile string
	busy := true
	svc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
		calls++
		lastProfile = profile
		lastSeconds = idleSeconds
		if busy {
			return &ServiceError{Code: "BUSY", Message: "当前有活动任务，请稍后再试", Retryable: true}
		}
		return nil
	})

	prefs, err := svc.GetPreferences()
	if err != nil {
		t.Fatalf("GetPreferences failed: %v", err)
	}
	prefs.Performance.Profile = "eco"
	prefs.Performance.IdleUnloadEnabled = true
	prefs.Performance.IdleUnloadSeconds = 120

	if _, err := svc.SavePreferences(prefs); err == nil {
		t.Fatalf("expected BUSY error from performance applier")
	} else {
		var se *ServiceError
		if !errors.As(err, &se) || se.Code != "BUSY" {
			t.Fatalf("expected BUSY ServiceError, got %v", err)
		}
	}
	if calls != 1 || lastProfile != "eco" || lastSeconds != 120 {
		t.Fatalf("applier calls=%d profile=%q seconds=%d, want 1/eco/120", calls, lastProfile, lastSeconds)
	}
	// 回滚：已保存偏好不得冒充生效值。
	if got := mgr.GetPreferences(); got.Performance.IdleUnloadSeconds != 300 || got.Performance.Profile != "balanced" {
		t.Fatalf("prefs not rolled back after BUSY: %+v", got.Performance)
	}

	// 同值重试：必须再次真正调用 applier。
	busy = false
	saved, err := svc.SavePreferences(prefs)
	if err != nil {
		t.Fatalf("retry SavePreferences failed: %v", err)
	}
	if calls != 2 {
		t.Fatalf("retry did not re-invoke applier, calls=%d", calls)
	}
	if saved.Performance.IdleUnloadSeconds != 120 || saved.Performance.Profile != "eco" {
		t.Fatalf("retry saved prefs mismatch: %+v", saved.Performance)
	}
	if got := mgr.GetPreferences(); got.Performance.IdleUnloadSeconds != 120 {
		t.Fatalf("retry did not persist idle seconds: %+v", got.Performance)
	}
}

func TestPreferenceServiceSaveRewriteProtectionValidationAndRollback(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	svc := NewPreferenceService(mgr, &fakePermissionChecker{})

	var calls int
	busy := true
	svc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
		calls++
		if busy {
			return &ServiceError{Code: "BUSY", Message: "当前有活动任务，请稍后再试", Retryable: true}
		}
		return nil
	})

	// 未知值拒绝且不触发应用
	bad, err := svc.GetPreferences()
	if err != nil {
		t.Fatalf("GetPreferences failed: %v", err)
	}
	bad.TextProcessing.RewriteProtection = "invalid"
	if _, err := svc.SavePreferences(bad); err == nil {
		t.Fatalf("expected INVALID_ARGUMENT error")
	} else {
		var se *ServiceError
		if !errors.As(err, &se) || se.Code != "INVALID_ARGUMENT" {
			t.Fatalf("expected INVALID_ARGUMENT, got %v", err)
		}
	}
	if calls != 0 {
		t.Fatalf("invalid RewriteProtection must not invoke applier, calls=%d", calls)
	}

	// BUSY 时回滚 RewriteProtection
	next, _ := svc.GetPreferences()
	next.TextProcessing.RewriteProtection = "balanced"
	if _, err := svc.SavePreferences(next); err == nil {
		t.Fatalf("expected BUSY error")
	}
	if got := mgr.GetPreferences().TextProcessing.RewriteProtection; got != "strict" {
		t.Fatalf("RewriteProtection not rolled back after BUSY: got %q, want strict", got)
	}

	// 解除 BUSY 后重试成功
	busy = false
	saved, err := svc.SavePreferences(next)
	if err != nil {
		t.Fatalf("retry SavePreferences failed: %v", err)
	}
	if saved.TextProcessing.RewriteProtection != "balanced" {
		t.Fatalf("saved RewriteProtection = %q, want balanced", saved.TextProcessing.RewriteProtection)
	}

	// 旧偏好保存（缺 rewriteProtection）不误重置已选 balanced
	legacy, _ := svc.GetPreferences()
	legacy.TextProcessing.RewriteProtection = ""
	legacy.General.Language = "en"
	savedLegacy, err := svc.SavePreferences(legacy)
	if err != nil {
		t.Fatalf("legacy SavePreferences failed: %v", err)
	}
	if savedLegacy.TextProcessing.RewriteProtection != "balanced" {
		t.Fatalf("legacy SavePreferences reset balanced to %q", savedLegacy.TextProcessing.RewriteProtection)
	}

	// off 合法保存并持久化；缺字段旧保存不覆盖 off
	offReq := savedLegacy
	offReq.TextProcessing.RewriteProtection = preferences.RewriteProtectionOff
	savedOff, err := svc.SavePreferences(offReq)
	if err != nil {
		t.Fatalf("SavePreferences(off) failed: %v", err)
	}
	if savedOff.TextProcessing.RewriteProtection != preferences.RewriteProtectionOff {
		t.Fatalf("saved RewriteProtection = %q, want off", savedOff.TextProcessing.RewriteProtection)
	}
	legacyAfterOff := savedOff
	legacyAfterOff.TextProcessing.RewriteProtection = ""
	legacyAfterOff.General.Language = "zh-CN"
	savedLegacyOff, err := svc.SavePreferences(legacyAfterOff)
	if err != nil {
		t.Fatalf("legacy SavePreferences after off failed: %v", err)
	}
	if savedLegacyOff.TextProcessing.RewriteProtection != preferences.RewriteProtectionOff {
		t.Fatalf("legacy SavePreferences reset off to %q", savedLegacyOff.TextProcessing.RewriteProtection)
	}
}
