package services

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
)

// One reservation per hotkey press. The device stops on key-up even if
// the recognizer is still opening. Stop leaves queued PCM readable until EOF.
type earlyInput struct {
	audio.CaptureStream
	owner   *SpeechService
	once    sync.Once
	stopped atomic.Bool
	err     error
}
type captureKey struct{}

func (e *earlyInput) Stop() error {
	e.once.Do(func() {
		if e.CaptureStream != nil {
			e.err = e.CaptureStream.Stop()
		}
		// 仅在底层 Stop 完成（等待回调结束）后标记 stopped，避免在途尾帧被误判为空。
		e.stopped.Store(true)
	})
	return e.err
}

func (e *earlyInput) isStoppedEmpty() bool {
	if e == nil || !e.stopped.Load() || e.err != nil {
		return false
	}
	if e.CaptureStream == nil {
		return true
	}
	stats := e.CaptureStream.Stats()
	return stats.TotalFrames == 0 && stats.OverflowCount == 0 && stats.DroppedBytes == 0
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
	return a.BeginCaptureUntilRelease(ctx, device, nil)
}

func (a *speechServiceAdapter) BeginCaptureUntilRelease(ctx context.Context, device string, released <-chan struct{}) (context.Context, func(), error) {
	// 会话绑定的唤醒采集流仅从 ctx 中提取，绝不会经全局状态被其他录音抢走。
	handoff := takeWakeCaptureFromContext(ctx)
	if a.svc == nil || a.svc.speech == nil || a.svc.speech.audio == nil {
		if handoff != nil {
			_ = handoff.Stop()
		}
		return ctx, nil, &ServiceError{Code: "UNAVAILABLE", Message: "麦克风服务不可用"}
	}
	s := a.svc.speech
	e := &earlyInput{owner: s}
	s.mu.Lock()
	if s.early != nil || s.activeRT != nil || len(s.fileTasks) > 0 {
		s.mu.Unlock()
		if handoff != nil {
			_ = handoff.Stop()
		}
		return ctx, nil, &ServiceError{Code: "BUSY", Message: "已有识别任务正在运行"}
	}
	s.early = e
	s.mu.Unlock()
	if s.audio.IsMicTesting() {
		_ = s.audio.StopMicTest()
	}
	clearEarly := func() {
		s.mu.Lock()
		if s.early == e {
			s.early = nil
		}
		s.mu.Unlock()
	}
	if handoff != nil {
		e.CaptureStream = handoff
		if err := ctx.Err(); err != nil {
			_ = e.Stop()
			clearEarly()
			return ctx, nil, err
		}
		if released != nil {
			select {
			case <-released:
				_ = e.Stop()
			default:
			}
		}
		context.AfterFunc(ctx, e.abandon)
		return context.WithValue(ctx, captureKey{}, e), func() { _ = e.Stop() }, nil
	}
	if device == "" {
		device = s.audio.GetSelectedInputDevice()
	}
	if err := ctx.Err(); err != nil {
		clearEarly()
		return ctx, nil, err
	}
	if released != nil {
		select {
		case <-released:
			// 松开时还未开始打开采集设备：绝不在松开后才开始采集新内容。
			clearEarly()
			return ctx, nil, nil
		default:
		}
	}
	// 非唤醒交接路径（如热键抢占）：先让待机唤醒监听让出并释放麦克风。
	s.audio.pauseWake()
	var err error
	if p, ok := s.audio.provider.(interface {
		OpenDictationCapture(string) (audio.CaptureStream, error)
	}); ok {
		e.CaptureStream, err = p.OpenDictationCapture(device)
	} else {
		e.CaptureStream, err = s.audio.provider.OpenCapture(device)
	}
	if err != nil {
		clearEarly()
		return ctx, nil, mapAudioError(err)
	}
	if err := ctx.Err(); err != nil {
		_ = e.Stop()
		clearEarly()
		return ctx, nil, err
	}
	if released != nil {
		select {
		case <-released:
			// OpenCapture 返回前已松开：立即停麦并保留已进入缓冲区的 PCM 帧。
			_ = e.Stop()
		default:
		}
	}
	context.AfterFunc(ctx, e.abandon)
	return context.WithValue(ctx, captureKey{}, e), func() { _ = e.Stop() }, nil
}
