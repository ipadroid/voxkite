//go:build native

package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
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

func TestNativeDiagnosticBudgetReserve(t *testing.T) {
	now := time.Unix(1700000000, 0)
	if b := computeNativeBudget(now, time.Time{}, false); b.hasLimit || b.reserve != 0 {
		t.Fatalf("expected no limit when deadline absent, got %+v", b)
	}
	b4m := computeNativeBudget(now, now.Add(4*time.Minute), true)
	if !b4m.hasLimit || b4m.reserve != 10*time.Second || !b4m.deadline.Equal(now.Add(230*time.Second)) {
		t.Fatalf("unexpected 4m budget: %+v", b4m)
	}
	bShort := computeNativeBudget(now, now.Add(20*time.Second), true)
	if !bShort.hasLimit || bShort.reserve <= 0 || !bShort.deadline.After(now) || !bShort.deadline.Before(now.Add(20*time.Second)) {
		t.Fatalf("unexpected 20s budget: %+v", bShort)
	}
	bTiny := computeNativeBudget(now, now.Add(500*time.Millisecond), true)
	if !bTiny.hasLimit || bTiny.reserve <= 0 || !bTiny.deadline.After(now) || !bTiny.deadline.Before(now.Add(500*time.Millisecond)) {
		t.Fatalf("unexpected 500ms budget: %+v", bTiny)
	}
	bExpired := computeNativeBudget(now, now, true)
	if !bExpired.hasLimit || bExpired.deadline.After(now) {
		t.Fatalf("unexpected expired budget: %+v", bExpired)
	}
	if got := nativeClampDuration(now, now.Add(5*time.Second), true, 240*time.Second); got != 5*time.Second {
		t.Fatalf("expected clamped duration 5s, got %v", got)
	}
	if got := nativeClampDuration(now, time.Time{}, false, 240*time.Second); got != 240*time.Second {
		t.Fatalf("expected original duration 240s when unlimited, got %v", got)
	}
}

func TestNativeDiagnosticTranscribeDistinguishesBudgetFromRequestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(200 * time.Millisecond):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	// 单次请求超时：总预算充足，单次请求超过 reqTimeout。
	budgetOK, cancelOK := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelOK()
	_, err := nativeTranscribeRequest(budgetOK, addr, "tok", []byte("RIFF"), 30*time.Millisecond)
	if !errors.Is(err, errNativeRequestTimeout) || errors.Is(err, errNativeBudgetExhausted) {
		t.Fatalf("expected single-request timeout, got %v", err)
	}

	// 总预算耗尽：总预算短于单次 reqTimeout。
	budgetShort, cancelShort := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancelShort()
	start := time.Now()
	_, err = nativeTranscribeRequest(budgetShort, addr, "tok", []byte("RIFF"), 5*time.Second)
	if !errors.Is(err, errNativeBudgetExhausted) || errors.Is(err, errNativeRequestTimeout) {
		t.Fatalf("expected budget exhausted, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 250*time.Millisecond {
		t.Fatalf("budget exhaustion took too long: %v", elapsed)
	}

	// 总预算已过期：立即返回总预算耗尽。
	budgetExpired, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	_, err = nativeTranscribeRequest(budgetExpired, addr, "tok", []byte("RIFF"), 5*time.Second)
	if !errors.Is(err, errNativeBudgetExhausted) {
		t.Fatalf("expected immediate budget exhausted, got %v", err)
	}
}

func TestNativeDiagnosticWaitReadyAndMetricsRespectBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	budgetCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err := nativeWaitReady(budgetCtx, addr, 120*time.Second); !errors.Is(err, errNativeBudgetExhausted) {
		t.Fatalf("expected budget exhausted from nativeWaitReady, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("nativeWaitReady exceeded budget: %v", elapsed)
	}

	budgetMetrics, cancelMetrics := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancelMetrics()
	start = time.Now()
	if _, err := nativeMetricsRequest(budgetMetrics, addr, "tok"); !errors.Is(err, errNativeBudgetExhausted) {
		t.Fatalf("expected budget exhausted from nativeMetricsRequest, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Fatalf("nativeMetricsRequest exceeded budget: %v", elapsed)
	}
}

type errCloseBody struct{}

func (errCloseBody) Read([]byte) (int, error) { return 0, io.EOF }
func (errCloseBody) Close() error             { return errors.New("secret close detail") }

type errCloseTransport struct{}

func (errCloseTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       errCloseBody{},
	}, nil
}

func TestNativeDiagnosticWaitReadyFailsFastOnBuildAndCloseErrors(t *testing.T) {
	budgetCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 构建请求失败应立即返回脱敏错误，不等待 120s。
	start := time.Now()
	err := nativeWaitReady(budgetCtx, "invalid\x7faddr", 120*time.Second)
	if err == nil || errors.Is(err, errNativeBudgetExhausted) || !strings.Contains(err.Error(), "REQUEST_BUILD_FAILED") {
		t.Fatalf("expected sanitized request build error, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("request build error waited too long: %v", elapsed)
	}

	// Body.Close 失败应立即返回固定脱敏错误，不泄露底层错误且不等待 120s。
	client := &http.Client{Transport: errCloseTransport{}}
	start = time.Now()
	err = nativeWaitReadyWithClient(budgetCtx, client, "127.0.0.1:1", 120*time.Second)
	if err == nil || errors.Is(err, errNativeBudgetExhausted) || !strings.Contains(err.Error(), "CLOSE_FAILED") {
		t.Fatalf("expected sanitized close error, got %v", err)
	}
	if strings.Contains(err.Error(), "secret close detail") {
		t.Fatalf("close error leaked raw detail: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 200*time.Millisecond {
		t.Fatalf("close error waited too long: %v", elapsed)
	}
}

func TestNativeDiagnosticRunCommandRespectsBudget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell command test")
	}
	// 已过期预算应立即返回总预算耗尽。
	expiredCtx, cancelExpired := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelExpired()
	if _, err := nativeRunCommandContext(expiredCtx, "", "sh", "-c", "sleep 10"); !errors.Is(err, errNativeBudgetExhausted) {
		t.Fatalf("expected immediate budget exhausted, got %v", err)
	}

	// 运行中预算到期应终止进程组并回收。
	budgetCtx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := nativeRunCommandContext(budgetCtx, "", "sh", "-c", "sleep 10")
	if !errors.Is(err, errNativeBudgetExhausted) {
		t.Fatalf("expected budget exhausted, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("command exceeded budget: %v", elapsed)
	}
}
