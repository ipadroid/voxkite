package services

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type d03RecordingSession struct {
	*fakeSpeechSession
	feedErr     error
	mu          sync.Mutex
	chunks      [][]byte
	finishAfter bool
	closed      atomic.Bool
}

func (s *d03RecordingSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	if s.feedErr != nil {
		return s.feedErr
	}
	s.mu.Lock()
	s.chunks = append(s.chunks, append([]byte(nil), frame.Data...))
	s.mu.Unlock()
	return s.fakeSpeechSession.Feed(ctx, frame)
}

func (s *d03RecordingSession) Finish(ctx context.Context) (speech.Transcript, error) {
	s.mu.Lock()
	s.finishAfter = true
	s.mu.Unlock()
	return s.fakeSpeechSession.Finish(ctx)
}

func (s *d03RecordingSession) Close() error {
	s.closed.Store(true)
	return s.fakeSpeechSession.Close()
}

type d03StopErrStream struct {
	audio.CaptureStream
	stopErr error
}

func (s *d03StopErrStream) Stop() error {
	_ = s.CaptureStream.Stop()
	return s.stopErr
}

type d03StopErrProvider struct {
	*fakeCaptureProvider
	stopErr error
}

func (p *d03StopErrProvider) OpenCapture(deviceID string) (audio.CaptureStream, error) {
	st, err := p.fakeCaptureProvider.OpenCapture(deviceID)
	if err != nil {
		return nil, err
	}
	return &d03StopErrStream{CaptureStream: st, stopErr: p.stopErr}, nil
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timeout waiting for %s", desc)
}

func TestD03SpeechServiceRealtimeTerminalErrorStopsCapture(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	sess := &d03RecordingSession{
		fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 16)},
	}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) {
		return &d03StaticClient{sess: sess}, nil
	}

	var mu sync.Mutex
	var failedCount, completedCount int
	svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			completedCount++
			mu.Unlock()
		}
	}, func(name string, ev TaskProgressEvent) {
		if name == EventTaskFailed && ev.Terminal {
			mu.Lock()
			failedCount++
			mu.Unlock()
		}
	})

	ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	capProv.streams[0].emit(make([]byte, 640))

	// 模拟服务端发送 terminal error 后关闭 Events，非字幕正常录音必须立即停采集
	sess.events <- speech.Event{
		Type: speech.EventError,
		Payload: speech.ErrorPayload{
			Error:    speech.ErrorBody{Code: speech.CodeInternal, Message: "backend boom", Retryable: false},
			Terminal: true,
		},
	}
	_ = sess.Close()

	waitUntil(t, 2*time.Second, "capture stream stopped after terminal error", func() bool {
		return capProv.streams[0].stopped.Load()
	})
	waitUntil(t, 2*time.Second, "activeRT cleared after terminal error", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.activeRT == nil
	})

	mu.Lock()
	fc, cc := failedCount, completedCount
	mu.Unlock()
	if fc != 1 || cc != 0 {
		t.Fatalf("expected 1 terminal failed and 0 completed, got failed=%d completed=%d (session=%s)", fc, cc, ref.SessionID)
	}
}

func TestD03SpeechServiceRealtimeUnexpectedDisconnectStopsCapture(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	sess := &d03RecordingSession{
		fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 16)},
	}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) {
		return &d03StaticClient{sess: sess}, nil
	}

	var mu sync.Mutex
	var failedCount, completedCount int
	svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			completedCount++
			mu.Unlock()
		}
	}, func(name string, ev TaskProgressEvent) {
		if name == EventTaskFailed && ev.Terminal {
			mu.Lock()
			failedCount++
			mu.Unlock()
		}
	})

	if _, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"}); err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	capProv.streams[0].emit(make([]byte, 640))

	// 无终态事件直接关闭 Events（断链）
	_ = sess.Close()

	waitUntil(t, 2*time.Second, "capture stream stopped on disconnect", func() bool {
		return capProv.streams[0].stopped.Load()
	})
	waitUntil(t, 2*time.Second, "activeRT cleared on disconnect", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.activeRT == nil
	})

	mu.Lock()
	fc, cc := failedCount, completedCount
	mu.Unlock()
	if fc != 1 || cc != 0 {
		t.Fatalf("expected 1 terminal failed and 0 completed, got failed=%d completed=%d", fc, cc)
	}
}

func TestD03SpeechServiceRealtimeFeedErrorStopsCapture(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	sess := &d03RecordingSession{
		fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 16)},
		feedErr:           speech.ErrAudioAdmissionUnknown,
	}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) {
		return &d03StaticClient{sess: sess}, nil
	}

	var mu sync.Mutex
	var failedCount, completedCount int
	svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			completedCount++
			mu.Unlock()
		}
	}, func(name string, ev TaskProgressEvent) {
		if name == EventTaskFailed && ev.Terminal {
			mu.Lock()
			failedCount++
			mu.Unlock()
		}
	})

	if _, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"}); err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	capProv.streams[0].emit(make([]byte, 640))

	waitUntil(t, 2*time.Second, "capture stream stopped on feed error", func() bool {
		return capProv.streams[0].stopped.Load()
	})
	waitUntil(t, 2*time.Second, "session closed on feed error", func() bool {
		return sess.closed.Load()
	})
	waitUntil(t, 2*time.Second, "activeRT cleared on feed error", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.activeRT == nil
	})

	mu.Lock()
	fc, cc := failedCount, completedCount
	mu.Unlock()
	if fc != 1 || cc != 0 {
		t.Fatalf("expected 1 terminal failed and 0 completed, got failed=%d completed=%d", fc, cc)
	}
}

func TestD03SpeechServiceRealtimeDeviceDisconnectStopsCapture(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	sess := &d03RecordingSession{
		fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 16)},
	}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) {
		return &d03StaticClient{sess: sess}, nil
	}

	var mu sync.Mutex
	var failedCount, completedCount int
	svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			completedCount++
			mu.Unlock()
		}
	}, func(name string, ev TaskProgressEvent) {
		if name == EventTaskFailed && ev.Terminal {
			mu.Lock()
			failedCount++
			mu.Unlock()
		}
	})

	if _, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"}); err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	// 触发设备断开回调
	capProv.streams[0].onStop()

	waitUntil(t, 2*time.Second, "session closed on device disconnect", func() bool {
		return sess.closed.Load()
	})
	waitUntil(t, 2*time.Second, "activeRT cleared on device disconnect", func() bool {
		svc.mu.Lock()
		defer svc.mu.Unlock()
		return svc.activeRT == nil
	})

	mu.Lock()
	fc, cc := failedCount, completedCount
	mu.Unlock()
	if fc != 1 || cc != 0 {
		t.Fatalf("expected 1 terminal failed and 0 completed, got failed=%d completed=%d", fc, cc)
	}
}

func TestD03SpeechServiceRealtimeOverflowBlocksStopAndCompleted(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	cli := &fakeSpeechClient{}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) { return cli, nil }

	var mu sync.Mutex
	var completedCount, failedCount int
	svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			completedCount++
			mu.Unlock()
		}
	}, func(name string, ev TaskProgressEvent) {
		if name == EventTaskFailed && ev.Terminal {
			mu.Lock()
			failedCount++
			mu.Unlock()
		}
	})

	ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	// 先 emit 10000 字节触发环形缓冲溢出（默认 8192 字节），再 emit 640 字节
	capProv.streams[0].emit(make([]byte, 10000))
	capProv.streams[0].emit(make([]byte, 640))

	if _, err := svc.StopRealtime(ref.SessionID); err == nil {
		t.Fatalf("expected StopRealtime to fail after buffer overflow, got nil")
	}
	if !capProv.streams[0].stopped.Load() {
		t.Fatalf("expected stream stopped")
	}

	mu.Lock()
	cc, fc := completedCount, failedCount
	mu.Unlock()
	if cc != 0 {
		t.Fatalf("expected 0 completed events after overflow, got %d", cc)
	}
	if fc != 1 {
		t.Fatalf("expected 1 failed event after overflow, got %d", fc)
	}
}

func TestD03SpeechServiceRealtimeStopErrorBlocksCompleted(t *testing.T) {
	baseProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	capProv := &d03StopErrProvider{
		fakeCaptureProvider: baseProv,
		stopErr:             errors.New("hardware stop failed"),
	}
	cli := &fakeSpeechClient{}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) { return cli, nil }

	var mu sync.Mutex
	var completedCount, failedCount int
	svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			completedCount++
			mu.Unlock()
		}
	}, func(name string, ev TaskProgressEvent) {
		if name == EventTaskFailed && ev.Terminal {
			mu.Lock()
			failedCount++
			mu.Unlock()
		}
	})

	ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	baseProv.streams[0].emit(make([]byte, 640))

	if _, err := svc.StopRealtime(ref.SessionID); err == nil {
		t.Fatalf("expected StopRealtime to fail when stream.Stop fails")
	}
	mu.Lock()
	cc, fc := completedCount, failedCount
	mu.Unlock()
	if cc != 0 || fc != 1 {
		t.Fatalf("expected 0 completed and 1 failed, got completed=%d failed=%d", cc, fc)
	}
}

func TestD03SpeechServiceRealtimeShortNonFullFramesOrdered(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	sess := &d03RecordingSession{
		fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 16)},
	}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) {
		return &d03StaticClient{sess: sess}, nil
	}

	ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}

	parts := [][]byte{
		{1, 2},
		{3, 4, 5, 6, 7, 8},
		make([]byte, 100),
		make([]byte, 320),
		{9, 10, 11, 12},
	}
	var expected []byte
	for i, p := range parts {
		for j := range p {
			if p[j] == 0 {
				p[j] = byte((i*17 + j + 1) & 0xff)
			}
		}
		expected = append(expected, p...)
		capProv.streams[0].emit(p)
	}

	if _, err := svc.StopRealtime(ref.SessionID); err != nil {
		t.Fatalf("StopRealtime failed: %v", err)
	}

	sess.mu.Lock()
	var got []byte
	for _, c := range sess.chunks {
		got = append(got, c...)
	}
	finished := sess.finishAfter
	sess.mu.Unlock()

	if !finished {
		t.Fatalf("expected Finish to be called")
	}
	if !bytes.Equal(got, expected) {
		t.Fatalf("drained bytes mismatch: got len=%d, want len=%d", len(got), len(expected))
	}
}

type d03StaticClient struct {
	sess speech.Session
}

func (c *d03StaticClient) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return c.sess, nil
}

func (c *d03StaticClient) Transcribe(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, nil
}

type d03UnexpectedCloseFinishSession struct {
	*fakeSpeechSession
	onFinish func()
}

func (s *d03UnexpectedCloseFinishSession) Finish(ctx context.Context) (speech.Transcript, error) {
	if s.onFinish != nil {
		s.onFinish()
	}
	// 模拟连接在 Finish 期间意外关闭（未发 EventSessionCompleted），却返回了残缺结果
	s.closeOnce.Do(func() { close(s.events) })
	return speech.Transcript{RawText: "partial", SelectedText: "partial"}, nil
}

func TestD03SpeechServiceRealtimeFeedCanceledUpstreamBlocksStop(t *testing.T) {
	for _, feedErr := range []error{context.Canceled, speech.ErrCanceled} {
		t.Run(feedErr.Error(), func(t *testing.T) {
			capProv := &fakeCaptureProvider{
				devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
				perm:    audio.PermissionStatus{Microphone: "granted"},
			}
			sess := &d03RecordingSession{
				fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 16)},
				feedErr:           feedErr,
			}
			svc := NewSpeechService(nil, NewAudioService(capProv))
			svc.clientFactory = func() (SpeechClient, error) {
				return &d03StaticClient{sess: sess}, nil
			}

			var mu sync.Mutex
			var failedCount, completedCount int
			svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
				if name == EventASRCompleted {
					mu.Lock()
					completedCount++
					mu.Unlock()
				}
			}, func(name string, ev TaskProgressEvent) {
				if name == EventTaskFailed && ev.Terminal {
					mu.Lock()
					failedCount++
					mu.Unlock()
				}
			})

			ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
			if err != nil {
				t.Fatalf("StartRealtime failed: %v", err)
			}
			capProv.streams[0].emit(make([]byte, 640))

			waitUntil(t, 2*time.Second, "capture stream stopped on upstream Feed cancel", func() bool {
				return capProv.streams[0].stopped.Load()
			})
			waitUntil(t, 2*time.Second, "activeRT cleared on upstream Feed cancel", func() bool {
				svc.mu.Lock()
				defer svc.mu.Unlock()
				return svc.activeRT == nil
			})

			if _, err := svc.StopRealtime(ref.SessionID); err == nil {
				t.Fatalf("expected StopRealtime to fail after upstream Feed cancel")
			}

			mu.Lock()
			fc, cc := failedCount, completedCount
			mu.Unlock()
			if fc != 1 || cc != 0 {
				t.Fatalf("expected 1 terminal failed and 0 completed, got failed=%d completed=%d", fc, cc)
			}
		})
	}
}

func TestD03SpeechServiceRealtimeUnexpectedCloseConcurrentWithStop(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	sess := &d03UnexpectedCloseFinishSession{
		fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 16)},
	}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) {
		return &d03StaticClient{sess: sess}, nil
	}

	var mu sync.Mutex
	var failedCount, completedCount int
	svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			completedCount++
			mu.Unlock()
		}
	}, func(name string, ev TaskProgressEvent) {
		if name == EventTaskFailed && ev.Terminal {
			mu.Lock()
			failedCount++
			mu.Unlock()
		}
	})

	ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	capProv.streams[0].emit(make([]byte, 640))

	if _, err := svc.StopRealtime(ref.SessionID); err == nil {
		t.Fatalf("expected StopRealtime to fail when Events closed without EventSessionCompleted")
	}

	mu.Lock()
	fc, cc := failedCount, completedCount
	mu.Unlock()
	if fc != 1 || cc != 0 {
		t.Fatalf("expected 1 terminal failed and 0 completed, got failed=%d completed=%d", fc, cc)
	}
}

func TestD03SpeechServiceRealtimeCaptionCloseEmitsSingleTaskFailed(t *testing.T) {
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	cli := &fakeSpeechClient{}
	svc := NewSpeechService(nil, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) { return cli, nil }

	var mu sync.Mutex
	var failedCount, completedCount int
	svc.SetCallbacks(nil, func(name string, _ ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			completedCount++
			mu.Unlock()
		}
	}, func(name string, ev TaskProgressEvent) {
		if name == EventTaskFailed && ev.Terminal {
			mu.Lock()
			failedCount++
			mu.Unlock()
		}
	})

	ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"})
	if err != nil {
		t.Fatalf("StartRealtime failed: %v", err)
	}
	capProv.streams[0].emit(make([]byte, 10000))
	capProv.streams[0].emit(make([]byte, 640))

	// 模拟字幕关闭回调触发 StopRealtime（溢出导致 StopRealtime 失败）
	svc.stopRealtimeFromCaption(ref.SessionID)

	mu.Lock()
	fc, cc := failedCount, completedCount
	mu.Unlock()
	if fc != 1 || cc != 0 {
		t.Fatalf("expected exactly 1 terminal failed and 0 completed, got failed=%d completed=%d", fc, cc)
	}
}
