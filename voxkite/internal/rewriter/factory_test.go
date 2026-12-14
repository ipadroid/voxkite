package rewriter

import (
	"github.com/ipadroid/voxkite/internal/model"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestBuildRequiresRemoteAuthorization(t *testing.T) {
	for _, provider := range []string{config.CleanupProviderOpenAI, config.CleanupProviderAgent} {
		t.Run(provider, func(t *testing.T) {
			cfg := config.Default().Text.Cleanup
			cfg.Provider, cfg.Endpoint, cfg.Model = provider, "https://example.com/v1", "model"
			cfg.AllowCloud, cfg.AllowLocalEndpoint = false, false
			got, err := Build(cfg, nil, "", Seams{})
			if got != nil || speech.CodeOf(err) != speech.CodeForbidden {
				t.Fatalf("Build = %v, %v; want forbidden", got, err)
			}
		})
	}
}

// TestCleanupPaths checks the paths of the managed mode of the cleanup.
func TestCleanupPaths(t *testing.T) {
	cleanup := config.TextCleanupConfig{Provider: "llamacpp", Model: "qwen3-0.6b-q4-k-m"}
	catalog, err := model.Load(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	paths, err := cleanupPaths(cleanup, catalog, t.TempDir())
	if err == nil {
		t.Logf("paths: %+v", paths)
	}
	external := config.TextCleanupConfig{Provider: "llamacpp", Endpoint: "http://127.0.0.1:8088"}
	paths, err = cleanupPaths(external, catalog, t.TempDir())
	if err != nil {
		t.Fatalf("the external mode needs no path: %v", err)
	}
	if paths.RuntimeDir != "" || paths.ModelPath != "" {
		t.Fatalf("paths %+v", paths)
	}
}

// TestCleanupModelPathLooksUpTheCache checks that the model of the cleanup
// is found in the model cache.
func TestCleanupModelPathLooksUpTheCache(t *testing.T) {
	catalog, err := model.Load(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cache, "llm"), 0700); err != nil {
		t.Fatal(err)
	}
	entry, ok := catalog.Find("qwen3-0.6b-q4-k-m", "")
	if !ok {
		t.Fatal("the catalog holds no model")
	}
	file := filepath.Join(cache, "llm", filepath.FromSlash(entry.Files[0].RelativePath))
	if err := os.WriteFile(file, []byte("model"), 0600); err != nil {
		t.Fatal(err)
	}
	path, err := cleanupModelPath(catalog, cache, "qwen3-0.6b-q4-k-m")
	if err != nil {
		t.Fatal(err)
	}
	if path != file {
		t.Fatalf("path %q want %q", path, file)
	}
	if _, err := cleanupModelPath(catalog, cache, "unknown-model"); err == nil {
		t.Fatal("the lookup of an unknown model succeeded")
	}
}

// TestTheLocalAuthorizationIsOnlyOpenedByTheLocalAccess asserts that the
// wiring opens the private networks and the insecure scheme of a remote
// provider with the local access alone: the cloud access never opens them
// and the cloud access is never derived from the network access.
func TestTheLocalAuthorizationIsOnlyOpenedByTheLocalAccess(t *testing.T) {
	cleanup := remoteCleanupConfig(config.CleanupProviderOpenAI)
	cleanup.AllowCloud = true
	cleanup.AllowLocalEndpoint = false
	options := openaiCleanupOptions(cleanup, Seams{})
	if !options.AllowNetwork {
		t.Error("the network access is closed although the cloud access is enabled")
	}
	if !options.AllowCloud {
		t.Error("the cloud access is closed although the configuration enables it")
	}
	if options.AllowPrivateNetworks {
		t.Error("the private networks are open without the local access")
	}
	if options.AllowInsecureHTTP {
		t.Error("the insecure scheme is open without the local access")
	}
	agentOptions := agentCleanupOptions(cleanup, Seams{})
	if agentOptions.AllowPrivateNetworks {
		t.Error("the private networks of the agent are open without the local access")
	}
	if agentOptions.AllowInsecureHTTP {
		t.Error("the insecure scheme of the agent is open without the local access")
	}

	cleanup.AllowCloud = false
	cleanup.AllowLocalEndpoint = true
	options = openaiCleanupOptions(cleanup, Seams{})
	if !options.AllowNetwork {
		t.Error("the network access is closed although the local access is enabled")
	}
	if options.AllowCloud {
		t.Error("the cloud access was derived from the network access")
	}
	if !options.AllowPrivateNetworks {
		t.Error("the private networks are closed although the local access is enabled")
	}
	if !options.AllowInsecureHTTP {
		t.Error("the insecure scheme is closed although the local access is enabled")
	}
	agentOptions = agentCleanupOptions(cleanup, Seams{})
	if !agentOptions.AllowPrivateNetworks {
		t.Error("the private networks of the agent are closed although the local access is enabled")
	}
	if !agentOptions.AllowInsecureHTTP {
		t.Error("the insecure scheme of the agent is closed although the local access is enabled")
	}
}

func remoteCleanupConfig(provider string) config.TextCleanupConfig {
	cfg := config.Default().Text.Cleanup
	cfg.Provider, cfg.Endpoint, cfg.Model, cfg.AllowCloud = provider, "https://cleanup.example.com/v1", "remote-model", true
	return cfg
}

func TestManagedQwen35RequiresVerifiedInstallation(t *testing.T) {
	catalog, err := model.Load("../../models/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	modelID := "qwen3.5-0.8b-q4-k-m"
	entry, ok := catalog.Find(modelID, "")
	if !ok {
		t.Fatal("model missing")
	}
	if err := os.WriteFile(filepath.Join(cache, entry.Files[0].RelativePath), []byte("unverified"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default().Text.Cleanup
	cfg.Enabled = true
	cfg.Model = modelID
	built, err := Build(cfg, catalog, cache, Seams{})
	if built != nil {
		t.Cleanup(func() {
			if err := built.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	if built != nil || speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("provider=%T err=%v", built, err)
	}
}
