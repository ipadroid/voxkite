// Command voxkite-worker is the entry point of the worker process.
//
// The supervisor starts the worker with an absolute path and speaks the Voxkite
// IPC protocol over the inherited standard input and the inherited standard
// output of the process. The standard output carries nothing but the frames of
// the protocol: the version, the usage and every diagnostic go to the standard
// error.
//
// The worker composes the providers and the embedded runtime, hands one stdio
// connection to the worker host and leaves when the connection ends. It never
// listens on a socket, never searches the PATH and never holds a credential of
// the user.
//
// The exit codes are the ones of the command-line interface (ADR 0001-P):
//
//	0  the worker served the connection and left
//	1  the worker failed
//	2  the worker was used wrongly
//	3  the capability is not available in this build
//	4  a heavy task exceeded the worker watchdog limit
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"github.com/ipadroid/voxkite/internal/workerhost"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

// The exit codes of the worker.
const (
	// exitOK reports that the worker served the connection and left.
	exitOK = 0
	// exitFailure reports that the worker failed.
	exitFailure = 1
	// exitUsage reports that the worker was used wrongly.
	exitUsage = 2
	// exitUnsupported reports that the capability is not available in this
	// build.
	exitUnsupported = 3
)

// exitHeavyWatchdog records the fixed reason for a hard worker exit.
const exitHeavyWatchdog = 4

// main runs the worker and exits with its code.
func main() {
	if err := initializeOwnerTracking(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "voxkite-worker: managed owner tracking failed")
		os.Exit(exitFailure)
	}
	os.Exit(runWithExit(os.Args[1:], os.Stderr, func() { os.Exit(exitHeavyWatchdog) }))
}

// run parses the command line of the worker and serves the connection of the
// supervisor.
//
// The standard error receives the version, the usage and every diagnostic. The
// standard output belongs to the frames of the protocol, so the worker never
// writes a diagnostic to it.
func run(args []string, stderr io.Writer) int {
	return runWithExit(args, stderr, nil)
}

func runWithExit(args []string, stderr io.Writer, hardExit func()) int {
	if len(args) > 0 && args[0] == "__managed-owner" {
		return managedOwnerCommand(args[1:], stderr)
	}
	opts, err := parseOptions(args, stderr)
	switch {
	case errors.Is(err, errVersionRequested):
		fmt.Fprintf(stderr, "voxkite-worker %s\n", version)
		return exitOK
	case errors.Is(err, errHelpRequested):
		usage(stderr)
		return exitOK
	case err != nil:
		return reportError(stderr, err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := serveWithExit(ctx, opts, hardExit); err != nil {
		return reportError(stderr, err)
	}
	return exitOK
}

// usage prints the usage of the worker.
func usage(w io.Writer) {
	fmt.Fprint(w, `voxkite-worker - the worker process of Voxkite

Usage:
  voxkite-worker [flags]

The worker serves one stdio connection of the supervisor: the standard input
carries the frames of the peer and the standard output carries the frames of
the worker. Nothing but the frames is ever written to the standard output, so
the version, the usage and the diagnostics go to the standard error.

Flags:
`)
	printFlags(w)
	fmt.Fprint(w, `
Exit codes:
  0  the worker served the connection and left
  1  the worker failed
  2  the worker was used wrongly
  3  the capability is not available in this build
`)
}

// exitCodeFor maps an error to the exit code of the worker.
//
// INVALID_ARGUMENT is a usage error, UNSUPPORTED means that the build cannot
// do what was asked, every other failure is a plain failure.
func exitCodeFor(err error) int {
	if err == nil {
		return exitOK
	}
	switch speech.CodeOf(err) {
	case speech.CodeInvalidArgument, speech.CodeAssessmentPolicy:
		return exitUsage
	case speech.CodeUnsupported:
		return exitUnsupported
	default:
		return exitFailure
	}
}

// reportError writes an error to the standard error and returns the exit code
// of the worker.
//
// The message of a typed error is written, because the operator has to know
// what went wrong, but it is redacted first: a path of the host must never
// carry the name of the user (ADR 0001-Q).
func reportError(stderr io.Writer, err error) int {
	if err == nil {
		return exitOK
	}
	var reported *reportedError
	if errors.As(err, &reported) {
		// The failure was already written to the log of the worker.
		return exitCodeFor(err)
	}
	return reportErrorTo(stderr, err)
}

// reportErrorTo writes an error to the given writer and returns the exit code
// of the worker.
func reportErrorTo(w io.Writer, err error) int {
	if err == nil {
		return exitOK
	}
	code := speech.CodeOf(err)
	redactor := workerhost.NewRedactor("", nil)
	var typed *speech.Error
	if errors.As(err, &typed) {
		fmt.Fprintf(w, "voxkite-worker: %s: %s\n", code, redactor.Redact(typed.Message))
	} else {
		fmt.Fprintf(w, "voxkite-worker: %s: %s\n", code, redactor.Redact(err.Error()))
	}
	return exitCodeFor(err)
}
