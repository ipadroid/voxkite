//go:build unix

package worker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

// TestLogLoadHelper is a controlled protocol peer, not a native provider.
func TestLogLoadHelper(t *testing.T) {
	if os.Getenv("VOXKITE_LOG_LOAD_HELPER") != "1" {
		return
	}
	if err := logLoadHelper(); err != nil {
		fmt.Fprintln(os.Stderr, "fixture failed:", err)
		os.Exit(2)
	}
	os.Exit(0)
}

func logLoadHelper() error {
	marker := os.Getenv("VOXKITE_LOG_LOAD_MARKER")
	if err := os.WriteFile(marker+".pid", []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
		return err
	}
	// Each phase exceeds 64 KiB. The payload represents ordinary unknown
	// diagnostic lines, including a canary that must not reach the parent log.
	line := "synthetic-worker-private-canary " + strings.Repeat("x", 96) + "\n"
	writeLoad := func() error {
		for i := 0; i < 600; i++ {
			if _, err := io.WriteString(os.Stderr, line); err != nil {
				return err
			}
		}
		return nil
	}
	if err := writeLoad(); err != nil {
		return err
	}
	for {
		frame, err := ipc.ReadFrame(os.Stdin)
		if err != nil {
			return err
		}
		env, err := ipc.DecodeJSON(frame)
		if err != nil {
			return err
		}
		var typ string
		var payload any
		switch env.Type {
		case protocol.CmdHello:
			typ = protocol.CmdHelloAck
			payload = protocol.HelloAckPayload{ProtocolMajor: protocol.Version}
		case protocol.CmdPing:
			typ = protocol.CmdPong
			// Keep the ping outstanding while the parent drains another
			// log batch larger than its retained stderr budget.
			if err := writeLoad(); err != nil {
				return err
			}
		case protocol.CmdShutdown:
			return os.WriteFile(marker+".shutdown", []byte("shutdown received"), 0600)
		default:
			return fmt.Errorf("unexpected command: %s", env.Type)
		}
		reply, err := protocol.NewEnvelope(typ, payload)
		if err != nil {
			return err
		}
		reply.RequestID, reply.Generation = env.RequestID, env.Generation
		if err := ipc.WriteJSONFrame(os.Stdout, reply); err != nil {
			return err
		}
		if env.Type == protocol.CmdHello {
			if err := writeLoad(); err != nil {
				return err
			}
		}
		if env.Type == protocol.CmdPing {
			if err := writeLoad(); err != nil {
				return err
			}
			if err := os.WriteFile(marker+".complete", []byte("load complete after pong"), 0600); err != nil {
				return err
			}
		}
	}
}

func TestLogLoadOverlapsHandshakeAndPing(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "worker")
	logs := &syncBuffer{}
	s, err := wk.New(wk.Options{
		Spec: wk.Spec{
			Binary: binary,
			Args:   []string{"-test.run=^TestLogLoadHelper$"},
			Env:    append(os.Environ(), "VOXKITE_LOG_LOAD_HELPER=1", "VOXKITE_LOG_LOAD_MARKER="+marker),
		},
		Logger:            slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		HeartbeatInterval: time.Hour,
		HeartbeatTimeout:  10 * time.Second,
		StartupTimeout:    10 * time.Second,
		ShutdownTimeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Start(ctx); err != nil {
		t.Fatalf("handshake during load: %v", err)
	}
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			stopSupervisor(t, s)
		}
	})
	pidBytes, err := os.ReadFile(marker + ".pid")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(pidBytes))
	if err != nil {
		t.Fatal(err)
	}
	// Conn performs a ping/pong handover; the child writes a further load
	// phase only after sending pong, then signals completion via the marker.
	conn, _, err := s.Conn()
	if err != nil {
		t.Fatalf("ping/pong during load: %v", err)
	}
	if conn == nil {
		t.Fatal("handover returned no connection")
	}
	waitFor(t, "post-pong log phase", func() bool { _, err := os.Stat(marker + ".complete"); return err == nil })
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	stopped = true
	if _, err := os.Stat(marker + ".shutdown"); err != nil {
		t.Fatalf("worker did not receive shutdown: %v", err)
	}
	if proc, ok := findProcess(pid); ok {
		t.Fatalf("worker not reaped: %+v", proc)
	}
	waitFor(t, "retirement diagnostics", func() bool {
		out := logs.String()
		return strings.Contains(out, "worker: the log of the worker was truncated") && strings.Contains(out, "worker: log lines omitted")
	})
	dec := json.NewDecoder(strings.NewReader(logs.String()))
	truncated, omitted := false, false
	for {
		var record map[string]any
		err := dec.Decode(&record)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("invalid parent log: %v", err)
		}
		for key := range record {
			switch key {
			case "time", "level", "msg", "dropped_bytes", "unknown_lines", "excess_transitions", "code":
			default:
				t.Errorf("unexpected parent log field %q", key)
			}
		}
		switch record["msg"] {
		case "worker: the log of the worker was truncated":
			truncated = true
			if n, ok := record["dropped_bytes"].(float64); !ok || n <= 0 {
				t.Errorf("invalid dropped byte count: %v", record)
			}
		case "worker: log lines omitted":
			omitted = true
			if n, ok := record["unknown_lines"].(float64); !ok || n <= 0 {
				t.Errorf("invalid omitted line count: %v", record)
			}
		case "worker: cannot close the connection":
			if record["code"] != "INTERNAL" {
				t.Errorf("unexpected connection error code: %v", record)
			}
		default:
			t.Errorf("unexpected parent log record: %v", record)
		}
	}
	if !truncated || !omitted {
		t.Errorf("missing aggregate diagnostics: %s", logs.String())
	}
	if strings.Contains(logs.String(), "synthetic-worker-private-canary") || strings.Contains(logs.String(), marker) {
		t.Error("parent log exposed fixture content or path")
	}
}
