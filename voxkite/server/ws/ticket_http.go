package ws

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// TicketHandler issues one-time realtime tickets after inference authorization.
func TicketHandler(store *TicketStore, auth middleware.Authenticator) http.Handler {
	issue := middleware.RequireScopes(auth, middleware.ScopeInference)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			middleware.WriteError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
			return
		}
		ticket, err := store.Issue()
		if err != nil {
			if speech.CodeOf(err) == speech.CodeResourceExhausted {
				middleware.WriteError(w, r, http.StatusTooManyRequests, speech.CodeResourceExhausted, "resource exhausted")
			} else {
				middleware.WriteError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal error")
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		if err := json.NewEncoder(w).Encode(struct {
			Ticket    string `json:"ticket"`
			ExpiresIn int64  `json:"expires_in"`
		}{Ticket: ticket, ExpiresIn: int64(store.TTL() / time.Second)}); err != nil {
			// The response is already committed, and the ticket will expire.
			return
		}
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.URL.Path != "/v1/realtime/tickets" {
			middleware.WriteError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "route not found")
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", http.MethodPost)
			middleware.WriteError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		issue.ServeHTTP(w, r)
	})
}
