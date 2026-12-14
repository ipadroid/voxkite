package rewriter

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/agent"
	"github.com/ipadroid/voxkite/providers/llamacpp"
	"github.com/ipadroid/voxkite/providers/openai"
)

// Rewriter is owned by its caller and must be closed.
type Rewriter interface {
	rewrite.Rewriter
	Close() error
}

// Seams provides optional offline transport and name resolution injection.
type Seams struct {
	Transport http.RoundTripper
	Resolver  openai.IPResolver
	// WorkerPath selects an independent local owner for managed llama.cpp.
	WorkerPath string
}

// Build constructs the configured provider without falling back to another provider.
func Build(cleanup config.TextCleanupConfig, catalog *model.Catalog, cacheDir string, seams Seams) (Rewriter, error) {
	switch cleanup.Provider {
	case config.CleanupProviderOpenAI, config.CleanupProviderAgent:
		return remoteCleanupRewriter(cleanup, seams)
	default:
		return llamacppCleanupRewriter(cleanup, catalog, cacheDir, seams.WorkerPath)
	}
}

// llamacppCleanupRewriter builds the rewriter of the managed llama.cpp
// server.
//
// The managed mode starts and stops the server itself; the external mode
// talks to a server that already runs and needs neither the runtime nor
// the model.
func llamacppCleanupRewriter(cleanup config.TextCleanupConfig, catalog *model.Catalog, cacheDir, workerPath string) (Rewriter, error) {
	if cleanup.Endpoint == "" && cleanup.Model == qwen35ModelID {
		return pinnedQwen35Rewriter(cleanup, catalog, cacheDir, workerPath)
	}
	paths, err := cleanupPaths(cleanup, catalog, cacheDir)
	if err != nil {
		return nil, err
	}
	options, err := llamacpp.OptionsFromConfig(cleanup, paths)
	if err != nil {
		return nil, err
	}
	options.WorkerPath = workerPath
	return llamacpp.New(options)
}

// remoteCleanupRewriter builds the rewriter of a remote cleanup provider.
//
// The remote providers are the openai compatible service and the agent
// endpoint that the user selected. Both send the transcript to another
// host, so the operator must have authorized the destination:
//
//   - The cloud access needs text.cleanup.allow_cloud. Without it the
//     provider is not built at all: the endpoint answers 503 UNAVAILABLE
//     and the server keeps running.
//   - The local access needs text.cleanup.allow_local_endpoint. It is the
//     opt-in of a service the operator runs on the device itself or in the
//     local network: it opens the private networks and the insecure scheme
//     of the provider, so the data never leaves the device. The endpoint
//     must then be a local destination: a destination that leaves the
//     device is refused before the provider is built, so the local access
//     never carries a transcript to the internet.
//
// The key of the service is never part of the configuration: the provider
// reads it from the environment variable that text.cleanup.api_key_env
// names, and it never appears in a log, a warning or an error.
func remoteCleanupRewriter(cleanup config.TextCleanupConfig, seams Seams) (Rewriter, error) {
	endpoint := strings.TrimSpace(cleanup.Endpoint)
	if endpoint == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"the endpoint of the cleanup service must not be empty")
	}
	model := strings.TrimSpace(cleanup.Model)
	if model == "" {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"the model of the cleanup service must not be empty")
	}
	local := cleanup.AllowLocalEndpoint
	cloud := cleanup.AllowCloud
	if !local && !cloud {
		return nil, speech.NewError(speech.CodeForbidden,
			"the remote cleanup needs text.cleanup.allow_cloud or text.cleanup.allow_local_endpoint")
	}
	if cleanup.Provider == config.CleanupProviderAgent && len(cleanup.AllowedHosts) == 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"the agent must name at least one allowed host")
	}
	if !cloud {
		// Only the local access is authorized: the endpoint must be a
		// local destination. A destination that cannot be shown to be
		// local is refused as well, because the operator never
		// authorized a destination that leaves the device.
		ctx, cancel := context.WithTimeout(context.Background(), remoteCleanupScopeTimeout)
		defer cancel()
		scope, err := openai.EndpointScope(ctx, endpoint, seams.Resolver)
		if err != nil {
			return nil, speech.WrapError(speech.CodeForbidden, err,
				"the endpoint of the cleanup service cannot be resolved, the local access cannot be used for it")
		}
		if scope != openai.ScopeLocal {
			return nil, speech.NewError(speech.CodeForbidden,
				"the endpoint of the cleanup service is not a local endpoint and text.cleanup.allow_cloud is not enabled")
		}
	}
	switch cleanup.Provider {
	case config.CleanupProviderAgent:
		return agent.New(agentCleanupOptions(cleanup, seams))
	default:
		return openai.New(openaiCleanupOptions(cleanup, seams))
	}
}

// remoteCleanupScopeTimeout bounds the resolution of the name of the
// endpoint when the wiring checks the scope of the destination.
const remoteCleanupScopeTimeout = 5 * time.Second

// openaiCleanupOptions builds the options of the openai compatible
// provider of the configuration.
//
// The mapping of the authorizations is the frozen one: the network access
// is opened by the local access or by the cloud access, the private
// networks and the insecure scheme are opened by the local access alone,
// and the cloud access is never derived from the network access.
func openaiCleanupOptions(cleanup config.TextCleanupConfig, seams Seams) openai.Options {
	local := cleanup.AllowLocalEndpoint
	cloud := cleanup.AllowCloud
	return openai.Options{
		Endpoint:             strings.TrimSpace(cleanup.Endpoint),
		Model:                strings.TrimSpace(cleanup.Model),
		APIKeyEnv:            strings.TrimSpace(cleanup.APIKeyEnv),
		AllowNetwork:         local || cloud,
		AllowCloud:           cloud,
		AllowPrivateNetworks: local,
		AllowInsecureHTTP:    local,
		AllowedHosts:         cleanup.AllowedHosts,
		AllowedPorts:         cleanup.AllowedPorts,
		Timeout:              cleanup.Timeout.Std(),
		Temperature:          cleanup.Temperature,
		Resolver:             seams.Resolver,
		Transport:            seams.Transport,
	}
}

// agentCleanupOptions builds the options of the agent provider of the
// configuration.
//
// The mapping of the authorizations is the one of the openai compatible
// provider. The agent always names its port: an empty list of the
// configuration means the port 443.
func agentCleanupOptions(cleanup config.TextCleanupConfig, seams Seams) agent.Options {
	local := cleanup.AllowLocalEndpoint
	cloud := cleanup.AllowCloud
	ports := cleanup.AllowedPorts
	if len(ports) == 0 {
		ports = []int{openai.DefaultPort}
	}
	return agent.Options{
		Endpoint:             strings.TrimSpace(cleanup.Endpoint),
		Model:                strings.TrimSpace(cleanup.Model),
		APIKeyEnv:            strings.TrimSpace(cleanup.APIKeyEnv),
		AllowNetwork:         local || cloud,
		AllowCloud:           cloud,
		AllowPrivateNetworks: local,
		AllowInsecureHTTP:    local,
		AllowedHosts:         cleanup.AllowedHosts,
		AllowedPorts:         ports,
		Timeout:              cleanup.Timeout.Std(),
		Temperature:          cleanup.Temperature,
		Resolver:             seams.Resolver,
		Transport:            seams.Transport,
	}
}

// cleanupPaths resolves the paths the managed mode of the cleanup needs.
//
// The external mode does not need a path, so the paths stay empty when the
// configuration names an endpoint.
func cleanupPaths(cleanup config.TextCleanupConfig, catalog *model.Catalog, cacheDir string) (llamacpp.ConfigPaths, error) {
	if cleanup.Endpoint != "" {
		return llamacpp.ConfigPaths{}, nil
	}
	runtimeDir, err := cleanupRuntimeDir()
	if err != nil {
		return llamacpp.ConfigPaths{}, err
	}
	modelPath, err := cleanupModelPath(catalog, cacheDir, cleanup.Model)
	if err != nil {
		return llamacpp.ConfigPaths{}, err
	}
	return llamacpp.ConfigPaths{RuntimeDir: runtimeDir, ModelPath: modelPath}, nil
}

// cleanupRuntimeDir returns the directory of the installed llama.cpp
// runtime.
//
// The directory is the one that holds the server entrypoint: the layout of
// the runtime manager is <root>/<build>/llama-<build>/llama-server. The
// entrypoint decides whether a directory really holds the runtime, so a
// stale manifest cannot point at a directory without the server.
func cleanupRuntimeDir() (string, error) {
	installer, err := llmruntime.NewInstaller(llmruntime.InstallerOptions{})
	if err != nil {
		return "", fmt.Errorf("the runtime manager is not available: %w", err)
	}
	root := installer.Root()
	build, err := llmruntime.ReadCurrent(root)
	if err != nil {
		return "", fmt.Errorf("the build of the runtime cannot be read: %w", err)
	}
	if build == "" {
		build = llmruntime.Build
	}
	candidates, err := filepath.Glob(filepath.Join(root, build, "*", llmruntime.ServerEntrypoint))
	if err != nil {
		return "", fmt.Errorf("the runtime directory cannot be read: %w", err)
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		return filepath.Dir(candidate), nil
	}
	return "", fmt.Errorf("the llama.cpp runtime is not installed")
}

// cleanupModelPath returns the file of the cleanup model.
//
// The model is looked up in the model cache.
func cleanupModelPath(catalog *model.Catalog, cacheDir, modelID string) (string, error) {
	if catalog == nil {
		return "", fmt.Errorf("the model catalog is not available")
	}
	entry, ok := catalog.Find(modelID, "")
	if !ok {
		return "", fmt.Errorf("the model %q is not in the catalog", modelID)
	}
	if len(entry.Files) == 0 {
		return "", fmt.Errorf("the model %q holds no file", modelID)
	}
	relative := filepath.FromSlash(entry.Files[0].RelativePath)
	candidates := []string{
		filepath.Join(cacheDir, entry.ID, entry.Version, relative),
		filepath.Join(cacheDir, "llm", relative),
		filepath.Join(cacheDir, relative),
	}
	for _, candidate := range candidates {
		info, err := os.Stat(candidate)
		if err != nil || info.IsDir() {
			continue
		}
		return candidate, nil
	}
	return "", fmt.Errorf("the model %q is not in the model cache", modelID)
}
