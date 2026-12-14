package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheVersionGoesToTheStandardError checks that the version is reported on
// the standard error and not on the standard output.
//
// The standard output of the worker carries the frames of the protocol, so the
// version must never reach it.
func TestTheVersionGoesToTheStandardError(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"--version"}, &stderr); code != exitOK {
		t.Fatalf("the exit code of --version is %d, want %d", code, exitOK)
	}
	if !strings.Contains(stderr.String(), "voxkite-worker") {
		t.Errorf("stderr = %q, want it to hold the version", stderr.String())
	}
}

// TestTheUsageGoesToTheStandardError checks that the usage is reported on the
// standard error.
func TestTheUsageGoesToTheStandardError(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"--help"}, &stderr); code != exitOK {
		t.Fatalf("the exit code of --help is %d, want %d", code, exitOK)
	}
	if !strings.Contains(stderr.String(), "Usage:") {
		t.Errorf("stderr = %q, want it to hold the usage", stderr.String())
	}
}

// TestAnUnknownFlagIsAUsageError checks that a command line that the worker
// does not understand ends with the usage exit code.
func TestAnUnknownFlagIsAUsageError(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"--not-a-flag"}, &stderr); code != exitUsage {
		t.Fatalf("the exit code of an unknown flag is %d, want %d", code, exitUsage)
	}
}

// TestAPositionalArgumentIsAUsageError checks that the worker refuses an
// argument, because it serves the connection of the supervisor and takes no
// file.
func TestAPositionalArgumentIsAUsageError(t *testing.T) {
	var stderr bytes.Buffer
	if code := run([]string{"audio.wav"}, &stderr); code != exitUsage {
		t.Fatalf("the exit code of a positional argument is %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "takes no argument") {
		t.Errorf("stderr = %q, want it to name the refused argument", stderr.String())
	}
}

// TestTheWorkerNeverFallsBackToTheMockDetector checks that the worker does
// not degrade to the mock detector when the configuration names silero.
//
// The Silero detection is the provider of the sherpa runtime (G06-3, G06-4).
// A build without the native runtime has the stub of the same provider: the
// stub refuses every load with UNSUPPORTED, so the worker says that it
// cannot detect speech instead of pretending that it did. It must never fall
// back to the mock detector: the segments of a mock detector would pass for
// real ones.
func TestTheWorkerNeverFallsBackToTheMockDetector(t *testing.T) {
	var stderr bytes.Buffer
	code := run(nil, &stderr)
	if code == exitOK {
		t.Fatalf("the worker served the default configuration, want it to fail without the native runtime")
	}
	if strings.Contains(stderr.String(), "mock") {
		t.Errorf("stderr = %q, want it to hold no mock provider", stderr.String())
	}
	if strings.Contains(stderr.String(), "synthetic") {
		t.Errorf("stderr = %q, want it to hold no synthetic output", stderr.String())
	}
}

// TestTheErrorHoldsNoPathOfTheHost checks that the message of an error is
// redacted before it reaches the standard error.
//
// A path of the host must never carry the name of the user (ADR 0001-Q).
func TestTheErrorHoldsNoPathOfTheHost(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("the home directory of the user is unknown")
	}
	user := filepath.Base(home)

	missing := filepath.Join(home, "voxkite-does-not-exist.yaml")
	var stderr bytes.Buffer
	if code := run([]string{"--config", missing}, &stderr); code == exitOK {
		t.Fatalf("the exit code of a missing configuration is %d, want it to fail", code)
	}
	if strings.Contains(stderr.String(), home) {
		t.Errorf("stderr = %q, want it to hold no path of the home directory", stderr.String())
	}
	if strings.Contains(stderr.String(), user) {
		t.Errorf("stderr = %q, want it to hold no name of the user", stderr.String())
	}
}
