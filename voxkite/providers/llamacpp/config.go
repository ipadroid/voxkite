package llamacpp

import (
	"strings"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// ConfigPaths holds the local paths the managed mode needs.
//
// The paths are not configuration keys: the runtime directory and the model
// file are resolved from the runtime manager and the model catalog, not from
// the configuration file.
type ConfigPaths struct {
	// RuntimeDir is the directory that holds the llama-server binary.
	RuntimeDir string
	// ModelPath is the path of the GGUF file the managed server loads.
	ModelPath string
}

// OptionsFromConfig builds the options of the rewriter from the text
// cleanup configuration.
//
// The endpoint decides the mode: an empty endpoint selects the managed
// mode, a non-empty endpoint the external mode. The provider name is
// checked, so an unknown provider is refused instead of being silently
// treated as llama.cpp.
func OptionsFromConfig(cfg config.TextCleanupConfig, paths ConfigPaths) (Options, error) {
	if cfg.Provider != ProviderName {
		return Options{}, speech.NewError(speech.CodeInvalidArgument,
			"the text cleanup provider %q is not supported", cfg.Provider)
	}
	opts := Options{
		Endpoint:    strings.TrimSpace(cfg.Endpoint),
		Model:       cfg.Model,
		ModelPath:   paths.ModelPath,
		RuntimeDir:  paths.RuntimeDir,
		Timeout:     cfg.Timeout.Std(),
		Temperature: cfg.Temperature,
		Threads:     cfg.Threads,
		CtxSize:     cfg.CtxSize,
		IdleUnload:  cfg.IdleUnload.Std(),
		APIKeyEnv:   strings.TrimSpace(cfg.APIKeyEnv),
		AllowCloud:  cfg.AllowCloud,
	}
	if opts.Endpoint == "" {
		opts.Mode = ModeManaged
	} else {
		opts.Mode = ModeExternal
	}
	return opts, nil
}
