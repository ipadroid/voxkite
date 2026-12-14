//go:build native

package main

// This file is the native acceptance of the adaptive slicing state machine
// on the product surface. It runs the real SenseVoice model of the model
// cache of the machine against the real audio fixture of the model and it
// checks the contract of Voxkite-design/docs/SCHEDULER.md: the state machine
// reaches the degraded and the overload state under a real load, the product
// refuses the new sessions and the new audio while the capacity is
// overloaded, and the state machine recovers when the load is gone.
//
// The test skips itself when the models are not in the model cache of the
// machine: a skipped test does not count as native acceptance (see
// Voxkite-design/docs/TESTING.md).

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
)

// The identifiers of the models the acceptance needs.
const (
	nativeASRModelID = "sensevoice-int8"
	nativeVADModelID = "silero-vad"
)

// The number of the realtime sessions of the load.
const nativeLoadSessions = 3

// nativeAcceptanceConfig is the configuration of the acceptance.
//
// The thresholds of the adaptive section are the ones of the eco profile,
// except the age of the queue: the acceptance has to reach the overload
// state with the real model of the machine, and the age of the queue is the
// input that grows when the sessions of the load share the single heavy
// slot of the product. The age of a queued task never reaches the length of
// a decode on this machine, so the entry thresholds of the age are the
// seconds and not the tens of seconds of the eco profile. The pending audio
// and the utilisation of the buffer are out of the reach of the acceptance:
// the segments of the load are long and the model of the machine is fast.
const nativeAcceptanceConfig = "asr:\n" +
	"  provider: sherpa\n" +
	"  model: sensevoice-int8\n" +
	"  device: cpu\n" +
	"  threads: 1\n" +
	"  language: auto\n" +
	"  itn: true\n" +
	"vad:\n" +
	"  provider: silero\n" +
	"  threads: 1\n" +
	"  segmentation: custom\n" +
	"  enter_threshold: 0.5\n" +
	"  exit_threshold: 0.35\n" +
	"  min_speech: 250ms\n" +
	"  silence_end: 5s\n" +
	"  pre_roll: 400ms\n" +
	"  max_segment: 30s\n" +
	"  preview: true\n" +
	"adaptive:\n" +
	"  enabled: true\n" +
	"  rtf_degraded: 0.8\n" +
	"  rtf_overloaded: 1.0\n" +
	"  rtf_recover: 0.7\n" +
	"  pending_audio_degraded: 1000s\n" +
	"  pending_audio_overloaded: 2000s\n" +
	"  queue_age_degraded: 1s\n" +
	"  queue_age_overloaded: 2s\n" +
	"  buffer_util_degraded: 0.6\n" +
	"  buffer_util_overloaded: 0.85\n" +
	"  pending_audio_recover_normal: 5s\n" +
	"  pending_audio_recover_degraded: 10s\n" +
	"  queue_age_recover_normal: 100ms\n" +
	"  queue_age_recover_degraded: 500ms\n" +
	"  buffer_util_recover_normal: 0.4\n" +
	"  buffer_util_recover_degraded: 0.5\n" +
	"  recover_consecutive: 3\n" +
	"  min_dwell: 5s\n"

// adaptiveLog collects the log lines of the state machine.
type adaptiveLog struct {
	mu    sync.Mutex
	lines []string
}

// Write appends a log line.
func (l *adaptiveLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// String returns the collected log lines.
func (l *adaptiveLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// acceptance is the product under test: the server of the command-line
// interface, the embedded runtime with the real models and the log of the
// state machine.
type acceptance struct {
	// server serves the product.
	server *httptest.Server
	// runtime is the product runtime.
	runtime *serveRuntime
	// logs holds the log lines of the state machine.
	logs *adaptiveLog
	// catalog is the model catalog of the product.
	catalog *model.Catalog
}

// newAcceptance builds the product with the real models of the machine.
//
// The models of the model cache are imported into a store of a temporary
// directory: the cache itself is only read. The store of the machine is
// never written, and no model is downloaded.
func newAcceptance(t *testing.T) *acceptance {
	t.Helper()
	catalogPath := filepath.Join("..", "..", "models", "catalog.json")
	catalog, err := model.Load(catalogPath)
	if err != nil {
		t.Fatalf("the catalog cannot be read: %v", err)
	}
	root := defaultCacheDir()
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("the store cannot be built: %v", err)
	}
	for _, id := range []string{nativeASRModelID, nativeVADModelID} {
		entry, ok := catalog.Find(id, "")
		if !ok {
			t.Skipf("the catalog holds no model %q", id)
		}
		source := nativeModelDir(t, root, entry)
		if err := store.Import(context.Background(), entry, source); err != nil {
			t.Fatalf("the model %q cannot be imported: %v", entry.ID, err)
		}
	}
	configPath := filepath.Join(t.TempDir(), "acceptance.yaml")
	if err := os.WriteFile(configPath, []byte(nativeAcceptanceConfig), 0600); err != nil {
		t.Fatal(err)
	}
	logs := &adaptiveLog{}
	rt, err := newServeRuntime(serveRuntimeOptions{
		Mode: "embedded",
		Environment: environmentOptions{
			ConfigPath:  configPath,
			CatalogPath: catalogPath,
			CacheDir:    store.Root(),
			ASRProvider: "sherpa",
			VADProvider: "silero",
		},
		AdaptiveLogger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	if err != nil {
		t.Fatalf("the runtime cannot be built: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("the runtime cannot start: %v", err)
	}
	t.Cleanup(func() {
		if err := rt.Close(); err != nil {
			t.Errorf("the runtime cannot close: %v", err)
		}
	})
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		if token == "admin" {
			return middleware.NewScopes(middleware.ScopeAdmin, middleware.ScopeInference), nil
		}
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	server := httptest.NewUnstartedServer(nil)
	rt.config.Server.AllowedHosts = []string{server.Listener.Addr().String()}
	server.Config.Handler = rt.handler(ctx, auth, nil)
	server.Start()
	t.Cleanup(server.Close)
	return &acceptance{server: server, runtime: rt, logs: logs, catalog: catalog}
}

// nativeModelDir returns the directory of the model in the model cache.
//
// The cache holds the models in the layout of the release: the directory of
// the model carries the identifier and the version of the catalog entry. The
// cache is only read.
func nativeModelDir(t *testing.T, root string, entry model.Entry) string {
	t.Helper()
	for _, candidate := range []string{
		filepath.Join(root, entry.ID+"-"+entry.Version),
		filepath.Join(root, entry.ID, entry.Version),
		filepath.Join(root, entry.ID),
	} {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	t.Skipf("the model %q is not in the model cache (%q); native acceptance needs it", entry.ID, root)
	return ""
}

// nativeFixture returns the bytes of the WAV file of the audio fixture of
// the model in the model cache.
func nativeFixture(t *testing.T, entry model.Entry) []byte {
	t.Helper()
	root := defaultCacheDir()
	for _, candidate := range []string{
		filepath.Join(root, entry.ID+"-"+entry.Version, "test_wavs", "zh.wav"),
		filepath.Join(root, entry.ID, entry.Version, "test_wavs", "zh.wav"),
	} {
		data, err := os.ReadFile(candidate)
		if err == nil {
			return data
		}
	}
	t.Skipf("the audio fixture of the model %q is not in the model cache", entry.ID)
	return nil
}

// metric returns the value of a metric of the registry of the product.
func (a *acceptance) metric(t *testing.T, name string, labels ...observability.Label) float64 {
	t.Helper()
	var buf bytes.Buffer
	if err := a.runtime.metrics.WritePrometheus(&buf); err != nil {
		t.Fatalf("the metrics cannot be written: %v", err)
	}
	for _, line := range strings.Split(buf.String(), "\n") {
		if !strings.HasPrefix(line, name) {
			continue
		}
		if !metricLabelsMatch(line, labels) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if err != nil {
			continue
		}
		return value
	}
	return 0
}

// metricLabelsMatch reports whether the labels of a metric line match the
// wanted ones.
func metricLabelsMatch(line string, labels []observability.Label) bool {
	for _, label := range labels {
		if !strings.Contains(line, label.Key+"=\""+label.Value+"\"") {
			return false
		}
	}
	return true
}

// transcribe sends a transcription request to the product and returns the
// status, the delay of the answer and the body.
func (a *acceptance) transcribe(t *testing.T, audio []byte) (int, string, []byte) {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", nativeASRModelID); err != nil {
		t.Fatal(err)
	}
	part, err := form.CreateFormFile("file", "audio.wav")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = part.Write(audio); err != nil {
		t.Fatal(err)
	}
	if err = form.Close(); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, a.server.URL+"/v1/audio/transcriptions", &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer inference")
	request.Header.Set("Content-Type", form.FormDataContentType())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if err = response.Body.Close(); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, response.Header.Get("Retry-After"), answer
}

// realtimeSession is a realtime client of the product.
type realtimeSession struct {
	// conn is the connection of the client.
	conn *websocket.Conn
	// ctx bounds the calls of the client.
	ctx context.Context
	// mu guards the events of the session.
	mu sync.Mutex
	// events holds the events of the session with the time of their
	// arrival.
	events []realtimeEvent
	// readErr holds the error of the reader of the session.
	readErr error
}

// realtimeEvent is one event of a realtime session.
type realtimeEvent struct {
	// at is the time of the arrival of the event.
	at time.Time
	// event is the event itself.
	event map[string]any
}

// dial opens a realtime connection to the product.
func (a *acceptance) dial(t *testing.T) *realtimeSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(a.server.URL, "http")+"/v1/realtime", &websocket.DialOptions{
		Subprotocols: []string{ws.Subprotocol},
		HTTPHeader:   http.Header{"Authorization": []string{"Bearer inference"}},
	})
	if err != nil {
		t.Fatalf("the realtime endpoint cannot be reached: %v", err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	session := &realtimeSession{conn: conn, ctx: ctx}
	go session.read()
	return session
}

// read collects the events of the session.
func (s *realtimeSession) read() {
	for {
		_, data, err := s.conn.Read(s.ctx)
		if err != nil {
			s.mu.Lock()
			s.readErr = err
			s.mu.Unlock()
			return
		}
		var event map[string]any
		if err := json.Unmarshal(data, &event); err != nil {
			s.mu.Lock()
			s.readErr = err
			s.mu.Unlock()
			return
		}
		s.mu.Lock()
		s.events = append(s.events, realtimeEvent{at: time.Now(), event: event})
		s.mu.Unlock()
	}
}

// create asks the realtime endpoint for a session.
func (s *realtimeSession) create(t *testing.T, preview bool) {
	t.Helper()
	command := fmt.Sprintf("{\"v\":1,\"type\":\"session.create\",\"request_id\":\"create\",\"payload\":{\"model\":%q,\"preview\":%t}}", nativeASRModelID, preview)
	if err := s.conn.Write(s.ctx, websocket.MessageText, []byte(command)); err != nil {
		t.Fatalf("the session cannot be created: %v", err)
	}
}

// feed sends the samples to the session of the realtime endpoint.
func (s *realtimeSession) feed(samples []byte) error {
	return s.conn.Write(s.ctx, websocket.MessageBinary, samples)
}

// count returns the number of the events of the given type.
func (s *realtimeSession) count(kind string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, e := range s.events {
		if e.event["type"] == kind {
			total++
		}
	}
	return total
}

// countAfter returns the number of the events of the given type that arrived
// after the given time.
func (s *realtimeSession) countAfter(kind string, at time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	total := 0
	for _, e := range s.events {
		if e.event["type"] == kind && e.at.After(at) {
			total++
		}
	}
	return total
}

// last returns the last event of the given type.
func (s *realtimeSession) last(kind string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.events) - 1; i >= 0; i-- {
		if s.events[i].event["type"] == kind {
			return s.events[i].event
		}
	}
	return nil
}

// lastError returns the last error of the session.
//
// The refusal of a session that was never created holds no event type: the
// answer of the endpoint is the error envelope of the contract.
func (s *realtimeSession) lastError() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.events) - 1; i >= 0; i-- {
		if _, ok := s.events[i].event["error"]; ok {
			return s.events[i].event
		}
	}
	return nil
}

// waitFor waits until the session receives an event of the given type and
// returns it.
func (s *realtimeSession) waitFor(t *testing.T, kind string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if event := s.last(kind); event != nil {
			return event
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("the session received no event of the type %q", kind)
	return nil
}

// transitionTime returns the time of the first transition of the log that
// holds the wanted marker.
func transitionTime(t *testing.T, logs, marker string) time.Time {
	t.Helper()
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, marker) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "time=") {
			continue
		}
		at, err := time.Parse(time.RFC3339, strings.TrimPrefix(fields[0], "time="))
		if err != nil {
			t.Fatalf("the time of the transition cannot be read: %v", err)
		}
		return at
	}
	t.Fatalf("the log holds no transition with the marker %q:\n%s", marker, logs)
	return time.Time{}
}

// waitForState waits until the state machine reaches the wanted state and
// returns the state it reached.
func waitForState(t *testing.T, a *acceptance, want float64, timeout time.Duration) float64 {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if state := a.metric(t, "voxkite_adaptive_state"); state == want {
			return state
		}
		time.Sleep(50 * time.Millisecond)
	}
	return a.metric(t, "voxkite_adaptive_state")
}

// TestTheRealModelDrivesTheAdaptiveStateOfTheProduct is the native
// acceptance of the adaptive slicing state machine on the product surface.
//
// The test runs the real SenseVoice model against the real audio fixture of
// the model. The realtime sessions of the load share the single heavy slot
// of the product: the age of the queue grows, the state machine reaches the
// degraded state and then the overload state, the product refuses the new
// sessions and the new audio, and the state machine recovers when the load
// is gone.
func TestTheRealModelDrivesTheAdaptiveStateOfTheProduct(t *testing.T) {
	a := newAcceptance(t)
	entry, ok := a.catalog.Find(nativeASRModelID, "")
	if !ok {
		t.Skip("the catalog holds no recognition model")
	}
	audio := nativeFixture(t, entry)
	pcm := audio[44:]
	t.Logf("the fixture holds %d bytes of PCM", len(pcm))

	// The load: the realtime sessions feed the real audio at the same
	// time. They share the single heavy slot of the product, so the age of
	// the queue grows.
	load := make([]*realtimeSession, 0, nativeLoadSessions)
	for i := 0; i < nativeLoadSessions; i++ {
		session := a.dial(t)
		session.create(t, true)
		session.waitFor(t, "session.created", 30*time.Second)
		load = append(load, session)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for _, session := range load {
		wg.Add(1)
		go func(s *realtimeSession) {
			defer wg.Done()
			offset := 0
			for {
				select {
				case <-stop:
					return
				default:
				}
				if offset >= len(pcm) {
					offset = 0
				}
				end := offset + 3200
				if end > len(pcm) {
					end = len(pcm)
				}
				if err := s.feed(pcm[offset:end]); err != nil {
					return
				}
				offset = end
				time.Sleep(10 * time.Millisecond)
			}
		}(session)
	}
	stopped := false
	defer func() {
		if !stopped {
			close(stop)
			wg.Wait()
		}
	}()

	// The state machine reaches the overload state under the real load.
	state := waitForState(t, a, 2, 60*time.Second)
	t.Logf("the adaptive state is %v under the load", state)
	for i, session := range load {
		t.Logf("the session %d holds %d created, %d accepted, %d partial, %d final, %d error events (read error %v)",
			i, session.count("session.created"), session.count("audio.accepted"),
			session.count("transcript.partial"), session.count("transcript.final"), session.count("error"), session.readErr)
	}
	if state != 2 {
		t.Fatalf("the state machine never reached the overload state: %v", state)
	}
	logs := a.logs.String()
	t.Logf("the log of the state machine:\n%s", logs)
	if !strings.Contains(logs, "from=NORMAL to=DEGRADED") {
		t.Fatalf("the state machine never reached the degraded state:\n%s", logs)
	}
	if !strings.Contains(logs, "from=DEGRADED to=OVERLOADED") {
		t.Fatalf("the state machine never reached the overload state:\n%s", logs)
	}
	// The degraded state closes the preview: the sessions of the load stop
	// receiving the provisional texts when the state machine leaves the
	// normal state.
	degraded := transitionTime(t, logs, "to=DEGRADED")
	partials := 0
	for _, session := range load {
		partials += session.count("transcript.partial")
	}
	t.Logf("the sessions of the load received %d provisional texts", partials)
	if partials == 0 {
		t.Fatal("the sessions of the load received no provisional text")
	}
	for i, session := range load {
		if after := session.countAfter("transcript.partial", degraded); after != 0 {
			t.Fatalf("the session %d received %d provisional texts in the degraded state", i, after)
		}
	}
	if a.metric(t, "voxkite_adaptive_state") != 2 {
		t.Fatalf("the metric of the state is %v, want 2", a.metric(t, "voxkite_adaptive_state"))
	}
	changes := a.metric(t, "voxkite_adaptive_state_changes_total", observability.Label{Key: "reason", Value: "queue_age"})
	t.Logf("the transitions of the queue age are %v", changes)
	if changes < 2 {
		t.Fatalf("the metric of the transitions holds %v queue age transitions, want 2", changes)
	}

	// The product refuses a new session while the capacity is overloaded.
	status, retry, answer := a.transcribe(t, audio)
	t.Logf("the transcription answer is %d %q %s", status, retry, answer)
	if status != http.StatusTooManyRequests {
		t.Fatalf("the status is %d, want 429", status)
	}
	if retry == "" {
		t.Fatal("the answer holds no Retry-After header")
	}
	var envelope struct {
		Error speech.ErrorBody
	}
	if err := json.Unmarshal(answer, &envelope); err != nil {
		t.Fatalf("the answer is not an error envelope: %s (%v)", answer, err)
	}
	if envelope.Error.Code != speech.CodeBackpressure {
		t.Fatalf("the code is %q, want %q", envelope.Error.Code, speech.CodeBackpressure)
	}
	if !envelope.Error.Retryable {
		t.Fatal("the refusal is not retryable")
	}

	// The realtime endpoint refuses a new session while the capacity is
	// overloaded.
	refused := a.dial(t)
	refused.create(t, false)
	deadline := time.Now().Add(30 * time.Second)
	var refusal map[string]any
	for time.Now().Before(deadline) {
		if refusal = refused.lastError(); refusal != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if refusal == nil {
		t.Fatal("the realtime endpoint refused no session")
	}
	t.Logf("the realtime refusal is %v", refusal)
	body, ok := refusal["error"].(map[string]any)
	if !ok {
		t.Fatalf("the realtime answer holds no error: %v", refusal)
	}
	if body["code"] != string(speech.CodeBackpressure) {
		t.Fatalf("the realtime code is %v, want %s", body["code"], speech.CodeBackpressure)
	}
	if body["retryable"] != true {
		t.Fatalf("the realtime refusal is not retryable: %v", refusal)
	}

	// The state machine recovers when the load is gone.
	close(stop)
	stopped = true
	wg.Wait()
	for _, session := range load {
		_ = session.conn.CloseNow()
	}
	deadline = time.Now().Add(120 * time.Second)
	accepted := 0
	var transcript string
	for time.Now().Before(deadline) {
		status, _, body := a.transcribe(t, audio)
		if status == http.StatusOK {
			accepted++
			var answer struct {
				Text string
			}
			if err := json.Unmarshal(body, &answer); err != nil {
				t.Fatalf("the answer is not a transcript: %s (%v)", body, err)
			}
			transcript = answer.Text
			t.Logf("the product accepted a request again: %s", body)
			break
		}
		if status != http.StatusTooManyRequests {
			t.Fatalf("the status of the request is %d, want 200 or 429: %s", status, body)
		}
		time.Sleep(time.Second)
	}
	if accepted == 0 {
		t.Fatal("the product accepted no request after the load")
	}
	if strings.TrimSpace(transcript) == "" {
		t.Fatal("the real model recognised no text")
	}
	// The log of the state machine holds the state and the reason of the
	// change only: it never holds the text of a session.
	if strings.Contains(a.logs.String(), transcript) {
		t.Fatalf("the log of the state machine holds the text of a session:\n%s", a.logs.String())
	}
	t.Logf("the adaptive state is %v after the load", a.metric(t, "voxkite_adaptive_state"))
	// The state machine holds the degraded state for the minimum dwell
	// before it can return to the normal state.
	time.Sleep(7 * time.Second)
	for i := 0; i < 3; i++ {
		status, _, body := a.transcribe(t, audio)
		if status != http.StatusOK {
			t.Fatalf("the status of the request is %d, want 200: %s", status, body)
		}
	}
	deadline = time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if a.metric(t, "voxkite_adaptive_state") == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	final := a.metric(t, "voxkite_adaptive_state")
	t.Logf("the adaptive state is %v after the recovery", final)
	logs = a.logs.String()
	t.Logf("the log of the state machine:\n%s", logs)
	if final != 0 {
		t.Fatalf("the state machine did not recover: %v", final)
	}
	if !strings.Contains(logs, "from=OVERLOADED to=DEGRADED") {
		t.Fatalf("the state machine never left the overload state:\n%s", logs)
	}
	if !strings.Contains(logs, "from=DEGRADED to=NORMAL") {
		t.Fatalf("the state machine never returned to the normal state:\n%s", logs)
	}
	if a.metric(t, "voxkite_adaptive_state_changes_total", observability.Label{Key: "reason", Value: "recovery"}) < 1 {
		t.Fatal("the metric of the transitions holds no recovery")
	}
	if a.metric(t, "voxkite_adaptive_state_changes_total", observability.Label{Key: "reason", Value: "idle_recovery"}) < 1 {
		t.Fatal("the metric of the transitions holds no idle recovery")
	}
}
