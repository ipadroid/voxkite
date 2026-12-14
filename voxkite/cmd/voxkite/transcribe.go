package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// The formats of the output of a command.
const (
	formatText = "text"
	formatJSON = "json"
)

// transcribeOutput is the JSON output of the transcribe command.
//
// The transcript is the public contract of the SDK; the other fields say
// where the transcript comes from.
type transcribeOutput struct {
	// SchemaVersion is the version of the output format.
	SchemaVersion int `json:"schema_version"`
	// File is the path of the transcribed file.
	File string `json:"file"`
	// Model is the identifier of the recognition model.
	Model string `json:"model"`
	// Synthetic reports that the providers were the mock test doubles: the
	// transcript is not a recognition result.
	Synthetic bool `json:"synthetic,omitempty"`
	// Transcript is the result of the transcription.
	Transcript speech.Transcript `json:"transcript"`
}

// runTranscribe runs the transcribe command.
func runTranscribe(args []string, stdout, stderr io.Writer) int {
	return runTranscribeWithEnvironment(args, stdout, stderr, newEnvironment)
}

func runTranscribeWithEnvironment(args []string, stdout, stderr io.Writer, buildEnvironment func(environmentOptions) (*environment, error)) (code int) {
	positional, flagArgs := splitArgs(args)
	fs := newFlagSet("transcribe", stderr)
	var (
		configPath   = fs.String("config", "", "read the configuration from a YAML file")
		catalogPath  = fs.String("catalog", "", "the path of the model catalog")
		cacheDir     = fs.String("model-cache", "", "the root of the model cache")
		asrProvider  = fs.String("asr-provider", "", "the recognition provider")
		vadProvider  = fs.String("vad-provider", "", "the detection provider")
		modelID      = fs.String("model", "", "the identifier of the recognition model")
		language     = fs.String("language", "", "the language hint of the recognition")
		mode         = fs.String("mode", string(speech.ModeRaw), "raw|fast|smart|rewrite")
		purpose      = fs.String("purpose", string(speech.PurposeGeneral), "general|assessment")
		format       = fs.String("format", formatText, "text|json")
		segmentation *string
	)
	fs.Func("segmentation", "auto|native|custom", func(value string) error {
		segmentation = &value
		return nil
	})
	fs.Usage = func() {
		fmt.Fprint(stderr, `Usage: voxkite transcribe <file.wav> [flags]

Transcribes a WAV file (RIFF, PCM16). The file is parsed incrementally and
is never held in memory as a whole.

Flags:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.Usage()
			return exitOK
		}
		return exitUsage
	}
	if len(positional) != 1 {
		fmt.Fprintf(stderr, "voxkite transcribe: exactly one WAV file is needed\n")
		fs.Usage()
		return exitUsage
	}
	if *format != formatText && *format != formatJSON {
		fmt.Fprintf(stderr, "voxkite transcribe: unknown output format %q\n", *format)
		return exitUsage
	}
	requestedMode := speech.Mode(*mode)
	requestedPurpose := speech.Purpose(*purpose)
	if err := speech.ValidatePurposeMode(requestedPurpose, requestedMode); err != nil {
		return reportError(stderr, err)
	}
	if segmentation != nil && *segmentation != "auto" && !speech.Segmentation(*segmentation).Valid() {
		return reportError(stderr, speech.NewError(speech.CodeInvalidArgument,
			"unknown segmentation %q", *segmentation))
	}

	path := positional[0]
	reader, closer, err := openAudio(path)
	if err != nil {
		return reportError(stderr, err)
	}
	defer closer.Close()

	env, err := buildEnvironment(environmentOptions{
		ConfigPath:  *configPath,
		CatalogPath: *catalogPath,
		CacheDir:    *cacheDir,
		ASRProvider: *asrProvider,
		VADProvider: *vadProvider,
	})
	if err != nil {
		return reportError(stderr, err)
	}
	if env.synthetic {
		fmt.Fprintln(stderr,
			"voxkite: the mock providers are in use: the transcript is synthetic, it is not a recognition result")
	}
	if env.catalogErr != nil && !env.synthetic {
		// The mock providers read no file, so they need no catalog.
		return reportError(stderr, env.catalogErr)
	}
	if env.asrProviderErr != nil {
		return reportError(stderr, env.asrProviderErr)
	}
	if env.vadProviderErr != nil {
		return reportError(stderr, env.vadProviderErr)
	}

	if segmentation != nil {
		env.config.VAD.Segmentation = *segmentation
	}
	modelName := firstNonEmpty(*modelID, env.asrModelID)
	runtime, err := newCommandRuntime(env)
	if err != nil {
		return reportError(stderr, err)
	}
	ctx := context.Background()
	if err := runtime.Start(ctx); err != nil {
		return reportError(stderr, errors.Join(err, runtime.Close()))
	}
	defer func() {
		if err := runtime.Close(); err != nil {
			code = reportError(stderr, err)
		}
	}()

	transcript, err := runtime.Transcribe(ctx, speech.TranscribeRequest{
		Model:    modelName,
		Language: *language,
		Mode:     requestedMode,
		Purpose:  requestedPurpose,
		Audio:    reader,
	})
	if err != nil {
		return reportError(stderr, err)
	}

	for _, warning := range transcript.Warnings {
		fmt.Fprintf(stderr, "voxkite: warning: %s\n", warning)
	}
	if *format == formatJSON {
		payload := transcribeOutput{
			SchemaVersion: 1,
			File:          path,
			Model:         modelName,
			Synthetic:     env.synthetic,
			Transcript:    transcript,
		}
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(payload); err != nil {
			return reportError(stderr, err)
		}
		return exitOK
	}
	if transcript.SelectedText == "" {
		fmt.Fprintln(stderr, "voxkite: the transcript is empty: no speech was recognised")
		return exitOK
	}
	fmt.Fprintln(stdout, transcript.SelectedText)
	return exitOK
}

// openAudio opens the audio of a transcription.
//
// The path "-" reads the standard input, which makes the command usable in
// a pipeline.
func openAudio(path string) (io.Reader, io.Closer, error) {
	if path == "-" {
		return os.Stdin, nopCloser{}, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, speech.WrapError(speech.CodeInvalidArgument, err,
			"cannot open the audio file %q", path)
	}
	return file, file, nil
}

// nopCloser closes nothing. It closes the standard input of a transcription
// that reads from it, which must stay open.
type nopCloser struct{}

// Close does nothing.
func (nopCloser) Close() error { return nil }

// splitArgs separates the positional arguments from the flags.
//
// The Go flag package stops at the first positional argument, so
// "transcribe demo.wav --mode raw" would not see the flag. Every flag of
// this command takes a value, so the arguments can be split safely.
func splitArgs(args []string) (positional, flagArgs []string) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			return positional, flagArgs
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flagArgs = append(flagArgs, arg)
			if !strings.Contains(arg, "=") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		positional = append(positional, arg)
	}
	return positional, flagArgs
}
