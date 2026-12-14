package llmruntime

import (
	"encoding/hex"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Build is the pinned llama.cpp release build of the runtime manager.
//
// The build is pinned on purpose. The SHA-256 digest of a release asset
// belongs to one release, so a floating "latest" reference would make the
// download unverifiable.
const Build = "b13051"

// ReleaseURL is the download prefix of the pinned release.
const ReleaseURL = "https://github.com/ggml-org/llama.cpp/releases/download/" + Build + "/"

// Asset is one downloadable artifact of the pinned release.
//
// Size and SHA256 hold the official values of the release asset. They are
// empty for an asset whose digest was not verified yet; such an asset is
// never installed.
type Asset struct {
	// GOOS is the operating system the asset was built for.
	GOOS string `json:"goos"`
	// GOARCH is the architecture the asset was built for.
	GOARCH string `json:"goarch"`
	// Name is the file name of the asset in the release.
	Name string `json:"name"`
	// URL is the download location of the asset.
	URL string `json:"url"`
	// Size is the official size of the asset in bytes.
	Size int64 `json:"size"`
	// SHA256 is the official SHA-256 digest of the asset.
	SHA256 string `json:"sha256"`
	// ArchiveDir is the directory the archive holds at its root.
	ArchiveDir string `json:"archive_dir"`
	// Version is the version string of the build. It is empty for a build
	// whose version output was not observed.
	Version string `json:"version"`
	// Commit is the upstream commit of the build. It is empty for a build
	// whose version output was not observed.
	Commit string `json:"commit"`
	// RPath is the runtime search path of the prebuilt binaries. It is
	// empty for a platform whose binaries were not observed.
	RPath string `json:"rpath"`
	// CodeSign is the code signature state of the prebuilt binaries. It is
	// empty for a platform whose binaries were not observed.
	CodeSign string `json:"codesign"`
	// Observed reports that the asset of the platform was installed on a
	// real machine and its server answered a health check there. A false
	// value means that the platform was never exercised, so the installer
	// refuses it even when the size and the digest are known.
	Observed bool `json:"observed"`
}

// Verified reports whether the asset carries a size and a digest that the
// installer can check.
func (a Asset) Verified() bool {
	return a.Size > 0 && ValidSHA256(a.SHA256)
}

// AssetManifest is the pinned list of the assets of one release.
type AssetManifest struct {
	// Build is the pinned release build.
	Build string `json:"build"`
	// Assets holds the asset of every supported platform.
	Assets []Asset `json:"assets"`
}

// Asset returns the asset of one platform.
//
// An unknown platform returns a *speech.Error with code INVALID_ARGUMENT.
func (m AssetManifest) Asset(goos, goarch string) (Asset, error) {
	for _, a := range m.Assets {
		if a.GOOS == goos && a.GOARCH == goarch {
			return a, nil
		}
	}
	return Asset{}, speech.NewError(speech.CodeInvalidArgument,
		"the llama.cpp release %s has no asset for %s/%s", m.Build, goos, goarch)
}

// DefaultAssetManifest returns the manifest of the pinned release.
//
// Every asset carries the official size and the official SHA-256 digest of
// the release asset of the pinned build.
//
// The observed field is a second, independent gate. Only the darwin/amd64
// asset was installed on a real machine and exercised there, so only that
// asset is observed. The other four assets carry a digest that the
// installer can check, but their runtime was never observed, so the
// installer refuses them instead of shipping a runtime nobody tested.
func DefaultAssetManifest() AssetManifest {
	return AssetManifest{
		Build: Build,
		Assets: []Asset{
			{
				GOOS:       "darwin",
				GOARCH:     "amd64",
				Name:       "llama-b13051-bin-macos-x64.tar.gz",
				URL:        ReleaseURL + "llama-b13051-bin-macos-x64.tar.gz",
				Size:       12805948,
				SHA256:     "23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b",
				ArchiveDir: "llama-b13051",
				Version:    "1.1.1-dev",
				Commit:     "fd214da4e",
				RPath:      "@loader_path",
				CodeSign:   "unsigned",
				Observed:   true,
			},
			{
				GOOS:       "darwin",
				GOARCH:     "arm64",
				Name:       "llama-b13051-bin-macos-arm64.tar.gz",
				URL:        ReleaseURL + "llama-b13051-bin-macos-arm64.tar.gz",
				Size:       17197115,
				SHA256:     "221a9596ec3322d2e126db62aa8e1b8f7cfe9770f2dcc6493eb82ce0ae9aa514",
				ArchiveDir: "llama-b13051",
			},
			{
				GOOS:       "linux",
				GOARCH:     "amd64",
				Name:       "llama-b13051-bin-ubuntu-x64.tar.gz",
				URL:        ReleaseURL + "llama-b13051-bin-ubuntu-x64.tar.gz",
				Size:       23820733,
				SHA256:     "352b5b6c525cde33d81b36395f18f72937faa34c0381ad95919f88ac3a69f9d7",
				ArchiveDir: "llama-b13051",
			},
			{
				GOOS:       "linux",
				GOARCH:     "arm64",
				Name:       "llama-b13051-bin-ubuntu-arm64.tar.gz",
				URL:        ReleaseURL + "llama-b13051-bin-ubuntu-arm64.tar.gz",
				Size:       19360455,
				SHA256:     "90a61bdd9795086945502071909369064c4f6ced0f69a0e58d79f2a33e04746e",
				ArchiveDir: "llama-b13051",
			},
			{
				GOOS:       "windows",
				GOARCH:     "amd64",
				Name:       "llama-b13051-bin-win-cpu-x64.zip",
				URL:        ReleaseURL + "llama-b13051-bin-win-cpu-x64.zip",
				Size:       25634401,
				SHA256:     "fbe67495ef89fa46be8b5134f5bb1ff87fbd55035d9bc3a618bdcb343e9150ac",
				ArchiveDir: "llama-b13051",
			},
		},
	}
}

// ValidSHA256 reports whether digest is a lower case hexadecimal SHA-256
// digest.
func ValidSHA256(digest string) bool {
	if len(digest) != 64 {
		return false
	}
	if strings.ToLower(digest) != digest {
		return false
	}
	_, err := hex.DecodeString(digest)
	return err == nil
}
