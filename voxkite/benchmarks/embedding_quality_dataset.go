package benchmarks

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type qualityDatasetManifest struct {
	Version string            `json:"version"`
	Source  string            `json:"source"`
	License string            `json:"license"`
	Files   map[string]string `json:"files"`
}
type qualityCleanup struct {
	ID              string   `json:"id"`
	Language        string   `json:"language"`
	Raw             string   `json:"raw"`
	Gold            string   `json:"gold"`
	AllowedVariants []string `json:"allowed_variants"`
	ProtectedValues []string `json:"protected_values"`
	Tags            []string `json:"tags"`
	Source          string   `json:"source"`
	License         string   `json:"license"`
}
type qualityDatasetDocument struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Domain string `json:"domain"`
}
type qualityDatasetQuery struct {
	ID        string         `json:"id"`
	Text      string         `json:"text"`
	Domain    string         `json:"domain"`
	Language  string         `json:"language"`
	Relevance map[string]int `json:"relevance"`
}
type qualityDatasetPartition struct {
	Cleanup   []qualityCleanup
	Documents []qualityDatasetDocument
	Queries   []qualityDatasetQuery
}
type qualityDataset struct {
	Manifest     qualityDatasetManifest
	Dev, Holdout qualityDatasetPartition
}

// skip is true only for an absent implicit directory in non-strict mode.
func loadQualityDataset(dir string, explicit, strict bool) (qualityDataset, bool, error) {
	var out qualityDataset
	info, err := os.Stat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit && !strict {
			return out, true, nil
		}
		return out, false, fmt.Errorf("dataset directory: %w", err)
	}
	if !info.IsDir() {
		return out, false, fmt.Errorf("dataset path is not a directory")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return out, false, fmt.Errorf("manifest: %w", err)
	}
	if !utf8.Valid(raw) {
		return out, false, fmt.Errorf("manifest: invalid UTF-8")
	}
	if err = json.Unmarshal(raw, &out.Manifest); err != nil {
		return out, false, fmt.Errorf("manifest: %w", err)
	}
	m := out.Manifest
	if blank(m.Version) || blank(m.Source) || blank(m.License) {
		return out, false, fmt.Errorf("manifest requires version, source and license")
	}
	names := []string{"dev.cleanup.jsonl", "dev.documents.jsonl", "dev.queries.jsonl", "holdout.cleanup.jsonl", "holdout.documents.jsonl", "holdout.queries.jsonl"}
	if len(m.Files) != len(names) {
		return out, false, fmt.Errorf("manifest must list exactly six files")
	}
	for name := range m.Files {
		if filepath.IsAbs(name) || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			return out, false, fmt.Errorf("invalid filename %q", name)
		}
	}
	ids := map[string]map[string]bool{"cleanup": {}, "documents": {}, "queries": {}}
	for _, name := range names {
		hash, ok := m.Files[name]
		if !ok || len(hash) != 64 || strings.ToLower(hash) != hash {
			return out, false, fmt.Errorf("invalid SHA-256 for %s", name)
		}
		decoded, e := hex.DecodeString(hash)
		if e != nil || len(decoded) != sha256.Size {
			return out, false, fmt.Errorf("invalid SHA-256 for %s", name)
		}
		path := filepath.Join(dir, name)
		info, e := os.Lstat(path)
		if e != nil {
			return out, false, fmt.Errorf("%s: %w", name, e)
		}
		if !info.Mode().IsRegular() {
			return out, false, fmt.Errorf("%s: not a regular file", name)
		}
		b, e := os.ReadFile(path)
		if e != nil {
			return out, false, fmt.Errorf("%s: %w", name, e)
		}
		sum := sha256.Sum256(b)
		if !bytes.Equal(sum[:], decoded) {
			return out, false, fmt.Errorf("%s: SHA-256 mismatch", name)
		}
		if !utf8.Valid(b) {
			return out, false, fmt.Errorf("%s: invalid UTF-8", name)
		}
		part := &out.Dev
		if strings.HasPrefix(name, "holdout.") {
			part = &out.Holdout
		}
		kind := strings.Split(name, ".")[1]
		e = readQualityLines(b, func(line []byte) error {
			switch kind {
			case "cleanup":
				var x qualityCleanup
				if e := json.Unmarshal(line, &x); e != nil {
					return e
				}
				if blank(x.ID) || blank(x.Language) || blank(x.Raw) || blank(x.Gold) || blank(x.Source) || blank(x.License) {
					return fmt.Errorf("cleanup missing required fields")
				}
				if ids[kind][x.ID] {
					return fmt.Errorf("duplicate ID %q", x.ID)
				}
				ids[kind][x.ID] = true
				part.Cleanup = append(part.Cleanup, x)
			case "documents":
				var x qualityDatasetDocument
				if e := json.Unmarshal(line, &x); e != nil {
					return e
				}
				if blank(x.ID) || blank(x.Text) || blank(x.Domain) {
					return fmt.Errorf("document missing required fields")
				}
				if ids[kind][x.ID] {
					return fmt.Errorf("duplicate ID %q", x.ID)
				}
				ids[kind][x.ID] = true
				part.Documents = append(part.Documents, x)
			case "queries":
				var grades struct {
					Relevance map[string]json.RawMessage `json:"relevance"`
				}
				if e := json.Unmarshal(line, &grades); e != nil {
					return e
				}
				for _, rawGrade := range grades.Relevance {
					var grade int
					if bytes.Equal(rawGrade, []byte("null")) {
						return fmt.Errorf("invalid relevance grade")
					}
					if e := json.Unmarshal(rawGrade, &grade); e != nil || grade < 0 || grade > 2 {
						return fmt.Errorf("invalid relevance grade")
					}
				}
				var x qualityDatasetQuery
				if e := json.Unmarshal(line, &x); e != nil {
					return e
				}
				if blank(x.ID) || blank(x.Text) || blank(x.Domain) || blank(x.Language) {
					return fmt.Errorf("query missing required fields")
				}
				if ids[kind][x.ID] {
					return fmt.Errorf("duplicate ID %q", x.ID)
				}
				ids[kind][x.ID] = true
				part.Queries = append(part.Queries, x)
			}
			return nil
		})
		if e != nil {
			return out, false, fmt.Errorf("%s: %w", name, e)
		}
	}
	for _, p := range []*qualityDatasetPartition{&out.Dev, &out.Holdout} {
		if len(p.Cleanup) == 0 || len(p.Documents) == 0 || len(p.Queries) == 0 {
			return out, false, fmt.Errorf("empty dataset partition")
		}
		docs := map[string]bool{}
		for _, d := range p.Documents {
			docs[d.ID] = true
		}
		for _, q := range p.Queries {
			positive := false
			for id, grade := range q.Relevance {
				if !docs[id] {
					return out, false, fmt.Errorf("query %q references document %q outside partition", q.ID, id)
				}
				if grade < 0 || grade > 2 {
					return out, false, fmt.Errorf("invalid relevance grade")
				}
				if grade > 0 {
					positive = true
				}
			}
			if !positive {
				return out, false, fmt.Errorf("query %q has no positive relevance", q.ID)
			}
		}
	}
	return out, false, nil
}
func blank(s string) bool { return strings.TrimSpace(s) == "" }
func readQualityLines(b []byte, visit func([]byte) error) error {
	r := bufio.NewReader(bytes.NewReader(b))
	for n := 1; ; n++ {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 {
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				return fmt.Errorf("line %d: empty", n)
			}
			if e := visit(line); e != nil {
				return fmt.Errorf("line %d: %w", n, e)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}
