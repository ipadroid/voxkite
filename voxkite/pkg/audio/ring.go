package audio

import "io"

// Ring is a fixed capacity FIFO of float32 samples.
//
// The ring never overwrites unread samples: a write that does not fit is
// rejected as a whole. The ring is not synchronized; the caller must
// serialize access.
type Ring struct {
	buf  []float32
	cap  int
	head int
	size int
}

// NewRing creates a ring that holds at most capacity samples.
//
// It panics with "audio: non-positive ring capacity" when capacity is not
// positive.
func NewRing(capacity int) *Ring {
	if capacity <= 0 {
		panic("audio: non-positive ring capacity")
	}
	return &Ring{buf: make([]float32, capacity), cap: capacity}
}

// Cap returns the capacity of the ring in samples.
func (r *Ring) Cap() int { return r.cap }

// Len returns the number of samples currently held.
func (r *Ring) Len() int { return r.size }

// Free returns the number of samples that can still be written.
func (r *Ring) Free() int { return r.cap - r.size }

// Write appends s to the ring.
//
// The write is all or nothing: when s does not fit, ErrRingFull is returned
// and no sample is written. Unread samples are never overwritten.
func (r *Ring) Write(s []float32) error {
	if len(s) > r.Free() {
		return ErrRingFull
	}
	for _, v := range s {
		r.buf[(r.head+r.size)%r.cap] = v
		r.size++
	}
	return nil
}

// Read copies the oldest samples into p and removes them.
//
// It returns the number of samples copied, which is at most min(len(p),
// Len()). On an empty ring it returns 0 and io.EOF.
func (r *Ring) Read(p []float32) (int, error) {
	if r.size == 0 {
		return 0, io.EOF
	}
	n := len(p)
	if n > r.size {
		n = r.size
	}
	r.copyOldest(p[:n])
	r.head = (r.head + n) % r.cap
	r.size -= n
	return n, nil
}

// Peek copies the oldest samples into p without removing them and returns
// the number of samples copied.
func (r *Ring) Peek(p []float32) int {
	n := len(p)
	if n > r.size {
		n = r.size
	}
	if n == 0 {
		return 0
	}
	r.copyOldest(p[:n])
	return n
}

// copyOldest copies the n oldest samples into dst, which must have room for
// n elements.
func (r *Ring) copyOldest(dst []float32) {
	n := len(dst)
	first := r.cap - r.head
	if first > n {
		first = n
	}
	copy(dst[:first], r.buf[r.head:r.head+first])
	copy(dst[first:n], r.buf[:n-first])
}

// Discard drops the n oldest samples and returns how many were dropped.
func (r *Ring) Discard(n int) int {
	if n > r.size {
		n = r.size
	}
	if n <= 0 {
		return 0
	}
	r.head = (r.head + n) % r.cap
	r.size -= n
	return n
}

// Reset drops every sample held by the ring.
func (r *Ring) Reset() {
	r.head = 0
	r.size = 0
}
