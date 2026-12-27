package services

import (
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

// D12 回修 09：预览（PreviewHUD）与执行共用冻结逻辑——命中应用 Profile 的模式在预览中可见；
// 未命中时预览也强制 Fast（绝不预告全局 Smart 会调用 LLM）。
func TestD12PreviewHUDUsesFrozenProfileMode(t *testing.T) {
	dir := t.TempDir()
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	rtSvc := NewRuntimeService(RuntimeConfig{})
	svc := NewDictationService(NewSpeechService(rtSvc, NewAudioService(nil)), NewRewriteService(rtSvc), prefSvc, platform.Adapter{
		HUD: &d06FakeHUD{}, Focus: &stubServiceFocus{}, Deliverer: &stubServiceDeliverer{},
	})
	defer svc.Close()

	pm, err := preferences.NewProfileManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	profileSvc := NewProfileService(pm, &stubServiceFocus{})
	svc.SetProfileService(profileSvc)

	if _, err := profileSvc.UpsertProfile(preferences.AppProfile{
		BundleID: "com.test.app", AppName: "TestApp", TextMode: "smart", Enabled: true,
	}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	if got := svc.PreviewHUD("recording").TextMode; got != "smart" {
		t.Fatalf("preview must show frozen hit smart, got %q", got)
	}

	// 删除命中规则后：全局改为 smart，可信已识别应用无匹配规则时，预览继承全局 smart（与执行一致）。
	if err := svc.UpdateMode("smart"); err != nil {
		t.Fatalf("UpdateMode: %v", err)
	}
	profiles, err := profileSvc.ListProfiles()
	if err != nil || len(profiles) != 1 {
		t.Fatalf("ListProfiles: %v %+v", err, profiles)
	}
	if err := profileSvc.DeleteProfile(profiles[0].ID); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if got := svc.PreviewHUD("recording").TextMode; got != "smart" {
		t.Fatalf("preview after no_matching_profile must inherit global smart, got %q", got)
	}
}
