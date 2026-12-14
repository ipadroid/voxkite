package middleware

import (
	"net/http"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// HostAllowlist returns the middleware that rejects the requests whose Host
// header is not in the allowed list.
//
// The match is exact: the case and the port of the host are part of the
// value, so "example.com" and "example.com:8443" are two different hosts
// and "EXAMPLE.com" is not "example.com". An empty allowlist refuses every
// request.
//
// A refused request is answered with 421 Misdirected Request. The response
// neither redirects nor echoes the allowlist.
//
// The middleware never reads the X-Forwarded-* headers: a reverse proxy that
// the operator trusts must rewrite the Host header itself. See
// Voxkite-design/docs/SECURITY.md, "Host 校验与 DNS rebinding".
func HostAllowlist(allowed []string) Middleware {
	hosts := make(map[string]struct{}, len(allowed))
	for _, host := range allowed {
		if host == "" {
			continue
		}
		hosts[host] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := hosts[r.Host]; !ok {
				WriteError(w, r, http.StatusMisdirectedRequest, speech.CodeInvalidArgument, "host not allowed")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
