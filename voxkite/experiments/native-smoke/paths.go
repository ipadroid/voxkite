package nativesmoke

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvModelCache is the environment variable holding the root directory of the
// downloaded models. It is never a path inside the repository: model files are
// large binaries that must not be committed.
const EnvModelCache = "VOXKITE_MODEL_CACHE"

// Cache layout constants. They mirror the layout produced by
// voxkite/scripts/fetch-models.sh.
const (
	// SenseVoiceDirName is the cache sub-directory holding the SenseVoice INT8
	// model.
	SenseVoiceDirName = "sensevoice-int8-2024-07-17"
	// SenseVoiceModelFile is the SenseVoice INT8 ONNX file name.
	SenseVoiceModelFile = "model.int8.onnx"
	// SenseVoiceTokensFile is the SenseVoice tokens file name.
	SenseVoiceTokensFile = "tokens.txt"
	// SenseVoiceTestWAVDirName is the cache sub-directory holding the
	// upstream SenseVoice sample recordings.
	SenseVoiceTestWAVDirName = "test_wavs"
	// SileroVADDirName is the cache sub-directory holding the Silero VAD model.
	SileroVADDirName = "silero-vad"
	// SileroVADModelFile is the Silero VAD ONNX file name.
	SileroVADModelFile = "silero_vad.onnx"
	// FixturesDirName is the cache sub-directory holding upstream sample
	// recordings that do not belong to a specific model.
	FixturesDirName = "fixtures"
	// VADFixtureWAVFile is the upstream sample recording used by the VAD
	// probe.
	VADFixtureWAVFile = "test_silero_vad.wav"
)

// Paths holds the resolved locations of every file the smoke checks read.
type Paths struct {
	// CacheRoot is the directory named by VOXKITE_MODEL_CACHE.
	CacheRoot string
	// SenseVoiceDir is the directory holding the SenseVoice model files.
	SenseVoiceDir string
	// SenseVoiceModel is the absolute path of the SenseVoice ONNX model.
	SenseVoiceModel string
	// SenseVoiceTokens is the absolute path of the SenseVoice tokens file.
	SenseVoiceTokens string
	// SileroVADModel is the absolute path of the Silero VAD ONNX model.
	SileroVADModel string
	// VADFixtureWAV is the absolute path of the VAD sample recording.
	VADFixtureWAV string
}

// ResolvePaths returns the model locations inside cacheRoot. It does not touch
// the file system; use Missing to find out which of them are absent.
func ResolvePaths(cacheRoot string) Paths {
	senseVoiceDir := filepath.Join(cacheRoot, SenseVoiceDirName)
	return Paths{
		CacheRoot:        cacheRoot,
		SenseVoiceDir:    senseVoiceDir,
		SenseVoiceModel:  filepath.Join(senseVoiceDir, SenseVoiceModelFile),
		SenseVoiceTokens: filepath.Join(senseVoiceDir, SenseVoiceTokensFile),
		SileroVADModel:   filepath.Join(cacheRoot, SileroVADDirName, SileroVADModelFile),
		VADFixtureWAV:    filepath.Join(cacheRoot, FixturesDirName, VADFixtureWAVFile),
	}
}

// SenseVoiceFixtureWAV returns the absolute path of an upstream SenseVoice
// sample recording, for example "en" or "zh".
func (p Paths) SenseVoiceFixtureWAV(name string) string {
	return filepath.Join(p.CacheRoot, SenseVoiceDirName, SenseVoiceTestWAVDirName, name+".wav")
}

// Missing returns the list of required files that are absent from disk. An
// empty result means the model cache is complete.
func (p Paths) Missing() []string {
	required := []struct {
		path string
		what string
	}{
		{p.SenseVoiceModel, "SenseVoice model"},
		{p.SenseVoiceTokens, "SenseVoice tokens"},
		{p.SileroVADModel, "Silero VAD model"},
		{p.VADFixtureWAV, "VAD sample recording"},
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
// guessing a cache location would make the smoke checks unreproducible.
func CacheRootFromEnv() (string, error) {
	root := os.Getenv(EnvModelCache)
	if root == "" {
		return "", fmt.Errorf("%s is not set; run voxkite/scripts/fetch-models.sh first", EnvModelCache)
	}
	return root, nil
}
