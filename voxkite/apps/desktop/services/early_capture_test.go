package services

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestEarlyDictationCapture(t *testing.T) {
	cap := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	speech := NewSpeechService(nil, NewAudioService(cap))
	client := &fakeSpeechClient{}
	speech.clientFactory = func() (SpeechClient, error) { return client, nil }
	svc := NewDictationService(speech, nil, nil, platform.Adapter{})
	defer svc.Close()
	adapter := &speechServiceAdapter{svc: svc}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := time.Now()
	early, stop, err := adapter.BeginCapture(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fake input ready %v", time.Since(start))
	cap.streams[0].emit(make([]byte, 640))
	if _, err := speech.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8"}); err == nil {
		t.Fatal("accepted conflicting session")
	}
	stop()
	if !cap.streams[0].stopped.Load() {
		t.Fatal("microphone still active after release")
	}
	id, err := adapter.StartRealtime(early, "", "sensevoice-int8", "", "fast")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := speech.StopRealtime(id); err != nil {
		t.Fatal(err)
	}
	if len(cap.streams) != 1 || client.sessions[0].fedBytes != 640 {
		t.Fatal("initial audio lost or device reopened")
	}
	_, _, err = adapter.BeginCapture(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	for deadline := time.Now().Add(time.Second); !cap.streams[1].stopped.Load(); {
		if time.Now().After(deadline) {
			t.Fatal("canceled input still active")
		}
		time.Sleep(time.Millisecond)
	}
}

type burstSession struct {
	*fakeSpeechSession
	reject   error
	attempts int
}

func (s *burstSession) Feed(ctx context.Context, frame speech.AudioFrame) error {
	s.attempts++
	if s.attempts == 65 {
		return s.reject
	}
	return s.fakeSpeechSession.Feed(ctx, frame)
}

func TestBufferedSpeechAdmission(t *testing.T) {
	for _, rejection := range []error{speech.ErrBackpressure, speech.ErrAudioAdmissionUnknown} {
		session := &burstSession{fakeSpeechSession: &fakeSpeechSession{events: make(chan speech.Event, 4)}, reject: rejection}
		frame := speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 640)}
		for i := 0; i < 160; i++ {
			err := feedWithBackpressure(context.Background(), session, frame)
			if rejection == speech.ErrAudioAdmissionUnknown && i == 64 {
				if err != rejection || session.attempts != 65 || session.fedBytes != 64*640 {
					t.Fatal(err, session.attempts, session.fedBytes)
				}
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if rejection == speech.ErrBackpressure && (session.attempts != 161 || session.fedBytes != 160*640) {
			t.Fatal(session.attempts, session.fedBytes)
		}
	}
}

type hookedCaptureProvider struct {
	*fakeCaptureProvider
	onOpen func(st *fakeCaptureStream)
}

func (p *hookedCaptureProvider) OpenCapture(deviceID string) (audio.CaptureStream, error) {
	raw, err := p.fakeCaptureProvider.OpenCapture(deviceID)
	if err != nil {
		return nil, err
	}
	st := raw.(*fakeCaptureStream)
	if p.onOpen != nil {
		p.onOpen(st)
	}
	return st, nil
}

func TestEarlyDictationCapture_ReleaseDuringOpenCapturePreservesAudio(t *testing.T) {
	base := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	released := make(chan struct{})
	openUnblock := make(chan struct{})
	openReturned := make(chan struct{})

	cap := &hookedCaptureProvider{
		fakeCaptureProvider: base,
		onOpen: func(st *fakeCaptureStream) {
			// OpenCapture 返回前已收到 640+320 字节
			st.emit(make([]byte, 640))
			st.emit(make([]byte, 320))
			close(released)
			<-openUnblock
		},
	}

	speech := NewSpeechService(nil, NewAudioService(cap))
	client := &fakeSpeechClient{}
	speech.clientFactory = func() (SpeechClient, error) { return client, nil }
	svc := NewDictationService(speech, nil, nil, platform.Adapter{})
	defer svc.Close()
	adapter := &speechServiceAdapter{svc: svc}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var earlyCtx context.Context
	var stop func()
	var err error
	go func() {
		defer close(openReturned)
		earlyCtx, stop, err = adapter.BeginCaptureUntilRelease(ctx, "", released)
	}()

	select {
	case <-released:
	case <-time.After(time.Second):
		t.Fatal("OpenCapture did not reach release point")
	}
	close(openUnblock)

	select {
	case <-openReturned:
	case <-time.After(time.Second):
		t.Fatal("BeginCaptureUntilRelease did not return")
	}
	if err != nil || stop == nil {
		t.Fatalf("unexpected BeginCaptureUntilRelease result: stopNil=%t err=%v", stop == nil, err)
	}
	if !base.streams[0].stopped.Load() {
		t.Fatal("stream must be stopped immediately when released during OpenCapture")
	}

	id, err := adapter.StartRealtime(earlyCtx, "", "sensevoice-int8", "", "fast")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := adapter.StopRealtimeDetailed(id); err != nil {
		t.Fatal(err)
	}
	if len(client.sessions) != 1 {
		t.Fatalf("expected 1 speech session, got %d", len(client.sessions))
	}
	sess := client.sessions[0]
	sess.mu.Lock()
	fed := sess.fedBytes
	finished := sess.finished
	sess.mu.Unlock()
	if fed != 640+320 {
		t.Fatalf("expected 960 bytes fed (640+320), got %d", fed)
	}
	if !finished {
		t.Fatal("expected unique Finish on fakeSpeechSession")
	}
}

func TestEarlyDictationCapture_ReleaseWithNoAudioDoesNotDeliver(t *testing.T) {
	base := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	released := make(chan struct{})
	cap := &hookedCaptureProvider{
		fakeCaptureProvider: base,
		onOpen: func(st *fakeCaptureStream) {
			close(released)
		},
	}
	speech := NewSpeechService(nil, NewAudioService(cap))
	client := &fakeSpeechClient{}
	speech.clientFactory = func() (SpeechClient, error) { return client, nil }
	svc := NewDictationService(speech, nil, nil, platform.Adapter{})
	defer svc.Close()
	adapter := &speechServiceAdapter{svc: svc}

	earlyCtx, stop, err := adapter.BeginCaptureUntilRelease(context.Background(), "", released)
	if err != nil || stop == nil {
		t.Fatalf("unexpected BeginCaptureUntilRelease: stopNil=%t err=%v", stop == nil, err)
	}
	id, err := adapter.StartRealtime(earlyCtx, "", "sensevoice-int8", "", "fast")
	if err != nil {
		t.Fatal(err)
	}
	if id != "" {
		t.Fatalf("expected empty backend session id when released with 0 audio, got %q", id)
	}
	if len(client.sessions) != 0 {
		t.Fatalf("expected 0 speech sessions when no audio captured, got %d", len(client.sessions))
	}
}

func TestEarlyDictationCapture_ReleaseBeforeOpenCaptureNeverOpens(t *testing.T) {
	cap := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	speech := NewSpeechService(nil, NewAudioService(cap))
	svc := NewDictationService(speech, nil, nil, platform.Adapter{})
	defer svc.Close()
	adapter := &speechServiceAdapter{svc: svc}

	released := make(chan struct{})
	close(released)
	_, stop, err := adapter.BeginCaptureUntilRelease(context.Background(), "", released)
	if err != nil || stop != nil {
		t.Fatalf("expected (nil, nil) when released before OpenCapture, got stopNil=%t err=%v", stop == nil, err)
	}
	if len(cap.streams) != 0 {
		t.Fatalf("OpenCapture must not be called after release, got %d streams", len(cap.streams))
	}
}

type blockingStopStream struct {
	*fakeCaptureStream
	stopEntered chan struct{}
	stopRelease chan struct{}
	stopOnce    sync.Once
	stopErr     error
	statsHook   func(audio.CaptureStats) audio.CaptureStats
}

func (b *blockingStopStream) Stop() error {
	b.stopOnce.Do(func() {
		if b.stopEntered != nil {
			close(b.stopEntered)
		}
	})
	if b.stopRelease != nil {
		<-b.stopRelease
	}
	if b.stopErr != nil {
		return b.stopErr
	}
	return b.fakeCaptureStream.Stop()
}

func (b *blockingStopStream) Stats() audio.CaptureStats {
	st := b.fakeCaptureStream.Stats()
	if b.statsHook != nil {
		return b.statsHook(st)
	}
	return st
}

type blockingStopProvider struct {
	*fakeCaptureProvider
	wrap func(*fakeCaptureStream) audio.CaptureStream
}

func (p *blockingStopProvider) OpenCapture(deviceID string) (audio.CaptureStream, error) {
	raw, err := p.fakeCaptureProvider.OpenCapture(deviceID)
	if err != nil {
		return nil, err
	}
	return p.wrap(raw.(*fakeCaptureStream)), nil
}

func TestEarlyDictationCapture_StopInProgressDoesNotDropTailFrame(t *testing.T) {
	base := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	stopEntered := make(chan struct{})
	stopRelease := make(chan struct{})

	cap := &blockingStopProvider{
		fakeCaptureProvider: base,
		wrap: func(st *fakeCaptureStream) audio.CaptureStream {
			return &blockingStopStream{
				fakeCaptureStream: st,
				stopEntered:       stopEntered,
				stopRelease:       stopRelease,
			}
		},
	}

	speech := NewSpeechService(nil, NewAudioService(cap))
	client := &fakeSpeechClient{}
	speech.clientFactory = func() (SpeechClient, error) { return client, nil }
	svc := NewDictationService(speech, nil, nil, platform.Adapter{})
	defer svc.Close()
	adapter := &speechServiceAdapter{svc: svc}

	earlyCtx, stop, err := adapter.BeginCaptureUntilRelease(context.Background(), "", nil)
	if err != nil || stop == nil {
		t.Fatalf("unexpected BeginCaptureUntilRelease: stopNil=%t err=%v", stop == nil, err)
	}

	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		stop()
	}()
	<-stopEntered

	// Stop 尚未完成时，StartRealtime 绝不能误判为空音频而跳过建会
	id, err := adapter.StartRealtime(earlyCtx, "", "sensevoice-int8", "", "fast")
	if err != nil {
		t.Fatal(err)
	}

	// 尾帧在底层 Stop 返回前进入
	base.streams[0].emit(make([]byte, 640))
	close(stopRelease)
	<-stopDone

	if _, _, err := adapter.StopRealtimeDetailed(id); err != nil {
		t.Fatal(err)
	}
	if len(client.sessions) != 1 {
		t.Fatalf("expected 1 speech session while Stop in progress, got %d", len(client.sessions))
	}
	sess := client.sessions[0]
	sess.mu.Lock()
	fed := sess.fedBytes
	finished := sess.finished
	sess.mu.Unlock()
	if fed != 640 || !finished {
		t.Fatalf("expected tail frame 640 bytes and finished=true, got fed=%d finished=%v", fed, finished)
	}
}

func TestEarlyDictationCapture_StopErrorOrOverflowNotTreatedAsEmpty(t *testing.T) {
	base := &fakeCaptureProvider{devices: []audio.Device{{ID: "default", IsDefault: true}}}
	stErr, err := base.OpenCapture("")
	if err != nil {
		t.Fatal(err)
	}
	eErr := &earlyInput{
		CaptureStream: &blockingStopStream{
			fakeCaptureStream: stErr.(*fakeCaptureStream),
			stopErr:           errors.New("stop failed"),
		},
	}
	_ = eErr.Stop()
	if eErr.isStoppedEmpty() {
		t.Fatal("stop error must not be treated as empty capture")
	}

	stOv, err := base.OpenCapture("")
	if err != nil {
		t.Fatal(err)
	}
	eOv := &earlyInput{
		CaptureStream: &blockingStopStream{
			fakeCaptureStream: stOv.(*fakeCaptureStream),
			statsHook: func(s audio.CaptureStats) audio.CaptureStats {
				s.OverflowCount = 1
				s.DroppedBytes = 640
				return s
			},
		},
	}
	_ = eOv.Stop()
	if eOv.isStoppedEmpty() {
		t.Fatal("overflow/dropped frames must not be treated as empty capture")
	}
}
