package resource

import (
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// lease is a granted reservation. It implements speech.BufferLease.
//
// A lease is released at most once: the release is guarded by a sync.Once,
// so a double release cannot change the counters twice.
type lease struct {
	budget *Budget
	// bytes is the total number of bytes the lease holds.
	bytes int64
	// session is the id of the session the lease belongs to. It is empty
	// for a reservation that belongs to no session.
	session string
	// uncapped is true for in-flight reservations, which are outside the
	// per-session cap.
	uncapped bool
	// parts are the accounted slices of the lease.
	parts []reservationPart
	once  sync.Once
}

// reservationPart is one accounted slice of a lease.
type reservationPart struct {
	cat   Category
	bytes int64
}

// lease implements the public lease contract.
var _ speech.BufferLease = (*lease)(nil)

// Bytes returns the number of bytes reserved by this lease.
func (l *lease) Bytes() int64 {
	return l.bytes
}

// Release returns the bytes to the budget.
//
// It is idempotent: calling it more than once has no additional effect. The
// bytes are returned even when the budget was closed in the meantime.
func (l *lease) Release() {
	l.once.Do(func() {
		l.budget.releaseLease(l)
	})
}
