package microphone

import (
	"sync/atomic"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// pcmBuffer is a bounded PCM16 byte FIFO for exactly one producer and one
// consumer. Capacity is specified in samples, each occupying two bytes. The
// producer borrows input only for the duration of push. An odd input or a
// whole input that does not fit latches the first error and rejects all later
// pushes; previously queued samples remain readable.
//
// ready is a coalescing, possibly stale hint to drain the FIFO or check err;
// it is never closed.
type pcmBuffer struct {
	data         []byte
	read         atomic.Uint64
	write        atomic.Uint64
	failure      atomic.Uint32
	notification chan struct{}
}

func newPCMBuffer(capacityFrames int) (*pcmBuffer, error) {
	// The cursor spans twice the byte capacity, so both multiplications must fit.
	if capacityFrames <= 0 || capacityFrames > int(^uint(0)>>1)/4 {
		return nil, speech.ErrInvalidArgument
	}
	return &pcmBuffer{data: make([]byte, capacityFrames*2), notification: make(chan struct{}, 1)}, nil
}

func (b *pcmBuffer) notify() {
	select {
	case b.notification <- struct{}{}:
	default:
	}
}

func (b *pcmBuffer) push(src []byte) bool {
	if b.failure.Load() != 0 {
		b.notify()
		return false
	}
	if len(src)%2 != 0 {
		b.failure.Store(1)
		b.notify()
		return false
	}
	if len(src) == 0 {
		return true
	}
	capacity := uint64(len(b.data))
	w := b.write.Load()
	r := b.read.Load()
	used := w - r
	if w < r {
		used = w + 2*capacity - r
	}
	if uint64(len(src)) > capacity-used {
		b.failure.Store(2)
		b.notify()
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
	b.notify()
	return true
}

func (b *pcmBuffer) pop(dst []byte) int {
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

func (b *pcmBuffer) ready() <-chan struct{} { return b.notification }
func (b *pcmBuffer) err() error {
	switch b.failure.Load() {
	case 1:
		return speech.ErrInvalidArgument
	case 2:
		return speech.ErrResourceExhausted
	default:
		return nil
	}
}
