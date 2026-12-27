package dictation

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

func newSharedHotkeyTestCoordinator(t *testing.T, speech SpeechRunner, cfg Config) (*Coordinator, *fakeTextDeliverer, *fakeFocusInspector) {
	t.Helper()
	focus := &fakeFocusInspector{
		captureInfo: platform.TargetInfo{PID: 100, BundleID: "com.apple.TextEdit", AppName: "TextEdit", Verified: true, IsEditable: true},
		verifyRes:   platform.TargetVerifyResult{Valid: true},
	}
	deliverer := &fakeTextDeliverer{focus: focus}
	c := NewCoordinator(Dependencies{Speech: speech, Focus: focus, Deliverer: deliverer}, cfg)
	t.Cleanup(func() { _ = c.Close() })
	return c, deliverer, focus
}

func sharedHotkeySpeechCounts(s *fakeSpeechRunner) (starts, stops int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startCalls, s.stopCalls
}

type sharedHotkeyCaptureRunner struct {
	*fakeSpeechRunner
	mu           sync.Mutex
	beginCalls   int
	captureStops int
}

func (r *sharedHotkeyCaptureRunner) BeginCapture(ctx context.Context, device string) (context.Context, func(), error) {
	return r.BeginCaptureUntilRelease(ctx, device, nil)
}

func (r *sharedHotkeyCaptureRunner) BeginCaptureUntilRelease(ctx context.Context, _ string, _ <-chan struct{}) (context.Context, func(), error) {
	r.mu.Lock()
	r.beginCalls++
	r.mu.Unlock()
	return ctx, func() {
		r.mu.Lock()
		r.captureStops++
		r.mu.Unlock()
	}, nil
}

func (r *sharedHotkeyCaptureRunner) captureCounts() (begins, stops int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.beginCalls, r.captureStops
}

type sharedHotkeySlowStopSpeech struct {
	*fakeSpeechRunner
	stopEntered chan struct{}
	stopRelease chan struct{}
	stopOnce    sync.Once
}

func (s *sharedHotkeySlowStopSpeech) StopRealtime(id string) (string, error) {
	s.stopOnce.Do(func() { close(s.stopEntered) })
	<-s.stopRelease
	return s.fakeSpeechRunner.StopRealtime(id)
}

// 默认 macOS 配置（Right Option PTT + Option+Space Toggle）：活动 PTT 在收到完整匹配、
// 共享修饰键的 Toggle 时原地转为 Toggle；同一会话、不重启采集，松开 PTT 不停，第二次完整快捷键只结束一次。
func TestCoordinator_SharedModifierTogglePromotesActivePTT(t *testing.T) {
	speech := &fakeSpeechRunner{stopText: "first audio kept"}
	c, deliverer, _ := newSharedHotkeyTestCoordinator(t, speech, DefaultConfig())
	now := time.Now()

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: now})
	rec := waitForState(t, c, StateRecording, time.Second)
	if rec.TriggerMode != TriggerPTT {
		t.Fatalf("initial trigger=%s, want ptt", rec.TriggerMode)
	}

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(time.Millisecond)})
	snap := c.StateSnapshot()
	if snap.State != StateRecording || snap.TriggerMode != TriggerToggle ||
		snap.SessionID != rec.SessionID || snap.Generation != rec.Generation {
		t.Fatalf("active PTT was not promoted in place: %+v (want session %s/%d recording toggle)", snap, rec.SessionID, rec.Generation)
	}

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption", Timestamp: now.Add(5 * time.Millisecond)})
	time.Sleep(40 * time.Millisecond)
	snap = c.StateSnapshot()
	if snap.State != StateRecording || snap.TriggerMode != TriggerToggle || snap.SessionID != rec.SessionID {
		t.Fatalf("releasing PTT must not stop promoted toggle: %+v", snap)
	}
	if deliverer.deliverCalls.Load() != 0 {
		t.Fatalf("releasing PTT must not deliver, got %d", deliverer.deliverCalls.Load())
	}
	starts, stops := sharedHotkeySpeechCounts(speech)
	if starts != 1 || stops != 0 {
		t.Fatalf("promotion restarted capture: starts=%d stops=%d, want 1/0", starts, stops)
	}

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(100 * time.Millisecond)})
	final := waitForState(t, c, StateCompleted, time.Second)
	if final.SessionID != rec.SessionID || final.Generation != rec.Generation {
		t.Fatalf("second toggle changed session: %+v vs %s/%d", final, rec.SessionID, rec.Generation)
	}
	if final.DeliveryResult.Status != platform.DeliveryStatusDelivered || final.SelectedText != "first audio kept" {
		t.Fatalf("unexpected final snapshot: %+v", final)
	}
	starts, stops = sharedHotkeySpeechCounts(speech)
	if starts != 1 || stops != 1 {
		t.Fatalf("expected one recognition session stopped once, got starts=%d stops=%d", starts, stops)
	}
	if deliverer.deliverCalls.Load() != 1 {
		t.Fatalf("expected exactly one delivery, got %d", deliverer.deliverCalls.Load())
	}
}

func TestCoordinator_SharedModifierTogglePromotesPTTWhilePreparing(t *testing.T) {
	gate := make(chan struct{})
	speech := &fakeSpeechRunner{stopText: "prepared then toggled", onStartBlock: gate}
	c, deliverer, _ := newSharedHotkeyTestCoordinator(t, speech, DefaultConfig())
	now := time.Now()

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: now})
	prep := waitForState(t, c, StatePreparing, time.Second)

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(time.Millisecond)})
	snap := c.StateSnapshot()
	if snap.State != StatePreparing || snap.TriggerMode != TriggerToggle ||
		snap.SessionID != prep.SessionID || snap.Generation != prep.Generation {
		t.Fatalf("preparing PTT was not promoted in place: %+v", snap)
	}

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption", Timestamp: now.Add(5 * time.Millisecond)})
	time.Sleep(30 * time.Millisecond)
	snap = c.StateSnapshot()
	if snap.State != StatePreparing || snap.TriggerMode != TriggerToggle || snap.SessionID != prep.SessionID {
		t.Fatalf("releasing PTT must not cancel or finalize promoted preparing session: %+v", snap)
	}
	if deliverer.deliverCalls.Load() != 0 {
		t.Fatalf("releasing PTT must not deliver, got %d", deliverer.deliverCalls.Load())
	}

	close(gate)
	rec := waitForState(t, c, StateRecording, time.Second)
	if rec.SessionID != prep.SessionID || rec.Generation != prep.Generation || rec.TriggerMode != TriggerToggle {
		t.Fatalf("prepared session changed identity/trigger: %+v", rec)
	}
	starts, stops := sharedHotkeySpeechCounts(speech)
	if starts != 1 || stops != 0 {
		t.Fatalf("preparing promotion restarted capture: starts=%d stops=%d", starts, stops)
	}

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(100 * time.Millisecond)})
	final := waitForState(t, c, StateCompleted, time.Second)
	if final.SessionID != prep.SessionID || final.SelectedText != "prepared then toggled" {
		t.Fatalf("unexpected final snapshot: %+v", final)
	}
	starts, stops = sharedHotkeySpeechCounts(speech)
	if starts != 1 || stops != 1 || deliverer.deliverCalls.Load() != 1 {
		t.Fatalf("starts=%d stops=%d deliveries=%d, want 1/1/1", starts, stops, deliverer.deliverCalls.Load())
	}
}

func TestCoordinator_SharedModifierTogglePromotesEarlyCaptureWhilePreparing(t *testing.T) {
	runner := &releaseAwareRunner{
		fakeSpeechRunner: &fakeSpeechRunner{stopText: "early audio kept"},
		entered:          make(chan struct{}),
		gate:             make(chan struct{}),
	}
	c, deliverer, _ := newSharedHotkeyTestCoordinator(t, runner, DefaultConfig())
	now := time.Now()

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: now})
	select {
	case <-runner.entered:
	case <-time.After(time.Second):
		t.Fatal("early capture not entered")
	}
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(time.Millisecond)})
	prep := c.StateSnapshot()
	if prep.State != StatePreparing || prep.TriggerMode != TriggerToggle {
		t.Fatalf("early-capture PTT not promoted while preparing: %+v", prep)
	}
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption", Timestamp: now.Add(5 * time.Millisecond)})
	time.Sleep(30 * time.Millisecond)

	c.mu.Lock()
	relCh := c.session.releaseCh
	c.mu.Unlock()
	select {
	case <-relCh:
		t.Fatal("releasing PTT must not signal early-capture release after promotion")
	default:
	}
	if snap := c.StateSnapshot(); snap.State != StatePreparing || snap.TriggerMode != TriggerToggle || snap.SessionID != prep.SessionID {
		t.Fatalf("early-capture preparing session affected by PTT release: %+v", snap)
	}

	close(runner.gate)
	rec := waitForState(t, c, StateRecording, time.Second)
	if rec.SessionID != prep.SessionID || rec.Generation != prep.Generation || rec.TriggerMode != TriggerToggle {
		t.Fatalf("early-capture session identity/trigger changed: %+v", rec)
	}
	starts, stops := sharedHotkeySpeechCounts(runner.fakeSpeechRunner)
	if starts != 1 || stops != 0 || runner.backendStarted.Load() != 1 {
		t.Fatalf("early capture promoted state restarted: starts=%d stops=%d backend=%d", starts, stops, runner.backendStarted.Load())
	}

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(100 * time.Millisecond)})
	final := waitForState(t, c, StateCompleted, time.Second)
	starts, stops = sharedHotkeySpeechCounts(runner.fakeSpeechRunner)
	if final.SessionID != prep.SessionID || final.SelectedText != "early audio kept" ||
		starts != 1 || stops != 1 || deliverer.deliverCalls.Load() != 1 || runner.backendStarted.Load() != 1 {
		t.Fatalf("unexpected early-capture final: snap=%+v starts=%d stops=%d deliveries=%d backend=%d",
			final, starts, stops, deliverer.deliverCalls.Load(), runner.backendStarted.Load())
	}
}

func TestCoordinator_SharedModifierTogglePromotionKeepsCaptureRunning(t *testing.T) {
	runner := &sharedHotkeyCaptureRunner{fakeSpeechRunner: &fakeSpeechRunner{stopText: "capture once"}}
	c, deliverer, _ := newSharedHotkeyTestCoordinator(t, runner, DefaultConfig())
	now := time.Now()

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: now})
	rec := waitForState(t, c, StateRecording, time.Second)
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(time.Millisecond)})
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption", Timestamp: now.Add(5 * time.Millisecond)})
	time.Sleep(30 * time.Millisecond)

	begins, captureStops := runner.captureCounts()
	starts, stops := sharedHotkeySpeechCounts(runner.fakeSpeechRunner)
	if begins != 1 || captureStops != 0 || starts != 1 || stops != 0 {
		t.Fatalf("capture disturbed by promotion: begins=%d captureStops=%d starts=%d stops=%d", begins, captureStops, starts, stops)
	}
	if snap := c.StateSnapshot(); snap.State != StateRecording || snap.SessionID != rec.SessionID {
		t.Fatalf("session interrupted: %+v", snap)
	}

	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(100 * time.Millisecond)})
	final := waitForState(t, c, StateCompleted, time.Second)
	begins, captureStops = runner.captureCounts()
	starts, stops = sharedHotkeySpeechCounts(runner.fakeSpeechRunner)
	if begins != 1 || captureStops != 0 || starts != 1 || stops != 1 {
		t.Fatalf("after second toggle: begins=%d captureStops=%d starts=%d stops=%d", begins, captureStops, starts, stops)
	}
	if final.SessionID != rec.SessionID || deliverer.deliverCalls.Load() != 1 || final.SelectedText != "capture once" {
		t.Fatalf("unexpected final: snap=%+v deliveries=%d", final, deliverer.deliverCalls.Load())
	}
}

func TestCoordinator_SharedModifierToggleDoesNotPromoteNonPrefixCases(t *testing.T) {
	cases := []struct {
		name      string
		pttHotkey string
		toggleKey string
	}{
		{"combo to combo sharing modifier is not prefix", "Option+A", "Option+B"},
		{"single right option to single left option", "RightOption", "LeftOption"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			speech := &fakeSpeechRunner{stopText: "mutex kept"}
			cfg := DefaultConfig()
			cfg.Hotkey.PTTHotkey = tc.pttHotkey
			cfg.Hotkey.ToggleHotkey = tc.toggleKey
			c, deliverer, _ := newSharedHotkeyTestCoordinator(t, speech, cfg)
			now := time.Now()

			c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: tc.pttHotkey, Timestamp: now})
			rec := waitForState(t, c, StateRecording, time.Second)
			c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: tc.toggleKey, Timestamp: now.Add(time.Millisecond)})
			snap := c.StateSnapshot()
			if snap.State != StateRecording || snap.TriggerMode != TriggerPTT || snap.SessionID != rec.SessionID {
				t.Fatalf("non-prefix toggle must not promote active PTT: %+v", snap)
			}
			c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: tc.pttHotkey, Timestamp: now.Add(5 * time.Millisecond)})
			final := waitForState(t, c, StateCompleted, time.Second)
			starts, stops := sharedHotkeySpeechCounts(speech)
			if final.SessionID != rec.SessionID || final.SelectedText != "mutex kept" ||
				deliverer.deliverCalls.Load() != 1 || starts != 1 || stops != 1 {
				t.Fatalf("releasing PTT must stop once and deliver once: snap=%+v deliveries=%d starts=%d stops=%d",
					final, deliverer.deliverCalls.Load(), starts, stops)
			}
		})
	}
}

func TestCoordinator_SharedModifierToggleDoesNotRelaxMutualExclusion(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Config)
		binding string
	}{
		{"empty binding", func(*Config) {}, ""},
		{"extra modifier binding", func(*Config) {}, "Shift+Option+Space"},
		{"other combo binding", func(*Config) {}, "Option+Return"},
		{"unrelated configured combo", func(cfg *Config) { cfg.Hotkey.ToggleHotkey = "Ctrl+Space" }, "Ctrl+Space"},
		{"toggle disabled", func(cfg *Config) { cfg.Hotkey.ToggleEnabled = false }, "Option+Space"},
		{"ptt disabled", func(cfg *Config) { cfg.Hotkey.PTTEnabled = false }, "Option+Space"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			speech := &fakeSpeechRunner{stopText: "ptt only"}
			cfg := DefaultConfig()
			tc.mutate(&cfg)
			c, deliverer, _ := newSharedHotkeyTestCoordinator(t, speech, cfg)
			now := time.Now()

			c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: now})
			rec := waitForState(t, c, StateRecording, time.Second)
			c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: tc.binding, Timestamp: now.Add(time.Millisecond)})

			snap := c.StateSnapshot()
			if snap.State != StateRecording || snap.TriggerMode != TriggerPTT || snap.SessionID != rec.SessionID {
				t.Fatalf("toggle must keep original PTT mutex: %+v", snap)
			}
			c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption", Timestamp: now.Add(5 * time.Millisecond)})
			final := waitForState(t, c, StateCompleted, time.Second)
			if final.SelectedText != "ptt only" || deliverer.deliverCalls.Load() != 1 {
				t.Fatalf("unexpected final: %+v deliveries=%d", final, deliverer.deliverCalls.Load())
			}
		})
	}
}

func TestCoordinator_SharedModifierToggleDoesNotAffectManualEscOrFinalizing(t *testing.T) {
	t.Run("manual", func(t *testing.T) {
		speech := &fakeSpeechRunner{stopText: "manual words"}
		c, deliverer, _ := newSharedHotkeyTestCoordinator(t, speech, DefaultConfig())
		if err := c.StartManual(); err != nil {
			t.Fatalf("StartManual: %v", err)
		}
		rec := waitForState(t, c, StateRecording, time.Second)
		c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: time.Now()})
		snap := c.StateSnapshot()
		if snap.State != StateRecording || snap.TriggerMode != TriggerManual || snap.SessionID != rec.SessionID {
			t.Fatalf("manual session changed by toggle: %+v", snap)
		}
		if err := c.StopManual(); err != nil {
			t.Fatalf("StopManual: %v", err)
		}
		final := waitForState(t, c, StateCompleted, time.Second)
		if final.SelectedText != "manual words" || deliverer.deliverCalls.Load() != 1 {
			t.Fatalf("unexpected manual final: %+v", final)
		}
	})

	t.Run("escape", func(t *testing.T) {
		speech := &fakeSpeechRunner{stopText: "never delivered"}
		c, deliverer, _ := newSharedHotkeyTestCoordinator(t, speech, DefaultConfig())
		now := time.Now()
		c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: now})
		waitForState(t, c, StateRecording, time.Second)
		c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventEscape, Binding: "Esc", Timestamp: now.Add(time.Millisecond)})
		waitForState(t, c, StateCancelled, time.Second)
		c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption", Timestamp: now.Add(5 * time.Millisecond)})
		time.Sleep(30 * time.Millisecond)
		if snap := c.StateSnapshot(); snap.State != StateCancelled || deliverer.deliverCalls.Load() != 0 {
			t.Fatalf("escape session affected: %+v deliveries=%d", snap, deliverer.deliverCalls.Load())
		}
	})

	t.Run("finalizing", func(t *testing.T) {
		speech := &sharedHotkeySlowStopSpeech{
			fakeSpeechRunner: &fakeSpeechRunner{stopText: "finish once"},
			stopEntered:      make(chan struct{}),
			stopRelease:      make(chan struct{}),
		}
		c, deliverer, _ := newSharedHotkeyTestCoordinator(t, speech, DefaultConfig())
		now := time.Now()
		c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption", Timestamp: now})
		rec := waitForState(t, c, StateRecording, time.Second)
		c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption", Timestamp: now.Add(time.Millisecond)})
		waitForState(t, c, StateFinalizing, time.Second)
		select {
		case <-speech.stopEntered:
		case <-time.After(time.Second):
			t.Fatal("StopRealtime not entered")
		}

		c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space", Timestamp: now.Add(5 * time.Millisecond)})
		snap := c.StateSnapshot()
		if snap.State != StateFinalizing || snap.TriggerMode != TriggerPTT || snap.SessionID != rec.SessionID {
			t.Fatalf("finalizing PTT changed by toggle: %+v", snap)
		}
		close(speech.stopRelease)
		final := waitForState(t, c, StateCompleted, time.Second)
		if final.SessionID != rec.SessionID || final.SelectedText != "finish once" || deliverer.deliverCalls.Load() != 1 {
			t.Fatalf("unexpected finalizing final: %+v deliveries=%d", final, deliverer.deliverCalls.Load())
		}
		starts, stops := sharedHotkeySpeechCounts(speech.fakeSpeechRunner)
		if starts != 1 || stops != 1 {
			t.Fatalf("finalizing session restarted: starts=%d stops=%d", starts, stops)
		}
	})
}
