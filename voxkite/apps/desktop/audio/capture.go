package audio

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
)

const (
	// DefaultSampleRate 为 Voxkite ASR 标准采样率（16kHz）。
	DefaultSampleRate = 16000
	// DefaultChannels 为单声道。
	DefaultChannels = 1
	// DefaultRingCapacityFrames 默认环形缓冲容量：32000 帧 = 2 秒 @ 16kHz（64KB）。
	DefaultRingCapacityFrames = 32000
)

// RingBuffer 是面向单生产者（音频回调）与单消费者（读取协程）的有界无阻塞 PCM16 环形缓冲区。
// 生产者写入绝不阻塞；若剩余空间不足，显式累加 OverflowCount 与 DroppedBytes 并通知消费者，绝不静默丢帧。
type RingBuffer struct {
	data          []byte
	read          atomic.Uint64
	write         atomic.Uint64
	overflowCount atomic.Uint64
	droppedBytes  atomic.Uint64
	totalFrames   atomic.Uint64
	notify        chan struct{}
}

// NewRingBuffer 创建一个指定帧容量（每帧 2 字节 PCM16）的有界环形缓冲区。
func NewRingBuffer(capacityFrames int) (*RingBuffer, error) {
	if capacityFrames <= 0 || capacityFrames > int(^uint(0)>>1)/4 {
		return nil, errors.New("audio: invalid ring buffer capacity")
	}
	return &RingBuffer{
		data:   make([]byte, capacityFrames*2),
		notify: make(chan struct{}, 1),
	}, nil
}

func (b *RingBuffer) signal() {
	select {
	case b.notify <- struct{}{}:
	default:
	}
}

// Push 无阻塞写入 PCM16 字节切片。若字节数为奇数或空间不足，返回 false 并显式计入溢出统计。
func (b *RingBuffer) Push(src []byte) bool {
	if len(src) == 0 {
		return true
	}
	if len(src)%2 != 0 {
		b.overflowCount.Add(1)
		b.droppedBytes.Add(uint64(len(src)))
		b.signal()
		return false
	}

	capacity := uint64(len(b.data))
	w := b.write.Load()
	r := b.read.Load()
	used := w - r
	if w < r {
		used = w + 2*capacity - r
	}
	if uint64(len(src)) > capacity-used {
		b.overflowCount.Add(1)
		b.droppedBytes.Add(uint64(len(src)))
		b.signal()
		return false
	}

	pos := int(w % capacity)
	first := copy(b.data[pos:], src)
	copy(b.data, src[first:])

	next := w + uint64(len(src))
	if next >= 2*capacity {
		next -= 2 * capacity
	}
	b.write.Store(next)
	b.totalFrames.Add(uint64(len(src) / 2))
	b.signal()
	return true
}

// Pop 从缓冲区读取最多 len(dst)（向下对齐偶数字节）的数据，返回实际读取字节数。
func (b *RingBuffer) Pop(dst []byte) int {
	capacity := uint64(len(b.data))
	r := b.read.Load()
	w := b.write.Load()
	available := w - r
	if w < r {
		available = w + 2*capacity - r
	}
	n := len(dst) &^ 1
	if uint64(n) > available {
		n = int(available)
	}
	if n == 0 {
		return 0
	}

	pos := int(r % capacity)
	first := copy(dst[:n], b.data[pos:])
	copy(dst[first:n], b.data[:n-first])

	next := r + uint64(n)
	if next >= 2*capacity {
		next -= 2 * capacity
	}
	b.read.Store(next)
	return n
}

// Stats 返回当前缓冲区的帧数与溢出统计快照。
func (b *RingBuffer) Stats() CaptureStats {
	return CaptureStats{
		OverflowCount: b.overflowCount.Load(),
		DroppedBytes:  b.droppedBytes.Load(),
		TotalFrames:   b.totalFrames.Load(),
	}
}

// BufferedBytes 返回当前缓冲区中待读取的字节数。
func (b *RingBuffer) BufferedBytes() int {
	capacity := uint64(len(b.data))
	r := b.read.Load()
	w := b.write.Load()
	if w >= r {
		return int(w - r)
	}
	return int(w + 2*capacity - r)
}

// managedCaptureStream 将底层驱动回调与 RingBuffer 组合为标准的 CaptureStream。
type managedCaptureStream struct {
	ring     *RingBuffer
	gate     *callbackGate
	stopFn   func() error
	stopping atomic.Bool
	finished atomic.Bool
	lost     atomic.Bool
	doneCh   chan struct{}
	doneOnce sync.Once
	once     sync.Once
	stopErr  error
}

// NewManagedCaptureStream 根据驱动启动函数构造 CaptureStream。
// start 回调接收 onData（音频回调，无阻塞推入环形缓冲）与 onStop（设备意外断开回调）。
func NewManagedCaptureStream(capacityFrames int, start func(onData func([]byte), onStop func()) (stop func() error, err error)) (CaptureStream, error) {
	if start == nil {
		return nil, errors.New("audio: nil capture start function")
	}
	ring, err := NewRingBuffer(capacityFrames)
	if err != nil {
		return nil, err
	}
	s := &managedCaptureStream{
		ring:   ring,
		gate:   newCallbackGate(),
		doneCh: make(chan struct{}),
	}
	stopFn, err := start(func(data []byte) {
		if len(data) == 0 {
			return
		}
		if !s.gate.enter() {
			return
		}
		s.ring.Push(data)
		s.gate.leave()
	}, func() {
		if !s.stopping.Load() {
			s.lost.Store(true)
			s.gate.close()
			s.markDone()
		}
	})
	if err != nil {
		return nil, err
	}
	if stopFn == nil {
		return nil, errors.New("audio: capture start returned nil stop")
	}
	s.stopFn = stopFn
	return s, nil
}

func (s *managedCaptureStream) markDone() {
	s.doneOnce.Do(func() {
		close(s.doneCh)
	})
}

// Read 阻塞读取 PCM16 数据，直到读取到数据、流正常结束（排空后返回 io.EOF）、设备断开或 ctx 取消。
func (s *managedCaptureStream) Read(ctx context.Context, dst []byte) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(dst) < 2 {
		return 0, errors.New("audio: read buffer must hold at least 2 bytes")
	}
	for {
		if n := s.ring.Pop(dst); n > 0 {
			return n, nil
		}
		if s.lost.Load() {
			return 0, ErrDeviceUnavailable
		}
		if s.finished.Load() {
			// Stop 后再次检查以确保缓冲区已完全排空
			if n := s.ring.Pop(dst); n > 0 {
				return n, nil
			}
			return 0, io.EOF
		}
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		select {
		case <-s.ring.notify:
		case <-s.doneCh:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

// Stop 停止设备采集并通知读取端排空剩余缓冲数据。
func (s *managedCaptureStream) Stop() error {
	s.once.Do(func() {
		s.stopping.Store(true)
		s.stopErr = s.stopFn()
		s.gate.closeAndWait()
		if s.stopErr != nil {
			s.lost.Store(true)
		} else if s.lost.Load() {
			s.stopErr = ErrDeviceUnavailable
		} else {
			s.finished.Store(true)
		}
		s.markDone()
	})
	return s.stopErr
}

// Stats 返回当前流的采集与溢出统计。
func (s *managedCaptureStream) Stats() CaptureStats {
	return s.ring.Stats()
}
