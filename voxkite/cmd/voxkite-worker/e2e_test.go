package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The worker binary of the end-to-end tests.
var (
	// workerBinary is the path of the worker that the tests start.
	workerBinary string
	// workerBuildErr holds the reason why the worker could not be built.
	workerBuildErr error
)

// TestMain builds the worker of the end-to-end tests.
//
// The tests start the real binary, because the redirection of the native
// output works on the file descriptors of the process and cannot be faked in
// the process of the test.
func TestMain(m *testing.M) {
	// Helper subprocesses exit directly or are killed by their parent.
	// They do not use a freshly built worker and cannot clean one up.
	if os.Getenv("VOXKITE_WATCHDOG_CHILD") == "1" {
		os.Exit(m.Run())
	}

	dir, err := os.MkdirTemp("", "voxkite-worker-e2e")
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot create the directory of the worker: %v\n", err)
		os.Exit(1)
	}
	binary := filepath.Join(dir, "voxkite-worker")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/voxkite-worker")
	build.Dir = moduleRoot()
	if out, err := build.CombinedOutput(); err != nil {
		workerBuildErr = fmt.Errorf("%w: %s", err, out)
	} else {
		workerBinary = binary
	}
	code := m.Run()
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintf(os.Stderr, "cannot remove the directory of the worker: %v\n", err)
	}
	os.Exit(code)
}

// moduleRoot returns the root of the module of the worker.
func moduleRoot() string {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		return "."
	}
	return root
}

// skipWithoutTheBinary skips a test when the worker cannot be built.
func skipWithoutTheBinary(t *testing.T) {
	t.Helper()
	if workerBuildErr != nil {
		t.Skipf("the worker cannot be built on this machine: %v", workerBuildErr)
	}
}

// readEnvelope reads one envelope from the frames of the worker.
func readEnvelope(t *testing.T, r io.Reader) protocol.Envelope {
	t.Helper()
	frame, err := ipc.ReadFrame(r)
	if err != nil {
		t.Fatalf("cannot read the frame: %v", err)
	}
	env, err := ipc.DecodeJSON(frame)
	if err != nil {
		t.Fatalf("the frame is not an envelope: %v", err)
	}
	return env
}

// parseUUID parses the canonical text form of a UUID into its sixteen bytes.
func parseUUID(t *testing.T, text string) [16]byte {
	t.Helper()
	var id [16]byte
	if len(text) != 36 {
		t.Fatalf("the session id %q is not a UUID", text)
	}
	clean := text[0:8] + text[9:13] + text[14:18] + text[19:23] + text[24:36]
	raw, err := hex.DecodeString(clean)
	if err != nil {
		t.Fatalf("the session id %q is not a UUID: %v", text, err)
	}
	copy(id[:], raw)
	return id
}

// readEnvelopeUntil reads the envelopes of the worker until one of them has
// the wanted type.
//
// The worker sends the events of a session as they come, so the answer of a
// command is not always the next frame.
func readEnvelopeUntil(t *testing.T, r io.Reader, wanted ...string) protocol.Envelope {
	t.Helper()
	for i := 0; i < 32; i++ {
		env := readEnvelope(t, r)
		for _, typ := range wanted {
			if env.Type == typ {
				return env
			}
		}
	}
	t.Fatalf("the worker sent no envelope of the type %v", wanted)
	return protocol.Envelope{}
}

// TestTheWorkerServesTheSupervisorOverStdio checks that the real binary of
// the worker serves the connection of the supervisor.
//
// The test performs the handshake, opens a session, feeds audio, closes the
// session and then closes the standard input. It checks that the standard
// output carries nothing but the frames of the protocol, that the logs reach
// the standard error and that the worker leaves with the success code.
func TestTheWorkerServesTheSupervisorOverStdio(t *testing.T) {
	skipWithoutTheBinary(t)

	cmd := exec.Command(workerBinary, "--mock")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("cannot open the standard input of the worker: %v", err)
	}
	// The test owns the read end of the standard output, so it can read the
	// bytes that the worker wrote after it left.
	outReader, outWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("cannot create the pipe of the standard output: %v", err)
	}
	defer outReader.Close()
	cmd.Stdout = outWriter
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start the worker: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	// The child holds the only write end of the pipe, so the read end sees
	// the end of the stream when the child leaves.
	if err := outWriter.Close(); err != nil {
		t.Fatalf("cannot close the write end of the pipe: %v", err)
	}

	// Every byte of the standard output is kept, so the test can check that
	// the stream holds nothing but the frames of the protocol.
	var raw bytes.Buffer
	stdout := io.TeeReader(outReader, &raw)

	// The handshake.
	if err := ipc.WriteJSONFrame(stdin, helloFrame(t, "req-1")); err != nil {
		t.Fatalf("cannot send the hello: %v", err)
	}
	ack := readEnvelope(t, stdout)
	if ack.Type != protocol.CmdHelloAck {
		t.Fatalf("the answer of the handshake is %q, want %q", ack.Type, protocol.CmdHelloAck)
	}
	var payload protocol.HelloAckPayload
	if err := ack.DecodePayload(&payload); err != nil {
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

	// A session.
	create, err := protocol.NewEnvelope(protocol.CmdSessionCreate, protocol.SessionCreatePayload{
		Model:    mockASRModelID,
		Language: "auto",
		Mode:     speech.ModeRaw,
		Purpose:  speech.PurposeGeneral,
	})
	if err != nil {
		t.Fatalf("protocol.NewEnvelope: %v", err)
	}
	create.RequestID = "req-2"
	if err := ipc.WriteJSONFrame(stdin, create); err != nil {
		t.Fatalf("cannot send the session creation: %v", err)
	}
	created := readEnvelopeUntil(t, stdout, string(speech.EventSessionCreated))
	if created.SessionID == "" {
		t.Fatal("the session creation carries no session id")
	}

	// The audio of the session.
	audio := make([]byte, 2*16000)
	for i := 0; i < len(audio); i += 2 {
		audio[i] = 0x00
		audio[i+1] = 0x40
	}
	if err := ipc.WriteAudioFrame(stdin, ipc.AudioFrame{
		SessionID:   parseUUID(t, created.SessionID),
		Seq:         1,
		StartSample: 0,
		PCM:         audio,
	}); err != nil {
		t.Fatalf("cannot send the audio: %v", err)
	}

	// The end of the session.
	finish, err := protocol.NewEnvelope(protocol.CmdSessionFinish, nil)
	if err != nil {
		t.Fatalf("protocol.NewEnvelope: %v", err)
	}
	finish.RequestID = "req-3"
	finish.SessionID = created.SessionID
	if err := ipc.WriteJSONFrame(stdin, finish); err != nil {
		t.Fatalf("cannot send the end of the session: %v", err)
	}
	completed := readEnvelopeUntil(t, stdout, string(speech.EventSessionCompleted), protocol.TypeResponse)
	switch completed.Type {
	case string(speech.EventSessionCompleted):
	case protocol.TypeResponse:
	default:
		t.Fatalf("the answer of the end of the session is %q, want the event of the session", completed.Type)
	}

	// The parent process closes the standard input: the worker leaves.
	if err := stdin.Close(); err != nil {
		t.Fatalf("cannot close the standard input: %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err := <-waited:
		if err != nil {
			t.Fatalf("the worker left with %v, want it to leave with the success code: %s", err, stderr.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("the worker did not leave: %s", stderr.String())
	}

	// The rest of the standard output is read, so the test knows every byte
	// the worker wrote.
	rest, err := io.ReadAll(stdout)
	if err != nil {
		t.Fatalf("cannot read the rest of the standard output: %v", err)
	}
	raw.Write(rest)

	// The standard output carries nothing but the frames of the protocol.
	assertOnlyFrames(t, raw.Bytes())

	// The logs reach the standard error.
	if !strings.Contains(stderr.String(), "synthetic") {
		t.Errorf("stderr = %q, want it to hold the warning of the synthetic output", stderr.String())
	}
}

// assertOnlyFrames checks that the bytes of the standard output of the worker
// are the frames of the protocol and nothing else.
//
// A byte that does not belong to a frame breaks the length of the next frame,
// so the reader of the frames fails on it.
func assertOnlyFrames(t *testing.T, raw []byte) {
	t.Helper()
	reader := bytes.NewReader(raw)
	frames := 0
	for {
		_, err := ipc.ReadFrame(reader)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("the standard output holds a byte that is not a frame: %v", err)
		}
		frames++
	}
	if reader.Len() != 0 {
		t.Fatalf("the standard output holds %d bytes after the last frame", reader.Len())
	}
	if frames == 0 {
		t.Fatal("the standard output holds no frame")
	}
}

// TestTheWorkerRefusesAFailedHandshake checks that the worker leaves with a
// failure code when the peer does not start with the handshake.
//
// The failure must be clear and the standard output must still carry nothing
// but the frames of the protocol.
func TestTheWorkerRefusesAFailedHandshake(t *testing.T) {
	skipWithoutTheBinary(t)

	cmd := exec.Command(workerBinary, "--mock")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("cannot open the standard input of the worker: %v", err)
	}
	outReader, outWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("cannot create the pipe of the standard output: %v", err)
	}
	defer outReader.Close()
	cmd.Stdout = outWriter
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start the worker: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	if err := outWriter.Close(); err != nil {
		t.Fatalf("cannot close the write end of the pipe: %v", err)
	}

	var raw bytes.Buffer
	stdout := io.TeeReader(outReader, &raw)

	// The first frame is not the handshake.
	ping, err := protocol.NewEnvelope(protocol.CmdPing, nil)
	if err != nil {
		t.Fatalf("protocol.NewEnvelope: %v", err)
	}
	ping.RequestID = "req-1"
	if err := ipc.WriteJSONFrame(stdin, ping); err != nil {
		t.Fatalf("cannot send the ping: %v", err)
	}
	if err := stdin.Close(); err != nil {
		t.Fatalf("cannot close the standard input: %v", err)
	}

	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err := <-waited:
		if err == nil {
			t.Fatal("the worker left with the success code, want it to refuse the handshake")
		}
		exit, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("the worker left with %v, want it to leave with a code", err)
		}
		if exit.ExitCode() == exitOK {
			t.Errorf("the exit code of the worker is %d, want it to fail", exit.ExitCode())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("the worker did not leave: %s", stderr.String())
	}

	rest, err := io.ReadAll(stdout)
	if err != nil {
		t.Fatalf("cannot read the rest of the standard output: %v", err)
	}
	raw.Write(rest)
	assertOnlyFrames(t, raw.Bytes())

	if !strings.Contains(stderr.String(), "INVALID_ARGUMENT") {
		t.Errorf("stderr = %q, want it to hold the code of the refused handshake", stderr.String())
	}
}

// TestTheStandardOutputOfTheVersionIsEmpty checks that the worker writes the
// version to the standard error and keeps the standard output clean.
//
// The standard output of the worker carries the frames of the protocol, so
// nothing else may reach it.
func TestTheStandardOutputOfTheVersionIsEmpty(t *testing.T) {
	skipWithoutTheBinary(t)

	cmd := exec.Command(workerBinary, "--version")
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("the worker left with %v", err)
	}
	if stdout.Len() != 0 {
		t.Errorf("the standard output holds %q, want it to be empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), "voxkite-worker") {
		t.Errorf("stderr = %q, want it to hold the version", stderr.String())
	}
}

// TestTheWorkerServesWithTheSherpaDetector checks that the real binary starts
// with the detection provider of the sherpa runtime.
//
// The Silero detection is the provider of the sherpa runtime (G06-3, G06-4),
// so the worker no longer refuses the configuration at the startup. It must
// not degrade to the mock detector either: the acknowledgement of the
// handshake would then advertise the synthetic capability, and the segments of
// a mock detector would pass for real ones.
func TestTheWorkerServesWithTheSherpaDetector(t *testing.T) {
	skipWithoutTheBinary(t)

	cmd := exec.Command(workerBinary,
		"--vad-provider", providerSilero,
		"--catalog", filepath.Join(moduleRoot(), "models", "catalog.json"),
		"--model-cache", t.TempDir())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("cannot open the standard input of the worker: %v", err)
	}
	outReader, outWriter, err := os.Pipe()
	if err != nil {
		t.Fatalf("cannot create the pipe of the standard output: %v", err)
	}
	defer outReader.Close()
	cmd.Stdout = outWriter
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("cannot start the worker: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	// The child holds the only write end of the pipe, so the read end sees
	// the end of the stream when the child leaves.
	if err := outWriter.Close(); err != nil {
		t.Fatalf("cannot close the write end of the pipe: %v", err)
	}

	// The handshake: the worker has to accept the connection with the sherpa
	// detection provider.
	if err := ipc.WriteJSONFrame(stdin, helloFrame(t, "req-1")); err != nil {
		t.Fatalf("cannot send the hello: %v", err)
	}
	ack := readEnvelope(t, outReader)
	if ack.Type != protocol.CmdHelloAck {
		t.Fatalf("the answer of the handshake is %q, want %q", ack.Type, protocol.CmdHelloAck)
	}
	var payload protocol.HelloAckPayload
	if err := ack.DecodePayload(&payload); err != nil {
		t.Fatalf("the acknowledgement is malformed: %v", err)
	}
	for _, capability := range payload.Capabilities {
		if capability == capabilitySynthetic {
			t.Errorf("the capabilities of the acknowledgement are %v, want them to hold no %q",
				payload.Capabilities, capabilitySynthetic)
		}
	}

	// The parent process closes the standard input: the worker leaves.
	if err := stdin.Close(); err != nil {
		t.Fatalf("cannot close the standard input: %v", err)
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	select {
	case err := <-waited:
		if err != nil {
			t.Fatalf("the worker left with %v, want it to serve the connection: %s", err, stderr.String())
		}
	case <-time.After(30 * time.Second):
		t.Fatalf("the worker did not leave: %s", stderr.String())
	}
}
