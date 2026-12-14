package pipeline

import "sync"

// sampleRing keeps the tail of the session audio.
//
// A native detection provider reports a closed segment with its offsets only:
// the audio of the segment has to be taken from the ring of the session. The
// ring holds the last samples of the session and never grows beyond its
// capacity.
//
// A sampleRing is safe for concurrent use.
type sampleRing struct {
	mu sync.Mutex
	// buf holds the samples.
	buf []float32
	// start is the session offset of the first sample of buf.
	start int64
	// capacity is the number of samples the ring holds.
	capacity int
	// empty reports whether the ring never received a sample.
	empty bool
}

// newSampleRing creates a ring that holds at most capacity samples.
//
// A capacity that is not positive selects a capacity of one sample.
func newSampleRing(capacity int) *sampleRing {
	if capacity <= 0 {
		capacity = 1
	}
	return &sampleRing{capacity: capacity, empty: true}
}

// push appends the samples at the session offset at.
//
// The samples must follow the ones that were pushed before. A gap restarts
// the ring: the samples that are no longer buffered are lost.
func (r *sampleRing) push(samples []float32, at int64) {
	if len(samples) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.empty {
		r.start = at
		r.empty = false
	} else if at != r.start+int64(len(r.buf)) {
		r.buf = r.buf[:0]
		r.start = at
	}
	r.buf = append(r.buf, samples...)
	if len(r.buf) > r.capacity {
		drop := len(r.buf) - r.capacity
		r.buf = append(r.buf[:0], r.buf[drop:]...)
		r.start += int64(drop)
	}
}

// slice returns the samples of the range [from, to).
//
// It reports false when the range is not buffered any more.
func (r *sampleRing) slice(from, to int64) ([]float32, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if to <= from {
		return nil, true
	}
	if r.empty || from < r.start || to > r.start+int64(len(r.buf)) {
		return nil, false
	}
	out := make([]float32, to-from)
	copy(out, r.buf[from-r.start:to-r.start])
	return out, true
}
