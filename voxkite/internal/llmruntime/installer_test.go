package llmruntime

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// archiveEntry is one file of the test archive.
type archiveEntry struct {
	name     string
	body     string
	mode     int64
	linkname string
}

// buildTestArchive creates a tar.gz that mimics the official archive: a
// root directory with the two entrypoints, a shared library and a symbolic
// link that points at it.
func buildTestArchive(t *testing.T, rootDir string) []byte {
	t.Helper()
	entries := []archiveEntry{
		{name: rootDir + "/", mode: 0o755},
		{name: rootDir + "/llama-server", body: "#!/bin/sh\necho server\n", mode: 0o755},
		{name: rootDir + "/llama-cli", body: "#!/bin/sh\necho cli\n", mode: 0o755},
		{name: rootDir + "/libllama.1.1.1.dylib", body: "library payload", mode: 0o644},
		{name: rootDir + "/libllama.dylib", mode: 0o777, linkname: "libllama.1.1.1.dylib"},
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     e.mode,
			Size:     int64(len(e.body)),
			Typeflag: tar.TypeReg,
			Format:   tar.FormatGNU,
		}
		if e.linkname != "" {
			hdr.Typeflag = tar.TypeSymlink
			hdr.Size = 0
			hdr.Linkname = e.linkname
		}
		if strings.HasSuffix(e.name, "/") {
			hdr.Typeflag = tar.TypeDir
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("cannot write the archive header: %v", err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(e.body)); err != nil {
				t.Fatalf("cannot write the archive body: %v", err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("cannot close the archive writer: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("cannot close the gzip writer: %v", err)
	}
	return buf.Bytes()
}

// digestOf returns the sha256 digest of a payload.
func digestOf(payload []byte) string {
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

// testManifest builds a manifest for the test archive.
func testManifest(payload []byte, size int64) AssetManifest {
	return AssetManifest{
		Build: Build,
		Assets: []Asset{{
			GOOS:       "darwin",
			GOARCH:     "amd64",
			Name:       "llama-b13051-bin-macos-x64.tar.gz",
			Size:       size,
			SHA256:     digestOf(payload),
			ArchiveDir: "llama-b13051",
			Version:    "1.1.1-dev",
			Commit:     "fd214da4e",
			RPath:      "@loader_path",
			CodeSign:   "unsigned",
			Observed:   true,
		}},
	}
}

// serveArchive serves the payload at the path of the asset.
func serveArchive(t *testing.T, payload []byte) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	t.Cleanup(server.Close)
	return server
}

// installWith installs the payload with a manifest that points at the test
// server.
func installWith(t *testing.T, root string, payload []byte, mutate func(*AssetManifest)) (RuntimeManifest, error) {
	t.Helper()
	server := serveArchive(t, payload)
	manifest := testManifest(payload, int64(len(payload)))
	manifest.Assets[0].URL = server.URL + "/" + manifest.Assets[0].Name
	if mutate != nil {
		mutate(&manifest)
	}
	installer, err := NewInstaller(InstallerOptions{
		Root:     root,
		Manifest: manifest,
		GOOS:     "darwin",
		GOARCH:   "amd64",
	})
	if err != nil {
		t.Fatalf("cannot create the installer: %v", err)
	}
	return installer.Install(context.Background())
}

func TestTheRuntimeIsInstalledWithItsDirectoryStructure(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")

	manifest, err := installWith(t, root, payload, nil)
	if err != nil {
		t.Fatalf("cannot install the runtime: %v", err)
	}

	payloadDir := filepath.Join(root, Build, "llama-b13051")
	for _, name := range []string{ServerEntrypoint, CLIEntrypoint, "libllama.1.1.1.dylib"} {
		if _, err := os.Stat(filepath.Join(payloadDir, name)); err != nil {
			t.Fatalf("the installed runtime does not hold %s: %v", name, err)
		}
	}
	link := filepath.Join(payloadDir, "libllama.dylib")
	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("the installed runtime does not hold the symbolic link: %v", err)
	}
	if target != "libllama.1.1.1.dylib" {
		t.Fatalf("the symbolic link points at %q", target)
	}
	info, err := os.Stat(filepath.Join(payloadDir, ServerEntrypoint))
	if err != nil {
		t.Fatalf("cannot stat the entrypoint: %v", err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("the entrypoint is not executable: %v", info.Mode())
	}
	if manifest.Build != Build {
		t.Fatalf("the manifest holds the build %q", manifest.Build)
	}
	if manifest.InstallDir != payloadDir {
		t.Fatalf("the manifest holds the install dir %q, want %q", manifest.InstallDir, payloadDir)
	}
	if !manifest.Verified.Size || !manifest.Verified.SHA256 || !manifest.Verified.Entrypoints {
		t.Fatalf("the manifest holds the verification %+v", manifest.Verified)
	}
	if manifest.Size != int64(len(payload)) {
		t.Fatalf("the manifest holds the size %d, want %d", manifest.Size, len(payload))
	}

	stored, err := ReadManifest(filepath.Join(root, Build))
	if err != nil {
		t.Fatalf("cannot read the installed manifest: %v", err)
	}
	if stored.SHA256 != manifest.SHA256 {
		t.Fatalf("the stored manifest holds the digest %q", stored.SHA256)
	}
	build, err := ReadCurrent(root)
	if err != nil {
		t.Fatalf("cannot read the current pointer: %v", err)
	}
	if build != Build {
		t.Fatalf("the current pointer holds %q, want %q", build, Build)
	}
}

func TestTheInstallLeavesNoStagingDirectoryBehind(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")
	if _, err := installWith(t, root, payload, nil); err != nil {
		t.Fatalf("cannot install the runtime: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("cannot read the runtime root: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), downloadTempPrefix) {
			t.Fatalf("the runtime root holds the staging directory %q", entry.Name())
		}
	}
}

func TestTheInstallIsRefusedWhenTheDigestDoesNotMatch(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")

	_, err := installWith(t, root, payload, func(m *AssetManifest) {
		m.Assets[0].SHA256 = strings.Repeat("a", 64)
	})
	if err == nil {
		t.Fatal("a runtime with a wrong digest was installed")
	}
	if !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("the error of the wrong digest is %v", err)
	}
	assertRootIsClean(t, root)
}

func TestTheInstallIsRefusedWhenTheSizeDoesNotMatch(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")

	_, err := installWith(t, root, payload, func(m *AssetManifest) {
		m.Assets[0].Size = int64(len(payload)) + 1
	})
	if err == nil {
		t.Fatal("a runtime with a wrong size was installed")
	}
	if !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("the error of the wrong size is %v", err)
	}
	assertRootIsClean(t, root)
}

func TestTheInstallIsRefusedWhenTheDigestIsMissing(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")

	_, err := installWith(t, root, payload, func(m *AssetManifest) {
		m.Assets[0].SHA256 = ""
	})
	if err == nil {
		t.Fatal("a runtime without a digest was installed")
	}
	if !strings.Contains(err.Error(), "no official size and digest") {
		t.Fatalf("the error of the missing digest is %v", err)
	}
	assertRootIsClean(t, root)
}

func TestTheInstallIsRefusedWhenTheDigestIsMalformed(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")

	_, err := installWith(t, root, payload, func(m *AssetManifest) {
		m.Assets[0].SHA256 = "not-a-digest"
	})
	if err == nil {
		t.Fatal("a runtime with a malformed digest was installed")
	}
	assertRootIsClean(t, root)
}

func TestTheInstallOfAnUnknownPlatformIsRefused(t *testing.T) {
	root := t.TempDir()

	installer, err := NewInstaller(InstallerOptions{
		Root:   root,
		GOOS:   "plan9",
		GOARCH: "amd64",
	})
	if err != nil {
		t.Fatalf("cannot create the installer: %v", err)
	}
	if _, err := installer.Install(context.Background()); err == nil {
		t.Fatal("a runtime of an unknown platform was installed")
	}
	assertRootIsClean(t, root)
}

func TestTheInstallOfAnUnobservedPlatformIsRefused(t *testing.T) {
	root := t.TempDir()
	installer, err := NewInstaller(InstallerOptions{
		Root:   root,
		GOOS:   "linux",
		GOARCH: "arm64",
	})
	if err != nil {
		t.Fatalf("cannot create the installer: %v", err)
	}
	_, installErr := installer.Install(context.Background())
	if installErr == nil {
		t.Fatal("a runtime that was never observed was installed")
	}
	if !strings.Contains(installErr.Error(), "was never installed on a real machine") {
		t.Fatalf("the error of the unobserved platform is %v", installErr)
	}
	assertRootIsClean(t, root)
}

func TestTheRefusalReasonsOfTheMissingDigestAndTheMissingObservationDiffer(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")

	_, missingDigestErr := installWith(t, root, payload, func(m *AssetManifest) {
		m.Assets[0].SHA256 = ""
	})
	if missingDigestErr == nil {
		t.Fatal("a runtime without an official digest was installed")
	}

	_, unobservedErr := installWith(t, root, payload, func(m *AssetManifest) {
		m.Assets[0].Observed = false
	})
	if unobservedErr == nil {
		t.Fatal("a runtime that was never observed was installed")
	}
	if missingDigestErr.Error() == unobservedErr.Error() {
		t.Fatalf("the two refusal reasons are the same: %v", missingDigestErr)
	}
	if !strings.Contains(missingDigestErr.Error(), "no official size and digest") {
		t.Fatalf("the error of the missing digest is %v", missingDigestErr)
	}
	if !strings.Contains(unobservedErr.Error(), "was never installed on a real machine") {
		t.Fatalf("the error of the missing observation is %v", unobservedErr)
	}
}

func TestTheInstallIsRefusedWhenTheArchiveIsBroken(t *testing.T) {
	root := t.TempDir()
	broken := []byte("this is not a gzip archive")

	_, err := installWith(t, root, broken, nil)
	if err == nil {
		t.Fatal("a broken runtime archive was installed")
	}
	assertRootIsClean(t, root)
}

func TestTheInstallIsRefusedWhenTheArchiveHoldsNoPayload(t *testing.T) {
	root := t.TempDir()
	empty := buildTestArchive(t, "other-directory")

	_, err := installWith(t, root, empty, nil)
	if err == nil {
		t.Fatal("a runtime without the expected directory was installed")
	}
	assertRootIsClean(t, root)
}

func TestTheInstallIsIdempotent(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")

	first, err := installWith(t, root, payload, nil)
	if err != nil {
		t.Fatalf("cannot install the runtime: %v", err)
	}
	second, err := installWith(t, root, payload, nil)
	if err != nil {
		t.Fatalf("cannot install the runtime a second time: %v", err)
	}
	if first.SHA256 != second.SHA256 {
		t.Fatalf("the second install holds the digest %q, want %q", second.SHA256, first.SHA256)
	}
}

func TestTheInstallDoesNotOverwriteAnExistingRuntime(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")

	if _, err := installWith(t, root, payload, nil); err != nil {
		t.Fatalf("cannot install the runtime: %v", err)
	}
	other := buildTestArchive(t, "llama-b13051")
	other = append(other, byte('x'))
	_, err := installWith(t, root, other, nil)
	if err == nil {
		t.Fatal("an existing runtime was overwritten")
	}
	if !strings.Contains(err.Error(), "not overwritten") {
		t.Fatalf("the error of the overwrite is %v", err)
	}
}

func TestTheDownloadOfANonLoopbackPlainHttpUrlIsRefused(t *testing.T) {
	if err := validateAssetURL("http://example.com/llama.tar.gz"); err == nil {
		t.Fatal("a plain http url of a remote host was accepted")
	}
	if err := validateAssetURL("http://127.0.0.1/llama.tar.gz"); err != nil {
		t.Fatalf("a plain http url of a loopback host was refused: %v", err)
	}
	if err := validateAssetURL("ftp://example.com/llama.tar.gz"); err == nil {
		t.Fatal("a url of an unknown scheme was accepted")
	}
}

func TestTheDownloadRedirectsAreBounded(t *testing.T) {
	var hops int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			hops++
			http.Redirect(w, r, "/start", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	installer, err := NewInstaller(InstallerOptions{
		Root:         t.TempDir(),
		MaxRedirects: 2,
	})
	if err != nil {
		t.Fatalf("cannot create the installer: %v", err)
	}
	_ = installer
	manifest := AssetManifest{Build: Build, Assets: []Asset{{
		GOOS:   "darwin",
		GOARCH: "amd64",
		Name:   "llama.tar.gz",
		URL:    server.URL + "/start",
		Size:   1,
		SHA256: digestOf([]byte("x")),
	}}}
	installer.manifest = manifest
	if _, err := installer.Install(context.Background()); err == nil {
		t.Fatal("an endless redirect was followed")
	}
	if hops > 4 {
		t.Fatalf("the download followed %d redirects", hops)
	}
}

// buildTestZipArchive creates a zip that mimics the official windows
// archive: a root directory with the two entrypoints and a library.
func buildTestZipArchive(t *testing.T, rootDir string) []byte {
	t.Helper()
	entries := []zipEntry{
		{name: rootDir + "/", mode: os.ModeDir | 0o755},
		{name: rootDir + "/llama-server", body: "server payload", mode: 0o755},
		{name: rootDir + "/llama-cli", body: "cli payload", mode: 0o755},
		{name: rootDir + "/libllama.dll", body: "library payload", mode: 0o644},
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		hdr := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		hdr.SetMode(e.mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("cannot write the zip header: %v", err)
		}
		if e.body != "" {
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatalf("cannot write the zip body: %v", err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("cannot close the zip writer: %v", err)
	}
	return buf.Bytes()
}

func TestTheInstallDispatchesAZipAssetToTheZipExtraction(t *testing.T) {
	root := t.TempDir()
	payload := buildTestZipArchive(t, "llama-b13051")
	server := serveArchive(t, payload)

	manifest := AssetManifest{
		Build: Build,
		Assets: []Asset{{
			GOOS:       "windows",
			GOARCH:     "amd64",
			Name:       "llama-b13051-bin-win-cpu-x64.zip",
			URL:        server.URL + "/llama-b13051-bin-win-cpu-x64.zip",
			Size:       int64(len(payload)),
			SHA256:     digestOf(payload),
			ArchiveDir: "llama-b13051",
			Observed:   true,
		}},
	}
	installer, err := NewInstaller(InstallerOptions{
		Root:     root,
		Manifest: manifest,
		GOOS:     "windows",
		GOARCH:   "amd64",
	})
	if err != nil {
		t.Fatalf("cannot create the installer: %v", err)
	}
	installed, err := installer.Install(context.Background())
	if err != nil {
		t.Fatalf("cannot install the zip runtime: %v", err)
	}
	payloadDir := filepath.Join(root, Build, "llama-b13051")
	for _, name := range []string{ServerEntrypoint, CLIEntrypoint, "libllama.dll"} {
		if _, err := os.Stat(filepath.Join(payloadDir, name)); err != nil {
			t.Fatalf("the installed runtime does not hold %s: %v", name, err)
		}
	}
	if installed.Asset != "llama-b13051-bin-win-cpu-x64.zip" {
		t.Fatalf("the manifest holds the asset %q", installed.Asset)
	}
}

func TestTheInstallRefusesAnAssetWithAnUnknownArchiveType(t *testing.T) {
	root := t.TempDir()
	payload := buildTestArchive(t, "llama-b13051")
	server := serveArchive(t, payload)

	manifest := AssetManifest{
		Build: Build,
		Assets: []Asset{{
			GOOS:       "darwin",
			GOARCH:     "amd64",
			Name:       "llama-b13051-bin-macos-x64.tar.zst",
			URL:        server.URL + "/llama-b13051-bin-macos-x64.tar.zst",
			Size:       int64(len(payload)),
			SHA256:     digestOf(payload),
			ArchiveDir: "llama-b13051",
			Observed:   true,
		}},
	}
	installer, err := NewInstaller(InstallerOptions{
		Root:     root,
		Manifest: manifest,
		GOOS:     "darwin",
		GOARCH:   "amd64",
	})
	if err != nil {
		t.Fatalf("cannot create the installer: %v", err)
	}
	if _, err := installer.Install(context.Background()); err == nil {
		t.Fatal("a runtime with an unknown archive type was installed")
	} else if !strings.Contains(err.Error(), "unsupported archive type") {
		t.Fatalf("the error of the unknown archive type is %v", err)
	}
	assertRootIsClean(t, root)
}

func TestTheExtractionDispatchKnowsTheArchiveTypesOfThePinnedAssets(t *testing.T) {
	manifest := DefaultAssetManifest()
	for _, platform := range [][2]string{
		{"darwin", "amd64"},
		{"darwin", "arm64"},
		{"linux", "amd64"},
		{"linux", "arm64"},
		{"windows", "amd64"},
	} {
		asset, err := manifest.Asset(platform[0], platform[1])
		if err != nil {
			t.Fatalf("the asset of %s/%s is missing: %v", platform[0], platform[1], err)
		}
		known := strings.HasSuffix(asset.Name, ".tar.gz") || strings.HasSuffix(asset.Name, ".zip")
		if !known {
			t.Fatalf("the asset of %s/%s has the unknown archive type %q", platform[0], platform[1], asset.Name)
		}
	}
}

// assertRootIsClean verifies that a failed install left no staging data and
// no runtime directory behind.
func assertRootIsClean(t *testing.T, root string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatalf("cannot read the runtime root: %v", err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), downloadTempPrefix) {
			t.Fatalf("the failed install left the staging directory %q behind", entry.Name())
		}
	}
	if _, err := os.Stat(filepath.Join(root, Build)); err == nil {
		t.Fatal("the failed install left a runtime directory behind")
	}
}
