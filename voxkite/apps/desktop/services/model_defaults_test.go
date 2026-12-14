package services

import (
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"os"
	"strings"
	"testing"
)

func TestModelDefaults(t *testing.T) {
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := mgr.GetPreferences()
	p.Audio.ASRModel = "parakeet-tdt-0.6b-v3-int8"
	p.Audio.LLMModel = "qwen3.5-0.8b-q4-k-m"
	if _, err = mgr.SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	rt := &RuntimeService{}
	rt.SetPreferenceService(&PreferenceService{mgr: mgr})
	s := &SpeechService{runtime: rt}
	if id, e := s.resolveASRModel(""); e != nil || id != p.Audio.ASRModel {
		t.Fatal(id, e)
	}
	if id, e := s.resolveASRModel("sensevoice-int8"); e != nil || id != "sensevoice-int8" {
		t.Fatal(id, e)
	}
	path, e := writeManagedServeConfigWithTimeoutsParakeet(t.TempDir(), "300s", "300s", "", false, false, rt.cleanupModel)
	if e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(path)
	if e != nil || !strings.Contains(string(data), "model: "+p.Audio.LLMModel+"\n") {
		t.Fatal(string(data), e)
	}
	p.Audio.LLMModel = "bad\nmodels:"
	if _, err = mgr.SavePreferences(p); err == nil {
		t.Fatal("invalid model accepted")
	}
}
