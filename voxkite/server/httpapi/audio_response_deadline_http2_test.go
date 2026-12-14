package httpapi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestServiceAudioResponseDeadlineHTTP2Isolation(t *testing.T) {
	const limit = 700 * time.Millisecond
	for _, route := range []string{TranscriptionsPath, SpeechPath} {
		t.Run(route, func(t *testing.T) {
			for _, enabled := range []bool{true, false} {
				name := "disabled-control"
				if enabled {
					name = "enabled"
				}
				t.Run(name, func(t *testing.T) {
					timeout := time.Duration(0)
					if enabled {
						timeout = limit
					}
					started := make(chan struct{})
					result := make(chan error, 1)
					srv := httptest.NewUnstartedServer(nil)
					rt := &speechRuntime{models: []speech.ModelCapabilities{speechModel("kokoro", 16000)}, samples: deadlineResponseSize / 2}
					service := ServiceHandler(ServiceOptions{
						AllowedHosts: []string{srv.Listener.Addr().String()}, AudioUploadReadTimeout: 2 * time.Second,
						Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
							if token != "good" {
								return nil, speech.ErrUnauthenticated
							}
							return middleware.NewScopes(middleware.ScopeInference), nil
						},
						Transcriptions: TranscriptionsOptions{Runtime: &deadlineTranscriptRuntime{}, ResponseWriteTimeout: timeout},
						Speech:         SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, MaxOutputBytes: deadlineResponseSize, ResponseWriteTimeout: timeout},
					})
					srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						if r.Header.Get("X-Test-Blocked") != "yes" {
							service.ServeHTTP(w, r)
							return
						}
						observed := &observedDeadlineWriter{ResponseWriter: w, started: started}
						service.ServeHTTP(observed, r)
						result <- observed.err
					})
					srv.EnableHTTP2 = true
					srv.StartTLS()
					defer srv.Close()
					client := srv.Client()
					transport := client.Transport.(*http.Transport)
					transport.ForceAttemptHTTP2 = true
					transport.HTTP2 = &http.HTTP2Config{MaxReceiveBufferPerStream: 65535, MaxReceiveBufferPerConnection: 65535}
					defer transport.CloseIdleConnections()
					ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
					defer cancel()
					var body []byte
					contentType := "application/json"
					if route == TranscriptionsPath {
						reader, ct := buildBody(t, textField(fieldModel, "model"), textField(fieldResponseFormat, "text"), fileField(wavBytes(t, 16000, 1, 100), "audio/wav"))
						var err error
						body, err = io.ReadAll(reader)
						if err != nil {
							t.Fatal(err)
						}
						contentType = ct
					} else {
						body = []byte(`{"input":"hello","voice":"af"}`)
					}
					conns := make(chan net.Conn, 4)
					trace := &httptrace.ClientTrace{GotConn: func(info httptrace.GotConnInfo) { conns <- info.Conn }}
					traced := httptrace.WithClientTrace(ctx, trace)
					req, err := http.NewRequestWithContext(traced, http.MethodPost, srv.URL+route, bytes.NewReader(body))
					if err != nil {
						t.Fatal(err)
					}
					req.Header.Set("Authorization", "Bearer good")
					req.Header.Set("Content-Type", contentType)
					req.Header.Set("X-Test-Blocked", "yes")
					resp, err := client.Do(req)
					if err != nil {
						t.Fatalf("audio headers: %v", err)
					}
					defer resp.Body.Close()
					if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 || resp.TLS == nil || resp.TLS.NegotiatedProtocol != "h2" {
						t.Fatalf("audio response: status=%d protocol=%s TLS=%v", resp.StatusCode, resp.Proto, resp.TLS)
					}
					var audioConn net.Conn
					select {
					case audioConn = <-conns:
					case <-ctx.Done():
						t.Fatal("missing audio connection")
					}
					select {
					case <-started:
					case <-ctx.Done():
						t.Fatal("audio write did not start")
					}
					healthy := func() {
						t.Helper()
						req, err := http.NewRequestWithContext(traced, http.MethodGet, srv.URL+"/healthz", nil)
						if err != nil {
							t.Fatal(err)
						}
						req.Header.Set("Authorization", "Bearer good")
						response, err := client.Do(req)
						if err != nil {
							t.Fatalf("health request: %v", err)
						}
						data, readErr := io.ReadAll(response.Body)
						closeErr := response.Body.Close()
						if readErr != nil || closeErr != nil || response.StatusCode != http.StatusOK || response.ProtoMajor != 2 || response.TLS == nil || response.TLS.NegotiatedProtocol != "h2" || len(data) != 0 {
							t.Fatalf("health: status=%d protocol=%s body=%q read=%v close=%v", response.StatusCode, response.Proto, data, readErr, closeErr)
						}
						select {
						case conn := <-conns:
							if conn != audioConn {
								t.Fatal("health used another TCP connection")
							}
						case <-ctx.Done():
							t.Fatal("missing health connection")
						}
					}
					healthy()
					if enabled {
						select {
						case err := <-result:
							var netErr net.Error
							if !errors.As(err, &netErr) || !netErr.Timeout() {
								t.Fatalf("expected write timeout before client close, got %v", err)
							}
							t.Logf("audio handler returned before client close: %v", err)
						case <-ctx.Done():
							t.Fatal("audio handler did not reach deadline")
						}
						healthy()
					} else {
						select {
						case err := <-result:
							t.Fatalf("disabled deadline returned before cancellation: %v", err)
						case <-time.After(2 * limit):
							t.Log("disabled deadline remained blocked")
						case <-ctx.Done():
							t.Fatal("control watchdog expired")
						}
						cancel()
						if err := resp.Body.Close(); err != nil {
							t.Fatal(err)
						}
						select {
						case err := <-result:
							if err == nil {
								t.Fatal("control write succeeded after cancellation")
							}
							t.Logf("control released: %v", err)
						case <-time.After(3 * time.Second):
							t.Fatal("control handler did not exit")
						}
					}
				})
			}
		})
	}
}
