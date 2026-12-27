package dictation

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/internal/wake"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// voiceCmdSpeechRunner 是支持分段返回的假识别器，仅用于语音指令定向测试。
type voiceCmdSpeechRunner struct {
	mu          sync.Mutex
	startErr    error
	stopResult  StopResult
	stopErr     error
	startCalls  int
	stopCalls   int
	cancelCalls int
	backendID   string
	stopBlock   chan struct{}
	stopStarted chan struct{}
	stopOnce    sync.Once
}

func (f *voiceCmdSpeechRunner) StartRealtime(_ context.Context, _, _, _, _ string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.startCalls++
	if f.startErr != nil {
		return "", f.startErr
	}
	id := f.backendID
	if id == "" {
		id = "rt-vc-1"
	}
	return id, nil
}

func (f *voiceCmdSpeechRunner) StopRealtime(backendSessionID string) (string, error) {
	res, err := f.StopRealtimeWithSegments(backendSessionID)
	return res.SelectedText, err
}

func (f *voiceCmdSpeechRunner) StopRealtimeDetailed(backendSessionID string) (string, string, error) {
	res, err := f.StopRealtimeWithSegments(backendSessionID)
	return res.RawText, res.SelectedText, err
}

func (f *voiceCmdSpeechRunner) StopRealtimeWithSegments(_ string) (StopResult, error) {
	f.mu.Lock()
	f.stopCalls++
	block := f.stopBlock
	started := f.stopStarted
	res := f.stopResult
	err := f.stopErr
	f.mu.Unlock()

	if started != nil {
		f.stopOnce.Do(func() { close(started) })
	}
	if block != nil {
		<-block
	}
	return res, err
}

func (f *voiceCmdSpeechRunner) CancelRealtime(_ string) error {
	f.mu.Lock()
	f.cancelCalls++
	f.mu.Unlock()
	return nil
}

func (f *voiceCmdSpeechRunner) counts() (starts, stops, cancels int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.startCalls, f.stopCalls, f.cancelCalls
}

type voiceCmdVocab struct {
	calls atomic.Int32
}

func (v *voiceCmdVocab) ApplyEnabledTerms(text string, _ string) (string, error) {
	v.calls.Add(1)
	return strings.ReplaceAll(text, "voxkite", "Voxkite"), nil
}

func (v *voiceCmdVocab) ProtectedTerms() []string { return nil }

type voiceCmdRewrite struct {
	calls atomic.Int32
	out   string
}

func (r *voiceCmdRewrite) ProcessText(_ context.Context, text string, mode string, _ []string) (RewriteResult, error) {
	r.calls.Add(1)
	out := r.out
	if out == "" {
		out = text + " [rewritten]"
	}
	return RewriteResult{SelectedText: out, ActualMode: mode, LLMInvoked: true}, nil
}

type voiceCmdHistory struct {
	mu      sync.Mutex
	records []HistoryRecord
}

func (h *voiceCmdHistory) AppendHistory(rec HistoryRecord) error {
	h.mu.Lock()
	h.records = append(h.records, rec)
	h.mu.Unlock()
	return nil
}

func (h *voiceCmdHistory) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.records)
}

type voiceCmdLearning struct {
	calls atomic.Int32
}

func (l *voiceCmdLearning) DeliveryLearningEnabled() bool { return true }
func (l *voiceCmdLearning) DeliveryLearningEpoch() uint64 { return 1 }
func (l *voiceCmdLearning) ObserveDeliveredDelivery(_ DeliveredDeliveryContext) {
	l.calls.Add(1)
}
func (l *voiceCmdLearning) CancelDeliveryObservation() {}

type voiceCmdFocus struct {
	target platform.TargetInfo
}

func (f *voiceCmdFocus) CaptureTarget() (platform.TargetInfo, error) {
	return f.target, nil
}

func (f *voiceCmdFocus) VerifyTarget(expected platform.TargetInfo) (platform.TargetVerifyResult, error) {
	if expected.BundleID == f.target.BundleID {
		return platform.TargetVerifyResult{Valid: true}, nil
	}
	return platform.TargetVerifyResult{Valid: false, Blocked: true, Reason: "target changed"}, nil
}

type voiceCmdDeliverer struct {
	mu        sync.Mutex
	delivered []string
}

func (d *voiceCmdDeliverer) Deliver(_ platform.TargetInfo, text string, _ platform.DeliveryStrategy) platform.DeliveryResult {
	d.mu.Lock()
	d.delivered = append(d.delivered, text)
	d.mu.Unlock()
	return platform.DeliveryResult{Status: platform.DeliveryStatusDelivered, Method: "accessibility"}
}

func (d *voiceCmdDeliverer) texts() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.delivered...)
}

func newVoiceCmdCoordinator(mode string, textMode string, speech *voiceCmdSpeechRunner) (*Coordinator, *voiceCmdDeliverer, *voiceCmdVocab, *voiceCmdRewrite, *voiceCmdHistory, *voiceCmdLearning) {
	deliv := &voiceCmdDeliverer{}
	vocab := &voiceCmdVocab{}
	rw := &voiceCmdRewrite{}
	hist := &voiceCmdHistory{}
	learn := &voiceCmdLearning{}
	focus := &voiceCmdFocus{target: platform.TargetInfo{
		BundleID:   "com.apple.TextEdit",
		AppName:    "TextEdit",
		Verified:   true,
		IsEditable: true,
	}}
	cfg := DefaultConfig()
	cfg.TextMode = textMode
	cfg.ShowHUD = false
	cfg.ToggleDebounce = 0
	cfg.Hotkey = platform.HotkeyConfig{
		PTTHotkey:     "RightOption",
		ToggleHotkey:  "Option+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
	}
	coord := NewCoordinator(Dependencies{
		VoiceCommands: func() string { return mode },
		Focus:         focus,
		Deliverer:     deliv,
		Speech:        speech,
		Vocab:         vocab,
		Rewrite:       rw,
		History:       hist,
	}, cfg)
	coord.SetLearningObserver(learn)
	return coord, deliv, vocab, rw, hist, learn
}

func waitVoiceCmdState(t *testing.T, coord *Coordinator, want State) SessionSnapshot {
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
	return SessionSnapshot{}
}

func TestVoiceCommandMatchRules(t *testing.T) {
	cases := []struct {
		name string
		mode string
		text string
		want VoiceCommandAction
	}{
		{"zh_finish_plain", VoiceCommandModeZH, "结束输入", VoiceCommandFinish},
		{"zh_finish_period", VoiceCommandModeZH, " 结束输入。 ", VoiceCommandFinish},
		{"zh_finish_bang", VoiceCommandModeZH, "结束输入！", VoiceCommandFinish},
		{"zh_cancel_plain", VoiceCommandModeZH, "取消输入", VoiceCommandCancel},
		{"zh_cancel_period", VoiceCommandModeZH, "取消输入。", VoiceCommandCancel},
		{"en_finish_case_space", VoiceCommandModeEN, "  STOP   Dictation. ", VoiceCommandFinish},
		{"en_finish_bang", VoiceCommandModeEN, "stop dictation!", VoiceCommandFinish},
		{"en_finish_stable", VoiceCommandModeEN, " FINISH  Dictation. ", VoiceCommandFinish},
		{"en_finish_bilingual", VoiceCommandModeZHEN, "Finish dictation!", VoiceCommandFinish},
		{"en_finish_zh_only", VoiceCommandModeZH, "Finish dictation.", VoiceCommandNone},
		{"en_truncated", VoiceCommandModeZHEN, "Dictation.", VoiceCommandNone},
		{"en_truncated_tail", VoiceCommandModeZHEN, "Tation.", VoiceCommandNone},
		{"en_finish_negated", VoiceCommandModeZHEN, "Do not finish dictation.", VoiceCommandNone},
		{"en_finish_question", VoiceCommandModeZHEN, "Finish dictation?", VoiceCommandNone},
		{"en_finish_in_body", VoiceCommandModeZHEN, "I will finish dictation tomorrow.", VoiceCommandNone},
		{"en_cancel_case", VoiceCommandModeEN, "Cancel Dictation", VoiceCommandCancel},
		{"bilingual_zh", VoiceCommandModeZHEN, "结束输入。", VoiceCommandFinish},
		{"bilingual_en", VoiceCommandModeZHEN, "cancel dictation!", VoiceCommandCancel},
		{"off_ignores_zh", VoiceCommandModeOff, "结束输入", VoiceCommandNone},
		{"off_ignores_en", VoiceCommandModeOff, "Stop dictation", VoiceCommandNone},
		{"unknown_mode_off", "fr", "Stop dictation", VoiceCommandNone},
		{"zh_mode_ignores_en", VoiceCommandModeZH, "Stop dictation", VoiceCommandNone},
		{"en_mode_ignores_zh", VoiceCommandModeEN, "结束输入", VoiceCommandNone},
		// Strict rejections
		{"reject_zh_question", VoiceCommandModeZHEN, "结束输入？", VoiceCommandNone},
		{"reject_en_question", VoiceCommandModeZHEN, "Stop dictation?", VoiceCommandNone},
		{"reject_zh_quote", VoiceCommandModeZHEN, "“结束输入”", VoiceCommandNone},
		{"reject_en_quote", VoiceCommandModeZHEN, "\"stop dictation\"", VoiceCommandNone},
		{"reject_zh_corner_quote", VoiceCommandModeZHEN, "「取消输入」", VoiceCommandNone},
		{"reject_zh_negation", VoiceCommandModeZHEN, "不要取消输入", VoiceCommandNone},
		{"reject_en_negation", VoiceCommandModeZHEN, "don't cancel dictation", VoiceCommandNone},
		{"reject_mixed_body_zh", VoiceCommandModeZHEN, "今天先这样，结束输入", VoiceCommandNone},
		{"reject_mixed_body_en", VoiceCommandModeZHEN, "please stop dictation now", VoiceCommandNone},
		{"reject_ellipsis", VoiceCommandModeZHEN, "结束输入...", VoiceCommandNone},
		{"reject_double_punct", VoiceCommandModeZHEN, "结束输入。！", VoiceCommandNone},
		{"reject_fuzzy", VoiceCommandModeZHEN, "停止输入", VoiceCommandNone},
		{"reject_empty", VoiceCommandModeZHEN, "   ", VoiceCommandNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := MatchVoiceCommand(tc.mode, tc.text); got != tc.want {
				t.Fatalf("MatchVoiceCommand(%q, %q) = %q, want %q", tc.mode, tc.text, got, tc.want)
			}
		})
	}
}

func TestVoiceCommandFinishToggleDeliversBodyOnly(t *testing.T) {
	speechRunner := &voiceCmdSpeechRunner{
		backendID: "rt-finish-1",
		stopResult: StopResult{
			RawText:      "hello voxkite 结束输入。",
			SelectedText: "hello voxkite 结束输入。",
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "hello voxkite"},
				{SegmentID: 2, Revision: 2, Text: "结束输入。"},
			},
		},
	}
	coord, deliv, vocab, rw, hist, _ := newVoiceCmdCoordinator(VoiceCommandModeZHEN, "smart", speechRunner)
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec := waitVoiceCmdState(t, coord, StateRecording)

	// 命中结束指令（非 Raw 模式应正常走词典、润色、投递、历史）
	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-finish-1", 2, 2, "结束输入。")
	done := waitVoiceCmdState(t, coord, StateCompleted)

	if done.RawText != "hello voxkite" || done.PartialText != "" || done.TransientResult {
		t.Fatalf("expected raw body without command, got %q", done.RawText)
	}
	if vocab.calls.Load() != 1 || rw.calls.Load() != 1 {
		t.Fatalf("expected vocab=1 rw=1, got vocab=%d rw=%d", vocab.calls.Load(), rw.calls.Load())
	}
	gotDeliv := deliv.texts()
	if len(gotDeliv) != 1 || gotDeliv[0] != "hello Voxkite [rewritten]" {
		t.Fatalf("unexpected delivered texts: %v", gotDeliv)
	}
	if hist.count() != 1 {
		t.Fatalf("expected history count=1, got %d", hist.count())
	}
}

func TestVoiceCommandFinishOnlyCommandIsSilent(t *testing.T) {
	speechRunner := &voiceCmdSpeechRunner{
		backendID: "rt-finish-empty",
		stopResult: StopResult{
			RawText:      "Stop dictation.",
			SelectedText: "Stop dictation.",
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "Stop dictation."},
			},
		},
	}
	coord, deliv, vocab, rw, hist, learn := newVoiceCmdCoordinator(VoiceCommandModeEN, "smart", speechRunner)
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec := waitVoiceCmdState(t, coord, StateRecording)

	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-finish-empty", 1, 1, "Stop dictation.")
	done := waitVoiceCmdState(t, coord, StateCompleted)

	if !done.TransientResult || done.PartialText != "" || done.SelectedText != "" || done.RawText != "" || done.Error != nil || done.DeliveryResult.Status != "" || done.DeliveryResult.RetainedForCopy {
		t.Fatalf("expected silent empty result, got %+v", done)
	}
	if strings.Contains(done.DeliveryResult.Reason, "未识别") {
		t.Fatalf("command-only finish must not report unrecognized speech: %q", done.DeliveryResult.Reason)
	}
	if len(deliv.texts()) != 0 || vocab.calls.Load() != 0 || rw.calls.Load() != 0 || hist.count() != 0 || learn.calls.Load() != 0 {
		t.Fatalf("expected zero side effects for command-only finish")
	}
}

func TestVoiceCommandCancelRetainsBodyForCopyWithoutSideEffects(t *testing.T) {
	speechRunner := &voiceCmdSpeechRunner{
		backendID: "rt-cancel-body",
		stopResult: StopResult{
			RawText:      "保留的正文 取消输入！",
			SelectedText: "保留的正文 取消输入！",
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "保留的正文"},
				{SegmentID: 2, Revision: 3, Text: "取消输入！"},
			},
		},
	}
	coord, deliv, vocab, rw, hist, learn := newVoiceCmdCoordinator(VoiceCommandModeZHEN, "smart", speechRunner)
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec := waitVoiceCmdState(t, coord, StateRecording)

	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-cancel-body", 2, 3, "取消输入！")
	done := waitVoiceCmdState(t, coord, StateCompleted)

	if done.SelectedText != "保留的正文" || done.RawText != "保留的正文" {
		t.Fatalf("expected retained body without command, got raw=%q selected=%q", done.RawText, done.SelectedText)
	}
	if !done.TransientResult || done.PartialText != "" || done.DeliveryResult.Status != platform.DeliveryStatusBlocked || !done.DeliveryResult.RetainedForCopy {
		t.Fatalf("expected blocked + RetainedForCopy, got %+v", done.DeliveryResult)
	}
	if len(deliv.texts()) != 0 || vocab.calls.Load() != 0 || rw.calls.Load() != 0 || hist.count() != 0 || learn.calls.Load() != 0 {
		t.Fatalf("expected zero side effects on voice cancel")
	}
}

func TestVoiceCommandCancelOnlyCommandFinishesSilently(t *testing.T) {
	speechRunner := &voiceCmdSpeechRunner{
		backendID: "rt-cancel-empty",
		stopResult: StopResult{
			RawText:      "Cancel dictation",
			SelectedText: "Cancel dictation",
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "Cancel dictation"},
			},
		},
	}
	coord, deliv, vocab, rw, hist, learn := newVoiceCmdCoordinator(VoiceCommandModeEN, "fast", speechRunner)
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec := waitVoiceCmdState(t, coord, StateRecording)

	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-cancel-empty", 1, 1, "Cancel dictation")
	done := waitVoiceCmdState(t, coord, StateCompleted)

	if !done.TransientResult || done.PartialText != "" || done.SelectedText != "" || done.DeliveryResult.Status != "" || done.DeliveryResult.RetainedForCopy {
		t.Fatalf("expected silent empty completion, got %+v", done)
	}
	if len(deliv.texts()) != 0 || vocab.calls.Load() != 0 || rw.calls.Load() != 0 || hist.count() != 0 || learn.calls.Load() != 0 {
		t.Fatalf("expected zero side effects")
	}
}

func TestVoiceCommandConflictOrTrailingSpeechRetainsWithoutDelivery(t *testing.T) {
	cases := []struct {
		name     string
		hitSegID int
		hitRev   int
		hitText  string
		segments []speech.Segment
		fullRaw  string
		wantText string
	}{
		{
			name: "truncated_body", hitSegID: 2, hitRev: 1, hitText: "结束输入",
			segments: []speech.Segment{{SegmentID: 2, Revision: 1, Text: "结束输入"}},
			fullRaw:  "重要正文结束输入", wantText: "重要正文结束输入",
		},
		{
			name: "duplicate_id", hitSegID: 1, hitRev: 1, hitText: "结束输入",
			segments: []speech.Segment{{SegmentID: 1, Revision: 1, Text: "第一句"}, {SegmentID: 1, Revision: 1, Text: "结束输入"}},
			fullRaw:  "第一句结束输入", wantText: "第一句结束输入",
		},
		{
			name:     "missing_segment",
			hitSegID: 2,
			hitRev:   1,
			hitText:  "结束输入",
			segments: []speech.Segment{{SegmentID: 1, Revision: 1, Text: "你好"}},
			fullRaw:  "你好 结束输入",
			wantText: "你好 结束输入",
		},
		{
			name:     "revision_changed",
			hitSegID: 2,
			hitRev:   1,
			hitText:  "结束输入",
			segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "你好"},
				{SegmentID: 2, Revision: 2, Text: "结束输入"},
			},
			fullRaw:  "你好 结束输入",
			wantText: "你好 结束输入",
		},
		{
			name:     "trailing_new_body",
			hitSegID: 2,
			hitRev:   1,
			hitText:  "结束输入",
			segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "第一句"},
				{SegmentID: 2, Revision: 1, Text: "结束输入"},
				{SegmentID: 3, Revision: 1, Text: "还有尾音"},
			},
			fullRaw:  "第一句结束输入还有尾音",
			wantText: "第一句结束输入还有尾音",
		},
		{
			name:     "empty_segments_list",
			hitSegID: 1,
			hitRev:   1,
			hitText:  "结束输入",
			segments: nil,
			fullRaw:  "正文 结束输入",
			wantText: "正文 结束输入",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			speechRunner := &voiceCmdSpeechRunner{
				backendID: "rt-conflict",
				stopResult: StopResult{
					RawText:      tc.fullRaw,
					SelectedText: tc.fullRaw,
					Segments:     tc.segments,
				},
			}
			coord, deliv, _, rw, _, _ := newVoiceCmdCoordinator(VoiceCommandModeZHEN, "smart", speechRunner)
			coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
			rec := waitVoiceCmdState(t, coord, StateRecording)

			coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-conflict", tc.hitSegID, tc.hitRev, tc.hitText)
			done := waitVoiceCmdState(t, coord, StateCompleted)

			if !done.TransientResult || done.PartialText != "" || done.DeliveryResult.Status != platform.DeliveryStatusBlocked || !done.DeliveryResult.RetainedForCopy {
				t.Fatalf("expected blocked retained copy, got %+v", done.DeliveryResult)
			}
			if done.SelectedText != tc.wantText {
				t.Fatalf("expected retained text %q, got %q", tc.wantText, done.SelectedText)
			}
			if len(deliv.texts()) != 0 || rw.calls.Load() != 0 {
				t.Fatalf("must not deliver or call LLM on conflict")
			}
		})
	}
}

func TestVoiceCommandPTTUnchangedAndPromotedToggleWorks(t *testing.T) {
	// 1. 纯 PTT 模式不解释语音指令
	pttSpeech := &voiceCmdSpeechRunner{
		backendID: "rt-ptt",
		stopResult: StopResult{
			RawText:      "结束输入",
			SelectedText: "结束输入",
			Segments:     []speech.Segment{{SegmentID: 1, Revision: 1, Text: "结束输入"}},
		},
	}
	coord, deliv, _, _, _, _ := newVoiceCmdCoordinator(VoiceCommandModeZHEN, "fast", pttSpeech)
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption"})
	rec := waitVoiceCmdState(t, coord, StateRecording)

	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-ptt", 1, 1, "结束输入")
	time.Sleep(30 * time.Millisecond)
	if coord.StateSnapshot().State != StateRecording {
		t.Fatalf("PTT must remain recording after command phrase, got %s", coord.StateSnapshot().State)
	}
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTUp, Binding: "RightOption"})
	done := waitVoiceCmdState(t, coord, StateCompleted)
	if done.SelectedText != "结束输入" || len(deliv.texts()) != 1 || deliv.texts()[0] != "结束输入" {
		t.Fatalf("PTT should deliver literal command phrase, got snap=%+v deliv=%v", done, deliv.texts())
	}

	// 2. 由 PTT 共享前缀升级为 Toggle 后，冻结的配置生效，语音指令可触发
	promoSpeech := &voiceCmdSpeechRunner{
		backendID: "rt-promo",
		stopResult: StopResult{
			RawText:      "正文 结束输入",
			SelectedText: "正文 结束输入",
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "正文"},
				{SegmentID: 2, Revision: 1, Text: "结束输入"},
			},
		},
	}
	coord2, deliv2, _, _, _, _ := newVoiceCmdCoordinator(VoiceCommandModeZHEN, "fast", promoSpeech)
	coord2.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventPTTDown, Binding: "RightOption"})
	rec2 := waitVoiceCmdState(t, coord2, StateRecording)
	coord2.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	coord2.OnASRFinal(rec2.SessionID, rec2.Generation, "rt-promo", 2, 1, "结束输入")
	done2 := waitVoiceCmdState(t, coord2, StateCompleted)
	if done2.RawText != "正文" || len(deliv2.texts()) != 1 || deliv2.texts()[0] != "正文" {
		t.Fatalf("promoted Toggle should strip command and deliver body, got snap=%+v deliv=%v", done2, deliv2.texts())
	}
}

func TestVoiceCommandDisableCurrentSessionAndStaleEvents(t *testing.T) {
	speechRunner := &voiceCmdSpeechRunner{
		backendID: "rt-disable",
		stopResult: StopResult{
			RawText:      "结束输入",
			SelectedText: "结束输入",
			Segments:     []speech.Segment{{SegmentID: 1, Revision: 1, Text: "结束输入"}},
		},
	}
	coord, deliv, _, _, _, _ := newVoiceCmdCoordinator(VoiceCommandModeZHEN, "fast", speechRunner)
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec := waitVoiceCmdState(t, coord, StateRecording)

	// 过期代次与不匹配后端会话不得触发
	coord.OnASRFinal(rec.SessionID, rec.Generation+99, "rt-disable", 1, 1, "结束输入")
	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-other", 1, 1, "结束输入")
	time.Sleep(20 * time.Millisecond)
	if coord.StateSnapshot().State != StateRecording {
		t.Fatalf("stale/mismatched events must not trigger")
	}

	coord.OnASRPartial(rec.SessionID, rec.Generation, "取消输入")
	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-disable", 3, 1, "正文")
	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-disable", 2, 1, "取消输入")
	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-disable", 3, 1, "结束输入")
	if got := coord.StateSnapshot(); got.State != StateRecording || got.PartialText != "正文" {
		t.Fatalf("stale, duplicate or interim command changed session: %+v", got)
	}

	// 手动关闭总开关后，尚未命中的指令按正文处理
	coord.DisableVoiceCommandsForCurrentSession()
	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-disable", 4, 1, "结束输入")
	time.Sleep(20 * time.Millisecond)
	if coord.StateSnapshot().State != StateRecording {
		t.Fatalf("disabled session must not trigger voice command")
	}
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	done := waitVoiceCmdState(t, coord, StateCompleted)
	if done.SelectedText != "结束输入" || len(deliv.texts()) != 1 {
		t.Fatalf("expected literal delivery after disable, got %+v %v", done, deliv.texts())
	}

	// 后续新会话仍按 Dependencies.VoiceCommands() 重新冻结，不受上一会话关闭影响
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	recNext := waitVoiceCmdState(t, coord, StateRecording)
	coord.OnASRFinal(recNext.SessionID, recNext.Generation, "rt-disable", 1, 1, "结束输入")
	doneNext := waitVoiceCmdState(t, coord, StateCompleted)
	if doneNext.SelectedText != "" || len(deliv.texts()) != 1 {
		t.Fatalf("next session should re-read VoiceCommands and finish silently, got %+v %v", doneNext, deliv.texts())
	}
}

func TestVoiceCommandCallbackNonBlockingAndDisableAfterHitKeepsFinalizing(t *testing.T) {
	speechRunner := &voiceCmdSpeechRunner{
		backendID:   "rt-nonblock",
		stopBlock:   make(chan struct{}),
		stopStarted: make(chan struct{}),
		stopResult: StopResult{
			RawText:      "你好 结束输入",
			SelectedText: "你好 结束输入",
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 1, Text: "你好"},
				{SegmentID: 2, Revision: 1, Text: "结束输入"},
			},
		},
	}
	coord, deliv, _, _, _, _ := newVoiceCmdCoordinator(VoiceCommandModeZHEN, "fast", speechRunner)
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec := waitVoiceCmdState(t, coord, StateRecording)

	// 回调必须立即返回，不能阻塞在停录上
	start := time.Now()
	coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-nonblock", 2, 1, "结束输入")
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("OnASRFinal blocked for %v", elapsed)
	}
	<-speechRunner.stopStarted

	// 并发重复指令与关闭总开关不得改变已进入收尾的指令
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			coord.OnASRFinal(rec.SessionID, rec.Generation, "rt-nonblock", 2, 1, "取消输入")
			coord.DisableVoiceCommandsForCurrentSession()
		}()
	}
	wg.Wait()
	coord.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	coord.handleRecordingTimeout(rec.SessionID, rec.Generation)
	close(speechRunner.stopBlock)
	done := waitVoiceCmdState(t, coord, StateCompleted)
	if done.RawText != "你好" || len(deliv.texts()) != 1 || deliv.texts()[0] != "你好" {
		t.Fatalf("expected finalizing finish command to complete, got %+v %v", done, deliv.texts())
	}
	if _, stops, _ := speechRunner.counts(); stops != 1 {
		t.Fatalf("expected single stop call, got %d", stops)
	}
}

func TestVoiceCommandDismissDraftOnlyForMatchingSession(t *testing.T) {
	hud := &actionHUD{fakeHUD: &fakeHUD{}}
	runner := &voiceCmdSpeechRunner{backendID: "rt", stopResult: StopResult{
		RawText:  "正文取消输入",
		Segments: []speech.Segment{{SegmentID: 1, Revision: 1, Text: "正文"}, {SegmentID: 2, Revision: 1, Text: "取消输入"}},
	}}
	cfg := DefaultConfig()
	cfg.ShowHUD = true
	c := NewCoordinator(Dependencies{Speech: runner, HUD: hud, Focus: &d06Focus{captureInfo: d06TrustedTarget()}, VoiceCommands: func() string { return "zh" }}, cfg)
	defer c.Close()
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec := waitVoiceCmdState(t, c, StateRecording)
	c.OnASRFinal(rec.SessionID, rec.Generation, "rt", 2, 1, "取消输入")
	done := waitVoiceCmdState(t, c, StateCompleted)
	hud.cancel("stale")
	if s := c.StateSnapshot(); s.SelectedText != "正文" || !s.TransientResult {
		t.Fatal("unrelated dismissal cleared draft")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		hud.mu.Lock()
		draftVisible := len(hud.shows) > 0 && hud.shows[len(hud.shows)-1].State == "draft"
		hud.mu.Unlock()
		if draftVisible {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("expected a recoverable draft HUD")
		}
		time.Sleep(5 * time.Millisecond)
	}
	hud.cancel(done.SessionID)
	if s := c.StateSnapshot(); s.State != StateIdle || s.SelectedText != "" || s.RawText != "" || s.PartialText != "" {
		t.Fatal("draft survived explicit close")
	}
}

func TestVoiceCommandCustomPhrasesAndSnapshot(t *testing.T) {
	// 1. 自定义中英文 Finish / Cancel 替换默认词；仅英文结束词为默认时兼容 Stop dictation
	custom := wake.Phrases{
		ZH: wake.Commands{Wake: "嘿助手", Finish: "好了完成", Cancel: "算了作废"},
		EN: wake.Commands{Wake: "Hey kite", Finish: "Wrap it up", Cancel: "Drop draft"},
	}

	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "好了完成。"); got != VoiceCommandFinish {
		t.Fatalf("expected custom zh finish, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "算了作废!"); got != VoiceCommandCancel {
		t.Fatalf("expected custom zh cancel, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "结束输入"); got != VoiceCommandNone {
		t.Fatalf("default zh finish must be replaced, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "取消输入"); got != VoiceCommandNone {
		t.Fatalf("default zh cancel must be replaced, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "  wrap   IT up. "); got != VoiceCommandFinish {
		t.Fatalf("expected custom en finish, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "Drop draft"); got != VoiceCommandCancel {
		t.Fatalf("expected custom en cancel, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "Finish dictation"); got != VoiceCommandNone {
		t.Fatalf("default en finish must be replaced, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "Stop dictation"); got != VoiceCommandNone {
		t.Fatalf("Stop dictation must NOT match when en finish is customized, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, wake.Defaults(), "Stop dictation"); got != VoiceCommandFinish {
		t.Fatalf("Stop dictation should remain compatible for default en finish, got %q", got)
	}
	// 语言隔离与问号拒绝
	if got := matchVoiceCommand(VoiceCommandModeZH, custom, "Wrap it up"); got != VoiceCommandNone {
		t.Fatalf("en phrase must not match in zh mode, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeEN, custom, "好了完成"); got != VoiceCommandNone {
		t.Fatalf("zh phrase must not match in en mode, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "好了完成？"); got != VoiceCommandNone {
		t.Fatalf("question mark must not trigger finish, got %q", got)
	}
	if got := matchVoiceCommand(VoiceCommandModeZHEN, custom, "wrap it up?"); got != VoiceCommandNone {
		t.Fatalf("english question mark must not trigger finish, got %q", got)
	}

	// 2. 会话开始时快照 VoicePhrases，途中修改仅对下一轮新会话生效
	var mu sync.Mutex
	current := wake.Defaults()
	getPhrases := func() wake.Phrases {
		mu.Lock()
		defer mu.Unlock()
		return current
	}
	speechRunner := &voiceCmdSpeechRunner{
		backendID: "rt-snap",
		stopResult: StopResult{
			RawText:  "正文好了完成",
			Segments: []speech.Segment{{SegmentID: 1, Revision: 1, Text: "正文"}, {SegmentID: 2, Revision: 1, Text: "好了完成"}},
		},
	}
	focus := &d06Focus{captureInfo: d06TrustedTarget()}
	deliv := &voiceCmdDeliverer{}
	c := NewCoordinator(Dependencies{
		Speech:        speechRunner,
		Focus:         focus,
		Deliverer:     deliv,
		VoiceCommands: func() string { return VoiceCommandModeZHEN },
		VoicePhrases:  getPhrases,
	}, DefaultConfig())
	defer c.Close()

	// 会话 1 开始时仍是默认口令；途中改成 custom 后，custom 不得触发会话 1
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec1 := waitVoiceCmdState(t, c, StateRecording)
	mu.Lock()
	current = custom
	mu.Unlock()
	c.OnASRFinal(rec1.SessionID, rec1.Generation, "rt-snap", 2, 1, "好了完成")
	time.Sleep(20 * time.Millisecond)
	if st := c.StateSnapshot().State; st != StateRecording {
		t.Fatalf("mid-session phrase change must not affect active session, got %s", st)
	}
	if err := c.Cancel(); err != nil {
		t.Fatalf("cancel session 1 failed: %v", err)
	}
	waitVoiceCmdState(t, c, StateCancelled)

	// 会话 2 开始时快照到 custom，此时「好了完成」立即触发结束并保留正文
	c.HandleHotkeyEvent(platform.HotkeyEvent{Kind: platform.HotkeyEventToggle, Binding: "Option+Space"})
	rec2 := waitVoiceCmdState(t, c, StateRecording)
	c.OnASRFinal(rec2.SessionID, rec2.Generation, "rt-snap", 2, 1, "好了完成")
	done2 := waitVoiceCmdState(t, c, StateCompleted)
	if done2.SelectedText != "正文" || len(deliv.texts()) != 1 || deliv.texts()[0] != "正文" {
		t.Fatalf("expected session 2 custom finish to deliver body, got %+v delivered=%v", done2, deliv.texts())
	}
}
