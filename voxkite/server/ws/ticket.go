package ws

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The one-time ticket of the realtime endpoint.
//
// A browser cannot set the Authorization header of a WebSocket handshake, so
// a client that holds an inference scope bearer token exchanges it for a
// ticket at the issuance endpoint and offers the ticket in the subprotocol of
// the handshake. The server answers with the subprotocol only and never
// echoes the ticket.
//
// See Voxkite-design/docs/SECURITY.md, "WebSocket Ticket", and
// Voxkite-design/docs/API.md, "WebSocket Ticket".

const (
	// Subprotocol is the WebSocket subprotocol of the realtime endpoint. The
	// client offers it and the server answers with it. The server never
	// answers with another subprotocol and never echoes the ticket of the
	// client.
	Subprotocol = "voxkite.v1"

	// TicketPrefix precedes the value of the ticket in the subprotocol that
	// the client offers: the client offers "voxkite.v1, ticket.<value>".
	TicketPrefix = "ticket."

	// DefaultTicketTTL is the lifetime of a ticket: 30 seconds. The value is
	// the one of the contract; a longer lifetime weakens it and must not be
	// used in production.
	DefaultTicketTTL = 30 * time.Second

	// DefaultMaxTickets is the maximum number of live tickets a store holds
	// by default. The bound keeps the memory of the store bounded when the
	// clients exchange tickets faster than they expire.
	DefaultMaxTickets = 4096
)

const (
	// ticketToken is the name of the subprotocol element that carries a
	// ticket. The element without its value is not a well formed offer.
	ticketToken = "ticket"

	// ticketBytes is the number of random bytes of a ticket.
	ticketBytes = 32

	// minTicketValueLen and maxTicketValueLen bound the length of the value
	// of a ticket. An issued ticket holds 43 characters, the unpadded
	// base64url encoding of ticketBytes bytes.
	minTicketValueLen = 16
	maxTicketValueLen = 128
)

// Offer is the offer of the subprotocols of a client.
type Offer struct {
	// Protocol is the Voxkite subprotocol the client offered. It is always
	// Subprotocol when the offer is valid, and it is the only subprotocol
	// the server answers with.
	Protocol string
	// Ticket is the one-time ticket the client offered. It is empty when the
	// client offered no ticket, which is the case of a client that
	// authenticates with a bearer token.
	Ticket string
}

// ParseOffer parses the subprotocols that a client offered.
//
// Every element of offered holds one subprotocol or a comma separated list of
// them, as RFC 6455 allows the list in a single header field. The elements
// are split on the comma and the spaces around them are removed.
//
// The offer is valid when it holds the subprotocol "voxkite.v1" and at most
// one ticket of the form "ticket.<value>". An offer that holds no
// "voxkite.v1", that holds more than one ticket, or whose ticket is not a
// well formed value, is refused with the code INVALID_ARGUMENT.
//
// The error never holds the value the client offered: the client learns
// nothing but the fact that its offer was refused.
func ParseOffer(offered []string) (Offer, error) {
	var (
		offer   Offer
		found   bool
		tickets int
	)
	for _, raw := range offered {
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			switch {
			case part == Subprotocol:
				found = true
			case part == ticketToken || strings.HasPrefix(part, TicketPrefix):
				tickets++
				if tickets > 1 {
					// Two tickets are ambiguous: the server must not
					// pick one of them.
					return Offer{}, invalidOfferError()
				}
				value := strings.TrimPrefix(part, TicketPrefix)
				if !validTicketValue(value) {
					return Offer{}, invalidOfferError()
				}
				offer.Ticket = value
			default:
				// A subprotocol the server does not speak is not
				// selected: a client may offer more than one.
			}
		}
	}
	if !found {
		return Offer{}, invalidOfferError()
	}
	offer.Protocol = Subprotocol
	return offer, nil
}

// TicketStore issues and consumes the one-time tickets of the realtime
// endpoint.
//
// The store holds the SHA-256 digest of every live ticket and never the
// ticket itself: a ticket that leaves the store is lost. A ticket is
// consumed exactly once: the lookup of the digest and its removal are one
// operation, so that a replay fails and concurrent replays succeed only
// once.
//
// The number of live tickets is bounded. When the bound is reached the
// issuance fails with the code RESOURCE_EXHAUSTED, and the expired tickets
// are removed before every issuance.
//
// A store is safe for concurrent use.
type TicketStore struct {
	// mu guards the entries and the state of the store.
	mu sync.Mutex
	// entries holds the digest of every live ticket and the time it
	// expires at. The plain ticket is never stored.
	entries map[[sha256.Size]byte]time.Time
	// clock is the time source of the store.
	clock clock.Clock
	// ttl is the lifetime of a ticket.
	ttl time.Duration
	// maxEntries is the maximum number of live tickets.
	maxEntries int
	// rand is the source of the random bytes of a ticket.
	rand io.Reader
}

// TicketStoreOptions configures a ticket store.
type TicketStoreOptions struct {
	// Clock is the time source of the store. It defaults to the real clock.
	// A test injects a fake clock to make the expiry deterministic.
	Clock clock.Clock
	// TTL is the lifetime of a ticket. It defaults to DefaultTicketTTL. A
	// value that is not positive selects the default.
	TTL time.Duration
	// MaxEntries is the maximum number of live tickets the store holds. It
	// defaults to DefaultMaxTickets. A value that is not positive selects the
	// default.
	MaxEntries int
	// Rand is the source of the random bytes of a ticket. It defaults to
	// crypto/rand.Reader. A source that fails makes the issuance fail: the
	// store never falls back to a weaker source of randomness.
	Rand io.Reader
}

// NewTicketStore returns a store of one-time tickets.
func NewTicketStore(opts TicketStoreOptions) *TicketStore {
	source := opts.Clock
	if source == nil {
		source = clock.New()
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = DefaultTicketTTL
	}
	maxEntries := opts.MaxEntries
	if maxEntries <= 0 {
		maxEntries = DefaultMaxTickets
	}
	random := opts.Rand
	if random == nil {
		random = rand.Reader
	}
	return &TicketStore{
		entries:    make(map[[sha256.Size]byte]time.Time),
		clock:      source,
		ttl:        ttl,
		maxEntries: maxEntries,
		rand:       random,
	}
}

// Issue returns a new one-time ticket and keeps its digest.
//
// The ticket holds 32 bytes of the source of randomness, so that a client
// cannot guess it. The caller passes the ticket to the client, which offers
// it in the subprotocol of the handshake; the store keeps the digest only.
//
// The issuance fails with the code RESOURCE_EXHAUSTED when the store holds
// the maximum number of live tickets, and with the code INTERNAL when the
// source of randomness fails.
func (s *TicketStore) Issue() (string, error) {
	if s == nil || s.rand == nil {
		return "", speech.NewError(speech.CodeInternal, "the ticket store is not available")
	}
	raw := make([]byte, ticketBytes)
	if _, err := io.ReadFull(s.rand, raw); err != nil {
		// The server never falls back to a weaker source of randomness:
		// a ticket that is not random is not a ticket.
		return "", speech.NewError(speech.CodeInternal, "the ticket could not be issued")
	}
	ticket := base64.RawURLEncoding.EncodeToString(raw)
	digest := sha256.Sum256([]byte(ticket))
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.clock.Now()
	s.purgeLocked(now)
	if len(s.entries) >= s.maxEntries {
		return "", speech.NewError(speech.CodeResourceExhausted, "too many tickets are in flight")
	}
	s.entries[digest] = now.Add(s.ttl)
	return ticket, nil
}

// Consume validates a ticket and consumes it.
//
// The digest of the ticket is looked up and removed in one operation, so a
// ticket works once: a replay finds nothing and fails. Concurrent replays of
// the same ticket succeed only once.
//
// The consumption fails with the code INVALID_ARGUMENT when the value is not
// a well formed ticket, and with the code UNAUTHENTICATED when the ticket is
// unknown, expired or already consumed. The three cases of the second group
// are not told apart: the client learns nothing but the fact that its ticket
// does not work.
//
// The error never holds the ticket.
func (s *TicketStore) Consume(ticket string) error {
	if s == nil {
		return speech.NewError(speech.CodeInternal, "the ticket store is not available")
	}
	if !validTicketValue(ticket) {
		return speech.NewError(speech.CodeInvalidArgument, "the ticket is not valid")
	}
	digest := sha256.Sum256([]byte(ticket))
	s.mu.Lock()
	defer s.mu.Unlock()
	expiry, ok := s.entries[digest]
	if !ok {
		return speech.NewError(speech.CodeUnauthenticated, "the ticket is not valid")
	}
	// The removal and the lookup are one operation under the lock: a
	// concurrent replay of the same ticket finds nothing.
	delete(s.entries, digest)
	if !s.clock.Now().Before(expiry) {
		return speech.NewError(speech.CodeUnauthenticated, "the ticket is not valid")
	}
	return nil
}

// ConsumeOffer consumes the ticket of an offer.
//
// It fails with the code INVALID_ARGUMENT when the offer holds no ticket.
func (s *TicketStore) ConsumeOffer(offer Offer) error {
	if offer.Ticket == "" {
		return speech.NewError(speech.CodeInvalidArgument, "the offer holds no ticket")
	}
	return s.Consume(offer.Ticket)
}

// Len returns the number of live tickets of the store.
//
// The expired tickets are removed before the count, so the number is the
// number of tickets that can still be consumed.
func (s *TicketStore) Len() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purgeLocked(s.clock.Now())
	return len(s.entries)
}

// TTL returns the lifetime of the tickets of the store.
func (s *TicketStore) TTL() time.Duration {
	if s == nil {
		return 0
	}
	return s.ttl
}

// purgeLocked removes the expired tickets. The caller holds the lock.
//
// The cost is the number of live tickets, which is bounded by the maximum
// number of entries of the store.
func (s *TicketStore) purgeLocked(now time.Time) {
	for digest, expiry := range s.entries {
		if !now.Before(expiry) {
			delete(s.entries, digest)
		}
	}
}

// validTicketValue reports whether a value is a well formed ticket.
//
// The value of an issued ticket is the unpadded base64url encoding of 32
// random bytes, so it holds 43 characters of the base64url alphabet. The
// parser accepts a value of 16 to 128 characters of that alphabet and
// refuses everything else, so that the digest of a hostile value is never
// computed and the work of the server stays bounded.
func validTicketValue(value string) bool {
	if len(value) < minTicketValueLen || len(value) > maxTicketValueLen {
		return false
	}
	for i := 0; i < len(value); i++ {
		switch c := value[i]; {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9',
			c == '-', c == '_':
		default:
			return false
		}
	}
	return true
}

// invalidOfferError returns the error of a refused offer.
//
// The message is a fixed text: it never holds the value the client offered.
func invalidOfferError() error {
	return speech.NewError(speech.CodeInvalidArgument, "the offered subprotocols are not valid")
}
