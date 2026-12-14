package regression

// This file holds the fixture manifest of the real voice regression suite.
//
// The manifest is the only thing the repository keeps about the real audio:
// it records where every fixture comes from, its digest, its format and the
// license situation of its source. The audio itself is never committed: the
// suite locates the files through the VOXKITE_REGRESSION_FIXTURES
// environment variable and verifies every file against the digest recorded
// here.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"testing"
)

// manifestPath is the path of the fixture manifest, relative to the package
// directory of this package.
const manifestPath = "../fixtures/real/manifest.json"

// audioExtensions are the file extensions of the audio formats that must
// never be committed into the repository.
var audioExtensions = []string{".wav", ".pcm", ".raw", ".flac", ".mp3", ".m4a", ".ogg"}

// manifestDoc is the parsed fixture manifest.
type manifestDoc struct {
	SchemaVersion int             `json:"schema_version"`
	GeneratedBy   string          `json:"generated_by"`
	Note          string          `json:"note"`
	Fixtures      []manifestEntry `json:"fixtures"`
}

// manifestEntry describes one real audio fixture.
type manifestEntry struct {
	ID            string          `json:"id"`
	File          string          `json:"file"`
	Language      string          `json:"language"`
	SHA256        string          `json:"sha256"`
	SizeBytes     int64           `json:"size_bytes"`
	Audio         manifestAudio   `json:"audio"`
	Source        manifestSource  `json:"source"`
	License       manifestLicense `json:"license"`
	Reference     *manifestRef    `json:"reference"`
	ReferenceNote string          `json:"reference_note"`
}

// manifestAudio describes the format of a fixture.
type manifestAudio struct {
	Encoding   string `json:"encoding"`
	SampleRate int    `json:"sample_rate_hz"`
	Channels   int    `json:"channels"`
	DurationMS int64  `json:"duration_ms"`
}

// manifestSource describes where a fixture comes from.
type manifestSource struct {
	Kind                  string `json:"kind"`
	Path                  string `json:"path"`
	UpstreamArchiveURL    string `json:"upstream_archive_url"`
	UpstreamArchiveSHA256 string `json:"upstream_archive_sha256"`
	UpstreamMemberPath    string `json:"upstream_member_path"`
	Note                  string `json:"note"`
}

// manifestLicense records the license situation of a fixture.
//
// The values are the statements the local files support. A value that the
// local files cannot confirm stays "unknown": the suite never guesses a
// license.
type manifestLicense struct {
	Name                   string `json:"name"`
	URL                    string `json:"url"`
	LocalFile              string `json:"local_file"`
	LocalFileSHA256        string `json:"local_file_sha256"`
	LocalFileContainsTerms bool   `json:"local_file_contains_terms"`
	LocalFileContent       string `json:"local_file_content"`
	Redistribution         string `json:"redistribution"`
	CommercialUse          string `json:"commercial_use"`
	Note                   string `json:"note"`
}

// manifestRef is the reference transcript of a fixture.
type manifestRef struct {
	Text      string `json:"text"`
	Kind      string `json:"kind"`
	SourceURL string `json:"source_url"`
	Note      string `json:"note"`
}

// sha256Pattern matches a lower case hexadecimal SHA-256 digest.
var sha256Pattern = regexp.MustCompile("^[0-9a-f]{64}$")

// loadManifest reads the fixture manifest of the suite.
func loadManifest(t *testing.T) manifestDoc {
	t.Helper()
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("the fixture manifest cannot be read: %v", err)
	}
	var doc manifestDoc
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("the fixture manifest is not valid JSON: %v", err)
	}
	return doc
}

// fixture returns the entry of the manifest with the given identifier.
func fixture(t *testing.T, id string) manifestEntry {
	t.Helper()
	for _, entry := range loadManifest(t).Fixtures {
		if entry.ID == id {
			return entry
		}
	}
	t.Fatalf("the fixture manifest holds no fixture %q", id)
	return manifestEntry{}
}

// fileDigest returns the SHA-256 digest of a file.
func fileDigest(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the file %q cannot be read: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
