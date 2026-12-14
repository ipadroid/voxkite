package model

import (
	"io"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Lease is an independent reference to a loaded model. Every successful
// Acquire returns its own lease; a lease is never shared between callers.
//
// The lease owns one reference of the model. Release gives that reference
// back. A Lease is safe for concurrent use.
type Lease struct {
	mgr   *Manager
	entry *lifecycleEntry
	spec  speech.ModelSpec

	mu       sync.Mutex
	released bool
	closer   io.Closer
}

// Spec returns the model specification the lease was granted for.
func (l *Lease) Spec() speech.ModelSpec {
	return lifecycleCloneSpec(l.spec)
}

// Model returns the loaded model the lease refers to. It returns nil once
// the lease has been released.
func (l *Lease) Model() io.Closer {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.released {
		return nil
	}
	return l.closer
}

// Release gives the reference of the lease back to the manager. It is
// idempotent: calling it more than once has no additional effect. Releasing
// the last lease of a model starts the idle timer.
func (l *Lease) Release() {
	l.mu.Lock()
	if l.released {
		l.mu.Unlock()
		return
	}
	l.released = true
	l.closer = nil
	mgr := l.mgr
	entry := l.entry
	l.mu.Unlock()
	mgr.releaseLease(entry)
}
