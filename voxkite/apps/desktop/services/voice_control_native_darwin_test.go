package services

import (
	"context"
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
)

type voiceCommandTestSink struct{ calls atomic.Int32 }

func (s *voiceCommandTestSink) Deliver(_ platform.TargetInfo, _ string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	s.calls.Add(1)
	return platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "test"}
}

// TestVoiceControlNativeContract drives the real embedded ASR daemon with synthetic
// microphone input. It never reads the microphone or writes to the OS clipboard.
func TestVoiceControlNativeContract(t *testing.T) {
	binary := os.Getenv("VOXKITE_VOICE_COMMAND_BINARY")
	if binary == "" {
		t.Skip("set VOXKITE_VOICE_COMMAND_BINARY to the local native voxkite executable")
	}
	if !filepath.IsAbs(binary) {
		t.Fatal("expected an absolute path to voxkite")
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	port, err := allocateLoopbackPort()
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := filepath.Abs("../../../models/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	store := filepath.Join(home, "Library/Application Support/Voxkite/model-library/store")
	for _, name := range []string{"sensevoice-int8", "silero-vad"} {
		if _, err := os.Stat(filepath.Join(store, name)); os.IsNotExist(err) {
			t.Skipf("missing local %s", name)
		} else if err != nil {
			t.Fatal(err)
		}
	}
	clips := map[string][]byte{}
	for _, sample := range []struct{ key, voice, text string }{
		{"zhbody", "Tingting", "明天下午三点开会，请带好文件。"},
		{"enbody", "Samantha", "The meeting starts tomorrow afternoon at three."},
		{"zhstop", "Tingting", "结束输入"},
		{"enstop", "Samantha", "Stop dictation"},
		{"enfinish", "Samantha", "Finish dictation"},
		{"zhcancel", "Tingting", "取消输入"},
		{"encancel", "Samantha", "Cancel dictation"},
		{"zhneg", "Tingting", "请不要取消输入。"},
		{"enquote", "Samantha", "The manual says stop dictation to finish the paragraph."},
		{"zhjoin", "Tingting", "我想测试结束输入这个功能。"},
	} {
		path := filepath.Join(root, sample.key+".wav")
		if err := exec.Command("/usr/bin/say", "-v", sample.voice, "-o", path, "--file-format=WAVE", "--data-format=LEI16@16000", sample.text).Run(); err != nil {
			t.Fatal(err)
		}
		wav, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		format, pcm, err := audio.ParseWAVPCM16(wav)
		if err != nil || format.SampleRate != 16000 || format.Channels != 1 || len(pcm) == 0 {
			t.Fatalf("invalid %s: %v", sample.key, err)
		}
		clips[sample.key] = pcm
	}
	rt := NewRuntimeService(RuntimeConfig{
		ExternalPort:      port,
		DataDir:           filepath.Join(root, "data"),
		VoxkiteConfigDir:  filepath.Join(root, "cfg"),
		RuntimeMode:       "embedded",
		CatalogPath:       catalog,
		VoxkiteBinary:     binary,
		ModelCacheDir:     store,
		IdleUnloadSeconds: 300,
	})
	dir := filepath.Join(root, "prefs")
	mgr, err := preferences.NewManager(dir)
	if err != nil {
		t.Fatal(err)
	}
	prefs := NewPreferenceService(mgr, nil)
	p, err := prefs.GetPreferences()
	if err != nil {
		t.Fatal(err)
	}
	p.Audio.LLMModel = "qwen3-0.6b-q8_0"
	p.Audio.DictationModel = "sensevoice-int8"
	p.General.AutoLoadModels = nil
	p.Performance.RestrictModelStartup = false
	if _, err := prefs.SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	if _, err := prefs.SetHistoryEnabled(true, false); err != nil {
		t.Fatal(err)
	}
	rt.SetPreferenceService(prefs)
	snap, err := rt.StartManaged(false)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Ownership != OwnershipManaged || snap.PID <= 0 {
		t.Fatal("expected isolated managed service")
	}
	defer func() {
		if _, err := rt.ReleaseIdleModels(); err != nil {
			t.Error(err)
		}
		if _, err := rt.ForceStopManaged(); err != nil {
			t.Error(err)
		}
	}()
	for _, c := range []struct{ name, lang, body, cmd, mode, result, word string }{
		{"zh", "zh", "zhbody", "zhstop", "fast", "done", "文件"},
		{"en", "en", "enbody", "enfinish", "raw", "done", "meeting"},
		{"enStop", "en", "enbody", "enstop", "raw", "done", "meeting"},
		{"enShortStop", "en", "enbody", "enstop", "raw", "boundary", "meeting"},
		{"bilingual", "zh-en", "zhbody", "enstop", "fast", "done", "文件"},
		{"cancelZh", "zh-en", "zhbody", "zhcancel", "rewrite", "cancel", "文件"},
		{"cancelEn", "en", "enbody", "encancel", "fast", "cancel", "meeting"},
		{"disableDuringRecording", "zh-en", "zhbody", "zhstop", "fast", "manual", "结束输入"},
		{"reEnableDuringRecording", "zh", "zhbody", "zhstop", "fast", "manual", "结束输入"},
		{"off", "off", "zhbody", "zhstop", "fast", "manual", "结束输入"},
		{"otherLanguage", "zh", "enbody", "enstop", "fast", "manual", "stop dictation"},
		{"negation", "zh-en", "", "zhneg", "fast", "manual", "取消"},
		{"quoted", "zh-en", "", "enquote", "fast", "manual", "manual"},
		{"joined", "zh-en", "", "zhjoin", "fast", "manual", "功能"},
		{"empty", "zh-en", "", "zhstop", "fast", "empty", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			provider := &fakeCaptureProvider{capacity: 16000 * 18, devices: []audio.Device{{ID: "default", IsDefault: true}}, perm: audio.PermissionStatus{Microphone: "granted"}}
			sp := NewSpeechService(rt, NewAudioService(provider))
			dst := &voiceCommandTestSink{}
			s := NewDictationService(sp, NewRewriteService(rt), prefs, platform.Adapter{Focus: &stubServiceFocus{}, Deliverer: dst})
			defer func() {
				if e := s.Close(); e != nil {
					t.Error(e)
				}
			}()
			if e := s.SetVoiceCommands(c.lang); e != nil {
				t.Fatal(e)
			}
			if e := s.UpdateMode(c.mode); e != nil {
				t.Fatal(e)
			}
			before, err := prefs.SearchHistory("")
			if err != nil {
				t.Fatal(err)
			}
			var finals, handled atomic.Int32
			var secondFinal atomic.Value
			sp.SetCallbacks(s.HandleAudioLevel, func(_ string, ev ASRTextEvent) {
				if ev.Kind == "final" {
					if finals.Add(1) == 2 {
						secondFinal.Store(ev.Text)
					}
					t.Logf("final %d %d-%d %q", ev.SegmentID, ev.StartSample, ev.EndSample, ev.Text)
				}
				s.HandleASREvent(ev)
				if ev.Kind == "final" {
					handled.Add(1)
				}
			}, nil)
			toggle := func() {
				s.coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
			}
			toggle()
			var st *fakeCaptureStream
			waitUntil(t, 3*time.Second, "capture", func() bool {
				provider.mu.Lock()
				defer provider.mu.Unlock()
				if len(provider.streams) == 1 {
					st = provider.streams[0]
				}
				return st != nil
			})
			if c.name == "disableDuringRecording" || c.name == "reEnableDuringRecording" {
				if err := s.SetVoiceCommands("off"); err != nil {
					t.Fatal(err)
				}
				if c.name == "reEnableDuringRecording" {
					if err := s.SetVoiceCommands("zh"); err != nil {
						t.Fatal(err)
					}
				}
				if st.stopped.Load() {
					t.Fatal("turning off commands interrupted capture")
				}
			}
			pcm := make([]byte, 9600)
			for _, n := range []string{c.body, c.cmd} {
				if n == "" {
					continue
				}
				frames, ok := clips[n]
				if !ok {
					t.Fatalf("missing test clip %s", n)
				}
				pcm = append(pcm, frames...)
				gap := 32000 // 1 s at 16 kHz, 16 bit mono
				if n == "enbody" && (c.name == "enStop" || c.name == "otherLanguage") {
					gap = 40000 // 1.25 s, keeping the 1 s boundary case separately
				}
				pcm = append(pcm, make([]byte, gap)...)
			}
			pcm = append(pcm, make([]byte, 32000)...)
			// Accelerated playback preserves PCM timing, but is not a latency measurement.
			for i := 0; i < len(pcm); i += 640 {
				if st.stopped.Load() {
					break
				}
				st.emit(pcm[i:min(i+640, len(pcm))])
				time.Sleep(4 * time.Millisecond)
			}
			required := int32(1)
			if c.body != "" {
				required++
			}
			until := time.Now().Add(8 * time.Second)
			for time.Now().Before(until) && !st.stopped.Load() {
				// Depending on the system voice, the VAD may cut off "Stop".
				// Only an intact command may finish. A lone noun must survive.
				if c.result == "boundary" && handled.Load() >= required {
					if word, _ := secondFinal.Load().(string); word == "Dictation." {
						break
					}
				}
				if c.result == "manual" && handled.Load() >= required {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			auto := st.stopped.Load() || s.GetState().State != dictation.StateRecording
			liveFinals := finals.Load()
			if c.result == "boundary" {
				switch word, _ := secondFinal.Load().(string); word {
				case "Dictation.":
					c.result, c.word = "manual", "dictation."
				case "Stop dictation.":
					c.result = "done"
				default:
					t.Errorf("unexpected boundary recognition %q", word)
				}
			}
			if !auto {
				toggle()
			}
			waitUntil(t, 15*time.Second, "terminal", func() bool {
				switch s.GetState().State {
				case dictation.StateCompleted, dictation.StateCancelled, dictation.StateFailed:
					return true
				}
				return false
			})
			out := s.GetState()
			hist, e := prefs.SearchHistory("")
			if e != nil {
				t.Fatal(e)
			}
			t.Logf("auto=%v state=%s calls=%d historyDelta=%d selected=%q", auto, out.State, dst.calls.Load(), len(hist)-len(before), out.SelectedText)
			if liveFinals < required {
				t.Errorf("expected independent live ASR segments before manual finish, got %d", liveFinals)
			}
			if (c.result != "manual") != auto || out.Error != nil || !strings.Contains(strings.ToLower(out.SelectedText), c.word) {
				t.Errorf("unexpected action or transcript: %v", out.Error)
			}
			if c.result == "manual" || c.result == "done" {
				if dst.calls.Load() != 1 || len(hist) != len(before)+1 {
					t.Error("delivery count/history")
				}
				if (c.body == "zhbody" && !strings.Contains(out.SelectedText, "文件")) ||
					(c.body == "enbody" && !strings.Contains(strings.ToLower(out.SelectedText), "meeting")) {
					t.Error("missing text recorded before the command")
				}
			} else if dst.calls.Load() != 0 || len(hist) != len(before) {
				t.Error("unexpected delivery/history")
			}
			if c.result == "cancel" {
				v, e := s.CopyLastResult()
				if e != nil || v == "" || v != out.SelectedText || !out.DeliveryResult.RetainedForCopy {
					t.Error("cannot recover canceled text", e)
				}
				s.HideHUDPreview()
				if v, err := s.CopyLastResult(); v != "" || err == nil {
					t.Error("canceled text survived dismissal")
				}
			}
			if c.result == "empty" && out.SelectedText != "" {
				t.Error("command leaked")
			}
			if c.result != "manual" {
				for _, word := range []string{"结束输入", "取消输入", "finish dictation", "stop dictation", "cancel dictation"} {
					if strings.Contains(strings.ToLower(out.SelectedText+out.RawText), word) {
						t.Error("command leaked into result")
					}
				}
			}
			if !st.stopped.Load() || st.Stats().OverflowCount > 0 || st.Stats().DroppedBytes > 0 {
				t.Error("capture was not drained")
			}
		})
	}
	if os.Getenv("VOXKITE_TEST_WAKE") == "1" {
		t.Run("wake", func(t *testing.T) { testNativeWake(t, rt, mgr, clips) })
	}
	rt.mu.RLock()
	client := rt.client
	rt.mu.RUnlock()
	if client == nil {
		t.Fatal("lost managed connection")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	status, e := client.ModelStatus(ctx, p.Audio.LLMModel)
	if e != nil || status.State != "ABSENT" {
		t.Errorf("unexpected Qwen residency %q: %v", status.State, e)
	}
}
