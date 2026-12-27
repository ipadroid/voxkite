package services

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type vcServiceFocus struct {
	target platform.TargetInfo
}

func (f *vcServiceFocus) CaptureTarget() (platform.TargetInfo, error) {
	return f.target, nil
}

func (f *vcServiceFocus) VerifyTarget(expected platform.TargetInfo) (platform.TargetVerifyResult, error) {
	return platform.TargetVerifyResult{Valid: expected.BundleID == f.target.BundleID}, nil
}

type vcServiceDeliverer struct {
	mu    sync.Mutex
	texts []string
}

func (d *vcServiceDeliverer) Deliver(_ platform.TargetInfo, text string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	d.mu.Lock()
	d.texts = append(d.texts, text)
	d.mu.Unlock()
	return platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "accessibility"}
}

type vcServiceCoordSpeech struct {
	backendID  string
	stopResult dictation.StopResult
	mu         sync.Mutex
	stopCalls  int
}

func (s *vcServiceCoordSpeech) StartRealtime(_ context.Context, _, _, _, _ string) (string, error) {
	return s.backendID, nil
}

func (s *vcServiceCoordSpeech) StopRealtime(_ string) (string, error) {
	res, err := s.StopRealtimeWithSegments("")
	return res.SelectedText, err
}

func (s *vcServiceCoordSpeech) StopRealtimeWithSegments(_ string) (dictation.StopResult, error) {
	s.mu.Lock()
	s.stopCalls++
	s.mu.Unlock()
	return s.stopResult, nil
}

func (s *vcServiceCoordSpeech) CancelRealtime(_ string) error { return nil }

func waitVCState(t *testing.T, coord *dictation.Coordinator, want dictation.State) dictation.SessionSnapshot {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := coord.StateSnapshot()
		if snap.State == want {
			return snap
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for state %q, got %+v", want, coord.StateSnapshot())
	return dictation.SessionSnapshot{}
}

func TestVoiceCommandServiceEventWiring(t *testing.T) {
	deliv := &vcServiceDeliverer{}
	focus := &vcServiceFocus{target: platform.TargetInfo{
		BundleID:   "com.apple.TextEdit",
		AppName:    "TextEdit",
		Verified:   true,
		IsEditable: true,
	}}
	speechFake := &vcServiceCoordSpeech{
		backendID: "rt-svc-1",
		stopResult: dictation.StopResult{
			RawText:      "服务测试 结束输入",
			SelectedText: "服务测试 结束输入",
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "服务测试"},
				{SegmentID: 2, Revision: 1, Text: "结束输入"},
			},
		},
	}

	svc := &DictationService{
		adapter:    platform.Adapter{Focus: focus, Deliverer: deliv},
		sessionMap: make(map[string]dictationSessionRef),
	}
	cfg := dictation.DefaultConfig()
	cfg.TextMode = "fast"
	cfg.ShowHUD = false
	cfg.ToggleDebounce = 0
	svc.coord = dictation.NewCoordinator(dictation.Dependencies{
		VoiceCommands: func() string { return "zh-en" },
		Focus:         focus,
		Deliverer:     deliv,
		Speech:        speechFake,
		OnState:       svc.handleCoordinatorState,
	}, cfg)

	svc.coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec := waitVCState(t, svc.coord, dictation.StateRecording)

	svc.mu.Lock()
	svc.sessionMap["rt-svc-1"] = dictationSessionRef{
		sessionID:  rec.SessionID,
		generation: rec.Generation,
		mode:       "fast",
		backendGen: 7,
	}
	svc.mu.Unlock()

	// 错误后端代次必须被忽略
	svc.HandleASREvent(ASRTextEvent{
		SessionID:  "rt-svc-1",
		Generation: 6,
		Kind:       "final",
		SegmentID:  2,
		Revision:   1,
		Text:       "结束输入",
	})
	svc.HandleASREvent(ASRTextEvent{SessionID: "rt-svc-1", Kind: "final", SegmentID: 2, Revision: 1, Text: "结束输入"})
	if svc.coord.StateSnapshot().State != dictation.StateRecording {
		t.Fatalf("stale backend generation must not trigger voice command")
	}

	// 正确会话与代次的 final 必须触发收尾并仅投递正文
	svc.HandleASREvent(ASRTextEvent{
		SessionID:  "rt-svc-1",
		Generation: 7,
		Kind:       "final",
		SegmentID:  2,
		Revision:   1,
		Text:       "结束输入",
	})
	done := waitVCState(t, svc.coord, dictation.StateCompleted)
	if done.RawText != "服务测试" || done.SelectedText != "服务测试" {
		t.Fatalf("expected stripped body, got raw=%q selected=%q", done.RawText, done.SelectedText)
	}
	speechFake.mu.Lock()
	stops := speechFake.stopCalls
	speechFake.mu.Unlock()
	if stops != 1 {
		t.Fatalf("expected stopCalls=1, got %d", stops)
	}
}

func TestVoiceCommandStopTextConversion(t *testing.T) {
	ev := ASRTextEvent{
		RawText:      "你好 Stop dictation.",
		SelectedText: "你好 Stop dictation.",
		Segments: []ASRSegment{
			{SegmentID: 1, Revision: 2, StartSample: 0, EndSample: 16000, Text: "你好", Language: "zh"},
			{SegmentID: 2, Revision: 3, StartSample: 16000, EndSample: 32000, Text: "Stop dictation.", Language: "en"},
		},
	}
	res := buildDictationStopResult("fast", ev)
	if res.RawText != "你好 Stop dictation." || res.SelectedText != "你好 Stop dictation." {
		t.Fatalf("unexpected texts: %+v", res)
	}
	if len(res.Segments) != 2 || res.Segments[1].SegmentID != 2 || res.Segments[1].Revision != 3 || res.Segments[1].Text != "Stop dictation." {
		t.Fatalf("segments not preserved: %+v", res.Segments)
	}
}
