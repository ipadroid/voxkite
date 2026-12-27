//go:build native

package main

// This file is the native acceptance of the worker mode of Voxkite.
//
// The acceptance runs the real SenseVoice model of the model cache of the
// machine against the real audio fixture of the model in two ways:
//
//   - the worker subprocess is started directly and driven over the IPC
//     protocol, so the log of the subprocess itself can be read: the
//     transitions of the adaptive state machine have to appear in it, the
//     worker has to refuse the load, and no transcript of a session may
//     appear in it;
//   - the product is started in the worker mode, so the parent process
//     spawns the worker subprocess: the REST endpoint has to answer 429 with
//     a Retry-After header, the realtime endpoint has to answer a
//     BACKPRESSURE error and end the session with a normal closure, and the
//     product has to recognise the audio again when the load is gone.
//
// The test skips itself when the models are not in the model cache of the
// machine: a skipped test does not count as native acceptance (see
// Voxkite-design/docs/TESTING.md).

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/ws"
)

// The identifiers of the models the acceptance needs.
const (
	nativeASRModelID = "sensevoice-int8"
	nativeVADModelID = "silero-vad"
)

// The number of the sessions of the load.
const nativeLoadSessions = 3

// The number of the bytes of one audio frame of the load: 100 ms of audio.
const nativeFrameBytes = 3200

// nativeAcceptanceConfig is the configuration of the acceptance.
//
// The thresholds of the adaptive section are the ones of the eco profile,
// except the age of the queue: the acceptance has to reach the overload
// state with the real model of the machine, and the age of the queue is the
// input that grows when the sessions of the load share the single heavy
// slot of the worker. The age of a queued task never reaches the length of a
// decode on this machine, so the entry thresholds of the age are the seconds
// and not the tens of seconds of the eco profile. The pending audio and the
// utilisation of the buffer are out of the reach of the acceptance: the
// segments of the load are long and the model of the machine is fast.
const nativeAcceptanceConfig = `asr:
  provider: sherpa
  model: sensevoice-int8
  device: cpu
  threads: 1
  language: auto
  itn: true
vad:
  provider: silero
  threads: 1
  segmentation: custom
  enter_threshold: 0.5
  exit_threshold: 0.35
  min_speech: 250ms
  silence_end: 5s
  pre_roll: 400ms
  max_segment: 30s
  preview: true
resources:
  max_sessions: 8
  max_pending_segments: 16
  max_session_pending_segments: 2
adaptive:
  enabled: true
  rtf_degraded: 0.8
  rtf_overloaded: 1.0
  rtf_recover: 0.7
  pending_audio_degraded: 1000s
  pending_audio_overloaded: 2000s
  queue_age_degraded: 1s
  queue_age_overloaded: 2s
  buffer_util_degraded: 0.6
  buffer_util_overloaded: 0.85
  pending_audio_recover_normal: 5s
  pending_audio_recover_degraded: 10s
  queue_age_recover_normal: 100ms
  queue_age_recover_degraded: 500ms
  buffer_util_recover_normal: 0.4
  buffer_util_recover_degraded: 0.5
  recover_consecutive: 3
  min_dwell: 5s
`

// nativeLog collects the lines of the standard error of a process.
type nativeLog struct {
	mu    sync.Mutex
	lines []string
}

// Write appends a line to the log.
func (l *nativeLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// String returns the collected lines.
func (l *nativeLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

// nativeCacheRoot returns the root of the model cache of the machine.
//
// The cache is only read: the models are imported into a store of a
// temporary directory.
func nativeCacheRoot() string {
	if dir := os.Getenv("VOXKITE_MODEL_CACHE"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Caches", "voxkite", "models")
	}
	if dir := os.Getenv("XDG_CACHE_HOME"); dir != "" {
		return filepath.Join(dir, "voxkite", "models")
	}
	return filepath.Join(home, ".cache", "voxkite", "models")
}

// nativeCatalogPath returns the path of the catalog of the repository.
//
// The path is absolute: the worker refuses a path that walks out of its
// directory.
func nativeCatalogPath(t *testing.T) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatalf("the path of the catalog cannot be resolved: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the catalog of the repository cannot be read: %v", err)
	}
	return path
}

// nativeModelDir returns the directory of the model in the model cache.
//
// The cache holds the models in the layout of the release: the directory of
// the model carries the identifier and the version of the catalog entry.
func nativeModelDir(t *testing.T, root string, entry model.Entry) string {
	t.Helper()
	if root == "" {
		t.Skip("the model cache of the machine is unknown")
	}
	for _, candidate := range []string{
		filepath.Join(root, entry.ID+"-"+entry.Version),
		filepath.Join(root, entry.ID, entry.Version),
		filepath.Join(root, entry.ID),
	} {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	t.Skipf("the model %q is not in the model cache (%q); the native acceptance needs it", entry.ID, root)
	return ""
}

// nativeStore imports the models of the machine into a store of a temporary
// directory and returns the root of the store.
//
// The cache of the machine is only read and the store of the machine is
// never written: no model is downloaded.
func nativeStore(t *testing.T) string {
	t.Helper()
	catalog, err := model.Load(nativeCatalogPath(t))
	if err != nil {
		t.Fatalf("the catalog cannot be read: %v", err)
	}
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("the store cannot be built: %v", err)
	}
	for _, id := range []string{nativeASRModelID, nativeVADModelID} {
		entry, ok := catalog.Find(id, "")
		if !ok {
			t.Skipf("the catalog holds no model %q", id)
		}
		source := nativeModelDir(t, nativeCacheRoot(), entry)
		if err := store.Import(context.Background(), entry, source); err != nil {
			t.Fatalf("the model %q cannot be imported: %v", entry.ID, err)
		}
	}
	return store.Root()
}

// nativeEntry returns the catalog entry of the recognition model.
func nativeEntry(t *testing.T) model.Entry {
	t.Helper()
	catalog, err := model.Load(nativeCatalogPath(t))
	if err != nil {
		t.Fatalf("the catalog cannot be read: %v", err)
	}
	entry, ok := catalog.Find(nativeASRModelID, "")
	if !ok {
		t.Skip("the catalog holds no recognition model")
	}
	return entry
}

// nativeFixture returns the bytes of the WAV file of the audio fixture of the
// model in the model cache.
func nativeFixture(t *testing.T, entry model.Entry) []byte {
	t.Helper()
	root := nativeCacheRoot()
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

// nativeConfig writes the configuration of the acceptance into a temporary
// file and returns its path.
func nativeConfig(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "acceptance.yaml")
	if err := os.WriteFile(path, []byte(nativeAcceptanceConfig), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func nativeRunCommandContext(ctx context.Context, dir, name string, args ...string) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, errNativeBudgetExhausted
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	configureNativeCleanup(cmd)
	cmd.Cancel = func() error {
		return killNativeProcessGroup(cmd)
	}
	cmd.WaitDelay = 2 * time.Second
	out, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return out, errNativeBudgetExhausted
		}
		return out, err
	}
	return out, nil
}

func nativeBinaryWithContext(t *testing.T, ctx context.Context, pkg, name, tag string) (string, error) {
	t.Helper()
	binary := filepath.Join(t.TempDir(), name)
	args := []string{"build", "-o", binary}
	if tag != "" {
		args = append(args, "-tags", tag)
	}
	args = append(args, pkg)
	out, err := nativeRunCommandContext(ctx, moduleRoot(), "go", args...)
	if err != nil {
		if errors.Is(err, errNativeBudgetExhausted) {
			return "", errNativeBudgetExhausted
		}
		return "", fmt.Errorf("the command %q cannot be built: %w\n%s", pkg, err, out)
	}
	return binary, nil
}

// nativeBinary builds a command of the module and returns the path of the
// binary.
//
// The tag is empty for the commands that hold no native code.
func nativeBinary(t *testing.T, pkg, name, tag string) string {
	t.Helper()
	binary, err := nativeBinaryWithContext(t, context.Background(), pkg, name, tag)
	if err != nil {
		t.Fatal(err)
	}
	return binary
}

// nativeWorkerPeer is the peer of the worker subprocess under test.
type nativeWorkerPeer struct {
	t     *testing.T
	cmd   *exec.Cmd
	stdin io.WriteCloser
	out   *os.File
	logs  *nativeLog

	// writeMu serialises the writes to the standard input of the worker.
	writeMu sync.Mutex
	// mu guards the envelopes the worker sent.
	mu sync.Mutex
	// envs holds the envelopes the worker sent.
	envs []protocol.Envelope
}

// startNativeWorker starts the worker subprocess and speaks the handshake.
func startNativeWorker(t *testing.T, args ...string) *nativeWorkerPeer {
	t.Helper()
	logs := &nativeLog{}
	cmd := exec.Command(nativeBinary(t, "./cmd/voxkite-worker", "voxkite-worker", "native"), args...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("cannot open the standard input of the worker: %v", err)
	}
	outReader, outWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("cannot create the pipe of the standard output of the worker: %v", err)
	}
	cmd.Stdout = outWriter
	cmd.Stderr = logs
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start the worker: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	// The child holds the only write end of the pipe, so the read end sees
	// the end of the stream when the child leaves.
	if err := outWriter.Close(); err != nil {
		t.Fatalf("cannot close the write end of the pipe: %v", err)
	}
	peer := &nativeWorkerPeer{t: t, cmd: cmd, stdin: stdin, out: outReader, logs: logs}
	go peer.read()
	peer.hello()
	return peer
}

// read collects the envelopes of the worker.
func (p *nativeWorkerPeer) read() {
	reader := bufio.NewReader(p.out)
	for {
		frame, err := ipc.ReadFrame(reader)
		if err != nil {
			return
		}
		env, err := ipc.DecodeJSON(frame)
		if err != nil {
			return
		}
		p.mu.Lock()
		p.envs = append(p.envs, env)
		p.mu.Unlock()
	}
}

// mark returns the number of the envelopes the worker sent so far.
//
// The mark tells the envelopes of a later command from the envelopes of an
// earlier one.
func (p *nativeWorkerPeer) mark() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.envs)
}

// waitFor waits until an envelope that arrived after the mark matches the
// predicate and returns it.
func (p *nativeWorkerPeer) waitFor(mark int, timeout time.Duration, match func(protocol.Envelope) bool) (protocol.Envelope, bool) {
	deadline := time.Now().Add(timeout)
	for {
		p.mu.Lock()
		var found protocol.Envelope
		ok := false
		for i := len(p.envs) - 1; i >= mark; i-- {
			if match(p.envs[i]) {
				found = p.envs[i]
				ok = true
				break
			}
		}
		p.mu.Unlock()
		if ok {
			return found, true
		}
		if time.Now().After(deadline) {
			return protocol.Envelope{}, false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// write sends the bytes to the standard input of the worker.
func (p *nativeWorkerPeer) write(send func(io.Writer) error) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return send(p.stdin)
}

// hello speaks the handshake of the protocol.
func (p *nativeWorkerPeer) hello() {
	p.t.Helper()
	if err := p.write(func(w io.Writer) error {
		return ipc.WriteJSONFrame(w, helloFrame(p.t, "req-hello"))
	}); err != nil {
		p.t.Fatalf("cannot send the handshake: %v", err)
	}
	mark := p.mark()
	if _, ok := p.waitFor(mark, 60*time.Second, func(env protocol.Envelope) bool {
		return env.Type == protocol.CmdHelloAck || env.Type == protocol.TypeError
	}); !ok {
		p.t.Fatalf("the worker answered no handshake:\n%s", p.logs.String())
	}
}

// createSession asks the worker for a session and returns its identifier.
//
// The second answer is false when the worker refused the session.
func (p *nativeWorkerPeer) createSession(requestID string) (string, bool) {
	p.t.Helper()
	envelope, err := protocol.NewEnvelope(protocol.CmdSessionCreate, protocol.SessionCreatePayload{
		Model:    nativeASRModelID,
		Language: "auto",
		Mode:     speech.ModeRaw,
		Purpose:  speech.PurposeGeneral,
	})
	if err != nil {
		p.t.Fatalf("protocol.NewEnvelope: %v", err)
	}
	envelope.RequestID = requestID
	mark := p.mark()
	if err := p.write(func(w io.Writer) error {
		return ipc.WriteJSONFrame(w, envelope)
	}); err != nil {
		p.t.Fatalf("cannot send the session creation: %v", err)
	}
	env, ok := p.waitFor(mark, 120*time.Second, func(env protocol.Envelope) bool {
		return env.Type == string(speech.EventSessionCreated) || env.Type == protocol.TypeError
	})
	if !ok || env.Type == protocol.TypeError {
		return "", false
	}
	return env.SessionID, true
}

// feed sends one audio frame of a session to the worker.
func (p *nativeWorkerPeer) feed(sessionID string, seq, startSample uint64, pcm []byte) error {
	uuid := parseUUID(p.t, sessionID)
	return p.write(func(w io.Writer) error {
		return ipc.WriteAudioFrame(w, ipc.AudioFrame{
			SessionID:   uuid,
			Seq:         seq,
			StartSample: startSample,
			PCM:         pcm,
		})
	})
}

// feedLoop feeds the audio of a session until the load is stopped.
func (p *nativeWorkerPeer) feedLoop(sessionID string, pcm []byte, stop <-chan struct{}) {
	seq := uint64(1)
	var startSample uint64
	offset := 0
	for {
		select {
		case <-stop:
			return
		default:
		}
		end := offset + nativeFrameBytes
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := p.feed(sessionID, seq, startSample, pcm[offset:end]); err != nil {
			return
		}
		seq++
		startSample += uint64((end - offset) / 2)
		offset = end
		if offset >= len(pcm) {
			offset = 0
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// finish asks the worker for the transcript of a session.
func (p *nativeWorkerPeer) finish(sessionID, requestID string) (string, bool) {
	p.t.Helper()
	envelope, err := protocol.NewEnvelope(protocol.CmdSessionFinish, nil)
	if err != nil {
		p.t.Fatalf("protocol.NewEnvelope: %v", err)
	}
	envelope.RequestID = requestID
	envelope.SessionID = sessionID
	mark := p.mark()
	if err := p.write(func(w io.Writer) error {
		return ipc.WriteJSONFrame(w, envelope)
	}); err != nil {
		p.t.Fatalf("cannot send the end of the session: %v", err)
	}
	env, ok := p.waitFor(mark, 180*time.Second, func(env protocol.Envelope) bool {
		return env.Type == string(speech.EventSessionCompleted) ||
			env.Type == string(speech.EventSessionCanceled) ||
			env.Type == protocol.TypeError
	})
	if !ok {
		return "", false
	}
	if env.Type != string(speech.EventSessionCompleted) {
		return "", false
	}
	var transcript speech.Transcript
	if err := env.DecodePayload(&transcript); err != nil {
		return "", false
	}
	return transcript.SelectedText, true
}

// waitForBackpressure waits until the worker refuses a session or a frame
// with the code of the overload.
func (p *nativeWorkerPeer) waitForBackpressure(timeout time.Duration) (protocol.Envelope, bool) {
	mark := p.mark()
	return p.waitFor(mark, timeout, func(env protocol.Envelope) bool {
		if env.Type != protocol.TypeError && env.Type != string(speech.EventError) {
			return false
		}
		var payload speech.ErrorPayload
		if err := env.DecodePayload(&payload); err != nil {
			return false
		}
		return payload.Error.Code == speech.CodeBackpressure
	})
}

// nativeRealtime is a realtime client of the product.
type nativeRealtime struct {
	t    *testing.T
	conn *websocket.Conn
	ctx  context.Context

	// mu guards the messages of the session.
	mu sync.Mutex
	// messages holds the messages of the session.
	messages [][]byte
	// readErr holds the failure of the reader of the session.
	readErr error

	diagnosticStart time.Time
	diagnostic      nativeSessionDiagnostic
}

var (
	errNativeBudgetExhausted = errors.New("test budget exhausted")
	errNativeRequestTimeout  = errors.New("request deadline exceeded")
)

type nativeBudget struct {
	ctx      context.Context
	cancel   context.CancelFunc
	deadline time.Time
	hasLimit bool
	reserve  time.Duration
}

// computeNativeBudget reserves teardown time before testDeadline so cleanup can run.
func computeNativeBudget(now, testDeadline time.Time, hasDeadline bool) nativeBudget {
	if !hasDeadline {
		return nativeBudget{}
	}
	remaining := testDeadline.Sub(now)
	if remaining <= 0 {
		return nativeBudget{deadline: now, hasLimit: true}
	}
	const (
		maxReserve = 10 * time.Second
		minReserve = 2 * time.Second
	)
	reserve := remaining / 5
	if reserve > maxReserve {
		reserve = maxReserve
	} else if remaining > minReserve && reserve < minReserve {
		reserve = minReserve
	}
	return nativeBudget{
		deadline: testDeadline.Add(-reserve),
		hasLimit: true,
		reserve:  reserve,
	}
}

func newNativeTestBudget(t *testing.T) nativeBudget {
	t.Helper()
	testDeadline, ok := t.Deadline()
	b := computeNativeBudget(time.Now(), testDeadline, ok)
	if b.hasLimit {
		b.ctx, b.cancel = context.WithDeadline(context.Background(), b.deadline)
	} else {
		b.ctx, b.cancel = context.WithCancel(context.Background())
	}
	t.Cleanup(b.cancel)
	return b
}

func nativeClampDuration(now, budgetDeadline time.Time, hasLimit bool, requested time.Duration) time.Duration {
	if !hasLimit {
		return requested
	}
	rem := budgetDeadline.Sub(now)
	if rem <= 0 {
		return 0
	}
	if rem < requested {
		return rem
	}
	return requested
}

func (b nativeBudget) clamp(requested time.Duration) time.Duration {
	return nativeClampDuration(time.Now(), b.deadline, b.hasLimit, requested)
}

func (b nativeBudget) logExhausted(t *testing.T, phase string, probe int, load []*nativeRealtime) {
	t.Helper()
	var remainingMS int64 = -1
	if b.hasLimit {
		remainingMS = time.Until(b.deadline).Milliseconds()
	}
	t.Logf("stage=budget_exhausted phase=%s probe=%d remaining_ms=%d", phase, probe, remainingMS)
	if len(load) > 0 {
		created, failed, closed := nativeLoadCounts(load)
		t.Logf("stage=budget_exhausted_load phase=%s probe=%d load_created=%d load_error=%d load_closed=%d load_active=%d", phase, probe, created, failed, closed, created-closed)
		for i, client := range load {
			logNativeLoadDiagnostic(t, client, phase, probe, i)
		}
	}
}

func nativeDialWithContext(t *testing.T, budgetCtx context.Context, addr, token string) (*nativeRealtime, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(budgetCtx, 300*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, "ws://"+addr+"/v1/realtime", &websocket.DialOptions{
		Subprotocols: []string{ws.Subprotocol},
		HTTPHeader:   http.Header{"Authorization": []string{"Bearer " + token}},
	})
	if err != nil {
		if budgetCtx.Err() != nil {
			return nil, errNativeBudgetExhausted
		}
		return nil, err
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	client := &nativeRealtime{t: t, conn: conn, ctx: ctx, diagnosticStart: time.Now()}
	go client.read()
	return client, nil
}

// read collects the messages of the session.
func (c *nativeRealtime) read() {
	for {
		_, data, err := c.conn.Read(c.ctx)
		if err != nil {
			c.recordDiagnosticReadError(err)
			c.mu.Lock()
			c.readErr = err
			c.mu.Unlock()
			return
		}
		c.recordDiagnosticMessage(data)
		c.mu.Lock()
		c.messages = append(c.messages, data)
		c.mu.Unlock()
	}
}

// create asks the realtime endpoint for a session.
func (c *nativeRealtime) create(t *testing.T, modelID string) {
	t.Helper()
	command := fmt.Sprintf("{\"v\":1,\"type\":\"session.create\",\"request_id\":\"create\",\"payload\":{\"model\":%q}}", modelID)
	if err := c.conn.Write(c.ctx, websocket.MessageText, []byte(command)); err != nil {
		t.Fatalf("the session cannot be created: %v", err)
	}
}

// feed sends the samples to the session of the realtime endpoint.
func (c *nativeRealtime) feed(samples []byte) error {
	return c.conn.Write(c.ctx, websocket.MessageBinary, samples)
}

// feedLoop feeds the audio of a session until the load is stopped.
func (c *nativeRealtime) feedLoop(pcm []byte, stop <-chan struct{}) {
	offset := 0
	for {
		select {
		case <-stop:
			return
		default:
		}
		end := offset + nativeFrameBytes
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := c.feed(pcm[offset:end]); err != nil {
			c.recordDiagnosticWriteError(err)
			return
		}
		offset = end
		if offset >= len(pcm) {
			offset = 0
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// waitForCreated reports only fixed categories and a whitelisted error code.
func (c *nativeRealtime) waitForCreated(timeout time.Duration) (string, string) {
	deadline := time.Now().Add(timeout)
	for {
		c.mu.Lock()
		created, rejected := false, false
		code := "none"
		for _, message := range c.messages {
			var frame struct {
				Type  string `json:"type"`
				Error *struct {
					Code string `json:"code"`
				} `json:"error"`
				Payload struct {
					Error struct {
						Code string `json:"code"`
					} `json:"error"`
					Terminal bool `json:"terminal"`
				} `json:"payload"`
			}
			if json.Unmarshal(message, &frame) != nil {
				continue
			}
			if frame.Type == "session.created" {
				created = true
			}
			if !rejected && (frame.Error != nil || (frame.Type == "error" && frame.Payload.Terminal)) {
				rejected = true
				if frame.Error != nil {
					code = nativeErrorCode(frame.Error.Code)
				} else {
					code = nativeErrorCode(frame.Payload.Error.Code)
				}
			}
		}
		closed := c.readErr != nil
		c.mu.Unlock()
		if created {
			return "created", "none"
		}
		if rejected {
			return "rejected", code
		}
		if closed {
			return "closed", "none"
		}
		if !time.Now().Before(deadline) {
			return "timeout", "none"
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// nativeLoadCounts reports only bounded session states, never message contents.
func nativeLoadCounts(load []*nativeRealtime) (created, failed, closed int) {
	for _, client := range load {
		client.mu.Lock()
		hasCreated, hasError := false, false
		for _, message := range client.messages {
			var frame struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(message, &frame) == nil {
				hasCreated = hasCreated || frame.Type == "session.created"
				hasError = hasError || frame.Type == "error"
			}
		}
		if hasCreated {
			created++
		}
		if hasError {
			failed++
		}
		if client.readErr != nil {
			closed++
		}
		client.mu.Unlock()
	}
	return
}

// lastError returns the last error frame of the session.
func (c *nativeRealtime) lastError() map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.messages) - 1; i >= 0; i-- {
		var frame map[string]any
		if err := json.Unmarshal(c.messages[i], &frame); err != nil {
			continue
		}
		if _, ok := frame["error"]; ok {
			return frame
		}
	}
	return nil
}

// waitForError waits until the session receives an error frame.
func (c *nativeRealtime) waitForError(timeout time.Duration) map[string]any {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if frame := c.lastError(); frame != nil {
			return frame
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// closeStatus returns the status of the close frame of the session.
func (c *nativeRealtime) closeStatus(timeout time.Duration) websocket.StatusCode {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		err := c.readErr
		c.mu.Unlock()
		if err != nil {
			return websocket.CloseStatus(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	return -1
}

type nativeTranscribeResult struct {
	status     int
	retryAfter string
	body       []byte
}

func nativeWaitReady(ctx context.Context, addr string, timeout time.Duration) error {
	return nativeWaitReadyWithClient(ctx, http.DefaultClient, addr, timeout)
}

func nativeWaitReadyWithClient(ctx context.Context, client *http.Client, addr string, timeout time.Duration) error {
	stageCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for stageCtx.Err() == nil {
		req, err := http.NewRequestWithContext(stageCtx, http.MethodGet, "http://"+addr+"/readyz", nil)
		if err != nil {
			if ctx.Err() != nil {
				return errNativeBudgetExhausted
			}
			return errors.New("readiness request build failed: REQUEST_BUILD_FAILED")
		}
		resp, err := client.Do(req)
		if err == nil {
			status := resp.StatusCode
			closeErr := resp.Body.Close()
			if closeErr != nil {
				if ctx.Err() != nil {
					return errNativeBudgetExhausted
				}
				return fmt.Errorf("readiness response body: CLOSE_FAILED status=%d", status)
			}
			if status == http.StatusOK {
				return nil
			}
		}
		select {
		case <-stageCtx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	if ctx.Err() != nil {
		return errNativeBudgetExhausted
	}
	return errors.New("NOT_READY")
}

func nativeTranscribeRequest(ctx context.Context, addr, token string, audio []byte, reqTimeout time.Duration) (nativeTranscribeResult, error) {
	if ctx.Err() != nil {
		return nativeTranscribeResult{}, errNativeBudgetExhausted
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", nativeASRModelID); err != nil {
		return nativeTranscribeResult{}, err
	}
	part, err := form.CreateFormFile("file", "audio.wav")
	if err != nil {
		return nativeTranscribeResult{}, err
	}
	if _, err = part.Write(audio); err != nil {
		return nativeTranscribeResult{}, err
	}
	if err = form.Close(); err != nil {
		return nativeTranscribeResult{}, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, reqTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(reqCtx, http.MethodPost, "http://"+addr+"/v1/audio/transcriptions", &body)
	if err != nil {
		return nativeTranscribeResult{}, err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", form.FormDataContentType())
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return nativeTranscribeResult{}, fmt.Errorf("%w: headers", errNativeBudgetExhausted)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nativeTranscribeResult{}, fmt.Errorf("%w: headers", errNativeRequestTimeout)
		}
		return nativeTranscribeResult{}, errors.New("transcription request failed: REQUEST_FAILED")
	}
	answer, err := io.ReadAll(response.Body)
	closeErr := response.Body.Close()
	if err != nil {
		if ctx.Err() != nil {
			return nativeTranscribeResult{}, fmt.Errorf("%w: body status=%d", errNativeBudgetExhausted, response.StatusCode)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nativeTranscribeResult{}, fmt.Errorf("%w: body status=%d", errNativeRequestTimeout, response.StatusCode)
		}
		return nativeTranscribeResult{}, fmt.Errorf("transcription response body: READ_FAILED status=%d", response.StatusCode)
	}
	if closeErr != nil {
		return nativeTranscribeResult{}, fmt.Errorf("transcription response body: CLOSE_FAILED status=%d", response.StatusCode)
	}
	return nativeTranscribeResult{
		status:     response.StatusCode,
		retryAfter: response.Header.Get("Retry-After"),
		body:       answer,
	}, nil
}

func nativeTranscribeWithBudget(t *testing.T, budget nativeBudget, phase string, probe int, load []*nativeRealtime, addr, token string, audio []byte) (int, string, []byte) {
	t.Helper()
	res, err := nativeTranscribeRequest(budget.ctx, addr, token, audio, 20*time.Second)
	if err != nil {
		if errors.Is(err, errNativeBudgetExhausted) {
			budget.logExhausted(t, phase, probe, load)
			t.Fatalf("stage=%s reason=BUDGET_EXHAUSTED: %v", phase, err)
		}
		if errors.Is(err, errNativeRequestTimeout) {
			t.Fatalf("transcription response: DEADLINE_EXCEEDED (%v)", err)
		}
		t.Fatal(err)
	}
	return res.status, res.retryAfter, res.body
}

// nativeCredentials writes the credentials of the product into a temporary
// file and returns the path of the file and the inference token.
//
// The file carries the tokens of the contract: the inference token opens the
// endpoints of the inference, the admin token opens the metrics.
func nativeCredentials(t *testing.T) (string, string, string) {
	t.Helper()
	inference := make([]byte, 32)
	admin := make([]byte, 32)
	for i := range inference {
		inference[i] = byte(i + 1)
		admin[i] = byte(0x80 + i)
	}
	inferenceToken := base64.RawURLEncoding.EncodeToString(inference)
	adminToken := base64.RawURLEncoding.EncodeToString(admin)
	data, err := json.Marshal(map[string]string{
		"inference": inferenceToken,
		"admin":     adminToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path, inferenceToken, adminToken
}

// nativeFreePort returns a port of the loopback interface that is free.
func nativeFreePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("cannot reserve a port: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatalf("cannot release the port: %v", err)
	}
	return port
}

// hasAdaptiveStateSample reports whether the metrics hold the sample of the
// state of the adaptive slicing state machine.
//
// The helper looks for the sample line and not for the name of the metric:
// the exposition format writes a help line for every metric name.
func hasAdaptiveStateSample(metrics string) bool {
	for _, line := range strings.Split(metrics, "\n") {
		if strings.HasPrefix(line, "voxkite_adaptive_state ") {
			return true
		}
	}
	return false
}

func nativeMetricsRequest(ctx context.Context, addr, token string) (string, error) {
	if ctx.Err() != nil {
		return "", errNativeBudgetExhausted
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/metrics", nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		if ctx.Err() != nil {
			return "", errNativeBudgetExhausted
		}
		return "", fmt.Errorf("the metrics cannot be read: %w", err)
	}
	body, err := io.ReadAll(response.Body)
	closeErr := response.Body.Close()
	if err != nil {
		if ctx.Err() != nil {
			return "", errNativeBudgetExhausted
		}
		return "", err
	}
	if closeErr != nil {
		return "", closeErr
	}
	return string(body), nil
}

// TestTheWorkerSubprocessLogsTheAdaptiveTransitions is the native acceptance
// of the adaptive state machine inside the worker subprocess.
//
// The worker is started as a real subprocess and driven over the IPC
// protocol. The load of the sessions grows the age of the queue of the
// single heavy slot of the worker, so the state machine of the worker
// reaches the degraded state and then the overload state. The log of the
// subprocess has to hold the transitions of the state machine, and it must
// hold no transcript of a session.
func TestTheWorkerSubprocessLogsTheAdaptiveTransitions(t *testing.T) {
	store := nativeStore(t)
	catalog := nativeCatalogPath(t)
	entry := nativeEntry(t)
	audio := nativeFixture(t, entry)
	pcm := audio[44:]
	configPath := nativeConfig(t)
	t.Logf("the fixture holds %d bytes of PCM", len(pcm))

	peer := startNativeWorker(t, "--catalog", catalog, "--model-cache", store, "--config", configPath)

	// The load: the sessions share the single heavy slot of the worker.
	sessions := make([]string, 0, nativeLoadSessions)
	for i := 0; i < nativeLoadSessions; i++ {
		id, ok := peer.createSession(fmt.Sprintf("create-%d", i))
		if !ok {
			t.Fatalf("the worker refused the session %d:\n%s", i, peer.logs.String())
		}
		sessions = append(sessions, id)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for _, id := range sessions {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			peer.feedLoop(id, pcm, stop)
		}(id)
	}
	stopped := false
	defer func() {
		if !stopped {
			close(stop)
			wg.Wait()
		}
	}()

	// The worker refuses the load when the state machine is overloaded.
	refusal, ok := peer.waitForBackpressure(180 * time.Second)
	if !ok {
		t.Fatalf("the worker refused nothing under the load:\n%s", peer.logs.String())
	}
	t.Logf("the worker refused the load with %q", refusal.Type)

	// The log of the subprocess holds the transitions of the state machine.
	logs := peer.logs.String()
	t.Logf("the log of the worker:\n%s", logs)
	if !strings.Contains(logs, "adaptive state changed") {
		t.Fatalf("the log of the worker holds no transition of the state machine:\n%s", logs)
	}
	if !strings.Contains(logs, "from=NORMAL to=DEGRADED") {
		t.Fatalf("the state machine of the worker never reached the degraded state:\n%s", logs)
	}
	if !strings.Contains(logs, "from=DEGRADED to=OVERLOADED") {
		t.Fatalf("the state machine of the worker never reached the overload state:\n%s", logs)
	}
	// The record of a transition holds the state, the next state and the
	// reason of the transition, and nothing else.
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, "adaptive state changed") {
			continue
		}
		for _, forbidden := range []string{"text=", "transcript", "seg-"} {
			if strings.Contains(line, forbidden) {
				t.Fatalf("the record of the transition holds %q:\n%s", forbidden, line)
			}
		}
	}

	// The load stops: the worker recognises the audio again.
	close(stop)
	stopped = true
	wg.Wait()
	transcript := ""
	deadline := time.Now().Add(240 * time.Second)
	for time.Now().Before(deadline) {
		id, ok := peer.createSession("recover")
		if !ok {
			time.Sleep(time.Second)
			continue
		}
		seq := uint64(1)
		var startSample uint64
		offset := 0
		for offset < len(pcm) {
			end := offset + nativeFrameBytes
			if end > len(pcm) {
				end = len(pcm)
			}
			if err := peer.feed(id, seq, startSample, pcm[offset:end]); err != nil {
				break
			}
			seq++
			startSample += uint64((end - offset) / 2)
			offset = end
		}
		text, ok := peer.finish(id, "finish")
		if !ok {
			time.Sleep(time.Second)
			continue
		}
		transcript = text
		break
	}
	if strings.TrimSpace(transcript) == "" {
		t.Fatalf("the real model recognised no text:\n%s", peer.logs.String())
	}
	t.Logf("the worker recognised %q", transcript)

	// The log of the subprocess holds no transcript of the session.
	logs = peer.logs.String()
	if strings.Contains(logs, transcript) {
		t.Fatalf("the log of the worker holds the text of a session:\n%s", logs)
	}
}

// TestTheWorkerModeRefusesTheOverloadAndRecovers is the native acceptance of
// the worker mode of the product.
//
// The product is started with the worker runtime, so the parent process
// spawns the worker subprocess. The load of the realtime sessions grows the
// age of the queue of the worker, so the state machine of the worker refuses
// the new requests: the REST endpoint answers 429 with a Retry-After header,
// the realtime endpoint answers a BACKPRESSURE error and ends the session
// with a normal closure. When the load is gone, the product recognises the
// audio again.
func TestTheWorkerModeRefusesTheOverloadAndRecovers(t *testing.T) {
	budget := newNativeTestBudget(t)
	t.Logf("stage=budget_init has_limit=%t reserve_ms=%d", budget.hasLimit, budget.reserve.Milliseconds())

	store := nativeStore(t)
	catalog := nativeCatalogPath(t)
	entry := nativeEntry(t)
	audio := nativeFixture(t, entry)
	pcm := audio[44:]
	configPath := nativeConfig(t)
	workerPath, err := nativeBinaryWithContext(t, budget.ctx, "./cmd/voxkite-worker", "voxkite-worker", "native")
	if err != nil {
		if errors.Is(err, errNativeBudgetExhausted) {
			budget.logExhausted(t, "build_worker", 0, nil)
			t.Fatalf("stage=build_worker reason=BUDGET_EXHAUSTED")
		}
		t.Fatal(err)
	}
	parentPath, err := nativeBinaryWithContext(t, budget.ctx, "./cmd/voxkite", "voxkite", "")
	if err != nil {
		if errors.Is(err, errNativeBudgetExhausted) {
			budget.logExhausted(t, "build_product", 0, nil)
			t.Fatalf("stage=build_product reason=BUDGET_EXHAUSTED")
		}
		t.Fatal(err)
	}
	tokenFile, token, adminToken := nativeCredentials(t)
	port := nativeFreePort(t)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	logs := &nativeLog{}
	cmd := exec.Command(parentPath, "serve",
		"--runtime", "worker",
		"--worker-path", workerPath,
		"--config", configPath,
		"--catalog", catalog,
		"--model-cache", store,
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--token-file", tokenFile)
	cmd.Stderr = logs
	configureNativeCleanup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("the product cannot be started: %v", err)
	}
	t.Cleanup(func() {
		cleanupNativeProcess(t, cmd)
		_ = cmd.Wait()
	})

	// The product is ready when the worker of the supervisor is ready.
	if err := nativeWaitReady(budget.ctx, addr, budget.clamp(120*time.Second)); err != nil {
		if errors.Is(err, errNativeBudgetExhausted) {
			budget.logExhausted(t, "readiness", 0, nil)
			t.Fatalf("stage=readiness reason=BUDGET_EXHAUSTED")
		}
		t.Fatal("product readiness failed: NOT_READY")
	}
	t.Log("product ready; starting realtime load")

	// The load: the realtime sessions feed the real audio at the same time.
	load := make([]*nativeRealtime, 0, nativeLoadSessions)
	stop := make(chan struct{})
	var wg sync.WaitGroup
	stopped := false
	defer func() {
		if !stopped {
			close(stop)
			for _, client := range load {
				_ = client.conn.CloseNow()
			}
			wg.Wait()
		}
	}()
	for i := 0; i < nativeLoadSessions; i++ {
		client, err := nativeDialWithContext(t, budget.ctx, addr, token)
		if err != nil {
			if errors.Is(err, errNativeBudgetExhausted) {
				budget.logExhausted(t, "load_dial", 0, load)
				t.Fatalf("stage=load_dial reason=BUDGET_EXHAUSTED index=%d", i)
			}
			t.Fatalf("the realtime endpoint cannot be reached: %v", err)
		}
		load = append(load, client)
		client.create(t, nativeASRModelID)
		if category, code := client.waitForCreated(budget.clamp(120 * time.Second)); category != "created" {
			logNativeLoadDiagnostic(t, client, "create_failed", 0, i)
			if budget.ctx.Err() != nil {
				budget.logExhausted(t, "load_create", 0, load)
				t.Fatalf("stage=load_create reason=BUDGET_EXHAUSTED index=%d category=%s code=%s", i, category, code)
			}
			t.Fatalf("realtime load session creation failed: SESSION_NOT_CREATED index=%d category=%s code=%s", i, category, code)
		}
	}
	for _, client := range load {
		wg.Add(1)
		go func(c *nativeRealtime) {
			defer wg.Done()
			c.feedLoop(pcm, stop)
		}(client)
	}

	// The REST endpoint refuses the request while the capacity is overloaded.
	status := 0
	retry := ""
	body := []byte(nil)
	t.Log("realtime load started; probing REST overload")
	attempts := 0
	deadline := time.Now().Add(budget.clamp(240 * time.Second))
	for time.Now().Before(deadline) && budget.ctx.Err() == nil {
		attempts++
		if attempts <= 256 || attempts%100 == 0 {
			created, failed, closed := nativeLoadCounts(load)
			t.Logf("stage=rest_probe_start probe=%d load_created=%d load_error=%d load_closed=%d load_active=%d", attempts, created, failed, closed, created-closed)
			for i, client := range load {
				logNativeLoadDiagnostic(t, client, "rest_probe", attempts, i)
			}
		}
		status, retry, body = nativeTranscribeWithBudget(t, budget, "rest_probe", attempts, load, addr, token, audio)
		if attempts <= 3 || attempts%10 == 0 || status != http.StatusOK {
			t.Logf("REST overload probe %d: status %d", attempts, status)
		}
		if status == http.StatusTooManyRequests {
			break
		}
		if status != http.StatusOK {
			t.Fatalf("unexpected REST status: %d", status)
		}
	}
	t.Logf("stage=rest_probe_end probes=%d status=%d retry_after_present=%t", attempts, status, retry != "")
	if status != http.StatusTooManyRequests {
		if budget.ctx.Err() != nil {
			budget.logExhausted(t, "rest_probe", attempts, load)
			t.Fatalf("stage=rest_probe reason=BUDGET_EXHAUSTED probes=%d", attempts)
		}
		t.Fatal("REST overload not observed: NO_BACKPRESSURE")
	}
	if retry == "" {
		t.Fatal("the answer holds no Retry-After header")
	}
	var envelope struct {
		Error speech.ErrorBody
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal("invalid error envelope: INVALID_ENVELOPE")
	}
	if envelope.Error.Code != speech.CodeBackpressure {
		t.Fatal("REST refusal has unexpected code: UNEXPECTED_CODE")
	}
	if !envelope.Error.Retryable {
		t.Fatal("the refusal is not retryable")
	}

	// The realtime endpoint refuses a new session while the capacity is
	// overloaded and ends the session with a normal closure.
	refused, err := nativeDialWithContext(t, budget.ctx, addr, token)
	if err != nil {
		if errors.Is(err, errNativeBudgetExhausted) {
			budget.logExhausted(t, "ws_refusal_dial", attempts, load)
			t.Fatalf("stage=ws_refusal_dial reason=BUDGET_EXHAUSTED")
		}
		t.Fatalf("the realtime endpoint cannot be reached: %v", err)
	}
	refused.create(t, nativeASRModelID)
	frame := refused.waitForError(budget.clamp(120 * time.Second))
	if frame == nil {
		if budget.ctx.Err() != nil {
			budget.logExhausted(t, "ws_refusal_error", attempts, load)
			t.Fatalf("stage=ws_refusal_error reason=BUDGET_EXHAUSTED")
		}
		t.Fatal("realtime overload not observed: NO_BACKPRESSURE")
	}
	t.Log("stage=ws_refusal received=true")
	detail, ok := frame["error"].(map[string]any)
	if !ok {
		t.Fatal("realtime refusal missing error: INVALID_ENVELOPE")
	}
	if detail["code"] != string(speech.CodeBackpressure) {
		t.Fatal("realtime refusal has unexpected code: UNEXPECTED_CODE")
	}
	if detail["retryable"] != true {
		t.Fatal("realtime refusal is not retryable")
	}
	if status := refused.closeStatus(budget.clamp(60 * time.Second)); status != websocket.StatusNormalClosure {
		if budget.ctx.Err() != nil {
			budget.logExhausted(t, "ws_refusal_close", attempts, load)
			t.Fatalf("stage=ws_refusal_close reason=BUDGET_EXHAUSTED status=%d", status)
		}
		t.Fatalf("the close status of the realtime endpoint is %d, want %d", status, websocket.StatusNormalClosure)
	}

	// The metrics of the parent process hold the state of the state
	// machine of the worker: the parent process pulls it over the IPC
	// connection and mirrors it on its own metrics endpoint (ADR 0001-BW).
	metrics, err := nativeMetricsRequest(budget.ctx, addr, adminToken)
	if err != nil {
		if errors.Is(err, errNativeBudgetExhausted) {
			budget.logExhausted(t, "metrics", attempts, load)
			t.Fatalf("stage=metrics reason=BUDGET_EXHAUSTED")
		}
		t.Fatal(err)
	}
	t.Logf("stage=metrics adaptive_state_present=%t", hasAdaptiveStateSample(metrics))
	if !hasAdaptiveStateSample(metrics) {
		t.Fatal("adaptive state metric missing: METRIC_MISSING")
	}

	// The load stops: the product recognises the audio again.
	close(stop)
	stopped = true
	wg.Wait()
	for _, client := range load {
		_ = client.conn.CloseNow()
	}
	t.Log("stage=recovery_start")
	transcript := ""
	deadline = time.Now().Add(budget.clamp(240 * time.Second))
	for time.Now().Before(deadline) && budget.ctx.Err() == nil {
		status, _, body = nativeTranscribeWithBudget(t, budget, "recovery", 0, nil, addr, token, audio)
		if status == http.StatusOK {
			var answer struct {
				Text string
			}
			if err := json.Unmarshal(body, &answer); err != nil {
				t.Fatal("invalid transcript envelope: INVALID_ENVELOPE")
			}
			transcript = answer.Text
			break
		}
		if status != http.StatusTooManyRequests {
			t.Fatalf("unexpected REST status: %d", status)
		}
		select {
		case <-budget.ctx.Done():
		case <-time.After(time.Second):
		}
	}
	if strings.TrimSpace(transcript) == "" {
		if budget.ctx.Err() != nil {
			budget.logExhausted(t, "recovery", 0, nil)
			t.Fatalf("stage=recovery reason=BUDGET_EXHAUSTED")
		}
		t.Fatal("recovery transcript empty: EMPTY_TRANSCRIPT")
	}
	t.Log("stage=recovery transcript_nonempty=true")
}
