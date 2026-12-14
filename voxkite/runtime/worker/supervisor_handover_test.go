package worker

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestSupervisorRecoversWhenWakePingCannotBeQueued(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type != protocol.CmdRuntimeCapabilities {
			defaultFakeScript(c, env)
			return
		}
		// Leave stdout and the fake process alive after breaking stdin.
		<-c.exited
	}}
	s, clk := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)
	child := spawner.last()

	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatal(err)
	}
	env.RequestID = s.NewRequestID()
	env.Generation = 1
	if err := conn.SendJSON(env); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the fake worker entering the command handler", func() bool {
		return len(child.envelopesOfType(protocol.CmdRuntimeCapabilities)) == 1
	})
	if err := child.in.CloseRead(); err != nil {
		t.Fatal(err)
	}
	if err := conn.SendJSON(env); err != nil {
		t.Fatal(err)
	}
	select {
	case <-conn.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the IPC writer did not exit on the broken input")
	}
	if conn.WriteError() == nil {
		t.Fatal("the IPC writer exited without a write error")
	}
	handed, generation, err := s.Conn()
	if handed != nil || generation != 0 || speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("Conn = %p, %d, %v; want nil, 0, UNAVAILABLE", handed, generation, err)
	}
	if got := child.pings.Load(); got != 0 {
		t.Errorf("first worker received %d pings; want 0", got)
	}
	waitFor(t, "the failed worker to enter backoff", func() bool {
		return s.State() == StateBackoff
	})
	if !child.killed.Load() {
		t.Error("the failed worker was not killed")
	}
	if conn, generation, err := s.Conn(); conn != nil || generation != 0 || speech.CodeOf(err) != speech.CodeUnavailable {
		t.Errorf("Conn during backoff = %p, %d, %v; want nil, 0, UNAVAILABLE", conn, generation, err)
	}

	clk.Advance(time.Second)
	waitFor(t, "the replacement worker", func() bool { return s.State() == StateReady })
	if conn, generation, err := s.Conn(); conn == nil || generation != 2 || err != nil {
		t.Errorf("retried Conn = %p, %d, %v; want a generation 2 connection", conn, generation, err)
	}
	if got := spawner.count(); got != 2 {
		t.Errorf("spawns = %d; want 2", got)
	}
	if got := spawner.last().pings.Load(); got != 1 {
		t.Errorf("replacement worker received %d pings; want 1", got)
	}
}

func TestSupervisorRejectsEOFWhileWakingTheReader(t *testing.T) {
	spawner := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdPing {
			c.exit(errors.New("the worker died before sending its pong"))
			return
		}
		defaultFakeScript(c, env)
	}}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	conn, generation, err := s.Conn()
	if conn != nil || generation != 0 || speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("Conn = %p, %d, %v; want nil, 0, UNAVAILABLE", conn, generation, err)
	}
	if got := spawner.last().pings.Load(); got != 1 {
		t.Errorf("worker received %d pings; want 1", got)
	}
}

func TestSupervisorHandsOverToOnlyOneCaller(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	codes := make(chan speech.Code, 2)
	call := func() {
		conn, generation, err := s.Conn()
		if err == nil && (conn == nil || generation != 1) {
			t.Errorf("successful Conn = %p, %d; want a generation 1 connection", conn, generation)
		}
		if err != nil && (conn != nil || generation != 0) {
			t.Errorf("failed Conn = %p, %d; want nil, 0", conn, generation)
		}
		codes <- speech.CodeOf(err)
	}
	go call()
	go call()

	counts := make(map[speech.Code]int)
	for i := 0; i < cap(codes); i++ {
		select {
		case code := <-codes:
			counts[code]++
		case <-time.After(5 * time.Second):
			t.Fatal("a caller is still waiting for Conn")
		}
	}
	if counts[""] != 1 || counts[speech.CodeUnavailable] != 1 {
		t.Errorf("Conn outcomes = %v; want one success and one UNAVAILABLE", counts)
	}
	if got := spawner.last().pings.Load(); got != 1 {
		t.Errorf("worker received %d pings; want 1", got)
	}
}

func TestSupervisorRedactsStderrFromHandedOverWorker(t *testing.T) {
	t.Setenv("HOME", "/voxkite-test/g14-user")
	t.Setenv("USERPROFILE", "C:\\voxkite-test\\g14-user")

	logs := &syncBuffer{}
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, func(o *Options) { o.Logger = logger })
	startSupervisor(t, s)
	if _, _, err := s.Conn(); err != nil {
		t.Fatal(err)
	}

	child := spawner.last()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	model := filepath.Join(home, "model.onnx")
	other := filepath.Join(string(filepath.Separator), "models", "g14-user", "other.onnx")
	line := "loading " + model + " and " + other
	// The two writes split the path of the model.
	split := len(home) / 2
	if _, err := child.stderr.Write([]byte(line[:len("loading ")+split])); err != nil {
		t.Fatal(err)
	}
	if _, err := child.stderr.Write([]byte(line[len("loading ")+split:])); err != nil {
		t.Fatal(err)
	}
	child.exit(speech.NewError(speech.CodeInternal, "private-raw-wait-error"))
	waitFor(t, "the handed-over worker's logs", func() bool {
		return s.State() == StateBackoff && strings.Contains(logs.String(), "worker: log lines omitted")
	})

	out := logs.String()
	for _, want := range []string{
		"worker: log lines omitted",
		"unknown_lines=1",
		"code=INTERNAL",
	} {
		// TextHandler escapes the path separators on Windows.
		want = strings.ReplaceAll(want, "\\", "\\\\")
		if got := strings.Count(out, want); got != 1 {
			t.Errorf("logs contain %q %d times; want 1", want, got)
		}
	}
	for _, private := range []string{"voxkite-test", "g14-user", "private-raw-wait-error"} {
		if strings.Contains(out, private) {
			t.Errorf("logs include private text %q", private)
		}
	}
}
