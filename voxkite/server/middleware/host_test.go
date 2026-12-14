package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheHostAllowlistAcceptsAnAllowedHost checks that a request whose Host
// is in the list reaches the handler.
func TestTheHostAllowlistAcceptsAnAllowedHost(t *testing.T) {
	handler := HostAllowlist([]string{"127.0.0.1:18080", "localhost:18080"})(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestTheHostAllowlistRefusesAnUnknownHostWith421 checks that a request whose
// Host is not in the list is refused with 421.
func TestTheHostAllowlistRefusesAnUnknownHostWith421(t *testing.T) {
	handler := HostAllowlist([]string{"127.0.0.1:18080"})(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://attacker.example/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
	body := decodeError(t, rec)
	if body.Code != speech.CodeInvalidArgument {
		t.Fatalf("the code is %q, want %q", body.Code, speech.CodeInvalidArgument)
	}
	if body.RequestID == "" {
		t.Fatal("the error body holds no request id")
	}
}

// TestTheHostAllowlistRefusesACaseVariantOfTheHost checks that the match of
// the host is exact: the case is part of the value.
func TestTheHostAllowlistRefusesACaseVariantOfTheHost(t *testing.T) {
	handler := HostAllowlist([]string{"example.com"})(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://example.com/v1/models", nil)
	req.Host = "EXAMPLE.com"
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
}

// TestTheHostAllowlistRefusesAPortVariantOfTheHost checks that the port is
// part of the value of the host.
func TestTheHostAllowlistRefusesAPortVariantOfTheHost(t *testing.T) {
	handler := HostAllowlist([]string{"example.com"})(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://example.com:8443/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
}

// TestTheHostAllowlistRefusesEveryHostWhenTheListIsEmpty checks that an empty
// list refuses every request.
func TestTheHostAllowlistRefusesEveryHostWhenTheListIsEmpty(t *testing.T) {
	handler := HostAllowlist(nil)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
}

// TestTheHostAllowlistDoesNotEchoTheAllowedHosts checks that the answer does
// not hold the allowlist.
func TestTheHostAllowlistDoesNotEchoTheAllowedHosts(t *testing.T) {
	handler := HostAllowlist([]string{"127.0.0.1:18080", "localhost:18080"})(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://attacker.example/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	body := rec.Body.String()
	for _, host := range []string{"127.0.0.1:18080", "localhost:18080"} {
		if strings.Contains(body, host) {
			t.Fatalf("the answer holds the allowed host %q: %s", host, body)
		}
	}
	if got := rec.Header().Get("Location"); got != "" {
		t.Fatalf("the answer redirects to %q", got)
	}
}

// TestTheHostCheckRunsBeforeTheAuthentication checks that a request with an
// unknown host is refused with 421 even when it holds no credential: the
// host must not be checked after the identity of the client.
func TestTheHostCheckRunsBeforeTheAuthentication(t *testing.T) {
	handler := Chain(
		okHandler(),
		HostAllowlist([]string{"127.0.0.1:18080"}),
		RequireScopes(staticAuth(), ScopeInference),
	)
	req := httptest.NewRequest(http.MethodGet, "http://attacker.example/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusMisdirectedRequest {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusMisdirectedRequest)
	}
}
