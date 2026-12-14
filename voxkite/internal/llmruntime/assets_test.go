package llmruntime

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestTheAssetOfEveryKnownPlatformIsSelected(t *testing.T) {
	cases := []struct {
		goos   string
		goarch string
		name   string
	}{
		{"darwin", "amd64", "llama-b13051-bin-macos-x64.tar.gz"},
		{"darwin", "arm64", "llama-b13051-bin-macos-arm64.tar.gz"},
		{"linux", "amd64", "llama-b13051-bin-ubuntu-x64.tar.gz"},
		{"linux", "arm64", "llama-b13051-bin-ubuntu-arm64.tar.gz"},
		{"windows", "amd64", "llama-b13051-bin-win-cpu-x64.zip"},
	}
	manifest := DefaultAssetManifest()
	for _, tc := range cases {
		t.Run(tc.goos+"/"+tc.goarch, func(t *testing.T) {
			asset, err := manifest.Asset(tc.goos, tc.goarch)
			if err != nil {
				t.Fatalf("the asset of %s/%s is missing: %v", tc.goos, tc.goarch, err)
			}
			if asset.Name != tc.name {
				t.Fatalf("the asset of %s/%s is %q, want %q", tc.goos, tc.goarch, asset.Name, tc.name)
			}
			if !strings.HasPrefix(asset.URL, ReleaseURL) {
				t.Fatalf("the asset url %q does not point at the pinned release", asset.URL)
			}
			if strings.Contains(asset.URL, "latest") {
				t.Fatalf("the asset url %q floats on a moving reference", asset.URL)
			}
		})
	}
}

func TestTheAssetOfAnUnknownPlatformIsRefused(t *testing.T) {
	manifest := DefaultAssetManifest()
	for _, tc := range [][2]string{
		{"plan9", "amd64"},
		{"darwin", "riscv64"},
		{"windows", "arm64"},
		{"", ""},
	} {
		_, err := manifest.Asset(tc[0], tc[1])
		if err == nil {
			t.Fatalf("the asset of %s/%s was selected", tc[0], tc[1])
		}
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("the error of %s/%s has the code %s, want %s", tc[0], tc[1], speech.CodeOf(err), speech.CodeInvalidArgument)
		}
	}
}

func TestEveryAssetCarriesTheOfficialSizeAndDigest(t *testing.T) {
	// The values are the official size and SHA-256 digest of the release
	// assets of the pinned build b13051, as reported by
	// "gh release view b13051 --repo ggml-org/llama.cpp --json assets".
	cases := []struct {
		goos   string
		goarch string
		name   string
		size   int64
		sha256 string
	}{
		{
			goos:   "darwin",
			goarch: "amd64",
			name:   "llama-b13051-bin-macos-x64.tar.gz",
			size:   12805948,
			sha256: "23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b",
		},
		{
			goos:   "darwin",
			goarch: "arm64",
			name:   "llama-b13051-bin-macos-arm64.tar.gz",
			size:   17197115,
			sha256: "221a9596ec3322d2e126db62aa8e1b8f7cfe9770f2dcc6493eb82ce0ae9aa514",
		},
		{
			goos:   "linux",
			goarch: "amd64",
			name:   "llama-b13051-bin-ubuntu-x64.tar.gz",
			size:   23820733,
			sha256: "352b5b6c525cde33d81b36395f18f72937faa34c0381ad95919f88ac3a69f9d7",
		},
		{
			goos:   "linux",
			goarch: "arm64",
			name:   "llama-b13051-bin-ubuntu-arm64.tar.gz",
			size:   19360455,
			sha256: "90a61bdd9795086945502071909369064c4f6ced0f69a0e58d79f2a33e04746e",
		},
		{
			goos:   "windows",
			goarch: "amd64",
			name:   "llama-b13051-bin-win-cpu-x64.zip",
			size:   25634401,
			sha256: "fbe67495ef89fa46be8b5134f5bb1ff87fbd55035d9bc3a618bdcb343e9150ac",
		},
	}

	manifest := DefaultAssetManifest()
	if len(manifest.Assets) != len(cases) {
		t.Fatalf("the manifest holds %d assets, want %d", len(manifest.Assets), len(cases))
	}
	for _, tc := range cases {
		t.Run(tc.goos+"/"+tc.goarch, func(t *testing.T) {
			asset, err := manifest.Asset(tc.goos, tc.goarch)
			if err != nil {
				t.Fatalf("the asset of %s/%s is missing: %v", tc.goos, tc.goarch, err)
			}
			if asset.Name != tc.name {
				t.Fatalf("the asset of %s/%s is %q, want %q", tc.goos, tc.goarch, asset.Name, tc.name)
			}
			if asset.Size != tc.size {
				t.Fatalf("the size of the asset of %s/%s is %d, want %d", tc.goos, tc.goarch, asset.Size, tc.size)
			}
			if asset.SHA256 != tc.sha256 {
				t.Fatalf("the digest of the asset of %s/%s is %q, want %q", tc.goos, tc.goarch, asset.SHA256, tc.sha256)
			}
			if !ValidSHA256(asset.SHA256) {
				t.Fatalf("the digest of the asset of %s/%s is not a valid sha256", tc.goos, tc.goarch)
			}
			if !asset.Verified() {
				t.Fatalf("the asset of %s/%s is not verified", tc.goos, tc.goarch)
			}
		})
	}
}

func TestOnlyTheObservedPlatformIsObserved(t *testing.T) {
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
		want := platform[0] == "darwin" && platform[1] == "amd64"
		if asset.Observed != want {
			t.Fatalf("the asset of %s/%s has observed %t, want %t", platform[0], platform[1], asset.Observed, want)
		}
	}
}

func TestTheManifestNeverFloatsOnALatestReference(t *testing.T) {
	manifest := DefaultAssetManifest()
	if manifest.Build != "b13051" {
		t.Fatalf("the manifest pins the build %q, want b13051", manifest.Build)
	}
	for _, asset := range manifest.Assets {
		if !strings.Contains(asset.URL, manifest.Build) {
			t.Fatalf("the asset url %q does not pin the build", asset.URL)
		}
	}
}

func TestTheDigestValidationRejectsMalformedValues(t *testing.T) {
	valid := "23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b"
	if !ValidSHA256(valid) {
		t.Fatal("a valid digest was refused")
	}
	for _, digest := range []string{
		"",
		"23b18aa8",
		"23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309",
		"23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b1",
		"23B18AA8624D21D074C97F69E8D3A4140600E479EB650B19E2BEE361889F309B",
		"23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309z",
	} {
		if ValidSHA256(digest) {
			t.Fatalf("the malformed digest %q was accepted", digest)
		}
	}
}

// TestTheAssetManifestSurvivesTheJsonRoundTrip verifies that the observed
// field of an asset survives the json round trip and that an unknown field
// of an older or a hand written manifest is ignored.
func TestTheAssetManifestSurvivesTheJsonRoundTrip(t *testing.T) {
	payload := []byte(`{"build":"b13051","assets":[{"goos":"darwin","goarch":"amd64","name":"llama-b13051-bin-macos-x64.tar.gz","size":12805948,"sha256":"23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b","observed":true,"unknown_field":"ignored"}]}`)

	var manifest AssetManifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		t.Fatalf("cannot decode the asset manifest: %v", err)
	}
	if len(manifest.Assets) != 1 {
		t.Fatalf("the manifest holds %d assets, want 1", len(manifest.Assets))
	}
	if !manifest.Assets[0].Observed {
		t.Fatal("the decoded asset lost its observed flag")
	}

	encoded, err := json.Marshal(manifest)
	if err != nil {
		t.Fatalf("cannot encode the asset manifest: %v", err)
	}
	var decoded AssetManifest
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("cannot decode the encoded asset manifest: %v", err)
	}
	if !decoded.Assets[0].Observed {
		t.Fatal("the encoded asset lost its observed flag")
	}
	if decoded.Assets[0].SHA256 != manifest.Assets[0].SHA256 {
		t.Fatalf("the encoded manifest holds the digest %q", decoded.Assets[0].SHA256)
	}
}
