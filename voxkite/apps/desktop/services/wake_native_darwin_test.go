package services

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/internal/wake"
)

// testNativeWake uses the same isolated daemon, test-only preferences and
// synthetic clips as TestVoiceControlNativeContract. No physical input/output.
func testNativeWake(t *testing.T, rt *RuntimeService, mgr *preferences.Manager, clips map[string][]byte) {
	provider := &fakeCaptureProvider{capacity: 16000 * 18}
	prefs := NewPreferenceService(mgr, &fakePermissionChecker{})
	sp := NewSpeechService(rt, NewAudioService(provider))
	dst := &voiceCommandTestSink{}
	s := NewDictationService(sp, NewRewriteService(rt), prefs, platform.Adapter{Focus: &stubServiceFocus{}, Deliverer: dst})
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	if !wake.Valid(s.wakeDir()) {
		t.Fatal("requested native wake test needs an installed wake model")
	}
	library := NewModelService(ModelServiceOptions{Runtime: rt, Preferences: prefs, Wake: s})
	checkLibrary := func(phase string, protected bool) {
		t.Helper()
		item, err := library.GetModelDetail(wake.ModelID)
		if err != nil || item.Integrity != "valid" || item.WakePhase != phase || item.CanDelete == protected || item.WakeEnabled != protected || item.CanLoad || item.CanUnload {
			t.Fatalf("library phase=%s protection=%v: %v", item.WakePhase, !item.CanDelete, err)
		}
		if phase == "listening" && (item.State != "READY" || item.RefCount != 1) {
			t.Fatal("listener missing from loaded models")
		}
	}
	checkLibrary("off", false)
	sp.SetCallbacks(s.HandleAudioLevel, func(_ string, ev ASRTextEvent) { s.HandleASREvent(ev) }, nil)
	t.Logf("macOS session available=%t", wakeSessionOpen())
	var locked atomic.Bool
	locked.Store(true)
	s.wake.sessionOpen = func() bool { return !locked.Load() }
	if err := s.SetVoiceCommands("zh-en"); err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateMode("raw"); err != nil {
		t.Fatal(err)
	}
	var synth SynthesisService
	RestoreLocalWake(s, &synth)
	if st := s.SetWakeEnabled(true); !st.Enabled {
		t.Fatal(st)
	}
	await := func(phase, reason string) {
		t.Helper()
		waitUntil(t, 25*time.Second, phase, func() bool {
			st := s.GetWakeStatus()
			if st.Phase == "error" {
				t.Fatalf("wake status %+v", st)
			}
			return st.Phase == phase && st.Reason == reason
		})
	}
	await("paused", "locked")
	checkLibrary("paused", true)
	synth.mu.Lock()
	synth.activeTask = &speechSynthesisTask{}
	synth.mu.Unlock()
	locked.Store(false)
	await("paused", "playback")
	synth.mu.Lock()
	synth.activeTask = nil
	synth.mu.Unlock()
	clip := func(voice, text string) []byte {
		t.Helper()
		path := filepath.Join(t.TempDir(), "sample.wav")
		if err := exec.Command("/usr/bin/say", "-v", voice, "-o", path, "--file-format=WAVE", "--data-format=LEI16@16000", text).Run(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, pcm, err := audio.ParseWAVPCM16(data)
		if err != nil {
			t.Fatal(err)
		}
		return pcm
	}
	custom := wake.Defaults()
	custom.ZH.Wake = "开始听写"
	custom.ZH.Finish = "完成输入"
	custom.EN.Wake = "Start dictation"
	custom.EN.Cancel = "Discard this"
	cases := []struct {
		voice, trigger, body, action, expected string
		cancel                                 bool
	}{
		{"Tingting", wake.Chinese, "zhbody", "结束输入", "文件", false},
		{"Samantha", wake.English, "enbody", "Cancel dictation", "meeting", true},
		{"Tingting", custom.ZH.Wake, "zhbody", custom.ZH.Finish, "文件", false},
		{"Samantha", custom.EN.Wake, "enbody", custom.EN.Cancel, "meeting", true},
	}
	for i, c := range cases {
		if i == 2 {
			if got := s.SetVoicePhrases(custom); got.Error != "" {
				t.Fatal(got)
			}
		}
		trigger, action := clip(c.voice, c.trigger), clip(c.voice, c.action)
		await("listening", "")
		checkLibrary("listening", true)
		provider.mu.Lock()
		n := len(provider.streams)
		stream := provider.streams[n-1]
		provider.mu.Unlock()
		before := dst.calls.Load()
		send := func(pcm []byte) {
			for j := 0; j < len(pcm) && !stream.stopped.Load(); j += 640 {
				stream.emit(pcm[j:min(len(pcm), j+640)])
				time.Sleep(4 * time.Millisecond)
			}
		}
		if i == 0 {
			send(clips["zhneg"])
			send(make([]byte, 32000))
			if s.GetWakeStatus().Phase != "listening" {
				t.Fatal("negative phrase triggered wake")
			}
		}
		send(make([]byte, 6400))
		send(trigger)
		send(make([]byte, 32000))
		waitUntil(t, 15*time.Second, "wake "+c.trigger, func() bool {
			snap := s.GetState()
			if snap.State == dictation.StateFailed {
				t.Fatalf("%+v", snap.Error)
			}
			return snap.State == dictation.StateRecording
		})
		if i == len(cases)-1 {
			if st := s.SetWakeEnabled(false); st.Enabled || stream.stopped.Load() {
				t.Fatal("wake disable stopped recording", st)
			}
		}
		send(clips[c.body])
		send(make([]byte, 40000))
		send(action)
		send(make([]byte, 64000))
		waitUntil(t, 15*time.Second, "stop "+c.action, func() bool { return s.GetState().State == dictation.StateCompleted })
		out := s.GetState()
		t.Logf("trigger=%q action=%q result=%q deliveries=%d", c.trigger, c.action, out.SelectedText, dst.calls.Load()-before)
		if !strings.Contains(strings.ToLower(out.SelectedText), c.expected) || strings.Contains(strings.ToLower(out.SelectedText), strings.ToLower(c.trigger)) || strings.Contains(strings.ToLower(out.SelectedText), strings.ToLower(c.action)) {
			t.Fatal("incorrect body")
		}
		if c.cancel {
			if dst.calls.Load() != before || !out.DeliveryResult.RetainedForCopy {
				t.Fatal("unrecoverable cancellation")
			}
			s.HideHUDPreview()
		} else if dst.calls.Load() != before+1 {
			t.Fatal("wrong delivery count")
		}
		if !stream.stopped.Load() || stream.Stats().DroppedBytes != 0 {
			t.Fatal("capture leak or audio loss")
		}
	}
	checkLibrary("off", false)
	if got := s.GetWakeStatus(); got.Phase != "off" || got.Enabled {
		t.Fatal(got)
	}
}
