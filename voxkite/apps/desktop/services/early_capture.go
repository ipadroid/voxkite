package services

import (
	"context"
	"sync"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
)

// One reservation per hotkey press. The device stops on key-up even if
// the recognizer is still opening. Stop leaves queued PCM readable until EOF.
type earlyInput struct {
	audio.CaptureStream
	owner *SpeechService
	once  sync.Once
	err   error
}
type captureKey struct{}

func (e *earlyInput) Stop() error {
	e.once.Do(func() { e.err = e.CaptureStream.Stop() })
	return e.err
}
func (e *earlyInput) abandon() {
	_ = e.Stop()
	e.owner.mu.Lock()
	if e.owner.early == e {
		e.owner.early = nil
	}
	e.owner.mu.Unlock()
}

func (a *speechServiceAdapter) BeginCapture(ctx context.Context, device string) (context.Context, func(), error) {
	if a.svc == nil || a.svc.speech == nil || a.svc.speech.audio == nil {
		return ctx, nil, &ServiceError{Code: "UNAVAILABLE", Message: "麦克风服务不可用"}
	}
	s := a.svc.speech
	e := &earlyInput{owner: s}
	s.mu.Lock()
	if s.early != nil || s.activeRT != nil || len(s.fileTasks) > 0 {
		s.mu.Unlock()
		return ctx, nil, &ServiceError{Code: "BUSY", Message: "已有识别任务正在运行"}
	}
	s.early = e
	s.mu.Unlock()
	if s.audio.IsMicTesting() {
		_ = s.audio.StopMicTest()
	}
	if device == "" {
		device = s.audio.GetSelectedInputDevice()
	}
	var err error
	if ctx.Err() != nil {
		err = ctx.Err()
	} else if p, ok := s.audio.provider.(interface {
		OpenDictationCapture(string) (audio.CaptureStream, error)
	}); ok {
		e.CaptureStream, err = p.OpenDictationCapture(device)
	} else {
		e.CaptureStream, err = s.audio.provider.OpenCapture(device)
	}
	if err != nil {
		s.mu.Lock()
		s.early = nil
		s.mu.Unlock()
		return ctx, nil, mapAudioError(err)
	}
	context.AfterFunc(ctx, e.abandon)
	return context.WithValue(ctx, captureKey{}, e), func() { _ = e.Stop() }, nil
}
