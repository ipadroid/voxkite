package preferences

import "testing"

func TestWakeOptIn(t *testing.T) {
	dir := t.TempDir()
	open := func() *Manager {
		m, err := NewManager(dir)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := open()
	stale := m.GetPreferences()
	if stale.Dictation.WakeEnabled || m.SetWakeEnabled(true) == nil {
		t.Fatal("wake needs explicit commands")
	}
	if err := m.SetVoiceCommands("zh-en"); err != nil {
		t.Fatal(err)
	}
	stale.Dictation.WakeEnabled = true
	if p, err := m.SavePreferences(stale); err != nil || p.Dictation.WakeEnabled {
		t.Fatal("generic save enabled microphone", err)
	}
	if err := m.SetWakeEnabled(true); err != nil {
		t.Fatal(err)
	}
	stale.Dictation.WakeEnabled = false
	if _, err := m.SavePreferences(stale); err != nil {
		t.Fatal(err)
	}
	if !open().GetPreferences().Dictation.WakeEnabled {
		t.Fatal("lost opt-in")
	}
	for _, lang := range []string{"en", "off", "zh"} {
		if err := m.SetVoiceCommands(lang); err != nil {
			t.Fatal(err)
		}
	}
	if open().GetPreferences().Dictation.WakeEnabled {
		t.Fatal("re-enabling commands must not re-enable listening")
	}
}
