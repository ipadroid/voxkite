package worker

import (
	"bytes"
	"context"
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type serviceProcessSpawner struct {
	mu        sync.Mutex
	processes []*execProcess
	kills     chan error
	waits     chan error
}

func (s *serviceProcessSpawner) Spawn(ctx context.Context, spec Spec) (Process, error) {
	p, err := (execSpawner{}).Spawn(ctx, spec)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.processes = append(s.processes, p.(*execProcess))
	s.mu.Unlock()
	return &observedServiceProcess{Process: p, kills: s.kills, waits: s.waits}, nil
}

type observedServiceProcess struct {
	Process
	kills, waits chan error
}

func (p *observedServiceProcess) Kill() error { err := p.Process.Kill(); p.kills <- err; return err }
func (p *observedServiceProcess) Wait() error { err := p.Process.Wait(); p.waits <- err; return err }

func (s *serviceProcessSpawner) process(i int) *execProcess {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.processes) <= i {
		return nil
	}
	return s.processes[i]
}

func TestServiceWorkerHelper(t *testing.T) {
	if os.Getenv("VOXKITE_SERVICE_HELPER") != "1" {
		return
	}
	if err := serviceWorkerHelper(); err != nil {
		os.Exit(2)
	}
	os.Exit(0)
}
func serviceWorkerHelper() error {
	var pcm []byte
	for {
		f, err := ipc.ReadFrame(os.Stdin)
		if err != nil {
			return err
		}
		if f.Kind == ipc.KindAudio {
			pcm = append(pcm, f.Audio.PCM...)
			continue
		}
		env, err := ipc.DecodeJSON(f)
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
		case protocol.CmdSessionCreate:
			typ = string(speech.EventSessionCreated)
			payload = speech.SessionCreatedPayload{Streaming: speech.StreamingSimulated, Segmentation: speech.SegmentationCustom, SampleRate: 16000}
		case protocol.CmdSessionFinish:
			if env.Generation == 1 && os.Getenv("VOXKITE_HOLD_FINISH") == "1" {
				marker := os.Getenv("VOXKITE_MARKER")
				if err := os.WriteFile(marker+".tmp", pcm, 0600); err != nil {
					return err
				}
				if err := os.Rename(marker+".tmp", marker); err != nil {
					return err
				}
				continue
			}
			typ = string(speech.EventSessionCompleted)
			payload = speech.Transcript{RawText: hex.EncodeToString(pcm), SelectedText: hex.EncodeToString(pcm), Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral, Warnings: []string{}}
		case protocol.CmdShutdown:
			if err := os.WriteFile(os.Getenv("VOXKITE_MARKER")+".shutdown", []byte("received"), 0600); err != nil {
				return err
			}
			for {
				time.Sleep(time.Hour)
			}
		default:
			typ = protocol.TypeResponse
			payload = protocol.ResponsePayload{}
		}
		reply, err := protocol.NewEnvelope(typ, payload)
		if err != nil {
			return err
		}
		reply.RequestID, reply.Generation = env.RequestID, env.Generation
		if env.Type == protocol.CmdSessionCreate {
			reply.SessionID, reply.Seq = "12345678-1234-1234-1234-123456789abc", 1
		}
		if env.Type == protocol.CmdSessionFinish {
			reply.SessionID, reply.Seq = env.SessionID, 2
		}
		if err := ipc.WriteJSONFrame(os.Stdout, reply); err != nil {
			return err
		}
	}
}
func newProcessService(t *testing.T, hold bool) (*ServiceRuntime, *serviceProcessSpawner, string) {
	t.Helper()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(t.TempDir(), "finish")
	env := append(os.Environ(), "VOXKITE_SERVICE_HELPER=1", "VOXKITE_MARKER="+marker)
	if hold {
		env = append(env, "VOXKITE_HOLD_FINISH=1")
	}
	sp := &serviceProcessSpawner{kills: make(chan error, 4), waits: make(chan error, 4)}
	s, err := NewServiceRuntime(Options{Spec: Spec{Binary: binary, Args: []string{"-test.run=^TestServiceWorkerHelper$"}, Env: env}, Spawner: sp, HeartbeatInterval: time.Hour, ShutdownTimeout: 100 * time.Millisecond, BackoffBase: time.Millisecond, BackoffMax: time.Millisecond}, RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s, sp, marker
}
func TestServiceCrossGenerationPCMAndTerminalEvent(t *testing.T) {
	s, sp, marker := newProcessService(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := speech.SessionConfig{Model: "test", Format: speech.FormatPCM16Mono16k}
	old, err := s.NewSession(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	a := []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab}
	b := []byte{0xfe, 0xdc, 0xba, 0x98}
	if err := old.Feed(ctx, speech.AudioFrame{Format: cfg.Format, Data: a}); err != nil {
		t.Fatal(err)
	}
	finish := make(chan error, 1)
	go func() { _, err := old.Finish(ctx); finish <- err }()
	waitFor(t, "first generation finish and PCM", func() bool { _, err := os.Stat(marker); return err == nil })
	received, err := os.ReadFile(marker)
	if err != nil || !bytes.Equal(received, a) {
		t.Fatalf("generation 1 PCM: %x, err %v; want %x", received, err, a)
	}
	if err := sp.process(0).Kill(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "second generation", func() bool { return s.supervisor.State() == StateReady && s.supervisor.Generation() == 2 })
	next, err := s.NewSession(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Feed(ctx, speech.AudioFrame{Format: cfg.Format, Data: b}); err != nil {
		t.Fatal(err)
	}
	transcript, err := next.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if transcript.RawText != hex.EncodeToString(b) {
		t.Fatalf("generation 2 PCM: %s; want %x", transcript.RawText, b)
	}
	select {
	case err := <-finish:
		if speech.CodeOf(err) != speech.CodeWorkerLost {
			t.Fatalf("pending finish: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("pending finish timed out")
	}
	for i := 0; i < 2; i++ {
		if _, err := old.Finish(ctx); speech.CodeOf(err) != speech.CodeWorkerLost {
			t.Fatalf("repeated finish %d: %v", i, err)
		}
	}
	errorsSeen := 0
	for {
		select {
		case event, ok := <-old.Events():
			if !ok {
				if errorsSeen != 1 {
					t.Fatalf("terminal errors: %d", errorsSeen)
				}
				return
			}
			switch event.Type {
			case speech.EventError:
				errorsSeen++
				payload, ok := event.Payload.(speech.ErrorPayload)
				if !ok || !payload.Terminal || payload.Error.Code != speech.CodeWorkerLost {
					t.Fatalf("terminal error: %#v", event.Payload)
				}
			case speech.EventSessionCompleted, speech.EventSessionCanceled:
				t.Fatalf("unexpected second terminal: %#v", event)
			}
		case <-ctx.Done():
			t.Fatal("events did not close before deadline")
		}
	}
}
func TestServiceCloseKillsAndWaitsForOSProcess(t *testing.T) {
	s, sp, marker := newProcessService(t, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.Capabilities(ctx); err != nil {
		t.Fatal(err)
	}
	p := sp.process(0)
	if p == nil {
		t.Fatal("missing child")
	}
	started := time.Now()
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		_ = p.Kill()
		t.Fatal("close timed out")
	}
	if p.cmd.ProcessState == nil || p.cmd.ProcessState.Success() {
		t.Fatalf("child was not killed and waited: %v", p.cmd.ProcessState)
	}
	if _, err := os.Stat(marker + ".shutdown"); err != nil {
		t.Fatalf("shutdown not received: %v", err)
	}
	if time.Since(started) < 100*time.Millisecond {
		t.Fatal("close did not wait for shutdown timeout")
	}
	select {
	case err := <-sp.kills:
		if err != nil {
			t.Fatalf("kill: %v", err)
		}
	default:
		t.Fatal("kill was not called")
	}
	select {
	case err := <-sp.waits:
		if err == nil {
			t.Fatal("wait returned success")
		}
	default:
		t.Fatal("wait did not complete")
	}
}
