package speech

// AudioBudget is the global, byte-granular admission control for audio
// memory. Every buffer that holds audio must hold a lease on the budget for
// as long as the buffer exists.
//
// The reservation is atomic: Reserve either returns a lease for exactly
// bytes or returns an error (RESOURCE_EXHAUSTED or BACKPRESSURE) and
// reserves nothing. The caller must reserve before copying audio, and must
// Release the lease exactly once the buffer is gone.
type AudioBudget interface {
	Reserve(bytes int64) (BufferLease, error)
}

// BufferLease is a granted reservation on an AudioBudget.
type BufferLease interface {
	// Bytes returns the number of bytes reserved by this lease.
	Bytes() int64
	// Release returns the bytes to the budget. It is idempotent: calling it
	// more than once has no additional effect.
	Release()
}
