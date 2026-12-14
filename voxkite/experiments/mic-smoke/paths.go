package micsmoke

import (
	"fmt"
	"os"
	"path/filepath"
)

// EnvModelCache is the environment variable holding the root of the Voxkite
// model and capture cache. Recordings are written below it so that no audio
// ever lands inside the repository.
const EnvModelCache = "VOXKITE_MODEL_CACHE"

// MicSmokeDirName is the cache sub-directory that holds the recordings
// produced by this experiment.
const MicSmokeDirName = "mic-smoke"

// DefaultCacheRoot returns the cache root used when the environment does not
// name one. It matches the default of voxkite/scripts/fetch-models.sh.
func DefaultCacheRoot() string {
	return filepath.Join(homeDir(), "Library", "Caches", "voxkite", "models")
}

// homeDir returns the user home directory, or an empty string when it cannot
// be determined.
func homeDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return home
}

// CacheRootFromEnv returns the cache root named by VOXKITE_MODEL_CACHE. It
// returns an error when the variable is unset or empty, because silently
// guessing a cache location would make the capture unreproducible.
func CacheRootFromEnv() (string, error) {
	root := os.Getenv(EnvModelCache)
	if root == "" {
		return "", fmt.Errorf("%s is not set; set it to the directory that holds the Voxkite model cache", EnvModelCache)
	}
	return root, nil
}

// OutputDir returns the directory that holds the recordings of this
// experiment inside cacheRoot.
func OutputDir(cacheRoot string) string {
	return filepath.Join(cacheRoot, MicSmokeDirName)
}

// OutputPath returns the full path of the recording file with the given base
// name inside the recording directory of cacheRoot.
func OutputPath(cacheRoot, name string) string {
	return filepath.Join(OutputDir(cacheRoot), name)
}
