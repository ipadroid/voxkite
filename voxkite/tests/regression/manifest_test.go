package regression

// This file holds the checks of the fixture manifest.
//
// The checks need neither a model nor an audio file: they guard the
// provenance of the real fixtures and the rule that no audio byte is
// committed into the repository.

import (
	"os"
	"path/filepath"
	"testing"
)

// TestFixtureManifestIsWellFormed checks that the manifest describes every
// fixture completely.
//
// The manifest is the only thing the repository keeps about the real audio.
// A missing field would leave the provenance of a fixture unknown, so the
// check is part of the default build.
func TestFixtureManifestIsWellFormed(t *testing.T) {
	doc := loadManifest(t)
	if doc.SchemaVersion != 1 {
		t.Errorf("the manifest schema version is %d, want 1", doc.SchemaVersion)
	}
	if len(doc.Fixtures) == 0 {
		t.Fatal("the manifest describes no fixture")
	}
	seen := make(map[string]bool, len(doc.Fixtures))
	for _, entry := range doc.Fixtures {
		if entry.ID == "" {
			t.Error("a fixture of the manifest has no identifier")
		}
		if seen[entry.ID] {
			t.Errorf("the manifest holds the fixture %q twice", entry.ID)
		}
		seen[entry.ID] = true
		if entry.File == "" {
			t.Errorf("the fixture %q has no file name", entry.ID)
		}
		if !sha256Pattern.MatchString(entry.SHA256) {
			t.Errorf("the fixture %q has no valid sha256 digest", entry.ID)
		}
		if entry.SizeBytes <= 0 {
			t.Errorf("the fixture %q has no size", entry.ID)
		}
		if entry.Audio.SampleRate <= 0 || entry.Audio.Channels <= 0 || entry.Audio.Encoding == "" {
			t.Errorf("the fixture %q does not describe its audio format", entry.ID)
		}
		if entry.Audio.DurationMS <= 0 {
			t.Errorf("the fixture %q has no duration", entry.ID)
		}
		if entry.Source.Kind == "" || entry.Source.Path == "" {
			t.Errorf("the fixture %q does not record its source", entry.ID)
		}
		if entry.License.Redistribution == "" || entry.License.CommercialUse == "" {
			t.Errorf("the fixture %q does not record its license situation", entry.ID)
		}
		if entry.Reference != nil && entry.Reference.Text == "" {
			t.Errorf("the fixture %q has an empty reference transcript", entry.ID)
		}
		if entry.Reference == nil && entry.ReferenceNote == "" {
			t.Errorf("the fixture %q has neither a reference transcript nor a note about its absence", entry.ID)
		}
	}
}

// TestNoAudioBytesAreCommitted checks that the repository holds no audio.
//
// The root AGENTS.md forbids the commit of audio files. The manifest is the
// only artifact the suite keeps about the real audio.
func TestNoAudioBytesAreCommitted(t *testing.T) {
	root := filepath.Join("..", "fixtures")
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		for _, extension := range audioExtensions {
			if filepath.Ext(path) == extension {
				t.Errorf("the repository holds an audio file: %s", path)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the fixture directory cannot be walked: %v", err)
	}
}
