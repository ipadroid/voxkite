package services

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type fakeCaptionUpdate struct {
	text  string
	final bool
}

type fakeCaptionWindow struct {
	mu      sync.Mutex
	updates []fakeCaptionUpdate
	closed  atomic.Bool
}

func (w *fakeCaptionWindow) Update(text string, final bool) {
	w.mu.Lock()
	w.updates = append(w.updates, fakeCaptionUpdate{text: text, final: final})
	w.mu.Unlock()
}

func (w *fakeCaptionWindow) Close() {
	w.closed.Store(true)
}

func (w *fakeCaptionWindow) snapshot() []fakeCaptionUpdate {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]fakeCaptionUpdate(nil), w.updates...)
}

type captionTestSession struct {
	cfg              speech.SessionConfig
	events           chan speech.Event
	finishTranscript speech.Transcript

	mu       sync.Mutex
	frames   []speech.AudioFrame
	closed   bool
	canceled bool
	finished bool
}

func newCaptionTestSession() *captionTestSession {
	return &captionTestSession{
		events: make(chan speech.Event, 32),
	}
}

func (s *captionTestSession) Events() <-chan speech.Event { return s.events }

func (s *captionTestSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.canceled || s.finished {
		return speech.ErrCanceled
	}
	s.frames = append(s.frames, speech.AudioFrame{
		Format: frame.Format,
		Data:   append([]byte(nil), frame.Data...),
	})
	return nil
}

func (s *captionTestSession) Finish(_ context.Context) (speech.Transcript, error) {
	s.mu.Lock()
	s.finished = true
	tr := s.finishTranscript
	if !s.closed {
		s.events <- speech.Event{Type: speech.EventSessionCompleted, Payload: tr}
		s.closed = true
		close(s.events)
	}
	s.mu.Unlock()
	return tr, nil
}

func (s *captionTestSession) Cancel() error {
	s.mu.Lock()
	s.canceled = true
	if !s.closed {
		s.closed = true
		close(s.events)
	}
	s.mu.Unlock()
	return nil
}

func (s *captionTestSession) Close() error {
	return s.Cancel()
}

type captionTestClient struct {
	sess         *captionTestSession
	transcribeFn func(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error)
}

func (c *captionTestClient) NewSession(_ context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	c.sess.cfg = cfg
	return c.sess, nil
}

func (c *captionTestClient) Transcribe(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
	if c.transcribeFn != nil {
		return c.transcribeFn(ctx, in)
	}
	return speech.Transcript{}, nil
}

func newCaptionTestService(t *testing.T, strategy string, cli SpeechClient) (*SpeechService, *fakeCaptureProvider, *fakeCaptionWindow) {
	t.Helper()
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if strategy != "" {
		cfg := mgr.GetPreferences()
		cfg.Audio.CaptionPunctuation = strategy
		if _, err := mgr.SavePreferences(cfg); err != nil {
			t.Fatalf("SavePreferences(%q): %v", strategy, err)
		}
	}
	prefSvc := NewPreferenceService(mgr, nil)
	rt := NewRuntimeService(RuntimeConfig{Preferences: prefSvc})
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipManaged
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Models = []ModelResidencyInfo{
		{ID: "zipformer-streaming-zh-en", Task: "asr_online", State: "loaded"},
		{ID: "sensevoice-int8", Task: "asr", State: "loaded"},
	}
	rt.mu.Unlock()
	capProv := &fakeCaptureProvider{
		perm:    audio.PermissionStatus{Microphone: "granted"},
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
	}
	svc := NewSpeechService(rt, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) { return cli, nil }
	svc.accurateClientFn = func() (SpeechClient, error) { return cli, nil }
	win := &fakeCaptionWindow{}
	svc.openCaptionsFn = func(_ func(), _ ...platform.CaptionOptions) platform.CaptionWindow {
		return win
	}
	return svc, capProv, win
}

func makePatternPCM(sampleCount int, offset byte) []byte {
	buf := make([]byte, sampleCount*2)
	for i := 0; i < sampleCount; i++ {
		val := uint16(i+int(offset)) & 0x7fff
		binary.LittleEndian.PutUint16(buf[i*2:i*2+2], val)
	}
	return buf
}

func TestD03_CaptionPunctuation_RawAutoAndNonCaptionIsolation(t *testing.T) {
	t.Run("raw strategy skips punctuate and transcribe", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{
			sess: sess,
			transcribeFn: func(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
				t.Fatal("raw strategy must not call Transcribe")
				return speech.Transcript{}, nil
			},
		}
		svc, capProv, win := newCaptionTestService(t, preferences.CaptionPunctuationRaw, cli)
		var punctCalls atomic.Int32
		svc.punctuateFn = func(context.Context, speech.PunctuationRequest) (speech.PunctuationResponse, error) {
			punctCalls.Add(1)
			return speech.PunctuationResponse{Text: "不应调用"}, nil
		}

		var mu sync.Mutex
		var finals []ASRTextEvent
		svc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
			if name == EventASRFinal {
				mu.Lock()
				finals = append(finals, ev)
				mu.Unlock()
			}
		}, nil)

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		capProv.streams[0].emit(makePatternPCM(1600, 1))
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptPartial,
			Payload: speech.Segment{SegmentID: 1, Revision: 1, Text: "你好", StartSample: 0, EndSample: 800},
		}
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Revision: 2, Text: "你好世界", StartSample: 0, EndSample: 1600},
		}
		waitUntil(t, 2*time.Second, "raw final event", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(finals) == 1
		})

		sess.finishTranscript = speech.Transcript{
			RawText:      "你好世界",
			SelectedText: "你好世界",
			Mode:         speech.ModeRaw,
			Segments:     []speech.Segment{{SegmentID: 1, Revision: 2, Text: "你好世界", StartSample: 0, EndSample: 1600}},
		}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if punctCalls.Load() != 0 {
			t.Fatalf("punctuate called %d times, want 0", punctCalls.Load())
		}
		if ev.RawText != "你好世界" || ev.SelectedText != "你好世界" || ev.Text != "你好世界" {
			t.Fatalf("unexpected completed event: %+v", ev)
		}
		ups := win.snapshot()
		if len(ups) < 2 || ups[0] != (fakeCaptionUpdate{text: "你好", final: false}) || ups[1] != (fakeCaptionUpdate{text: "你好世界", final: true}) {
			t.Fatalf("unexpected caption updates: %+v", ups)
		}
	})

	t.Run("auto strategy punctuates confirmed segments only and preserves raw timeline", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{sess: sess}
		svc, capProv, win := newCaptionTestService(t, preferences.CaptionPunctuationAuto, cli)

		var punctInputs []string
		svc.punctuateFn = func(_ context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error) {
			if req.Purpose != speech.PurposeGeneral {
				t.Fatalf("expected PurposeGeneral, got %q", req.Purpose)
			}
			punctInputs = append(punctInputs, req.Text)
			switch req.Text {
			case "你好世界":
				return speech.PunctuationResponse{Text: "你好，世界。"}, nil
			case "今天天气不错":
				return speech.PunctuationResponse{Text: "今天天气不错！"}, nil
			default:
				return speech.PunctuationResponse{Text: req.Text}, nil
			}
		}

		var mu sync.Mutex
		var partials, finals []ASRTextEvent
		svc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
			mu.Lock()
			defer mu.Unlock()
			switch name {
			case EventASRPartial:
				partials = append(partials, ev)
			case EventASRFinal:
				finals = append(finals, ev)
			}
		}, nil)

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		capProv.streams[0].emit(makePatternPCM(3200, 1))
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptPartial,
			Payload: speech.Segment{SegmentID: 1, Revision: 1, Text: "你好", StartSample: 0, EndSample: 800},
		}
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Revision: 2, Text: "你好世界", StartSample: 0, EndSample: 1600},
		}
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 2, Revision: 1, Text: "今天天气不错", StartSample: 1600, EndSample: 3200},
		}
		waitUntil(t, 2*time.Second, "auto final events", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(finals) == 2 && len(partials) == 1
		})

		mu.Lock()
		if partials[0].Text != "你好" {
			t.Fatalf("partial must remain raw, got %q", partials[0].Text)
		}
		if finals[0].Text != "你好，世界。" || finals[0].RawText != "你好世界" {
			t.Fatalf("final[0] mismatch: %+v", finals[0])
		}
		if finals[1].Text != "今天天气不错！" || finals[1].RawText != "今天天气不错" {
			t.Fatalf("final[1] mismatch: %+v", finals[1])
		}
		mu.Unlock()

		sess.finishTranscript = speech.Transcript{
			RawText:      "你好世界今天天气不错",
			SelectedText: "你好世界今天天气不错",
			Mode:         speech.ModeRaw,
			Segments: []speech.Segment{
				{SegmentID: 1, Revision: 2, Text: "你好世界", StartSample: 0, EndSample: 1600},
				{SegmentID: 2, Revision: 1, Text: "今天天气不错", StartSample: 1600, EndSample: 3200},
			},
		}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if ev.RawText != "你好世界今天天气不错" {
			t.Fatalf("RawText mutated: %q", ev.RawText)
		}
		if len(ev.Segments) != 2 || ev.Segments[0].Text != "你好世界" || ev.Segments[0].StartSample != 0 || ev.Segments[0].EndSample != 1600 {
			t.Fatalf("Segments raw timeline mutated: %+v", ev.Segments)
		}
		if ev.SelectedText != "你好，世界。今天天气不错！" || ev.Text != "你好，世界。今天天气不错！" {
			t.Fatalf("Completed display text mismatch: Selected=%q Text=%q", ev.SelectedText, ev.Text)
		}
		if len(punctInputs) != 2 {
			t.Fatalf("punctuate called %d times, want 2 (partials must not be punctuated)", len(punctInputs))
		}
		ups := win.snapshot()
		if len(ups) == 0 || ups[len(ups)-1].text != "你好，世界。今天天气不错！" || !ups[len(ups)-1].final {
			t.Fatalf("last caption update mismatch: %+v", ups)
		}
	})

	t.Run("non-caption realtime does not invoke caption punctuation", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{
			sess: sess,
			transcribeFn: func(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
				t.Fatal("non-caption realtime must not call Transcribe")
				return speech.Transcript{}, nil
			},
		}
		svc, capProv, _ := newCaptionTestService(t, preferences.CaptionPunctuationAuto, cli)
		svc.punctuateFn = func(context.Context, speech.PunctuationRequest) (speech.PunctuationResponse, error) {
			t.Fatal("non-caption realtime must not call Punctuate")
			return speech.PunctuationResponse{}, nil
		}
		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: false, Model: "sensevoice-int8"})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		capProv.streams[0].emit(makePatternPCM(640, 2))
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Text: "普通听写原文", StartSample: 0, EndSample: 320},
		}
		sess.finishTranscript = speech.Transcript{RawText: "普通听写原文", SelectedText: "普通听写原文", Mode: speech.ModeFast}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if ev.SelectedText != "普通听写原文" {
			t.Fatalf("unexpected non-caption result: %+v", ev)
		}
	})
}

func TestD03_CaptionPunctuation_AccurateStreamingAndSegmented(t *testing.T) {
	t.Run("streaming accurate slices exact PCM into WAV for sensevoice-int8", func(t *testing.T) {
		sess := newCaptionTestSession()
		var gotReq speech.TranscribeRequest
		var gotWAV []byte
		cli := &captionTestClient{
			sess: sess,
			transcribeFn: func(_ context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
				gotReq = in
				data, err := io.ReadAll(in.Audio)
				if err != nil {
					return speech.Transcript{}, err
				}
				gotWAV = data
				return speech.Transcript{
					RawText:      "高精度，复识别！",
					SelectedText: "高精度，复识别！",
					Mode:         speech.ModeRaw,
				}, nil
			},
		}
		svc, capProv, _ := newCaptionTestService(t, preferences.CaptionPunctuationAccurate, cli)

		var mu sync.Mutex
		var finals []ASRTextEvent
		svc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
			if name == EventASRFinal {
				mu.Lock()
				finals = append(finals, ev)
				mu.Unlock()
			}
		}, nil)

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true, CaptionMode: "streaming"})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}

		// 发送 3 段共 3000 samples (6000 bytes) 的可验证 PCM 模式
		allPCM := makePatternPCM(3000, 7)
		capProv.streams[0].emit(allPCM[0:2000])
		capProv.streams[0].emit(allPCM[2000:4000])
		capProv.streams[0].emit(allPCM[4000:6000])

		// 在线端点只确认中间段 [1000, 2500)
		waitUntil(t, 2*time.Second, "pcm fed to session", func() bool {
			sess.mu.Lock()
			defer sess.mu.Unlock()
			total := 0
			for _, f := range sess.frames {
				total += len(f.Data)
			}
			return total == 6000
		})
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Revision: 1, Text: "在线原文", StartSample: 1000, EndSample: 2500},
		}

		waitUntil(t, 2*time.Second, "accurate final event", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(finals) == 1
		})

		if gotReq.Model != "sensevoice-int8" || gotReq.Mode != speech.ModeRaw || gotReq.Purpose != speech.PurposeGeneral {
			t.Fatalf("unexpected transcribe request: %+v", gotReq)
		}
		if len(gotWAV) != 44+3000 || string(gotWAV[0:4]) != "RIFF" || string(gotWAV[8:12]) != "WAVE" {
			t.Fatalf("unexpected WAV header/size: len=%d", len(gotWAV))
		}
		wantSlice := allPCM[2000:5000]
		if !bytes.Equal(gotWAV[44:], wantSlice) {
			t.Fatalf("WAV PCM slice mismatch")
		}

		mu.Lock()
		if finals[0].Text != "高精度，复识别！" || finals[0].RawText != "在线原文" {
			t.Fatalf("final mismatch: %+v", finals[0])
		}
		mu.Unlock()

		sess.finishTranscript = speech.Transcript{
			RawText:      "在线原文",
			SelectedText: "在线原文",
			Mode:         speech.ModeRaw,
			Segments:     []speech.Segment{{SegmentID: 1, Revision: 1, Text: "在线原文", StartSample: 1000, EndSample: 2500}},
		}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if ev.RawText != "在线原文" || ev.SelectedText != "高精度，复识别！" || ev.Text != "高精度，复识别！" {
			t.Fatalf("completed mismatch: %+v", ev)
		}
		if len(ev.Segments) != 1 || ev.Segments[0].StartSample != 1000 || ev.Segments[0].EndSample != 2500 || ev.Segments[0].Text != "在线原文" {
			t.Fatalf("segments mismatch: %+v", ev.Segments)
		}
	})

	t.Run("segmented accurate uses offline sensevoice-int8 directly without re-transcribe", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{
			sess: sess,
			transcribeFn: func(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
				t.Fatal("segmented accurate must not re-transcribe")
				return speech.Transcript{}, nil
			},
		}
		svc, _, _ := newCaptionTestService(t, preferences.CaptionPunctuationAccurate, cli)
		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true, CaptionMode: "segmented"})
		if err != nil {
			t.Fatalf("StartRealtime segmented: %v", err)
		}
		if ref.Model != "sensevoice-int8" {
			t.Fatalf("segmented accurate model = %q, want sensevoice-int8", ref.Model)
		}
		_ = svc.CancelRealtime(ref.SessionID)
	})
}

func TestD03_CaptionPunctuation_FallbacksBoundedBufferAndRace(t *testing.T) {
	t.Run("auto fallback preserves raw text and adds warning on error or timeout", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{sess: sess}
		svc, _, _ := newCaptionTestService(t, preferences.CaptionPunctuationAuto, cli)
		svc.captionPostTimeout = 40 * time.Millisecond
		svc.punctuateFn = func(ctx context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error) {
			if req.Text == "慢请求" {
				<-ctx.Done()
				return speech.PunctuationResponse{}, ctx.Err()
			}
			return speech.PunctuationResponse{}, &ServiceError{Code: "MODEL_NOT_READY", Message: "标点模型未安装"}
		}

		var mu sync.Mutex
		var finals []ASRTextEvent
		svc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
			if name == EventASRFinal {
				mu.Lock()
				finals = append(finals, ev)
				mu.Unlock()
			}
		}, nil)

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Text: "缺模型原文", StartSample: 0, EndSample: 800},
		}
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 2, Text: "慢请求", StartSample: 800, EndSample: 1600},
		}
		waitUntil(t, 2*time.Second, "fallback finals", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(finals) == 2
		})

		mu.Lock()
		if finals[0].Text != "缺模型原文" || len(finals[0].Warnings) == 0 {
			t.Fatalf("expected raw fallback with warning, got %+v", finals[0])
		}
		if finals[1].Text != "慢请求" || len(finals[1].Warnings) == 0 {
			t.Fatalf("expected timeout fallback with warning, got %+v", finals[1])
		}
		mu.Unlock()

		sess.finishTranscript = speech.Transcript{
			RawText:      "缺模型原文慢请求",
			SelectedText: "缺模型原文慢请求",
			Mode:         speech.ModeRaw,
		}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if ev.SelectedText != "缺模型原文慢请求" || len(ev.Warnings) == 0 {
			t.Fatalf("completed fallback mismatch: %+v", ev)
		}
	})

	t.Run("bounded PCM buffer evicts old samples and accurate falls back cleanly", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{
			sess: sess,
			transcribeFn: func(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
				t.Fatal("evicted range should not call Transcribe")
				return speech.Transcript{}, nil
			},
		}
		svc, capProv, _ := newCaptionTestService(t, preferences.CaptionPunctuationAccurate, cli)
		svc.captionPCMWindowBytes = 2000 // 仅保留最近 1000 samples

		var mu sync.Mutex
		var finals []ASRTextEvent
		svc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
			if name == EventASRFinal {
				mu.Lock()
				finals = append(finals, ev)
				mu.Unlock()
			}
		}, nil)

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		// 发送 2500 samples (5000 bytes)，早期 [0, 1500) 已被淘汰
		capProv.streams[0].emit(makePatternPCM(2500, 3))
		waitUntil(t, 2*time.Second, "all pcm fed", func() bool {
			sess.mu.Lock()
			defer sess.mu.Unlock()
			total := 0
			for _, f := range sess.frames {
				total += len(f.Data)
			}
			return total == 5000
		})

		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Text: "早期过期片段", StartSample: 0, EndSample: 800},
		}
		waitUntil(t, 2*time.Second, "evicted fallback final", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(finals) == 1
		})
		mu.Lock()
		if finals[0].Text != "早期过期片段" || len(finals[0].Warnings) == 0 {
			t.Fatalf("expected evicted fallback with warning, got %+v", finals[0])
		}
		mu.Unlock()
		_ = svc.CancelRealtime(ref.SessionID)
	})

	t.Run("stale final result must not overwrite newer partial on caption window", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{sess: sess}
		svc, _, win := newCaptionTestService(t, preferences.CaptionPunctuationAuto, cli)

		started := make(chan struct{})
		release := make(chan struct{})
		svc.punctuateFn = func(ctx context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error) {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return speech.PunctuationResponse{}, ctx.Err()
			}
			return speech.PunctuationResponse{Text: "旧段加标点。"}, nil
		}

		var finalCount atomic.Int32
		svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
			if name == EventASRFinal {
				finalCount.Add(1)
			}
		}, nil)

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Text: "旧段", StartSample: 0, EndSample: 800},
		}
		<-started

		// 在旧段异步标点期间，新 partial 到达
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptPartial,
			Payload: speech.Segment{SegmentID: 2, Revision: 1, Text: "新正在说的话", StartSample: 800, EndSample: 1600},
		}
		waitUntil(t, 2*time.Second, "new partial updated window", func() bool {
			ups := win.snapshot()
			return len(ups) > 0 && ups[len(ups)-1].text == "新正在说的话"
		})

		// 放行旧段标点结果
		close(release)
		waitUntil(t, 2*time.Second, "old final emitted once", func() bool {
			return finalCount.Load() == 1
		})

		// 悬浮窗最后一个显示必须仍是新 partial，不能被旧段结果覆盖
		ups := win.snapshot()
		last := ups[len(ups)-1]
		if last.text != "新正在说的话" || last.final {
			t.Fatalf("stale final overwrote newer partial: %+v", ups)
		}
		if finalCount.Load() != 1 {
			t.Fatalf("expected exactly 1 final event, got %d", finalCount.Load())
		}
		_ = svc.CancelRealtime(ref.SessionID)
	})

	t.Run("cancel aborts in-flight punctuation immediately without blocking or completing", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{sess: sess}
		svc, _, _ := newCaptionTestService(t, preferences.CaptionPunctuationAuto, cli)

		inFlight := make(chan struct{})
		canceledObserved := make(chan struct{})
		svc.punctuateFn = func(ctx context.Context, _ speech.PunctuationRequest) (speech.PunctuationResponse, error) {
			close(inFlight)
			<-ctx.Done()
			close(canceledObserved)
			return speech.PunctuationResponse{}, ctx.Err()
		}

		var completedCount atomic.Int32
		svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
			if name == EventASRCompleted {
				completedCount.Add(1)
			}
		}, nil)

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Text: "等待取消", StartSample: 0, EndSample: 800},
		}
		<-inFlight

		done := make(chan error, 1)
		go func() {
			done <- svc.CancelRealtime(ref.SessionID)
		}()

		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("CancelRealtime: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("CancelRealtime blocked on in-flight punctuation")
		}
		select {
		case <-canceledObserved:
		case <-time.After(2 * time.Second):
			t.Fatal("in-flight punctuation ctx was not canceled")
		}
		if completedCount.Load() != 0 {
			t.Fatalf("canceled session must not emit completed, got %d", completedCount.Load())
		}
		if !errors.Is(svc.CancelRealtime(ref.SessionID), nil) {
			t.Fatal("idempotent cancel failed")
		}
	})
}

func TestD03_CaptionPunctuation_ReviewFixes(t *testing.T) {
	t.Run("assessment purpose with Captions is rejected", func(t *testing.T) {
		cli := &captionTestClient{sess: newCaptionTestSession()}
		svc, _, _ := newCaptionTestService(t, preferences.CaptionPunctuationAuto, cli)
		_, err := svc.StartRealtime(RealtimeStartRequest{
			Captions: true,
			Purpose:  string(speech.PurposeAssessment),
		})
		if err == nil || mapSpeechError(err).Code != "INVALID_ARGUMENT" {
			t.Fatalf("expected INVALID_ARGUMENT for assessment captions, got: %v", err)
		}
	})

	t.Run("auto locks runtime client at session start", func(t *testing.T) {
		var oldCalls, newCalls atomic.Int32
		oldSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			oldCalls.Add(1)
			_, _ = w.Write([]byte(`{"text":"旧服务标点。"}`))
		}))
		defer oldSrv.Close()
		newSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			newCalls.Add(1)
			_, _ = w.Write([]byte(`{"text":"新服务标点。"}`))
		}))
		defer newSrv.Close()

		oldRC, err := NewRuntimeClient(oldSrv.URL, TokenPair{Inference: "inf", Admin: "adm"})
		if err != nil {
			t.Fatal(err)
		}
		newRC, err := NewRuntimeClient(newSrv.URL, TokenPair{Inference: "inf", Admin: "adm"})
		if err != nil {
			t.Fatal(err)
		}

		mgr, err := preferences.NewManager(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		prefSvc := NewPreferenceService(mgr, nil)
		rt := NewRuntimeService(RuntimeConfig{Preferences: prefSvc})
		rt.mu.Lock()
		rt.snapshot.Ownership = OwnershipManaged
		rt.snapshot.ConnState = ConnConnected
		rt.snapshot.Models = []ModelResidencyInfo{
			{ID: "zipformer-streaming-zh-en", Task: "asr_online", State: "loaded"},
			{ID: "sensevoice-int8", Task: "asr", State: "loaded"},
		}
		rt.client = oldRC
		rt.mu.Unlock()

		capProv := &fakeCaptureProvider{
			perm:    audio.PermissionStatus{Microphone: "granted"},
			devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		}
		sess := newCaptionTestSession()
		svc := NewSpeechService(rt, NewAudioService(capProv))
		svc.clientFactory = func() (SpeechClient, error) { return &captionTestClient{sess: sess}, nil }
		svc.openCaptionsFn = func(_ func(), _ ...platform.CaptionOptions) platform.CaptionWindow {
			return &fakeCaptionWindow{}
		}

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		// 会话中途更换 RuntimeService 的 client，不应影响已开始的字幕会话
		rt.mu.Lock()
		rt.client = newRC
		rt.mu.Unlock()

		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Text: "测试锁定", StartSample: 0, EndSample: 800},
		}
		sess.finishTranscript = speech.Transcript{
			RawText:  "测试锁定",
			Mode:     speech.ModeRaw,
			Segments: []speech.Segment{{SegmentID: 1, Text: "测试锁定", StartSample: 0, EndSample: 800}},
		}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if ev.SelectedText != "旧服务标点。" || oldCalls.Load() == 0 || newCalls.Load() != 0 {
			t.Fatalf("expected locked old client only, got selected=%q old=%d new=%d", ev.SelectedText, oldCalls.Load(), newCalls.Load())
		}
	})

	t.Run("accurate appends PCM before Feed so final inside Feed sees tail frame", func(t *testing.T) {
		sess := newCaptionTestSession()
		var gotWAV []byte
		cli := &captionTestClient{
			sess: sess,
			transcribeFn: func(_ context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
				var err error
				gotWAV, err = io.ReadAll(in.Audio)
				if err != nil {
					return speech.Transcript{}, err
				}
				return speech.Transcript{RawText: "尾帧精准。", SelectedText: "尾帧精准。", Mode: speech.ModeRaw}, nil
			},
		}
		svc, capProv, _ := newCaptionTestService(t, preferences.CaptionPunctuationAccurate, cli)

		// 包装 session，使 Feed 在返回前立即同步发送 final
		wantPCM := makePatternPCM(320, 9)
		wrappedSess := &feedEmitsFinalSession{
			captionTestSession: sess,
			onFeed: func(frame speech.AudioFrame) {
				sess.events <- speech.Event{
					Type:    speech.EventTranscriptFinal,
					Payload: speech.Segment{SegmentID: 1, Text: "尾帧", StartSample: 0, EndSample: int64(len(frame.Data) / 2)},
				}
			},
		}
		svc.clientFactory = func() (SpeechClient, error) {
			return &customSessionClient{sess: wrappedSess, transcribeFn: cli.transcribeFn}, nil
		}
		svc.accurateClientFn = func() (SpeechClient, error) {
			return &customSessionClient{sess: wrappedSess, transcribeFn: cli.transcribeFn}, nil
		}

		var mu sync.Mutex
		var finals []ASRTextEvent
		svc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
			if name == EventASRFinal {
				mu.Lock()
				finals = append(finals, ev)
				mu.Unlock()
			}
		}, nil)

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		capProv.streams[0].emit(wantPCM)

		waitUntil(t, 2*time.Second, "final from Feed", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(finals) == 1
		})
		if len(gotWAV) != 44+len(wantPCM) || !bytes.Equal(gotWAV[44:], wantPCM) {
			t.Fatalf("tail frame missing from WAV: got=%d want=%d", len(gotWAV), 44+len(wantPCM))
		}
		_ = svc.CancelRealtime(ref.SessionID)
	})

	t.Run("accurate without segments and evicted start falls back to full RawText", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{
			sess: sess,
			transcribeFn: func(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
				t.Fatal("must not replace full RawText with tail-only window when SampleRange start > 0")
				return speech.Transcript{}, nil
			},
		}
		svc, capProv, _ := newCaptionTestService(t, preferences.CaptionPunctuationAccurate, cli)
		svc.captionPCMWindowBytes = 1000 // 500 samples

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		capProv.streams[0].emit(makePatternPCM(1200, 1)) // 2400 bytes -> 淘汰前 700 samples
		waitUntil(t, 2*time.Second, "pcm fed", func() bool {
			sess.mu.Lock()
			defer sess.mu.Unlock()
			total := 0
			for _, f := range sess.frames {
				total += len(f.Data)
			}
			return total == 2400
		})

		fullRaw := "完整  原文 保留\t空白"
		sess.finishTranscript = speech.Transcript{
			RawText:      fullRaw,
			SelectedText: fullRaw,
			Mode:         speech.ModeRaw,
			Segments:     nil,
		}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if ev.SelectedText != fullRaw || ev.Text != fullRaw || len(ev.Warnings) == 0 {
			t.Fatalf("expected full RawText fallback with warning, got: %+v", ev)
		}
	})

	t.Run("warning leaks no downstream message or path and full fallback preserves RawText", func(t *testing.T) {
		sess := newCaptionTestSession()
		cli := &captionTestClient{sess: sess}
		svc, _, _ := newCaptionTestService(t, preferences.CaptionPunctuationAuto, cli)
		svc.punctuateFn = func(context.Context, speech.PunctuationRequest) (speech.PunctuationResponse, error) {
			return speech.PunctuationResponse{}, &ServiceError{
				Code:    "MODEL_NOT_READY",
				Message: "/Users/secret/private/ct-transformer/model.int8.onnx missing",
			}
		}

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Text: "seg1", StartSample: 0, EndSample: 400},
		}
		fullRaw := "seg1   with  custom   spacing"
		sess.finishTranscript = speech.Transcript{
			RawText:      fullRaw,
			SelectedText: fullRaw,
			Mode:         speech.ModeRaw,
			Segments:     []speech.Segment{{SegmentID: 1, Text: "seg1", StartSample: 0, EndSample: 400}},
		}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if ev.SelectedText != fullRaw {
			t.Fatalf("full fallback altered spacing: got=%q want=%q", ev.SelectedText, fullRaw)
		}
		joined := strings.Join(ev.Warnings, ";")
		if strings.Contains(joined, "/Users/secret") || strings.Contains(joined, "model.int8.onnx") {
			t.Fatalf("warning leaked downstream message/path: %q", joined)
		}
		if !strings.Contains(joined, "MODEL_NOT_READY") {
			t.Fatalf("warning missing fixed error code category: %q", joined)
		}
	})

	t.Run("boundedPCMBuffer ring wrap-around slice accuracy", func(t *testing.T) {
		buf := newBoundedPCMBuffer(1000) // 500 samples
		p1 := makePatternPCM(400, 1)
		p2 := makePatternPCM(350, 2)
		buf.Append(p1)
		buf.Append(p2) // 总共 750 samples，baseSample 应为 250

		start, end := buf.SampleRange()
		if start != 250 || end != 750 {
			t.Fatalf("SampleRange = [%d, %d), want [250, 750)", start, end)
		}
		if _, ok := buf.Slice(200, 300); ok {
			t.Fatal("expected evicted range to fail")
		}
		// 跨环形边界切片 [300, 600)
		got, ok := buf.Slice(300, 600)
		if !ok || len(got) != 600 {
			t.Fatalf("Slice failed: ok=%v len=%d", ok, len(got))
		}
		want := append(append([]byte(nil), p1[600:800]...), p2[0:400]...)
		if !bytes.Equal(got, want) {
			t.Fatal("ring wrap-around slice data mismatch")
		}
	})

	t.Run("concurrent submit and stop/cancel stress emits completed once on stop", func(t *testing.T) {
		for round := 0; round < 10; round++ {
			sess := newCaptionTestSession()
			cli := &captionTestClient{sess: sess}
			svc, _, _ := newCaptionTestService(t, preferences.CaptionPunctuationAuto, cli)
			svc.punctuateFn = func(_ context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error) {
				return speech.PunctuationResponse{Text: req.Text + "。"}, nil
			}
			var completedCount atomic.Int32
			svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
				if name == EventASRCompleted {
					completedCount.Add(1)
				}
			}, nil)

			ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
			if err != nil {
				t.Fatal(err)
			}
			var segs []speech.Segment
			for i := 1; i <= 5; i++ {
				seg := speech.Segment{SegmentID: i, Text: fmt.Sprintf("第%d句", i), StartSample: int64((i - 1) * 400), EndSample: int64(i * 400)}
				segs = append(segs, seg)
				sess.events <- speech.Event{Type: speech.EventTranscriptPartial, Payload: seg}
				sess.events <- speech.Event{Type: speech.EventTranscriptFinal, Payload: seg}
			}
			sess.finishTranscript = speech.Transcript{
				RawText:  "第1句第2句第3句第4句第5句",
				Mode:     speech.ModeRaw,
				Segments: segs,
			}
			if round%2 == 0 {
				ev, err := svc.StopRealtime(ref.SessionID)
				if err != nil {
					t.Fatalf("round %d StopRealtime: %v", round, err)
				}
				if completedCount.Load() != 1 {
					t.Fatalf("round %d completedCount = %d, want 1", round, completedCount.Load())
				}
				if !strings.HasSuffix(ev.SelectedText, "第5句。") {
					t.Fatalf("round %d lost trailing final: %q", round, ev.SelectedText)
				}
			} else {
				if err := svc.CancelRealtime(ref.SessionID); err != nil {
					t.Fatalf("round %d CancelRealtime: %v", round, err)
				}
				if completedCount.Load() != 0 {
					t.Fatalf("round %d canceled completedCount = %d, want 0", round, completedCount.Load())
				}
			}
		}
	})

	t.Run("external ownership skips punctuate and accurate re-transcribe without affecting main ASR or segmented mode", func(t *testing.T) {
		extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("must not send caption text to external service: %s", r.URL.Path)
		}))
		defer extSrv.Close()
		extRC, err := NewRuntimeClient(extSrv.URL, TokenPair{Inference: "inf", Admin: "adm"})
		if err != nil {
			t.Fatal(err)
		}

		for _, strategy := range []string{preferences.CaptionPunctuationAuto, preferences.CaptionPunctuationAccurate} {
			t.Run(strategy, func(t *testing.T) {
				sess := newCaptionTestSession()
				cli := &captionTestClient{
					sess: sess,
					transcribeFn: func(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
						t.Fatalf("must not send PCM WAV to external service in %s mode", strategy)
						return speech.Transcript{}, nil
					},
				}
				svc, capProv, _ := newCaptionTestService(t, strategy, cli)
				svc.runtime.mu.Lock()
				svc.runtime.snapshot.Ownership = OwnershipExternal
				svc.runtime.client = extRC
				svc.runtime.mu.Unlock()

				ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
				if err != nil {
					t.Fatalf("StartRealtime: %v", err)
				}
				capProv.streams[0].emit(makePatternPCM(800, 1))
				sess.events <- speech.Event{
					Type:    speech.EventTranscriptFinal,
					Payload: speech.Segment{SegmentID: 1, Text: "外部服务原文", StartSample: 0, EndSample: 400},
				}
				sess.finishTranscript = speech.Transcript{
					RawText:  "外部服务原文",
					Mode:     speech.ModeRaw,
					Segments: []speech.Segment{{SegmentID: 1, Text: "外部服务原文", StartSample: 0, EndSample: 400}},
				}
				ev, err := svc.StopRealtime(ref.SessionID)
				if err != nil {
					t.Fatalf("StopRealtime: %v", err)
				}
				if ev.SelectedText != "外部服务原文" || len(ev.Warnings) == 0 {
					t.Fatalf("expected raw fallback with warning on external service, got: %+v", ev)
				}
			})
		}

		// 验证外部服务下分段模式与普通主 ASR 不受影响
		sessSeg := newCaptionTestSession()
		svcSeg, _, _ := newCaptionTestService(t, preferences.CaptionPunctuationAccurate, &captionTestClient{sess: sessSeg})
		svcSeg.runtime.mu.Lock()
		svcSeg.runtime.snapshot.Ownership = OwnershipExternal
		svcSeg.runtime.client = extRC
		svcSeg.runtime.mu.Unlock()

		refSeg, err := svcSeg.StartRealtime(RealtimeStartRequest{Captions: true, CaptionMode: "segmented", Model: "sensevoice-int8"})
		if err != nil {
			t.Fatalf("segmented StartRealtime on external failed: %v", err)
		}
		sessSeg.finishTranscript = speech.Transcript{RawText: "分段离线原文", SelectedText: "分段离线原文", Mode: speech.ModeRaw}
		evSeg, err := svcSeg.StopRealtime(refSeg.SessionID)
		if err != nil || evSeg.SelectedText != "分段离线原文" {
			t.Fatalf("segmented StopRealtime failed: ev=%+v err=%v", evSeg, err)
		}
	})

	t.Run("mid-start switch from external to managed does not send PCM to stale external cli", func(t *testing.T) {
		extSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t.Fatalf("must not send request to stale external service: %s", r.URL.Path)
		}))
		defer extSrv.Close()
		extRC, err := NewRuntimeClient(extSrv.URL, TokenPair{Inference: "inf", Admin: "adm"})
		if err != nil {
			t.Fatal(err)
		}

		managedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"raw_text":"受管复识别","selected_text":"受管复识别","mode":"raw"}`))
		}))
		defer managedSrv.Close()
		managedRC, err := NewRuntimeClient(managedSrv.URL, TokenPair{Inference: "inf", Admin: "adm"})
		if err != nil {
			t.Fatal(err)
		}

		mgr, err := preferences.NewManager(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		cfg := mgr.GetPreferences()
		cfg.Audio.CaptionPunctuation = preferences.CaptionPunctuationAccurate
		if _, err := mgr.SavePreferences(cfg); err != nil {
			t.Fatal(err)
		}
		prefSvc := NewPreferenceService(mgr, nil)
		rt := NewRuntimeService(RuntimeConfig{Preferences: prefSvc})
		rt.mu.Lock()
		rt.snapshot.Ownership = OwnershipExternal
		rt.snapshot.ConnState = ConnConnected
		rt.snapshot.Models = []ModelResidencyInfo{
			{ID: "zipformer-streaming-zh-en", Task: "asr_online", State: "loaded"},
			{ID: "sensevoice-int8", Task: "asr", State: "loaded"},
		}
		rt.client = extRC
		rt.mu.Unlock()

		capProv := &fakeCaptureProvider{
			perm:    audio.PermissionStatus{Microphone: "granted"},
			devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		}
		sess := newCaptionTestSession()
		svc := NewSpeechService(rt, NewAudioService(capProv))
		svc.openCaptionsFn = func(_ func(), _ ...platform.CaptionOptions) platform.CaptionWindow {
			return &fakeCaptionWindow{}
		}

		// 模拟主识别 clientFactory 取到旧外部 cli 后，在 WS 建连前切为 managedRC
		staleExternalCli := &captionTestClient{
			sess: sess,
			transcribeFn: func(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
				t.Fatal("accurate re-transcribe leaked PCM to stale external client!")
				return speech.Transcript{}, nil
			},
		}
		svc.clientFactory = func() (SpeechClient, error) {
			rt.mu.Lock()
			rt.snapshot.Ownership = OwnershipManaged
			rt.client = managedRC
			rt.mu.Unlock()
			return staleExternalCli, nil
		}

		ref, err := svc.StartRealtime(RealtimeStartRequest{Captions: true})
		if err != nil {
			t.Fatalf("StartRealtime: %v", err)
		}
		capProv.streams[0].emit(makePatternPCM(800, 1))
		sess.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Text: "开启途中切换原文", StartSample: 0, EndSample: 400},
		}
		sess.finishTranscript = speech.Transcript{
			RawText:  "开启途中切换原文",
			Mode:     speech.ModeRaw,
			Segments: []speech.Segment{{SegmentID: 1, Text: "开启途中切换原文", StartSample: 0, EndSample: 400}},
		}
		ev, err := svc.StopRealtime(ref.SessionID)
		if err != nil {
			t.Fatalf("StopRealtime: %v", err)
		}
		if ev.SelectedText != "开启途中切换原文" || len(ev.Warnings) == 0 {
			t.Fatalf("expected raw fallback locked at pre-start external state, got: %+v", ev)
		}
	})
}

type feedEmitsFinalSession struct {
	*captionTestSession
	onFeed func(speech.AudioFrame)
}

func (s *feedEmitsFinalSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	if s.onFeed != nil {
		s.onFeed(frame)
	}
	return s.captionTestSession.Feed(ctx, frame)
}

type customSessionClient struct {
	sess         speech.Session
	transcribeFn func(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error)
}

func (c *customSessionClient) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return c.sess, nil
}

func (c *customSessionClient) Transcribe(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
	if c.transcribeFn != nil {
		return c.transcribeFn(ctx, in)
	}
	return speech.Transcript{}, nil
}
