package services

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/dictation"
)

const wakePollInterval = 250 * time.Millisecond

type wakeCaptureKey struct{}

// wakeCaptureSlot 保存单次唤醒命中绑定的采集流，仅随会话 context 透传给 BeginCaptureUntilRelease。
type wakeCaptureSlot struct {
	mu     sync.Mutex
	stream audio.CaptureStream
}

func newWakeCaptureSlot(stream audio.CaptureStream) *wakeCaptureSlot {
	return &wakeCaptureSlot{stream: stream}
}

func (w *wakeCaptureSlot) take() audio.CaptureStream {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	st := w.stream
	w.stream = nil
	w.mu.Unlock()
	return st
}

func takeWakeCaptureFromContext(ctx context.Context) audio.CaptureStream {
	if ctx == nil {
		return nil
	}
	slot, _ := ctx.Value(wakeCaptureKey{}).(*wakeCaptureSlot)
	return slot.take()
}

// The listener owns a single stream until an idle coordinator accepts it.
// No pre-wake PCM is replayed and a new detector is created after each hit.
func (s *DictationService) runWakeListener(ctx context.Context, factory wakeDetectorFactory, blocked func() string, report func(string, string)) {
	if s == nil || s.speech == nil || s.speech.audio == nil || s.coord == nil {
		report("error", "device")
		return
	}
	if factory == nil {
		report("error", "detector")
		return
	}
	lastPause := ""
	for ctx.Err() == nil {
		reason := s.wakePauseReason(blocked)
		if reason == "" {
			report("starting", "")
			failure := s.listenForWake(ctx, factory, blocked, report)
			if ctx.Err() != nil {
				return
			}
			if failure != "" {
				report("error", failure)
				return
			}
			reason = s.wakePauseReason(blocked)
			if reason == "" {
				reason = "busy"
			}
			lastPause = ""
		}
		if reason != lastPause {
			report("paused", reason)
			lastPause = reason
		}
		if !waitWakePoll(ctx, wakePollInterval) {
			return
		}
	}
}

// A single owner does all detector I/O and closes it. A guard can interrupt
// both a blocked device read and an unresponsive child process.
func (s *DictationService) listenForWake(parent context.Context, factory wakeDetectorFactory, blocked func() string, report func(string, string)) (failure string) {
	ctx, cancel := context.WithCancel(parent)
	audioSvc := s.speech.audio
	released := make(chan struct{})
	unregister := audioSvc.setWakePause(func() { cancel(); <-released })
	defer unregister()
	defer close(released)
	defer cancel()
	det, err := factory(ctx)
	if det != nil {
		defer func() {
			cancel()
			if closeErr := det.Close(); closeErr != nil && failure == "" {
				failure = "detector"
			}
		}()
	}
	if ctx.Err() != nil {
		return ""
	}
	if err != nil || det == nil {
		return "detector"
	}
	if s.wakePauseReason(blocked) != "" {
		return ""
	}
	device := audioSvc.GetSelectedInputDevice()
	var stream audio.CaptureStream
	if provider, ok := audioSvc.provider.(interface {
		OpenDictationCapture(string) (audio.CaptureStream, error)
	}); ok {
		stream, err = provider.OpenDictationCapture(device)
	} else {
		stream, err = audioSvc.provider.OpenCapture(device)
	}
	if err != nil || stream == nil {
		return "device"
	}
	transferred := false
	defer func() {
		if !transferred {
			if stopErr := stream.Stop(); stopErr != nil {
				failure = "device"
			}
		}
	}()
	if ctx.Err() != nil || s.wakePauseReason(blocked) != "" {
		return ""
	}
	guardDone := make(chan struct{})
	go func() {
		defer close(guardDone)
		ticker := time.NewTicker(wakePollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if s.wakePauseReason(blocked) != "" || audioSvc.GetSelectedInputDevice() != device {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-guardDone }()
	report("listening", "")
	// Read only the missing bytes. Any following samples stay in the same
	// capture ring, including the first syllable arriving with a wake frame.
	var frame [wakeFrameBytes]byte
	offset := 0
	for ctx.Err() == nil {
		n, readErr := stream.Read(ctx, frame[offset:])
		if ctx.Err() != nil {
			return ""
		}
		if readErr != nil || n <= 0 || stream.Stats().DroppedBytes != 0 {
			return "device"
		}
		offset += n
		if offset != len(frame) {
			continue
		}
		offset = 0
		hit, detectErr := det.Detect(frame[:])
		if ctx.Err() != nil {
			return ""
		}
		if detectErr != nil {
			return "detector"
		}
		if !hit {
			continue
		}
		if s.wakePauseReason(blocked) != "" || ctx.Err() != nil {
			return ""
		}
		handoff := context.WithValue(context.Background(), wakeCaptureKey{}, newWakeCaptureSlot(stream))
		transferred = s.coord.StartWake(handoff) == nil
		return ""
	}
	return ""
}

func (s *DictationService) wakePauseReason(blocked func() string) string {
	if blocked != nil {
		if reason := strings.TrimSpace(blocked()); reason != "" {
			return reason
		}
	}
	if s.coord != nil {
		if s.coord.ShortcutCapture() {
			return "busy"
		}
		snap := s.coord.StateSnapshot()
		if !isWakeIdleState(snap.State) {
			return "busy"
		}
	}
	if s.speech != nil && s.speech.audio != nil && s.speech.audio.IsMicTesting() {
		return "busy"
	}
	if s.speech != nil {
		s.speech.mu.Lock()
		busy := s.speech.early != nil || s.speech.activeRT != nil || len(s.speech.fileTasks) > 0
		s.speech.mu.Unlock()
		if busy {
			return "busy"
		}
	}
	return ""
}

func isWakeIdleState(st dictation.State) bool {
	return st == dictation.StateIdle ||
		st == dictation.StateCompleted ||
		st == dictation.StateFailed ||
		st == dictation.StateCancelled
}

func waitWakePoll(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
