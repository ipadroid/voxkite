package segmenter

// compactThreshold is the number of samples that must be freed before the
// buffer releases the memory of its dropped prefix.
const compactThreshold = 1 << 16

// buffer is the FIFO of pending audio samples held by a Segmenter.
//
// The buffer is not synchronized: the caller must serialize access.
type buffer struct {
	samples []float32
	start   int64
}

// len returns the number of samples held.
func (b *buffer) len() int { return len(b.samples) }

// end returns the sample offset just after the last held sample.
func (b *buffer) end() int64 { return b.start + int64(len(b.samples)) }

// append adds samples at the end of the buffer.
func (b *buffer) append(samples []float32) {
	b.samples = append(b.samples, samples...)
}

// at returns the sample at the given offset. The offset must be inside the
// buffer.
func (b *buffer) at(offset int64) float32 {
	return b.samples[offset-b.start]
}

// slice returns the samples of the half open range [from, to). The range must
// be inside the buffer.
func (b *buffer) slice(from, to int64) []float32 {
	return b.samples[from-b.start : to-b.start]
}

// dropFront removes the n oldest samples and returns how many were removed.
func (b *buffer) dropFront(n int) int {
	if n <= 0 {
		return 0
	}
	if n >= len(b.samples) {
		dropped := len(b.samples)
		b.start += int64(dropped)
		b.samples = nil
		return dropped
	}
	b.samples = b.samples[n:]
	b.start += int64(n)
	b.compact()
	return n
}

// compact releases the memory of the dropped prefix when it grew large
// enough to matter.
func (b *buffer) compact() {
	if cap(b.samples) <= compactThreshold {
		return
	}
	if cap(b.samples) <= 2*len(b.samples) {
		return
	}
	fresh := make([]float32, len(b.samples))
	copy(fresh, b.samples)
	b.samples = fresh
}

// reset empties the buffer and sets the offset of the next sample.
func (b *buffer) reset(start int64) {
	b.samples = nil
	b.start = start
}
