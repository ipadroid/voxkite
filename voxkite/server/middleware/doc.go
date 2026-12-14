// Package middleware implements the HTTP middleware layer of the Voxkite
// server.
//
// The layer holds the checks that every request passes before it reaches a
// handler: the Host allowlist, the browser origin policy, the bearer scopes,
// the body limit, the request identifier and the redaction of the request
// log. Every middleware is a plain net/http middleware and may be used on its
// own; Chain composes them.
//
// The rules come from Voxkite-design/docs/SECURITY.md and
// Voxkite-design/docs/API.md:
//
//   - The Host header of the request must be in the allowlist, otherwise the
//     request is rejected with 421 Misdirected Request. The match is exact:
//     the case and the port of the host are part of the value.
//   - The Host check runs before the authentication and before the origin
//     check, so that a request cannot use the identity of a reverse proxy to
//     bypass the origin policy.
//   - A browser origin must be in the allowlist. "Origin: null" is never
//     accepted and an empty allowlist rejects every browser origin.
//   - A protected route needs a bearer credential that grants the scope of
//     the route: no credential is 401 UNAUTHENTICATED, an insufficient scope
//     is 403 FORBIDDEN.
//   - A body that is larger than the limit is rejected with 413.
//   - Every request carries an identifier that the client may set and that
//     the server echoes in the response and in the log.
//   - The request log holds no credential, no ticket, no transcript, no
//     audio and no local path that carries the name of the user. The errors
//     are logged by their fixed code only.
//
// The package depends on the standard library and on
// github.com/ipadroid/voxkite/pkg/speech only. The error codes are the ones
// of pkg/speech: the package never defines a code of its own.
//
// # The order of the chain
//
// The order of Voxkite-design/docs/API.md is kept: the Host check, then the
// authentication and the scope, then the origin check, then the handler.
//
//	Chain(handler,
//	    RequestID(),
//	    RequestLogger(logger, redactor),
//	    HostAllowlist(allowedHosts),
//	    RequireScopes(authenticator, scope),
//	    RequireOrigin(policy),
//	    LimitBody(maxUploadBytes),
//	)
//
// The request identifier comes first so that every answer and every log
// line holds it. The Host check comes before the authentication, so that a
// request cannot use the identity of a reverse proxy to bypass the origin
// policy. The CORS preflight of a browser carries no credential: the
// authentication lets it pass and the origin check answers it.
package middleware
