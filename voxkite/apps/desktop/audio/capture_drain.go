package audio

import (
	"sync"
	"sync/atomic"
)

const (
	// dictationRingCapacityFrames 为听写预采集保留 75 秒 @ 16kHz 的有界环形缓冲容量。
	dictationRingCapacityFrames = 75 * DefaultSampleRate

	gateClosedBit uint64 = 1 << 63
	gateCountMask uint64 = gateClosedBit - 1
)

func normalizeCaptureCapacityFrames(frames int) int {
	if frames <= 0 {
		return DefaultRingCapacityFrames
	}
	return frames
}

// callbackGate 为无锁、零分配的音频回调门控，确保停止时等待已进入回调的帧完成且拒绝停止后的新帧。
type callbackGate struct {
	state       atomic.Uint64
	drainedCh   chan struct{}
	drainedOnce sync.Once
}

func newCallbackGate() *callbackGate {
	return &callbackGate{
		drainedCh: make(chan struct{}),
	}
}

func (g *callbackGate) enter() bool {
	for {
		cur := g.state.Load()
		if cur&gateClosedBit != 0 {
			return false
		}
		if g.state.CompareAndSwap(cur, cur+1) {
			return true
		}
	}
}

func (g *callbackGate) leave() {
	next := g.state.Add(^uint64(0))
	if next&gateClosedBit != 0 && next&gateCountMask == 0 {
		g.markDrained()
	}
}

func (g *callbackGate) close() {
	for {
		cur := g.state.Load()
		if cur&gateClosedBit != 0 {
			if cur&gateCountMask == 0 {
				g.markDrained()
			}
			return
		}
		next := cur | gateClosedBit
		if g.state.CompareAndSwap(cur, next) {
			if next&gateCountMask == 0 {
				g.markDrained()
			}
			return
		}
	}
}

func (g *callbackGate) closeAndWait() {
	g.close()
	<-g.drainedCh
}

func (g *callbackGate) markDrained() {
	g.drainedOnce.Do(func() {
		close(g.drainedCh)
	})
}

type captureSink struct {
	onData   func([]byte)
	onStop   func()
	gate     *callbackGate
	stopOnce sync.Once
}

func newCaptureSink(onData func([]byte), onStop func()) *captureSink {
	return &captureSink{
		onData: onData,
		onStop: onStop,
		gate:   newCallbackGate(),
	}
}

func (s *captureSink) enter() bool {
	return s.gate.enter()
}

func (s *captureSink) leave() {
	s.gate.leave()
}

func (s *captureSink) closeAndWait() {
	s.gate.closeAndWait()
}

func (s *captureSink) fireStop() bool {
	if !s.enter() {
		return false
	}
	defer s.leave()
	fired := false
	s.stopOnce.Do(func() {
		fired = true
		if s.onStop != nil {
			s.onStop()
		}
		s.gate.close()
	})
	return fired
}
