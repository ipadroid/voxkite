// Command transcribe is the minimal example of the Voxkite SDK.
//
// It shows the four steps every application of the SDK needs:
//
//  1. build the providers and resolve the models,
//  2. build an embedded runtime and start it,
//  3. hand the runtime a WAV stream,
//  4. read the transcript and close the runtime.
//
// The example runs out of the box with the mock providers. Their transcripts
// are synthetic: they are a test double, not a recognition result, and the
// example says so on the standard error. A real application injects the
// sherpa provider and the Silero detection provider instead; the
// --provider flag selects them.
//
// Usage:
//
//	go run ./examples/transcribe --file demo.wav
//	go run ./examples/transcribe --file demo.wav --provider sherpa
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// The identifiers of the mock models. They are not catalog entries: the mock
// providers read no file.
const (
	mockASRModelID = "mock-asr"
	mockVADModelID = "mock-vad"
)

// The exit codes of the example.
const (
	exitOK          = 0
	exitFailure     = 1
	exitUsage       = 2
	exitUnsupported = 3
)

// main runs the example and exits with its code.
func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run transcribes the file the arguments name and returns the exit code.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("transcribe", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		file       = fs.String("file", "", "the WAV file to transcribe")
		provider   = fs.String("provider", "mock", "the providers to use: mock|sherpa")
		modelCache = fs.String("model-cache", "", "the root of the model cache")
		catalog    = fs.String("catalog", "", "the path of the model catalog")
		mode       = fs.String("mode", string(speech.ModeRaw), "raw|fast|smart|rewrite")
		purpose    = fs.String("purpose", string(speech.PurposeGeneral), "general|assessment")
		showAll    = fs.Bool("segments", false, "print every segment, not only the text")
	)
	fs.Usage = func() {
		fmt.Fprint(stderr, `Usage: transcribe --file <demo.wav> [flags]

Flags:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if *file == "" {
		fmt.Fprintln(stderr, "transcribe: --file is needed")
		fs.Usage()
		return exitUsage
	}
	requestedMode := speech.Mode(*mode)
	requestedPurpose := speech.Purpose(*purpose)
	if err := speech.ValidatePurposeMode(requestedPurpose, requestedMode); err != nil {
		reportError(stderr, err)
		return exitUsage
	}

	cfg := config.Default()
	asrProvider, vadProvider, err := buildProviders(*provider, cfg)
	if err != nil {
		reportError(stderr, err)
		return exitCodeFor(err)
	}
	if *provider == "mock" {
		fmt.Fprintln(stderr,
			"transcribe: the mock providers are in use: the transcript is synthetic, it is not a recognition result")
	}

	audio, err := os.Open(*file)
	if err != nil {
		fmt.Fprintf(stderr, "transcribe: cannot open %q: %v\n", *file, err)
		return exitUsage
	}
	defer audio.Close()

	rt, err := embedded.New(embedded.Options{
		Config:     &cfg,
		ASR:        asrProvider,
		VAD:        vadProvider,
		Resolver:   buildResolver(*provider, cfg, firstNonEmpty(*catalog, cfg.Models.Catalog), firstNonEmpty(*modelCache, cacheDir())),
		VADModelID: vadModelID(*provider),
	})
	if err != nil {
		reportError(stderr, err)
		return exitFailure
	}
	ctx := context.Background()
	if err := rt.Start(ctx); err != nil {
		reportError(stderr, err)
		return exitFailure
	}
	defer func() {
		if err := rt.Close(); err != nil {
			fmt.Fprintf(stderr, "transcribe: %s: %s\n", speech.CodeOf(err), err)
		}
	}()

	transcript, err := rt.Transcribe(ctx, speech.TranscribeRequest{
		Model:    asrModelID(*provider, cfg),
		Language: cfg.ASR.Language,
		Mode:     requestedMode,
		Purpose:  requestedPurpose,
		Audio:    audio,
	})
	if err != nil {
		reportError(stderr, err)
		return exitCodeFor(err)
	}

	if *showAll {
		// The offsets of the segments are sample offsets on the timeline of
		// the session, not word level timestamps.
		for _, segment := range transcript.Segments {
			fmt.Fprintf(stdout, "[%d] %d..%d %s\n",
				segment.SegmentID, segment.StartSample, segment.EndSample, segment.Text)
		}
	}
	fmt.Fprintln(stdout, transcript.SelectedText)
	return exitOK
}

// buildProviders builds the providers of the example.
//
// The mock providers are a test double; the sherpa providers need the native
// runtime, which is only present in a build with the "native" tag. A build
// without the tag has the stub of the same providers, and the stub refuses
// every load with UNSUPPORTED.
func buildProviders(kind string, cfg config.Config) (asr.ASRProvider, vad.VADProvider, error) {
	switch kind {
	case "mock":
		return mock.NewASRProvider(mock.ASROptions{
			Capabilities: speech.ModelCapabilities{
				ID:        mockASRModelID,
				Task:      "asr",
				Streaming: speech.StreamingOffline,
			},
		}), mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}), nil
	case "sherpa":
		return sherpa.NewProvider(sherpa.Options{
			NumThreads: cfg.ASR.Threads,
			Language:   cfg.ASR.Language,
			ITN:        cfg.ASR.ITN,
			Device:     cfg.ASR.Device,
		}), sherpaDetector(cfg), nil
	default:
		return nil, nil, speech.NewError(speech.CodeInvalidArgument,
			"unknown provider %q, use mock or sherpa", kind)
	}
}

// sherpaDetector returns the Silero detection provider of the sherpa runtime.
//
// The provider loads the Silero VAD model. A build without the "native" tag
// has the stub of the same provider: the stub refuses every load with
// UNSUPPORTED, so the example never pretends to detect speech.
func sherpaDetector(cfg config.Config) vad.VADProvider {
	return sherpa.NewVADProvider(sherpaVADOptions(cfg))
}

// sherpaVADOptions maps the VAD section of the configuration onto the options
// of the sherpa detection provider.
//
// The thread count and the longest segment come from the configuration. The
// device is not configurable for the detection in v1: the provider only
// supports the CPU, and it takes the empty device for it.
func sherpaVADOptions(cfg config.Config) sherpa.VADOptions {
	return sherpa.VADOptions{
		NumThreads:        cfg.VAD.Threads,
		MaxSegmentSeconds: maxSegmentSeconds(cfg.VAD.MaxSegment),
	}
}

// maxSegmentSeconds converts the longest segment of the configuration into the
// whole seconds of the option of the provider.
//
// The option counts seconds, so a segment that is not a whole number of
// seconds is rounded up: the limit of the provider is never shorter than the
// one the configuration asks for. A value of zero leaves the choice to the
// provider, which takes its own default.
func maxSegmentSeconds(maxSegment config.Duration) int {
	if maxSegment <= 0 {
		return 0
	}
	return int(math.Ceil(maxSegment.Std().Seconds()))
}

// buildResolver builds the resolver of the models.
//
// The mock providers read no file, so they get a fixed table. The sherpa
// provider gets the catalog resolver, which applies the license and the
// verification gate of the catalog before a model is used.
func buildResolver(kind string, cfg config.Config, catalogPath, cacheDir string) embedded.ModelResolver {
	if kind == "mock" {
		return embedded.StaticResolver{Specs: map[string]speech.ModelSpec{
			mockASRModelID: {ID: mockASRModelID, Version: "v1", Path: "mock"},
			mockVADModelID: {ID: mockVADModelID, Version: "v1", Path: "mock"},
		}}
	}
	catalog, err := model.Load(catalogPath)
	if err != nil {
		catalog = nil
	}
	store, err := model.NewStore(model.StoreOptions{Root: cacheDir})
	if err != nil {
		store = nil
	}
	return embedded.CatalogResolver{
		Catalog: catalog,
		Store:   store,
		Policy:  model.Policy{AllowUnverified: cfg.Models.AllowUnverified},
	}
}

// asrModelID returns the identifier of the recognition model.
func asrModelID(kind string, cfg config.Config) string {
	if kind == "mock" {
		return mockASRModelID
	}
	return cfg.ASR.Model
}

// vadModelID returns the identifier of the detection model.
func vadModelID(kind string) string {
	if kind == "mock" {
		return mockVADModelID
	}
	return "silero-vad"
}

// firstNonEmpty returns the first value that is not empty.
func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// reportError writes an error to the standard error.
func reportError(stderr io.Writer, err error) {
	var typed *speech.Error
	if errors.As(err, &typed) {
		fmt.Fprintf(stderr, "transcribe: %s: %s\n", typed.Code, typed.Message)
		return
	}
	fmt.Fprintf(stderr, "transcribe: %s: %v\n", speech.CodeOf(err), err)
}

// exitCodeFor maps an error to the exit code of the example.
func exitCodeFor(err error) int {
	switch speech.CodeOf(err) {
	case speech.CodeInvalidArgument, speech.CodeAssessmentPolicy:
		return exitUsage
	case speech.CodeUnsupported:
		return exitUnsupported
	default:
		return exitFailure
	}
}

// cacheDir returns the root of the model cache of the machine.
func cacheDir() string {
	if dir := os.Getenv("VOXKITE_MODEL_CACHE"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), "voxkite-models")
	}
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "Caches", "voxkite", "models")
	}
	return filepath.Join(home, ".cache", "voxkite", "models")
}
