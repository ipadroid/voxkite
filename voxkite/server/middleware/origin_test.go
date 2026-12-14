package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// upgradeRequest returns a request that looks like a WebSocket upgrade.
func upgradeRequest(origin string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/realtime", nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	req.Header.Set("Origin", origin)
	return req
}

// TestTheNullOriginIsRefusedOnAPreflight checks that a CORS preflight of the
// null origin is refused.
func TestTheNullOriginIsRefusedOnAPreflight(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:18080/v1/audio/transcriptions", nil)
	req.Header.Set("Origin", "null")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
	body := decodeError(t, rec)
	if body.Code != speech.CodeForbidden {
		t.Fatalf("the code is %q, want %q", body.Code, speech.CodeForbidden)
	}
}

// TestTheNullOriginIsRefusedOnAWebSocketUpgrade checks that the upgrade of
// the null origin is refused.
func TestTheNullOriginIsRefusedOnAWebSocketUpgrade(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})
	handler := RequireOrigin(policy)(okHandler())
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, upgradeRequest("null"))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
	if got := rec.Header().Get("Sec-WebSocket-Protocol"); got != "" {
		t.Fatalf("the answer holds the subprotocol %q", got)
	}
}

// TestTheNullOriginIsRefusedEvenWhenTheListHoldsIt checks that the null
// origin is never accepted.
func TestTheNullOriginIsRefusedEvenWhenTheListHoldsIt(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"null"}})
	handler := RequireOrigin(policy)(okHandler())
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, upgradeRequest("null"))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
}

// TestAnUnknownOriginIsRefused checks that an origin that is not in the list
// is refused.
func TestAnUnknownOriginIsRefused(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Origin", "http://evil.example")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
}

// TestEveryBrowserOriginIsRefusedWhenTheListIsEmpty checks that an empty
// list refuses the browser origins.
func TestEveryBrowserOriginIsRefusedWhenTheListIsEmpty(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
}

// TestARequestWithoutAnOriginPasses checks that a request that does not come
// from a browser is not refused.
func TestARequestWithoutAnOriginPasses(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestThePreflightOfAnAllowedOriginIsAnswered checks that the preflight of
// an allowed origin is answered with the CORS headers.
func TestThePreflightOfAnAllowedOriginIsAnswered(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodOptions, "http://127.0.0.1:18080/v1/audio/transcriptions", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	req.Header.Set("Access-Control-Request-Method", "POST")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusNoContent)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("the allowed origin is %q, want %q", got, "http://localhost:5173")
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); got == "" {
		t.Fatal("the answer holds no allowed methods")
	}
	if got := rec.Header().Get("Access-Control-Max-Age"); got == "" {
		t.Fatal("the answer holds no max age")
	}
}

// TestAnAllowedRequestHoldsTheAllowOriginHeader checks that a request of an
// allowed origin reaches the handler and that the answer allows the origin.
func TestAnAllowedRequestHoldsTheAllowOriginHeader(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Origin", "http://localhost:5173")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("the allowed origin is %q, want %q", got, "http://localhost:5173")
	}
}

// TestAWildcardNeverMatches checks that the version 1 of the server does not
// support a wildcard in the list of the origins.
func TestAWildcardNeverMatches(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://*.example"}})
	if !policy.Empty() {
		t.Fatal("the wildcard is in the policy")
	}
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Origin", "http://app.example")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
}

// TestTheOriginMatchesTheDefaultPortOfItsScheme checks that the origin of the
// default port of its scheme and the origin without a port are the same.
func TestTheOriginMatchesTheDefaultPortOfItsScheme(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"https://app.example"}})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Origin", "https://app.example:443")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestTheOriginNeedsTheSamePort checks that the port of the origin must be
// the port of the list.
func TestTheOriginNeedsTheSamePort(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Origin", "http://localhost:5174")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
}

// TestThePortOfTheOriginIsComparedAsANumber checks that two ports that hold
// the same number are the same port, whatever the leading zeros.
func TestThePortOfTheOriginIsComparedAsANumber(t *testing.T) {
	policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{"http://localhost:5173"}})
	handler := RequireOrigin(policy)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Origin", "http://localhost:05173")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestAMalformedPortNeverMatches checks that a port that is not a number in
// 1..65535 is refused, in the list of the origins and in the request.
func TestAMalformedPortNeverMatches(t *testing.T) {
	for _, value := range []string{
		"http://localhost:abc",
		"http://localhost:0",
		"http://localhost:70000",
		"http://localhost:+5173",
		"http://localhost:",
	} {
		policy := NewOriginPolicy(OriginOptions{AllowedOrigins: []string{value, "http://localhost:5173"}})
		handler := RequireOrigin(policy)(okHandler())
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
		req.Header.Set("Origin", value)
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("the origin %q got the status %d, want %d", value, rec.Code, http.StatusForbidden)
		}
	}
}
