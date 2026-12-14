package preferences

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

func TestProfileManager_PersistenceAndPermissions(t *testing.T) {
	dir := t.TempDir()
	pm, err := NewProfileManager(dir)
	if err != nil {
		t.Fatalf("NewProfileManager failed: %v", err)
	}

	created, err := pm.UpsertProfile(AppProfile{
		BundleID: "com.microsoft.VSCode",
		AppName:  "Visual Studio Code",
		TextMode: "smart",
		Language: "zh",
		VocabTag: "dev",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("UpsertProfile failed: %v", err)
	}
	if created.ID == "" {
		t.Fatal("expected generated profile ID")
	}

	filePath := filepath.Join(dir, profilesFileName)
	info, err := os.Stat(filePath)
	if err != nil {
		t.Fatalf("stat %s failed: %v", filePath, err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 file perm, got %o", info.Mode().Perm())
	}

	// 重新加载并验证持久化内容
	reloaded, err := NewProfileManager(dir)
	if err != nil {
		t.Fatalf("reload ProfileManager failed: %v", err)
	}
	list := reloaded.ListProfiles()
	if len(list) != 1 || list[0].BundleID != "com.microsoft.VSCode" || list[0].TextMode != "smart" {
		t.Fatalf("unexpected reloaded profiles: %+v", list)
	}

	// 切换启停状态
	toggled, err := reloaded.ToggleProfile(created.ID, false)
	if err != nil || toggled.Enabled {
		t.Fatalf("ToggleProfile failed: toggled=%+v err=%v", toggled, err)
	}

	// 删除
	if err := reloaded.DeleteProfile(created.ID); err != nil {
		t.Fatalf("DeleteProfile failed: %v", err)
	}
	if len(reloaded.ListProfiles()) != 0 {
		t.Fatalf("expected empty profile list after delete")
	}
}

func TestProfileManager_ResolveProfileSafety(t *testing.T) {
	pm, err := NewProfileManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewProfileManager failed: %v", err)
	}

	_, err = pm.UpsertProfile(AppProfile{
		BundleID: "com.microsoft.VSCode",
		AppName:  "VS Code",
		TextMode: "rewrite",
		Language: "en",
		VocabTag: "coding",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("UpsertProfile failed: %v", err)
	}
	_, err = pm.UpsertProfile(AppProfile{
		BundleID: "com.apple.Notes",
		AppName:  "Notes",
		TextMode: "smart",
		Enabled:  false, // 未启用
	})
	if err != nil {
		t.Fatalf("UpsertProfile notes failed: %v", err)
	}

	// 1. 密码框/受保护字段必须强制回退 fast，即使命中 BundleID
	resSecure := pm.ResolveProfile(platform.TargetInfo{
		PID:           100,
		BundleID:      "com.microsoft.VSCode",
		AppName:       "VS Code",
		IsEditable:    true,
		IsSecureField: true,
		Verified:      true,
		CapturedAt:    time.Now(),
	})
	if resSecure.Matched || resSecure.TextMode != "fast" || resSecure.UsesLLM || resSecure.FallbackReason != FallbackReasonSecureField {
		t.Fatalf("secure field must force fast fallback, got %+v", resSecure)
	}

	// 2. 目标未验证或应用识别失败必须强制回退 fast
	resUnverified := pm.ResolveProfile(platform.TargetInfo{
		PID:        101,
		BundleID:   "com.microsoft.VSCode",
		AppName:    "VS Code",
		Verified:   false,
		CapturedAt: time.Now(),
	})
	if resUnverified.Matched || resUnverified.TextMode != "fast" || resUnverified.UsesLLM {
		t.Fatalf("unverified target must force fast fallback, got %+v", resUnverified)
	}

	resEmpty := pm.ResolveProfile(platform.TargetInfo{})
	if resEmpty.Matched || resEmpty.TextMode != "fast" || resEmpty.UsesLLM {
		t.Fatalf("empty target must force fast fallback, got %+v", resEmpty)
	}

	// 3. 命中已启用规则时返回显式配置模式
	resMatched := pm.ResolveProfile(platform.TargetInfo{
		PID:        102,
		BundleID:   "com.microsoft.vscode", // 大小写不敏感匹配
		AppName:    "VS Code",
		IsEditable: true,
		Verified:   true,
	})
	if !resMatched.Matched || resMatched.TextMode != "rewrite" || !resMatched.UsesLLM || resMatched.Language != "en" || resMatched.VocabTag != "coding" {
		t.Fatalf("expected matched rewrite profile, got %+v", resMatched)
	}

	// 4. 命中未启用规则或未知应用时必须回退 fast
	resDisabled := pm.ResolveProfile(platform.TargetInfo{
		PID:        103,
		BundleID:   "com.apple.Notes",
		AppName:    "Notes",
		IsEditable: true,
		Verified:   true,
	})
	if resDisabled.Matched || resDisabled.TextMode != "fast" || resDisabled.UsesLLM || resDisabled.FallbackReason != FallbackReasonNoMatch {
		t.Fatalf("disabled profile must fallback to fast, got %+v", resDisabled)
	}

	resUnknown := pm.ResolveProfile(platform.TargetInfo{
		PID:        104,
		BundleID:   "com.example.Unknown",
		AppName:    "UnknownApp",
		IsEditable: true,
		Verified:   true,
	})
	if resUnknown.Matched || resUnknown.TextMode != "fast" || resUnknown.UsesLLM {
		t.Fatalf("unknown app must fallback to fast, got %+v", resUnknown)
	}
}
