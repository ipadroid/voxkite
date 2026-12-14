//go:build darwin && cgo

package platform

import (
	"errors"
	"testing"
)

func TestDarwinPasteboardConditionalRestore(t *testing.T) {
	// 1. 正常写入与条件恢复
	res := ProbePasteboardConditionalRestore(false)
	t.Logf("pasteboard normal restore: before=%d afterWrite=%d afterRestore=%d restored=%v",
		res.ChangeBefore, res.ChangeAfterWrite, res.ChangeAfterRestore, res.Restored)
	if res.ChangeAfterWrite <= res.ChangeBefore {
		t.Fatalf("expected changeCount to increment after write: before=%d after=%d", res.ChangeBefore, res.ChangeAfterWrite)
	}
	if !res.Restored {
		t.Fatalf("expected conditional restore to succeed when changeCount matches")
	}

	// 2. 并发用户复制后，绝不覆盖用户新内容
	concurrent := ProbePasteboardConditionalRestore(true)
	t.Logf("pasteboard concurrent copy: before=%d afterWrite=%d afterRestore=%d restored=%v preservedUser=%v",
		concurrent.ChangeBefore, concurrent.ChangeAfterWrite, concurrent.ChangeAfterRestore, concurrent.Restored, concurrent.PreservedUserContent)
	if concurrent.Restored {
		t.Fatalf("expected conditional restore to skip when changeCount changed")
	}
	if !concurrent.PreservedUserContent {
		t.Fatalf("expected user concurrent clipboard content to be preserved")
	}
}

func TestDarwinFocusInspectorProbe(t *testing.T) {
	adapter := NewPlatformAdapter()
	target, err := adapter.Focus.CaptureTarget()
	t.Logf("capture target: pid=%d bundle=%q app=%q role=%q verified=%v secure=%v reason=%q err=%v",
		target.PID, target.BundleID, target.AppName, target.ElementRole, target.Verified, target.IsSecureField, target.Reason, err)

	if target.PID <= 0 && !errors.Is(err, ErrPermissionDenied) && !errors.Is(err, ErrTargetUnverified) {
		t.Fatalf("unexpected capture target result: %+v, err=%v", target, err)
	}
}

func TestDarwinEventTapLifecycle(t *testing.T) {
	adapter := NewPlatformAdapter()
	err := adapter.Hotkey.Register(HotkeyConfig{
		PTTHotkey:     "RightOption",
		ToggleHotkey:  "Option+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
	})
	if errors.Is(err, ErrPermissionDenied) {
		t.Logf("CGEventTap create returned permission denied (expected when terminal lacks Input Monitoring/Accessibility): %v", err)
		_ = adapter.Hotkey.Close()
		return
	}
	if err != nil {
		t.Fatalf("unexpected Register error: %v", err)
	}
	t.Logf("CGEventTap created and running successfully")
	if err := adapter.Hotkey.Unregister(); err != nil {
		t.Fatalf("Unregister failed: %v", err)
	}
	if err := adapter.Hotkey.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
}

func TestDarwinNonActivatingPanelProbe(t *testing.T) {
	res := ProbeNonActivatingPanel()
	t.Logf("NSPanel probe: nonActivating=%v floating=%v allSpaces=%v frontBefore=%d frontAfter=%d",
		res.NonActivating, res.FloatingLevel, res.CanJoinAllSpaces, res.FrontmostPIDBefore, res.FrontmostPIDAfter)
	if !res.NonActivating {
		t.Fatalf("expected NSPanel to have NSWindowStyleMaskNonactivatingPanel")
	}
	if !res.FloatingLevel {
		t.Fatalf("expected NSPanel to have NSFloatingWindowLevel")
	}
	if res.FrontmostPIDBefore != 0 && res.FrontmostPIDAfter != res.FrontmostPIDBefore {
		t.Fatalf("NSPanel stole focus: before=%d after=%d", res.FrontmostPIDBefore, res.FrontmostPIDAfter)
	}
}
