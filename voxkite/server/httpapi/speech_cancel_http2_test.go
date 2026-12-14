package httpapi

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestSpeechHTTP2StreamCancellation(t *testing.T) {
	for _, detach := range []bool{false, true} {
		name := "request-context"
		if detach {
			name = "detached-context-control"
		}
		t.Run(name, func(t *testing.T) {
			stream := &cancelTransportStream{entered: make(chan struct{}), observed: make(chan error, 1), fallback: make(chan struct{})}
			rt := &cancelTransportRuntime{speechRuntime: &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}, stream: stream}
			results := make(chan cancelTransportResult, 1)
			srv := httptest.NewUnstartedServer(nil)
			service := ServiceHandler(ServiceOptions{AllowedHosts: []string{srv.Listener.Addr().String()}, Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
				if token != "good" {
					return nil, speech.ErrUnauthenticated
				}
				return middleware.NewScopes(middleware.ScopeInference), nil
			}, Speech: SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 128, MaxChunkBytes: 128, ResponseWriteTimeout: 2 * time.Second}})
			srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != SpeechPath {
					service.ServeHTTP(w, r)
					return
				}
				obs := &cancelTransportWriter{ResponseWriter: w}
				if detach {
					r = r.WithContext(context.WithoutCancel(r.Context()))
				}
				service.ServeHTTP(obs, r)
				results <- cancelTransportResult{obs.statuses, obs.writes, obs.deadlines, obs.deadlineLeads}
			})
			srv.EnableHTTP2 = true
			srv.StartTLS()
			client := srv.Client()
			transport := client.Transport.(*http.Transport)
			transport.ForceAttemptHTTP2 = true
			defer func() {
				select {
				case <-stream.fallback:
				default:
					close(stream.fallback)
				}
				transport.CloseIdleConnections()
				srv.Close()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			requestCtx, cancelRequest := context.WithCancel(ctx)
			defer cancelRequest()
			connections := make(chan net.Conn, 4)
			trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { connections <- info.Conn }}
			req, err := http.NewRequestWithContext(httptrace.WithClientTrace(requestCtx, trace), http.MethodPost, srv.URL+SpeechPath, strings.NewReader(`{"input":"blocked","voice":"af"}`))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer good")
			req.Header.Set("Content-Type", "application/json")
			clientResult := make(chan error, 1)
			go func() {
				resp, err := client.Do(req)
				if resp != nil {
					_ = resp.Body.Close()
				}
				clientResult <- err
			}()
			var audioConn net.Conn
			select {
			case audioConn = <-connections:
			case <-ctx.Done():
				t.Fatal("missing audio connection")
			}
			select {
			case <-stream.entered:
			case <-ctx.Done():
				t.Fatal("ReadFrame not entered")
			}
			healthy := func() {
				t.Helper()
				healthReq, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), http.MethodGet, srv.URL+"/healthz", nil)
				if err != nil {
					t.Fatal(err)
				}
				resp, err := client.Do(healthReq)
				if err != nil {
					t.Fatalf("health request: %v", err)
				}
				body, readErr := io.ReadAll(resp.Body)
				closeErr := resp.Body.Close()
				if readErr != nil || closeErr != nil || resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 || resp.TLS == nil || resp.TLS.NegotiatedProtocol != "h2" || len(body) != 0 {
					t.Fatalf("health response: status=%d protocol=%s TLS=%v body=%q read=%v close=%v", resp.StatusCode, resp.Proto, resp.TLS, body, readErr, closeErr)
				}
				select {
				case conn := <-connections:
					if conn != audioConn {
						t.Fatal("health used another physical connection")
					}
				case <-ctx.Done():
					t.Fatal("missing health connection")
				}
			}
			healthy()
			cancelRequest()
			select {
			case err := <-clientResult:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("client cancellation: %v", err)
				}
			case <-ctx.Done():
				t.Fatal("client did not return")
			}
			if detach {
				select {
				case err := <-stream.observed:
					t.Fatalf("detached context unexpectedly ended: %v", err)
				case <-time.After(300 * time.Millisecond):
				}
				close(stream.fallback)
				select {
				case err := <-stream.observed:
					if err != nil {
						t.Fatalf("control fallback: %v", err)
					}
				case <-ctx.Done():
					t.Fatal("control fallback did not release stream")
				}
			} else {
				select {
				case err := <-stream.observed:
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("ReadFrame cancellation: %v", err)
					}
				case <-ctx.Done():
					t.Fatal("ReadFrame did not receive stream cancellation")
				}
			}
			select {
			case result := <-results:
				if stream.closes.Load() != 1 {
					t.Errorf("stream closed %d times", stream.closes.Load())
				}
				if len(result.statuses) != 0 || result.writes != 0 || len(result.deadlines) != 0 {
					t.Errorf("canceled handler wrote response or set deadline: %+v", result)
				}
			case <-ctx.Done():
				t.Fatal("handler did not return")
			}
			healthy()
		})
	}
}
