package services

import (
	"os"
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/internal/wake"
)

func TestWakeCommandsCustom(t *testing.T) {
	dir := t.TempDir()
	m, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeService(RuntimeConfig{ModelCacheDir: dir})
	svc := NewDictationService(NewSpeechService(rt, nil), nil, NewPreferenceService(m, &fakePermissionChecker{}), platform.Adapter{})
	defer svc.Close()
	if got := svc.SetWakeEnabled(true); got.Enabled || got.Reason != "commands" {
		t.Fatalf("%+v", got)
	}
	if err := svc.SetVoiceCommands("en"); err != nil {
		t.Fatal(err)
	}
	if got := svc.SetWakeEnabled(true); got.Enabled || got.Reason != "model" {
		t.Fatalf("%+v", got)
	}
	stale := m.GetPreferences()
	p := wake.Defaults()
	p.ZH.Finish = "发送文字"
	p.EN.Cancel = "Discard this"
	if c := svc.SetVoicePhrases(p); c.Error != "" || c.Current != p {
		t.Fatalf("%+v", c)
	}
	bad := p
	bad.EN.Wake = "Please listen"
	if c := svc.SetVoicePhrases(bad); c.Error != "model" || c.Current != p {
		t.Fatalf("%+v", c)
	}
	bad = p
	bad.ZH.Cancel = p.ZH.Finish
	if c := svc.SetVoicePhrases(bad); c.Error != "duplicate" || c.Current != p {
		t.Fatalf("%+v", c)
	}
	if _, err := m.SavePreferences(stale); err != nil {
		t.Fatal(err)
	}
	m, err = preferences.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	if m.GetPreferences().Dictation.VoicePhrases != p {
		t.Fatal("custom commands not saved")
	}
	if c := svc.SetVoicePhrases(wake.Defaults()); c.Current != wake.Defaults() {
		t.Fatal("reset failed")
	}
}

func TestWakeCustomPhones(t *testing.T) {
	dir := os.Getenv("VOXKITE_WAKE_MODEL")
	if dir == "" {
		t.Skip("set VOXKITE_WAKE_MODEL")
	}
	p := wake.Defaults()
	p.EN.Wake = "start dictation"
	p.ZH.Wake = "开始听写"
	zh, en, field := wakePhones(dir, p)
	if field != "" || zh != "k āi sh ǐ t īng x iě" || en != "S T AA1 R T D IH0 K T EY1 SH AH0 N" {
		t.Fatalf("%q %q %q", zh, en, field)
	}
	p.EN.Wake = "Hello zzzzzqqq"
	if _, _, field := wakePhones(dir, p); field != "en.wake" {
		t.Fatal("unpronounceable word accepted")
	}
}
