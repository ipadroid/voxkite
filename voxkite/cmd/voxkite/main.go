// Command voxkite is the command-line interface of Voxkite.
//
// The subcommands are:
//
//	transcribe   transcribe a WAV file
//	speak        synthesize a text into a WAV file
//	doctor       report what this build and this machine can do
//	version      print the version
//
// Every subcommand writes its result to the standard output and its
// diagnostics to the standard error. The exit code tells the caller what
// happened:
//
//	0  the command succeeded
//	1  the command failed (a model is missing, a decoding failed, ...)
//	2  the command was used wrongly (an unknown flag, an invalid argument)
//	3  the capability is not available in this build (for example a binary
//	   without the "native" build tag cannot recognise speech)
//
// A binary that cannot recognise speech says so; it never returns an empty
// transcript instead of an error (ADR 0001-M).
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

// The exit codes of the command.
const (
	// exitOK reports that the command succeeded.
	exitOK = 0
	// exitFailure reports that the command failed.
	exitFailure = 1
	// exitUsage reports that the command was used wrongly.
	exitUsage = 2
	// exitUnsupported reports that the capability is not available in this
	// build.
	exitUnsupported = 3
)

// main runs the command and exits with its code.
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches a command line and returns its exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	switch args[0] {
	case "desktop-wake":
		return runWake(args[1:], os.Stdin, stdout)
	case "embed":
		return runEmbed(args[1:], stdout, stderr)
	case "status":
		return runStatus(args[1:], stdout, stderr)
	case "serve":
		return runServe(args[1:], stdout, stderr)
	case "listen":
		return runListen(args[1:], stdout, stderr)
	case "transcribe":
		return runTranscribe(args[1:], stdout, stderr)
	case "speak":
		return runSpeak(args[1:], os.Stdin, stdout, stderr)
	case "models":
		return runModels(args[1:], stdout, stderr)
	case "doctor":
		return runDoctor(args[1:], stdout, stderr)
	case "version", "--version", "-version":
		fmt.Fprintf(stdout, "voxkite %s\n", version)
		return exitOK
	case "help", "--help", "-h":
		usage(stdout)
		return exitOK
	default:
		fmt.Fprintf(stderr, "voxkite: unknown command %q\n", args[0])
		usage(stderr)
		return exitUsage
	}
}

// usage prints the usage of the command.
func usage(w io.Writer) {
	fmt.Fprint(w, `voxkite - local speech recognition

Usage:
  voxkite embed [flags]                   encode text locally or using a remote service
  voxkite status [flags]                  probe a running service
  voxkite serve [flags]                   run the HTTP service
  voxkite listen [flags]                  capture and transcribe audio
  voxkite transcribe <file.wav> [flags]   transcribe a WAV file
  voxkite speak [text] [flags]            synthesize a text into a WAV file
  voxkite doctor [flags]                  report what this build can do
  voxkite models list|verify [flags]      inspect local models
  voxkite version                         print the version

Common flags:
  --config <path>       read the configuration from a YAML file
  --format json|text    the format of the output (default: text)

Exit codes:
  0  success
  1  the command failed
  2  the command was used wrongly
  3  the capability is not available in this build
`)
}

// exitCodeFor maps an error to the exit code of the command.
//
// INVALID_ARGUMENT and ASSESSMENT_POLICY are usage errors, UNSUPPORTED means
// that the build cannot do what was asked, every other failure is a plain
// failure.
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

// reportError writes an error to the standard error and returns the exit
// code of the command.
func reportError(stderr io.Writer, err error) int {
	if err == nil {
		return exitOK
	}
	code := speech.CodeOf(err)
	var typed *speech.Error
	if errors.As(err, &typed) {
		fmt.Fprintf(stderr, "voxkite: %s: %s\n", code, typed.Message)
	} else {
		fmt.Fprintf(stderr, "voxkite: %s: %v\n", code, err)
	}
	return exitCodeFor(err)
}

// newFlagSet builds a flag set that reports its errors on the given writer.
func newFlagSet(name string, stderr io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	return fs
}
