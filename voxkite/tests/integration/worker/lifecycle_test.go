package worker

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	wk "github.com/ipadroid/voxkite/runtime/worker"
)

// TestTheSupervisorRestartsTheWorkerAfterItDies checks the life cycle of a
// real worker process.
//
// The worker is killed from the outside, the supervisor notices the death of
// the process and starts a new one. The test asserts that the dead worker was
// reaped, so it does not stay a zombie, and that the new worker answers with
// a new generation.
func TestTheSupervisorRestartsTheWorkerAfterItDies(t *testing.T) {
	skipWithoutWorker(t)

	spawner := &workerSpawner{}
	s, _ := newSupervisor(t, spawner, nil)
	startSupervisor(t, s)

	first := spawner.last()
	if first == nil {
		t.Fatal("the supervisor did not start a worker")
	}
	firstPID := first.PID()
	if firstPID <= 0 {
		t.Fatalf("the worker has the process id %d; want the process id of a real process", firstPID)
	}
	t.Logf("the worker runs as the process %d", firstPID)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := s.Call(ctx, capabilitiesCommand(t, s)); err != nil {
		t.Fatalf("the worker did not answer the command: %v", err)
	}

	// The worker dies.
	if err := killProcess(firstPID); err != nil {
		t.Fatalf("the worker was not killed: %v", err)
	}

	// The supervisor starts the worker again.
	waitFor(t, "the new worker", func() bool { return spawner.count() == 2 })
	waitFor(t, "the ready supervisor", func() bool {
		return s.State() == wk.StateReady && s.Generation() == 2
	})

	second := spawner.last()
	if second == nil {
		t.Fatal("the supervisor did not start a second worker")
	}
	if second.PID() == firstPID {
		t.Errorf("the new worker has the process id %d; want another process than %d", second.PID(), firstPID)
	}
	t.Logf("the new worker runs as the process %d", second.PID())

	// The dead worker was reaped: it is no child of the test any more.
	waitFor(t, "the reaping of the dead worker", func() bool {
		children, err := listChildren(os.Getpid())
		if err != nil {
			return false
		}
		for _, child := range children {
			if child.pid == firstPID {
				return false
			}
		}
		return true
	})

	// No child of the test waits for its reaping.
	children, err := listChildren(os.Getpid())
	if err != nil {
		t.Fatalf("the process table cannot be read: %v", err)
	}
	for _, child := range children {
		if child.zombie() {
			t.Errorf("the process %d (%s) is a zombie: the worker was not reaped", child.pid, child.comm)
		}
	}

	// The new worker answers the commands of the supervisor.
	if _, err := s.Call(ctx, capabilitiesCommand(t, s)); err != nil {
		t.Fatalf("the new worker did not answer the command: %v", err)
	}
}

// TestTheSupervisorDropsTheEventsOfAnOlderGeneration checks that the frames
// of an older worker never mix into the connection of the running worker.
//
// The frame of the older generation is injected into the stream of the new
// worker, so the supervisor reads it from its own pipe. The event of the
// running generation must reach the caller, the event of the older generation
// must be dropped.
func TestTheSupervisorDropsTheEventsOfAnOlderGeneration(t *testing.T) {
	skipWithoutWorker(t)

	spawner := &workerSpawner{}
	var mu sync.Mutex
	var forwarded []protocol.Envelope
	s, _ := newSupervisor(t, spawner, func(opts *wk.Options) {
		opts.OnEvent = func(env protocol.Envelope) {
			mu.Lock()
			defer mu.Unlock()
			forwarded = append(forwarded, env)
		}
	})
	startSupervisor(t, s)

	first := spawner.last()
	if first == nil {
		t.Fatal("the supervisor did not start a worker")
	}

	// The worker dies and the supervisor starts a new one.
	if err := killProcess(first.PID()); err != nil {
		t.Fatalf("the worker was not killed: %v", err)
	}
	waitFor(t, "the new worker", func() bool {
		return spawner.count() == 2 && s.State() == wk.StateReady && s.Generation() == 2
	})
	second := spawner.last()
	if second == nil {
		t.Fatal("the supervisor did not start a second worker")
	}

	// A frame of the older generation reaches the pipe of the supervisor.
	second.inject(t, eventEnvelope(t, 1))
	// A frame of the running generation reaches the same pipe.
	second.inject(t, eventEnvelope(t, 2))

	waitFor(t, "the event of the running generation", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(forwarded) > 0
	})
	// Give the supervisor the time to forward a frame it must not forward.
	time.Sleep(200 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if len(forwarded) != 1 {
		t.Fatalf("the supervisor forwarded %d events; want 1: the event of the older generation was not dropped", len(forwarded))
	}
	if forwarded[0].Generation != 2 {
		t.Errorf("the forwarded event carries the generation %d; want 2", forwarded[0].Generation)
	}
}

// TestTheRealWorkerAnswersTheHeartbeat checks that the real worker answers
// the heartbeat of the supervisor.
//
// The heartbeat is the proof that the worker is alive: the supervisor counts
// the answers of the worker and kills it when it misses three of them.
func TestTheRealWorkerAnswersTheHeartbeat(t *testing.T) {
	skipWithoutWorker(t)

	s, _ := newSupervisor(t, nil, func(opts *wk.Options) {
		opts.HeartbeatInterval = 100 * time.Millisecond
		opts.HeartbeatTimeout = 2 * time.Second
	})
	startSupervisor(t, s)

	waitFor(t, "the heartbeat of the worker", func() bool {
		return s.HeartbeatsAnswered() >= 3
	})
	if got := s.State(); got != wk.StateReady {
		t.Errorf("State() = %v; want %v", got, wk.StateReady)
	}
}

// capabilitiesCommand returns the command that asks the worker for its
// capabilities.
func capabilitiesCommand(t *testing.T, s *wk.Supervisor) protocol.Envelope {
	t.Helper()
	env, err := protocol.NewEnvelope(protocol.CmdRuntimeCapabilities, nil)
	if err != nil {
		t.Fatalf("the capability command cannot be built: %v", err)
	}
	env.RequestID = s.NewRequestID()
	return env
}

// eventEnvelope returns an event of the given generation.
//
// The event is a valid event of the wire contract, so the reader of the
// supervisor accepts it and only the generation decides whether it is
// forwarded.
func eventEnvelope(t *testing.T, generation uint64) protocol.Envelope {
	t.Helper()
	env, err := protocol.NewEnvelope("audio.accepted", map[string]int64{"accepted_samples": 1})
	if err != nil {
		t.Fatalf("the event cannot be built: %v", err)
	}
	env.SessionID = "11111111-2222-3333-4444-555555555555"
	env.Seq = 1
	env.Generation = generation
	return env
}
