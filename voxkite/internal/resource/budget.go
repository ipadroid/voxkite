package resource

import (
	"math"
	"sync"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Category is a budget accounting category.
//
// The categories describe where the reserved bytes live. They are part of
// the accounting contract of the design document and are stable.
type Category int

const (
	// CategoryRing counts the bytes of the audio that a session has copied
	// but not committed yet: the session ring and the ingress copy.
	CategoryRing Category = iota
	// CategoryPending counts the bytes of the segments that are queued but
	// not decoded yet.
	CategoryPending
	// CategoryInFlight counts the bytes of the audio that is being decoded.
	CategoryInFlight
	// CategoryProviderCopy counts the bytes of the copies a provider makes
	// on its own while decoding.
	CategoryProviderCopy
)

// String returns the stable name of the category. It returns "unknown" for a
// category that is not defined.
func (c Category) String() string {
	switch c {
	case CategoryRing:
		return "ring"
	case CategoryPending:
		return "pending"
	case CategoryInFlight:
		return "in_flight"
	case CategoryProviderCopy:
		return "provider_copy"
	default:
		return "unknown"
	}
}

// valid reports whether c is one of the defined categories.
func (c Category) valid() bool {
	return c >= CategoryRing && c <= CategoryProviderCopy
}

// Bounds of the provider copy factor.
const (
	// minProviderCopyFactor is the smallest accepted copy factor. A factor
	// of 1.0 means that the provider makes no extra copy.
	minProviderCopyFactor = 1.0
	// maxProviderCopyFactor is the largest accepted copy factor.
	maxProviderCopyFactor = 8.0
)

// maxTrackedSessions bounds the number of session budgets a budget keeps
// track of. Released sessions are evicted first, so the table cannot grow
// without bound on a long lived process.
const maxTrackedSessions = 1024

// Options configures a Budget.
type Options struct {
	// TotalBytes is the global audio budget in bytes. It must be positive.
	TotalBytes int64
	// MaxSessionBytes is the audio budget of a single session in bytes. It
	// must be positive and must not exceed TotalBytes.
	MaxSessionBytes int64
	// ProviderCopyFactor is the number of internal copies a provider makes
	// on top of the audio it decodes. It must be between 1.0 and 8.0.
	ProviderCopyFactor float64
}

// validate checks the options and returns the reason of the rejection.
func (o Options) validate() error {
	switch {
	case o.TotalBytes <= 0:
		return speech.NewError(speech.CodeInvalidArgument,
			"resource: total bytes must be positive, got %d", o.TotalBytes)
	case o.MaxSessionBytes <= 0:
		return speech.NewError(speech.CodeInvalidArgument,
			"resource: max session bytes must be positive, got %d", o.MaxSessionBytes)
	case o.MaxSessionBytes > o.TotalBytes:
		return speech.NewError(speech.CodeInvalidArgument,
			"resource: max session bytes %d must not exceed the total bytes %d",
			o.MaxSessionBytes, o.TotalBytes)
	case math.IsNaN(o.ProviderCopyFactor):
		return speech.NewError(speech.CodeInvalidArgument,
			"resource: provider copy factor must be a number")
	case o.ProviderCopyFactor < minProviderCopyFactor:
		return speech.NewError(speech.CodeInvalidArgument,
			"resource: provider copy factor %g must be at least %g",
			o.ProviderCopyFactor, minProviderCopyFactor)
	case o.ProviderCopyFactor > maxProviderCopyFactor:
		return speech.NewError(speech.CodeInvalidArgument,
			"resource: provider copy factor %g must not exceed %g",
			o.ProviderCopyFactor, maxProviderCopyFactor)
	}
	return nil
}

// Budget is the global audio budget.
//
// Every method is safe for concurrent use. A single mutex covers the global
// level and the session level, so a reservation that passes the session cap
// still observes the global cap at the moment it commits.
//
// A Budget must be closed with Close when it is not needed any more. A
// closed budget refuses new reservations but still releases the leases it
// handed out.
type Budget struct {
	mu sync.Mutex

	totalBytes      int64
	maxSessionBytes int64
	copyFactor      float64

	// usedBytes is the sum of the bytes of every active lease.
	usedBytes int64
	// globalBytes is the part of usedBytes that belongs to no session.
	globalBytes int64
	// uncappedBytes is the part of usedBytes that belongs to a session but
	// is outside the per-session cap: in-flight and provider-copy bytes.
	uncappedBytes int64
	// byCategory holds the bytes of every active lease per category.
	byCategory map[Category]int64
	// bySession holds the bytes of every active lease per session.
	bySession map[string]int64

	sessions        map[string]*SessionBudget
	leasesBySession map[string]int64

	activeLeases int64
	rejected     int64
	closed       bool
}

// NewBudget validates opts and returns a budget.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when the
// options are not usable.
func NewBudget(opts Options) (*Budget, error) {
	if err := opts.validate(); err != nil {
		return nil, err
	}
	return &Budget{
		totalBytes:      opts.TotalBytes,
		maxSessionBytes: opts.MaxSessionBytes,
		copyFactor:      opts.ProviderCopyFactor,
		byCategory:      make(map[Category]int64),
		bySession:       make(map[string]int64),
		sessions:        make(map[string]*SessionBudget),
		leasesBySession: make(map[string]int64),
	}, nil
}

// Reserve reserves bytes on the global budget without attributing them to a
// session. The returned lease releases the bytes when it is released.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when bytes
// is not positive or cat is not a defined category, speech.CodeUnavailable
// when the budget is closed and speech.CodeResourceExhausted when the
// reservation does not fit in the global budget.
func (b *Budget) Reserve(bytes int64, cat Category) (speech.BufferLease, error) {
	if bytes <= 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"resource: reservation size must be positive, got %d", bytes)
	}
	if !cat.valid() {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"resource: unknown budget category %d", int(cat))
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		b.rejected++
		return nil, speech.NewError(speech.CodeUnavailable, "resource: budget is closed")
	}
	if bytes > b.totalBytes {
		b.rejected++
		return nil, speech.NewError(speech.CodeResourceExhausted,
			"resource: reservation of %d bytes exceeds the global budget of %d bytes",
			bytes, b.totalBytes)
	}
	if b.usedBytes+bytes > b.totalBytes {
		b.rejected++
		return nil, speech.NewError(speech.CodeResourceExhausted,
			"resource: global audio budget exhausted: %d + %d > %d bytes",
			b.usedBytes, bytes, b.totalBytes)
	}

	b.usedBytes += bytes
	b.globalBytes += bytes
	b.byCategory[cat] += bytes
	b.activeLeases++
	return &lease{
		budget: b,
		bytes:  bytes,
		parts:  []reservationPart{{cat: cat, bytes: bytes}},
	}, nil
}

// Session returns the budget of the session with the given id. The same id
// always returns the same instance.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when the id
// is empty.
func (b *Budget) Session(id string) (*SessionBudget, error) {
	if id == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"resource: session id must not be empty")
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if s, ok := b.sessions[id]; ok {
		return s, nil
	}
	b.evictReleasedLocked()
	s := &SessionBudget{budget: b, id: id}
	b.sessions[id] = s
	return s, nil
}

// evictReleasedLocked drops released sessions when the table is full. A
// released session holds no lease, so dropping it cannot leak bytes.
func (b *Budget) evictReleasedLocked() {
	for len(b.sessions) >= maxTrackedSessions {
		evicted := false
		for id, s := range b.sessions {
			if s.released {
				delete(b.sessions, id)
				evicted = true
				break
			}
		}
		if !evicted {
			return
		}
	}
}

// GlobalUtilization returns the fraction of the global audio budget in use.
// It includes every active reservation.
func (b *Budget) GlobalUtilization() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return float64(b.usedBytes) / float64(b.totalBytes)
}

// Snapshot returns a consistent view of the budget. Every field is read
// under the same lock, so the returned snapshot is always self consistent,
// even while reservations and releases happen concurrently.
func (b *Budget) Snapshot() Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()

	byCategory := make(map[Category]int64, len(b.byCategory))
	for cat, bytes := range b.byCategory {
		byCategory[cat] = bytes
	}
	bySession := make(map[string]int64, len(b.bySession))
	for id, bytes := range b.bySession {
		bySession[id] = bytes
	}
	return Snapshot{
		TotalBytes:    b.totalBytes,
		UsedBytes:     b.usedBytes,
		FreeBytes:     b.totalBytes - b.usedBytes,
		ByCategory:    byCategory,
		BySession:     bySession,
		UncappedBytes: b.uncappedBytes,
		GlobalBytes:   b.globalBytes,
		ActiveLeases:  b.activeLeases,
		Rejected:      b.rejected,
	}
}

// Close closes the budget.
//
// It returns a *speech.Error carrying speech.CodeResourceExhausted while
// leases are still active; the budget stays usable in that case. Once the
// budget is closed every reservation is refused with a *speech.Error
// carrying speech.CodeUnavailable, but the leases that were handed out can
// still be released.
//
// Close is idempotent.
func (b *Budget) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return nil
	}
	if b.activeLeases > 0 {
		return speech.NewError(speech.CodeResourceExhausted,
			"resource: budget still holds %d active leases", b.activeLeases)
	}
	b.closed = true
	return nil
}

// releaseLease returns the bytes of a lease to the budget.
func (b *Budget) releaseLease(l *lease) {
	b.mu.Lock()

	for _, p := range l.parts {
		b.usedBytes -= p.bytes
		b.byCategory[p.cat] -= p.bytes
		if b.byCategory[p.cat] == 0 {
			delete(b.byCategory, p.cat)
		}
	}
	if l.session != "" {
		b.leasesBySession[l.session]--
		if b.leasesBySession[l.session] == 0 {
			delete(b.leasesBySession, l.session)
		}
	}
	switch {
	case l.uncapped:
		b.uncappedBytes -= l.bytes
	case l.session != "":
		b.bySession[l.session] -= l.bytes
		if b.bySession[l.session] == 0 {
			delete(b.bySession, l.session)
		}
	default:
		b.globalBytes -= l.bytes
	}
	b.activeLeases--
	var drained func()
	if l.session != "" && b.leasesBySession[l.session] == 0 {
		if session := b.sessions[l.session]; session != nil {
			drained = session.drained
			session.drained = nil
		}
	}
	b.mu.Unlock()
	if drained != nil {
		drained()
	}
}

// SessionBudget is the audio budget of a single session.
//
// It is obtained from Budget.Session. All its methods are safe for
// concurrent use.
type SessionBudget struct {
	budget *Budget
	id     string
	// released is guarded by the mutex of the budget.
	released bool
	drained  func()
}

// WhenDrained calls f once all current session leases have returned.
// The callback runs outside the budget lock and may run synchronously.
func (s *SessionBudget) WhenDrained(f func()) {
	b := s.budget
	b.mu.Lock()
	if b.leasesBySession[s.id] == 0 {
		b.mu.Unlock()
		f()
		return
	}
	s.drained = f
	b.mu.Unlock()
}

// ID returns the id of the session.
func (s *SessionBudget) ID() string {
	return s.id
}

// Reserve reserves bytes for the session.
//
// The session cap and the global cap are checked and committed under the
// same lock, so the reservation is atomic and can never oversell the global
// budget.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when bytes
// is not positive or cat is not a defined category,
// speech.CodeUnavailable when the budget is closed, speech.CodeCanceled
// when the session has been released, speech.CodeBackpressure when the
// session cap would be exceeded and speech.CodeResourceExhausted when the
// global budget would be exceeded or the request is larger than the whole
// global budget.
//
// A rejected reservation reserves nothing.
func (s *SessionBudget) Reserve(bytes int64, cat Category) (speech.BufferLease, error) {
	if bytes <= 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"resource: reservation size must be positive, got %d", bytes)
	}
	if !cat.valid() {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"resource: unknown budget category %d", int(cat))
	}

	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := b.checkSessionStateLocked(s); err != nil {
		return nil, err
	}
	return b.commitSessionLocked(s, bytes, []reservationPart{{cat: cat, bytes: bytes}})
}

// ReserveInFlight reserves the bytes of one decoding and the copy the
// provider makes on its own.
//
// bytes are accounted as CategoryInFlight and ceil(bytes *
// ProviderCopyFactor) as CategoryProviderCopy: the factor is the number of
// copies the provider makes of its input (1.0 = one copy). The lease covers
// both parts and its Bytes() is their sum.
//
// Unlike Reserve, this reservation is checked against the global budget
// only. The per-session cap of the design covers the ring, the ingress copy
// and the pending segments; a session that sits at its cap must still be
// able to decode what it has already admitted. With a single heavy slot at
// most one decoding is in flight at any time, so the global budget bounds
// these bytes.
//
// It returns the same errors as Reserve, except that a per-session cap can
// never reject it.
func (s *SessionBudget) ReserveInFlight(bytes int64) (speech.BufferLease, error) {
	if bytes <= 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"resource: reservation size must be positive, got %d", bytes)
	}

	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()

	if err := b.checkSessionStateLocked(s); err != nil {
		return nil, err
	}
	providerBytes := providerCopyBytes(bytes, b.copyFactor)
	total := bytes + providerBytes
	if total > b.totalBytes || b.usedBytes+total > b.totalBytes {
		b.rejected++
		return nil, speech.NewError(speech.CodeResourceExhausted,
			"resource: in-flight reservation of %d + %d bytes exceeds the global budget: %d of %d bytes used",
			bytes, providerBytes, b.usedBytes, b.totalBytes)
	}

	parts := []reservationPart{{cat: CategoryInFlight, bytes: bytes}}
	if providerBytes > 0 {
		parts = append(parts, reservationPart{cat: CategoryProviderCopy, bytes: providerBytes})
	}
	b.usedBytes += total
	for _, p := range parts {
		b.byCategory[p.cat] += p.bytes
	}
	b.uncappedBytes += total
	b.leasesBySession[s.id]++
	b.activeLeases++
	return &lease{
		budget:   b,
		bytes:    total,
		session:  s.id,
		parts:    parts,
		uncapped: true,
	}, nil
}

// providerCopyBytes returns the number of bytes a provider copies for the
// given input size: ceil(bytes * factor). The factor is the number of
// copies the provider makes of its input.
func providerCopyBytes(bytes int64, factor float64) int64 {
	return int64(math.Ceil(float64(bytes) * factor))
}

// AudioBudget returns a view of the budget that satisfies
// speech.AudioBudget. Reservations made through it are global (no session)
// and are accounted as CategoryPending.
func (b *Budget) AudioBudget() speech.AudioBudget {
	return pendingBudget{budget: b}
}

// pendingBudget is the speech.AudioBudget view of a Budget.
type pendingBudget struct {
	budget *Budget
}

var _ speech.AudioBudget = pendingBudget{}

func (p pendingBudget) Reserve(bytes int64) (speech.BufferLease, error) {
	return p.budget.Reserve(bytes, CategoryPending)
}

// checkSessionStateLocked reports whether the budget or the session refuses
// a reservation. The caller holds the mutex of the budget.
func (b *Budget) checkSessionStateLocked(s *SessionBudget) error {
	if b.closed {
		b.rejected++
		return speech.NewError(speech.CodeUnavailable, "resource: budget is closed")
	}
	if s.released {
		b.rejected++
		return speech.NewError(speech.CodeCanceled,
			"resource: session %q has been released", s.id)
	}
	return nil
}

// commitSessionLocked checks the caps and commits a session reservation of
// total bytes. The caller holds the mutex of the budget and has already
// checked the state of the budget and of the session.
func (b *Budget) commitSessionLocked(s *SessionBudget, total int64, parts []reservationPart) (speech.BufferLease, error) {
	if total > b.totalBytes {
		b.rejected++
		return nil, speech.NewError(speech.CodeResourceExhausted,
			"resource: reservation of %d bytes exceeds the global budget of %d bytes",
			total, b.totalBytes)
	}
	sessionUsed := b.bySession[s.id]
	if sessionUsed+total > b.maxSessionBytes {
		b.rejected++
		return nil, speech.NewError(speech.CodeBackpressure,
			"resource: session %q exceeds its audio budget: %d + %d > %d bytes",
			s.id, sessionUsed, total, b.maxSessionBytes)
	}
	if b.usedBytes+total > b.totalBytes {
		b.rejected++
		return nil, speech.NewError(speech.CodeResourceExhausted,
			"resource: global audio budget exhausted: %d + %d > %d bytes",
			b.usedBytes, total, b.totalBytes)
	}

	b.usedBytes += total
	for _, p := range parts {
		b.byCategory[p.cat] += p.bytes
	}
	b.bySession[s.id] = sessionUsed + total
	b.leasesBySession[s.id]++
	b.activeLeases++
	return &lease{
		budget:  b,
		bytes:   total,
		session: s.id,
		parts:   parts,
	}, nil
}

// Used returns the number of bytes the session holds against its cap.
// In-flight and provider-copy bytes are not included.
func (s *SessionBudget) Used() int64 {
	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bySession[s.id]
}

// GlobalUtilization returns the fraction of the global audio budget in use.
// It includes all reservations, even after this session is released.
func (s *SessionBudget) GlobalUtilization() float64 {
	return s.budget.GlobalUtilization()
}

// Release marks the session as finished and stops the tracking of its
// bytes.
//
// It returns a *speech.Error carrying speech.CodeResourceExhausted while
// the session still holds leases; the session stays usable in that case.
// After a successful release every reservation of the session is refused
// with a *speech.Error carrying speech.CodeCanceled.
//
// Release is idempotent.
func (s *SessionBudget) Release() error {
	b := s.budget
	b.mu.Lock()
	defer b.mu.Unlock()

	if s.released {
		return nil
	}
	if n := b.leasesBySession[s.id]; n > 0 {
		return speech.NewError(speech.CodeResourceExhausted,
			"resource: session %q still holds %d leases", s.id, n)
	}
	s.released = true
	return nil
}

// Snapshot is a consistent view of a budget.
type Snapshot struct {
	// TotalBytes is the global budget in bytes.
	TotalBytes int64
	// UsedBytes is the number of bytes held by the active leases.
	UsedBytes int64
	// FreeBytes is the number of bytes that can still be reserved.
	FreeBytes int64
	// ByCategory holds the reserved bytes per category.
	ByCategory map[Category]int64
	// BySession holds the bytes counted against each session's cap. It does
	// not hold the reservations that belong to no session, nor in-flight
	// and provider-copy bytes.
	BySession map[string]int64
	// UncappedBytes holds in-flight and provider-copy bytes. They belong to
	// a session but are outside the per-session cap.
	UncappedBytes int64
	// GlobalBytes holds the reservations that belong to no session.
	GlobalBytes int64
	// ActiveLeases is the number of leases that were not released yet.
	ActiveLeases int64
	// Rejected counts the reservations that were refused because the
	// budget was exhausted, because a cap was reached, because the budget
	// was closed or because the session had been released. An invalid
	// argument is a caller error and is not counted.
	Rejected int64
}
