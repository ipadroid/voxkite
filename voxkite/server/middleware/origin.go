package middleware

import (
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// OriginOptions configures the browser origin policy.
type OriginOptions struct {
	// AllowedOrigins holds the origins the server accepts, each written as
	// scheme://host[:port]. The match is exact: a wildcard, a subdomain
	// pattern and a suffix pattern are not supported and never match.
	AllowedOrigins []string
	// AllowedMethods holds the methods of a preflight answer. It defaults
	// to GET, POST and OPTIONS.
	AllowedMethods []string
	// AllowedHeaders holds the headers of a preflight answer. It defaults
	// to Authorization, Content-Type and X-Request-Id.
	AllowedHeaders []string
	// MaxAgeSeconds is the lifetime of a preflight answer. It defaults to
	// 600 seconds.
	MaxAgeSeconds int
}

// origin is a parsed browser origin.
type origin struct {
	scheme string
	host   string
	port   string
}

// OriginPolicy is the set of the browser origins the server accepts.
type OriginPolicy struct {
	allowed        []origin
	allowedMethods string
	allowedHeaders string
	maxAge         int
}

// NewOriginPolicy returns the policy of the given options.
//
// An empty list of allowed origins refuses every browser origin: the server
// does not offer a default and does not allow the loopback implicitly.
func NewOriginPolicy(opts OriginOptions) *OriginPolicy {
	methods := opts.AllowedMethods
	if len(methods) == 0 {
		methods = []string{http.MethodGet, http.MethodPost, http.MethodOptions}
	}
	headers := opts.AllowedHeaders
	if len(headers) == 0 {
		headers = []string{"Authorization", "Content-Type", RequestIDHeader}
	}
	maxAge := opts.MaxAgeSeconds
	if maxAge <= 0 {
		maxAge = 600
	}
	policy := &OriginPolicy{
		allowedMethods: strings.Join(methods, ", "),
		allowedHeaders: strings.Join(headers, ", "),
		maxAge:         maxAge,
	}
	for _, value := range opts.AllowedOrigins {
		parsed, ok := parseOrigin(value)
		if !ok {
			// A wildcard or a malformed entry never matches. The version 1
			// of the server does not support a wildcard.
			continue
		}
		policy.allowed = append(policy.allowed, parsed)
	}
	return policy
}

// Allowed reports whether the value of the Origin header is accepted.
//
// The value "null" is never accepted, not even when the allowlist holds it.
func (p *OriginPolicy) Allowed(value string) bool {
	if p == nil {
		return false
	}
	if isNullOrigin(value) {
		return false
	}
	parsed, ok := parseOrigin(value)
	if !ok {
		return false
	}
	for _, candidate := range p.allowed {
		if candidate == parsed {
			return true
		}
	}
	return false
}

// Empty reports whether the policy refuses every browser origin.
func (p *OriginPolicy) Empty() bool {
	return p == nil || len(p.allowed) == 0
}

// RequireOrigin returns the middleware that enforces the browser origin
// policy.
//
// A request without an Origin header is not a browser request and passes.
// A request with an Origin header must name an allowed origin: the CORS
// preflight and the WebSocket upgrade of a refused origin are rejected with
// 403 FORBIDDEN. The preflight of an allowed origin is answered here with
// 204 and the CORS headers, because a preflight carries no credential.
//
// See Voxkite-design/docs/SECURITY.md, "网络暴露与来源校验".
func RequireOrigin(policy *OriginPolicy) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			value := strings.TrimSpace(r.Header.Get("Origin"))
			if value == "" {
				next.ServeHTTP(w, r)
				return
			}
			if !policy.Allowed(value) {
				WriteError(w, r, http.StatusForbidden, speech.CodeForbidden, "origin not allowed")
				return
			}
			if isPreflight(r) {
				writePreflight(w, r, policy, value)
				return
			}
			writeAllowOrigin(w, value)
			next.ServeHTTP(w, r)
		})
	}
}

// isPreflight reports whether the request is a CORS preflight.
func isPreflight(r *http.Request) bool {
	return r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != ""
}

// writePreflight answers a CORS preflight of an allowed origin.
func writePreflight(w http.ResponseWriter, r *http.Request, policy *OriginPolicy, value string) {
	header := w.Header()
	header.Set("Access-Control-Allow-Origin", value)
	header.Set("Access-Control-Allow-Methods", policy.allowedMethods)
	header.Set("Access-Control-Allow-Headers", policy.allowedHeaders)
	header.Set("Access-Control-Max-Age", strconv.Itoa(policy.maxAge))
	addVary(header, "Origin")
	w.WriteHeader(http.StatusNoContent)
}

// writeAllowOrigin writes the CORS header of an allowed origin.
func writeAllowOrigin(w http.ResponseWriter, value string) {
	header := w.Header()
	header.Set("Access-Control-Allow-Origin", value)
	addVary(header, "Origin")
}

// addVary adds a value to the Vary header of the response.
func addVary(header http.Header, value string) {
	for _, existing := range header.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), value) {
				return
			}
		}
	}
	header.Add("Vary", value)
}

// isNullOrigin reports whether the value of the Origin header is the null
// origin of a sandboxed frame or of a local file.
func isNullOrigin(value string) bool {
	return strings.EqualFold(strings.TrimSpace(value), "null")
}

// parseOrigin parses the value of an Origin header.
//
// The value must hold a scheme, a host and an optional port. The scheme and
// the host are compared in lower case, because they are case insensitive;
// the port is compared as a number, and the default port of the scheme is
// the same as no port at all.
func parseOrigin(value string) (origin, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, " \t\r\n,") {
		return origin{}, false
	}
	if strings.Contains(value, "*") {
		// The version 1 of the server does not support a wildcard.
		return origin{}, false
	}
	sep := strings.Index(value, "://")
	if sep <= 0 {
		return origin{}, false
	}
	scheme := strings.ToLower(value[:sep])
	rest := value[sep+3:]
	if rest == "" || strings.ContainsAny(rest, "/?#@") {
		return origin{}, false
	}
	host := rest
	port := ""
	if h, p, err := net.SplitHostPort(rest); err == nil {
		if p == "" {
			// A colon without a port is malformed.
			return origin{}, false
		}
		host = h
		port = p
	} else if strings.HasPrefix(rest, "[") {
		// An IPv6 address without a port.
		if !strings.HasSuffix(rest, "]") {
			return origin{}, false
		}
		host = rest[1 : len(rest)-1]
	} else if strings.Contains(rest, ":") {
		// A host with a malformed port.
		return origin{}, false
	}
	if host == "" {
		return origin{}, false
	}
	number, ok := normalizePort(scheme, port)
	if !ok {
		return origin{}, false
	}
	return origin{
		scheme: scheme,
		host:   strings.ToLower(host),
		port:   number,
	}, true
}

// normalizePort returns the port of an origin in its canonical decimal form,
// so that the ports are compared as numbers. The default port of the scheme is
// the same as no port at all.
//
// A port that is not a decimal number between 1 and 65535 is refused.
func normalizePort(scheme, port string) (string, bool) {
	if port == "" {
		return "", true
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return "", false
		}
	}
	number, err := strconv.Atoi(port)
	if err != nil || number < 1 || number > 65535 {
		return "", false
	}
	switch {
	case scheme == "http" && number == 80:
		return "", true
	case scheme == "https" && number == 443:
		return "", true
	default:
		return strconv.Itoa(number), true
	}
}
