package worker

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// answerRuntimeMetrics answers the runtime metrics command of the client with
// the state of the adaptive slicing state machine of the worker.
func answerRuntimeMetrics(w *fakeWorker, env protocol.Envelope, state int) {
	value := state
	raw, err := json.Marshal(protocol.RuntimeMetricsPayload{AdaptiveState: &value})
	if err != nil {
		return
	}
	reply, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: raw})
	if err != nil {
		return
	}
	reply.RequestID = env.RequestID
	reply.Generation = env.Generation
	w.send(reply)
}

// TestThePullOfTheRuntimeMetricsReturnsTheState checks that the pull of the
// process level metrics asks the worker and returns the state of its adaptive
// slicing state machine.
func TestThePullOfTheRuntimeMetricsReturnsTheState(t *testing.T) {
	rt, w := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			answerRuntimeMetrics(w, env, 1)
			return
		}
		fakeHandler(w, env)
	})

	payload, err := rt.PullRuntimeMetrics(context.Background())
	if err != nil {
		t.Fatalf("the pull of the runtime metrics failed: %v", err)
	}
	if payload.AdaptiveState == nil {
		t.Fatal("the pull of the runtime metrics carries no state")
	}
	if *payload.AdaptiveState != 1 {
		t.Fatalf("the pull of the runtime metrics carries the state %d, want 1", *payload.AdaptiveState)
	}
	commands := w.envelopesOfType(protocol.CmdRuntimeMetrics)
	if len(commands) != 1 {
		t.Fatalf("the worker received %d runtime metrics commands, want 1", len(commands))
	}
	if len(commands[0].Payload) != 0 {
		t.Fatalf("the runtime metrics command carries the payload %s, want no payload", commands[0].Payload)
	}
	if commands[0].Generation != rt.currentGeneration() {
		t.Fatalf("the runtime metrics command carries the generation %d, want %d",
			commands[0].Generation, rt.currentGeneration())
	}
}

// TestThePullDropsTheAnswerOfAnotherGeneration checks that the answer of a
// worker of another generation is dropped: it belongs to a worker that the
// parent process lost.
func TestThePullDropsTheAnswerOfAnotherGeneration(t *testing.T) {
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			// The answer of an older worker carries another
			// generation.
			state := 1
			raw, err := json.Marshal(protocol.RuntimeMetricsPayload{AdaptiveState: &state})
			if err != nil {
				return
			}
			reply, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: raw})
			if err != nil {
				return
			}
			reply.RequestID = env.RequestID
			reply.Generation = env.Generation + 1
			w.send(reply)
			return
		}
		fakeHandler(w, env)
	})

	payload, err := rt.PullRuntimeMetrics(context.Background())
	if err == nil {
		t.Fatalf("the pull of the runtime metrics of another generation succeeded: %+v", payload)
	}
	if payload.AdaptiveState != nil {
		t.Fatalf("the failed pull carries the state %d, want no state", *payload.AdaptiveState)
	}
}

// TestThePullFailsWhenTheWorkerRefusesTheCommand checks that the error of the
// worker ends the pull of the process level metrics.
func TestThePullFailsWhenTheWorkerRefusesTheCommand(t *testing.T) {
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			w.answerError(env, speech.CodeUnsupported,
				"workerhost: the runtime does not report its metrics")
			return
		}
		fakeHandler(w, env)
	})

	if _, err := rt.PullRuntimeMetrics(context.Background()); err == nil {
		t.Fatal("the pull of the runtime metrics succeeded although the worker refused it")
	}
}

// TestThePullFailsWhenTheResultIsMalformed checks that a result that cannot
// be decoded ends the pull of the process level metrics.
func TestThePullFailsWhenTheResultIsMalformed(t *testing.T) {
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			reply, err := protocol.NewEnvelope(protocol.TypeResponse,
				protocol.ResponsePayload{Result: json.RawMessage(`"state"`)})
			if err != nil {
				return
			}
			reply.RequestID = env.RequestID
			reply.Generation = env.Generation
			w.send(reply)
			return
		}
		fakeHandler(w, env)
	})

	if _, err := rt.PullRuntimeMetrics(context.Background()); err == nil {
		t.Fatal("the pull of the runtime metrics succeeded although the result is malformed")
	}
}

// TestThePullOfTheRuntimeMetricsIsBounded checks that the pull of the process
// level metrics ends when the worker does not answer: the metrics endpoint of
// the parent process must never wait for a worker that is silent.
func TestThePullOfTheRuntimeMetricsIsBounded(t *testing.T) {
	rt, _ := startTestRuntime(t, func(w *fakeWorker, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			// The worker keeps the request in flight.
			return
		}
		fakeHandler(w, env)
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	start := time.Now()
	_, err := rt.PullRuntimeMetrics(ctx)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("the pull of the runtime metrics succeeded although the worker did not answer")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("the pull of the runtime metrics took %v, want less than 3s", elapsed)
	}
}

// TestTheMirrorOfTheStateHoldsOnlyTheGauge checks that the mirror of the
// state of the worker holds the gauge of the state machine and no other
// series: the parent process must not write the series of the worker into its
// own registry.
func TestTheMirrorOfTheStateHoldsOnlyTheGauge(t *testing.T) {
	registry := AdaptiveStateRegistry(2)
	samples := registry.Snapshot()
	if len(samples) != 1 {
		t.Fatalf("the mirror holds %d series, want 1", len(samples))
	}
	if samples[0].Name != AdaptiveStateMetric {
		t.Fatalf("the mirror holds the series %q, want %q", samples[0].Name, AdaptiveStateMetric)
	}
	if samples[0].Type != "gauge" {
		t.Fatalf("the mirror holds a series of the type %q, want a gauge", samples[0].Type)
	}
	if len(samples[0].Labels) != 0 {
		t.Fatalf("the mirror holds the labels %v, want no label", samples[0].Labels)
	}
	if samples[0].Value != 2 {
		t.Fatalf("the mirror holds the value %v, want 2", samples[0].Value)
	}
}

// TestTheServicePullsTheStateOfTheWorker checks that the service of the
// worker pulls the state of the adaptive slicing state machine of the worker
// of the current generation.
func TestTheServicePullsTheStateOfTheWorker(t *testing.T) {
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			state := 1
			raw, err := json.Marshal(protocol.RuntimeMetricsPayload{AdaptiveState: &state})
			if err != nil {
				return
			}
			reply, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: raw})
			if err != nil {
				return
			}
			reply.RequestID = env.RequestID
			reply.Generation = env.Generation
			c.send(reply)
			return
		}
		defaultFakeScript(c, env)
	}}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour}, RuntimeOptions{})
	if err != nil {
		t.Fatalf("the service cannot be created: %v", err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatalf("the service did not start: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Errorf("the service did not close: %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	payload, err := s.PullRuntimeMetrics(ctx)
	if err != nil {
		t.Fatalf("the pull of the runtime metrics failed: %v", err)
	}
	if payload.AdaptiveState == nil {
		t.Fatal("the pull of the runtime metrics carries no state")
	}
	if *payload.AdaptiveState != 1 {
		t.Fatalf("the pull of the runtime metrics carries the state %d, want 1", *payload.AdaptiveState)
	}
	*payload.AdaptiveState = 9
	again, err := s.PullRuntimeMetrics(ctx)
	if err != nil || again.AdaptiveState == nil || *again.AdaptiveState != 1 {
		t.Fatalf("cached state = %+v, error = %v", again, err)
	}
	if got := len(sp.last().envelopesOfType(protocol.CmdRuntimeMetrics)); got != 1 {
		t.Fatalf("metrics pulls = %d, want 1", got)
	}
}

// TestTheServiceRefusesThePullWithoutAWorker checks that the pull of the
// process level metrics fails when no worker is connected.
func TestTheServiceRefusesThePullWithoutAWorker(t *testing.T) {
	s, err := NewServiceRuntime(Options{Spawner: &fakeSpawner{}}, RuntimeOptions{})
	if err != nil {
		t.Fatalf("the service cannot be created: %v", err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Errorf("the service did not close: %v", err)
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.PullRuntimeMetrics(ctx); err == nil {
		t.Fatal("the pull of the runtime metrics succeeded although no worker is connected")
	}
}

func TestServiceMetricsSnapshotLifecycle(t *testing.T) {
	requests := make(chan protocol.Envelope, 10)
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			requests <- env
			return
		}
		defaultFakeScript(c, env)
	}}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	child := sp.last()
	reply := func(env protocol.Envelope, state int) {
		raw, err := json.Marshal(protocol.RuntimeMetricsPayload{AdaptiveState: &state})
		if err != nil {
			t.Fatal(err)
		}
		e, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: raw})
		if err != nil {
			t.Fatal(err)
		}
		e.RequestID, e.Generation = env.RequestID, env.Generation
		child.send(e)
	}
	type result struct {
		payload protocol.RuntimeMetricsPayload
		err     error
	}
	pull := func(ctx context.Context) <-chan result {
		ch := make(chan result, 1)
		go func() { p, e := s.PullRuntimeMetrics(ctx); ch <- result{p, e} }()
		return ch
	}
	first := pull(context.Background())
	env := <-requests
	if _, err := s.PullRuntimeMetrics(context.Background()); err == nil {
		t.Fatal("concurrent pull succeeded")
	}
	reply(env, 3)
	if got := <-first; got.err != nil || got.payload.AdaptiveState == nil || *got.payload.AdaptiveState != 3 {
		t.Fatalf("first: %+v", got)
	}
	s.mu.Lock()
	s.metricsExpires = time.Now().Add(-time.Second)
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	timed := pull(ctx)
	<-requests
	if got := <-timed; got.err == nil || got.payload.AdaptiveState != nil {
		t.Fatalf("expired snapshot returned after timeout: %+v", got)
	}
	old := pull(context.Background())
	env = <-requests
	s.supervisor.mu.Lock()
	s.supervisor.generation++
	s.supervisor.mu.Unlock()
	reply(env, 4)
	if got := <-old; got.err == nil || got.payload.AdaptiveState != nil {
		t.Fatalf("old generation published: %+v", got)
	}
	s.supervisor.mu.Lock()
	s.supervisor.generation--
	s.supervisor.mu.Unlock()
	fresh := pull(context.Background())
	env = <-requests
	reply(env, 5)
	if got := <-fresh; got.err != nil || got.payload.AdaptiveState == nil || *got.payload.AdaptiveState != 5 {
		t.Fatalf("fresh: %+v", got)
	}
	child.kill()
	select {
	case <-s.current.currentClient().Done():
	case <-time.After(time.Second):
		t.Fatal("client did not disconnect")
	}
	if got, err := s.PullRuntimeMetrics(context.Background()); err == nil {
		t.Fatalf("disconnected cache returned: %+v", got)
	}
}

func TestServiceMetricsAfterWorkerRestart(t *testing.T) {
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			state := int(env.Generation)
			raw, err := json.Marshal(protocol.RuntimeMetricsPayload{AdaptiveState: &state})
			if err != nil {
				t.Error(err)
				return
			}
			response, err := protocol.NewEnvelope(protocol.TypeResponse, protocol.ResponsePayload{Result: raw})
			if err != nil {
				t.Error(err)
				return
			}
			response.RequestID, response.Generation = env.RequestID, env.Generation
			c.send(response)
			return
		}
		defaultFakeScript(c, env)
	}}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour, BackoffBase: time.Millisecond, BackoffMax: time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	first, err := s.PullRuntimeMetrics(context.Background())
	if err != nil || first.AdaptiveState == nil {
		t.Fatalf("first = %+v, %v", first, err)
	}
	old := sp.last()
	old.kill()
	waitFor(t, "new generation", func() bool {
		return sp.last() != old && s.supervisor.Generation() >= 2 && s.supervisor.State() == StateReady
	})
	next, err := s.PullRuntimeMetrics(context.Background())
	if err != nil || next.AdaptiveState == nil || *next.AdaptiveState == *first.AdaptiveState {
		t.Fatalf("replacement = %+v, %v; first = %+v", next, err, first)
	}
	if got := len(sp.last().envelopesOfType(protocol.CmdRuntimeMetrics)); got != 1 {
		t.Fatalf("replacement pulls = %d", got)
	}
}

func TestServiceCachesEmptyMetrics(t *testing.T) {
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdRuntimeMetrics {
			c.sendResponse(env)
			return
		}
		defaultFakeScript(c, env)
	}}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	for i := 0; i < 2; i++ {
		payload, err := s.PullRuntimeMetrics(context.Background())
		if err != nil || payload.AdaptiveState != nil {
			t.Fatalf("empty result: %+v, %v", payload, err)
		}
	}
	if got := len(sp.last().envelopesOfType(protocol.CmdRuntimeMetrics)); got != 1 {
		t.Fatalf("pulls = %d", got)
	}
}

func TestCloneMetricsDoesNotShareAudioBudget(t *testing.T) {
	initial := protocol.RuntimeMetricsPayload{AudioBudget: &protocol.AudioBudgetPayload{
		TotalBytes: 64, ByCategory: map[string]int64{"ring": 16},
	}}
	cloned := cloneMetrics(initial)
	cloned.AudioBudget.TotalBytes = 0
	cloned.AudioBudget.ByCategory["ring"] = 0
	if initial.AudioBudget.TotalBytes != 64 || initial.AudioBudget.ByCategory["ring"] != 16 {
		t.Fatalf("caller mutated the cached budget: %+v", initial.AudioBudget)
	}
}
