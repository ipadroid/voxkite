package dictation

import (
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
)

func waitForWakeState(t *testing.T, coord *Coordinator, want State, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if coord.StateSnapshot().State == want {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for state %s, got %+v", want, coord.StateSnapshot())
}

func TestWakeStartOnlyFromIdleOrTerminal(t *testing.T) {
	speech := &fakeSpeechRunner{onStartBlock: make(chan struct{})}
	focus := &fakeFocusInspector{captureInfo: platform.TargetInfo{Verified: true, IsEditable: true, AppName: "Notes", BundleID: "com.apple.Notes"}}
	deliv := &fakeTextDeliverer{focus: focus}
	coord := NewCoordinator(Dependencies{
		Focus:     focus,
		Deliverer: deliv,
		Speech:    speech,
	}, DefaultConfig())
	defer coord.Close()

	// 1. idle 下可启动 Toggle 会话
	if err := coord.StartWake(nil); err != nil {
		t.Fatalf("expected StartWake from idle to succeed, got %v", err)
	}
	waitForWakeState(t, coord, StatePreparing, time.Second)
	snap := coord.StateSnapshot()
	if snap.TriggerMode != TriggerToggle {
		t.Fatalf("expected TriggerToggle, got %q", snap.TriggerMode)
	}

	// 2. 活跃 Preparing 期间再次 StartWake 必须返回 ErrBusy 且不终止现有会话
	if err := coord.StartWake(nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy while preparing, got %v", err)
	}
	if coord.StateSnapshot().SessionID != snap.SessionID || coord.StateSnapshot().State != StatePreparing {
		t.Fatalf("active preparing session was disturbed: %+v", coord.StateSnapshot())
	}

	// 3. 放行进入 Recording 后，StartWake 仍返回 ErrBusy 且绝不反转停止录音
	close(speech.onStartBlock)
	waitForWakeState(t, coord, StateRecording, time.Second)
	if err := coord.StartWake(nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy while recording, got %v", err)
	}
	if st := coord.StateSnapshot().State; st != StateRecording {
		t.Fatalf("StartWake must not stop active recording, got %s", st)
	}

	// 4. 取消进入 terminal (Cancelled) 后，再次 StartWake 允许启动新会话
	if err := coord.Cancel(); err != nil {
		t.Fatalf("cancel failed: %v", err)
	}
	waitForWakeState(t, coord, StateCancelled, time.Second)
	if err := coord.StartWake(nil); err != nil {
		t.Fatalf("expected StartWake from terminal to succeed, got %v", err)
	}
	waitForWakeState(t, coord, StateRecording, time.Second)
	if coord.StateSnapshot().SessionID == snap.SessionID {
		t.Fatal("expected a new session id after terminal state")
	}
}

func TestWakeStartRespectsShortcutCaptureAndClose(t *testing.T) {
	focus := &fakeFocusInspector{captureInfo: platform.TargetInfo{Verified: true, IsEditable: true}}
	coord := NewCoordinator(Dependencies{
		Focus:     focus,
		Deliverer: &fakeTextDeliverer{focus: focus},
		Speech:    &fakeSpeechRunner{},
	}, DefaultConfig())

	if err := coord.SetShortcutCapture(true); err != nil {
		t.Fatalf("SetShortcutCapture failed: %v", err)
	}
	if err := coord.StartWake(nil); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected ErrBusy during shortcut capture, got %v", err)
	}
	if err := coord.SetShortcutCapture(false); err != nil {
		t.Fatalf("clear SetShortcutCapture failed: %v", err)
	}

	if err := coord.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if err := coord.StartWake(nil); err == nil {
		t.Fatal("expected error from StartWake after Close")
	}
}
