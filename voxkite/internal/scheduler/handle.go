package scheduler

import (
	"context"
	"sync"
)

// Handle is the caller visible view of a submitted task.
//
// A Handle is safe for concurrent use.
type Handle interface {
	// Done returns a channel that is closed when the task reaches its
	// final state: the task function returned, the task was canceled
	// before it ran or the task expired in its queue.
	Done() <-chan struct{}
	// Err returns the outcome of the task. It is the value returned by the
	// task function, speech.ErrCanceled when the task was canceled before
	// it ran, and a *speech.Error with code DEADLINE_EXCEEDED when the
	// task expired in the queue. A canceled task whose function returned
	// nil reports speech.ErrCanceled. Err is only meaningful after Done
	// is closed.
	Err() error
	// Wait blocks until the task is done. When ctx is done first Wait
	// returns ctx.Err() and the task keeps running.
	Wait(ctx context.Context) error
	// Cancel cancels the task. It is idempotent. A queued task is removed
	// from its queue and never runs; a running task gets its context
	// canceled.
	Cancel()
	// Started reports whether the task function already started.
	Started() bool
}

// taskHandle implements Handle.
type taskHandle struct {
	owner *Scheduler
	task  *taskState

	mu      sync.Mutex
	err     error
	started bool
	closed  bool

	done chan struct{}
}

// Done returns the channel that is closed when the task is finished.
func (h *taskHandle) Done() <-chan struct{} {
	return h.done
}

// Err returns the outcome of the task.
func (h *taskHandle) Err() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.err
}

// Wait blocks until the task is done or ctx is done.
func (h *taskHandle) Wait(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-h.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Cancel cancels the task. It is idempotent.
func (h *taskHandle) Cancel() {
	if h.owner == nil {
		return
	}
	h.owner.cancelTask(h)
}

// Started reports whether the task function already started.
func (h *taskHandle) Started() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.started
}

// markStarted records that the task function started.
func (h *taskHandle) markStarted() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.started = true
}

// setErr stores the outcome of the task. The first value wins.
func (h *taskHandle) setErr(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.err = err
}

// close marks the task as finished and closes the done channel.
func (h *taskHandle) close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	close(h.done)
}
