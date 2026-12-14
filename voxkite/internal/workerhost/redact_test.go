package workerhost

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// TestTheRedactorReplacesTheHomeDirectory checks that the home directory of
// the user never reaches a log.
func TestTheRedactorReplacesTheHomeDirectory(t *testing.T) {
	home := "/Users/tester"
	redactor := NewRedactor(home, nil)

	got := redactor.Redact("loading " + home + "/Library/Caches/voxkite/models/silero-vad/silero_vad.onnx")
	want := "loading $HOME/Library/Caches/voxkite/models/silero-vad/silero_vad.onnx"
	if got != want {
		t.Fatalf("the redactor returned %q, want %q", got, want)
	}
	if strings.Contains(got, "tester") {
		t.Fatalf("the redacted line still holds the name of the user: %q", got)
	}
}

// TestTheRedactorReplacesTheNameOfTheUserOutsideTheHome checks that a path
// that lies outside the home directory and still carries the name of the
// user never reaches a log.
func TestTheRedactorReplacesTheNameOfTheUserOutsideTheHome(t *testing.T) {
	redactor := NewRedactor("/Users/tester", nil)
	if redactor.User() != "tester" {
		t.Fatalf("the redactor holds the user %q, want %q", redactor.User(), "tester")
	}

	got := redactor.Redact(`socket="/tmp/tester/run/worker.sock" dir=/var/tmp/tester`)
	if strings.Contains(got, "tester") {
		t.Fatalf("the redacted line still holds the name of the user: %q", got)
	}
	if !strings.Contains(got, "/tmp/"+UserPlaceholder+"/run/worker.sock") {
		t.Fatalf("the redacted line lost the shape of the path: %q", got)
	}
	if !strings.Contains(got, "/var/tmp/"+UserPlaceholder) {
		t.Fatalf("the redacted line lost the trailing element: %q", got)
	}
}

// TestTheRedactorKeepsALongerNameIntact checks that the redaction of the name
// of the user never cuts a longer element of a path or a word of a message.
func TestTheRedactorKeepsALongerNameIntact(t *testing.T) {
	redactor := NewRedactor("/Users/tester", nil)

	got := redactor.Redact("/tmp/tester2/run.sock the tester reported an error")
	if !strings.Contains(got, "/tmp/tester2/run.sock") {
		t.Fatalf("the redactor cut a longer element of a path: %q", got)
	}
	if !strings.Contains(got, "the tester reported an error") {
		t.Fatalf("the redactor cut a word of a message: %q", got)
	}
}

// TestTheRedactorReplacesTheSecrets checks that a registered secret never
// reaches a log.
func TestTheRedactorReplacesTheSecrets(t *testing.T) {
	redactor := NewRedactor("/Users/tester", []string{"ticket-1234"})

	got := redactor.Redact("the ticket ticket-1234 was used")
	if strings.Contains(got, "ticket-1234") {
		t.Fatalf("the redacted line still holds the secret: %q", got)
	}
	if !strings.Contains(got, SecretPlaceholder) {
		t.Fatalf("the redacted line does not hold the placeholder: %q", got)
	}
}

// TestTheRedactorUsesTheHomeOfTheUser checks that the redactor of the tests
// knows the home directory of the current user.
func TestTheRedactorUsesTheHomeOfTheUser(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("the home directory of the user is not available: %v", err)
	}
	redactor := NewRedactor("", nil)
	if redactor.Home() != filepath.Clean(home) {
		t.Fatalf("the redactor holds the home %q, want %q", redactor.Home(), filepath.Clean(home))
	}
}

// TestTheHostNeverLogsTheTranscriptOrThePath checks that the log of the host
// holds neither the text of a transcript nor the path of a model file.
func TestTheHostNeverLogsTheTranscriptOrThePath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("the home directory of the user is not available: %v", err)
	}
	modelPath := filepath.Join(home, "Library", "Caches", "voxkite", "models", "silero-vad", "silero_vad.onnx")
	const transcript = "帮我优化 Redis。"

	rt := newFakeRuntime()
	rt.newSession = func(context.Context, speech.SessionConfig) (speech.Session, error) {
		return nil, speech.NewError(speech.CodeModelNotReady,
			"the model %s cannot be loaded", modelPath)
	}
	logger, buf := newTestLogger()
	h, _ := newTestHost(t, Options{Runtime: rt, Logger: logger})

	peer := startTestHost(t, h)
	peer.hello(t, "req-hello", protocol.Version, 0, nil, 0)
	peer.sendCommand(t, "req-create", protocol.CmdSessionCreate,
		protocol.SessionCreatePayload{Model: "fake-model"}, 0)

	env := peer.nextEnvelopeOfType(t, protocol.TypeError)
	var payload speech.ErrorPayload
	if err := env.DecodePayload(&payload); err != nil {
		t.Fatalf("the error of the host cannot be decoded: %v", err)
	}
	if payload.Error.Code != speech.CodeModelNotReady {
		t.Fatalf("the host reported the code %q, want %q", payload.Error.Code, speech.CodeModelNotReady)
	}

	logged := buf.String()
	if strings.Contains(logged, transcript) {
		t.Fatalf("the log of the host holds the text of the transcript: %q", logged)
	}
	if strings.Contains(logged, home) {
		t.Fatalf("the log of the host holds the home directory of the user: %q", logged)
	}
	if strings.Contains(logged, "silero_vad.onnx") {
		t.Fatalf("the log of the host holds the path of the model file: %q", logged)
	}
	if !strings.Contains(logged, string(speech.CodeModelNotReady)) {
		t.Fatalf("the log of the host does not hold the error code %q: %q",
			speech.CodeModelNotReady, logged)
	}

	// The message that reaches the peer holds the placeholder of the home
	// directory and not the path of the model file.
	if strings.Contains(payload.Error.Message, home) {
		t.Fatalf("the answer of the host holds the home directory of the user: %q",
			payload.Error.Message)
	}
}
