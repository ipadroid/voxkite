package worker

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// newBorrowedRuntime returns a runtime that talks over the connection of the
// supervisor.
func newBorrowedRuntime(t *testing.T, s *Supervisor) (*Runtime, uint64) {
	t.Helper()
	conn, generation, err := s.Conn()
	if err != nil {
		t.Fatalf("Conn error = %v; want nil", err)
	}
	if conn == nil {
		t.Fatal("Conn returned no connection")
	}
	rt, err := NewRuntime(RuntimeOptions{Conn: conn, Generation: generation})
	if err != nil {
		t.Fatalf("NewRuntime error = %v; want nil", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("the runtime did not start: %v", err)
	}
	return rt, generation
}

// TestTheSupervisorHandsItsConnectionToTheRuntime asserts that the runtime
// uses the connection of the supervisor as it is: the worker receives exactly
// one hello and the runtime answers over the same connection.
func TestTheSupervisorHandsItsConnectionToTheRuntime(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	rt, generation := newBorrowedRuntime(t, s)

	if generation != s.Generation() {
		t.Errorf("the runtime uses the generation %d; want %d", generation, s.Generation())
	}

	child := spawner.last()
	if child == nil {
		t.Fatal("the supervisor did not start a worker")
	}
	// The count is the number of every hello, not the first one: a second
	// hello would hide behind the first one.
	if got := len(child.envelopesOfType(protocol.CmdHello)); got != 1 {
		t.Errorf("the worker received %d hello commands, want 1", got)
	}

	// The runtime talks to the worker over the connection of the supervisor.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	caps, err := rt.Capabilities(ctx)
	if err != nil {
		t.Fatalf("the capabilities failed: %v", err)
	}
	if caps.Mode != "worker" {
		t.Errorf("the runtime reports the mode %q; want %q", caps.Mode, "worker")
	}
	if got := len(child.envelopesOfType(protocol.CmdRuntimeCapabilities)); got != 1 {
		t.Errorf("the worker received %d capability commands, want 1", got)
	}
}

// TestTheSupervisorRefusesTheConnectionWithoutAWorker asserts that the
// supervisor answers with an error and with no connection when it has no
// worker.
func TestTheSupervisorRefusesTheConnectionWithoutAWorker(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)

	conn, generation, err := s.Conn()
	if err == nil {
		t.Fatal("Conn did not fail although no worker is running")
	}
	if conn != nil {
		t.Fatal("Conn returned a connection although no worker is running")
	}
	if generation != 0 {
		t.Errorf("Conn returned the generation %d; want 0", generation)
	}
	if got := speech.CodeOf(err); got != speech.CodeUnavailable {
		t.Errorf("Conn error code = %s; want %s", got, speech.CodeUnavailable)
	}

	// A supervisor that stopped has no connection either.
	startSupervisor(t, s)
	stopSupervisor(t, s)

	conn, generation, err = s.Conn()
	if err == nil {
		t.Fatal("Conn did not fail although the supervisor stopped")
	}
	if conn != nil {
		t.Fatal("Conn returned a connection although the supervisor stopped")
	}
	if generation != 0 {
		t.Errorf("Conn returned the generation %d; want 0", generation)
	}
	if got := speech.CodeOf(err); got != speech.CodeUnavailable {
		t.Errorf("Conn error code = %s; want %s", got, speech.CodeUnavailable)
	}
}

// TestTheRuntimeRefusesHalfOfTheConnection asserts that the runtime needs the
// connection and the generation of the worker together.
func TestTheRuntimeRefusesHalfOfTheConnection(t *testing.T) {
	clientSide, workerSide := net.Pipe()
	conn := ipc.NewConn(workerSide, 8)
	t.Cleanup(func() {
		_ = conn.Close()
		_ = clientSide.Close()
	})

	cases := []struct {
		name string
		opts RuntimeOptions
	}{
		{
			name: "the connection without the generation",
			opts: RuntimeOptions{Conn: conn},
		},
		{
			name: "the generation without the connection",
			opts: RuntimeOptions{Generation: 7},
		},
		{
			name: "the connection and a connector",
			opts: RuntimeOptions{
				Conn:       conn,
				Generation: 7,
				Connector: ConnectorFunc(func(ctx context.Context) (io.ReadWriter, error) {
					return clientSide, nil
				}),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, err := NewRuntime(tc.opts)
			if err == nil {
				_ = rt.Close()
				t.Fatal("NewRuntime did not fail")
			}
			if rt != nil {
				t.Fatal("NewRuntime returned a runtime although the options are invalid")
			}
			if got := speech.CodeOf(err); got != speech.CodeInvalidArgument {
				t.Errorf("NewRuntime error code = %s; want %s", got, speech.CodeInvalidArgument)
			}
		})
	}
}

// TestTheRuntimeReportsTheLostWorkerAfterTheRestart asserts that the runtime
// reports the loss of the worker when the supervisor starts it again: the
// connection of the older worker is gone and the runtime never writes to it.
func TestTheRuntimeReportsTheLostWorkerAfterTheRestart(t *testing.T) {
	spawner := &fakeSpawner{}
	s, clk := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	rt, _ := newBorrowedRuntime(t, s)
	child := spawner.last()

	// The runtime talks to the worker over the connection of the supervisor.
	if _, err := rt.Capabilities(context.Background()); err != nil {
		t.Fatalf("the capabilities failed: %v", err)
	}
	if got := len(child.envelopesOfType(protocol.CmdRuntimeCapabilities)); got != 1 {
		t.Fatalf("the worker received %d capability commands; want 1", got)
	}

	// The worker dies.
	child.exit(errors.New("the worker crashed"))

	// The runtime reports the loss of the worker and never writes to the
	// connection of the older worker again.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := rt.Capabilities(ctx)
	if err == nil {
		t.Fatal("the capabilities were answered although the worker was lost")
	}
	if got := speech.CodeOf(err); got != speech.CodeWorkerLost {
		t.Errorf("the capabilities failed with %q; want %q", got, speech.CodeWorkerLost)
	}
	if got := len(child.envelopesOfType(protocol.CmdRuntimeCapabilities)); got != 1 {
		t.Errorf("the worker received %d capability commands; want 1", got)
	}

	// The supervisor starts the worker again with a new generation.
	waitFor(t, "the backoff", func() bool { return s.State() == StateBackoff })
	clk.Advance(time.Second)
	waitFor(t, "the new worker", func() bool { return s.State() == StateReady })
	if got := s.Generation(); got != 2 {
		t.Errorf("Generation() = %d; want 2", got)
	}
}

// TestTheRuntimeDoesNotCloseTheConnectionOfTheSupervisor asserts that the
// runtime leaves the connection of the supervisor alone: the owner of the
// connection closes it.
func TestTheRuntimeDoesNotCloseTheConnectionOfTheSupervisor(t *testing.T) {
	spawner := &fakeSpawner{}
	s, _ := newTestSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	conn, generation, err := s.Conn()
	if err != nil {
		t.Fatalf("Conn error = %v; want nil", err)
	}
	rt, err := NewRuntime(RuntimeOptions{Conn: conn, Generation: generation})
	if err != nil {
		t.Fatalf("NewRuntime error = %v; want nil", err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("the runtime did not start: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("the close of the runtime failed: %v", err)
	}

	// The connection of the supervisor is still alive.
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatalf("cannot build the command: %v", err)
	}
	env.RequestID = "after-the-close"
	if err := conn.SendJSON(env); err != nil {
		t.Fatalf("the connection of the supervisor was closed by the runtime: %v", err)
	}
	waitFor(t, "the command of the supervisor", func() bool {
		return len(spawner.last().envelopesOfType(protocol.CmdRuntimeCapabilities)) == 1
	})
}
