package ws

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// RealtimeOptions configures the realtime WebSocket endpoint.
type RealtimeOptions struct {
	Auth      middleware.Authenticator
	Origins   *middleware.OriginPolicy
	Tickets   *TicketStore
	Session   RealtimeSessionOptions
	Lifecycle context.Context
}

// RealtimeHandler authenticates and upgrades realtime connections.
func RealtimeHandler(opts RealtimeOptions) http.Handler {
	lifecycle := opts.Lifecycle
	if lifecycle == nil {
		lifecycle = context.Background()
	}
	proceed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		offer, err := ParseOffer(r.Header.Values("Sec-WebSocket-Protocol"))
		if err != nil || !validProtocols(r.Header.Values("Sec-WebSocket-Protocol")) {
			middleware.WriteError(w, r, 400, speech.CodeInvalidArgument, "invalid websocket offer")
			return
		}
		authPresent := len(r.Header.Values("Authorization")) > 0
		if !authPresent && offer.Ticket == "" {
			middleware.WriteError(w, r, 401, speech.CodeUnauthenticated, "missing or invalid credentials")
			return
		}
		origins := r.Header.Values("Origin")
		if len(origins) > 0 && (len(origins) != 1 || strings.TrimSpace(origins[0]) == "" || !opts.Origins.Allowed(origins[0])) {
			middleware.WriteError(w, r, 403, speech.CodeForbidden, "origin not allowed")
			return
		}
		if !validHandshake(r) {
			middleware.WriteError(w, r, 400, speech.CodeInvalidArgument, "invalid websocket handshake")
			return
		}
		if opts.Session.Runtime == nil {
			middleware.WriteError(w, r, 503, speech.CodeUnavailable, "service unavailable")
			return
		}
		if !authPresent && (opts.Tickets == nil || opts.Tickets.ConsumeOffer(offer) != nil) {
			middleware.WriteError(w, r, 401, speech.CodeUnauthenticated, "missing or invalid credentials")
			return
		}
		// The offer included the exact protocol. Only pass that selection to
		// the upgrader, which otherwise echoes case-insensitive matches.
		upgrade := r.Clone(r.Context())
		upgrade.Header.Set("Sec-WebSocket-Protocol", Subprotocol)
		conn, err := websocket.Accept(w, upgrade, &websocket.AcceptOptions{Subprotocols: []string{Subprotocol}, InsecureSkipVerify: true})
		if err != nil {
			return
		}
		serveRealtimeSession(lifecycle, conn, opts.Session)
	})
	authorized := middleware.RequireScopes(opts.Auth, middleware.ScopeInference)(proceed)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/realtime" {
			middleware.WriteError(w, r, 404, speech.CodeModelNotFound, "route not found")
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			middleware.WriteError(w, r, 405, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		auth := r.Header.Values("Authorization")
		if len(auth) > 0 {
			if len(auth) != 1 || strings.TrimSpace(auth[0]) == "" {
				middleware.WriteError(w, r, 401, speech.CodeUnauthenticated, "missing or invalid credentials")
				return
			}
			authorized.ServeHTTP(w, r)
			return
		}
		proceed.ServeHTTP(w, r)
	})
}

func validProtocols(values []string) bool {
	seen := map[string]bool{}
	for _, v := range values {
		for _, p := range strings.Split(v, ",") {
			p = strings.TrimSpace(p)
			if !httpToken(p) || seen[p] {
				return false
			}
			seen[p] = true
		}
	}
	return len(seen) > 0
}
func httpToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("!#$%&'*+-.^_`|~", rune(c)) {
			continue
		}
		return false
	}
	return true
}
func hasToken(values []string, target string) bool {
	for _, v := range values {
		for _, p := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(p), target) {
				return true
			}
		}
	}
	return false
}
func validHandshake(r *http.Request) bool {
	if r.ProtoMajor != 1 || r.ProtoMinor < 1 || !hasToken(r.Header.Values("Connection"), "upgrade") || !hasToken(r.Header.Values("Upgrade"), "websocket") {
		return false
	}
	version := r.Header.Values("Sec-WebSocket-Version")
	key := r.Header.Values("Sec-WebSocket-Key")
	if len(version) != 1 || version[0] != "13" || len(key) != 1 {
		return false
	}
	raw := strings.TrimSpace(key[0])
	decoded, err := base64.StdEncoding.Strict().DecodeString(raw)
	return err == nil && len(decoded) == 16 && base64.StdEncoding.EncodeToString(decoded) == raw
}
