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
	"github.com/ipadroid/voxkite/apps/desktop/dictation"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type wakePhaseEvent struct {
	phase  string
	reason string
}

type wakeRecorder struct {
	mu     sync.Mutex
	events []wakePhaseEvent
	ch     chan wakePhaseEvent
}

func newWakeRecorder() *wakeRecorder {
	return &wakeRecorder{ch: make(chan wakePhaseEvent, 64)}
}

func (r *wakeRecorder) report(phase, reason string) {
	ev := wakePhaseEvent{phase: phase, reason: reason}
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()
	select {
	case r.ch <- ev:
	default:
	}
}

func (r *wakeRecorder) waitFor(t *testing.T, phase, reason string, timeout time.Duration) {
	t.Helper()
	deadline := time.After(timeout)
	for {
		select {
		case ev := <-r.ch:
			if ev.phase == phase && ev.reason == reason {
				return
			}
		case <-deadline:
			r.mu.Lock()
			got := append([]wakePhaseEvent(nil), r.events...)
			r.mu.Unlock()
			t.Fatalf("timeout waiting for (%q, %q); got events=%+v", phase, reason, got)
		}
	}
}

func (r *wakeRecorder) hasPhase(phase string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, ev := range r.events {
		if ev.phase == phase {
			return true
		}
	}
	return false
}

type fakeWakeDetector struct {
	detectFn func([]byte) (bool, error)
	closeFn  func() error

	mu            sync.Mutex
	frames        [][]byte
	inDetect      atomic.Bool
	closed        atomic.Bool
	closeWhileRun atomic.Bool
	ctxCanceled   atomic.Bool
}

func (d *fakeWakeDetector) Detect(frame []byte) (bool, error) {
	d.inDetect.Store(true)
	defer d.inDetect.Store(false)
	cp := append([]byte(nil), frame...)
	d.mu.Lock()
	d.frames = append(d.frames, cp)
	d.mu.Unlock()
	if d.detectFn != nil {
		return d.detectFn(cp)
	}
	return false, nil
}

func (d *fakeWakeDetector) Close() error {
	if d.inDetect.Load() {
		d.closeWhileRun.Store(true)
	}
	d.closed.Store(true)
	if d.closeFn != nil {
		return d.closeFn()
	}
	return nil
}

func (d *fakeWakeDetector) frameCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.frames)
}

type recordingSpeechSession struct {
	*fakeSpeechSession
	mu       sync.Mutex
	received []byte
}

func (s *recordingSpeechSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	s.mu.Lock()
	s.received = append(s.received, frame.Data...)
	s.mu.Unlock()
	return s.fakeSpeechSession.Feed(ctx, frame)
}

func (s *recordingSpeechSession) bytes() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.received...)
}

type recordingSpeechClient struct {
	mu       sync.Mutex
	sessions []*recordingSpeechSession
}

func (c *recordingSpeechClient) NewSession(ctx context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	s := &recordingSpeechSession{
		fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 8)},
	}
	c.mu.Lock()
	c.sessions = append(c.sessions, s)
	c.mu.Unlock()
	return s, nil
}

func (c *recordingSpeechClient) Transcribe(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, nil
}

func newWakeTestService(capProvider audio.CaptureProvider, speechCli SpeechClient) (*DictationService, *SpeechService, *AudioService) {
	audioSvc := NewAudioService(capProvider)
	speechSvc := NewSpeechService(nil, audioSvc)
	if speechCli != nil {
		speechSvc.clientFactory = func() (SpeechClient, error) { return speechCli, nil }
	}
	dictSvc := NewDictationService(speechSvc, nil, nil, platform.Adapter{})
	cfg := dictation.DefaultConfig()
	cfg.Model = "sensevoice-int8"
	_ = dictSvc.coord.UpdateConfig(cfg)
	return dictSvc, speechSvc, audioSvc
}

func makePatternFrame(size int, val byte) []byte {
	buf := make([]byte, size)
	for i := range buf {
		buf[i] = val
	}
	return buf
}

func TestWakeListener_FrameChunkingAndHandoffToEarlyCapture(t *testing.T) {
	capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	cli := &recordingSpeechClient{}
	svc, _, _ := newWakeTestService(capProvider, cli)
	defer svc.Close()

	preWake := makePatternFrame(wakeFrameBytes, 0x11)
	wakeFrame := makePatternFrame(wakeFrameBytes, 0x22)
	trailingInSameRead := makePatternFrame(640, 0x33)
	postWake := makePatternFrame(320, 0x44)

	var det *fakeWakeDetector
	detFactory := func(ctx context.Context) (wakeDetector, error) {
		det = &fakeWakeDetector{
			detectFn: func(frame []byte) (bool, error) {
				if len(frame) != wakeFrameBytes {
					t.Errorf("expected frame size %d, got %d", wakeFrameBytes, len(frame))
				}
				return bytes.Equal(frame, wakeFrame), nil
			},
		}
		return det, nil
	}

	rec := newWakeRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.runWakeListener(ctx, detFactory, func() string { return "" }, rec.report)
	}()

	rec.waitFor(t, "starting", "", time.Second)
	rec.waitFor(t, "listening", "", time.Second)

	// 先分片发送唤醒前帧（600 + 680 = 1280），确认按 1280 字节拼帧
	capProvider.mu.Lock()
	st := capProvider.streams[0]
	capProvider.mu.Unlock()
	st.emit(preWake[:600])
	st.emit(preWake[600:])

	deadline := time.Now().Add(time.Second)
	for det.frameCount() < 1 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if det.frameCount() != 1 {
		t.Fatalf("expected 1 frame detected, got %d", det.frameCount())
	}

	// 发送唤醒帧 + 同一 Read 中的剩余 640 字节尾帧
	combined := append(append([]byte(nil), wakeFrame...), trailingInSameRead...)
	st.emit(combined)

	// 等待协调器进入 Recording
	deadline = time.Now().Add(2 * time.Second)
	for svc.coord.StateSnapshot().State != dictation.StateRecording && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if snap := svc.coord.StateSnapshot(); snap.State != dictation.StateRecording || snap.TriggerMode != dictation.TriggerToggle {
		t.Fatalf("expected Recording TriggerToggle after wake, got %+v err=%+v", snap, snap.Error)
	}

	// 必须复用同一个已打开的 CaptureStream（不重开设备）
	capProvider.mu.Lock()
	streamCount := len(capProvider.streams)
	capProvider.mu.Unlock()
	if streamCount != 1 {
		t.Fatalf("expected single reused capture stream, got %d", streamCount)
	}

	// 再发射唤醒后的音频
	st.emit(postWake)

	// 等待后台 ASR 会话收到数据
	want := append(append([]byte(nil), trailingInSameRead...), postWake...)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cli.mu.Lock()
		n := len(cli.sessions)
		var got []byte
		if n > 0 {
			got = cli.sessions[0].bytes()
		}
		cli.mu.Unlock()
		if len(got) >= len(want) {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}

	// 关闭待机监听不应清除正在进行的听写会话
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake listener did not exit after cancel")
	}
	if svc.coord.StateSnapshot().State != dictation.StateRecording {
		t.Fatalf("canceling wake listener must not abort active dictation, got %s", svc.coord.StateSnapshot().State)
	}
	if !det.closed.Load() {
		t.Fatal("detector must be closed on exit")
	}
	if det.closeWhileRun.Load() {
		t.Fatal("detector Close called while Detect was still running")
	}

	// 结束听写，核对送入 ASR 的字节：绝不包含 preWake / wakeFrame，且完整包含 trailingInSameRead + postWake
	if err := svc.coord.Cancel(); err != nil {
		t.Fatalf("cancel dictation failed: %v", err)
	}
	cli.mu.Lock()
	got := cli.sessions[0].bytes()
	cli.mu.Unlock()
	if !bytes.Equal(got, want) {
		t.Fatalf("ASR bytes mismatch: got len=%d first=%v, want len=%d first=%v",
			len(got), firstByte(got), len(want), firstByte(want))
	}
	if rec.hasPhase("error") {
		t.Fatalf("unexpected error event: %+v", rec.events)
	}
}

func firstByte(b []byte) any {
	if len(b) == 0 {
		return nil
	}
	return b[0]
}

func TestWakeListener_PauseOnBlockedAndResume(t *testing.T) {
	capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	svc, _, _ := newWakeTestService(capProvider, &recordingSpeechClient{})
	defer svc.Close()

	var blockReason atomic.Value
	blockReason.Store("")

	var det *fakeWakeDetector
	detFactory := func(ctx context.Context) (wakeDetector, error) {
		det = &fakeWakeDetector{}
		return det, nil
	}

	rec := newWakeRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.runWakeListener(ctx, detFactory, func() string {
			return blockReason.Load().(string)
		}, rec.report)
	}()

	rec.waitFor(t, "listening", "", time.Second)
	capProvider.mu.Lock()
	first := capProvider.streams[0]
	capProvider.mu.Unlock()

	// 外部阻塞：释放麦克风并上报 paused + reason
	blockReason.Store("screen_locked")
	rec.waitFor(t, "paused", "screen_locked", time.Second)
	if !first.stopped.Load() {
		t.Fatal("capture stream must be stopped when blocked")
	}

	// 恢复后重新开流并回到 listening
	blockReason.Store("")
	rec.waitFor(t, "listening", "", time.Second)
	capProvider.mu.Lock()
	streamCount := len(capProvider.streams)
	second := capProvider.streams[streamCount-1]
	capProvider.mu.Unlock()
	if streamCount < 2 {
		t.Fatalf("expected new capture stream on resume, got %d", streamCount)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake listener did not exit after cancel")
	}
	if !second.stopped.Load() {
		t.Fatal("active capture stream must be stopped on exit")
	}
	if !det.closed.Load() {
		t.Fatal("detector must be closed on exit")
	}
}

func TestWakeListener_YieldsToMicTestAndNoDeadlock(t *testing.T) {
	capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	svc, _, audioSvc := newWakeTestService(capProvider, &recordingSpeechClient{})
	defer svc.Close()

	rec := newWakeRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.runWakeListener(ctx, func(ctx context.Context) (wakeDetector, error) {
			return &fakeWakeDetector{}, nil
		}, func() string { return "" }, rec.report)
	}()

	rec.waitFor(t, "listening", "", time.Second)
	capProvider.mu.Lock()
	wakeStream := capProvider.streams[0]
	capProvider.mu.Unlock()

	// StartMicTest 必须让阻塞在 Read 上的待机流及时让出并释放设备，且不死锁
	if _, err := audioSvc.StartMicTest(); err != nil {
		t.Fatalf("StartMicTest failed: %v", err)
	}
	if !wakeStream.stopped.Load() {
		t.Fatal("wake stream must yield and stop before mic test opens device")
	}
	rec.waitFor(t, "paused", "busy", time.Second)

	if err := audioSvc.StopMicTest(); err != nil {
		t.Fatalf("StopMicTest failed: %v", err)
	}
	rec.waitFor(t, "listening", "", time.Second)

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake listener did not exit after cancel")
	}
}

func TestWakeListener_YieldsToEarlyCaptureHotkey(t *testing.T) {
	capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	svc, _, _ := newWakeTestService(capProvider, &recordingSpeechClient{})
	defer svc.Close()

	rec := newWakeRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.runWakeListener(ctx, func(ctx context.Context) (wakeDetector, error) {
			return &fakeWakeDetector{}, nil
		}, func() string { return "" }, rec.report)
	}()

	rec.waitFor(t, "listening", "", time.Second)
	capProvider.mu.Lock()
	wakeStream := capProvider.streams[0]
	capProvider.mu.Unlock()

	// 热键抢占：BeginCaptureUntilRelease 必须先让待机释放麦克风
	adapter := &speechServiceAdapter{svc: svc}
	_, stop, err := adapter.BeginCaptureUntilRelease(context.Background(), "", nil)
	if err != nil {
		t.Fatalf("BeginCaptureUntilRelease failed: %v", err)
	}
	if !wakeStream.stopped.Load() {
		t.Fatal("wake stream must yield to hotkey early capture")
	}
	stop()

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake listener did not exit after cancel")
	}
}

func TestWakeListener_TerminalErrors(t *testing.T) {
	t.Run("detector factory error", func(t *testing.T) {
		capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
		svc, _, _ := newWakeTestService(capProvider, &recordingSpeechClient{})
		defer svc.Close()

		rec := newWakeRecorder()
		svc.runWakeListener(context.Background(), func(ctx context.Context) (wakeDetector, error) {
			return nil, errors.New("load failed")
		}, func() string { return "" }, rec.report)

		rec.waitFor(t, "error", "detector", time.Second)
	})

	t.Run("detector runtime error", func(t *testing.T) {
		capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
		svc, _, _ := newWakeTestService(capProvider, &recordingSpeechClient{})
		defer svc.Close()

		var det *fakeWakeDetector
		rec := newWakeRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			svc.runWakeListener(context.Background(), func(ctx context.Context) (wakeDetector, error) {
				det = &fakeWakeDetector{
					detectFn: func([]byte) (bool, error) {
						return false, errors.New("boom")
					},
				}
				return det, nil
			}, func() string { return "" }, rec.report)
		}()

		rec.waitFor(t, "listening", "", time.Second)
		capProvider.mu.Lock()
		st := capProvider.streams[0]
		capProvider.mu.Unlock()
		st.emit(make([]byte, wakeFrameBytes))

		rec.waitFor(t, "error", "detector", time.Second)
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("listener did not exit on detector error")
		}
		if !st.stopped.Load() {
			t.Fatal("stream must be stopped on detector error")
		}
		if !det.closed.Load() {
			t.Fatal("detector must be closed on detector error")
		}
	})

	t.Run("device open error", func(t *testing.T) {
		capProvider := &fakeCaptureProvider{openErr: errors.New("mic unavailable")}
		svc, _, _ := newWakeTestService(capProvider, &recordingSpeechClient{})
		defer svc.Close()

		var det *fakeWakeDetector
		rec := newWakeRecorder()
		svc.runWakeListener(context.Background(), func(ctx context.Context) (wakeDetector, error) {
			det = &fakeWakeDetector{}
			return det, nil
		}, func() string { return "" }, rec.report)

		rec.waitFor(t, "error", "device", time.Second)
		if det == nil || !det.closed.Load() {
			t.Fatal("detector must be closed on device error")
		}
	})
}

func TestWakeListener_CancelInterruptsDetectorStart(t *testing.T) {
	capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	svc, _, _ := newWakeTestService(capProvider, &recordingSpeechClient{})
	defer svc.Close()

	started := make(chan struct{})
	det := &fakeWakeDetector{}
	rec := newWakeRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.runWakeListener(ctx, func(detCtx context.Context) (wakeDetector, error) {
			close(started)
			<-detCtx.Done()
			det.ctxCanceled.Store(true)
			return det, detCtx.Err()
		}, func() string { return "" }, rec.report)
	}()

	<-started
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake listener did not exit when canceled during detector start")
	}
	if !det.ctxCanceled.Load() {
		t.Fatal("detector factory context must be canceled")
	}
	if !det.closed.Load() {
		t.Fatal("returned detector must still be closed on cancel")
	}
	if rec.hasPhase("error") {
		t.Fatalf("cancel must not report error: %+v", rec.events)
	}
}

func TestWakeListener_CycleContextAliveWhileListeningAndRebuiltAfterHit(t *testing.T) {
	capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	cli := &recordingSpeechClient{}
	svc, _, _ := newWakeTestService(capProvider, cli)
	defer svc.Close()

	var mu sync.Mutex
	var detCtxs []context.Context
	var dets []*fakeWakeDetector
	hitFrame := makePatternFrame(wakeFrameBytes, 0x55)

	detFactory := func(detCtx context.Context) (wakeDetector, error) {
		det := &fakeWakeDetector{
			detectFn: func(frame []byte) (bool, error) {
				return bytes.Equal(frame, hitFrame), nil
			},
		}
		mu.Lock()
		detCtxs = append(detCtxs, detCtx)
		dets = append(dets, det)
		mu.Unlock()
		return det, nil
	}

	rec := newWakeRecorder()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.runWakeListener(ctx, detFactory, func() string { return "" }, rec.report)
	}()

	// 第一轮 listening 时 detector 的 cycleCtx 必须仍然存活，不得在 factory 返回后被 cancel
	rec.waitFor(t, "listening", "", time.Second)
	mu.Lock()
	firstCtx, firstDet := detCtxs[0], dets[0]
	mu.Unlock()
	if firstCtx.Err() != nil {
		t.Fatalf("detector cycle context must remain alive while listening, got %v", firstCtx.Err())
	}
	if firstDet.closed.Load() {
		t.Fatal("detector must remain open while listening")
	}

	// 触发命中
	capProvider.mu.Lock()
	capProvider.streams[0].emit(hitFrame)
	capProvider.mu.Unlock()

	rec.waitFor(t, "paused", "busy", time.Second)
	if firstCtx.Err() == nil {
		t.Fatal("first cycle context must be canceled after wake hit")
	}
	if !firstDet.closed.Load() {
		t.Fatal("first detector must be closed after wake hit")
	}

	// 取消听写回到空闲后，必须重新调用 newDetector 重建第二轮 detector
	if err := svc.coord.Cancel(); err != nil {
		t.Fatalf("cancel dictation failed: %v", err)
	}
	rec.waitFor(t, "listening", "", 2*time.Second)

	mu.Lock()
	count := len(dets)
	secondCtx, secondDet := detCtxs[count-1], dets[count-1]
	mu.Unlock()
	if count < 2 || secondDet == firstDet {
		t.Fatalf("expected new detector rebuilt after wake hit, count=%d", count)
	}
	if secondCtx.Err() != nil {
		t.Fatalf("second cycle context must remain alive while listening, got %v", secondCtx.Err())
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("wake listener did not exit on cancel")
	}
	if secondCtx.Err() == nil || !secondDet.closed.Load() {
		t.Fatal("second detector context/close not finalized on exit")
	}
}

func TestWakeListener_SessionBoundHandoffCanceledEarlyStopsStream(t *testing.T) {
	capProvider := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	svc, _, _ := newWakeTestService(capProvider, &recordingSpeechClient{})
	defer svc.Close()

	raw, err := capProvider.OpenCapture("default")
	if err != nil {
		t.Fatal(err)
	}
	st := raw.(*fakeCaptureStream)
	slot := newWakeCaptureSlot(st)
	handoffCtx, cancelHandoff := context.WithCancel(context.WithValue(context.Background(), wakeCaptureKey{}, slot))
	cancelHandoff()

	adapter := &speechServiceAdapter{svc: svc}
	// 无关的 BeginCapture（不带 handoffCtx）绝不能抢走该会话流
	_, stopOther, err := adapter.BeginCaptureUntilRelease(context.Background(), "", nil)
	if err != nil {
		t.Fatalf("unrelated BeginCaptureUntilRelease failed: %v", err)
	}
	if st.stopped.Load() {
		t.Fatal("unrelated BeginCapture must not steal or stop session-bound wake stream")
	}
	stopOther()

	// 携带已取消 handoffCtx 的 BeginCaptureUntilRelease 必须安全提取并 Stop 绑定流
	if _, _, err := adapter.BeginCaptureUntilRelease(handoffCtx, "", nil); err == nil {
		t.Fatal("expected canceled error")
	}
	if !st.stopped.Load() {
		t.Fatal("session-bound wake stream must be stopped on early canceled return")
	}
}
