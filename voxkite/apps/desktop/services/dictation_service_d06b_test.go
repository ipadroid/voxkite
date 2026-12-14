package services

import (
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

type d06bBlockingFocus struct {
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func (f *d06bBlockingFocus) CaptureTarget() (platform.TargetInfo, error) {
	f.once.Do(func() { close(f.entered) })
	<-f.gate
	return platform.TargetInfo{PID: 7, Verified: true, IsEditable: true}, nil
}

func (f *d06bBlockingFocus) VerifyTarget(platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: true}, nil
}

// 3：活跃会话期间的 HUD 预览/收起不得隐藏或覆盖原生 HUD；终态后预览恢复可用，手动复制保留。
func TestD06B_PreviewDoesNotHideActiveSessionHUD(t *testing.T) {
	dir := t.TempDir()
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	prefSvc := NewPreferenceService(mgr, nil)
	rtSvc := NewRuntimeService(RuntimeConfig{})
	blocking := &d06bBlockingFocus{entered: make(chan struct{}), gate: make(chan struct{})}
	hud := &d06FakeHUD{}
	svc := NewDictationService(
		NewSpeechService(rtSvc, NewAudioService(nil)),
		NewRewriteService(rtSvc), prefSvc,
		platform.Adapter{Focus: blocking, Deliverer: &stubServiceDeliverer{}, HUD: hud},
	)
	defer svc.Close()
	defer func() {
		select {
		case <-blocking.gate:
		default:
			close(blocking.gate)
		}
	}()

	if _, err := svc.StartManual(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("capture not entered; session not active")
	}

	// 活跃（preparing）期间预览不得驱动原生面板，收起也不得隐藏它。
	// （会话自身的 Preparing 同步计 1 次 Show，预览不得在此基础上增加。）
	showsBefore, hidesBefore := hud.counts()
	svc.PreviewHUD("recording")
	if shows, _ := hud.counts(); shows != showsBefore {
		t.Fatalf("active-session preview changed native HUD shows %d -> %d", showsBefore, shows)
	}
	svc.HideHUDPreview()
	if _, hides := hud.counts(); hides != hidesBefore {
		t.Fatalf("active-session hide changed native HUD hides %d -> %d", hidesBefore, hides)
	}

	close(blocking.gate)
	// 会话因 SpeechService 未连接而进入终态失败后，预览恢复可用。
	deadline := time.Now().Add(3 * time.Second)
	for svc.GetState().State == "preparing" || svc.GetState().State == "recording" {
		if time.Now().After(deadline) {
			t.Fatal("session did not reach terminal")
		}
		time.Sleep(10 * time.Millisecond)
	}
	showsAtTerminal, _ := hud.counts()
	svc.PreviewHUD("recording")
	if shows, _ := hud.counts(); shows != showsAtTerminal+1 {
		t.Fatalf("terminal preview shows=%d, want %d", shows, showsAtTerminal+1)
	}
}
