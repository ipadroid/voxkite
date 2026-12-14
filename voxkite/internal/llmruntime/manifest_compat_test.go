package llmruntime

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// writeManifestFile writes a raw manifest payload into dir.
func writeManifestFile(t *testing.T, dir, payload string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), []byte(payload), 0o600); err != nil {
		t.Fatalf("cannot write the runtime manifest: %v", err)
	}
}

func TestTheBuildOfAManifestIsReadFromANumber(t *testing.T) {
	dir := t.TempDir()
	writeManifestFile(t, dir, `{"name":"llama.cpp","build":13051,"install_dir":"llama-b13051"}`)
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	if manifest.Build != "13051" {
		t.Fatalf("the manifest holds the build %q, want %q", manifest.Build, "13051")
	}
}

func TestTheBuildOfAManifestIsReadFromAString(t *testing.T) {
	dir := t.TempDir()
	writeManifestFile(t, dir, `{"name":"llama.cpp","build":"b13051","install_dir":"llama-b13051"}`)
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	if manifest.Build != "b13051" {
		t.Fatalf("the manifest holds the build %q, want %q", manifest.Build, "b13051")
	}
}

func TestTheBuildOfAManifestMayBeMissing(t *testing.T) {
	dir := t.TempDir()
	writeManifestFile(t, dir, `{"name":"llama.cpp"}`)
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	if manifest.Build != "" {
		t.Fatalf("the manifest holds the build %q, want an empty build", manifest.Build)
	}
}

func TestTheBuildOfAManifestMustBeAStringOrANumber(t *testing.T) {
	for name, payload := range map[string]string{
		"array":      `{"build":[13051]}`,
		"object":     `{"build":{"value":13051}}`,
		"boolean":    `{"build":true}`,
		"brokenText": `{"build":"b13051"`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			writeManifestFile(t, dir, payload)
			manifest, err := ReadManifest(dir)
			if err == nil {
				t.Fatalf("the manifest with the build %q was read", manifest.Build)
			}
		})
	}
}

func TestTheRelativeInstallDirOfAManifestIsResolvedAgainstItsDirectory(t *testing.T) {
	dir := t.TempDir()
	writeManifestFile(t, dir, `{"name":"llama.cpp","build":"b13051","install_dir":"llama-b13051"}`)
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	want := filepath.Join(dir, "llama-b13051")
	if manifest.InstallDir != want {
		t.Fatalf("the manifest holds the install dir %q, want %q", manifest.InstallDir, want)
	}
	if !filepath.IsAbs(manifest.InstallDir) {
		t.Fatalf("the install dir %q is not absolute", manifest.InstallDir)
	}
}

func TestTheAbsoluteInstallDirOfAManifestIsKept(t *testing.T) {
	dir := t.TempDir()
	absolute := filepath.Join(t.TempDir(), "llama-b13051")
	writeManifestFile(t, dir, `{"name":"llama.cpp","build":"b13051","install_dir":"`+absolute+`"}`)
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	if manifest.InstallDir != absolute {
		t.Fatalf("the manifest holds the install dir %q, want %q", manifest.InstallDir, absolute)
	}
}

func TestTheEscapingInstallDirOfAManifestIsCleaned(t *testing.T) {
	dir := t.TempDir()
	writeManifestFile(t, dir, `{"name":"llama.cpp","build":"b13051","install_dir":"../escaped"}`)
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	want := filepath.Clean(filepath.Join(dir, "../escaped"))
	if manifest.InstallDir != want {
		t.Fatalf("the manifest holds the install dir %q, want %q", manifest.InstallDir, want)
	}
}

func TestTheUnknownFieldsOfAManifestAreIgnored(t *testing.T) {
	dir := t.TempDir()
	writeManifestFile(t, dir, `{
  "name": "llama.cpp",
  "build": 13051,
  "install_dir": "llama-b13051",
  "installed_at": "2026-12-08",
  "unknown": {"a": 1}
}`)
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	if manifest.Name != "llama.cpp" || manifest.Build != "13051" {
		t.Fatalf("the manifest holds %+v", manifest)
	}
}

func TestTheBrokenManifestIsReported(t *testing.T) {
	dir := t.TempDir()
	writeManifestFile(t, dir, `{"name": "llama.cpp",`)
	if _, err := ReadManifest(dir); err == nil {
		t.Fatal("the broken runtime manifest was read")
	}
}

func TestTheManifestWithAWrongFieldTypeIsReported(t *testing.T) {
	dir := t.TempDir()
	writeManifestFile(t, dir, `{"name":"llama.cpp","build":"b13051","size":"12805948"}`)
	if _, err := ReadManifest(dir); err == nil {
		t.Fatal("the runtime manifest with a string size was read")
	}
}

func TestTheMissingManifestIsReported(t *testing.T) {
	_, err := ReadManifest(filepath.Join(t.TempDir(), "absent"))
	if err == nil {
		t.Fatal("the missing runtime manifest was read")
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the error of the missing runtime manifest is %v", err)
	}
}

func TestTheManifestOfTheInstallerIsReadBack(t *testing.T) {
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
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("the manifest holds %+v, want %+v", got, want)
	}
}

func TestTheWrittenManifestKeepsTheBuildAsAString(t *testing.T) {
	dir := t.TempDir()
	want := RuntimeManifest{
		Name:       "llama.cpp",
		Build:      "b13051",
		InstallDir: filepath.Join(dir, "llama-b13051"),
	}
	if err := WriteManifest(dir, want); err != nil {
		t.Fatalf("cannot write the runtime manifest: %v", err)
	}
	payload, err := os.ReadFile(filepath.Join(dir, ManifestFile))
	if err != nil {
		t.Fatalf("cannot read the runtime manifest: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		t.Fatalf("cannot decode the runtime manifest: %v", err)
	}
	if string(fields["build"]) != `"b13051"` {
		t.Fatalf("the written manifest holds the build %s", fields["build"])
	}
}

// TestTheHandWrittenManifestOfThisMachineIsRead reads a manifest with the
// shape of the hand written manifest of this machine: a numeric build and a
// relative install dir.
//
// The file of the cache of this machine is never touched. The payload is
// written into a temporary directory instead.
func TestTheHandWrittenManifestOfThisMachineIsRead(t *testing.T) {
	dir := t.TempDir()
	payload := `{
  "name": "llama.cpp",
  "version": "1.1.1-dev",
  "build": 13051,
  "commit": "fd214da4e",
  "os": "darwin",
  "arch": "x86_64",
  "asset": "llama-b13051-bin-macos-x64.tar.gz",
  "url": "https://github.com/ggml-org/llama.cpp/releases/download/b13051/llama-b13051-bin-macos-x64.tar.gz",
  "size": 12805948,
  "sha256": "23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b",
  "installed_at": "2026-12-08",
  "install_dir": "llama-b13051",
  "entrypoints": [
    "llama-server",
    "llama-cli"
  ],
  "rpath": "@loader_path",
  "codesign": "unsigned",
  "verified": {
    "arch": "Mach-O 64-bit x86_64",
    "version_output": "version: 1.1.1-dev (build 13051, commit fd214da4e)"
  },
  "notes": "hand written"
}`
	writeManifestFile(t, dir, payload)
	manifest, err := ReadManifest(dir)
	if err != nil {
		t.Fatalf("cannot read the hand written runtime manifest: %v", err)
	}
	if manifest.Build != "13051" {
		t.Fatalf("the manifest holds the build %q, want %q", manifest.Build, "13051")
	}
	want := filepath.Join(dir, "llama-b13051")
	if manifest.InstallDir != want {
		t.Fatalf("the manifest holds the install dir %q, want %q", manifest.InstallDir, want)
	}
	if manifest.Size != 12805948 {
		t.Fatalf("the manifest holds the size %d", manifest.Size)
	}
	if len(manifest.Entrypoints) != 2 {
		t.Fatalf("the manifest holds the entrypoints %v", manifest.Entrypoints)
	}
}
