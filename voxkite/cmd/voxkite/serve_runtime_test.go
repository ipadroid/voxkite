package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/runtime/worker"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
)

func TestServeRuntimeReadiness(t *testing.T) {
	r, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := r.handler(ctx, nil, nil)
	check := func(want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "http://localhost:18080/readyz", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("ready status %d, want %d: %s", w.Code, want, w.Body.String())
		}
	}
	check(http.StatusServiceUnavailable)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	check(http.StatusOK)
	cancel()
	check(http.StatusServiceUnavailable)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	check(http.StatusServiceUnavailable)
}

func TestServeRuntimeUnknownMode(t *testing.T) {
	_, err := newServeRuntime(serveRuntimeOptions{Mode: "bad"})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("got %v", err)
	}
}

func TestServeRuntimeManagement(t *testing.T) {
	catalog := filepath.Join(t.TempDir(), "catalog.json")
	data := fmt.Appendf(nil, `{"entries":[{"id":%q,"version":"v1","task":"asr"}]}`, mockASRModelID)
	if err := os.WriteFile(catalog, data, 0600); err != nil {
		t.Fatal(err)
	}
	env := environmentOptions{CatalogPath: catalog, CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		if token == "admin" {
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		}
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	for _, mode := range []string{"embedded", "worker"} {
		t.Run(mode, func(t *testing.T) {
			r, err := newServeRuntime(serveRuntimeOptions{Mode: mode, Environment: env})
			if err != nil {
				t.Fatal(err)
			}
			if mode == "embedded" {
				if err := r.Start(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			defer func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			}()
			h := r.handler(context.Background(), auth, nil)
			request := func(method, path, token string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, "http://localhost:18080"+path, nil)
				req.Header.Set("Authorization", "Bearer "+token)
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				return w
			}
			if w := request(http.MethodGet, "/v1/models", "inference"); w.Code != 200 || !strings.Contains(w.Body.String(), r.catalog.Entries[0].ID) {
				t.Fatalf("catalog: %d %s", w.Code, w.Body.String())
			}
			if w := request(http.MethodGet, "/v1/system/resources", "inference"); w.Code != 403 {
				t.Fatalf("scope: %d", w.Code)
			}
			w := request(http.MethodGet, "/v1/system/resources", "admin")
			modelPath := "/v1/models/" + mockASRModelID
			if mode == "worker" {
				if w.Code != 503 || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
					t.Fatalf("resources: %d %s", w.Code, w.Body.String())
				}
				w = request(http.MethodGet, modelPath+"/status", "admin")
				if w.Code != 503 || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
					t.Fatalf("status: %d %s", w.Code, w.Body.String())
				}
				w = request(http.MethodPost, modelPath+"/load", "admin")
				var op struct {
					ID string `json:"operation_id"`
				}
				if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &op) != nil || op.ID == "" {
					t.Fatalf("load: %d %s", w.Code, w.Body.String())
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				tick := time.NewTicker(10 * time.Millisecond)
				defer tick.Stop()
				for {
					w = request(http.MethodGet, "/v1/operations/"+op.ID, "admin")
					if w.Code == http.StatusOK && strings.Contains(w.Body.String(), `"state":"failed"`) {
						if !strings.Contains(w.Body.String(), `"error_code":"UNAVAILABLE"`) {
							t.Fatalf("load operation: %s", w.Body.String())
						}
						break
					}
					select {
					case <-ctx.Done():
						t.Fatalf("load operation did not report failed: %d %s", w.Code, w.Body.String())
					case <-tick.C:
					}
				}
				return
			}
			if w.Code != 200 || !strings.Contains(w.Body.String(), fmt.Sprintf(`"total_bytes":%d`, r.config.Resources.AudioBudgetBytes)) {
				t.Fatalf("budget: %d %s", w.Code, w.Body.String())
			}
			checkStatus := func(want string) {
				t.Helper()
				w := request(http.MethodGet, modelPath+"/status", "admin")
				var result struct {
					State string `json:"state"`
				}
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.State != want {
					t.Fatalf("want model state %s, got %d %s", want, w.Code, w.Body.String())
				}
			}
			checkStatus("ABSENT")
			w = request(http.MethodPost, modelPath+"/load", "admin")
			var op struct {
				ID string `json:"operation_id"`
			}
			if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &op) != nil || op.ID == "" {
				t.Fatalf("load: %d %s", w.Code, w.Body.String())
			}
			deadline := time.After(5 * time.Second)
			tick := time.NewTicker(10 * time.Millisecond)
			defer tick.Stop()
			for {
				w = request(http.MethodGet, "/v1/operations/"+op.ID, "admin")
				var result struct {
					State string `json:"state"`
				}
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &result) != nil {
					t.Fatalf("operation: %d %s", w.Code, w.Body.String())
				}
				if result.State == "completed" {
					break
				}
				if result.State != "pending" && result.State != "running" {
					t.Fatalf("load operation ended: %s", w.Body.String())
				}
				select {
				case <-tick.C:
				case <-deadline:
					t.Fatal("load operation timed out")
				}
			}
			checkStatus("READY")
			if w := request(http.MethodPost, modelPath+"/unload", "admin"); w.Code != http.StatusAccepted {
				t.Fatalf("unload: %d %s", w.Code, w.Body.String())
			}
			checkStatus("ABSENT")
		})
	}
}

func TestServeRuntimeInferenceRoutes(t *testing.T) {
	env := environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}
	r, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: env})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err = r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	}()
	srv := httptest.NewUnstartedServer(nil)
	r.config.Server.AllowedHosts = []string{srv.Listener.Addr().String()}
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	srv.Config.Handler = r.handler(ctx, auth, nil)
	srv.Start()
	defer srv.Close()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err = form.WriteField("model", mockASRModelID); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("file", "audio.wav")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(writeWAV(t, t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/v1/audio/transcriptions", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer test")
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err = resp.Body.Close(); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("transcription: %d %s", resp.StatusCode, b)
	}
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/realtime", &websocket.DialOptions{Subprotocols: []string{ws.Subprotocol}, HTTPHeader: http.Header{"Authorization": []string{"Bearer test"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if err = c.Write(ctx, websocket.MessageText, []byte(`{"v":1,"type":"session.create","request_id":"create","payload":{"model":"mock-asr"}}`)); err != nil {
		t.Fatal(err)
	}
	_, b, err = c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(b, []byte(`"session.created"`)) {
		t.Fatalf("session: %s", b)
	}
}

// TestServeRuntimeSpeechHonoursTheSynthesisSwitch checks that the speech
// endpoint follows the switch of the configuration.
//
// A server with the synthesis turned off answers UNSUPPORTED, whatever it
// holds. A server with the synthesis turned on speaks with the provider of
// the environment.
func TestServeRuntimeSpeechHonoursTheSynthesisSwitch(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		want    int
	}{
		{name: "the synthesis is off", enabled: false, want: http.StatusUnprocessableEntity},
		{name: "the synthesis is on", enabled: true, want: http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			configPath := filepath.Join(dir, "config.yaml")
			body := fmt.Sprintf("tts:\n  enabled: %t\n", tc.enabled)
			if err := os.WriteFile(configPath, []byte(body), 0600); err != nil {
				t.Fatal(err)
			}
			env := environmentOptions{ConfigPath: configPath,
				CatalogPath: filepath.Join("..", "..", "models", "catalog.json"),
				CacheDir:    filepath.Join(dir, "cache"),
				ASRProvider: "mock", VADProvider: "mock"}
			r, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: env})
			if err != nil {
				t.Fatal(err)
			}
			if err := r.Start(context.Background()); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			}()
			auth := func(context.Context, string) (middleware.Scopes, error) {
				return middleware.NewScopes(middleware.ScopeInference), nil
			}
			h := r.handler(context.Background(), auth, nil)
			req := httptest.NewRequest(http.MethodPost, "http://localhost:18080/v1/audio/speech",
				strings.NewReader(`{"input":"hello","voice":"af_maple"}`))
			req.Header.Set("Authorization", "Bearer test")
			req.Header.Set("Content-Type", "application/json")
			w := &uploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			h.ServeHTTP(w, req)
			if w.Code != tc.want {
				t.Fatalf("status %d want %d: %s", w.Code, tc.want, w.Body.String())
			}
			if !tc.enabled {
				if !strings.Contains(w.Body.String(), "UNSUPPORTED") {
					t.Errorf("the answer does not name the unsupported capability: %s", w.Body.String())
				}
				return
			}
			if got := w.Header().Get("Content-Type"); got != "audio/wav" {
				t.Errorf("the content type is %q, want audio/wav", got)
			}
			if len(w.Body.Bytes()) <= 44 {
				t.Errorf("the answer holds %d bytes, want a WAV file with samples", len(w.Body.Bytes()))
			}
		})
	}
}

type rejectingSpawner struct{ spec chan worker.Spec }

func (s *rejectingSpawner) Spawn(_ context.Context, spec worker.Spec) (worker.Process, error) {
	select {
	case s.spec <- spec:
	default:
	}
	return nil, errors.New("test spawn failure")
}

func TestServeRuntimeWorkerTimeouts(t *testing.T) {
	cfg := config.RuntimeConfig{
		HandshakeTimeout:  config.Duration(11 * time.Second),
		HeartbeatInterval: config.Duration(7 * time.Second),
		HeartbeatMisses:   4,
		ShutdownGrace:     config.Duration(6 * time.Second),
		CancelGrace:       config.Duration(3 * time.Second),
	}
	opts := serveSupervisorOptions(cfg, worker.Spec{}, nil)
	if opts.StartupTimeout != 11*time.Second || opts.HeartbeatInterval != 7*time.Second ||
		opts.HeartbeatMissLimit != 4 || opts.ShutdownTimeout != 6*time.Second || opts.CancelGrace != 3*time.Second {
		t.Fatalf("supervisor config = %+v", opts)
	}
}

func TestServeRuntimeWorkerSpawn(t *testing.T) {
	spawner := &rejectingSpawner{spec: make(chan worker.Spec, 1)}
	cache := t.TempDir()
	catalog := filepath.Join("..", "..", "models", "catalog.json")
	root := t.TempDir()
	child := filepath.Join(root, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, "worker.yaml")
	if err := os.WriteFile(configPath, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	inputPath := child + string(filepath.Separator) + ".." + string(filepath.Separator) + "worker.yaml"
	r, err := newServeRuntime(serveRuntimeOptions{Environment: environmentOptions{ConfigPath: inputPath, CatalogPath: catalog, CacheDir: cache, ASRProvider: "unknown"}, Spawner: spawner})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err = r.Start(ctx); err == nil {
		t.Fatal("expected spawn failure")
	}
	select {
	case spec := <-spawner.spec:
		if !filepath.IsAbs(spec.Binary) || !slices.Contains(spec.Args, "--catalog") || !slices.Contains(spec.Args, cache) || !slices.Contains(spec.Args, "unknown") {
			t.Fatalf("spec: %+v", spec)
		}
		if i := slices.Index(spec.Args, "--config"); i < 0 || i+1 == len(spec.Args) || spec.Args[i+1] != configPath {
			t.Fatalf("worker config flag = %v, want cleaned path %s", spec.Args, configPath)
		}
	case <-ctx.Done():
		t.Fatal("no spawn")
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestServeRuntimeAdaptiveMetrics(t *testing.T) {
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		if token == "admin" {
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		}
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	for _, tc := range []struct {
		name, mode, config string
		adaptive           bool
	}{
		{"embedded-default", "embedded", "", true},
		{"embedded-disabled", "embedded", "adaptive:\n  enabled: false\n", false},
		{"worker", "worker", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := environmentOptions{CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}
			if tc.config != "" {
				env.ConfigPath = filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(env.ConfigPath, []byte(tc.config), 0600); err != nil {
					t.Fatal(err)
				}
			}
			r, err := newServeRuntime(serveRuntimeOptions{Mode: tc.mode, Environment: env})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			}()
			if tc.mode == "embedded" {
				if err := r.Start(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
			r.metrics.Counter("voxkite_test_existing_total").Inc()
			h := r.handler(context.Background(), auth, nil)
			request := func(token string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodGet, "http://localhost:18080/metrics", nil)
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				w := httptest.NewRecorder()
				h.ServeHTTP(w, req)
				return w
			}
			for token, want := range map[string]int{"": http.StatusUnauthorized, "inference": http.StatusForbidden} {
				if w := request(token); w.Code != want {
					t.Fatalf("token %q: %d %s", token, w.Code, w.Body.String())
				}
			}
			w := request("admin")
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "voxkite_test_existing_total 1\n") {
				t.Fatalf("metrics: %d %s", w.Code, w.Body.String())
			}
			body := w.Body.String()
			if tc.adaptive {
				for _, want := range []string{"voxkite_adaptive_state 0\n", `voxkite_adaptive_state_changes_total{reason="rtf_ewma"} 0`, `voxkite_adaptive_state_changes_total{reason="pending_audio"} 0`, `voxkite_adaptive_state_changes_total{reason="queue_age"} 0`, `voxkite_adaptive_state_changes_total{reason="buffer_util"} 0`, `voxkite_adaptive_state_changes_total{reason="recovery"} 0`, `voxkite_adaptive_state_changes_total{reason="idle_recovery"} 0`} {
					if !strings.Contains(body, want) {
						t.Errorf("missing %q in %s", want, body)
					}
				}
			} else if strings.Contains(body, "voxkite_adaptive_") {
				t.Fatalf("unexpected adaptive metrics: %s", body)
			}
		})
	}
}

func TestServeRuntimeModeAndTransportSelection(t *testing.T) {
	for _, tc := range []struct {
		name, yaml, mode, wantMode string
		wantErr                    bool
	}{
		{"yaml embedded", "runtime:\n  mode: embedded\n", "", "embedded", false},
		{"override remote", "runtime:\n  mode: remote\n", "embedded", "embedded", false},
		{"override invalid", "runtime:\n  mode: invalid\n", "embedded", "embedded", false},
		{"override worker path", "runtime:\n  mode: worker\n  worker_path: ''\n", "embedded", "embedded", false},
		{"remote rejected", "runtime:\n  mode: remote\n", "", "", true},
		{"uds rejected", "runtime:\n  transport: uds\n", "", "", true},
		{"path rejected", "runtime:\n  transport_path: /tmp/socket\n", "", "", true},
		{"embedded ignores transport", "runtime:\n  mode: embedded\n  transport: uds\n", "", "embedded", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.yaml")
			if err := os.WriteFile(path, []byte(tc.yaml), 0600); err != nil {
				t.Fatal(err)
			}
			cache := filepath.Join(dir, "cache")
			r, err := newServeRuntime(serveRuntimeOptions{Mode: tc.mode, Environment: environmentOptions{ConfigPath: path, CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: cache, ASRProvider: "mock", VADProvider: "mock"}})
			if tc.wantErr {
				if speech.CodeOf(err) != speech.CodeInvalidArgument {
					t.Fatalf("error = %v", err)
				}
				if _, e := os.Stat(cache); !os.IsNotExist(e) {
					t.Fatalf("cache created: %v", e)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if r.config.Runtime.Mode != tc.wantMode {
				t.Fatalf("mode = %q", r.config.Runtime.Mode)
			}
		})
	}
}

func TestServeExplicitEmptyRuntime(t *testing.T) {
	var stderr bytes.Buffer
	code := runServe([]string{"--runtime="}, io.Discard, &stderr)
	if code == exitOK || !strings.Contains(stderr.String(), "invalid") {
		t.Fatalf("code %d, stderr %s", code, stderr.String())
	}
}

func TestServeWorkerOverrideConfigLifetime(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("runtime:\n  mode: invalid\n  worker_path: ''\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r, err := newServeRuntime(serveRuntimeOptions{Mode: "worker", WorkerPath: "./worker", Environment: environmentOptions{ConfigPath: path, CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: filepath.Join(dir, "cache")}})
	if err != nil {
		t.Fatal(err)
	}
	temp := r.configTemp
	cfg, err := config.Load(temp)
	if err != nil || cfg.Runtime.Mode != "worker" || cfg.Runtime.WorkerPath != "./worker" || cfg.Runtime.Transport != "stdio" {
		t.Fatalf("effective worker config = %+v, err = %v", cfg.Runtime, err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(temp); !os.IsNotExist(err) {
		t.Fatalf("temporary config remains: %v", err)
	}
}

type uploadDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (w *uploadDeadlineRecorder) SetReadDeadline(d time.Time) error {
	w.deadlines = append(w.deadlines, d)
	return nil
}

func (w *uploadDeadlineRecorder) SetWriteDeadline(time.Time) error { return nil }

func TestServeAudioUploadReadTimeoutWiring(t *testing.T) {
	for _, mode := range []string{"embedded", "worker"} {
		for _, tc := range []struct {
			name, setting string
			want          time.Duration
		}{
			{"default", "", 5 * time.Minute}, {"override", "  audio_upload_read_timeout: 17s\n", 17 * time.Second}, {"disabled", "  audio_upload_read_timeout: 0s\n", 0},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(path, []byte("server:\n"+tc.setting), 0600); err != nil {
					t.Fatal(err)
				}
				r, err := newServeRuntime(serveRuntimeOptions{Mode: mode, Environment: environmentOptions{ConfigPath: path, CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}})
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := r.Close(); err != nil {
						t.Error(err)
					}
				}()
				h := r.handler(context.Background(), func(context.Context, string) (middleware.Scopes, error) {
					return middleware.NewScopes(middleware.ScopeInference), nil
				}, nil)
				for _, route := range []string{"/v1/audio/transcriptions", "/v1/audio/speech"} {
					req := httptest.NewRequest(http.MethodPost, "http://localhost:18080"+route, strings.NewReader("x"))
					req.Header.Set("Authorization", "Bearer token")
					w := &uploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
					before := time.Now()
					h.ServeHTTP(w, req)
					after := time.Now()
					if tc.want == 0 {
						if len(w.deadlines) != 0 {
							t.Fatalf("%s deadlines %v", route, w.deadlines)
						}
						continue
					}
					if len(w.deadlines) != 2 || w.deadlines[0].Before(before.Add(tc.want)) || w.deadlines[0].After(after.Add(tc.want)) || !w.deadlines[1].IsZero() {
						t.Fatalf("%s deadlines %v, want %v and clear", route, w.deadlines, tc.want)
					}
				}
			})
		}
	}
}

type responseTestRuntime struct {
	speech.Runtime
	fail bool
}

func (r responseTestRuntime) Transcribe(_ context.Context, req speech.TranscribeRequest) (speech.Transcript, error) {
	if _, err := io.Copy(io.Discard, req.Audio); err != nil {
		return speech.Transcript{}, err
	}
	if r.fail {
		return speech.Transcript{}, speech.ErrUnsupported
	}
	return speech.Transcript{RawText: "hello", SelectedText: "hello"}, nil
}
func (r responseTestRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	return speech.Capabilities{Models: []speech.ModelCapabilities{{ID: "kokoro", Task: "tts", SampleRates: []int{16000}}}}, nil
}
func (r responseTestRuntime) Synthesize(_ context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	if r.fail {
		return nil, speech.ErrUnsupported
	}
	return &responseTestStream{format: req.Format}, nil
}

type responseTestStream struct {
	format speech.AudioFormat
	read   bool
}

func (s *responseTestStream) Format() speech.AudioFormat { return s.format }
func (s *responseTestStream) ReadFrame(context.Context) (speech.AudioFrame, error) {
	if s.read {
		return speech.AudioFrame{}, io.EOF
	}
	s.read = true
	return speech.AudioFrame{Format: s.format, Data: make([]byte, 16)}, nil
}
func (*responseTestStream) Close() error { return nil }

type responseDeadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
	events    []string
}

func (w *responseDeadlineRecorder) SetReadDeadline(time.Time) error { return nil }
func (w *responseDeadlineRecorder) SetWriteDeadline(d time.Time) error {
	w.deadlines = append(w.deadlines, d)
	if d.IsZero() {
		w.events = append(w.events, "clear")
	} else {
		w.events = append(w.events, "set")
	}
	return nil
}
func (w *responseDeadlineRecorder) Flush() {
	w.events = append(w.events, "flush")
	w.ResponseRecorder.Flush()
}
func TestServeAudioResponseWriteTimeoutWiring(t *testing.T) {
	for _, mode := range []string{"embedded", "worker"} {
		for _, tc := range []struct {
			name, setting string
			want          time.Duration
		}{{"default", "", 5 * time.Minute}, {"override", "  audio_response_write_timeout: 17s\n", 17 * time.Second}, {"disabled", "  audio_response_write_timeout: 0s\n", 0}} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "config.yaml")
				if err := os.WriteFile(path, []byte("server:\n"+tc.setting), 0600); err != nil {
					t.Fatal(err)
				}
				r, err := newServeRuntime(serveRuntimeOptions{Mode: mode, Environment: environmentOptions{ConfigPath: path, CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock"}})
				if err != nil {
					t.Fatal(err)
				}
				originalRuntime := r.Runtime
				defer func() {
					r.Runtime = originalRuntime
					if err := r.Close(); err != nil {
						t.Error(err)
					}
				}()
				r.config.TTS.Enabled = true
				for _, fail := range []bool{false, true} {
					r.Runtime = responseTestRuntime{fail: fail}
					h := r.handler(context.Background(), func(context.Context, string) (middleware.Scopes, error) {
						return middleware.NewScopes(middleware.ScopeInference), nil
					}, nil)
					for _, route := range []string{"/v1/audio/transcriptions", "/v1/audio/speech"} {
						var body bytes.Buffer
						contentType := "application/json"
						if strings.HasSuffix(route, "transcriptions") {
							form := multipart.NewWriter(&body)
							if err := form.WriteField("model", "model"); err != nil {
								t.Fatal(err)
							}
							part, err := form.CreateFormFile("file", "audio.wav")
							if err != nil {
								t.Fatal(err)
							}
							data, err := os.ReadFile(writeWAV(t, t.TempDir()))
							if err != nil {
								t.Fatal(err)
							}
							if _, err := part.Write(data); err != nil {
								t.Fatal(err)
							}
							if err := form.Close(); err != nil {
								t.Fatal(err)
							}
							contentType = form.FormDataContentType()
						} else {
							body.WriteString(`{"model":"kokoro","input":"hello","voice":"af_maple"}`)
						}
						req := httptest.NewRequest(http.MethodPost, "http://localhost:18080"+route, &body)
						req.Header.Set("Authorization", "Bearer token")
						req.Header.Set("Content-Type", contentType)
						w := &responseDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
						before := time.Now()
						h.ServeHTTP(w, req)
						after := time.Now()
						if fail {
							if w.Code == 200 || len(w.deadlines) != 0 {
								t.Fatalf("%s failure: status %d deadlines %v body %s", route, w.Code, w.deadlines, w.Body.String())
							}
							continue
						}
						if w.Code != 200 {
							t.Fatalf("%s status %d: %s", route, w.Code, w.Body.String())
						}
						if tc.want == 0 {
							if len(w.deadlines) != 0 {
								t.Fatalf("%s deadlines %v", route, w.deadlines)
							}
							continue
						}
						if len(w.deadlines) != 2 || w.deadlines[0].Before(before.Add(tc.want)) || w.deadlines[0].After(after.Add(tc.want)) || !w.deadlines[1].IsZero() || !slices.Equal(w.events, []string{"set", "flush", "clear"}) {
							t.Fatalf("%s deadlines %v events %v", route, w.deadlines, w.events)
						}
					}
				}
			})
		}
	}
}
