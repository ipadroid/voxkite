package services

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/dictation"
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

func d06bLastHUDShowSessionID(h *d06FakeHUD) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.shows) == 0 {
		return ""
	}
	return h.shows[len(h.shows)-1].SessionID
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
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Fake Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	speechSvc := NewSpeechService(rtSvc, NewAudioService(capProv))
	speechSvc.clientFactory = func() (SpeechClient, error) {
		return nil, errors.New("mock speech backend disconnected")
	}

	blocking := &d06bBlockingFocus{entered: make(chan struct{}), gate: make(chan struct{})}
	var closeGateOnce sync.Once
	closeGate := func() { closeGateOnce.Do(func() { close(blocking.gate) }) }

	hud := &d06FakeHUD{}
	svc := NewDictationService(
		speechSvc,
		NewRewriteService(rtSvc), prefSvc,
		platform.Adapter{Focus: blocking, Deliverer: &stubServiceDeliverer{}, HUD: hud},
	)
	defer svc.Close()
	defer closeGate()

	recordingCh := make(chan dictation.SessionSnapshot, 4)
	failedCh := make(chan dictation.SessionSnapshot, 4)
	svc.SetEmitFunc(func(eventName string, payload any) {
		if eventName != EventDictationState {
			return
		}
		snap, ok := payload.(dictation.SessionSnapshot)
		if !ok || snap.SessionID == "hud-preview" {
			return
		}
		switch snap.State {
		case dictation.StateRecording:
			select {
			case recordingCh <- snap:
			default:
			}
		case dictation.StateFailed:
			select {
			case failedCh <- snap:
			default:
			}
		}
	})

	if _, err := svc.StartManual(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-blocking.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("capture not entered; session not active")
	}
	select {
	case <-recordingCh:
	case <-time.After(2 * time.Second):
		t.Fatal("recording event not emitted; native HUD baseline not synced")
	}

	// 活跃（recording 且阻塞在 focus）期间预览不得驱动原生面板，收起也不得隐藏它。
	// （会话自身的 Recording 同步计 1 次 Show，预览不得在此基础上增加。）
	showsBefore, hidesBefore := hud.counts()
	if showsBefore != 1 {
		t.Fatalf("active-session baseline shows=%d, want 1", showsBefore)
	}
	svc.PreviewHUD("recording")
	if shows, _ := hud.counts(); shows != showsBefore {
		t.Fatalf("active-session preview changed native HUD shows %d -> %d", showsBefore, shows)
	}
	svc.HideHUDPreview()
	if _, hides := hud.counts(); hides != hidesBefore {
		t.Fatalf("active-session hide changed native HUD hides %d -> %d", hidesBefore, hides)
	}

	closeGate()
	// 等待非 preview 的 failed 事件（Coordinator.emitState 先同步原生 HUD 再回调 OnState）。
	select {
	case <-failedCh:
	case <-time.After(3 * time.Second):
		t.Fatal("session did not emit failed event")
	}

	showsAtTerminal, _ := hud.counts()
	svc.PreviewHUD("recording")
	if shows, _ := hud.counts(); shows != showsAtTerminal+1 {
		t.Fatalf("terminal preview shows=%d, want %d", shows, showsAtTerminal+1)
	}
	if got := d06bLastHUDShowSessionID(hud); got != "hud-preview" {
		t.Fatalf("last HUD show sessionID=%q, want %q", got, "hud-preview")
	}
}
