package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/workerhost"
	"github.com/ipadroid/voxkite/pkg/protocol"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/runtime/embedded"
	worker "github.com/ipadroid/voxkite/runtime/worker"
)

type observedReader struct {
	io.ReadCloser
	buf   []byte
	pongs atomic.Int64
}

func (r *observedReader) Read(b []byte) (int, error) {
	n, err := r.ReadCloser.Read(b)
	r.buf = append(r.buf, b[:n]...)
	for len(r.buf) >= 4 {
		size := int(binary.BigEndian.Uint32(r.buf[:4]))
		if size < 1 || size > 1<<20 || len(r.buf) < 4+size {
			break
		}
		if r.buf[4] == 1 {
			e, eerr := protocol.Decode(r.buf[5 : 4+size])
			if eerr == nil && e.Type == protocol.CmdPong {
				r.pongs.Add(1)
			}
		}
		r.buf = r.buf[4+size:]
	}
	return n, err
}

type watchdogProcess struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	out   *observedReader
	mu    sync.Mutex
	waits int
	err   error
}

func (p *watchdogProcess) Stdin() io.WriteCloser { return p.in }
func (p *watchdogProcess) Stdout() io.ReadCloser { return p.out }
func (p *watchdogProcess) PID() int              { return p.cmd.Process.Pid }
func (p *watchdogProcess) Kill() error           { return p.cmd.Process.Kill() }
func (p *watchdogProcess) Wait() error {
	err := p.cmd.Wait()
	p.mu.Lock()
	p.waits++
	p.err = err
	p.mu.Unlock()
	return err
}

type watchdogSpawner struct {
	mu        sync.Mutex
	processes []*watchdogProcess
	marker    string
}

func (s *watchdogSpawner) Spawn(ctx context.Context, _ worker.Spec) (worker.Process, error) {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestWatchdogChild$")
	cmd.Env = append(os.Environ(), "VOXKITE_WATCHDOG_CHILD=1", "VOXKITE_WATCHDOG_MARKER="+s.marker)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	p := &watchdogProcess{cmd: cmd, in: in, out: &observedReader{ReadCloser: out}}
	s.mu.Lock()
	s.processes = append(s.processes, p)
	s.mu.Unlock()
	return p, nil
}
func (s *watchdogSpawner) first() *watchdogProcess {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.processes[0]
}

func TestWatchdogChild(t *testing.T) {
	if os.Getenv("VOXKITE_WATCHDOG_CHILD") != "1" {
		return
	}
	env, err := newEnvironment(options{Mock: true})
	if err != nil {
		os.Exit(10)
	}
	env.asrProvider = mock.NewASRProvider(mock.ASROptions{TextFunc: func(speech.AudioBuffer, int) string {
		if err := os.WriteFile(os.Getenv("VOXKITE_WATCHDOG_MARKER"), []byte("started"), 0600); err != nil {
			os.Exit(11)
		}
		select {}
	}})
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	opts := runtimeOptions(env, logger)
	watchdog := workerhost.NewHeavyWatchdog(nil, 1200*time.Millisecond, func() { os.Exit(exitHeavyWatchdog) })
	defer watchdog.Close()
	opts.SchedulerEvent = watchdog.Observe
	rt, err := embedded.New(opts)
	if err != nil {
		os.Exit(12)
	}
	if err = rt.Start(context.Background()); err != nil {
		os.Exit(13)
	}
	defer rt.Close()
	host, err := workerhost.New(workerhost.Options{Runtime: rt, Logger: logger, Redactor: workerhost.NewRedactor("", nil), Transport: "stdio", Peer: "supervisor", Capabilities: env.capabilities(), Version: version})
	if err != nil {
		os.Exit(14)
	}
	if err = serveConn(context.Background(), host, os.Stdin, os.Stdout); err != nil {
		os.Exit(15)
	}
	os.Exit(0)
}

func TestSupervisorRestartsStuckHeavyWithHealthyHeartbeat(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	sp := &watchdogSpawner{marker: filepath.Join(t.TempDir(), "started")}
	svc, err := worker.NewServiceRuntime(worker.Options{Spawner: sp, HeartbeatInterval: 50 * time.Millisecond, HeartbeatTimeout: 500 * time.Millisecond, BackoffBase: 10 * time.Millisecond, BackoffMax: 10 * time.Millisecond, ShutdownTimeout: time.Second}, worker.RuntimeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err = svc.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer svc.Close()
	session, err := svc.NewSession(ctx, speech.SessionConfig{Model: mockASRModelID, Language: "auto", Mode: speech.ModeRaw, Purpose: speech.PurposeGeneral, Format: speech.FormatPCM16Mono16k})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for range session.Events() {
		}
	}()
	pcm := make([]byte, 32000)
	for i := 1; i < len(pcm); i += 2 {
		pcm[i] = 0x40
	}
	if err = session.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: pcm}); err != nil {
		t.Fatal(err)
	}
	finished := make(chan error, 1)
	go func() { _, e := session.Finish(ctx); finished <- e }()
	wait := func(name string, f func() bool) {
		t.Helper()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for !f() {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", name)
			case <-ticker.C:
			}
		}
	}
	wait("blocked decode", func() bool { _, e := os.Stat(sp.marker); return e == nil })
	p := sp.first()
	before := p.out.pongs.Load()
	wait("pong during blocked decode", func() bool { return p.out.pongs.Load() > before })
	select {
	case err := <-finished:
		t.Fatalf("finish ended before watchdog: %v", err)
	default:
	}
	select {
	case err := <-finished:
		if speech.CodeOf(err) != speech.CodeWorkerLost {
			t.Fatalf("pending finish error = %v (%s)", err, speech.CodeOf(err))
		}
	case <-ctx.Done():
		t.Fatal("pending finish did not fail")
	}
	wait("new generation", func() bool { sp.mu.Lock(); defer sp.mu.Unlock(); return len(sp.processes) >= 2 && svc.Ready() })
	p.mu.Lock()
	waits, exitErr := p.waits, p.err
	p.mu.Unlock()
	var exit *exec.ExitError
	if waits != 1 || !errors.As(exitErr, &exit) || exit.ExitCode() != exitHeavyWatchdog {
		t.Fatalf("first process wait count %d, exit %v", waits, exitErr)
	}
	if _, err = session.Finish(ctx); speech.CodeOf(err) != speech.CodeWorkerLost {
		t.Fatalf("old session error = %v", err)
	}
	if _, err = svc.Capabilities(ctx); err != nil {
		t.Fatalf("new generation: %v", err)
	}
}
