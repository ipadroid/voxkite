package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func ticketAuth(_ context.Context, token string) (middleware.Scopes, error) {
	switch token {
	case "inference":
		return middleware.NewScopes(middleware.ScopeInference), nil
	case "admin":
		return middleware.NewScopes(middleware.ScopeAdmin), nil
	default:
		return nil, speech.NewError(speech.CodeUnauthenticated, "invalid")
	}
}

func ticketRequest(h http.Handler, method, path, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestTicketHTTPResponseAndExpiry(t *testing.T) {
	store, clk := newTestStore(t, TicketStoreOptions{TTL: 2500 * time.Millisecond})
	h := TicketHandler(store, ticketAuth)
	issue := func() string {
		t.Helper()
		w := ticketRequest(h, "POST", "/v1/realtime/tickets", "inference")
		if w.Code != 201 || w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("unexpected response: %d %v %s", w.Code, w.Header(), w.Body)
		}
		var body struct {
			Ticket    string `json:"ticket"`
			ExpiresIn int    `json:"expires_in"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Ticket == "" || body.ExpiresIn != 2 {
			t.Fatalf("invalid body: %+v, %v", body, err)
		}
		for _, values := range w.Header() {
			for _, v := range values {
				if strings.Contains(v, body.Ticket) {
					t.Fatal("ticket leaked in header")
				}
			}
		}
		return body.Ticket
	}
	first := issue()
	if err := store.Consume(first); err != nil {
		t.Fatalf("consume: %v", err)
	}
	if err := store.Consume(first); err == nil {
		t.Fatal("replay succeeded")
	}
	second := issue()
	clk.Advance(2500 * time.Millisecond)
	if err := store.Consume(second); err == nil {
		t.Fatal("expired ticket accepted")
	}
}

func TestTicketHTTPErrors(t *testing.T) {
	normal, _ := newTestStore(t, TicketStoreOptions{})
	full, _ := newTestStore(t, TicketStoreOptions{MaxEntries: 1})
	if _, err := full.Issue(); err != nil {
		t.Fatal(err)
	}
	broken, _ := newTestStore(t, TicketStoreOptions{Rand: failingReader{}})
	tests := []struct {
		name, method, path, token string
		status                    int
		code                      speech.Code
		store                     *TicketStore
		allow                     string
	}{
		{"missing", "POST", "/v1/realtime/tickets", "", 401, speech.CodeUnauthenticated, normal, ""},
		{"invalid", "POST", "/v1/realtime/tickets", "wrong", 401, speech.CodeUnauthenticated, normal, ""},
		{"scope", "POST", "/v1/realtime/tickets", "admin", 403, speech.CodeForbidden, normal, ""},
		{"path", "POST", "/v1/realtime/tickets/", "inference", 404, speech.CodeModelNotFound, normal, ""},
		{"method", "GET", "/v1/realtime/tickets", "inference", 405, speech.CodeInvalidArgument, normal, "POST"},
		{"nil", "POST", "/v1/realtime/tickets", "inference", 503, speech.CodeUnavailable, nil, ""},
		{"full", "POST", "/v1/realtime/tickets", "inference", 429, speech.CodeResourceExhausted, full, ""},
		{"random", "POST", "/v1/realtime/tickets", "inference", 500, speech.CodeInternal, broken, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			before := tt.store.Len()
			w := ticketRequest(TicketHandler(tt.store, ticketAuth), tt.method, tt.path, tt.token)
			var body struct {
				Error struct {
					Code speech.Code `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if w.Code != tt.status || body.Error.Code != tt.code || w.Header().Get("Allow") != tt.allow {
				t.Fatalf("got %d %s %v", w.Code, w.Body, w.Header())
			}
			if tt.store.Len() != before {
				t.Fatal("failed request changed store")
			}
			if strings.Contains(w.Body.String(), firstTestTicket()) || strings.Contains(w.Header().Clone().Get("Location"), firstTestTicket()) {
				t.Fatal("ticket leaked")
			}
		})
	}
}

func TestTicketHTTPDefaultTTLAndRepeatedCapacity(t *testing.T) {
	store, _ := newTestStore(t, TicketStoreOptions{MaxEntries: 1})
	h := TicketHandler(store, ticketAuth)
	w := ticketRequest(h, "POST", "/v1/realtime/tickets", "inference")
	var body struct {
		Ticket    string `json:"ticket"`
		ExpiresIn int    `json:"expires_in"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != http.StatusCreated || body.ExpiresIn != 30 {
		t.Fatalf("response: %d %s, %v", w.Code, w.Body, err)
	}
	for i := 0; i < 2; i++ {
		w = ticketRequest(h, "POST", "/v1/realtime/tickets", "inference")
		if w.Code != http.StatusTooManyRequests || strings.Contains(w.Body.String(), body.Ticket) {
			t.Fatalf("response: %d %s", w.Code, w.Body)
		}
		for _, values := range w.Header() {
			for _, value := range values {
				if strings.Contains(value, body.Ticket) {
					t.Fatal("ticket leaked in header")
				}
			}
		}
	}
}
