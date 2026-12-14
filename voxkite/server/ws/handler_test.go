package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func handlerAuth(_ context.Context, token string) (middleware.Scopes, error) {
	switch token {
	case "good":
		return middleware.NewScopes(middleware.ScopeInference), nil
	case "limited":
		return middleware.NewScopes(), nil
	default:
		return nil, speech.ErrUnauthenticated
	}
}
func TestRealtimeHandlerLoopback(t *testing.T) {
	store := NewTicketStore(TicketStoreOptions{})
	lifecycle, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := &testSession{events: make(chan speech.Event, 4), frames: make(chan speech.AudioFrame, 2), closed: make(chan struct{}), canceled: make(chan struct{}, 1)}
	opts := RealtimeOptions{Auth: handlerAuth, Tickets: store, Session: RealtimeSessionOptions{Runtime: &testRuntime{session: s}}, Lifecycle: lifecycle, Origins: middleware.NewOriginPolicy(middleware.OriginOptions{AllowedOrigins: []string{"https://allowed.example"}})}
	mux := http.NewServeMux()
	mux.Handle("/v1/realtime/tickets", TicketHandler(store, handlerAuth))
	mux.Handle("/", RealtimeHandler(opts))
	srv := httptest.NewServer(mux)
	defer srv.Close()
	issue := func() string {
		t.Helper()
		req, _ := http.NewRequest("POST", srv.URL+"/v1/realtime/tickets", nil)
		req.Header.Set("Authorization", "Bearer good")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var v struct {
			Ticket string `json:"ticket"`
		}
		if resp.StatusCode != 201 {
			t.Fatal(resp.Status)
		}
		if err = json.NewDecoder(resp.Body).Decode(&v); err != nil {
			t.Fatal(err)
		}
		return v.Ticket
	}
	dial := func(protocols []string, h http.Header) (*websocket.Conn, *http.Response, error) {
		t.Helper()
		ctx, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		return websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/realtime", &websocket.DialOptions{Subprotocols: protocols, HTTPHeader: h})
	}
	ticket := issue()
	for _, tc := range []struct {
		name, auth string
		status     int
	}{{"invalid", "Bearer invalid", 401}, {"scope", "Bearer limited", 403}, {"empty", "", 401}} {
		t.Run(tc.name, func(t *testing.T) {
			h := http.Header{"Authorization": []string{tc.auth}}
			c, r, e := dial([]string{Subprotocol, TicketPrefix + ticket}, h)
			if c != nil {
				c.CloseNow()
			}
			if e == nil || r == nil || r.StatusCode != tc.status {
				t.Fatalf("response %v error %v", r, e)
			}
		})
	}
	for _, origin := range []string{"", "null", "https://denied.example"} {
		h := http.Header{"Origin": []string{origin}}
		c, r, e := dial([]string{Subprotocol, TicketPrefix + ticket}, h)
		if c != nil {
			c.CloseNow()
		}
		if e == nil || r.StatusCode != 403 {
			t.Fatalf("origin %q: %v %v", origin, r, e)
		}
	}
	c, r, e := dial([]string{Subprotocol, TicketPrefix + ticket}, nil)
	if e != nil {
		t.Fatalf("ticket: %v %v", r, e)
	}
	if c.Subprotocol() != Subprotocol {
		t.Fatal(c.Subprotocol())
	}
	c.CloseNow()
	c, r, e = dial([]string{Subprotocol, TicketPrefix + ticket}, nil)
	if c != nil {
		c.CloseNow()
	}
	if e == nil || r.StatusCode != 401 {
		t.Fatalf("replay: %v %v", r, e)
	}
	c, r, e = dial([]string{strings.ToUpper(Subprotocol), Subprotocol}, http.Header{"Authorization": []string{"Bearer good"}, "Origin": []string{"https://allowed.example"}})
	if e != nil {
		t.Fatalf("bearer: %v %v", r, e)
	}
	defer c.CloseNow()
	if c.Subprotocol() != Subprotocol {
		t.Fatalf("selected protocol %q, want %q", c.Subprotocol(), Subprotocol)
	}
	ctx, stop := context.WithTimeout(context.Background(), 3*time.Second)
	defer stop()
	if err := c.Write(ctx, websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"create","payload":{"model":"m"}}`)); err != nil {
		t.Fatal(err)
	}
	_, b, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(b), "session.created") {
		t.Fatalf("event %s %v", b, err)
	}
	cancel()
	select {
	case <-s.closed:
	case <-ctx.Done():
		t.Fatal("session not closed")
	}
}

func TestRealtimePreflightDoesNotConsume(t *testing.T) {
	store := NewTicketStore(TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatal(err)
	}
	handler := RealtimeHandler(RealtimeOptions{Tickets: store, Session: RealtimeSessionOptions{Runtime: &testRuntime{}}})
	req := httptest.NewRequest("GET", "http://example/v1/realtime", nil)
	req.Header.Set("Sec-WebSocket-Protocol", Subprotocol+", "+TicketPrefix+ticket)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != 400 {
		t.Fatalf("malformed handshake: %d", w.Code)
	}
	if err := store.ConsumeOffer(Offer{Protocol: Subprotocol, Ticket: ticket}); err != nil {
		t.Fatalf("ticket consumed: %v", err)
	}
}

func TestRealtimeHTTPValidation(t *testing.T) {
	store := NewTicketStore(TicketStoreOptions{})
	ticket, err := store.Issue()
	if err != nil {
		t.Fatal(err)
	}
	handler := RealtimeHandler(RealtimeOptions{Tickets: store})
	server := httptest.NewServer(handler)
	defer server.Close()
	request := func(path, method string, headers http.Header, want int) {
		t.Helper()
		req, err := http.NewRequest(method, server.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header = headers.Clone()
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s %s: got %s, want %d", method, path, resp.Status, want)
		}
		if want == 405 && resp.Header.Get("Allow") != "GET" {
			t.Fatal("missing Allow")
		}
	}
	headers := http.Header{"Sec-Websocket-Protocol": {Subprotocol + ", " + TicketPrefix + ticket}, "Connection": {"Upgrade"}, "Upgrade": {"websocket"}, "Sec-Websocket-Version": {"13"}, "Sec-Websocket-Key": {"MDEyMzQ1Njc4OWFiY2RlZg=="}}
	request("/other", "GET", headers, 404)
	request("/v1/realtime", "POST", headers, 405)
	bad := headers.Clone()
	bad.Set("Sec-Websocket-Key", "bad")
	request("/v1/realtime", "GET", bad, 400)
	bad = headers.Clone()
	bad.Set("Origin", "https://example.com")
	request("/v1/realtime", "GET", bad, 403)
	bad = headers.Clone()
	bad["Origin"] = []string{"https://example.com", "https://example.com"}
	request("/v1/realtime", "GET", bad, 403)
	request("/v1/realtime", "GET", headers, 503)
	if err := store.ConsumeOffer(Offer{Protocol: Subprotocol, Ticket: ticket}); err != nil {
		t.Fatalf("preflight consumed ticket: %v", err)
	}
}
