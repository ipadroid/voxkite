package services

import (
	"errors"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

type modeCountingHotkey struct {
	events   chan platform.HotkeyEvent
	regCalls atomic.Int32
}

func (h *modeCountingHotkey) Register(platform.HotkeyConfig) error {
	h.regCalls.Add(1)
	return nil
}
func (h *modeCountingHotkey) Events() <-chan platform.HotkeyEvent { return h.events }
func (h *modeCountingHotkey) Unregister() error                   { return nil }
func (h *modeCountingHotkey) Close() error                        { return nil }

type modeConfigurableFocus struct {
	target       platform.TargetInfo
	err          error
	captureCalls atomic.Int32
}

func (f *modeConfigurableFocus) CaptureTarget() (platform.TargetInfo, error) {
	f.captureCalls.Add(1)
	return f.target, f.err
}
func (f *modeConfigurableFocus) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: true}, nil
}

// 验证 PreviewHUD 与正式会话在全局 rewrite + 无规则/命中/不可信/安全字段下的模式一致性。
func TestD06Mode_PreviewHUDMatchesExecutionPolicy(t *testing.T) {
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	p, err := prefSvc.GetPreferences()
	if err != nil {
		t.Fatal(err)
	}
	p.TextProcessing.DefaultMode = "rewrite"
	if _, err := prefSvc.SavePreferences(p); err != nil {
		t.Fatal(err)
	}

	rtSvc := NewRuntimeService(RuntimeConfig{})
	focus := &modeConfigurableFocus{
		target: platform.TargetInfo{PID: 1, BundleID: "com.apple.Notes", AppName: "Notes", Verified: true, IsEditable: true},
	}
	svc := NewDictationService(NewSpeechService(rtSvc, NewAudioService(nil)), NewRewriteService(rtSvc), prefSvc, platform.Adapter{
		HUD: &d06FakeHUD{}, Focus: focus, Deliverer: &stubServiceDeliverer{},
	})
	defer svc.Close()

	pm, err := preferences.NewProfileManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	profileSvc := NewProfileService(pm, focus)
	svc.SetProfileService(profileSvc)

	// 1. 可信可编辑已知应用、无匹配规则 -> 继承全局 rewrite，且仅读取一次真实目标。
	beforeCalls := focus.captureCalls.Load()
	if got := svc.PreviewHUD("recording").TextMode; got != "rewrite" {
		t.Fatalf("trusted no_matching_profile preview=%q want rewrite", got)
	}
	if gotCalls := focus.captureCalls.Load() - beforeCalls; gotCalls != 1 {
		t.Fatalf("PreviewHUD must capture target exactly once, got %d", gotCalls)
	}

	// 1b. 若 ProfileService 的 focus 与 adapter.Focus 不同，仍以 ProfileService 的 focus 单次读取为准，绝不构造信任。
	svcFocusOnly := &modeConfigurableFocus{
		target: platform.TargetInfo{PID: 2, BundleID: "com.apple.Safari", AppName: "Safari", Verified: true, IsEditable: false},
	}
	svc.SetProfileService(NewProfileService(pm, svcFocusOnly))
	if got := svc.PreviewHUD("recording").TextMode; got != "fast" {
		t.Fatalf("non-editable profile focus preview=%q want fast", got)
	}
	if gotCalls := svcFocusOnly.captureCalls.Load(); gotCalls != 1 {
		t.Fatalf("ProfileService focus must be captured once, got %d", gotCalls)
	}
	// nil focus 安全回退 fast。
	svc.SetProfileService(NewProfileService(pm, nil))
	if got := svc.PreviewHUD("recording").TextMode; got != "fast" {
		t.Fatalf("nil profile focus preview=%q want fast", got)
	}
	svc.SetProfileService(profileSvc)

	// 2. 命中应用规则 raw -> 覆盖全局 rewrite。
	prof, err := profileSvc.UpsertProfile(preferences.AppProfile{
		BundleID: "com.apple.Notes", AppName: "Notes", TextMode: "raw", Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.PreviewHUD("recording").TextMode; got != "raw" {
		t.Fatalf("hit raw preview=%q want raw", got)
	}
	if err := profileSvc.DeleteProfile(prof.ID); err != nil {
		t.Fatal(err)
	}

	// 3. 异常/安全字段/不可编辑/无标识 -> 一律回退 fast。
	fallbackTargets := []struct {
		name   string
		target platform.TargetInfo
		err    error
	}{
		{"unverified", platform.TargetInfo{PID: 1, BundleID: "com.apple.Notes", AppName: "Notes", Verified: false, IsEditable: true}, nil},
		{"non-editable", platform.TargetInfo{PID: 1, BundleID: "com.apple.Notes", AppName: "Notes", Verified: true, IsEditable: false}, nil},
		{"secure role", platform.TargetInfo{PID: 1, BundleID: "com.apple.Notes", AppName: "Notes", ElementRole: "AXSecureTextField", Verified: true, IsEditable: true}, nil},
		{"secure subrole", platform.TargetInfo{PID: 1, BundleID: "com.apple.Notes", AppName: "Notes", ElementSubrole: "AXSecureTextField", Verified: true, IsEditable: true}, nil},
		{"no identity", platform.TargetInfo{PID: 1, Verified: true, IsEditable: true}, nil},
		{"capture error", platform.TargetInfo{}, platform.ErrTargetUnverified},
	}
	for _, tc := range fallbackTargets {
		t.Run(tc.name, func(t *testing.T) {
			focus.target = tc.target
			focus.err = tc.err
			if got := svc.PreviewHUD("recording").TextMode; got != "fast" {
				t.Fatalf("%s preview=%q want fast", tc.name, got)
			}
		})
	}
}

// 验证 PreferenceService.SavePreferences 事务成功后同步 Coordinator 默认文字模式，
// 失败回滚时不更新，不重注册热键，且不影响活跃会话。
func TestD06Mode_PreferenceSaveSyncsCoordinatorWithoutHotkeyReregister(t *testing.T) {
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	hk := &modeCountingHotkey{events: make(chan platform.HotkeyEvent, 4)}
	rtSvc := NewRuntimeService(RuntimeConfig{})
	svc := NewDictationService(NewSpeechService(rtSvc, NewAudioService(nil)), NewRewriteService(rtSvc), prefSvc, platform.Adapter{
		Hotkey: hk, HUD: &d06FakeHUD{}, Focus: &stubServiceFocus{}, Deliverer: &stubServiceDeliverer{},
	})
	defer svc.Close()

	if err := svc.StartHotkeyListener(); err != nil {
		t.Fatalf("StartHotkeyListener: %v", err)
	}
	if hk.regCalls.Load() != 1 {
		t.Fatalf("expected 1 Register call on startup, got %d", hk.regCalls.Load())
	}

	// 1. 事务失败（perfApplier 报错回滚）不得影响 Coordinator 当前模式。
	prefSvc.SetPerformanceApplier(func(string, bool, int, bool) error {
		return errors.New("busy")
	})
	p, err := prefSvc.GetPreferences()
	if err != nil {
		t.Fatal(err)
	}
	p.TextProcessing.DefaultMode = "rewrite"
	if _, err := prefSvc.SavePreferences(p); err == nil {
		t.Fatal("expected SavePreferences to fail when perfApplier fails")
	}
	if got := svc.GetState().TextMode; got != "fast" {
		t.Fatalf("failed SavePreferences must not mutate coordinator mode, got %q", got)
	}

	// 2. 事务成功后同步到 Coordinator，且不重注册热键、不覆盖热键配置。
	prefSvc.SetPerformanceApplier(nil)
	p.TextProcessing.DefaultMode = "rewrite"
	if _, err := prefSvc.SavePreferences(p); err != nil {
		t.Fatalf("SavePreferences: %v", err)
	}
	if got := svc.GetState().TextMode; got != "rewrite" {
		t.Fatalf("saved mode must sync to coordinator, got %q", got)
	}
	if hk.regCalls.Load() != 1 {
		t.Fatalf("SavePreferences must not re-register hotkey, regCalls=%d", hk.regCalls.Load())
	}

	// 3. UpdateMode 同样不重注册热键。
	if err := svc.UpdateMode("smart"); err != nil {
		t.Fatalf("UpdateMode: %v", err)
	}
	if got := svc.GetState().TextMode; got != "smart" {
		t.Fatalf("UpdateMode must sync to coordinator, got %q", got)
	}
	if hk.regCalls.Load() != 1 {
		t.Fatalf("UpdateMode must not re-register hotkey, regCalls=%d", hk.regCalls.Load())
	}
}
