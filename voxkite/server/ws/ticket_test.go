package ws

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// ticketTestStart is the fixed start time of the fake clock of the tests.
var ticketTestStart = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)

// countingReader is a deterministic source of random bytes. Every read fills
// the buffer with the value of a counter, so that two tickets issued by the
// same store never hold the same bytes.
type countingReader struct {
	mu sync.Mutex
	n  byte
}

func (r *countingReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.n++
	for i := range p {
		p[i] = r.n
	}
	return len(p), nil
}

// failingReader is a source of random bytes that always fails.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("the random source is broken")
}

// newTestStore returns a store with a deterministic clock and a deterministic
// source of random bytes, together with the clock.
func newTestStore(t *testing.T, opts TicketStoreOptions) (*TicketStore, *mock.FakeClock) {
	t.Helper()
	clk := mock.NewFakeClock(ticketTestStart)
	if opts.Clock == nil {
		opts.Clock = clk
	}
	if opts.Rand == nil {
		opts.Rand = &countingReader{}
	}
	return NewTicketStore(opts), clk
}

// firstTestTicket is the ticket that the deterministic source of the tests
// issues first.
func firstTestTicket() string {
	return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
}

// TestTheOfferHoldsTheProtocolAndTheTicket checks that the offer of the
// client holds the Voxkite subprotocol and the ticket.
func TestTheOfferHoldsTheProtocolAndTheTicket(t *testing.T) {
	offer, err := ParseOffer([]string{"voxkite.v1, ticket." + firstTestTicket()})
	if err != nil {
		t.Fatalf("ParseOffer() error = %v; want nil", err)
	}
	if offer.Protocol != Subprotocol {
		t.Errorf("offer protocol = %q; want %q", offer.Protocol, Subprotocol)
	}
	if offer.Ticket != firstTestTicket() {
		t.Errorf("offer ticket = %q; want %q", offer.Ticket, firstTestTicket())
	}
}

// TestTheOfferAcceptsTheListInOneHeaderAndInSeveralHeaders checks that the
// parser accepts the list of subprotocols in one header field and in several
// header fields.
func TestTheOfferAcceptsTheListInOneHeaderAndInSeveralHeaders(t *testing.T) {
	ticket := firstTestTicket()
	one, err := ParseOffer([]string{"voxkite.v1, ticket." + ticket})
	if err != nil {
		t.Fatalf("ParseOffer() with one header error = %v; want nil", err)
	}
	several, err := ParseOffer([]string{"voxkite.v1", "ticket." + ticket})
	if err != nil {
		t.Fatalf("ParseOffer() with several headers error = %v; want nil", err)
	}
	if one != several {
		t.Errorf("the two forms of the offer differ: %+v and %+v", one, several)
	}
}

// TestTheOfferKeepsAnUnknownSubprotocol checks that a subprotocol the server
// does not speak does not refuse the offer.
func TestTheOfferKeepsAnUnknownSubprotocol(t *testing.T) {
	ticket := firstTestTicket()
	offer, err := ParseOffer([]string{"chat.example.com, voxkite.v1, ticket." + ticket})
	if err != nil {
		t.Fatalf("ParseOffer() error = %v; want nil", err)
	}
	if offer.Protocol != Subprotocol {
		t.Errorf("offer protocol = %q; want %q", offer.Protocol, Subprotocol)
	}
	if offer.Ticket != ticket {
		t.Errorf("offer ticket = %q; want %q", offer.Ticket, ticket)
	}
}

// TestTheOfferWithoutTheProtocolIsRefused checks that an offer that does not
// hold the Voxkite subprotocol is refused.
func TestTheOfferWithoutTheProtocolIsRefused(t *testing.T) {
	offer, err := ParseOffer([]string{"ticket." + firstTestTicket()})
	if err == nil {
		t.Fatal("ParseOffer() error = nil; want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("ParseOffer() code = %v; want %v", code, speech.CodeInvalidArgument)
	}
	if offer.Ticket != "" {
		t.Errorf("the refused offer holds the ticket %q", offer.Ticket)
	}
}

// TestTheOfferWithoutAnySubprotocolIsRefused checks that an empty offer is
// refused.
func TestTheOfferWithoutAnySubprotocolIsRefused(t *testing.T) {
	for _, offered := range [][]string{nil, {}, {""}, {" , "}} {
		if _, err := ParseOffer(offered); err == nil {
			t.Errorf("ParseOffer(%q) error = nil; want an error", offered)
		}
	}
}

// TestTheOfferWithTwoTicketsIsRefused checks that an offer that holds two
// tickets is refused, so that a client cannot hide a ticket from the server.
func TestTheOfferWithTwoTicketsIsRefused(t *testing.T) {
	first := firstTestTicket()
	second := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32))
	offered := []string{"voxkite.v1, ticket." + first + ", ticket." + second}
	offer, err := ParseOffer(offered)
	if err == nil {
		t.Fatal("ParseOffer() error = nil; want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("ParseOffer() code = %v; want %v", code, speech.CodeInvalidArgument)
	}
	if offer.Ticket != "" {
		t.Errorf("the refused offer holds the ticket %q", offer.Ticket)
	}
}

// TestTheOfferWithAMalformedTicketIsRefused checks that a ticket that is not
// a well formed value is refused.
func TestTheOfferWithAMalformedTicketIsRefused(t *testing.T) {
	cases := map[string]string{
		"an empty value":    "ticket.",
		"the bare name":     "ticket",
		"a space":           "ticket.abc def",
		"a comma inside":    "ticket.abc,def",
		"a forbidden byte":  "ticket.abc!",
		"a slash":           "ticket.abc/def",
		"a too short value": "ticket.short",
	}
	for name, element := range cases {
		t.Run(name, func(t *testing.T) {
			offer, err := ParseOffer([]string{"voxkite.v1, " + element})
			if err == nil {
				t.Fatal("ParseOffer() error = nil; want an error")
			}
			if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
				t.Errorf("ParseOffer() code = %v; want %v", code, speech.CodeInvalidArgument)
			}
			if offer.Ticket != "" {
				t.Errorf("the refused offer holds the ticket %q", offer.Ticket)
			}
		})
	}
}

// TestTheErrorOfAMalformedOfferHoldsNoOfferedValue checks that the error of
// a refused offer never holds the value the client offered.
func TestTheErrorOfAMalformedOfferHoldsNoOfferedValue(t *testing.T) {
	secret := "s3cret-value-of-the-client"
	_, err := ParseOffer([]string{"voxkite.v1, ticket." + secret + "!"})
	if err == nil {
		t.Fatal("ParseOffer() error = nil; want an error")
	}
	if strings.Contains(err.Error(), secret) {
		t.Errorf("the error holds the offered value: %v", err)
	}
}

// TestTheServerNeverEchoesTheTicket checks that the subprotocol the server
// answers with never holds the ticket of the client.
func TestTheServerNeverEchoesTheTicket(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	offer, err := ParseOffer([]string{"voxkite.v1, ticket." + ticket})
	if err != nil {
		t.Fatalf("ParseOffer() error = %v; want nil", err)
	}
	if offer.Protocol != Subprotocol {
		t.Errorf("the negotiated protocol = %q; want %q", offer.Protocol, Subprotocol)
	}
	if strings.Contains(offer.Protocol, ticket) {
		t.Error("the negotiated protocol holds the ticket")
	}
	if Subprotocol != "voxkite.v1" {
		t.Errorf("Subprotocol = %q; want %q", Subprotocol, "voxkite.v1")
	}
}

// TestTheIssuedTicketIsNotStoredInClear checks that the store holds the
// digest of the ticket and never the ticket itself.
func TestTheIssuedTicketIsNotStoredInClear(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.entries) != 1 {
		t.Fatalf("the store holds %d entries; want 1", len(store.entries))
	}
	want := sha256.Sum256([]byte(ticket))
	found := false
	for digest := range store.entries {
		if digest == want {
			found = true
		}
	}
	if !found {
		t.Error("the store does not hold the SHA-256 digest of the ticket")
	}
	if held := fmt.Sprintf("%+v", store); strings.Contains(held, ticket) {
		t.Error("the store holds the ticket in clear")
	}
}

// TestTheIssuedTicketHasTheExpectedForm checks the form of an issued ticket.
func TestTheIssuedTicketHasTheExpectedForm(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	if ticket != firstTestTicket() {
		t.Errorf("ticket = %q; want %q", ticket, firstTestTicket())
	}
	if len(ticket) != 43 {
		t.Errorf("the length of the ticket = %d; want 43", len(ticket))
	}
	if !validTicketValue(ticket) {
		t.Error("the issued ticket is not a well formed value")
	}
}

// TestTheIssuedTicketsAreDistinct checks that two tickets never hold the same
// value.
func TestTheIssuedTicketsAreDistinct(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	seen := make(map[string]bool)
	for i := 0; i < 32; i++ {
		ticket, err := store.Issue()
		if err != nil {
			t.Fatalf("Issue() error = %v; want nil", err)
		}
		if seen[ticket] {
			t.Fatalf("the ticket %q was issued twice", ticket)
		}
		seen[ticket] = true
	}
}

// TestTheTicketIsConsumedOnce checks that a ticket works once and only once.
func TestTheTicketIsConsumedOnce(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	if err := store.Consume(ticket); err != nil {
		t.Fatalf("Consume() error = %v; want nil", err)
	}
	err = store.Consume(ticket)
	if err == nil {
		t.Fatal("the second Consume() error = nil; want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeUnauthenticated {
		t.Errorf("the second Consume() code = %v; want %v", code, speech.CodeUnauthenticated)
	}
}

// TestTheTicketIsValidBeforeItsLifetime checks that a ticket works while it
// is alive.
func TestTheTicketIsValidBeforeItsLifetime(t *testing.T) {
	store, clk := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	clk.Advance(DefaultTicketTTL - time.Second)
	if err := store.Consume(ticket); err != nil {
		t.Fatalf("Consume() error = %v; want nil", err)
	}
}

// TestTheTicketIsRefusedAfterItsLifetime checks that a ticket fails once its
// lifetime elapsed.
func TestTheTicketIsRefusedAfterItsLifetime(t *testing.T) {
	store, clk := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	clk.Advance(DefaultTicketTTL)
	err = store.Consume(ticket)
	if err == nil {
		t.Fatal("Consume() error = nil; want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeUnauthenticated {
		t.Errorf("Consume() code = %v; want %v", code, speech.CodeUnauthenticated)
	}
}

// TestTheConcurrentReplayOfATicketSucceedsOnlyOnce checks that the
// consumption of a ticket is atomic: of many concurrent replays only one
// succeeds.
func TestTheConcurrentReplayOfATicketSucceedsOnlyOnce(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	const workers = 64
	results := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = store.Consume(ticket)
		}(i)
	}
	close(start)
	wg.Wait()
	succeeded := 0
	for i, err := range results {
		if err == nil {
			succeeded++
			continue
		}
		if code := speech.CodeOf(err); code != speech.CodeUnauthenticated {
			t.Errorf("the replay %d failed with the code %v; want %v", i, code, speech.CodeUnauthenticated)
		}
	}
	if succeeded != 1 {
		t.Errorf("the replays that succeeded = %d; want 1", succeeded)
	}
}

// TestTheStoreIsSafeForConcurrentUse checks that the store survives a mixed
// load of issuance and consumption.
func TestTheStoreIsSafeForConcurrentUse(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{MaxEntries: 64})
	const workers = 16
	const rounds = 32
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < rounds; j++ {
				ticket, err := store.Issue()
				if err != nil {
					// The store may be full: the code is the only
					// thing the caller may rely on.
					if code := speech.CodeOf(err); code != speech.CodeResourceExhausted {
						t.Errorf("Issue() code = %v; want %v", code, speech.CodeResourceExhausted)
					}
					continue
				}
				_ = store.Consume(ticket)
				_ = store.Len()
			}
		}()
	}
	wg.Wait()
}

// TestTheStoreRefusesToIssueWhenItIsFull checks that the number of live
// tickets is bounded.
func TestTheStoreRefusesToIssueWhenItIsFull(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{MaxEntries: 2})
	for i := 0; i < 2; i++ {
		if _, err := store.Issue(); err != nil {
			t.Fatalf("Issue() error = %v; want nil", err)
		}
	}
	_, err := store.Issue()
	if err == nil {
		t.Fatal("Issue() error = nil; want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeResourceExhausted {
		t.Errorf("Issue() code = %v; want %v", code, speech.CodeResourceExhausted)
	}
	if !speech.Retryable(err) {
		t.Error("the error of a full store is not retryable")
	}
}

// TestTheStorePurgesTheExpiredTickets checks that the expired tickets are
// removed, so that a store does not stay full forever.
func TestTheStorePurgesTheExpiredTickets(t *testing.T) {
	store, clk := newTestStore(t, TicketStoreOptions{MaxEntries: 2})
	for i := 0; i < 2; i++ {
		if _, err := store.Issue(); err != nil {
			t.Fatalf("Issue() error = %v; want nil", err)
		}
	}
	clk.Advance(DefaultTicketTTL)
	if _, err := store.Issue(); err != nil {
		t.Fatalf("Issue() after the expiry error = %v; want nil", err)
	}
	if got := store.Len(); got != 1 {
		t.Errorf("the number of live tickets = %d; want 1", got)
	}
}

// TestTheLenCountsTheLiveTickets checks that the count of the store holds
// the live tickets only.
func TestTheLenCountsTheLiveTickets(t *testing.T) {
	store, clk := newTestStore(t, TicketStoreOptions{})
	if got := store.Len(); got != 0 {
		t.Errorf("the number of live tickets of an empty store = %d; want 0", got)
	}
	for i := 0; i < 3; i++ {
		if _, err := store.Issue(); err != nil {
			t.Fatalf("Issue() error = %v; want nil", err)
		}
	}
	if got := store.Len(); got != 3 {
		t.Errorf("the number of live tickets = %d; want 3", got)
	}
	clk.Advance(DefaultTicketTTL)
	if got := store.Len(); got != 0 {
		t.Errorf("the number of live tickets after the expiry = %d; want 0", got)
	}
}

// TestTheIssueFailsWhenTheRandomSourceFails checks that the store never falls
// back to a weaker source of randomness.
func TestTheIssueFailsWhenTheRandomSourceFails(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{Rand: failingReader{}})
	ticket, err := store.Issue()
	if err == nil {
		t.Fatal("Issue() error = nil; want an error")
	}
	if ticket != "" {
		t.Errorf("Issue() returned the ticket %q; want none", ticket)
	}
	if code := speech.CodeOf(err); code != speech.CodeInternal {
		t.Errorf("Issue() code = %v; want %v", code, speech.CodeInternal)
	}
	if got := store.Len(); got != 0 {
		t.Errorf("the store holds %d entries after the failure; want 0", got)
	}
}

// TestTheConsumeOfAnUnknownTicketIsRefused checks that a well formed ticket
// that the store never issued is refused.
func TestTheConsumeOfAnUnknownTicketIsRefused(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	unknown := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	err := store.Consume(unknown)
	if err == nil {
		t.Fatal("Consume() error = nil; want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeUnauthenticated {
		t.Errorf("Consume() code = %v; want %v", code, speech.CodeUnauthenticated)
	}
}

// TestTheConsumeOfAMalformedTicketIsRefused checks that a value that is not
// a well formed ticket is refused before it reaches the digest.
func TestTheConsumeOfAMalformedTicketIsRefused(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	for _, value := range []string{"", "short", "abc!", strings.Repeat("a", 200)} {
		err := store.Consume(value)
		if err == nil {
			t.Fatalf("Consume(%q) error = nil; want an error", value)
		}
		if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
			t.Errorf("Consume(%q) code = %v; want %v", value, code, speech.CodeInvalidArgument)
		}
	}
}

// TestTheConsumeOfferRefusesAnOfferWithoutTicket checks that an offer that
// holds no ticket is refused.
func TestTheConsumeOfferRefusesAnOfferWithoutTicket(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	err := store.ConsumeOffer(Offer{Protocol: Subprotocol})
	if err == nil {
		t.Fatal("ConsumeOffer() error = nil; want an error")
	}
	if code := speech.CodeOf(err); code != speech.CodeInvalidArgument {
		t.Errorf("ConsumeOffer() code = %v; want %v", code, speech.CodeInvalidArgument)
	}
}

// TestTheConsumeOfferConsumesTheTicket checks that the ticket of an offer is
// consumed and cannot be used twice.
func TestTheConsumeOfferConsumesTheTicket(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	offer, err := ParseOffer([]string{"voxkite.v1, ticket." + ticket})
	if err != nil {
		t.Fatalf("ParseOffer() error = %v; want nil", err)
	}
	if err := store.ConsumeOffer(offer); err != nil {
		t.Fatalf("ConsumeOffer() error = %v; want nil", err)
	}
	if err := store.ConsumeOffer(offer); err == nil {
		t.Fatal("the second ConsumeOffer() error = nil; want an error")
	}
}

// TestTheErrorsHoldNoTicket checks that no error of the package holds the
// ticket or the value the client offered.
func TestTheErrorsHoldNoTicket(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatalf("Issue() error = %v; want nil", err)
	}
	if err := store.Consume(ticket); err != nil {
		t.Fatalf("the first Consume() error = %v; want nil", err)
	}
	replay := store.Consume(ticket)
	malformed := store.Consume("not-a-ticket")
	_, parseErr := ParseOffer([]string{"voxkite.v1, ticket." + ticket + "!"})
	for name, err := range map[string]error{
		"the replay":        replay,
		"a malformed one":   malformed,
		"a malformed offer": parseErr,
	} {
		if err == nil {
			t.Errorf("%s: the error = nil; want an error", name)
			continue
		}
		if strings.Contains(err.Error(), ticket) {
			t.Errorf("%s: the error holds the ticket: %v", name, err)
		}
		if strings.Contains(err.Error(), "ticket.") {
			t.Errorf("%s: the error holds the value of a ticket: %v", name, err)
		}
	}
}

// TestTheDefaultLifetimeIsThirtySeconds checks the lifetime of the contract.
func TestTheDefaultLifetimeIsThirtySeconds(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{})
	if store.TTL() != 30*time.Second {
		t.Errorf("the lifetime of a ticket = %v; want %v", store.TTL(), 30*time.Second)
	}
	if DefaultTicketTTL != 30*time.Second {
		t.Errorf("DefaultTicketTTL = %v; want %v", DefaultTicketTTL, 30*time.Second)
	}
}

// TestTheStoreRefusesEverythingWhenItIsNil checks that a nil store answers
// with an error instead of a panic.
func TestTheStoreRefusesEverythingWhenItIsNil(t *testing.T) {
	var store *TicketStore
	if _, err := store.Issue(); err == nil {
		t.Error("Issue() of a nil store error = nil; want an error")
	}
	if err := store.Consume(firstTestTicket()); err == nil {
		t.Error("Consume() of a nil store error = nil; want an error")
	}
	if got := store.Len(); got != 0 {
		t.Errorf("Len() of a nil store = %d; want 0", got)
	}
}
