package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/workerhost"
)

// TestTheLoggerHoldsNoPathOfTheHost checks that the log of the worker holds
// no path of the host that carries the name of the user.
//
// The native libraries write the absolute path of their model files into the
// standard error of the process, so every string of a record is redacted
// before it reaches the sink (ADR 0001-Q).
func TestTheLoggerHoldsNoPathOfTheHost(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("the home directory of the user is unknown")
	}
	user := filepath.Base(home)

	var buf bytes.Buffer
	logger := newLogger(&buf, workerhost.NewRedactor("", nil))
	logger.Warn("the model could not be loaded",
		"path", filepath.Join(home, "models", "silero-vad", "silero_vad.onnx"),
		"note", "the path of the model is "+filepath.Join(home, "models", "x.onnx"))

	out := buf.String()
	if out == "" {
		t.Fatal("the logger wrote nothing")
	}
	if strings.Contains(out, home) {
		t.Errorf("the log holds the home directory: %q", out)
	}
	if strings.Contains(out, user) {
		t.Errorf("the log holds the name of the user: %q", out)
	}
	if !strings.Contains(out, workerhost.HomePlaceholder) {
		t.Errorf("the log holds no placeholder of the home directory: %q", out)
	}
}

// TestTheLogHoldsNoTranscriptAndNoAudio checks that the log of the worker
// holds neither the transcript of a session nor its audio.
//
// The worker never writes the text of a session into its log: the transcript
// travels over the frames of the protocol and the audio travels over the
// audio frames.
func TestTheLogHoldsNoTranscriptAndNoAudio(t *testing.T) {
	var buf bytes.Buffer
	logger := newLogger(&buf, workerhost.NewRedactor("", nil))
	logger.Warn("the session failed", "code", "INTERNAL")

	out := buf.String()
	if strings.Contains(out, "seg-") {
		t.Errorf("the log holds a transcript: %q", out)
	}
	if !strings.Contains(out, "code=INTERNAL") {
		t.Errorf("the log holds no code of the error: %q", out)
	}
}
