package middleware

import (
	"context"
	"net/http"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Scope is an authorization scope of a bearer credential.
type Scope string

const (
	// ScopeInference grants the inference routes.
	ScopeInference Scope = "inference"
	// ScopeAdmin grants the administration routes.
	ScopeAdmin Scope = "admin"
)

// Scopes is the set of the scopes a credential grants.
type Scopes map[Scope]struct{}

// NewScopes returns the set that holds the given scopes.
func NewScopes(scopes ...Scope) Scopes {
	set := make(Scopes, len(scopes))
	for _, scope := range scopes {
		if scope == "" {
			continue
		}
		set[scope] = struct{}{}
	}
	return set
}

// Has reports whether the set grants the scope.
func (s Scopes) Has(scope Scope) bool {
	if s == nil {
		return false
	}
	_, ok := s[scope]
	return ok
}

// Grants reports whether the set grants every scope of the list.
func (s Scopes) Grants(scopes ...Scope) bool {
	for _, scope := range scopes {
		if !s.Has(scope) {
			return false
		}
	}
	return true
}

// Authenticator validates a bearer token and returns the scopes it grants.
//
// The middleware never decides how a token is valid: the caller injects the
// check, so that the token format stays the one of the deployment. The
// authenticator returns a *speech.Error with the code
// speech.CodeUnauthenticated when the credential is invalid; any other error
// is a failure of the server.
type Authenticator func(ctx context.Context, token string) (Scopes, error)

// RequireScopes returns the middleware that requires the scopes of the
// credential of the request.
//
// A request without a usable credential is rejected with 401
// UNAUTHENTICATED. A credential that does not grant every required scope is
// rejected with 403 FORBIDDEN.
//
// The CORS preflight of a browser is not authenticated: it carries no
// credential by design and the origin check answers it. The request that
// follows the preflight is authenticated.
//
// The middleware does not imply a scope: a credential that holds the admin
// scope only does not reach the inference routes. The issuer of the
// credential decides which scopes it grants.
//
// The token never reaches the log and never reaches an error message.
func RequireScopes(auth Authenticator, required ...Scope) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if isPreflight(r) {
				next.ServeHTTP(w, r)
				return
			}
			if auth == nil {
				// Without an authenticator no credential can be valid.
				WriteError(w, r, http.StatusUnauthorized, speech.CodeUnauthenticated, "missing or invalid credentials")
				return
			}
			token, ok := bearerToken(r)
			if !ok {
				WriteError(w, r, http.StatusUnauthorized, speech.CodeUnauthenticated, "missing or invalid credentials")
				return
			}
			scopes, err := auth(r.Context(), token)
			if err != nil {
				code := speech.CodeOf(err)
				status := statusForCode(code)
				message := "missing or invalid credentials"
				if status == http.StatusInternalServerError {
					// The authenticator does not tell an invalid
					// credential from a failure of the server: the
					// invalid credential is the common case.
					status = http.StatusUnauthorized
					code = speech.CodeUnauthenticated
				} else if status != http.StatusUnauthorized {
					message = "the credential could not be verified"
				}
				WriteError(w, r, status, code, message)
				return
			}
			if !scopes.Grants(required...) {
				WriteError(w, r, http.StatusForbidden, speech.CodeForbidden, "insufficient scope")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// bearerToken returns the token of the Authorization header.
//
// The scheme is "Bearer" and it is case insensitive, as RFC 6750 requires. A
// header that does not hold exactly a scheme and a token is refused.
func bearerToken(r *http.Request) (string, bool) {
	header := r.Header.Get("Authorization")
	if header == "" {
		return "", false
	}
	fields := strings.Fields(header)
	if len(fields) != 2 {
		return "", false
	}
	if !strings.EqualFold(fields[0], "Bearer") {
		return "", false
	}
	if fields[1] == "" {
		return "", false
	}
	return fields[1], true
}
