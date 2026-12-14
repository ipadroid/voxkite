package benchmarks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parakeetDatasetFixture(t *testing.T) (string, map[string]any) {
	t.Helper()
	dir := t.TempDir()
	audio := []byte("synthetic wav bytes")
	if err := os.WriteFile(filepath.Join(dir, "sample.wav"), audio, 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(audio)
	sample := map[string]any{"id": "one", "language": "en", "length_group": "word", "reference": "Cat!", "source": "synthetic", "license": "test", "audio": "sample.wav", "sha256": hex.EncodeToString(sum[:])}
	return dir, sample
}
func writeDatasetManifest(t *testing.T, dir string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestParakeetDatasetValidAndAudioReverified(t *testing.T) {
	dir, sample := parakeetDatasetFixture(t)
	second := map[string]any{}
	for k, v := range sample {
		second[k] = v
	}
	second["id"] = "two"
	second["sha256"] = strings.ToUpper(sample["sha256"].(string))
	writeDatasetManifest(t, dir, map[string]any{"version": 1, "samples": []any{sample, second}})
	ds, err := loadParakeetQualityDataset(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	if len(ds.samples) != 2 || ds.samples[0].Reference != "Cat!" {
		t.Fatal("metadata lost")
	}
	for i := range ds.samples {
		b, err := ds.readAudio(i)
		if err != nil || string(b) != "synthetic wav bytes" {
			t.Fatalf("audio %d: %v", i, err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "sample.wav"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.readAudio(1); err == nil {
		t.Fatal("changed audio accepted")
	}
}
func TestParakeetDatasetRejectsInvalid(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{"empty id", func(s map[string]any) { s["id"] = " " }}, {"missing source", func(s map[string]any) { delete(s, "source") }},
		{"group", func(s map[string]any) { s["length_group"] = "other" }}, {"empty normalized reference", func(s map[string]any) { s["reference"] = "!!!" }},
		{"word count", func(s map[string]any) { s["reference"] = "two words" }}, {"traversal", func(s map[string]any) { s["audio"] = "../sample.wav" }},
		{"nested", func(s map[string]any) { s["audio"] = "sub/sample.wav" }},
		{"alternate stream", func(s map[string]any) { s["audio"] = "sample.wav:alternate.wav" }}, {"bad hash", func(s map[string]any) { s["sha256"] = strings.Repeat("z", 64) }},
		{"unknown", func(s map[string]any) { s["extra"] = "bad" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir, s := parakeetDatasetFixture(t)
			tc.mutate(s)
			writeDatasetManifest(t, dir, map[string]any{"version": 1, "samples": []any{s}})
			ds, err := loadParakeetQualityDataset(dir)
			if err == nil {
				ds.Close()
				t.Fatal("accepted invalid manifest")
			}
			if strings.Contains(err.Error(), "two words") {
				t.Fatal("reference leaked")
			}
		})
	}
}
func TestParakeetDatasetManifestValidation(t *testing.T) {
	for _, content := range []string{`{"version":2,"samples":[]}`, `{"version":1,"samples":[]}`, `{"version":1,"samples":null}`, `{"version":1,"samples":[],"extra":1}`, `{"version":1,"samples":[]} {}`, string([]byte{'{', '"', 0xff, '"', ':', '1', '}'})} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		ds, err := loadParakeetQualityDataset(dir)
		if err == nil {
			ds.Close()
			t.Fatal("accepted invalid manifest")
		}
	}
	dir, s := parakeetDatasetFixture(t)
	writeDatasetManifest(t, dir, map[string]any{"version": 1, "samples": []any{s, s}})
	if ds, err := loadParakeetQualityDataset(dir); err == nil {
		ds.Close()
		t.Fatal("duplicate ID accepted")
	}
}
func TestParakeetDatasetFileSafety(t *testing.T) {
	dir, s := parakeetDatasetFixture(t)
	writeDatasetManifest(t, dir, map[string]any{"version": 1, "samples": []any{s}})
	ds, err := loadParakeetQualityDataset(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	if err := os.Remove(filepath.Join(dir, "sample.wav")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("manifest.json", filepath.Join(dir, "sample.wav")); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.readAudio(0); err == nil {
		t.Fatal("symlink accepted")
	}
	if _, err := ds.readAudio(-1); err == nil {
		t.Fatal("invalid index accepted")
	}
}

func TestParakeetDatasetLimitsAndMissingFiles(t *testing.T) {
	dir, s := parakeetDatasetFixture(t)
	many := make([]any, parakeetSampleLimit+1)
	for i := range many {
		many[i] = s
	}
	writeDatasetManifest(t, dir, map[string]any{"version": 1, "samples": many})
	if ds, err := loadParakeetQualityDataset(dir); err == nil {
		ds.Close()
		t.Fatal("too many samples accepted")
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), make([]byte, parakeetManifestLimit+1), 0600); err != nil {
		t.Fatal(err)
	}
	if ds, err := loadParakeetQualityDataset(dir); err == nil {
		ds.Close()
		t.Fatal("oversized manifest accepted")
	}
	writeDatasetManifest(t, dir, map[string]any{"version": 1, "samples": []any{s}})
	ds, err := loadParakeetQualityDataset(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	f, err := os.OpenFile(filepath.Join(dir, "sample.wav"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(parakeetAudioLimit + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.readAudio(0); err == nil {
		t.Fatal("oversized audio accepted")
	}
	if err := os.Remove(filepath.Join(dir, "sample.wav")); err != nil {
		t.Fatal(err)
	}
	if _, err := ds.readAudio(0); err == nil {
		t.Fatal("missing audio accepted")
	}
	if _, err := loadParakeetQualityDataset(""); err == nil {
		t.Fatal("empty directory accepted")
	}
}
