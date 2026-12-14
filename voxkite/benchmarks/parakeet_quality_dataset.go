package benchmarks

import (
	"crypto/sha256"
	"crypto/subtle"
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

const (
	parakeetManifestLimit = 1 << 20
	parakeetAudioLimit    = 32 << 20
	parakeetSampleLimit   = 512
)

type parakeetDatasetSample struct {
	ID          string `json:"id"`
	Language    string `json:"language"`
	LengthGroup string `json:"length_group"`
	Reference   string `json:"reference"`
	Source      string `json:"source"`
	License     string `json:"license"`
	Audio       string `json:"audio"`
	SHA256      string `json:"sha256"`
}
type parakeetDatasetManifest struct {
	Version int                     `json:"version"`
	Samples []parakeetDatasetSample `json:"samples"`
}
type parakeetQualityDataset struct {
	root    *os.Root
	samples []parakeetDatasetSample
}

// readParakeetFile checks and reads the same open file within the dataset root.
func readParakeetFile(root *os.Root, name string, limit int64) ([]byte, error) {
	entry, err := root.Lstat(name)
	if err != nil || !entry.Mode().IsRegular() {
		return nil, errors.New("cannot open regular file")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|parakeetDatasetOpenFlags, 0)
	if err != nil {
		return nil, errors.New("cannot open regular file")
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if !os.SameFile(entry, info) {
		return nil, errors.New("file changed while opening")
	}
	if info.Size() > limit {
		return nil, errors.New("file exceeds size limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, errors.New("cannot read file")
	}
	if int64(len(data)) > limit {
		return nil, errors.New("file exceeds size limit")
	}
	return data, nil
}

// An empty directory is an error; callers decide whether an absent configuration skips the benchmark.
func loadParakeetQualityDataset(dir string) (*parakeetQualityDataset, error) {
	if strings.TrimSpace(dir) == "" {
		return nil, errors.New("dataset directory is empty")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errors.New("cannot open dataset directory")
	}
	success := false
	defer func() {
		if !success {
			_ = root.Close()
		}
	}()
	data, err := readParakeetFile(root, "manifest.json", parakeetManifestLimit)
	if err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if !utf8.Valid(data) {
		return nil, errors.New("manifest: invalid UTF-8")
	}
	var manifest parakeetDatasetManifest
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&manifest); err != nil {
		return nil, errors.New("manifest: invalid JSON or fields")
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, errors.New("manifest: trailing JSON or data")
	}
	if manifest.Version != 1 || len(manifest.Samples) == 0 || len(manifest.Samples) > parakeetSampleLimit {
		return nil, errors.New("manifest: invalid version or samples")
	}
	ids := make(map[string]bool, len(manifest.Samples))
	for i, s := range manifest.Samples {
		valid := func(v string) bool { return utf8.ValidString(v) && strings.TrimSpace(v) != "" }
		for _, field := range []struct{ name, value string }{{"id", s.ID}, {"language", s.Language}, {"reference", s.Reference}, {"source", s.Source}, {"license", s.License}, {"audio", s.Audio}, {"sha256", s.SHA256}} {
			if !valid(field.value) {
				return nil, fmt.Errorf("sample %d: invalid %s", i, field.name)
			}
		}
		if ids[s.ID] {
			return nil, fmt.Errorf("sample %d: duplicate id", i)
		}
		ids[s.ID] = true
		if s.LengthGroup != "word" && s.LengthGroup != "short" && s.LengthGroup != "long" {
			return nil, fmt.Errorf("sample %d: invalid length_group", i)
		}
		ref := normalizeParakeetText(s.Reference)
		if ref == "" || (s.LengthGroup == "word" && len(strings.Fields(ref)) != 1) {
			return nil, fmt.Errorf("sample %d: invalid reference", i)
		}
		if s.Audio == "." || s.Audio == ".." || filepath.Base(s.Audio) != s.Audio || strings.ContainsAny(s.Audio, `/\:`) || !strings.HasSuffix(s.Audio, ".wav") {
			return nil, fmt.Errorf("sample %d: invalid audio", i)
		}
		hash, err := hex.DecodeString(s.SHA256)
		if err != nil || len(hash) != sha256.Size || len(s.SHA256) != 64 {
			return nil, fmt.Errorf("sample %d: invalid sha256", i)
		}
	}
	success = true
	return &parakeetQualityDataset{root: root, samples: manifest.Samples}, nil
}
func (d *parakeetQualityDataset) Close() error { return d.root.Close() }
func (d *parakeetQualityDataset) readAudio(index int) ([]byte, error) {
	if index < 0 || index >= len(d.samples) {
		return nil, errors.New("invalid sample index")
	}
	s := d.samples[index]
	data, err := readParakeetFile(d.root, s.Audio, parakeetAudioLimit)
	if err != nil {
		return nil, fmt.Errorf("sample %d: audio: %w", index, err)
	}
	expected, err := hex.DecodeString(s.SHA256)
	if err != nil || len(expected) != sha256.Size {
		return nil, fmt.Errorf("sample %d: invalid sha256", index)
	}
	actual := sha256.Sum256(data)
	if subtle.ConstantTimeCompare(expected, actual[:]) != 1 {
		return nil, fmt.Errorf("sample %d: audio sha256 mismatch", index)
	}
	return data, nil
}
