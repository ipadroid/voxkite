package services

import (
	"errors"
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

type stubProfileFocus struct {
	target platform.TargetInfo
	err    error
}

func (s *stubProfileFocus) CaptureTarget() (platform.TargetInfo, error) {
	return s.target, s.err
}

func (s *stubProfileFocus) VerifyTarget(expected platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: true, Current: expected}, nil
}

func TestProfileService_CRUDAndSafeResolve(t *testing.T) {
	pm, err := preferences.NewProfileManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewProfileManager failed: %v", err)
	}
	focus := &stubProfileFocus{
		target: platform.TargetInfo{
			PID:        200,
			BundleID:   "com.apple.Terminal",
			AppName:    "Terminal",
			IsEditable: true,
			Verified:   true,
		},
	}
	svc := NewProfileService(pm, focus)

	created, err := svc.UpsertProfile(preferences.AppProfile{
		BundleID: "com.apple.Terminal",
		AppName:  "Terminal",
		TextMode: "smart",
		Language: "en",
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("UpsertProfile failed: %v", err)
	}

	resolved := svc.ResolveActiveTarget()
	if !resolved.Matched || resolved.TextMode != "smart" || !resolved.UsesLLM {
		t.Fatalf("expected smart profile for Terminal, got %+v", resolved)
	}

	// 焦点识别失败时必须回退 fast
	focus.err = errors.New("ax failed")
	fallback := svc.ResolveActiveTarget()
	if fallback.Matched || fallback.TextMode != "fast" || fallback.UsesLLM {
		t.Fatalf("expected fast fallback on focus error, got %+v", fallback)
	}

	// 密码框必须回退 fast
	focus.err = nil
	focus.target.IsSecureField = true
	secureFallback := svc.ResolveActiveTarget()
	if secureFallback.Matched || secureFallback.TextMode != "fast" || secureFallback.UsesLLM {
		t.Fatalf("expected fast fallback on secure field, got %+v", secureFallback)
	}

	if err := svc.DeleteProfile(created.ID); err != nil {
		t.Fatalf("DeleteProfile failed: %v", err)
	}
	list, err := svc.ListProfiles()
	if err != nil || len(list) != 0 {
		t.Fatalf("expected empty list after delete, got len=%d err=%v", len(list), err)
	}
}
