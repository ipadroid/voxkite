//go:build native

package llmruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestTheRealRuntimeIsDownloadedAndInstalled downloads the pinned release
// asset, verifies it and installs it into a temporary root.
//
// The test needs the network. It is part of the native acceptance, because
// the default test suite must never reach the network.
func TestTheRealRuntimeIsDownloadedAndInstalled(t *testing.T) {
	root := t.TempDir()
	installer, err := NewInstaller(InstallerOptions{
		Root:    root,
		Timeout: 10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("cannot create the installer: %v", err)
	}
	start := time.Now()
	manifest, err := installer.Install(context.Background())
	if err != nil {
		t.Fatalf("cannot install the real runtime: %v", err)
	}
	t.Logf("installed the real runtime in %s", time.Since(start))
	t.Logf("manifest: build=%s commit=%s size=%d sha256=%s", manifest.Build, manifest.Commit, manifest.Size, manifest.SHA256)
	if manifest.Size != 12805948 {
		t.Fatalf("the manifest holds the size %d, want 12805948", manifest.Size)
	}
	if manifest.SHA256 != "23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b" {
		t.Fatalf("the manifest holds the digest %q", manifest.SHA256)
	}
	if !manifest.Verified.Size || !manifest.Verified.SHA256 || !manifest.Verified.Entrypoints {
		t.Fatalf("the manifest holds the verification %+v", manifest.Verified)
	}

	payload := filepath.Join(root, Build, "llama-"+Build)
	for _, name := range []string{ServerEntrypoint, CLIEntrypoint, "libllama.dylib", "libggml.dylib"} {
		if _, err := os.Stat(filepath.Join(payload, name)); err != nil {
			t.Fatalf("the installed runtime does not hold %s: %v", name, err)
		}
	}
	link, err := os.Readlink(filepath.Join(payload, "libllama.dylib"))
	if err != nil {
		t.Fatalf("the installed runtime does not hold the symbolic link: %v", err)
	}
	t.Logf("the symbolic link of the installed runtime points at %q", link)

	stored, err := ReadManifest(filepath.Join(root, Build))
	if err != nil {
		t.Fatalf("cannot read the installed manifest: %v", err)
	}
	if stored.InstallDir != manifest.InstallDir {
		t.Fatalf("the stored manifest holds the install dir %q, want %q", stored.InstallDir, manifest.InstallDir)
	}
}
