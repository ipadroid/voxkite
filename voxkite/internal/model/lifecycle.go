package model

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"sort"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// ModelState is the lifecycle state of a model inside a Manager. The values
// are also the state values of the IPC model.status command.
type ModelState string

const (
	// StateAbsent means the model file is missing or did not pass
	// verification.
	StateAbsent ModelState = "ABSENT"
	// StateVerified means the model file is usable but the model is not
	// loaded. A verified cache file does not mean that the model is loaded.
	StateVerified ModelState = "VERIFIED"
	// StateLoading means a load is in progress.
	StateLoading ModelState = "LOADING"
	// StateReady means the model is loaded and can be leased.
	StateReady ModelState = "READY"
	// StateUnloading means the loaded model is being released.
	StateUnloading ModelState = "UNLOADING"
	// StateFailed means the last load failed. The error and its retryable
	// flag are kept; the state then falls back to StateVerified or
	// StateAbsent.
	StateFailed ModelState = "FAILED"
)

// Loader loads a model. On success the returned io.Closer belongs to the
// Manager and is closed when the model is unloaded.
//
// A Loader that returns an error must release every resource it created
// itself: the Manager never closes what a failed Loader returns.
type Loader func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error)

// ManagerOptions configures a Manager.
type ManagerOptions struct {
	// Loader loads a model into memory. It is required: without it every
	// Acquire fails with an INVALID_ARGUMENT error.
	Loader Loader
	// LoadGuard acquires protection for a load and its resident model. On
	// error it must clean up any resources it acquired. A nil release is valid.
	LoadGuard func(context.Context, speech.ModelSpec) (release func(), err error)
	// RunLoad optionally schedules the loader for a shared cold attempt.
	// It calls run at most once and returns only after run has returned or
	// has been prevented from starting. A nil RunLoad calls run directly.
	RunLoad func(ctx context.Context, run func(context.Context) error) error
	// Clock is the time source of the manager. A nil Clock means
	// clock.New().
	Clock clock.Clock
	// IdleTimeout is the delay after the last lease was released before the
	// model is unloaded. Zero means the model is never unloaded
	// automatically.
	IdleTimeout time.Duration
	// LoadTimeout bounds a single load. Zero means 60s.
	LoadTimeout time.Duration
	// Verify is called after a failed load to decide whether the manager
	// falls back to StateVerified (nil error) or StateAbsent (error). A nil
	// Verify always falls back to StateVerified.
	Verify func(spec speech.ModelSpec) error
	// OnEvent is called once for every state transition. It is called
	// synchronously, must not block and must not call back into the
	// Manager. A nil OnEvent disables the callbacks. The error is the
	// load error of a LOADING -> FAILED transition and the Close error of
	// an UNLOADING -> VERIFIED transition.
	OnEvent func(modelID string, from, to ModelState, err error)
}

// Status describes the state of one model inside a Manager.
type Status struct {
	// ModelID is the catalog id of the model.
	ModelID string
	// State is the current lifecycle state.
	State ModelState
	// RefCount is the number of leases that are currently outstanding.
	RefCount int
	// LoadedAt is the time the model was loaded.
	LoadedAt time.Time
	// LastUsed is the time the last lease was released.
	LastUsed time.Time
	// LastErr is the error of the last failed load. It is nil unless the
	// last load failed.
	LastErr error
	// Retryable reports whether LastErr may be retried.
	Retryable bool
}

const (
	// lifecycleDefaultLoadTimeout bounds a load when the caller did not
	// configure a load timeout.
	lifecycleDefaultLoadTimeout = 60 * time.Second
	// lifecycleLoadShutdownGrace bounds how long Close waits for a load
	// that ignores the canceled context.
	lifecycleLoadShutdownGrace = 5 * time.Second
)

// lifecycleEntry is the state the Manager keeps for one model.
type lifecycleEntry struct {
	id        string
	key       string
	composite bool
	spec      speech.ModelSpec

	state     ModelState
	resident  lifecycleResident
	refCount  int
	gen       uint64
	loadedAt  time.Time
	lastUsed  time.Time
	lastErr   error
	retryable bool

	load       *lifecycleLoad
	unloadDone chan struct{}

	idleTimer clock.Timer
	idleStop  chan struct{}
	idleGen   uint64
}

// lifecycleResident pairs the model with the protection it holds until Close returns.
type lifecycleResident struct {
	closer  io.Closer
	release func()
}

// lifecycleLoad is one load attempt. Every caller that waits for the same
// attempt shares it. A failed attempt is never reused.
type lifecycleLoad struct {
	done chan struct{}
	gen  uint64
	err  error
}

// lifecycleEvent is one state transition that is reported to OnEvent.
type lifecycleEvent struct {
	modelID string
	from    ModelState
	to      ModelState
	err     error
}

// Manager owns the loaded models of a process. It loads a model on demand,
// hands out reference counted leases and unloads models that are not used
// any more.
//
// A Manager is safe for concurrent use.
type Manager struct {
	mu               sync.Mutex
	entries          map[string]*lifecycleEntry
	compositeEntries map[string]*lifecycleEntry

	clk         clock.Clock
	loader      Loader
	loadGuard   func(context.Context, speech.ModelSpec) (func(), error)
	runLoad     func(context.Context, func(context.Context) error) error
	idleTimeout time.Duration
	loadTimeout time.Duration
	verify      func(speech.ModelSpec) error
	onEvent     func(string, ModelState, ModelState, error)

	loadCtx    context.Context
	cancelLoad context.CancelFunc

	closed bool

	eventMu sync.Mutex
	events  []lifecycleEvent

	watchers sync.WaitGroup
}

// NewManager creates a Manager. The manager holds no model until a lease is
// requested.
func NewManager(opts ManagerOptions) (*Manager, error) {
	if opts.IdleTimeout < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"idle timeout must not be negative, got %v", opts.IdleTimeout)
	}
	if opts.LoadTimeout < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"load timeout must not be negative, got %v", opts.LoadTimeout)
	}
	clk := opts.Clock
	if clk == nil {
		clk = clock.New()
	}
	loadTimeout := opts.LoadTimeout
	if loadTimeout == 0 {
		loadTimeout = lifecycleDefaultLoadTimeout
	}
	loadCtx, cancelLoad := context.WithCancel(context.Background())
	return &Manager{
		entries:          make(map[string]*lifecycleEntry),
		compositeEntries: make(map[string]*lifecycleEntry),
		clk:              clk,
		loader:           opts.Loader,
		loadGuard:        opts.LoadGuard,
		runLoad:          opts.RunLoad,
		idleTimeout:      opts.IdleTimeout,
		loadTimeout:      loadTimeout,
		verify:           opts.Verify,
		onEvent:          opts.OnEvent,
		loadCtx:          loadCtx,
		cancelLoad:       cancelLoad,
	}, nil
}

// Acquire loads the model when it is not loaded yet and returns an
// independent lease for it. The reference count of the model is raised
// before Acquire returns.
//
// Concurrent calls for the same model share a single load: the loader runs
// once and every caller receives its own lease. When the load fails, every
// waiter receives the same error and the failure is not reused by a later
// Acquire.
//
// The context of the caller only stops the wait. It never cancels a load
// that other callers are waiting for.
func (m *Manager) Acquire(ctx context.Context, spec speech.ModelSpec) (*Lease, error) {
	return m.acquire(ctx, spec, "", false, false)
}

// LoadIdentity identifies the task, provider and verified artifact used by a load.
// An empty artifact digest is reserved for trusted legacy resolvers.
type LoadIdentity struct {
	Task           string
	Provider       string
	ArtifactSHA256 string
}

// AcquireWithIdentity acquires a lease using a composite load identity.
func (m *Manager) AcquireWithIdentity(ctx context.Context, spec speech.ModelSpec, identity LoadIdentity) (*Lease, error) {
	return m.acquireWithIdentity(ctx, spec, identity, false)
}

// AcquireWithIdentityAndDrain waits for an accepted load to finish after caller
// cancellation, without canceling the shared load or issuing a lease. A loader
// that ignores its own context can therefore delay the return indefinitely.
func (m *Manager) AcquireWithIdentityAndDrain(ctx context.Context, spec speech.ModelSpec, identity LoadIdentity) (*Lease, error) {
	return m.acquireWithIdentity(ctx, spec, identity, true)
}

func (m *Manager) acquireWithIdentity(ctx context.Context, spec speech.ModelSpec, identity LoadIdentity, drain bool) (*Lease, error) {
	if identity.Task == "" || identity.Provider == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument, "task and provider are required")
	}
	if identity.ArtifactSHA256 != "" {
		digest, err := hex.DecodeString(identity.ArtifactSHA256)
		if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != identity.ArtifactSHA256 {
			return nil, speech.NewError(speech.CodeInvalidArgument, "artifact digest must be a lowercase SHA-256")
		}
	}
	spec = lifecycleCloneSpec(spec)
	return m.acquire(ctx, spec, lifecycleIdentityKey(spec, identity), true, drain)
}

func lifecycleIdentityKey(spec speech.ModelSpec, identity LoadIdentity) string {
	var optionBytes []byte
	keys := make([]string, 0, len(spec.Options))
	for key := range spec.Options {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		for _, value := range []string{key, spec.Options[key]} {
			var length [8]byte
			binary.BigEndian.PutUint64(length[:], uint64(len(value)))
			optionBytes = append(optionBytes, length[:]...)
			optionBytes = append(optionBytes, value...)
		}
	}
	options := sha256.Sum256(optionBytes)
	// Length framing preserves the exact boundaries of every field.
	var key []byte
	for _, field := range []string{spec.ID, spec.Version, spec.Path, identity.Task, identity.Provider, identity.ArtifactSHA256, string(options[:])} {
		var length [8]byte
		binary.BigEndian.PutUint64(length[:], uint64(len(field)))
		key = append(key, length[:]...)
		key = append(key, field...)
	}
	return string(key)
}

func (m *Manager) acquire(ctx context.Context, spec speech.ModelSpec, key string, composite, drain bool) (*Lease, error) {
	if err := ctx.Err(); err != nil {
		return nil, lifecycleContextError(err)
	}
	spec = lifecycleCloneSpec(spec)
	for {
		m.mu.Lock()
		if ctx.Err() != nil {
			m.mu.Unlock()
			return nil, lifecycleContextError(ctx.Err())
		}
		if m.closed {
			m.mu.Unlock()
			m.dispatchEvents()
			return nil, speech.NewError(speech.CodeCanceled, "model manager is closed")
		}
		entries := m.entries
		if composite {
			entries = m.compositeEntries
		} else {
			key = spec.ID
		}
		entry := entries[key]
		if entry == nil {
			entry = &lifecycleEntry{id: spec.ID, key: key, composite: composite, spec: spec, state: StateAbsent}
			entries[key] = entry
		}
		if !composite && (entry.state == StateReady || entry.state == StateLoading) && !lifecycleSameSpec(entry.spec, spec) {
			m.mu.Unlock()
			m.dispatchEvents()
			return nil, speech.NewError(speech.CodeModelNotReady, "model has a different specification; unload it first")
		}
		// State may already be Ready or Verified while completion callbacks or
		// cleanup still run. Join that same attempt before taking any action.
		if drain && entry.state != StateUnloading && entry.load != nil {
			select {
			case <-entry.load.done:
			default:
				load := entry.load
				m.mu.Unlock()
				m.dispatchEvents()
				if err := lifecycleWaitLoad(ctx, load, true); err != nil {
					return nil, err
				}
				lease, err := m.claimLoadForContext(entry, load, ctx)
				if err != nil || lease != nil {
					return lease, err
				}
				continue
			}
		}
		switch entry.state {
		case StateReady:
			lease := m.grantLocked(entry)
			m.mu.Unlock()
			m.dispatchEvents()
			return lease, nil

		case StateLoading:
			load := entry.load
			m.mu.Unlock()
			m.dispatchEvents()
			if load == nil {
				continue
			}
			if err := lifecycleWaitLoad(ctx, load, drain); err != nil {
				return nil, err
			}
			lease, err := m.claimLoadForContext(entry, load, ctx)
			if err != nil {
				return nil, err
			}
			if lease != nil {
				return lease, nil
			}

		case StateUnloading:
			done := entry.unloadDone
			m.mu.Unlock()
			m.dispatchEvents()
			if done == nil {
				continue
			}
			select {
			case <-ctx.Done():
				return nil, lifecycleContextError(ctx.Err())
			case <-done:
			}

		default:
			load := &lifecycleLoad{done: make(chan struct{})}
			entry.load = load
			entry.spec = spec
			m.transitionLocked(entry, StateLoading, nil)
			m.mu.Unlock()
			m.dispatchEvents()
			m.startLoad(entry, load, spec)
			if err := lifecycleWaitLoad(ctx, load, drain); err != nil {
				return nil, err
			}
			lease, err := m.claimLoadForContext(entry, load, ctx)
			if err != nil {
				return nil, err
			}
			if lease != nil {
				return lease, nil
			}
		}
	}
}

func lifecycleWaitLoad(ctx context.Context, load *lifecycleLoad, drain bool) error {
	select {
	case <-ctx.Done():
		if drain {
			<-load.done
		}
		return lifecycleContextError(ctx.Err())
	case <-load.done:
		if drain && ctx.Err() != nil {
			return lifecycleContextError(ctx.Err())
		}
		return nil
	}
}

// EvictIdle unloads the least recently used unleased resident, if one exists.
// Once unloading starts, it completes synchronously even if ctx is canceled.
func (m *Manager) EvictIdle(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, lifecycleContextError(err)
	}
	m.mu.Lock()
	if err := ctx.Err(); err != nil {
		m.mu.Unlock()
		return false, lifecycleContextError(err)
	}
	if m.closed {
		m.mu.Unlock()
		return false, speech.NewError(speech.CodeCanceled, "model manager is closed")
	}
	var candidate *lifecycleEntry
	for _, entry := range m.allEntriesLocked() {
		if entry.state != StateReady || entry.refCount != 0 {
			continue
		}
		if entry.load != nil {
			select {
			case <-entry.load.done:
			default:
				continue
			}
		}
		if candidate == nil || lifecycleEvictionBefore(entry, candidate) {
			candidate = entry
		}
	}
	if candidate == nil {
		m.mu.Unlock()
		return false, nil
	}
	resident, done := m.beginUnloadLocked(candidate)
	m.mu.Unlock()
	m.dispatchEvents()
	m.finishUnload(candidate, resident, done, true)
	return true, nil
}

func lifecycleEvictionBefore(a, b *lifecycleEntry) bool {
	at, bt := a.lastUsed, b.lastUsed
	if a.loadedAt.After(at) {
		at = a.loadedAt
	}
	if b.loadedAt.After(bt) {
		bt = b.loadedAt
	}
	if !at.Equal(bt) {
		return at.Before(bt)
	}
	if a.id != b.id {
		return a.id < b.id
	}
	if a.composite != b.composite {
		return !a.composite
	}
	return a.key < b.key
}

// Unload unloads a model. It fails immediately with MODEL_NOT_READY when the
// model is loading or still has active leases; it never waits for the inference
// queue.
//
// Unloading a model that is not loaded is not an error.
func (m *Manager) Unload(ctx context.Context, modelID string) error {
	m.mu.Lock()
	entries := m.allEntriesLocked()
	for _, entry := range entries {
		if entry.id != modelID {
			continue
		}
		if entry.state == StateLoading {
			m.mu.Unlock()
			m.dispatchEvents()
			return speech.NewError(speech.CodeModelNotReady, "model %q is loading", modelID)
		}
		if entry.refCount > 0 {
			count := entry.refCount
			m.mu.Unlock()
			m.dispatchEvents()
			return speech.NewError(speech.CodeModelNotReady, "model %q still has %d active lease(s)", modelID, count)
		}
	}
	type pending struct {
		entry    *lifecycleEntry
		resident lifecycleResident
		done     chan struct{}
	}
	var pendingUnloads []pending
	var waits []chan struct{}
	for _, entry := range entries {
		if entry.id != modelID {
			continue
		}
		if entry.state == StateUnloading {
			if entry.unloadDone != nil {
				waits = append(waits, entry.unloadDone)
			}
			continue
		}
		if entry.state != StateReady {
			m.stopIdleLocked(entry)
			m.removeEntryLocked(entry)
			continue
		}
		resident, done := m.beginUnloadLocked(entry)
		pendingUnloads = append(pendingUnloads, pending{entry, resident, done})
	}
	m.mu.Unlock()
	m.dispatchEvents()
	for _, item := range pendingUnloads {
		m.finishUnload(item.entry, item.resident, item.done, true)
	}
	for _, done := range waits {
		select {
		case <-ctx.Done():
			return lifecycleContextError(ctx.Err())
		case <-done:
		}
	}
	return nil
}

func (m *Manager) allEntriesLocked() []*lifecycleEntry {
	entries := make([]*lifecycleEntry, 0, len(m.entries)+len(m.compositeEntries))
	for _, entry := range m.entries {
		entries = append(entries, entry)
	}
	for _, entry := range m.compositeEntries {
		entries = append(entries, entry)
	}
	return entries
}

func (m *Manager) removeEntryLocked(entry *lifecycleEntry) {
	entries := m.entries
	if entry.composite {
		entries = m.compositeEntries
	}
	if entries[entry.key] == entry {
		delete(entries, entry.key)
	}
}

func lifecycleRank(state ModelState) int {
	switch state {
	case StateReady:
		return 6
	case StateLoading:
		return 5
	case StateUnloading:
		return 4
	case StateFailed:
		return 3
	case StateVerified:
		return 2
	default:
		return 1
	}
}

func lifecyclePreferred(a, b *lifecycleEntry) bool {
	if lifecycleRank(a.state) != lifecycleRank(b.state) {
		return lifecycleRank(a.state) > lifecycleRank(b.state)
	}
	// Compare the most recent lifecycle timestamp, then use the stable key.
	at, bt := a.lastUsed, b.lastUsed
	if a.loadedAt.After(at) {
		at = a.loadedAt
	}
	if b.loadedAt.After(bt) {
		bt = b.loadedAt
	}
	if !at.Equal(bt) {
		return at.After(bt)
	}
	if a.composite != b.composite {
		return !a.composite
	}
	return a.key < b.key
}

func (entry *lifecycleEntry) status(refCount int) Status {
	return Status{
		ModelID:   entry.id,
		State:     entry.state,
		RefCount:  refCount,
		LoadedAt:  entry.loadedAt,
		LastUsed:  entry.lastUsed,
		LastErr:   entry.lastErr,
		Retryable: entry.retryable,
	}
}

func (m *Manager) statusesLocked() map[string]Status {
	selected := make(map[string]*lifecycleEntry)
	counts := make(map[string]int)
	for _, entry := range m.allEntriesLocked() {
		counts[entry.id] += entry.refCount
		if old := selected[entry.id]; old == nil || lifecyclePreferred(entry, old) {
			selected[entry.id] = entry
		}
	}
	out := make(map[string]Status, len(selected))
	for id, entry := range selected {
		out[id] = entry.status(counts[id])
	}
	return out
}

// Status returns the state of one model. An unknown model id reports
// StateAbsent.
func (m *Manager) Status(modelID string) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	selected := m.entries[modelID]
	count := 0
	if selected != nil {
		count = selected.refCount
	}
	for _, entry := range m.compositeEntries {
		if entry.id != modelID {
			continue
		}
		count += entry.refCount
		if selected == nil || lifecyclePreferred(entry, selected) {
			selected = entry
		}
	}
	if selected == nil {
		return Status{ModelID: modelID, State: StateAbsent}
	}
	return selected.status(count)
}

// Models returns one aggregated state per model ID, ordered by ID.
func (m *Manager) Models() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	statuses := m.statusesLocked()
	out := make([]Status, 0, len(statuses))
	for _, status := range statuses {
		out = append(out, status)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModelID < out[j].ModelID })
	return out
}

// Close stops the idle timers and unloads every model. It fails with
// MODEL_NOT_READY when a model still has active leases; nothing is unloaded
// in that case.
//
// Close is idempotent.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	for _, entry := range m.allEntriesLocked() {
		if entry.refCount > 0 {
			refCount := entry.refCount
			m.mu.Unlock()
			return speech.NewError(speech.CodeModelNotReady,
				"model %q still has %d active lease(s)", entry.id, refCount)
		}
	}
	m.closed = true
	m.cancelLoad()

	var loads []*lifecycleLoad
	var waits []chan struct{}
	type lifecyclePending struct {
		entry    *lifecycleEntry
		resident lifecycleResident
		done     chan struct{}
	}
	var pendings []lifecyclePending
	for _, entry := range m.allEntriesLocked() {
		switch entry.state {
		case StateLoading:
			if entry.load != nil {
				loads = append(loads, entry.load)
			}
		case StateUnloading:
			if entry.unloadDone != nil {
				waits = append(waits, entry.unloadDone)
			}
		default:
			resident, done := m.beginUnloadLocked(entry)
			pendings = append(pendings, lifecyclePending{entry: entry, resident: resident, done: done})
		}
	}
	m.mu.Unlock()
	m.dispatchEvents()

	// Loads that were in flight release their model themselves because the
	// manager is closed.
	for _, load := range loads {
		select {
		case <-load.done:
		case <-time.After(lifecycleLoadShutdownGrace):
		}
	}
	for _, done := range waits {
		<-done
	}
	for _, pending := range pendings {
		m.finishUnload(pending.entry, pending.resident, pending.done, true)
	}
	m.watchers.Wait()
	return nil
}

// grantLocked raises the reference count of the model and returns a lease
// for it. The caller holds the manager lock.
func (m *Manager) grantLocked(entry *lifecycleEntry) *Lease {
	m.stopIdleLocked(entry)
	entry.refCount++
	return &Lease{mgr: m, entry: entry, spec: entry.spec, closer: entry.resident.closer}
}

// claimLoad turns the result of a finished load into a lease. It returns a
// nil lease and a nil error when the model was unloaded in the meantime and
// the caller has to try again.
func (m *Manager) claimLoadForContext(entry *lifecycleEntry, load *lifecycleLoad, ctx context.Context) (*Lease, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return nil, lifecycleContextError(ctx.Err())
	}
	if load.err != nil {
		return nil, load.err
	}
	if entry.state != StateReady || entry.gen != load.gen {
		return nil, nil
	}
	return m.grantLocked(entry), nil
}

// releaseLease gives the reference of a released lease back to the manager.
func (m *Manager) releaseLease(entry *lifecycleEntry) {
	m.mu.Lock()
	if entry.refCount > 0 {
		entry.refCount--
	}
	if entry.refCount == 0 {
		entry.lastUsed = m.clk.Now()
		m.armIdleLocked(entry)
	}
	m.mu.Unlock()
}

// startLoad runs one load attempt in its own goroutine. The attempt is not
// bound to the context of a single caller: it is bound to the lifetime of
// the manager and to the load timeout.
func (m *Manager) startLoad(entry *lifecycleEntry, load *lifecycleLoad, spec speech.ModelSpec) {
	go func() {
		ctx, cancel := context.WithTimeout(m.loadCtx, m.loadTimeout)
		defer cancel()

		var resident lifecycleResident
		var err error
		if m.loadGuard != nil {
			resident.release, err = m.loadGuard(ctx, lifecycleCloneSpec(spec))
			if err != nil {
				resident.release = nil // A failing guard owns its partial resources.
			}
		}
		run := func(ctx context.Context) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if m.loader == nil {
				return speech.NewError(speech.CodeInvalidArgument, "no model loader is configured")
			}
			closer, err := m.loader(ctx, lifecycleCloneSpec(spec))
			if err != nil {
				return err
			}
			if m.runLoad != nil && ctx.Err() != nil {
				if closer != nil {
					return errors.Join(lifecycleContextError(ctx.Err()), closer.Close())
				}
				return ctx.Err()
			}
			resident.closer = closer
			return nil
		}
		if err == nil {
			if m.runLoad == nil {
				err = run(ctx)
			} else {
				err = m.runLoad(ctx, run)
			}
		}
		if err != nil {
			// A dispatcher may report cancellation after a successful run.
			if resident.closer != nil {
				err = errors.Join(lifecycleWrapLoadError(err), resident.closer.Close())
			}
			if resident.release != nil {
				resident.release()
			}
		}
		loadErr := lifecycleWrapLoadError(err)

		m.mu.Lock()
		var unloadDone chan struct{}
		if err != nil {
			load.err = loadErr
			entry.lastErr = loadErr
			entry.retryable = lifecycleRetryable(loadErr)
			m.transitionLocked(entry, StateFailed, loadErr)
			fallback := StateVerified
			if m.verify != nil {
				if verifyErr := m.verify(lifecycleCloneSpec(spec)); verifyErr != nil {
					fallback = StateAbsent
				}
			}
			m.transitionLocked(entry, fallback, nil)
		} else {
			entry.gen++
			load.gen = entry.gen
			entry.resident = resident
			entry.loadedAt = m.clk.Now()
			entry.lastErr = nil
			entry.retryable = false
			m.transitionLocked(entry, StateReady, nil)
		}
		if m.closed {
			if entry.state == StateReady {
				resident, unloadDone = m.beginUnloadLocked(entry)
			} else {
				m.removeEntryLocked(entry)
			}
		}
		m.mu.Unlock()
		m.dispatchEvents()
		if unloadDone != nil {
			m.finishUnload(entry, resident, unloadDone, true)
		}
		close(load.done)
	}()
}

func lifecycleCloneSpec(spec speech.ModelSpec) speech.ModelSpec {
	spec.Options = maps.Clone(spec.Options)
	return spec
}

func lifecycleSameSpec(a, b speech.ModelSpec) bool {
	return a.ID == b.ID && a.Version == b.Version && a.Path == b.Path && maps.Equal(a.Options, b.Options)
}

// beginUnloadLocked moves the entry to StateUnloading and takes over the
// model. The caller must pass it to finishUnload outside the manager lock.
// The returned channel is closed when the unload completes.
func (m *Manager) beginUnloadLocked(entry *lifecycleEntry) (lifecycleResident, chan struct{}) {
	done := make(chan struct{})
	entry.unloadDone = done
	m.stopIdleLocked(entry)
	if entry.state == StateReady {
		m.transitionLocked(entry, StateUnloading, nil)
		resident := entry.resident
		entry.resident = lifecycleResident{}
		return resident, done
	}
	return lifecycleResident{}, done
}

// finishUnload closes the model and settles the state of the entry. When
// reclaim is true the entry is dropped, otherwise it stays in StateVerified
// until the next idle period expires.
//
// A failing Close does not fail the unload: the model is gone either way. The
// error is not dropped though, it is reported as the error of the
// UNLOADING -> VERIFIED transition so that OnEvent consumers can log it.
func (m *Manager) finishUnload(entry *lifecycleEntry, resident lifecycleResident, done chan struct{}, reclaim bool) {
	var closeErr error
	if resident.closer != nil {
		closeErr = resident.closer.Close()
	}
	if resident.release != nil {
		resident.release()
	}
	m.mu.Lock()
	if entry.state == StateUnloading {
		m.transitionLocked(entry, StateVerified, lifecycleWrapUnloadError(closeErr))
	}
	if reclaim {
		m.removeEntryLocked(entry)
	} else {
		m.armIdleLocked(entry)
	}
	close(done)
	m.mu.Unlock()
	m.dispatchEvents()
}

// onIdleFire arbitrates between an expired idle timer and a lease that was
// taken while the timer was firing. The decision is taken under the manager
// lock, so a model is never unloaded while it is rented.
func (m *Manager) onIdleFire(entry *lifecycleEntry, gen uint64) {
	m.mu.Lock()
	entries := m.entries
	if entry.composite {
		entries = m.compositeEntries
	}
	if entries[entry.key] != entry || entry.idleGen != gen || m.closed {
		m.mu.Unlock()
		return
	}
	if entry.refCount > 0 {
		// A lease was taken while the timer was firing: give up the unload
		// and re-time it from the last release.
		remaining := entry.lastUsed.Add(m.idleTimeout).Sub(m.clk.Now())
		if remaining <= 0 {
			remaining = m.idleTimeout
		}
		m.armIdleAfterLocked(entry, remaining)
		m.mu.Unlock()
		return
	}
	switch entry.state {
	case StateReady:
		resident, done := m.beginUnloadLocked(entry)
		m.mu.Unlock()
		m.dispatchEvents()
		m.finishUnload(entry, resident, done, false)
	case StateUnloading:
		done := entry.unloadDone
		m.mu.Unlock()
		if done != nil {
			<-done
		}
	default:
		// The model is not loaded any more: drop the entry.
		m.removeEntryLocked(entry)
		m.mu.Unlock()
	}
}

// armIdleLocked arms the idle timer of the entry with the idle timeout.
func (m *Manager) armIdleLocked(entry *lifecycleEntry) {
	m.armIdleAfterLocked(entry, m.idleTimeout)
}

// armIdleAfterLocked arms the idle timer of the entry. The timer fires in
// its own goroutine that always has an exit path.
func (m *Manager) armIdleAfterLocked(entry *lifecycleEntry, d time.Duration) {
	if m.idleTimeout <= 0 || m.closed {
		return
	}
	m.stopIdleLocked(entry)
	timer := m.clk.NewTimer(d)
	entry.idleTimer = timer
	entry.idleGen++
	gen := entry.idleGen
	stop := make(chan struct{})
	entry.idleStop = stop
	m.watchers.Add(1)
	go func() {
		defer m.watchers.Done()
		select {
		case <-timer.C():
			m.onIdleFire(entry, gen)
		case <-stop:
		}
	}()
}

// stopIdleLocked stops the idle timer of the entry and releases its
// goroutine.
func (m *Manager) stopIdleLocked(entry *lifecycleEntry) {
	if entry.idleTimer != nil {
		entry.idleTimer.Stop()
		entry.idleTimer = nil
	}
	if entry.idleStop != nil {
		close(entry.idleStop)
		entry.idleStop = nil
	}
}

// transitionLocked moves the entry to a new state and records the
// transition. The caller holds the manager lock.
func (m *Manager) transitionLocked(entry *lifecycleEntry, to ModelState, err error) {
	from := entry.state
	if from == to {
		return
	}
	entry.state = to
	if m.onEvent == nil {
		return
	}
	m.eventMu.Lock()
	m.events = append(m.events, lifecycleEvent{modelID: entry.id, from: from, to: to, err: err})
	m.eventMu.Unlock()
}

// dispatchEvents reports the recorded transitions to the OnEvent callback.
// It is called without the manager lock so that the callback may read the
// state of the manager.
func (m *Manager) dispatchEvents() {
	m.eventMu.Lock()
	events := m.events
	m.events = nil
	callback := m.onEvent
	m.eventMu.Unlock()
	if callback == nil {
		return
	}
	for _, event := range events {
		callback(event.modelID, event.from, event.to, event.err)
	}
}

// lifecycleContextError maps a context error to a typed error.
func lifecycleContextError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return speech.WrapError(speech.CodeDeadlineExceeded, err, "model operation timed out")
	case errors.Is(err, context.Canceled):
		return speech.WrapError(speech.CodeCanceled, err, "model operation canceled")
	default:
		return speech.WrapError(speech.CodeInternal, err, "model operation failed")
	}
}

// lifecycleWrapLoadError maps a loader error to a typed error. A typed error
// of the loader is passed through unchanged so that every waiter of a failed
// load receives the very same error value.
func lifecycleWrapLoadError(err error) error {
	if err == nil {
		return nil
	}
	var typed *speech.Error
	if errors.As(err, &typed) {
		return err
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return speech.WrapError(speech.CodeDeadlineExceeded, err, "model load timed out")
	}
	if errors.Is(err, context.Canceled) {
		return speech.WrapError(speech.CodeCanceled, err, "model load canceled")
	}
	return speech.WrapError(speech.CodeInternal, err, "model load failed")
}

// lifecycleWrapUnloadError maps the error of a failed model Close to a typed
// error. It is only reported through OnEvent: an unload that could not free
// the model is still an unload.
func lifecycleWrapUnloadError(err error) error {
	if err == nil {
		return nil
	}
	var typed *speech.Error
	if errors.As(err, &typed) {
		return err
	}
	return speech.WrapError(speech.CodeInternal, err, "model unload failed")
}

// lifecycleRetryable reports whether a failed load may be retried. A load
// that ran into a timeout or a cancellation may be retried, and so may a
// load that failed with a retryable error of the loader.
func lifecycleRetryable(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var typed *speech.Error
	if errors.As(err, &typed) {
		return typed.Retryable
	}
	return false
}
