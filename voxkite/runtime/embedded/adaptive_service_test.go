package embedded

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/server/httpapi"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
)

func TestAdaptiveServiceLoopback(t *testing.T) {
	clk := mock.NewFakeClock(time.Unix(0, 0))
	rt := newTestRuntime(t, func(o *Options) { o.Config.Adaptive.Enabled = true; o.Clock = clk })
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = httpapi.ServiceHandler(httpapi.ServiceOptions{
		AllowedHosts: []string{srv.Listener.Addr().String()},
		Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
			if token == "test" {
				return middleware.NewScopes(middleware.ScopeInference), nil
			}
			return nil, speech.ErrUnauthenticated
		},
		Transcriptions: httpapi.TranscriptionsOptions{Runtime: rt}, Realtime: ws.RealtimeSessionOptions{Runtime: rt},
	})
	srv.Start()
	defer srv.Close()
	client := &http.Client{Timeout: 5 * time.Second}
	wav := speechWAV(t, 16000)
	rest := func(want int) {
		t.Helper()
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		if err := mw.WriteField("model", mockASRModelID); err != nil {
			t.Fatal(err)
		}
		if err := mw.WriteField("mode", "raw"); err != nil {
			t.Fatal(err)
		}
		part, err := mw.CreateFormFile("file", "speech.wav")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = part.Write(wav); err != nil {
			t.Fatal(err)
		}
		if err = mw.Close(); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, srv.URL+"/v1/audio/transcriptions", &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", mw.FormDataContentType())
		req.Header.Set("Authorization", "Bearer test")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != want {
			t.Fatalf("REST status %d want %d: %s", resp.StatusCode, want, data)
		}
		if want == 429 {
			var v struct {
				Error speech.ErrorBody `json:"error"`
			}
			if err := json.Unmarshal(data, &v); err != nil {
				t.Fatal(err)
			}
			id := resp.Header.Get(middleware.RequestIDHeader)
			if v.Error.Code != speech.CodeBackpressure || !v.Error.Retryable || id == "" || v.Error.RequestID != id || resp.Header.Get("Retry-After") != "" {
				t.Fatalf("REST error=%+v headers=%v", v.Error, resp.Header)
			}
		} else {
			var v map[string]json.RawMessage
			if err := json.Unmarshal(data, &v); err != nil {
				t.Fatal(err)
			}
			var text string
			if err := json.Unmarshal(v["text"], &text); err != nil || !strings.HasPrefix(text, "seg-") {
				t.Fatalf("REST payload %s: %v", data, err)
			}
		}
	}
	realtime := func(rejected bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		c, resp, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/realtime", &websocket.DialOptions{Subprotocols: []string{ws.Subprotocol}, HTTPHeader: http.Header{"Authorization": {"Bearer test"}}})
		if err != nil {
			t.Fatalf("dial: %v %v", resp, err)
		}
		defer c.CloseNow()
		if err := c.Write(ctx, websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"create-1","payload":{"model":"mock-asr","mode":"raw"}}`)); err != nil {
			t.Fatal(err)
		}
		_, data, err := c.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if rejected {
			var v struct {
				Error speech.ErrorBody `json:"error"`
				Type  string           `json:"type"`
			}
			if err := json.Unmarshal(data, &v); err != nil {
				t.Fatal(err)
			}
			if v.Type != "" || v.Error.Code != speech.CodeBackpressure || !v.Error.Retryable || v.Error.RequestID != "create-1" {
				t.Fatalf("WS error: %s", data)
			}
			_, next, err := c.Read(ctx)
			if err == nil || ctx.Err() != nil {
				t.Fatalf("expected closed connection, got %s: %v", next, err)
			}
		} else {
			var v struct {
				Type      string `json:"type"`
				SessionID string `json:"session_id"`
				RequestID string `json:"request_id"`
			}
			if err := json.Unmarshal(data, &v); err != nil {
				t.Fatal(err)
			}
			if v.Type != "session.created" || v.SessionID == "" || v.RequestID != "create-1" {
				t.Fatalf("WS created: %s", data)
			}
			command, err := json.Marshal(map[string]any{"v": 1, "type": "session.cancel", "request_id": "cancel-1", "session_id": v.SessionID})
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Write(ctx, websocket.MessageText, command); err != nil {
				t.Fatal(err)
			}
			_, data, err = c.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var end struct {
				Type      string `json:"type"`
				RequestID string `json:"request_id"`
			}
			if err := json.Unmarshal(data, &end); err != nil {
				t.Fatal(err)
			}
			if end.Type != "session.canceled" || end.RequestID != "cancel-1" {
				t.Fatalf("WS cancel: %s", data)
			}
		}
	}
	baseline := rt.budget.Snapshot().UsedBytes
	lease, err := rt.budget.Reserve(rt.opts.Budget.TotalBytes*9/10, resource.CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	pressured := rt.budget.Snapshot().UsedBytes
	before := rt.seq.Load()
	rest(429)
	realtime(true)
	if rt.seq.Load() != before || rt.budget.Snapshot().UsedBytes != pressured {
		t.Fatal("rejected requests created sessions or leaked budget")
	}
	lease.Release()
	rest(429)
	realtime(true)
	if rt.seq.Load() != before || rt.budget.Snapshot().UsedBytes != baseline {
		t.Fatal("dwell requests created sessions or leaked budget")
	}
	clk.Advance(rt.cfg.Adaptive.MinDwell.Std())
	rest(200)
	for i := 0; i < 3; i++ {
		realtime(false)
		deadline := time.Now().Add(2 * time.Second)
		for {
			rt.mu.Lock()
			remaining := len(rt.sessions)
			rt.mu.Unlock()
			used := rt.budget.Snapshot().UsedBytes
			if remaining == 0 && used == baseline {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("after session %d: tracked sessions=%d, used audio budget=%d (baseline %d)", i+1, remaining, used, baseline)
			}
			time.Sleep(time.Millisecond)
		}
	}
}
