package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

const (
	deadlineResponseSize = 4 << 20
	// Healthy replies fit in the deliberately tiny fixture send buffer.
	// Their purpose is to prove successful keep-alive reuse, not throughput.
	deadlineHealthyResponseSize = 1 << 10
)

type deadlineHealthyResponseKey struct{}

func deadlineResponseBytes(ctx context.Context) int {
	if ctx.Value(deadlineHealthyResponseKey{}) == true {
		return deadlineHealthyResponseSize
	}
	return deadlineResponseSize
}

type deadlineTranscriptRuntime struct{ stubRuntime }

func (*deadlineTranscriptRuntime) Transcribe(ctx context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	if _, err := io.Copy(io.Discard, req.Audio); err != nil {
		return speech.Transcript{}, err
	}
	text := strings.Repeat("x", deadlineResponseBytes(ctx))
	return speech.Transcript{RawText: text, SelectedText: text}, nil
}

type deadlineSpeechRuntime struct {
	*speechRuntime
	blocked *speechRuntime
}

func (r *deadlineSpeechRuntime) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	if ctx.Value(deadlineHealthyResponseKey{}) == true {
		return r.speechRuntime.Synthesize(ctx, req)
	}
	return r.blocked.Synthesize(ctx, req)
}

type deadlineListener struct{ net.Listener }

func (l deadlineListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	if err = c.(*net.TCPConn).SetWriteBuffer(4096); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

type observedDeadlineWriter struct {
	http.ResponseWriter
	err     error
	started chan struct{}
}

func (w *observedDeadlineWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *observedDeadlineWriter) Write(p []byte) (int, error) {
	if w.started != nil {
		close(w.started)
		w.started = nil
	}
	n, err := w.ResponseWriter.Write(p)
	if err != nil {
		w.err = err
	}
	return n, err
}
func (w *observedDeadlineWriter) FlushError() error {
	err := http.NewResponseController(w.ResponseWriter).Flush()
	if err != nil {
		w.err = err
	}
	return err
}

type deadlineObservation struct{ err error }

func TestServiceAudioResponseDeadlineHTTP11(t *testing.T) {
	const timeout = 500 * time.Millisecond
	for _, route := range []string{TranscriptionsPath, SpeechPath} {
		t.Run(route, func(t *testing.T) {
			for _, enabled := range []bool{true, false} {
				name := "enabled"
				if !enabled {
					name = "disabled-control"
				}
				t.Run(name, func(t *testing.T) {
					writeTimeout := time.Duration(0)
					if enabled {
						writeTimeout = timeout
					}
					results := make(chan deadlineObservation, 1)
					started := make(chan struct{})
					srv := httptest.NewUnstartedServer(nil)
					srv.Listener = deadlineListener{srv.Listener}
					models := []speech.ModelCapabilities{speechModel("kokoro", 16000)}
					rt := &deadlineSpeechRuntime{
						speechRuntime: &speechRuntime{models: models, samples: deadlineHealthyResponseSize / 2},
						blocked:       &speechRuntime{models: models, samples: deadlineResponseSize / 2},
					}
					service := ServiceHandler(ServiceOptions{
						AllowedHosts: []string{srv.Listener.Addr().String()}, AudioUploadReadTimeout: 2 * time.Second,
						Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
							if token != "good" {
								return nil, speech.ErrUnauthenticated
							}
							return middleware.NewScopes(middleware.ScopeInference), nil
						},
						Transcriptions: TranscriptionsOptions{Runtime: &deadlineTranscriptRuntime{}, ResponseWriteTimeout: writeTimeout},
						Speech:         SpeechOptions{Enabled: true, Runtime: rt, MaxInputBytes: 8192, MaxChunkBytes: 512, MaxOutputBytes: deadlineResponseSize, ResponseWriteTimeout: writeTimeout},
					})
					srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						observed := &observedDeadlineWriter{ResponseWriter: w}
						if r.Header.Get("X-Test-Blocked") == "yes" {
							observed.started = started
						} else {
							r = r.WithContext(context.WithValue(r.Context(), deadlineHealthyResponseKey{}, true))
						}
						service.ServeHTTP(observed, r)
						if r.Header.Get("X-Test-Blocked") == "yes" {
							results <- deadlineObservation{err: observed.err}
						}
					})
					srv.Start()
					defer srv.Close()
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
					request := func(conn net.Conn, blocked bool) {
						t.Helper()
						extra := ""
						if blocked {
							extra = "X-Test-Blocked: yes\r\n"
						}
						_, err := fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer good\r\nContent-Type: %s\r\nContent-Length: %d\r\n%s\r\n", route, srv.Listener.Addr(), contentType, len(body), extra)
						if err != nil {
							t.Fatal(err)
						}
						if _, err = conn.Write(body); err != nil {
							t.Fatal(err)
						}
					}
					dial := func() net.Conn {
						t.Helper()
						c, err := net.DialTimeout("tcp", srv.Listener.Addr().String(), 3*time.Second)
						if err != nil {
							t.Fatal(err)
						}
						if err = c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
							t.Fatal(err)
						}
						return c
					}
					blocked := dial()
					defer blocked.Close()
					if err := blocked.(*net.TCPConn).SetReadBuffer(4096); err != nil {
						t.Fatal(err)
					}
					request(blocked, true)
					select {
					case <-started:
					case <-time.After(5 * time.Second):
						t.Fatal("blocked response did not start")
					}
					if enabled {
						select {
						case got := <-results:
							var ne net.Error
							if !errors.As(got.err, &ne) || !ne.Timeout() {
								t.Fatalf("expected socket timeout before client close, got %v", got.err)
							}
							t.Logf("blocked handler exited before client close: %v", got.err)
						case <-time.After(5 * time.Second):
							t.Fatal("blocked handler did not exit before watchdog")
						}
						healthy := dial()
						defer healthy.Close()
						reader := bufio.NewReader(healthy)
						for i := 0; i < 2; i++ {
							request(healthy, false)
							resp, err := http.ReadResponse(reader, &http.Request{Method: http.MethodPost})
							if err != nil {
								t.Fatal(err)
							}
							data, err := io.ReadAll(resp.Body)
							if err != nil {
								t.Fatal(err)
							}
							if err = resp.Body.Close(); err != nil {
								t.Fatal(err)
							}
							if resp.StatusCode != http.StatusOK {
								t.Fatalf("status %d body %.200s", resp.StatusCode, data)
							}
							if route == TranscriptionsPath {
								if len(data) != deadlineHealthyResponseSize || !bytes.Equal(data, bytes.Repeat([]byte("x"), deadlineHealthyResponseSize)) {
									t.Fatal("incomplete transcript")
								}
							} else if len(data) != deadlineHealthyResponseSize+44 || !bytes.Equal(data[:4], []byte("RIFF")) || !bytes.Equal(data[8:12], []byte("WAVE")) {
								t.Fatalf("invalid WAV length or header: %d", len(data))
							}
						}
					} else {
						select {
						case got := <-results:
							t.Fatalf("disabled deadline unexpectedly released handler: %v", got.err)
						case <-time.After(2 * timeout):
							t.Log("disabled deadline remained blocked past deadline")
						}
						if err := blocked.Close(); err != nil {
							t.Fatal(err)
						}
						select {
						case got := <-results:
							if got.err == nil {
								t.Fatal("expected write failure after control client closed")
							}
						case <-time.After(5 * time.Second):
							t.Fatal("control handler did not exit after client close")
						}
					}
				})
			}
		})
	}
}
