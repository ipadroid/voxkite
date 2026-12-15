package services

import (
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

func TestCatalogASRPreferencesAndRouting(t *testing.T) {
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := NewPreferenceService(mgr, &fakePermissionChecker{})
	rt := &RuntimeService{}
	rt.SetPreferenceService(p)
	models := []ModelResidencyInfo{
		{ID: "short-variant", Task: "asr", Capabilities: []string{"true_streaming"}, State: "ready"},
		{ID: "other-language", Task: "asr", Capabilities: []string{"offline"}, State: "ready"},
		{ID: "not-asr", Task: "tts", Capabilities: []string{"true_streaming"}, State: "ready"},
		{ID: "not-allowed", Task: "asr", Capabilities: []string{"true_streaming"}, Verification: "blocked"},
	}
	rt.snapshot.Models = models
	rt.snapshot.Capabilities = deriveCapabilities(models)
	if got := rt.snapshot.Capabilities.ASR.ModelID; got != "other-language" {
		t.Errorf("ordinary ASR default %q", got)
	}
	prefs := mgr.GetPreferences()
	prefs.Audio.CaptionModel = "short-variant"
	prefs.Audio.ASRModel = "other-language"
	prefs.Audio.DictationModel = "other-language"
	if _, err := p.SavePreferences(prefs); err != nil {
		t.Fatalf("known catalog-backed choices rejected: %v", err)
	}

	if got, err := rt.streamingChoice(""); err != nil || got != "short-variant" {
		t.Fatalf("saved caption route: %s %v", got, err)
	}
	if _, err := rt.streamingChoice("other-language"); err == nil {
		t.Fatal("offline model accepted for streaming")
	}
	if _, err := rt.streamingChoice("not-allowed"); err == nil {
		t.Fatal("blocked model accepted for streaming")
	}
	restored, err := preferences.NewManager(mgr.BaseDir())
	if err != nil || restored.GetPreferences().Audio.CaptionModel != "short-variant" {
		t.Fatal("choice not retained after restart", err)
	}
	for _, id := range []string{"other-language", "not-asr", "not-allowed", "not-listed"} {
		invalid := prefs
		invalid.Audio.CaptionModel = id
		if _, e := p.SavePreferences(invalid); e == nil {
			t.Errorf("invalid caption choice %q accepted", id)
		}
	}
	invalid := prefs
	invalid.Audio.DictationModel = "short-variant"
	if _, e := p.SavePreferences(invalid); e == nil {
		t.Error("true streaming allowed for dictation")
	}
	svc := NewSpeechService(rt, NewAudioService(&fakeCaptureProvider{}))
	if _, e := svc.resolveASRModel("short-variant"); e == nil {
		t.Error("offline accepted a streaming model")
	}
	if _, e := svc.resolveASRModel("other-language"); e != nil {
		t.Fatal(e)
	}
}

func TestCatalogASRBeforeSnapshot(t *testing.T) {
	rt := &RuntimeService{}
	rt.cfg.CatalogPath = filepath.Join("..", "..", "..", "models", "catalog.json")
	const stream = "x-asr-160ms-streaming-zipformer-zh-en-punct-int8"
	if got, err := rt.streamingChoice(stream); err != nil || got != stream {
		t.Fatalf("cold caption choice: %s %v", got, err)
	}
	if _, err := rt.offlineChoice(stream); err == nil {
		t.Fatal("cold offline picker accepted streaming model")
	}
	if got, err := rt.streamingChoice(""); err != nil || got != defaultStreamingASR {
		t.Fatalf("wrong default: %s %v", got, err)
	}
}
