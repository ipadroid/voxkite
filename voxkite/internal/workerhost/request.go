package workerhost

import (
	"context"
	"errors"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
)

var errDuplicateRequest = errors.New("workerhost: duplicate in-flight request ID")

// request is one command of the peer that the worker has not answered yet.
//
// Every request is finished exactly once: either with the reply that the
// worker sent to the peer or with the error that ended the connection.
type request struct {
	// id is the request id of the peer.
	id string
	// typ is the type of the command.
	typ    string
	cancel context.CancelFunc
	// standaloneCompleted is guarded by the request map mutex.
	standaloneCompleted bool
	// done is closed when the request is finished.
	done chan struct{}
	// err is the error that finished the request.
	err error
	// mu guards err.
	mu sync.Mutex
	// finished records that the request was finished.
	finished bool
}

// newRequest creates a request of the peer.
func newRequest(id, typ string) *request {
	return &request{id: id, typ: typ, done: make(chan struct{})}
}

// finish ends the request with err.
//
// The first call wins: a request is never finished twice.
func (r *request) finish(err error) {
	r.mu.Lock()
	if r.finished {
		r.mu.Unlock()
		return
	}
	r.finished = true
	r.err = err
	r.mu.Unlock()
	close(r.done)
}

// wait blocks until the request is finished and returns its error.
func (r *request) wait() error {
	<-r.done
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.err
}

// requestMap holds the requests of the peer that are not answered yet.
//
// The map is bounded: a peer that sends more requests than the worker
// accepts is refused, so the worker never grows without a limit.
type requestMap struct {
	// mu guards the fields below.
	mu sync.Mutex
	// items holds the pending requests by their request id.
	items map[string]*request
	// limit is the number of requests that may be pending at the same
	// time. A value of zero or less means no limit.
	limit int
	// closed records that the map no longer accepts requests.
	closed bool
}

// newRequestMap creates a request map with the given limit.
func newRequestMap(limit int) *requestMap {
	return &requestMap{items: make(map[string]*request), limit: limit}
}

// add registers a request.
//
// It fails with BACKPRESSURE when the map is full and with
// INVALID_ARGUMENT when the peer reuses the id of a request that is still
// pending.
func (m *requestMap) add(r *request) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return speech.NewError(speech.CodeUnavailable, "workerhost: the connection is closed")
	}
	if _, exists := m.items[r.id]; exists {
		return speech.WrapError(speech.CodeInvalidArgument, errDuplicateRequest,
			"workerhost: the request id is already in flight")
	}
	if m.limit > 0 && len(m.items) >= m.limit {
		return speech.NewError(speech.CodeBackpressure,
			"workerhost: the worker has %d pending requests", m.limit)
	}
	m.items[r.id] = r
	return nil
}

// remove forgets a request that was answered.
//
// It reports whether the request was pending.
func (m *requestMap) remove(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.items[id]; !ok {
		return false
	}
	delete(m.items, id)
	return true
}

// failAll terminates every pending request with err.
//
// The worker calls it when the connection ends, so that no request stays
// unanswered. It returns the number of terminated requests.
func (m *requestMap) failAll(err error) int {
	m.mu.Lock()
	items := make([]*request, 0, len(m.items))
	for id, r := range m.items {
		items = append(items, r)
		delete(m.items, id)
	}
	m.closed = true
	m.mu.Unlock()

	for _, r := range items {
		r.finish(err)
	}
	return len(items)
}

// len returns the number of pending requests.
func (m *requestMap) len() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.items)
}

// cancelStandalone cancels only a pending command of the requested type.
func (m *requestMap) cancelStandalone(id, command string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if req := m.items[id]; req != nil && req.typ == command && req.cancel != nil && !req.standaloneCompleted {
		req.cancel()
	}
}

// completeStandalone arbitrates completion against a concurrent cancel command.
func (m *requestMap) completeStandalone(req *request, ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	req.standaloneCompleted = true
	return ctx.Err()
}
