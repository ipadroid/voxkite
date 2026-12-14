package resource

import (
	"errors"
	"math"
	"math/rand"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// testTotalBytes is the Eco global audio budget (32 MiB).
	testTotalBytes int64 = 33554432
	// testSessionBytes is the Eco per-session cap: ring 1,920,000 + ingress
	// copy 960,000 + 2 pending segments of 960,000.
	testSessionBytes int64 = 4800000
)

func testOptions() Options {
	return Options{
		TotalBytes:         testTotalBytes,
		MaxSessionBytes:    testSessionBytes,
		ProviderCopyFactor: 1.0,
	}
}

func mustBudget(t *testing.T, opts Options) *Budget {
	t.Helper()
	b, err := NewBudget(opts)
	if err != nil {
		t.Fatalf("NewBudget: unexpected error: %v", err)
	}
	return b
}

func errCode(t *testing.T, err error) speech.Code {
	t.Helper()
	if err == nil {
		t.Fatalf("expected an error, got nil")
	}
	var e *speech.Error
	if !errors.As(err, &e) {
		t.Fatalf("expected a *speech.Error, got %T: %v", err, err)
	}
	return e.Code
}

func sumCategories(m map[Category]int64) int64 {
	var total int64
	for _, v := range m {
		total += v
	}
	return total
}

func sumSessions(m map[string]int64) int64 {
	var total int64
	for _, v := range m {
		total += v
	}
	return total
}

// assertConsistent checks the accounting invariants on a snapshot.
func assertConsistent(t *testing.T, b *Budget, snap Snapshot) {
	t.Helper()
	if snap.UsedBytes != sumCategories(snap.ByCategory) {
		t.Fatalf("UsedBytes %d != sum(ByCategory) %d", snap.UsedBytes, sumCategories(snap.ByCategory))
	}
	if snap.UsedBytes != sumSessions(snap.BySession)+snap.UncappedBytes+snap.GlobalBytes {
		t.Fatalf("UsedBytes %d != sum(BySession) %d + uncapped %d + global %d",
			snap.UsedBytes, sumSessions(snap.BySession), snap.UncappedBytes, snap.GlobalBytes)
	}
	if snap.FreeBytes != snap.TotalBytes-snap.UsedBytes {
		t.Fatalf("FreeBytes %d != TotalBytes %d - UsedBytes %d",
			snap.FreeBytes, snap.TotalBytes, snap.UsedBytes)
	}
	if snap.UsedBytes < 0 || snap.UsedBytes > snap.TotalBytes {
		t.Fatalf("UsedBytes %d out of range [0, %d]", snap.UsedBytes, snap.TotalBytes)
	}
}

func TestNewBudgetValidation(t *testing.T) {
	cases := []struct {
		name string
		opts Options
	}{
		{"zero total", Options{TotalBytes: 0, MaxSessionBytes: 10, ProviderCopyFactor: 1}},
		{"negative total", Options{TotalBytes: -1, MaxSessionBytes: 10, ProviderCopyFactor: 1}},
		{"zero session", Options{TotalBytes: 100, MaxSessionBytes: 0, ProviderCopyFactor: 1}},
		{"negative session", Options{TotalBytes: 100, MaxSessionBytes: -5, ProviderCopyFactor: 1}},
		{"session above total", Options{TotalBytes: 100, MaxSessionBytes: 101, ProviderCopyFactor: 1}},
		{"factor below one", Options{TotalBytes: 100, MaxSessionBytes: 100, ProviderCopyFactor: 0.999}},
		{"zero factor", Options{TotalBytes: 100, MaxSessionBytes: 100, ProviderCopyFactor: 0}},
		{"factor above eight", Options{TotalBytes: 100, MaxSessionBytes: 100, ProviderCopyFactor: 8.001}},
		{"factor NaN", Options{TotalBytes: 100, MaxSessionBytes: 100, ProviderCopyFactor: math.NaN()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b, err := NewBudget(tc.opts)
			if err == nil {
				t.Fatalf("NewBudget(%+v): expected an error, got budget %v", tc.opts, b)
			}
			if code := errCode(t, err); code != speech.CodeInvalidArgument {
				t.Fatalf("code = %s, want %s", code, speech.CodeInvalidArgument)
			}
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatalf("errors.Is(err, speech.ErrInvalidArgument) = false")
			}
		})
	}
}

func TestNewBudgetAcceptsValidOptions(t *testing.T) {
	cases := []Options{
		{TotalBytes: 1, MaxSessionBytes: 1, ProviderCopyFactor: 1},
		{TotalBytes: 100, MaxSessionBytes: 100, ProviderCopyFactor: 1},
		{TotalBytes: 100, MaxSessionBytes: 100, ProviderCopyFactor: 8},
		{TotalBytes: 100, MaxSessionBytes: 50, ProviderCopyFactor: 1.5},
	}
	for _, opts := range cases {
		b, err := NewBudget(opts)
		if err != nil {
			t.Fatalf("NewBudget(%+v): unexpected error: %v", opts, err)
		}
		if b == nil {
			t.Fatalf("NewBudget(%+v): returned a nil budget", opts)
		}
	}
}

func TestBudgetReserveAndRelease(t *testing.T) {
	b := mustBudget(t, testOptions())

	lease, err := b.Reserve(1024, CategoryRing)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if lease.Bytes() != 1024 {
		t.Fatalf("lease.Bytes() = %d, want 1024", lease.Bytes())
	}
	snap := b.Snapshot()
	if snap.UsedBytes != 1024 {
		t.Fatalf("UsedBytes = %d, want 1024", snap.UsedBytes)
	}
	if snap.ByCategory[CategoryRing] != 1024 {
		t.Fatalf("ByCategory[ring] = %d, want 1024", snap.ByCategory[CategoryRing])
	}
	if snap.ActiveLeases != 1 {
		t.Fatalf("ActiveLeases = %d, want 1", snap.ActiveLeases)
	}
	if len(snap.BySession) != 0 {
		t.Fatalf("BySession = %v, want empty for a global reservation", snap.BySession)
	}
	assertConsistent(t, b, snap)

	lease.Release()
	snap = b.Snapshot()
	if snap.UsedBytes != 0 {
		t.Fatalf("UsedBytes after release = %d, want 0", snap.UsedBytes)
	}
	if snap.ActiveLeases != 0 {
		t.Fatalf("ActiveLeases after release = %d, want 0", snap.ActiveLeases)
	}
	assertConsistent(t, b, snap)

	// Release is idempotent.
	lease.Release()
	lease.Release()
	snap = b.Snapshot()
	if snap.UsedBytes != 0 || snap.ActiveLeases != 0 {
		t.Fatalf("repeated Release changed the counters: used=%d leases=%d", snap.UsedBytes, snap.ActiveLeases)
	}
	assertConsistent(t, b, snap)
}

func TestBudgetReserveRejectsInvalidInput(t *testing.T) {
	b := mustBudget(t, testOptions())

	if _, err := b.Reserve(0, CategoryRing); errCode(t, err) != speech.CodeInvalidArgument {
		t.Fatalf("Reserve(0): want INVALID_ARGUMENT")
	}
	if _, err := b.Reserve(-1, CategoryRing); errCode(t, err) != speech.CodeInvalidArgument {
		t.Fatalf("Reserve(-1): want INVALID_ARGUMENT")
	}
	if _, err := b.Reserve(10, Category(99)); errCode(t, err) != speech.CodeInvalidArgument {
		t.Fatalf("Reserve(bad category): want INVALID_ARGUMENT")
	}
	if _, err := b.Reserve(-1, Category(99)); errCode(t, err) != speech.CodeInvalidArgument {
		t.Fatalf("Reserve(bad bytes and category): want INVALID_ARGUMENT")
	}
	if _, err := b.Reserve(testTotalBytes+1, CategoryRing); errCode(t, err) != speech.CodeResourceExhausted {
		t.Fatalf("Reserve(above total): want RESOURCE_EXHAUSTED")
	}

	snap := b.Snapshot()
	if snap.UsedBytes != 0 || snap.ActiveLeases != 0 {
		t.Fatalf("failed reservations changed the counters: used=%d leases=%d", snap.UsedBytes, snap.ActiveLeases)
	}
}

func TestCategoryString(t *testing.T) {
	cases := map[Category]string{
		CategoryRing:         "ring",
		CategoryPending:      "pending",
		CategoryInFlight:     "in_flight",
		CategoryProviderCopy: "provider_copy",
	}
	for cat, want := range cases {
		if got := cat.String(); got != want {
			t.Fatalf("Category(%d).String() = %q, want %q", int(cat), got, want)
		}
	}
	if got := Category(42).String(); got == "" {
		t.Fatalf("Category(42).String() is empty")
	}
}

func TestSessionLimitsAndPriority(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 1000, MaxSessionBytes: 500, ProviderCopyFactor: 1})

	s1, err := b.Session("s1")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	s2, err := b.Session("s2")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	s3, err := b.Session("s3")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	lease, err := s1.Reserve(400, CategoryRing)
	if err != nil {
		t.Fatalf("s1.Reserve(400): %v", err)
	}
	defer lease.Release()

	// The session cap wins over the global cap: 600 exceeds the session cap
	// (500) but would fit in the global budget (400 + 600 = 1000).
	if _, err := s1.Reserve(200, CategoryPending); errCode(t, err) != speech.CodeBackpressure {
		t.Fatalf("s1.Reserve(200): want BACKPRESSURE")
	}
	if _, err := s2.Reserve(600, CategoryRing); errCode(t, err) != speech.CodeBackpressure {
		t.Fatalf("s2.Reserve(600): want BACKPRESSURE (session cap first)")
	}

	// A failed reservation reserves nothing.
	snap := b.Snapshot()
	if snap.UsedBytes != 400 {
		t.Fatalf("UsedBytes = %d, want 400", snap.UsedBytes)
	}
	if snap.ByCategory[CategoryPending] != 0 {
		t.Fatalf("ByCategory[pending] = %d, want 0", snap.ByCategory[CategoryPending])
	}
	if snap.BySession["s1"] != 400 {
		t.Fatalf("BySession[s1] = %d, want 400", snap.BySession["s1"])
	}
	assertConsistent(t, b, snap)

	// The global cap is enforced as well.
	l2, err := s2.Reserve(500, CategoryRing)
	if err != nil {
		t.Fatalf("s2.Reserve(500): %v", err)
	}
	defer l2.Release()
	// 400 + 500 are used, 101 more do not fit in the global budget of 1000
	// but do fit in the session cap of 500.
	if _, err := s3.Reserve(101, CategoryRing); errCode(t, err) != speech.CodeResourceExhausted {
		t.Fatalf("s3.Reserve(101): want RESOURCE_EXHAUSTED (global cap)")
	}
	assertConsistent(t, b, b.Snapshot())
}

func TestSessionRequestAboveGlobalTotal(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 1000, MaxSessionBytes: 1000, ProviderCopyFactor: 1})
	s, err := b.Session("s")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	// A single request that is larger than the whole budget can never be
	// granted: it is exhausted, not backpressure.
	if _, err := s.Reserve(1001, CategoryRing); errCode(t, err) != speech.CodeResourceExhausted {
		t.Fatalf("Reserve(1001): want RESOURCE_EXHAUSTED")
	}
	if _, err := s.Reserve(1000, CategoryRing); err != nil {
		t.Fatalf("Reserve(1000): %v", err)
	}
}

func TestSessionIdentityAndLifecycle(t *testing.T) {
	b := mustBudget(t, testOptions())

	if _, err := b.Session(""); errCode(t, err) != speech.CodeInvalidArgument {
		t.Fatalf("Session(\"\"): want INVALID_ARGUMENT")
	}

	s1, err := b.Session("s1")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	s2, err := b.Session("s1")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if s1 != s2 {
		t.Fatalf("Session returned two different instances for the same id")
	}
	if s1.ID() != "s1" {
		t.Fatalf("ID() = %q, want \"s1\"", s1.ID())
	}

	// A session with an outstanding lease cannot be released.
	lease, err := s1.Reserve(1024, CategoryRing)
	if err != nil {
		t.Fatalf("s1.Reserve: %v", err)
	}
	if err := s1.Release(); errCode(t, err) != speech.CodeResourceExhausted {
		t.Fatalf("s1.Release with a live lease: want RESOURCE_EXHAUSTED")
	}
	// The session is still usable.
	second, err := s1.Reserve(1024, CategoryPending)
	if err != nil {
		t.Fatalf("s1.Reserve after a failed Release: %v", err)
	}
	second.Release()

	lease.Release()
	if err := s1.Release(); err != nil {
		t.Fatalf("s1.Release: %v", err)
	}
	// Release is idempotent.
	if err := s1.Release(); err != nil {
		t.Fatalf("second s1.Release: %v", err)
	}
	// A released session refuses new reservations.
	if _, err := s1.Reserve(1024, CategoryRing); errCode(t, err) != speech.CodeCanceled {
		t.Fatalf("s1.Reserve after Release: want CANCELED")
	}
	if _, err := s1.ReserveInFlight(1024); errCode(t, err) != speech.CodeCanceled {
		t.Fatalf("s1.ReserveInFlight after Release: want CANCELED")
	}
}

func TestSessionUsed(t *testing.T) {
	b := mustBudget(t, testOptions())
	s, err := b.Session("s")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if s.Used() != 0 {
		t.Fatalf("Used() = %d, want 0", s.Used())
	}
	l1, err := s.Reserve(100, CategoryRing)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	l2, err := s.Reserve(250, CategoryPending)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	if s.Used() != 350 {
		t.Fatalf("Used() = %d, want 350", s.Used())
	}
	l1.Release()
	if s.Used() != 250 {
		t.Fatalf("Used() after release = %d, want 250", s.Used())
	}
	l2.Release()
	if s.Used() != 0 {
		t.Fatalf("Used() after releases = %d, want 0", s.Used())
	}
}

func TestReserveInFlightCopyAccounting(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 10000, MaxSessionBytes: 10000, ProviderCopyFactor: 1.5})
	s, err := b.Session("s")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	lease, err := s.ReserveInFlight(3)
	if err != nil {
		t.Fatalf("ReserveInFlight(3): %v", err)
	}
	// ceil(3 * 1.5) = ceil(4.5) = 5.
	if lease.Bytes() != 8 {
		t.Fatalf("lease.Bytes() = %d, want 8", lease.Bytes())
	}
	snap := b.Snapshot()
	if snap.ByCategory[CategoryInFlight] != 3 {
		t.Fatalf("ByCategory[in_flight] = %d, want 3", snap.ByCategory[CategoryInFlight])
	}
	if snap.ByCategory[CategoryProviderCopy] != 5 {
		t.Fatalf("ByCategory[provider_copy] = %d, want 5", snap.ByCategory[CategoryProviderCopy])
	}
	if snap.UsedBytes != 8 || snap.UncappedBytes != 8 {
		t.Fatalf("UsedBytes = %d, UncappedBytes = %d, want 8 and 8", snap.UsedBytes, snap.UncappedBytes)
	}
	if snap.BySession["s"] != 0 {
		t.Fatalf("BySession[s] = %d, want 0 (in-flight bytes are outside the session cap)", snap.BySession["s"])
	}
	assertConsistent(t, b, snap)

	lease.Release()
	snap = b.Snapshot()
	if snap.UsedBytes != 0 || snap.ActiveLeases != 1-1 {
		t.Fatalf("counters after release: used=%d leases=%d", snap.UsedBytes, snap.ActiveLeases)
	}
	assertConsistent(t, b, snap)
}

func TestReserveInFlightFactorOne(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 10000000, MaxSessionBytes: 1000000, ProviderCopyFactor: 1.0})
	s, err := b.Session("s")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	lease, err := s.ReserveInFlight(960000)
	if err != nil {
		t.Fatalf("ReserveInFlight: %v", err)
	}
	// Factor 1.0 means the provider keeps one copy of its input.
	if lease.Bytes() != 1920000 {
		t.Fatalf("lease.Bytes() = %d, want 1920000", lease.Bytes())
	}
	snap := b.Snapshot()
	if snap.ByCategory[CategoryProviderCopy] != 960000 {
		t.Fatalf("ByCategory[provider_copy] = %d, want 960000", snap.ByCategory[CategoryProviderCopy])
	}
	if snap.ByCategory[CategoryInFlight] != 960000 {
		t.Fatalf("ByCategory[in_flight] = %d, want 960000", snap.ByCategory[CategoryInFlight])
	}
}

// TestWorstCaseScenario replays the worst case of the design document:
// 4 sessions, each holding a 30 s ring (1,920,000 bytes of float32), an
// ingress copy (960,000 bytes of PCM16) and 2 pending segments (960,000
// bytes each), that is 4,800,000 bytes per session and 19,200,000 bytes in
// total, against a global budget of 33,554,432 bytes. One decoding at a
// time (single heavy slot) holds PCM16 + float32 (2,880,000 bytes) plus
// provider_copy_factor times that as the provider's internal copy.
func TestWorstCaseScenario(t *testing.T) {
	const (
		ringBytes     int64 = 1920000
		ingressBytes  int64 = 960000
		pendingBytes  int64 = 960000
		inFlightBytes int64 = 2880000
		sessions            = 4
	)
	cases := []struct {
		name      string
		factor    float64
		wantCopy  int64
		wantTotal int64
	}{
		{"factor 1.0", 1.0, 2880000, 19200000 + 5760000},
		{"factor 3.0", 3.0, 8640000, 19200000 + 11520000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := mustBudget(t, Options{
				TotalBytes:         testTotalBytes,
				MaxSessionBytes:    testSessionBytes,
				ProviderCopyFactor: tc.factor,
			})

			var leases []speech.BufferLease
			var last *SessionBudget
			for i := 0; i < sessions; i++ {
				s, err := b.Session("session-" + string(rune('a'+i)))
				if err != nil {
					t.Fatalf("Session: %v", err)
				}
				for _, r := range []struct {
					bytes int64
					cat   Category
				}{
					{ringBytes, CategoryRing},
					{ingressBytes, CategoryRing},
					{pendingBytes, CategoryPending},
					{pendingBytes, CategoryPending},
				} {
					l, err := s.Reserve(r.bytes, r.cat)
					if err != nil {
						t.Fatalf("session %d reserve of %d bytes: %v", i, r.bytes, err)
					}
					leases = append(leases, l)
				}
				if s.Used() != 4800000 {
					t.Fatalf("session %d used = %d, want 4800000", i, s.Used())
				}
				last = s
			}

			snap := b.Snapshot()
			if snap.UsedBytes != 19200000 {
				t.Fatalf("UsedBytes = %d, want 19200000", snap.UsedBytes)
			}
			if snap.ByCategory[CategoryRing] != sessions*(ringBytes+ingressBytes) {
				t.Fatalf("ByCategory[ring] = %d, want %d",
					snap.ByCategory[CategoryRing], sessions*(ringBytes+ingressBytes))
			}
			if snap.ByCategory[CategoryPending] != sessions*2*pendingBytes {
				t.Fatalf("ByCategory[pending] = %d, want %d",
					snap.ByCategory[CategoryPending], sessions*2*pendingBytes)
			}
			assertConsistent(t, b, snap)

			// A session at its cap can still decode what it admitted:
			// in-flight bytes sit outside the per-session cap.
			l, err := last.ReserveInFlight(inFlightBytes)
			if err != nil {
				t.Fatalf("ReserveInFlight at the session cap: %v", err)
			}
			leases = append(leases, l)
			if l.Bytes() != inFlightBytes+tc.wantCopy {
				t.Fatalf("lease.Bytes() = %d, want %d", l.Bytes(), inFlightBytes+tc.wantCopy)
			}
			if last.Used() != 4800000 {
				t.Fatalf("Used() = %d, want 4800000: in-flight bytes must not count against the session cap", last.Used())
			}
			if _, err := last.Reserve(1, CategoryRing); errCode(t, err) != speech.CodeBackpressure {
				t.Fatalf("Reserve at the session cap: err = %v, want BACKPRESSURE", err)
			}

			snap = b.Snapshot()
			if snap.UsedBytes != tc.wantTotal {
				t.Fatalf("UsedBytes = %d, want %d", snap.UsedBytes, tc.wantTotal)
			}
			if snap.ByCategory[CategoryInFlight] != inFlightBytes {
				t.Fatalf("ByCategory[in_flight] = %d, want %d", snap.ByCategory[CategoryInFlight], inFlightBytes)
			}
			if snap.ByCategory[CategoryProviderCopy] != tc.wantCopy {
				t.Fatalf("ByCategory[provider_copy] = %d, want %d", snap.ByCategory[CategoryProviderCopy], tc.wantCopy)
			}
			if snap.UncappedBytes != inFlightBytes+tc.wantCopy {
				t.Fatalf("UncappedBytes = %d, want %d", snap.UncappedBytes, inFlightBytes+tc.wantCopy)
			}
			if snap.FreeBytes != testTotalBytes-tc.wantTotal {
				t.Fatalf("FreeBytes = %d, want %d", snap.FreeBytes, testTotalBytes-tc.wantTotal)
			}
			assertConsistent(t, b, snap)

			// Further decodings are bounded by the global budget only.
			for i := 0; i < sessions; i++ {
				l, err := last.ReserveInFlight(inFlightBytes)
				if err != nil {
					if errCode(t, err) != speech.CodeResourceExhausted {
						t.Fatalf("ReserveInFlight beyond the global budget: err = %v, want RESOURCE_EXHAUSTED", err)
					}
					break
				}
				leases = append(leases, l)
				snap = b.Snapshot()
				if snap.UsedBytes > snap.TotalBytes {
					t.Fatalf("global budget oversold: %d > %d", snap.UsedBytes, snap.TotalBytes)
				}
				assertConsistent(t, b, snap)
			}

			for _, l := range leases {
				l.Release()
			}
			snap = b.Snapshot()
			if snap.UsedBytes != 0 || snap.ActiveLeases != 0 || snap.UncappedBytes != 0 {
				t.Fatalf("after releasing everything: %+v", snap)
			}
			if err := last.Release(); err != nil {
				t.Fatalf("session Release: %v", err)
			}
		})
	}
}

func TestAudioBudgetView(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 1000, MaxSessionBytes: 500, ProviderCopyFactor: 1})
	var view speech.AudioBudget = b.AudioBudget()
	l, err := view.Reserve(300)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	snap := b.Snapshot()
	if snap.UsedBytes != 300 || snap.GlobalBytes != 300 || snap.ByCategory[CategoryPending] != 300 {
		t.Fatalf("snapshot = %+v, want 300 global pending bytes", snap)
	}
	l.Release()
	if _, err := view.Reserve(0); errCode(t, err) != speech.CodeInvalidArgument {
		t.Fatalf("Reserve(0): err = %v, want INVALID_ARGUMENT", err)
	}
	if _, err := view.Reserve(1001); errCode(t, err) != speech.CodeResourceExhausted {
		t.Fatalf("Reserve(1001): err = %v, want RESOURCE_EXHAUSTED", err)
	}
}

func TestBudgetClose(t *testing.T) {
	b := mustBudget(t, testOptions())
	s, err := b.Session("s")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	lease, err := b.Reserve(1024, CategoryRing)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}

	// Close fails while a lease is alive and the budget stays usable.
	if err := b.Close(); errCode(t, err) != speech.CodeResourceExhausted {
		t.Fatalf("Close with a live lease: want RESOURCE_EXHAUSTED")
	}
	extra, err := b.Reserve(1024, CategoryRing)
	if err != nil {
		t.Fatalf("Reserve after a failed Close: %v", err)
	}
	sessionLease, err := s.Reserve(1024, CategoryRing)
	if err != nil {
		t.Fatalf("session Reserve after a failed Close: %v", err)
	}

	lease.Release()
	extra.Release()
	sessionLease.Release()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Close is idempotent.
	if err := b.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	if _, err := b.Reserve(1024, CategoryRing); errCode(t, err) != speech.CodeUnavailable {
		t.Fatalf("Reserve after Close: want UNAVAILABLE")
	}
	if _, err := s.Reserve(1024, CategoryRing); errCode(t, err) != speech.CodeUnavailable {
		t.Fatalf("session Reserve after Close: want UNAVAILABLE")
	}
	if _, err := s.ReserveInFlight(1024); errCode(t, err) != speech.CodeUnavailable {
		t.Fatalf("session ReserveInFlight after Close: want UNAVAILABLE")
	}
}

func TestLeaseReleasedAfterClose(t *testing.T) {
	b := mustBudget(t, testOptions())
	lease, err := b.Reserve(2048, CategoryRing)
	if err != nil {
		t.Fatalf("Reserve: %v", err)
	}
	// The budget cannot be closed while the lease is alive.
	if err := b.Close(); errCode(t, err) != speech.CodeResourceExhausted {
		t.Fatalf("Close with a live lease: want RESOURCE_EXHAUSTED")
	}
	lease.Release()
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	snap := b.Snapshot()
	if snap.UsedBytes != 0 || snap.ActiveLeases != 0 {
		t.Fatalf("counters after releasing the lease post-Close: used=%d leases=%d",
			snap.UsedBytes, snap.ActiveLeases)
	}
	assertConsistent(t, b, snap)
}

func TestRejectedCounter(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 1000, MaxSessionBytes: 500, ProviderCopyFactor: 1})
	s, err := b.Session("s")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	if _, err := s.Reserve(600, CategoryRing); errCode(t, err) != speech.CodeBackpressure {
		t.Fatalf("Reserve: want BACKPRESSURE")
	}
	if got := b.Snapshot().Rejected; got != 1 {
		t.Fatalf("Rejected = %d, want 1", got)
	}
	if _, err := b.Reserve(2000, CategoryRing); errCode(t, err) != speech.CodeResourceExhausted {
		t.Fatalf("Reserve: want RESOURCE_EXHAUSTED")
	}
	if got := b.Snapshot().Rejected; got != 2 {
		t.Fatalf("Rejected = %d, want 2", got)
	}
	// A rejected reservation reserves nothing.
	if got := b.Snapshot().UsedBytes; got != 0 {
		t.Fatalf("UsedBytes = %d, want 0", got)
	}
}

// TestConcurrentReservations checks that concurrent reservations never
// oversell the global budget and that the accounting stays consistent.
func TestConcurrentReservations(t *testing.T) {
	const (
		goroutines = 16
		iterations = 1000
		sessions   = 4
	)

	b := mustBudget(t, Options{TotalBytes: 1 << 20, MaxSessionBytes: 1 << 18, ProviderCopyFactor: 1.5})

	var (
		mu       sync.Mutex
		outstand []speech.BufferLease
	)

	var wg sync.WaitGroup
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(g) + 1))
			for i := 0; i < iterations; i++ {
				s, err := b.Session("s" + string(rune('a'+rnd.Intn(sessions))))
				if err != nil {
					t.Errorf("Session: %v", err)
					return
				}
				n := int64(rnd.Intn(4096) + 1)
				cat := Category(rnd.Intn(4))
				var lease speech.BufferLease
				if rnd.Intn(4) == 0 {
					lease, err = b.Reserve(n, cat)
				} else {
					lease, err = s.Reserve(n, cat)
				}
				if err != nil {
					continue
				}
				mu.Lock()
				outstand = append(outstand, lease)
				mu.Unlock()
				if rnd.Intn(2) == 0 {
					lease.Release()
					mu.Lock()
					for i := range outstand {
						if outstand[i] == lease {
							outstand = append(outstand[:i], outstand[i+1:]...)
							break
						}
					}
					mu.Unlock()
				}
			}
		}(g)
	}
	wg.Wait()

	mu.Lock()
	var sum int64
	for _, l := range outstand {
		sum += l.Bytes()
	}
	mu.Unlock()

	snap := b.Snapshot()
	if snap.UsedBytes != sum {
		t.Fatalf("UsedBytes %d != sum of the outstanding leases %d", snap.UsedBytes, sum)
	}
	if snap.UsedBytes > snap.TotalBytes {
		t.Fatalf("UsedBytes %d > TotalBytes %d: the budget was oversold", snap.UsedBytes, snap.TotalBytes)
	}
	assertConsistent(t, b, snap)

	for _, l := range outstand {
		l.Release()
	}
	snap = b.Snapshot()
	if snap.UsedBytes != 0 || snap.ActiveLeases != 0 {
		t.Fatalf("counters after releasing every lease: used=%d leases=%d",
			snap.UsedBytes, snap.ActiveLeases)
	}
	assertConsistent(t, b, snap)
}

// TestConcurrentSessionsDoNotOversell checks that two sessions that both
// pass their own cap cannot oversell the global budget.
func TestConcurrentSessionsDoNotOversell(t *testing.T) {
	b := mustBudget(t, Options{TotalBytes: 600, MaxSessionBytes: 500, ProviderCopyFactor: 1})

	s1, err := b.Session("s1")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}
	s2, err := b.Session("s2")
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		granted int
		leases  []speech.BufferLease
	)
	for _, s := range []*SessionBudget{s1, s2} {
		wg.Add(1)
		go func(s *SessionBudget) {
			defer wg.Done()
			lease, err := s.Reserve(500, CategoryRing)
			if err != nil {
				return
			}
			mu.Lock()
			granted++
			leases = append(leases, lease)
			mu.Unlock()
		}(s)
	}
	wg.Wait()

	if granted != 1 {
		t.Fatalf("granted = %d, want 1: the global budget was oversold", granted)
	}
	snap := b.Snapshot()
	if snap.UsedBytes != 500 {
		t.Fatalf("UsedBytes = %d, want 500", snap.UsedBytes)
	}
	assertConsistent(t, b, snap)

	for _, l := range leases {
		l.Release()
	}
	snap = b.Snapshot()
	if snap.UsedBytes != 0 {
		t.Fatalf("UsedBytes after release = %d, want 0", snap.UsedBytes)
	}
	assertConsistent(t, b, snap)
}

// TestConcurrentSnapshots checks that a snapshot is always self consistent
// while reservations and releases happen concurrently.
func TestConcurrentSnapshots(t *testing.T) {
	const (
		goroutines = 8
		iterations = 2000
	)

	b := mustBudget(t, Options{TotalBytes: 1 << 20, MaxSessionBytes: 1 << 18, ProviderCopyFactor: 1.0})

	var wg sync.WaitGroup

	// Writers.
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			rnd := rand.New(rand.NewSource(int64(g) + 100))
			for i := 0; i < iterations; i++ {
				s, err := b.Session("s" + string(rune('a'+rnd.Intn(4))))
				if err != nil {
					t.Errorf("Session: %v", err)
					return
				}
				lease, err := s.Reserve(int64(rnd.Intn(2048)+1), Category(rnd.Intn(4)))
				if err != nil {
					continue
				}
				lease.Release()
			}
		}(g)
	}

	// Readers.
	for g := 0; g < goroutines; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				snap := b.Snapshot()
				if snap.UsedBytes != sumCategories(snap.ByCategory) {
					t.Errorf("UsedBytes %d != sum(ByCategory) %d", snap.UsedBytes, sumCategories(snap.ByCategory))
					return
				}
				if snap.FreeBytes != snap.TotalBytes-snap.UsedBytes {
					t.Errorf("FreeBytes %d != TotalBytes %d - UsedBytes %d",
						snap.FreeBytes, snap.TotalBytes, snap.UsedBytes)
					return
				}
				if snap.UsedBytes < 0 || snap.UsedBytes > snap.TotalBytes {
					t.Errorf("UsedBytes %d out of range", snap.UsedBytes)
					return
				}
			}
		}(g)
	}
	wg.Wait()
}
