package llmruntime

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestTheRuntimeManifestIsWrittenAndRead(t *testing.T) {
	dir := t.TempDir()
	want := RuntimeManifest{
		Name:        "llama.cpp",
		Version:     "1.1.1-dev",
		Build:       "b13051",
		Commit:      "fd214da4e",
		OS:          "darwin",
		Arch:        "amd64",
		Asset:       "llama-b13051-bin-macos-x64.tar.gz",
		URL:         ReleaseURL + "llama-b13051-bin-macos-x64.tar.gz",
		Size:        12805948,
		SHA256:      "23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b",
		InstallDir:  filepath.Join(dir, "llama-b13051"),
		Entrypoints: []string{ServerEntrypoint, CLIEntrypoint},
		RPath:       "@loader_path",
		CodeSign:    "unsigned",
		Verified: Verification{
			Size:        true,
			SHA256:      true,
			Entrypoints: true,
			Notes:       "measured",
		},
	}
	if err := WriteManifest(dir, want); err != nil {
		t.Fatalf("cannot write the runtime manifest: %v", err)
	}
	got, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	if got.Build != want.Build || got.Commit != want.Commit || got.Asset != want.Asset {
		t.Fatalf("the manifest holds %+v, want %+v", got, want)
	}
	if got.Size != want.Size || got.SHA256 != want.SHA256 || got.URL != want.URL {
		t.Fatalf("the manifest holds %+v, want %+v", got, want)
	}
	if got.InstallDir != want.InstallDir {
		t.Fatalf("the manifest holds the install dir %q, want %q", got.InstallDir, want.InstallDir)
	}
	if len(got.Entrypoints) != 2 || got.Entrypoints[0] != ServerEntrypoint || got.Entrypoints[1] != CLIEntrypoint {
		t.Fatalf("the manifest holds the entrypoints %v", got.Entrypoints)
	}
	if got.RPath != "@loader_path" || got.CodeSign != "unsigned" {
		t.Fatalf("the manifest holds the rpath %q and the codesign %q", got.RPath, got.CodeSign)
	}
	if !got.Verified.Size || !got.Verified.SHA256 || !got.Verified.Entrypoints {
		t.Fatalf("the manifest holds the verification %+v", got.Verified)
	}
}

func TestTheRuntimeManifestOfAMissingDirectoryIsReported(t *testing.T) {
	_, err := ReadManifest(filepath.Join(t.TempDir(), "absent"))
	if err == nil {
		t.Fatal("a missing runtime manifest was read")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the error of a missing runtime manifest is %v", err)
	}
}

func TestTheCurrentPointerIsWrittenAtomically(t *testing.T) {
	root := t.TempDir()
	if err := WriteCurrent(root, "b13051"); err != nil {
		t.Fatalf("cannot write the current pointer: %v", err)
	}
	build, err := ReadCurrent(root)
	if err != nil {
		t.Fatalf("cannot read the current pointer: %v", err)
	}
	if build != "b13051" {
		t.Fatalf("the current pointer holds %q, want b13051", build)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("cannot read the runtime root: %v", err)
	}
	for _, entry := range entries {
		if entry.Name() != CurrentFile {
			t.Fatalf("the runtime root holds the leftover file %q", entry.Name())
		}
	}
}

func TestTheCurrentPointerOfAnEmptyRootIsEmpty(t *testing.T) {
	build, err := ReadCurrent(t.TempDir())
	if err != nil {
		t.Fatalf("cannot read the current pointer: %v", err)
	}
	if build != "" {
		t.Fatalf("the current pointer holds %q, want an empty value", build)
	}
}
