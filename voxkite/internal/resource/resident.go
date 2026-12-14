package resource

import (
	"math"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// ResidentEstimate records the estimated resident bytes in each category.
type ResidentEstimate struct {
	ModelBytes     int64
	WorkspaceBytes int64
	KVBytes        int64
}

// ResidentSnapshot is an atomic view of a resident budget.
type ResidentSnapshot struct {
	LimitBytes int64
	Used       ResidentEstimate
	Active     int
	Closed     bool
}

// ResidentBudget accounts for resident estimates against a shared byte limit.
// Its methods and the leases it returns are safe for concurrent use.
type ResidentBudget struct {
	mu     sync.Mutex
	limit  int64
	used   ResidentEstimate
	total  int64
	active int
	closed bool
}

// ResidentLease holds an admitted estimate until Release is called.
type ResidentLease struct {
	budget   *ResidentBudget
	estimate ResidentEstimate
	released bool // guarded by budget.mu
}

// NewResidentBudget creates a budget with a strictly positive limit.
func NewResidentBudget(limitBytes int64) (*ResidentBudget, error) {
	if limitBytes <= 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "resource: resident limit must be positive")
	}
	return &ResidentBudget{limit: limitBytes}, nil
}

// Reserve atomically admits an estimate or returns an error without charging it.
func (b *ResidentBudget) Reserve(e ResidentEstimate) (*ResidentLease, error) {
	if e.ModelBytes < 0 || e.WorkspaceBytes < 0 || e.KVBytes < 0 || e.ModelBytes > math.MaxInt64-e.WorkspaceBytes || e.ModelBytes+e.WorkspaceBytes > math.MaxInt64-e.KVBytes {
		return nil, speech.NewError(speech.CodeInvalidArgument, "resource: invalid resident estimate")
	}
	total := e.ModelBytes + e.WorkspaceBytes + e.KVBytes
	if total == 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "resource: resident estimate must be positive")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, speech.NewError(speech.CodeUnavailable, "resource: resident budget is closed")
	}
	if total > b.limit-b.total {
		return nil, speech.NewError(speech.CodeResourceExhausted, "resource: resident budget exhausted")
	}
	b.used.ModelBytes += e.ModelBytes
	b.used.WorkspaceBytes += e.WorkspaceBytes
	b.used.KVBytes += e.KVBytes
	b.total += total
	b.active++
	return &ResidentLease{budget: b, estimate: e}, nil
}

// Release returns the reservation once, including after the budget is closed.
func (l *ResidentLease) Release() {
	b := l.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if l.released {
		return
	}
	l.released = true
	b.used.ModelBytes -= l.estimate.ModelBytes
	b.used.WorkspaceBytes -= l.estimate.WorkspaceBytes
	b.used.KVBytes -= l.estimate.KVBytes
	b.total -= l.estimate.ModelBytes + l.estimate.WorkspaceBytes + l.estimate.KVBytes
	b.active--
}

// Snapshot returns the limit, usage, active leases and closed state atomically.
func (b *ResidentBudget) Snapshot() ResidentSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return ResidentSnapshot{LimitBytes: b.limit, Used: b.used, Active: b.active, Closed: b.closed}
}

// Close stops new admissions immediately. It returns MODEL_NOT_READY until
// all outstanding leases have been released; subsequent calls then succeed.
func (b *ResidentBudget) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	if b.active != 0 {
		return speech.NewError(speech.CodeModelNotReady, "resource: resident leases are still active")
	}
	return nil
}
