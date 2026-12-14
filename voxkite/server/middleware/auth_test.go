package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestARequestWithoutACredentialIsRefusedWith401 checks that a protected
// route refuses a request that holds no credential.
func TestARequestWithoutACredentialIsRefusedWith401(t *testing.T) {
	handler := RequireScopes(staticAuth(), ScopeInference)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusUnauthorized)
	}
	body := decodeError(t, rec)
	if body.Code != speech.CodeUnauthenticated {
		t.Fatalf("the code is %q, want %q", body.Code, speech.CodeUnauthenticated)
	}
}

// TestAMalformedAuthorizationHeaderIsRefusedWith401 checks that a header that
// is not a bearer credential is refused.
func TestAMalformedAuthorizationHeaderIsRefusedWith401(t *testing.T) {
	handler := RequireScopes(staticAuth(), ScopeInference)(okHandler())
	for _, header := range []string{"", "Bearer", "Bearer ", "Basic dXNlcjpwYXNz", "Bearer a b"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("the status of the header %q is %d, want %d", header, rec.Code, http.StatusUnauthorized)
		}
	}
}

// TestAnInvalidCredentialIsRefusedWith401 checks that a credential that the
// authenticator refuses is answered with 401.
func TestAnInvalidCredentialIsRefusedWith401(t *testing.T) {
	handler := RequireScopes(staticAuth(), ScopeInference)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

// TestTheSchemeOfTheCredentialIsCaseInsensitive checks that the scheme of the
// Authorization header is read as RFC 6750 requires.
func TestTheSchemeOfTheCredentialIsCaseInsensitive(t *testing.T) {
	handler := RequireScopes(staticAuth(), ScopeInference)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Authorization", "bearer inference-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestACredentialWithAnInsufficientScopeIsRefusedWith403 checks that an
// inference credential does not reach an admin route.
func TestACredentialWithAnInsufficientScopeIsRefusedWith403(t *testing.T) {
	handler := RequireScopes(staticAuth(), ScopeAdmin)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/system/resources", nil)
	req.Header.Set("Authorization", "Bearer inference-token")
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

// TestACredentialWithTheRightScopePasses checks that a credential that grants
// the scope reaches the handler.
func TestACredentialWithTheRightScopePasses(t *testing.T) {
	handler := RequireScopes(staticAuth(), ScopeAdmin)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/system/resources", nil)
	req.Header.Set("Authorization", "Bearer admin-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusOK)
	}
}

// TestTheScopesAreNotImplied checks that a credential that holds the admin
// scope does not reach a route that needs the inference scope.
func TestTheScopesAreNotImplied(t *testing.T) {
	handler := RequireScopes(staticAuth(), ScopeInference)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Authorization", "Bearer admin-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusForbidden)
	}
}

// TestANilAuthenticatorRefusesEveryRequest checks that a chain without an
// authenticator refuses every protected request.
func TestANilAuthenticatorRefusesEveryRequest(t *testing.T) {
	handler := RequireScopes(nil, ScopeInference)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Authorization", "Bearer inference-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the status is %d, want %d", rec.Code, http.StatusUnauthorized)
	}
}

// TestTheTokenNeverReachesTheAnswer checks that the refusal does not echo the
// credential.
func TestTheTokenNeverReachesTheAnswer(t *testing.T) {
	handler := RequireScopes(staticAuth(), ScopeInference)(okHandler())
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:18080/v1/models", nil)
	req.Header.Set("Authorization", "Bearer wrong-token")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if body := rec.Body.String(); contains(body, "wrong-token") {
		t.Fatalf("the answer holds the credential: %s", body)
	}
}
