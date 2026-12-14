package main

import (
	"errors"
	"flag"
	"io"
	"path/filepath"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// The names of the providers of the worker.
//
// The names are the ones of the configuration of the runtime, so the worker
// and the command-line interface select the same provider for the same
// configuration.
const (
	providerMock   = "mock"
	providerSherpa = "sherpa"
	providerSilero = "silero"
)

// The sentinels of the two command lines that do not serve a connection.
var (
	// errVersionRequested reports that the version was asked for.
	errVersionRequested = errors.New("voxkite-worker: the version was requested")
	// errHelpRequested reports that the usage was asked for.
	errHelpRequested = errors.New("voxkite-worker: the usage was requested")
)

// options configures the worker.
type options struct {
	// Mock selects the mock providers. The switch is explicit: the worker
	// never uses a mock provider unless the operator asked for it.
	Mock bool
	// ConfigPath is the path of the YAML configuration. An empty value
	// selects the defaults of the runtime.
	ConfigPath string
	// CatalogPath is the path of the model catalog. An empty value selects
	// the path of the configuration.
	CatalogPath string
	// CacheDir is the root of the model store. An empty value selects the
	// cache directory of the machine.
	CacheDir string
	// ASRProvider is the name of the recognition provider. An empty value
	// selects the provider of the configuration.
	ASRProvider string
	// VADProvider is the name of the detection provider. An empty value
	// selects the provider of the configuration.
	VADProvider string
	// TTSProvider 指定语音合成 provider 名称，空值时使用配置中的默认值。
	TTSProvider string
	// ModelID is the identifier of the recognition model. An empty value
	// selects the model of the configuration.
	ModelID string
	// VADModelID is the identifier of the detection model. An empty value
	// selects the model of the runtime.
	VADModelID string
}

// flagValues holds the raw values of the command line.
//
// The flags are kept apart from the options, because the worker has to know
// whether a provider was named on the command line: a mock provider is only
// used when the operator asked for it explicitly.
type flagValues struct {
	mock        bool
	configPath  string
	catalogPath string
	cacheDir    string
	asrProvider string
	vadProvider string
	ttsProvider string
	modelID     string
	vadModelID  string
	version     bool
	help        bool
}

// newFlagSet builds the flag set of the worker.
//
// The errors of the flag package are written to stderr, because the standard
// output carries the frames of the protocol.
func newFlagSet(stderr io.Writer, v *flagValues) *flag.FlagSet {
	fs := flag.NewFlagSet("voxkite-worker", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.BoolVar(&v.mock, "mock", false,
		"use the mock providers: the transcripts are synthetic, not recognition results")
	fs.StringVar(&v.configPath, "config", "",
		"read the configuration from a YAML file")
	fs.StringVar(&v.catalogPath, "catalog", "",
		"the path of the model catalog")
	fs.StringVar(&v.cacheDir, "model-cache", "",
		"the root of the model cache")
	fs.StringVar(&v.asrProvider, "asr-provider", "",
		"the recognition provider: sherpa|mock")
	fs.StringVar(&v.vadProvider, "vad-provider", "",
		"the detection provider: silero|mock")
	fs.StringVar(&v.ttsProvider, "tts-provider", "",
		"the synthesis provider: sherpa|mock")
	fs.StringVar(&v.modelID, "model", "",
		"the identifier of the recognition model")
	fs.StringVar(&v.vadModelID, "vad-model", "",
		"the identifier of the detection model")
	fs.BoolVar(&v.version, "version", false,
		"print the version and leave")
	fs.BoolVar(&v.help, "help", false,
		"print the usage and leave")
	return fs
}

// parseOptions parses the command line of the worker.
//
// The two command lines that do not serve a connection are reported with the
// sentinels errVersionRequested and errHelpRequested. Every other problem is
// a usage error.
func parseOptions(args []string, stderr io.Writer) (options, error) {
	var values flagValues
	fs := newFlagSet(stderr, &values)
	fs.Usage = func() { usage(stderr) }
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return options{}, errHelpRequested
		}
		// The flag package already wrote the reason to stderr.
		return options{}, speech.NewError(speech.CodeInvalidArgument,
			"the command line is not valid")
	}
	if fs.NArg() > 0 {
		return options{}, speech.NewError(speech.CodeInvalidArgument,
			"the worker takes no argument, got %q", fs.Arg(0))
	}
	if values.help {
		return options{}, errHelpRequested
	}
	if values.version {
		return options{}, errVersionRequested
	}
	if values.mock {
		if values.asrProvider != "" && values.asrProvider != providerMock {
			return options{}, speech.NewError(speech.CodeInvalidArgument,
				"the mock switch and the recognition provider %q contradict each other",
				values.asrProvider)
		}
		if values.vadProvider != "" && values.vadProvider != providerMock {
			return options{}, speech.NewError(speech.CodeInvalidArgument,
				"the mock switch and the detection provider %q contradict each other",
				values.vadProvider)
		}
		if values.ttsProvider != "" && values.ttsProvider != providerMock {
			return options{}, speech.NewError(speech.CodeInvalidArgument,
				"the mock switch and the synthesis provider %q contradict each other",
				values.ttsProvider)
		}
	}

	opts := options{
		Mock:        values.mock,
		ConfigPath:  values.configPath,
		CatalogPath: values.catalogPath,
		CacheDir:    values.cacheDir,
		ASRProvider: values.asrProvider,
		VADProvider: values.vadProvider,
		TTSProvider: values.ttsProvider,
		ModelID:     values.modelID,
		VADModelID:  values.vadModelID,
	}
	if err := opts.validate(); err != nil {
		return options{}, err
	}
	return opts, nil
}

// validate checks the paths and the identifiers of the options.
//
// The worker never accepts an arbitrary path: the catalog, the cache and the
// identifiers of the models come from the configuration or from the
// environment of the process, so a path that walks out of its directory is
// refused before anything is read.
func (o options) validate() error {
	if err := validatePath("the catalog", o.CatalogPath); err != nil {
		return err
	}
	if err := validatePath("the model cache", o.CacheDir); err != nil {
		return err
	}
	if err := validateIdentifier("the recognition model", o.ModelID); err != nil {
		return err
	}
	return validateIdentifier("the detection model", o.VADModelID)
}

// validatePath refuses a path that walks out of its directory.
//
// The path of the catalog and the path of the model cache are read from the
// configuration or from the environment of the process. A path with a ".."
// element is refused, so a value of the environment cannot make the worker
// read a file outside of the directory the operator named.
func validatePath(what, path string) error {
	if path == "" {
		return nil
	}
	for _, element := range strings.Split(filepath.ToSlash(path), "/") {
		if element == ".." {
			return speech.NewError(speech.CodeInvalidArgument,
				"%s must not walk out of its directory", what)
		}
	}
	return nil
}

// validateIdentifier refuses an identifier that is not a single path element.
//
// The identifier of a model names one entry of the catalog or one entry of
// the mock table. An identifier with a separator or with a ".." element could
// name a file outside of the store of the models.
func validateIdentifier(what, id string) error {
	if id == "" {
		return nil
	}
	if strings.ContainsAny(id, `/\`) || id == ".." || id == "." {
		return speech.NewError(speech.CodeInvalidArgument,
			"%s must be a single name, got %q", what, id)
	}
	return nil
}

// printFlags prints the flags of the worker.
func printFlags(w io.Writer) {
	var values flagValues
	fs := newFlagSet(w, &values)
	fs.PrintDefaults()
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
