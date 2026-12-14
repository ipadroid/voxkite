//go:build native

package main

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestNativeDiagnostic(t *testing.T) {
	start := time.Now()
	c := &nativeRealtime{diagnosticStart: start}
	c.recordDiagnosticMessage([]byte(`{"type":"error","payload":{"error":{"code":"BACKPRESSURE","message":"private"}}}`))
	c.recordDiagnosticMessage([]byte(`{"type":"session.completed"}`))
	c.recordDiagnosticReadError(websocket.CloseError{Code: websocket.StatusNormalClosure, Reason: "private"})
	c.recordDiagnosticWriteError(context.DeadlineExceeded)
	c.recordDiagnosticWriteError(errors.New("private"))
	d := c.diagnosticSnapshot()
	if d.event != "error" || d.code != "BACKPRESSURE" || d.closeClass != "normal" || d.writeClass != "deadline" || d.eventAt < 0 || d.closeAt < 0 || d.writeAt < 0 {
		t.Fatalf("unexpected diagnostic: %+v", d)
	}
	c2 := &nativeRealtime{diagnosticStart: start}
	c2.recordDiagnosticMessage([]byte(`{"type":"error","error":{"code":"private"}}`))
	c2.recordDiagnosticReadError(errors.New("private"))
	c2.recordDiagnosticWriteError(errors.New("private"))
	d = c2.diagnosticSnapshot()
	if d.code != "unknown" || d.closeClass != "unknown" || d.writeClass != "unknown" {
		t.Fatalf("unknown values leaked: %+v", d)
	}
	preCreate := &nativeRealtime{diagnosticStart: start}
	preCreate.recordDiagnosticMessage([]byte(`{"error":{"code":"MODEL_NOT_READY","message":"private"}}`))
	if d := preCreate.diagnosticSnapshot(); d.event != "error" || d.code != "MODEL_NOT_READY" {
		t.Fatalf("pre-create failure missing from diagnostic: %+v", d)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c2.recordDiagnosticMessage([]byte(`{"type":"session.canceled"}`))
			c2.recordDiagnosticReadError(context.Canceled)
			c2.recordDiagnosticWriteError(context.Canceled)
			_ = c2.diagnosticSnapshot()
		}()
	}
	wg.Wait()
}

type nativeSessionDiagnostic struct {
	event, code, closeClass, writeClass string
	eventAt, closeAt, writeAt           int64
}

func nativeErrorCode(code string) string {
	switch code {
	case "INVALID_ARGUMENT", "UNSUPPORTED", "MODEL_NOT_FOUND", "MODEL_NOT_READY", "RESOURCE_EXHAUSTED", "BACKPRESSURE", "DEADLINE_EXCEEDED", "CANCELED", "WORKER_LOST", "INTERNAL", "UNAUTHENTICATED", "FORBIDDEN", "SLOW_CONSUMER", "UNAVAILABLE", "ASSESSMENT_POLICY":
		return code
	default:
		return "unknown"
	}
}

func nativeIOClass(err error) string {
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure:
		return "normal"
	case websocket.StatusGoingAway:
		return "going_away"
	case websocket.StatusProtocolError:
		return "protocol_error"
	case websocket.StatusInternalError:
		return "internal_error"
	case websocket.StatusPolicyViolation:
		return "policy_violation"
	case websocket.StatusMessageTooBig:
		return "message_too_big"
	default:
		return "unknown"
	}
}

func (c *nativeRealtime) recordDiagnosticMessage(data []byte) {
	var frame struct {
		Type  string `json:"type"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Payload struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		} `json:"payload"`
	}
	if json.Unmarshal(data, &frame) != nil {
		return
	}
	if frame.Type == "" && frame.Error.Code != "" {
		frame.Type = "error"
	}
	switch frame.Type {
	case "error", "session.completed", "session.canceled":
	default:
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.diagnostic.event != "" {
		return
	}
	c.diagnostic.event = frame.Type
	c.diagnostic.code = "none"
	if frame.Type == "error" {
		code := frame.Payload.Error.Code
		if code == "" {
			code = frame.Error.Code
		}
		c.diagnostic.code = nativeErrorCode(code)
	}
	c.diagnostic.eventAt = time.Since(c.diagnosticStart).Milliseconds()
}
func (c *nativeRealtime) recordDiagnosticReadError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.diagnostic.closeClass == "" {
		c.diagnostic.closeClass = nativeIOClass(err)
		c.diagnostic.closeAt = time.Since(c.diagnosticStart).Milliseconds()
	}
}
func (c *nativeRealtime) recordDiagnosticWriteError(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.diagnostic.writeClass == "" {
		c.diagnostic.writeClass = nativeIOClass(err)
		c.diagnostic.writeAt = time.Since(c.diagnosticStart).Milliseconds()
	}
}
func (c *nativeRealtime) diagnosticSnapshot() nativeSessionDiagnostic {
	c.mu.Lock()
	defer c.mu.Unlock()
	d := c.diagnostic
	if d.event == "" {
		d.event, d.code, d.eventAt = "none", "none", -1
	}
	if d.closeClass == "" {
		d.closeClass, d.closeAt = "none", -1
	}
	if d.writeClass == "" {
		d.writeClass, d.writeAt = "none", -1
	}
	return d
}

func logNativeLoadDiagnostic(t *testing.T, c *nativeRealtime, phase string, probe, session int) {
	t.Helper()
	d := c.diagnosticSnapshot()
	t.Logf("stage=load_diagnostic phase=%s probe=%d session=%d event=%s code=%s event_ms=%d close=%s close_ms=%d write=%s write_ms=%d", phase, probe, session, d.event, d.code, d.eventAt, d.closeClass, d.closeAt, d.writeClass, d.writeAt)
}

func TestNativeDiagnosticCreateWait(t *testing.T) {
	cases := []struct {
		name         string
		messages     []string
		closed       bool
		wantCategory string
		wantCode     string
		fast         bool
	}{
		{"created", []string{`{"type":"session.created"}`}, false, "created", "none", true},
		{"top-level rejection", []string{`{"error":{"code":"MODEL_NOT_READY","message":"private"}}`}, false, "rejected", "MODEL_NOT_READY", true},
		{"terminal rejection", []string{`{"type":"error","payload":{"error":{"code":"BACKPRESSURE"},"terminal":true}}`}, false, "rejected", "BACKPRESSURE", true},
		{"unknown code", []string{`{"error":{"code":"private","message":"secret"}}`}, false, "rejected", "unknown", true},
		{"closed", nil, true, "closed", "none", true},
		{"timeout", nil, false, "timeout", "none", false},
		{"non-terminal error", []string{`{"type":"error","payload":{"error":{"code":"BACKPRESSURE"},"terminal":false}}`}, false, "timeout", "none", false},
		{"created wins", []string{`{"error":{"code":"MODEL_NOT_READY"}}`, `{"type":"session.created"}`}, true, "created", "none", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &nativeRealtime{diagnosticStart: time.Now()}
			for _, msg := range tc.messages {
				c.messages = append(c.messages, []byte(msg))
			}
			if tc.closed {
				c.readErr = errors.New("private")
			}
			start := time.Now()
			got, code := c.waitForCreated(200 * time.Millisecond)
			elapsed := time.Since(start)
			if got != tc.wantCategory || code != tc.wantCode {
				t.Errorf("category=%s code=%s, want %s %s", got, code, tc.wantCategory, tc.wantCode)
			}
			if tc.fast && elapsed >= 150*time.Millisecond {
				t.Errorf("known outcome waited %v", elapsed)
			}
			if !tc.fast && elapsed < 180*time.Millisecond {
				t.Errorf("wait ended prematurely after %v", elapsed)
			}
		})
	}
}

func TestNativeDiagnosticCreateWaitConcurrent(t *testing.T) {
	c := &nativeRealtime{diagnosticStart: time.Now()}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(30 * time.Millisecond)
		c.mu.Lock()
		c.messages = append(c.messages, []byte(`{"type":"session.created"}`))
		c.mu.Unlock()
	}()
	category, code := c.waitForCreated(time.Second)
	wg.Wait()
	if category != "created" || code != "none" {
		t.Fatalf("category=%s code=%s", category, code)
	}
}
