package middleware

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestTheRedactorReplacesTheHomeDirectory checks that the home directory of
// the user does not reach a log.
func TestTheRedactorReplacesTheHomeDirectory(t *testing.T) {
	home := homeDir(t)
	redactor := NewRedactor(home, nil)
	path := filepath.Join(home, "Library", "Caches", "voxkite", "model.onnx")

	got := redactor.Redact("the model is at " + path)

	mustNotMatch(t, regexp.QuoteMeta(home), got)
	if !strings.Contains(got, HomePlaceholder) {
		t.Fatalf("the text holds no placeholder: %q", got)
	}
}

// TestTheRedactorReplacesTheNameOfTheUser checks that the name of the user
// does not reach a log, not even outside the home directory.
func TestTheRedactorReplacesTheNameOfTheUser(t *testing.T) {
	home := homeDir(t)
	name := filepath.Base(home)
	redactor := NewRedactor(home, nil)
	path := filepath.Join(os.TempDir(), name, "run", "worker.sock")

	got := redactor.Redact("the socket is at " + path)

	mustNotMatch(t, regexp.QuoteMeta(name), got)
	if !strings.Contains(got, UserPlaceholder) {
		t.Fatalf("the text holds no placeholder: %q", got)
	}
}

// TestTheRedactorKeepsALongerName checks that a name that starts with the
// name of the user stays intact.
func TestTheRedactorKeepsALongerName(t *testing.T) {
	redactor := NewRedactor(filepath.Join(string(filepath.Separator), "home", "tester"), nil)

	got := redactor.Redact("the directory /var/tmp/tester2/run stays and /home/tester/x becomes a placeholder")

	if !strings.Contains(got, "tester2") {
		t.Fatalf("the longer name was replaced: %q", got)
	}
	if !strings.Contains(got, HomePlaceholder) {
		t.Fatalf("the home directory was not replaced: %q", got)
	}
}

// TestTheRedactorRemovesTheCredentialAndTheTicket checks that a bearer
// credential and a ticket do not reach a log.
func TestTheRedactorRemovesTheCredentialAndTheTicket(t *testing.T) {
	redactor := NewRedactor("", []string{"registered-secret"})

	got := redactor.Redact("Authorization: Bearer super-secret-token, subprotocol voxkite.v1, ticket.tkt-abc123, secret registered-secret")

	for _, secret := range []string{"super-secret-token", "tkt-abc123", "registered-secret"} {
		mustNotMatch(t, regexp.QuoteMeta(secret), got)
	}
	if !strings.Contains(got, SecretPlaceholder) {
		t.Fatalf("the text holds no placeholder: %q", got)
	}
}

// TestTheRedactingHandlerRedactsTheRecords checks that the message and the
// attributes of a record are redacted before they reach the sink.
func TestTheRedactingHandlerRedactsTheRecords(t *testing.T) {
	home := homeDir(t)
	var buffer bytes.Buffer
	handler := NewRedactingHandler(slog.NewTextHandler(&buffer, nil), NewRedactor(home, []string{"known-token"}))
	logger := slog.New(handler)

	logger.Info("the request failed",
		"token", "known-token",
		"path", filepath.Join(home, "audio.wav"),
		"nested", slog.Group("inner", "path", filepath.Join(home, "b.wav")),
	)

	got := buffer.String()
	for _, secret := range []string{"known-token", home, filepath.Base(home)} {
		mustNotMatch(t, regexp.QuoteMeta(secret), got)
	}
}
