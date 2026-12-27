package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type operationState string

const (
	operationPending   operationState = "pending"
	operationRunning   operationState = "running"
	operationCompleted operationState = "completed"
	operationFailed    operationState = "failed"
	operationCanceled  operationState = "canceled"
)

type operation struct {
	ID        string
	State     operationState
	ErrorCode speech.Code
}

type operationEntry struct {
	download   *downloadControl
	operation  operation
	terminalAt time.Time
}

// A cancellation is acknowledged only after the download releases its slot.
type downloadControl struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *operationRegistry) bindDownload(id string, ctl *downloadControl) {
	r.mu.Lock()
	defer r.mu.Unlock()
	entry := r.entries[id]
	entry.download = ctl
	r.entries[id] = entry
}

func (r *operationRegistry) downloadControl(id string) *downloadControl {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.entries[id].download
}

type operationRegistry struct {
	mu         sync.Mutex
	clock      clock.Clock
	maxEntries int
	ttl        time.Duration
	random     io.Reader
	entries    map[string]operationEntry
}

func newOperationRegistry(c clock.Clock, maxEntries int, ttl time.Duration) *operationRegistry {
	if c == nil {
		c = clock.New()
	}
	if maxEntries <= 0 {
		maxEntries = 256
	}
	if ttl <= 0 {
		ttl = 10 * time.Minute
	}
	return &operationRegistry{
		clock:      c,
		maxEntries: maxEntries,
		ttl:        ttl,
		random:     rand.Reader,
		entries:    make(map[string]operationEntry),
	}
}

func (s operationState) terminal() bool {
	return s == operationCompleted || s == operationFailed || s == operationCanceled
}

func (r *operationRegistry) sweep(now time.Time) {
	for id, entry := range r.entries {
		if entry.operation.State.terminal() && !now.Before(entry.terminalAt.Add(r.ttl)) {
			delete(r.entries, id)
		}
	}
}

func (r *operationRegistry) create() (operation, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweep(r.clock.Now())
	if len(r.entries) >= r.maxEntries {
		return operation{}, speech.ErrResourceExhausted
	}
	var b [16]byte
	if _, err := io.ReadFull(r.random, b[:]); err != nil {
		return operation{}, speech.ErrInternal
	}
	id := hex.EncodeToString(b[:])
	if _, exists := r.entries[id]; exists {
		return operation{}, speech.ErrInternal
	}
	op := operation{ID: id, State: operationPending}
	r.entries[id] = operationEntry{operation: op}
	return op, nil
}

func (r *operationRegistry) get(id string) (operation, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweep(r.clock.Now())
	entry, ok := r.entries[id]
	return entry.operation, ok
}

func (r *operationRegistry) transition(id string, state operationState, code speech.Code) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.clock.Now()
	r.sweep(now)
	entry, ok := r.entries[id]
	if !ok {
		return false
	}
	switch entry.operation.State {
	case operationPending:
		if state != operationRunning && state != operationCanceled {
			return false
		}
	case operationRunning:
		if !state.terminal() {
			return false
		}
	default:
		return false
	}
	entry.operation.State = state
	if state == operationFailed {
		if !code.Valid() {
			code = speech.CodeInternal
		}
		entry.operation.ErrorCode = code
	}
	if state.terminal() {
		entry.terminalAt = now
	}
	r.entries[id] = entry
	return true
}

// discard removes an operation whose identifier has not been disclosed.
func (r *operationRegistry) discard(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.entries, id)
}
