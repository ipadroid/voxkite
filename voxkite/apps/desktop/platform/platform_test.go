package platform

import (
	"errors"
	"testing"
)

func TestParseHotkeySpec(t *testing.T) {
	validCases := []struct {
		raw       string
		singleMod bool
		modOnly   string
		key       string
	}{
		{"RightOption", true, "RightOption", ""},
		{"leftalt", true, "LeftOption", ""},
		{"Fn", true, "Fn", ""},
		{"Option+Space", false, "", "Space"},
		{"ctrl+shift+k", false, "", "K"},
		{"Cmd+F12", false, "", "F12"},
	}
	for _, tc := range validCases {
		spec, err := ParseHotkeySpec(tc.raw)
		if err != nil {
			t.Fatalf("ParseHotkeySpec(%q) failed: %v", tc.raw, err)
		}
		if spec.IsSingleMod != tc.singleMod {
			t.Fatalf("ParseHotkeySpec(%q) IsSingleMod=%v, want %v", tc.raw, spec.IsSingleMod, tc.singleMod)
		}
		if spec.ModifierOnly != tc.modOnly {
			t.Fatalf("ParseHotkeySpec(%q) ModifierOnly=%q, want %q", tc.raw, spec.ModifierOnly, tc.modOnly)
		}
		if spec.Key != tc.key {
			t.Fatalf("ParseHotkeySpec(%q) Key=%q, want %q", tc.raw, spec.Key, tc.key)
		}
	}

	invalidCases := []string{"", "   ", "Space", "UnknownMod+Space", "Option+UnknownKey"}
	for _, raw := range invalidCases {
		if _, err := ParseHotkeySpec(raw); !errors.Is(err, ErrHotkeyInvalid) {
			t.Fatalf("ParseHotkeySpec(%q) error=%v, want ErrHotkeyInvalid", raw, err)
		}
	}
}

func TestDetectHotkeyConflicts(t *testing.T) {
	// 1. 相同热键冲突
	conflicts := DetectHotkeyConflicts(HotkeyConfig{
		PTTHotkey:     "Option+Space",
		ToggleHotkey:  "alt+space",
		PTTEnabled:    true,
		ToggleEnabled: true,
	})
	if len(conflicts) != 1 || conflicts[0].Code != "duplicate" || conflicts[0].Severity != "error" {
		t.Fatalf("expected duplicate error conflict, got %+v", conflicts)
	}

	// 2. 系统保留键警告
	conflicts = DetectHotkeyConflicts(HotkeyConfig{
		PTTHotkey:     "RightOption",
		ToggleHotkey:  "Cmd+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
	})
	if len(conflicts) != 1 || conflicts[0].Code != "system_reserved" || conflicts[0].Severity != "warning" {
		t.Fatalf("expected system_reserved warning conflict, got %+v", conflicts)
	}

	// 3. 默认推荐配置无冲突
	conflicts = DetectHotkeyConflicts(HotkeyConfig{
		PTTHotkey:     "RightOption",
		ToggleHotkey:  "Option+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
	})
	if len(conflicts) != 0 {
		t.Fatalf("expected zero conflicts for default bindings, got %+v", conflicts)
	}
}
