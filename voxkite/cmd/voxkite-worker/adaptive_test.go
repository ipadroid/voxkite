package main

import (
	"bytes"
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/workerhost"
)

// attributeKey matches the key of an attribute of a record of the text log.
var attributeKey = regexp.MustCompile(`(^| )([a-z_]+)=`)

// TestTheRuntimeOfTheWorkerCarriesTheLoggerOfTheWorker checks that the
// runtime of the worker logs the transitions of the adaptive state machine
// through the logger of the worker.
//
// The transitions of the state machine are the only diagnostic of the
// overload of the worker, so they have to travel the log path of the worker.
// A runtime without a logger loses them.
func TestTheRuntimeOfTheWorkerCarriesTheLoggerOfTheWorker(t *testing.T) {
	env := &environment{config: config.Default()}
	var logs bytes.Buffer
	logger := newLogger(&logs, workerhost.NewRedactor("", nil))

	opts := runtimeOptions(env, logger)
	if opts.AdaptiveLogger == nil {
		t.Fatal("the runtime of the worker has no adaptive logger: the transitions of the state machine would be lost")
	}
	if opts.AdaptiveLogger != logger {
		t.Error("the runtime of the worker does not log the transitions through the logger of the worker")
	}
}

// TestTheAdaptiveTransitionsOfTheWorkerTravelTheRedactedPath checks that a
// transition of the state machine reaches the log of the worker through the
// redacting handler of the worker.
//
// The record of a transition holds the state, the next state and the reason
// of the transition, and nothing else: no transcript of a session ever
// reaches the log of the worker.
func TestTheAdaptiveTransitionsOfTheWorkerTravelTheRedactedPath(t *testing.T) {
	env := &environment{config: config.Default()}
	var logs bytes.Buffer
	logger := newLogger(&logs, workerhost.NewRedactor("", nil))

	opts := runtimeOptions(env, logger)
	if opts.AdaptiveLogger == nil {
		t.Fatal("the runtime of the worker has no adaptive logger")
	}
	opts.AdaptiveLogger.InfoContext(context.Background(), "adaptive state changed",
		"from", "NORMAL", "to", "DEGRADED", "reason", "queue_age")

	line := logs.String()
	if !strings.Contains(line, "adaptive state changed") {
		t.Fatalf("the log of the worker holds no transition: %q", line)
	}
	for _, want := range []string{"from=NORMAL", "to=DEGRADED", "reason=queue_age"} {
		if !strings.Contains(line, want) {
			t.Errorf("the log of the worker holds no %q: %q", want, line)
		}
	}
	keys := recordKeys(line)
	want := []string{"time", "level", "msg", "from", "to", "reason"}
	if strings.Join(keys, " ") != strings.Join(want, " ") {
		t.Errorf("the record holds the keys %v, want %v", keys, want)
	}
}

// TestTheRedactingHandlerOfTheWorkerKeepsThePathsOutOfTheLog checks that
// the logger of the worker redacts the paths of the host.
//
// The adaptive logger of the runtime of the worker is the logger of the
// worker, so the redaction of the worker applies to the records of the state
// machine as well.
func TestTheRedactingHandlerOfTheWorkerKeepsThePathsOutOfTheLog(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("the home directory of the machine is unknown")
	}
	env := &environment{config: config.Default()}
	var logs bytes.Buffer
	logger := newLogger(&logs, workerhost.NewRedactor("", nil))

	opts := runtimeOptions(env, logger)
	if opts.AdaptiveLogger == nil {
		t.Fatal("the runtime of the worker has no adaptive logger")
	}
	opts.AdaptiveLogger.InfoContext(context.Background(), "adaptive state changed",
		"from", "NORMAL", "to", "DEGRADED", "reason", "queue_age", "model", home)

	line := logs.String()
	if strings.Contains(line, home) {
		t.Errorf("the log of the worker holds the home directory of the machine: %q", line)
	}
	if !strings.Contains(line, "$HOME") {
		t.Errorf("the log of the worker holds no placeholder of the home directory: %q", line)
	}
}

// recordKeys returns the keys of the attributes of a record of the text log.
//
// The keys are the names that stand before an equal sign at the beginning of
// a field of the record.
func recordKeys(line string) []string {
	var keys []string
	for _, match := range attributeKey.FindAllStringSubmatch(line, -1) {
		keys = append(keys, match[2])
	}
	return keys
}
