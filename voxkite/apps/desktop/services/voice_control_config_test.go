package services

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

func TestVoiceControlTemporaryResultNotCached(t *testing.T) {
	s := NewDictationService(nil, nil, nil, platform.Adapter{})
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	s.handleCoordinatorState(dictation.SessionSnapshot{SelectedText: "ordinary"})
	if text, err := s.CopyLastResult(); text != "ordinary" || err != nil {
		t.Fatalf("ordinary result lost: %v", err)
	}
	// A late callback can arrive after the user dismissed the terminal snapshot.
	s.handleCoordinatorState(dictation.SessionSnapshot{SelectedText: "cancelled", TransientResult: true})
	if text, err := s.CopyLastResult(); text != "" || err == nil {
		t.Fatal("result accessible outside the canceled session")
	}
}

func TestVoiceControlPreferenceContract(t *testing.T) {
	dir := t.TempDir()
	open := func() (*DictationService, *preferences.Manager) {
		m, err := preferences.NewManager(dir)
		if err != nil {
			t.Fatal(err)
		}
		svc := NewDictationService(nil, nil, NewPreferenceService(m, &fakePermissionChecker{}), platform.Adapter{})
		t.Cleanup(func() {
			if err := svc.Close(); err != nil {
				t.Error(err)
			}
		})
		return svc, m
	}
	s, m := open()
	stale := m.GetPreferences()
	if cfg := s.GetConfig(); cfg.VoiceCommands != "off" || cfg.VoiceCommandLanguage != "zh-en" {
		t.Fatal("voice commands must be opt-in")
	}
	lastLanguage := "zh-en"
	for _, mode := range []string{"zh", "off", "en", "off", "zh-en", "off"} {
		if mode != "off" {
			lastLanguage = mode
		}
		if err := s.SetVoiceCommands(mode); err != nil {
			t.Fatal(err)
		}
		if _, err := m.SavePreferences(stale); err != nil {
			t.Fatal(err)
		}
		if err := s.SetVoiceCommands("auto"); err == nil {
			t.Fatal("unsupported mode accepted")
		}
		reopened, _ := open()
		cfg := reopened.GetConfig()
		if cfg.VoiceCommandLanguage != lastLanguage || cfg.Hotkey != s.GetConfig().Hotkey || cfg.TextMode != stale.TextProcessing.DefaultMode {
			t.Fatalf("preference drift after %s: %q", mode, cfg.VoiceCommandLanguage)
		}
		if got := cfg.VoiceCommands; got != mode {
			t.Fatalf("saved %q, got %q", mode, got)
		}
	}
}

func TestVoiceControlLegacyAndFailedSave(t *testing.T) {
	for _, data := range []string{`{"version":1,"dictation":{"toggleEnabled":true}}`, `{"version":1,"dictation":{"voiceCommands":"future","voiceCommandLanguage":"future"}}`} {
		dir := t.TempDir()
		path := filepath.Join(dir, "preferences.json")
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		m, err := preferences.NewManager(dir)
		if err != nil {
			t.Fatal(err)
		}
		if cfg := m.GetPreferences().Dictation; cfg.VoiceCommands != "off" || cfg.VoiceCommandLanguage != "zh-en" {
			t.Fatal("unexpected opt-in")
		}
		if err := m.SetVoiceCommands("en"); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".bak"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := m.SetVoiceCommands("off"); err == nil {
			t.Fatal("expected atomic rename failure")
		}
		if cfg := m.GetPreferences().Dictation; cfg.VoiceCommands != "en" || cfg.VoiceCommandLanguage != "en" {
			t.Fatal("failed change applied")
		}
	}
}
