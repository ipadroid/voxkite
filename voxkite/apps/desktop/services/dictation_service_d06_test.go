package services

import (
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

type d06FakeHUD struct {
	mu    sync.Mutex
	shows []platform.HudViewState
	hides int
}

func (h *d06FakeHUD) Show(s platform.HudViewState) {
	h.mu.Lock()
	h.shows = append(h.shows, s)
	h.mu.Unlock()
}
func (h *d06FakeHUD) Hide() {
	h.mu.Lock()
	h.hides++
	h.mu.Unlock()
}
func (h *d06FakeHUD) SetNonActivating() {}
func (h *d06FakeHUD) counts() (int, int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.shows), h.hides
}

// 07：Stop 结果选择——Raw 仅取真正 RawText；Fast/Smart/Rewrite 优先 SelectedText，原文保留。
func TestD06_SelectDictationStopText(t *testing.T) {
	ev := ASRTextEvent{Text: "123.", RawText: "raw 123。", SelectedText: "123."}

	raw, selected := selectDictationStopText("raw", ev)
	if raw != "raw 123。" || selected != "raw 123。" {
		t.Fatalf("raw: raw=%q selected=%q, want both raw 123。", raw, selected)
	}
	for _, mode := range []string{"fast", "smart", "rewrite", ""} {
		raw, selected = selectDictationStopText(mode, ev)
		if raw != "raw 123。" || selected != "123." {
			t.Fatalf("%q: raw=%q selected=%q", mode, raw, selected)
		}
	}
	// 无 SelectedText 时回退 Text，但 Raw 模式仍只认 RawText。
	ev2 := ASRTextEvent{Text: "normalized", RawText: "true raw"}
	_, selected = selectDictationStopText("fast", ev2)
	if selected != "normalized" {
		t.Fatalf("fast fallback selected=%q", selected)
	}
	_, selected = selectDictationStopText("raw", ev2)
	if selected != "true raw" {
		t.Fatalf("raw selected=%q, want true raw", selected)
	}
}

// 08（服务侧）：PreviewHUD 应驱动真实原生 HUD；HideHUDPreview 应收起原生 HUD。
func TestD06_PreviewHUDDrivesNativeHUD(t *testing.T) {
	dir := t.TempDir()
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	rtSvc := NewRuntimeService(RuntimeConfig{})
	svc := NewDictationService(NewSpeechService(rtSvc, NewAudioService(nil)), NewRewriteService(rtSvc), prefSvc, platform.Adapter{
		HUD:       &d06FakeHUD{},
		Focus:     &stubServiceFocus{},
		Deliverer: &stubServiceDeliverer{},
	})
	defer svc.Close()
	hud := svc.adapter.HUD.(*d06FakeHUD)

	svc.PreviewHUD("recording")
	shows, _ := hud.counts()
	if shows == 0 {
		t.Fatal("PreviewHUD 未驱动原生 HUD 显示")
	}
	hud.mu.Lock()
	first := hud.shows[0]
	hud.mu.Unlock()
	if first.State != "recording" || first.PreviewText == "" {
		t.Fatalf("原生 HUD 预览状态异常: %+v", first)
	}
	svc.HideHUDPreview()
	_, hides := hud.counts()
	if hides == 0 {
		t.Fatal("HideHUDPreview 未收起原生 HUD")
	}
}
