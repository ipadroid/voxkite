//go:build native

package llmruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestTheInstalledRuntimeIsReadBackAndServesTheRealModel installs the real
// runtime into a temporary root, reads the installed manifest back and
// starts the managed supervisor with the install dir of that manifest.
//
// The test needs the network and the local model. It is part of the native
// acceptance.
func TestTheInstalledRuntimeIsReadBackAndServesTheRealModel(t *testing.T) {
	modelPath := nativeModelPath()
	if modelPath == "" {
		t.Skip("the test model is not installed, the native acceptance is skipped")
	}

	root := t.TempDir()
	installer, err := NewInstaller(InstallerOptions{
		Root:    root,
		Timeout: 10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("cannot create the installer: %v", err)
	}
	installed, err := installer.Install(context.Background())
	if err != nil {
		t.Fatalf("cannot install the real runtime: %v", err)
	}
	t.Logf("installed the real runtime into %s", root)

	// The manifest of the installer is read back through the reader.
	stored, err := ReadManifest(filepath.Join(root, Build))
	if err != nil {
		t.Fatalf("cannot read the installed manifest: %v", err)
	}
	if stored.Build != installed.Build {
		t.Fatalf("the stored manifest holds the build %q, want %q", stored.Build, installed.Build)
	}
	if stored.Build != Build {
		t.Fatalf("the stored manifest holds the build %q, want %q", stored.Build, Build)
	}
	if !filepath.IsAbs(stored.InstallDir) {
		t.Fatalf("the stored manifest holds the relative install dir %q", stored.InstallDir)
	}
	if stored.InstallDir != installed.InstallDir {
		t.Fatalf("the stored manifest holds the install dir %q, want %q", stored.InstallDir, installed.InstallDir)
	}
	entrypoint := filepath.Join(stored.InstallDir, ServerEntrypoint)
	if _, err := os.Stat(entrypoint); err != nil {
		t.Fatalf("the install dir %q holds no %s: %v", stored.InstallDir, ServerEntrypoint, err)
	}
	t.Logf("the manifest reads back the install dir %q", stored.InstallDir)

	// The managed server is started with the install dir of the manifest.
	logPath := filepath.Join(t.TempDir(), "llama-server.log")
	supervisor, err := NewSupervisor(SupervisorOptions{
		InstallDir: stored.InstallDir,
		ModelPath:  modelPath,
		Port:       18100,
		IdleUnload: 30 * time.Second,
		LogFile:    logPath,
	})
	if err != nil {
		t.Fatalf("cannot create the supervisor: %v", err)
	}
	defer func() {
		if err := supervisor.Close(); err != nil {
			t.Errorf("cannot close the supervisor: %v", err)
		}
	}()

	endpoint, err := supervisor.Acquire(context.Background())
	if err != nil {
		t.Fatalf("cannot start the managed llama-server: %v", err)
	}
	client := newNativeClient()

	health := fetchJSON(t, client, "GET", endpoint.BaseURL+"/health", endpoint.APIKey, nil)
	if !strings.Contains(health, "ok") {
		t.Fatalf("the health endpoint holds %q", health)
	}

	body, err := json.Marshal(nativeChatRequest{
		Model:     "local",
		MaxTokens: 32,
		Messages: []nativeChatMessage{
			{Role: "user", Content: "把「明天早上九点开会」改写成正式书面语，只输出改写结果。"},
		},
	})
	if err != nil {
		t.Fatalf("cannot encode the chat request: %v", err)
	}
	raw := fetchJSON(t, client, "POST", endpoint.BaseURL+"/v1/chat/completions", endpoint.APIKey, body)
	t.Logf("chat completion: %s", truncate(raw, 400))

	var response nativeChatResponse
	if err := json.Unmarshal([]byte(raw), &response); err != nil {
		t.Fatalf("cannot decode the chat response: %v", err)
	}
	if len(response.Choices) == 0 {
		t.Fatalf("the chat response holds no choice: %s", truncate(raw, 400))
	}
	if response.Choices[0].Message.Content == "" {
		t.Fatal("the chat response holds no content")
	}
	if err := supervisor.Release(); err != nil {
		t.Fatalf("cannot release the request: %v", err)
	}
	t.Log("the managed server answered a real chat request with the install dir of the manifest")
}
