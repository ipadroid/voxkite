package ttssmoke

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvModelCache is the environment variable holding the root of the Voxkite
// model cache. It is never a path inside the repository.
const EnvModelCache = "VOXKITE_MODEL_CACHE"

// KokoroDirName is the cache sub-directory that holds the Kokoro model, as
// produced by voxkite/scripts/fetch-tts-models.sh.
const KokoroDirName = "kokoro-int8-multi-lang-v1_1"

// File names inside the Kokoro model directory.
const (
	// KokoroModelFile is the INT8 ONNX model of the Kokoro v1.1 model.
	KokoroModelFile = "model.int8.onnx"
	// KokoroVoicesFile holds the speaker embeddings of the model.
	KokoroVoicesFile = "voices.bin"
	// KokoroTokensFile maps the phoneme symbols of the model.
	KokoroTokensFile = "tokens.txt"
	// KokoroLexiconUSENFile is the English (US) pronunciation lexicon.
	KokoroLexiconUSENFile = "lexicon-us-en.txt"
	// KokoroLexiconZHFile is the Chinese pronunciation lexicon.
	KokoroLexiconZHFile = "lexicon-zh.txt"
	// KokoroLicenseFile is the license of the model archive.
	KokoroLicenseFile = "LICENSE"
	// KokoroESpeakDataDir holds the espeak-ng voice data.
	KokoroESpeakDataDir = "espeak-ng-data"
)

// Paths holds the resolved locations of the Kokoro model files.
type Paths struct {
	// CacheRoot is the directory named by VOXKITE_MODEL_CACHE.
	CacheRoot string
	// KokoroDir is the directory holding the Kokoro model files.
	KokoroDir string
	// Model is the absolute path of the ONNX model.
	Model string
	// Voices is the absolute path of the voices file.
	Voices string
	// Tokens is the absolute path of the tokens file.
	Tokens string
	// LexiconUSEN is the absolute path of the English lexicon.
	LexiconUSEN string
	// LexiconZH is the absolute path of the Chinese lexicon.
	LexiconZH string
	// License is the absolute path of the license file.
	License string
	// ESpeakDataDir is the absolute path of the espeak-ng data directory.
	ESpeakDataDir string
}

// ResolvePaths returns the Kokoro model locations inside cacheRoot. It does
// not touch the file system; use Missing to find out which files are absent.
func ResolvePaths(cacheRoot string) Paths {
	dir := filepath.Join(cacheRoot, KokoroDirName)
	return Paths{
		CacheRoot:     cacheRoot,
		KokoroDir:     dir,
		Model:         filepath.Join(dir, KokoroModelFile),
		Voices:        filepath.Join(dir, KokoroVoicesFile),
		Tokens:        filepath.Join(dir, KokoroTokensFile),
		LexiconUSEN:   filepath.Join(dir, KokoroLexiconUSENFile),
		LexiconZH:     filepath.Join(dir, KokoroLexiconZHFile),
		License:       filepath.Join(dir, KokoroLicenseFile),
		ESpeakDataDir: filepath.Join(dir, KokoroESpeakDataDir),
	}
}

// Lexicon returns the comma separated lexicon list the sherpa-onnx Kokoro
// model configuration expects.
func (p Paths) Lexicon() string {
	return p.LexiconUSEN + "," + p.LexiconZH
}

// Missing returns the list of required files that are absent from disk. An
// empty result means the Kokoro model is present.
func (p Paths) Missing() []string {
	required := []struct {
		path string
		what string
	}{
		{p.Model, "Kokoro ONNX model"},
		{p.Voices, "Kokoro voices"},
		{p.Tokens, "Kokoro tokens"},
		{p.LexiconUSEN, "English lexicon"},
		{p.LexiconZH, "Chinese lexicon"},
	}

	var missing []string
	for _, item := range required {
		if _, err := os.Stat(item.path); err != nil {
			missing = append(missing, fmt.Sprintf("%s (%s)", item.path, item.what))
		}
	}
	return missing
}

// CacheRootFromEnv returns the model cache root named by VOXKITE_MODEL_CACHE.
// It returns an error when the variable is unset or empty, because silently
// guessing a cache location would make the smoke check unreproducible.
func CacheRootFromEnv() (string, error) {
	root := os.Getenv(EnvModelCache)
	if root == "" {
		return "", fmt.Errorf("%s is not set; run voxkite/scripts/fetch-tts-models.sh first", EnvModelCache)
	}
	return root, nil
}
