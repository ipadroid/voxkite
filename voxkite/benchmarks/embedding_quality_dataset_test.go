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

func datasetFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{}
	for _, p := range []string{"dev", "holdout"} {
		data := map[string]string{
			p + ".cleanup.jsonl":   `{"id":"c-` + p + `","language":"en","raw":"raw","gold":"gold","allowed_variants":[],"protected_values":[],"tags":[],"source":"synthetic","license":"test"}` + "\n",
			p + ".documents.jsonl": `{"id":"d-` + p + `","text":"document","domain":"test"}` + "\n",
			p + ".queries.jsonl":   `{"id":"q-` + p + `","text":"query","domain":"test","language":"en","relevance":{"d-` + p + `":2}}` + "\n",
		}
		for name, content := range data {
			writeDatasetFile(t, dir, name, content, files)
		}
	}
	manifest, err := json.Marshal(qualityDatasetManifest{Version: "1", Source: "synthetic", License: "test", Files: files})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "manifest.json"), manifest, 0600); err != nil {
		t.Fatal(err)
	}
	return dir
}
func writeDatasetFile(t *testing.T, dir, name, content string, files map[string]string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	h := sha256.Sum256([]byte(content))
	files[name] = hex.EncodeToString(h[:])
}
func rewriteFixture(t *testing.T, dir, name, content string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m qualityDatasetManifest
	if err = json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	writeDatasetFile(t, dir, name, content, m.Files)
	b, err = json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
}
func TestQualityDataset(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		d, skip, err := loadQualityDataset(datasetFixture(t), true, false)
		if err != nil || skip || len(d.Dev.Queries) != 1 || len(d.Holdout.Documents) != 1 {
			t.Fatalf("dataset=%+v skip=%v err=%v", d, skip, err)
		}
	})
	t.Run("missing", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "absent")
		_, skip, err := loadQualityDataset(p, false, false)
		if err != nil || !skip {
			t.Fatalf("skip=%v err=%v", skip, err)
		}
		for _, args := range [][2]bool{{true, false}, {false, true}} {
			_, skip, err = loadQualityDataset(p, args[0], args[1])
			if err == nil || skip {
				t.Fatalf("skip=%v err=%v", skip, err)
			}
		}
	})
	for _, tc := range []struct{ name, file, content string }{
		{"invalid utf8", "dev.documents.jsonl", string([]byte{0xff})},
		{"invalid json", "dev.documents.jsonl", "{\n"},
		{"cross partition", "dev.queries.jsonl", `{"id":"q-dev","text":"q","domain":"test","language":"en","relevance":{"d-holdout":2}}` + "\n"},
		{"null grade", "dev.queries.jsonl", `{"id":"q-dev","text":"q","domain":"test","language":"en","relevance":{"d-dev":null}}` + "\n"},
		{"no positive", "dev.queries.jsonl", `{"id":"q-dev","text":"q","domain":"test","language":"en","relevance":{"d-dev":0}}` + "\n"},
		{"duplicate across partitions", "holdout.documents.jsonl", `{"id":"d-dev","text":"d","domain":"test"}` + "\n"},
		{"missing license", "dev.cleanup.jsonl", `{"id":"c","language":"en","raw":"r","gold":"g","source":"s"}` + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := datasetFixture(t)
			rewriteFixture(t, dir, tc.file, tc.content)
			if _, _, err := loadQualityDataset(dir, true, false); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	t.Run("hash mismatch", func(t *testing.T) {
		dir := datasetFixture(t)
		if err := os.WriteFile(filepath.Join(dir, "dev.documents.jsonl"), []byte("changed"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := loadQualityDataset(dir, true, false); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("missing file", func(t *testing.T) {
		dir := datasetFixture(t)
		if err := os.Remove(filepath.Join(dir, "dev.documents.jsonl")); err != nil {
			t.Fatal(err)
		}
		if _, skip, err := loadQualityDataset(dir, false, false); err == nil || skip {
			t.Fatalf("skip=%v err=%v", skip, err)
		}
	})
	t.Run("path component", func(t *testing.T) {
		dir := datasetFixture(t)
		b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		b = []byte(strings.Replace(string(b), "dev.documents.jsonl", "../dev.documents.jsonl", 1))
		if err = os.WriteFile(filepath.Join(dir, "manifest.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, _, err = loadQualityDataset(dir, true, false); err == nil {
			t.Fatal("expected error")
		}
	})
}
