package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// capturedRecord is one record that the logger of the supervisor wrote.
type capturedRecord struct {
	// level is the level of the record.
	level slog.Level
	// msg is the message of the record.
	msg string
	// attrs holds the attributes of the record by their key.
	attrs map[string]string
}

// captureStore keeps the records of a logger.
//
// The store is shared by every handler of one logger, so the records of a
// logger with attributes land in the same store.
type captureStore struct {
	// mu guards the records.
	mu sync.Mutex
	// records holds the records of the logger.
	records []capturedRecord
}

// captureHandler keeps the records of a logger so that a test can inspect
// them.
type captureHandler struct {
	// store keeps the records.
	store *captureStore
	// min is the lowest level that the handler accepts.
	min slog.Level
	// attrs holds the attributes that the logger carries.
	attrs map[string]string
}

// newCaptureHandler returns a handler that keeps the records of level min
// and above.
func newCaptureHandler(min slog.Level) *captureHandler {
	return &captureHandler{store: &captureStore{}, min: min, attrs: map[string]string{}}
}

// Enabled reports whether the handler accepts the level.
func (h *captureHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.min
}

// Handle keeps the record.
func (h *captureHandler) Handle(_ context.Context, record slog.Record) error {
	attrs := make(map[string]string, len(h.attrs)+record.NumAttrs())
	for key, value := range h.attrs {
		attrs[key] = value
	}
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.String()
		return true
	})
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	h.store.records = append(h.store.records, capturedRecord{level: record.Level, msg: record.Message, attrs: attrs})
	return nil
}

// WithAttrs returns a handler that carries the given attributes.
func (h *captureHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	merged := make(map[string]string, len(h.attrs)+len(attrs))
	for key, value := range h.attrs {
		merged[key] = value
	}
	for _, attr := range attrs {
		merged[attr.Key] = attr.Value.String()
	}
	return &captureHandler{store: h.store, min: h.min, attrs: merged}
}

// WithGroup returns the handler itself.
func (h *captureHandler) WithGroup(string) slog.Handler { return h }

// snapshot returns the records of the logger.
func (h *captureHandler) snapshot() []capturedRecord {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	out := make([]capturedRecord, len(h.store.records))
	copy(out, h.store.records)
	return out
}

// adaptiveRecords returns the records whose message names the transition of
// the adaptive state machine.
func (h *captureHandler) adaptiveRecords() []capturedRecord {
	var out []capturedRecord
	for _, record := range h.snapshot() {
		if record.msg == adaptiveTransitionMessage {
			out = append(out, record)
		}
	}
	return out
}

// transitionLine returns the line of the worker that holds a transition of
// the adaptive state machine.
//
// The line is the line that the worker really writes: the text handler of
// log/slog writes a message that holds a space between quotes.
func transitionLine(from, to, reason string) string {
	return `time=2026-12-08T20:28:25.847+08:00 level=INFO msg="adaptive state changed" from=` +
		from + ` to=` + to + ` reason=` + reason
}

// writeWorkerLog writes the lines into the log of the worker and lets the
// worker leave.
func writeWorkerLog(t *testing.T, spawner *fakeSpawner, lines ...string) {
	t.Helper()
	child := spawner.last()
	if _, err := child.stderr.Write([]byte(strings.Join(lines, "\n") + "\n")); err != nil {
		t.Fatalf("Write error = %v; want nil", err)
	}
	child.exit(errors.New("the worker crashed"))
}

// TestSupervisorPromotesTheTransitionOfTheWorkerToInfo checks that the
// parent sees the transition of the adaptive state machine of the worker at
// the default level of its logger.
//
// The parent relays the log of the worker at the debug level, so a
// transition that stays at the debug level is invisible to the operator of
// the product. The transition is therefore lifted to the info level, and it
// carries the message and the three attributes of the transition.
func TestSupervisorPromotesTheTransitionOfTheWorkerToInfo(t *testing.T) {
	handler := newCaptureHandler(slog.LevelInfo)
	logger := slog.New(handler)
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) { o.Logger = logger })
	startSupervisor(t, s)

	writeWorkerLog(t, spawner, transitionLine("NORMAL", "DEGRADED", "queue_age"))
	waitFor(t, "the transition of the worker", func() bool {
		return len(handler.adaptiveRecords()) > 0
	})

	records := handler.adaptiveRecords()
	if len(records) != 1 {
		t.Fatalf("the log holds %d transitions; want 1", len(records))
	}
	record := records[0]
	if record.level != slog.LevelInfo {
		t.Errorf("the transition is at the level %v; want INFO", record.level)
	}
	if record.msg != adaptiveTransitionMessage {
		t.Errorf("the message of the transition is %q; want %q", record.msg, adaptiveTransitionMessage)
	}
	for key, want := range map[string]string{
		"from":   "NORMAL",
		"to":     "DEGRADED",
		"reason": "queue_age",
	} {
		got, ok := record.attrs[key]
		if !ok {
			t.Errorf("the transition holds no %q: %v", key, record.attrs)
			continue
		}
		if got != want {
			t.Errorf("the %q of the transition is %q; want %q", key, got, want)
		}
	}
	if len(record.attrs) != 3 {
		t.Errorf("the transition holds the attributes %v; want from, to and reason", record.attrs)
	}
}

// TestThePromotedTransitionHoldsNoTranscript checks that the promoted
// record holds no transcript of a session.
//
// The log of the worker may hold a line that names a transcript, and the
// parent must not copy that text into the record that it lifts to the info
// level. The record of the parent holds the message and the three
// attributes of the transition and nothing else.
func TestThePromotedTransitionHoldsNoTranscript(t *testing.T) {
	const transcript = "the quick brown fox jumps over the lazy dog"
	handler := newCaptureHandler(slog.LevelInfo)
	logger := slog.New(handler)
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) { o.Logger = logger })
	startSupervisor(t, s)

	writeWorkerLog(t, spawner,
		`time=2026-12-08T20:28:26.847+08:00 level=INFO msg="the session ended" text="`+transcript+`"`,
		transitionLine("DEGRADED", "OVERLOADED", "pending_audio"),
	)
	waitFor(t, "the transition of the worker", func() bool {
		return len(handler.adaptiveRecords()) > 0
	})

	records := handler.adaptiveRecords()
	if len(records) != 1 {
		t.Fatalf("the log holds %d transitions; want 1", len(records))
	}
	record := records[0]
	if strings.Contains(record.msg, transcript) {
		t.Errorf("the message of the transition holds the transcript: %q", record.msg)
	}
	for key, value := range record.attrs {
		if strings.Contains(value, transcript) {
			t.Errorf("the %q of the transition holds the transcript: %q", key, value)
		}
	}
	// The transcript must not appear in the parent log.
	for _, other := range handler.snapshot() {
		if strings.Contains(other.msg, transcript) {
			t.Errorf("an info record holds the transcript: %q", other.msg)
		}
		for key, value := range other.attrs {
			if strings.Contains(value, transcript) {
				t.Errorf("the %q of an info record holds the transcript: %q", key, value)
			}
		}
	}
}

func TestInvalidTransitionsAreCounted(t *testing.T) {
	handler := newCaptureHandler(slog.LevelDebug)
	s := &Supervisor{log: slog.New(handler)}
	lines := []string{
		`msg="adaptive state changed" from=NORMAL to=DEGRADED`,
		transitionLine("NORMAL", "DEGRADED", "queue_age") + " from=NORMAL",
		transitionLine("NORMAL", "DEGRADED", "queue_age") + " to=DEGRADED",
		transitionLine("NORMAL", "DEGRADED", "queue_age") + " reason=queue_age",
		transitionLine("NORMAL", "DEGRADED", "queue_age") + " msg=other",
		"private native diagnostic",
	}
	s.reportWorkerLogText(strings.Join(lines, "\n"))
	if len(handler.adaptiveRecords()) != 0 {
		t.Fatal("invalid transition forwarded")
	}
	records := handler.snapshot()
	if len(records) != 1 || records[0].msg != "worker: log lines omitted" || records[0].attrs["unknown_lines"] != "6" {
		t.Fatalf("unexpected diagnostic: %+v", records)
	}
}

func TestWorkerLogPrivacyAndLimit(t *testing.T) {
	handler := newCaptureHandler(slog.LevelDebug)
	s := &Supervisor{log: slog.New(handler)}
	lines := []string{"secret raw diagnostic", transitionLine("SECRET", "NORMAL", "recovery"), transitionLine("NORMAL", "SECRET", "recovery"), transitionLine("NORMAL", "DEGRADED", "secret_reason")}
	for i := 0; i < 130; i++ {
		lines = append(lines, transitionLine("NORMAL", "DEGRADED", "queue_age"))
	}
	s.reportWorkerLogText(strings.Join(lines, "\n"))
	if got := len(handler.adaptiveRecords()); got != 128 {
		t.Errorf("forwarded %d transitions; want 128", got)
	}
	records := handler.snapshot()
	last := records[len(records)-1]
	if last.msg != "worker: log lines omitted" || last.attrs["unknown_lines"] != "4" || last.attrs["excess_transitions"] != "2" {
		t.Errorf("unexpected aggregate: %+v", last)
	}
	for _, record := range records {
		if strings.Contains(strings.ToLower(record.msg), "secret") {
			t.Errorf("raw message leaked: %v", record)
		}
		for _, value := range record.attrs {
			if strings.Contains(strings.ToLower(value), "secret") {
				t.Errorf("raw attribute leaked: %v", record)
			}
		}
	}
}

func TestAdaptiveTransitionAllowedValues(t *testing.T) {
	for _, state := range []string{"NORMAL", "DEGRADED", "OVERLOADED"} {
		for _, reason := range []string{"rtf_ewma", "pending_audio", "queue_age", "buffer_util", "recovery", "idle_recovery"} {
			if _, ok := parseAdaptiveTransition(transitionLine(state, state, reason)); !ok {
				t.Errorf("rejected %s %s", state, reason)
			}
		}
	}
	for _, line := range []string{transitionLine("unknown", "NORMAL", "recovery"), transitionLine("NORMAL", "unknown", "recovery"), transitionLine("NORMAL", "DEGRADED", "unknown")} {
		if _, ok := parseAdaptiveTransition(line); ok {
			t.Errorf("accepted %q", line)
		}
	}
}

func TestAdaptiveLiveProcessHelper(t *testing.T) {
	if os.Getenv("VOXKITE_ADAPTIVE_HELPER") != "1" {
		return
	}
	fmt.Fprintln(os.Stderr, "private-canary-secret")
	fmt.Fprintln(os.Stderr, transitionLine("NORMAL", "DEGRADED", "queue_age"))
	if err := serviceWorkerHelper(); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}

func TestAdaptiveLiveDefaultSpawn(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	handler := newCaptureHandler(slog.LevelDebug)
	s, err := New(Options{Spec: Spec{Binary: binary, Args: []string{"-test.run=^TestAdaptiveLiveProcessHelper$"}, Env: append(os.Environ(), "VOXKITE_ADAPTIVE_HELPER=1", "VOXKITE_MARKER="+filepath.Join(t.TempDir(), "marker"))}, Logger: slog.New(handler), HeartbeatInterval: time.Hour, ShutdownTimeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	})
	deadline := time.After(time.Second)
	for len(handler.adaptiveRecords()) == 0 {
		select {
		case <-deadline:
			t.Fatal("transition not delivered while process is running")
		default:
			time.Sleep(time.Millisecond)
		}
	}
	record := handler.adaptiveRecords()[0]
	if record.attrs["from"] != "NORMAL" || record.attrs["to"] != "DEGRADED" || record.attrs["reason"] != "queue_age" {
		t.Fatalf("unexpected fields: %+v", record.attrs)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "retirement diagnostics", func() bool {
		for _, r := range handler.snapshot() {
			if r.msg == "worker: log lines omitted" {
				return true
			}
		}
		return false
	})
	if len(handler.adaptiveRecords()) != 1 {
		t.Fatalf("duplicate transition: %+v", handler.adaptiveRecords())
	}
	for _, r := range handler.snapshot() {
		if strings.Contains(fmt.Sprint(r), "private-canary-secret") {
			t.Fatal("private diagnostic leaked")
		}
	}
}

type adaptiveLiveGate struct {
	slog.Handler
	entered, release chan struct{}
	once             sync.Once
}

func (h *adaptiveLiveGate) Handle(ctx context.Context, r slog.Record) error {
	if r.Message == adaptiveTransitionMessage {
		h.once.Do(func() { close(h.entered) })
		<-h.release
	}
	return h.Handler.Handle(ctx, r)
}
func TestAdaptiveLiveBlockedLoggerDoesNotBlockRestart(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gate := &adaptiveLiveGate{Handler: newCaptureHandler(slog.LevelDebug), entered: make(chan struct{}), release: make(chan struct{})}
	var release sync.Once
	t.Cleanup(func() { release.Do(func() { close(gate.release) }) })
	s, err := New(Options{Spec: Spec{Binary: binary, Args: []string{"-test.run=^TestAdaptiveLiveProcessHelper$"}, Env: append(os.Environ(), "VOXKITE_ADAPTIVE_HELPER=1", "VOXKITE_MARKER="+filepath.Join(t.TempDir(), "marker"))}, Logger: slog.New(gate), HeartbeatInterval: time.Hour, ShutdownTimeout: 50 * time.Millisecond, BackoffBase: time.Millisecond, BackoffMax: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		release.Do(func() { close(gate.release) })
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.Shutdown(ctx)
	})
	select {
	case <-gate.entered:
	case <-time.After(time.Second):
		t.Fatal("logger not entered")
	}
	s.mu.Lock()
	proc := s.proc
	s.mu.Unlock()
	if err := proc.Kill(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "next generation", func() bool { return s.Generation() >= 2 && s.State() == StateReady })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown blocked: %v", err)
	}
	release.Do(func() { close(gate.release) })
}

func TestAdaptiveLiveLimitAndCongestionAccounting(t *testing.T) {
	sink := newLogSink()
	accepted := 0
	sink.enableLive(func(adaptiveTransition) bool { accepted++; return false })
	line := transitionLine("NORMAL", "DEGRADED", "queue_age") + "\n"
	if _, err := sink.Write([]byte(strings.Repeat(line, 130) + "private-canary\n")); err != nil {
		t.Fatal(err)
	}
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	live, unknown, excess, dropped := sink.liveSummary()
	if !live || accepted != 128 || unknown != 1 || excess != 2 || dropped != 128 {
		t.Fatalf("live=%v accepted=%d unknown=%d excess=%d dropped=%d", live, accepted, unknown, excess, dropped)
	}
}
