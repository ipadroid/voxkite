package httpapi

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

type cancelTransportRuntime struct {
	*speechRuntime
	stream *cancelTransportStream
}

func (r *cancelTransportRuntime) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	if req.Text == "blocked" {
		return r.stream, nil
	}
	return r.speechRuntime.Synthesize(ctx, req)
}

type cancelTransportStream struct {
	entered  chan struct{}
	observed chan error
	fallback chan struct{}
	closes   atomic.Int32
}

func (s *cancelTransportStream) Format() speech.AudioFormat {
	return speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 1}
}
func (s *cancelTransportStream) ReadFrame(ctx context.Context) (speech.AudioFrame, error) {
	close(s.entered)
	select {
	case <-ctx.Done():
		s.observed <- ctx.Err()
		return speech.AudioFrame{}, ctx.Err()
	case <-s.fallback:
		s.observed <- nil
		return speech.AudioFrame{}, context.Canceled
	}
}
func (s *cancelTransportStream) Close() error { s.closes.Add(1); return nil }

type cancelTransportWriter struct {
	http.ResponseWriter
	statuses      []int
	writes        int
	deadlines     []time.Time
	deadlineLeads []time.Duration
}

func (w *cancelTransportWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *cancelTransportWriter) WriteHeader(status int) {
	w.statuses = append(w.statuses, status)
	w.ResponseWriter.WriteHeader(status)
}
func (w *cancelTransportWriter) Write(p []byte) (int, error) {
	w.writes++
	return w.ResponseWriter.Write(p)
}
func (w *cancelTransportWriter) SetWriteDeadline(d time.Time) error {
	w.deadlines = append(w.deadlines, d)
	w.deadlineLeads = append(w.deadlineLeads, time.Until(d))
	return http.NewResponseController(w.ResponseWriter).SetWriteDeadline(d)
}

type cancelTransportResult struct {
	statuses      []int
	writes        int
	deadlines     []time.Time
	deadlineLeads []time.Duration
}

func TestSpeechClientDisconnectCancelsTransport(t *testing.T) {
	for _, detach := range []bool{false, true} {
		name := "request-context"
		if detach {
			name = "detached-context-control"
		}
		t.Run(name, func(t *testing.T) {
			stream := &cancelTransportStream{entered: make(chan struct{}), observed: make(chan error, 1), fallback: make(chan struct{})}
			rt := &cancelTransportRuntime{speechRuntime: &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}}, stream: stream}
			results := make(chan cancelTransportResult, 2)
			srv := httptest.NewUnstartedServer(nil)
			service := ServiceHandler(ServiceOptions{AllowedHosts: []string{srv.Listener.Addr().String()}, Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
				if token != "good" {
					return nil, speech.ErrUnauthenticated
				}
				return middleware.NewScopes(middleware.ScopeInference), nil
			}, Speech: SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 128, MaxChunkBytes: 128, ResponseWriteTimeout: 2 * time.Second}})
			srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				obs := &cancelTransportWriter{ResponseWriter: w}
				if detach && r.Header.Get("X-Blocked") == "yes" {
					r = r.WithContext(context.WithoutCancel(r.Context()))
				}
				service.ServeHTTP(obs, r)
				results <- cancelTransportResult{obs.statuses, obs.writes, obs.deadlines, obs.deadlineLeads}
			})
			srv.Start()
			// Release the stream before server shutdown even if a watchdog fires.
			defer func() {
				select {
				case <-stream.fallback:
				default:
					close(stream.fallback)
				}
				srv.Close()
			}()
			dial := func() net.Conn {
				t.Helper()
				c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 3*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
					t.Fatal(err)
				}
				return c
			}
			send := func(c net.Conn, text string, blocked bool) {
				t.Helper()
				body := fmt.Sprintf(`{"input":%q,"voice":"af"}`, text)
				marker := ""
				if blocked {
					marker = "X-Blocked: yes\r\n"
				}
				if _, err := fmt.Fprintf(c, "POST %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer good\r\nContent-Type: application/json\r\nContent-Length: %d\r\n%s\r\n%s", SpeechPath, srv.Listener.Addr(), len(body), marker, body); err != nil {
					t.Fatal(err)
				}
			}
			c := dial()
			defer c.Close()
			send(c, "blocked", true)
			select {
			case <-stream.entered:
			case <-time.After(5 * time.Second):
				t.Fatal("ReadFrame not entered")
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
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
				case <-time.After(5 * time.Second):
					t.Fatal("control fallback did not release stream")
				}
			} else {
				select {
				case err := <-stream.observed:
					if !errors.Is(err, context.Canceled) {
						t.Fatalf("ReadFrame cancellation: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("ReadFrame did not receive client cancellation")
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
			case <-time.After(5 * time.Second):
				t.Fatal("handler did not return")
			}
			healthy := dial()
			defer healthy.Close()
			send(healthy, "healthy", false)
			resp, err := http.ReadResponse(bufio.NewReader(healthy), &http.Request{Method: http.MethodPost})
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if err := resp.Body.Close(); err != nil {
				t.Fatal(err)
			}
			if resp.StatusCode != http.StatusOK || len(data) < 44 || string(data[:4]) != "RIFF" {
				t.Fatalf("healthy response: status %d, length %d", resp.StatusCode, len(data))
			}
			select {
			case result := <-results:
				if len(result.statuses) != 1 || result.statuses[0] != http.StatusOK || result.writes != 1 || len(result.deadlines) < 1 || result.deadlines[0].IsZero() || result.deadlineLeads[0] < time.Second || result.deadlineLeads[0] > 2*time.Second {
					t.Errorf("healthy response observation: %+v", result)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("healthy handler did not return")
			}
		})
	}
}
