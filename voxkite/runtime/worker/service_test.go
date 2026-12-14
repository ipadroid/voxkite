package worker

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestServiceConcurrentHandover(t *testing.T) {
	sp := &fakeSpawner{}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if s.Ready() {
		t.Fatal("ready before start")
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			caps, err := s.Capabilities(ctx)
			if err != nil || caps.Mode != "worker" {
				t.Errorf("capabilities: %v, %v", caps, err)
			}
		}()
	}
	wg.Wait()
	c := sp.last()
	if n := len(c.envelopesOfType(protocol.CmdHello)); n != 1 {
		t.Errorf("hello count %d", n)
	}
	if n := len(c.envelopesOfType(protocol.CmdPing)); n != 1 {
		t.Errorf("handover count %d", n)
	}
	if n := len(c.envelopesOfType(protocol.CmdRuntimeCapabilities)); n != 12 {
		t.Errorf("capability count %d", n)
	}
}

func TestServiceClosedAndInvalidOptions(t *testing.T) {
	if _, err := NewServiceRuntime(Options{}, RuntimeOptions{Generation: 1}); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("invalid options: %v", err)
	}
	sp := &fakeSpawner{}
	s, err := NewServiceRuntime(Options{Spawner: sp}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("start closed: %v", err)
	}
	if sp.count() != 0 {
		t.Fatal("spawned after close")
	}
}

func TestServiceRestartDoesNotReplay(t *testing.T) {
	sp := &fakeSpawner{}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour, BackoffBase: 10 * time.Millisecond, BackoffMax: 10 * time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err = s.Capabilities(ctx); err != nil {
		t.Fatal(err)
	}
	old := sp.last()
	old.exit(errors.New("crash"))
	waitFor(t, "replacement", func() bool { return s.supervisor.State() == StateReady && s.supervisor.Generation() == 2 })
	if _, err = s.Capabilities(ctx); err != nil {
		t.Fatal(err)
	}
	if len(old.envelopesOfType(protocol.CmdRuntimeCapabilities)) != 1 {
		t.Fatal("old request was replayed")
	}
	next := sp.last()
	if len(next.envelopesOfType(protocol.CmdRuntimeCapabilities)) != 1 || len(next.envelopesOfType(protocol.CmdHello)) != 1 || len(next.envelopesOfType(protocol.CmdPing)) != 1 {
		t.Fatal("replacement did not receive exactly one handshake, handover and request")
	}
}

func TestServiceCanceledStartReapsChild(t *testing.T) {
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {}}
	s, err := NewServiceRuntime(Options{Spawner: sp, ShutdownTimeout: 20 * time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { result <- s.Start(ctx) }()
	waitFor(t, "spawn", func() bool { return sp.last() != nil })
	cancel()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("canceled start succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("start did not stop")
	}
	select {
	case <-sp.last().exited:
	case <-time.After(time.Second):
		t.Fatal("child not reaped")
	}
	if err := s.Start(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("restart after failure: %v", err)
	}
}

func TestServiceConcurrentCloseWaitsForReap(t *testing.T) {
	sp := &fakeSpawner{ignoreShutdown: true}
	s, err := NewServiceRuntime(Options{Spawner: sp, ShutdownTimeout: 100 * time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() { first <- s.Close() }()
	waitFor(t, "shutdown command", func() bool { return len(sp.last().envelopesOfType(protocol.CmdShutdown)) > 0 })
	second := make(chan error, 1)
	go func() { second <- s.Close() }()
	select {
	case err := <-second:
		t.Fatalf("second close returned before reap: %v", err)
	default:
	}
	for _, ch := range []chan error{first, second} {
		select {
		case err := <-ch:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("close blocked")
		}
	}
	if !sp.last().killed.Load() {
		t.Fatal("child not killed")
	}
	select {
	case <-sp.last().exited:
	default:
		t.Fatal("child not reaped")
	}
}

func TestServiceRetirementPreservesLostSession(t *testing.T) {
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdSessionCreate:
			reply, _ := protocol.NewEnvelope(string(speech.EventSessionCreated), speech.SessionCreatedPayload{Streaming: speech.StreamingTrue})
			reply.RequestID, reply.Generation, reply.SessionID, reply.Seq = env.RequestID, env.Generation, "12345678-1234-1234-1234-123456789abc", 1
			c.send(reply)
		case protocol.CmdSessionFinish:
		default:
			defaultFakeScript(c, env)
		}
	}}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour, BackoffBase: time.Millisecond, BackoffMax: time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := s.NewSession(ctx, speech.SessionConfig{Model: "test", Format: speech.FormatPCM16Mono16k})
	if err != nil {
		t.Fatal(err)
	}
	old := sp.last()
	finish := make(chan error, 1)
	go func() { _, err := sess.Finish(ctx); finish <- err }()
	waitFor(t, "finish request", func() bool { return len(old.envelopesOfType(protocol.CmdSessionFinish)) == 1 })
	old.exit(errors.New("crash"))
	waitFor(t, "replacement", func() bool { return s.supervisor.State() == StateReady && s.supervisor.Generation() == 2 })
	if _, err := s.NewSession(ctx, speech.SessionConfig{Model: "test", Format: speech.FormatPCM16Mono16k}); err != nil {
		t.Fatal(err)
	}
	if err := <-finish; speech.CodeOf(err) != speech.CodeWorkerLost {
		t.Fatalf("pending finish: %v", err)
	}
	for i := 0; i < 2; i++ {
		if _, err := sess.Finish(ctx); speech.CodeOf(err) != speech.CodeWorkerLost {
			t.Fatalf("finish: %v (%s)", err, speech.CodeOf(err))
		}
	}
}

func TestServiceCanceledHandoverCanBeReused(t *testing.T) {
	ping := make(chan struct{})
	release := make(chan struct{})
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdPing {
			close(ping)
			<-release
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
	defer s.Close()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := s.Capabilities(ctx); result <- err }()
	<-ping
	cancel()
	if err := <-result; speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("cancel: %v", err)
	}
	close(release)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	if _, err := s.Capabilities(ctx2); err != nil {
		t.Fatal(err)
	}
	if got := len(sp.last().envelopesOfType(protocol.CmdPing)); got != 1 {
		t.Fatalf("handover count %d", got)
	}
}

func TestServiceCloseCancelsStart(t *testing.T) {
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {}}
	s, err := NewServiceRuntime(Options{Spawner: sp, ShutdownTimeout: 20 * time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan error, 1)
	go func() { started <- s.Start(context.Background()) }()
	waitFor(t, "spawn", func() bool { return sp.last() != nil })
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case err := <-started:
		if err == nil {
			t.Fatal("start succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("start blocked")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("close blocked")
	}
	if err := s.Start(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("restart: %v", err)
	}
}

func TestServiceRetirementKeepsReceivedSuccess(t *testing.T) {
	finishSeen := make(chan struct{})
	release := make(chan struct{})
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		switch env.Type {
		case protocol.CmdSessionCreate:
			reply, _ := protocol.NewEnvelope(string(speech.EventSessionCreated), speech.SessionCreatedPayload{Streaming: speech.StreamingSimulated, Segmentation: speech.SegmentationCustom, SampleRate: 16000})
			reply.RequestID, reply.Generation, reply.SessionID, reply.Seq = env.RequestID, env.Generation, "12345678-1234-1234-1234-123456789abc", 1
			c.send(reply)
		case protocol.CmdSessionFinish:
			close(finishSeen)
			<-release
			reply, _ := protocol.NewEnvelope(string(speech.EventSessionCompleted), speech.Transcript{RawText: "success", SelectedText: "success", Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral, Warnings: []string{}})
			reply.RequestID, reply.Generation, reply.SessionID, reply.Seq = env.RequestID, env.Generation, env.SessionID, 2
			c.send(reply)
		default:
			defaultFakeScript(c, env)
		}
	}}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: time.Hour, BackoffBase: time.Millisecond, BackoffMax: time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	session, err := s.NewSession(ctx, speech.SessionConfig{Model: "test", Format: speech.FormatPCM16Mono16k})
	if err != nil {
		t.Fatal(err)
	}
	ws := session.(*workerSession)
	result := make(chan error, 1)
	go func() { _, err := session.Finish(ctx); result <- err }()
	<-finishSeen
	ws.mu.Lock()
	close(release)
	waitFor(t, "response read", func() bool { ws.client.mu.Lock(); defer ws.client.mu.Unlock(); return len(ws.client.pending) == 0 })
	sp.last().exit(errors.New("crash"))
	waitFor(t, "replacement", func() bool { return s.supervisor.State() == StateReady && s.supervisor.Generation() == 2 })
	if _, err := s.Capabilities(ctx); err != nil {
		ws.mu.Unlock()
		t.Fatal(err)
	}
	ws.mu.Unlock()
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	transcript, err := session.Finish(ctx)
	if err != nil || transcript.RawText != "success" {
		t.Fatalf("result: %+v, %v", transcript, err)
	}
}

func TestServiceHeartbeatAfterHandover(t *testing.T) {
	sp := &fakeSpawner{}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: 20 * time.Millisecond, HeartbeatTimeout: 20 * time.Millisecond, HeartbeatMissLimit: 2, BackoffBase: time.Millisecond, BackoffMax: time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := s.get(context.Background()); err != nil {
		t.Fatal(err)
	}
	child := sp.last()
	deadline := time.After(time.Second)
	for len(child.envelopesOfType(protocol.CmdPing)) < 3 {
		select {
		case <-deadline:
			t.Fatal("no sustained heartbeat after handover")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if child.killed.Load() {
		t.Fatal("healthy child killed")
	}
}

func TestServiceHeartbeatRejectsWrongGenerationAndRestarts(t *testing.T) {
	var breakPong atomic.Bool
	var rejected atomic.Int64
	sp := &fakeSpawner{script: func(c *fakeChild, env protocol.Envelope) {
		if env.Type == protocol.CmdPing && breakPong.Load() {
			if rejected.Add(1) > 1 {
				return
			}
			pong, err := protocol.NewEnvelope(protocol.CmdPong, nil)
			if err != nil {
				t.Error(err)
				return
			}
			pong.RequestID, pong.Generation = env.RequestID, env.Generation+1
			c.send(pong)
			return
		}
		defaultFakeScript(c, env)
	}}
	s, err := NewServiceRuntime(Options{Spawner: sp, HeartbeatInterval: 40 * time.Millisecond, HeartbeatTimeout: 40 * time.Millisecond, HeartbeatMissLimit: 2, BackoffBase: time.Millisecond, BackoffMax: time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	if _, err := s.get(context.Background()); err != nil {
		t.Fatal(err)
	}
	old := sp.last()
	breakPong.Store(true)
	waitFor(t, "watchdog restart", func() bool { return s.supervisor.Generation() >= 2 && s.supervisor.State() == StateReady })
	if !old.killed.Load() {
		t.Fatal("unresponsive child was not killed")
	}
	if rejected.Load() < 2 {
		t.Fatal("did not exercise a missing pong")
	}
	breakPong.Store(false)
	if _, err := s.get(context.Background()); err != nil {
		t.Fatal(err)
	}
	next := sp.last()
	waitFor(t, "replacement heartbeat", func() bool { return len(next.envelopesOfType(protocol.CmdPing)) >= 2 })
	if next.killed.Load() {
		t.Fatal("healthy replacement killed")
	}
}
