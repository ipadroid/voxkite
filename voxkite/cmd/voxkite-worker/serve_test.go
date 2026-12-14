package main

import (
	"context"
	"io"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/workerhost"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// testRuntime builds the runtime of the worker with the mock providers.
//
// The runtime holds no native object: the mock providers read no file.
func testRuntime(t *testing.T) (*embedded.Runtime, *environment) {
	t.Helper()
	env, err := newEnvironment(options{Mock: true})
	if err != nil {
		t.Fatalf("newEnvironment: %v", err)
	}
	rt, err := embedded.New(runtimeOptions(env, newLogger(io.Discard, workerhost.NewRedactor("", nil))))
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("the runtime did not start: %v", err)
	}
	return rt, env
}

// testHost builds the worker host of the mock runtime.
func testHost(t *testing.T) (*workerhost.Host, *embedded.Runtime) {
	t.Helper()
	rt, env := testRuntime(t)
	host, err := workerhost.New(workerhost.Options{
		Runtime:      rt,
		Logger:       newLogger(io.Discard, workerhost.NewRedactor("", nil)),
		Redactor:     workerhost.NewRedactor("", nil),
		Transport:    "stdio",
		Peer:         "supervisor",
		Capabilities: env.capabilities(),
		Version:      version,
	})
	if err != nil {
		t.Fatalf("workerhost.New: %v", err)
	}
	return host, rt
}

// helloFrame returns the handshake of the peer.
func helloFrame(t *testing.T, requestID string) protocol.Envelope {
	t.Helper()
	env, err := protocol.NewEnvelope(protocol.CmdHello, protocol.HelloPayload{
		ProtocolMajor: protocol.Version,
		ProtocolMinor: 0,
		Nonce:         "0123456789abcdef",
		Transport:     "stdio",
	})
	if err != nil {
		t.Fatalf("protocol.NewEnvelope: %v", err)
	}
	env.RequestID = requestID
	return env
}

// TestTheConnectionIsServedAndEndsOnTheEndOfTheInput checks that the worker
// answers the handshake and leaves when the peer closes the standard input.
//
// The end of the input is the end of the connection: the parent process
// closed its pipe, so the worker tears the connection down and returns.
func TestTheConnectionIsServedAndEndsOnTheEndOfTheInput(t *testing.T) {
	before := goruntime.NumGoroutine()

	host, rt := testHost(t)
	in, peer := io.Pipe()
	out, worker := io.Pipe()
	defer out.Close()
	defer worker.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- serveConn(ctx, host, in, worker)
	}()

	if err := ipc.WriteJSONFrame(peer, helloFrame(t, "req-1")); err != nil {
		t.Fatalf("cannot send the hello: %v", err)
	}
	frame, err := ipc.ReadFrame(out)
	if err != nil {
		t.Fatalf("cannot read the acknowledgement: %v", err)
	}
	reply, err := ipc.DecodeJSON(frame)
	if err != nil {
		t.Fatalf("the acknowledgement is not an envelope: %v", err)
	}
	if reply.Type != protocol.CmdHelloAck {
		t.Fatalf("the answer of the handshake is %q, want %q", reply.Type, protocol.CmdHelloAck)
	}
	var payload protocol.HelloAckPayload
	if err := reply.DecodePayload(&payload); err != nil {
		t.Fatalf("the acknowledgement is malformed: %v", err)
	}
	if payload.ProtocolMajor != protocol.Version {
		t.Errorf("the protocol major of the acknowledgement is %d, want %d", payload.ProtocolMajor, protocol.Version)
	}
	found := false
	for _, capability := range payload.Capabilities {
		if capability == capabilitySynthetic {
			found = true
		}
	}
	if !found {
		t.Errorf("the capabilities of the acknowledgement are %v, want them to hold %q",
			payload.Capabilities, capabilitySynthetic)
	}

	// The peer closes the standard input: the connection ends.
	if err := peer.Close(); err != nil {
		t.Fatalf("cannot close the standard input: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("the connection failed: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the worker did not leave after the peer closed the connection")
	}

	if err := rt.Close(); err != nil {
		t.Fatalf("the runtime did not close: %v", err)
	}

	// The goroutines of the worker need a moment to return.
	for i := 0; i < 200; i++ {
		if goruntime.NumGoroutine() <= before+2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the goroutines grew from %d to %d", before, goruntime.NumGoroutine())
}

// TestTheConnectionIsClosedWhenTheContextEnds checks that the worker leaves
// when the context of the process ends, for example when the supervisor asks
// the process to stop.
func TestTheConnectionIsClosedWhenTheContextEnds(t *testing.T) {
	host, rt := testHost(t)
	defer rt.Close()

	in, peer := io.Pipe()
	out, worker := io.Pipe()
	defer out.Close()
	defer worker.Close()
	defer peer.Close()

	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- serveConn(ctx, host, in, worker)
	}()

	if err := ipc.WriteJSONFrame(peer, helloFrame(t, "req-1")); err != nil {
		t.Fatalf("cannot send the hello: %v", err)
	}
	if _, err := ipc.ReadFrame(out); err != nil {
		t.Fatalf("cannot read the acknowledgement: %v", err)
	}

	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("the connection ended without an error, want the cancellation")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the worker did not leave after the context ended")
	}
}

// TestRuntimeOptionsWiresTTSProviderAndLoadsMockTTS 验证 worker 的 runtimeOptions
// 已正确装配 TTS provider，且 workerRuntime.LoadModel 对 TTS 模型返回 READY。
func TestRuntimeOptionsWiresTTSProviderAndLoadsMockTTS(t *testing.T) {
	logger := newLogger(io.Discard, workerhost.NewRedactor("", nil))

	// 1. 验证默认（非 mock）环境下 runtimeOptions 装配了 *sherpa.TTSProvider。
	catalogPath, err := filepath.Abs(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatalf("filepath.Abs: %v", err)
	}
	realEnv, err := newEnvironment(options{CatalogPath: catalogPath, CacheDir: t.TempDir()})
	if err != nil {
		t.Fatalf("newEnvironment(default): %v", err)
	}
	realOpts := runtimeOptions(realEnv, logger)
	if realOpts.TTS == nil {
		t.Fatal("expected runtimeOptions.TTS to be non-nil in default mode")
	}
	if _, ok := realOpts.TTS.(*sherpa.TTSProvider); !ok {
		t.Fatalf("runtimeOptions.TTS = %T, want *sherpa.TTSProvider", realOpts.TTS)
	}

	// 2. 验证 mock 环境下 runtimeOptions 装配了 *mock.TTSProvider，且 LoadModel 返回 READY。
	mockEnv, err := newEnvironment(options{Mock: true})
	if err != nil {
		t.Fatalf("newEnvironment(mock): %v", err)
	}
	mockOpts := runtimeOptions(mockEnv, logger)
	if mockOpts.TTS == nil {
		t.Fatal("expected runtimeOptions.TTS to be non-nil in mock mode")
	}
	if _, ok := mockOpts.TTS.(*mock.TTSProvider); !ok {
		t.Fatalf("runtimeOptions.TTS = %T, want *mock.TTSProvider", mockOpts.TTS)
	}

	rt, err := embedded.New(mockOpts)
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	defer rt.Close()
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("rt.Start: %v", err)
	}

	wr := workerRuntime{
		Runtime: rt,
		catalog: &model.Catalog{Entries: []model.Entry{{
			ID:           mockTTSModelID,
			Task:         "tts",
			Version:      "v1",
			Verification: model.VerificationVerified,
		}}},
	}
	status, err := wr.LoadModel(context.Background(), mockTTSModelID)
	if err != nil {
		t.Fatalf("workerRuntime.LoadModel(%q) failed: %v", mockTTSModelID, err)
	}
	if status.State != "READY" {
		t.Fatalf("workerRuntime.LoadModel(%q) state = %q, want READY", mockTTSModelID, status.State)
	}
}
