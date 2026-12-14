package middleware

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	// RequestIDHeader is the header that carries the identifier of a request.
	RequestIDHeader = "X-Request-Id"
	// maxRequestIDLength bounds the length of an identifier that a client may
	// set.
	maxRequestIDLength = 128
	// requestIDBytes is the size of the random part of a generated
	// identifier.
	requestIDBytes = 16
)

// requestIDKey is the key of the identifier in the context of a request.
type requestIDKey struct{}

// RequestID returns the middleware that gives every request an identifier.
//
// The identifier of the client is kept when it is safe: it holds only
// letters, digits, dot, underscore, colon and dash, and it is at most
// maxRequestIDLength characters long. Any other value is replaced by a
// generated identifier, so that a client cannot push an arbitrary text into
// the response header, into the log or into the error body.
//
// The identifier never holds a credential: it is either the safe value of the
// client or random bytes of the server.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := sanitizeRequestID(r.Header.Get(RequestIDHeader))
			if id == "" {
				id = newRequestID()
			}
			w.Header().Set(RequestIDHeader, id)
			ctx := context.WithValue(r.Context(), requestIDKey{}, id)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequestIDFromContext returns the identifier of the request.
//
// It returns an empty string when the request has none, for example when the
// RequestID middleware is not part of the chain.
func RequestIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// requestIDFor returns the identifier of the request and writes it to the
// response header.
//
// A request that reaches the error writer without an identifier, because the
// RequestID middleware is not part of the chain, receives a generated one:
// the error body must always carry an identifier (ADR 0001-C).
func requestIDFor(w http.ResponseWriter, r *http.Request) string {
	id := RequestIDFromContext(r.Context())
	if id == "" {
		id = newRequestID()
	}
	w.Header().Set(RequestIDHeader, id)
	return id
}

// sanitizeRequestID returns the identifier of the client when it is safe to
// use it, and an empty string otherwise.
func sanitizeRequestID(value string) string {
	if value == "" || len(value) > maxRequestIDLength {
		return ""
	}
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '-', c == '_', c == '.', c == ':':
		default:
			return ""
		}
	}
	return value
}

// requestCounter backs the fallback of the identifier generation. It only
// runs when the random source fails.
var requestCounter atomic.Uint64

// newRequestID returns a new identifier.
//
// The identifier holds random bytes and never a value of the request, so that
// it cannot carry a credential.
func newRequestID() string {
	buf := make([]byte, requestIDBytes)
	if _, err := rand.Read(buf); err == nil {
		return "req-" + hex.EncodeToString(buf)
	}
	// The random source failed. The identifier stays unique inside the
	// process: it holds the counter and the time.
	counter := requestCounter.Add(1)
	return "req-" + strconv.FormatInt(time.Now().UnixNano(), 16) + "-" + strconv.FormatUint(counter, 16)
}
