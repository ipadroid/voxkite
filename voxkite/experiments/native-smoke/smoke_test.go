package nativesmoke

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestResolvePaths checks the model cache layout without touching the disk.
func TestResolvePaths(t *testing.T) {
	paths := ResolvePaths("/tmp/cache")

	cases := []struct {
		name string
		got  string
		want string
	}{
		{"cache root", paths.CacheRoot, "/tmp/cache"},
		{"sensevoice dir", paths.SenseVoiceDir, filepath.Join("/tmp/cache", SenseVoiceDirName)},
		{"sensevoice model", paths.SenseVoiceModel, filepath.Join("/tmp/cache", SenseVoiceDirName, SenseVoiceModelFile)},
		{"sensevoice tokens", paths.SenseVoiceTokens, filepath.Join("/tmp/cache", SenseVoiceDirName, SenseVoiceTokensFile)},
		{"silero model", paths.SileroVADModel, filepath.Join("/tmp/cache", SileroVADDirName, SileroVADModelFile)},
		{"vad fixture", paths.VADFixtureWAV, filepath.Join("/tmp/cache", FixturesDirName, VADFixtureWAVFile)},
	}
	for _, tc := range cases {
		if tc.got != tc.want {
			t.Errorf("%s = %q, want %q", tc.name, tc.got, tc.want)
		}
	}

	fixture := paths.SenseVoiceFixtureWAV("en")
	want := filepath.Join("/tmp/cache", SenseVoiceDirName, SenseVoiceTestWAVDirName, "en.wav")
	if fixture != want {
		t.Errorf("SenseVoiceFixtureWAV(en) = %q, want %q", fixture, want)
	}
}

// TestCacheRootFromEnv checks that an unset cache root is an error rather
// than a silently guessed path.
func TestCacheRootFromEnv(t *testing.T) {
	t.Setenv(EnvModelCache, "")
	if _, err := CacheRootFromEnv(); err == nil {
		t.Fatalf("CacheRootFromEnv() error = nil, want an error when %s is unset", EnvModelCache)
	}

	t.Setenv(EnvModelCache, "/tmp/cache")
	root, err := CacheRootFromEnv()
	if err != nil {
		t.Fatalf("CacheRootFromEnv() error = %v", err)
	}
	if root != "/tmp/cache" {
		t.Errorf("CacheRootFromEnv() = %q, want %q", root, "/tmp/cache")
	}
}

// TestMissingReportsAbsentFiles checks that Missing lists the files that are
// not on disk.
func TestMissingReportsAbsentFiles(t *testing.T) {
	dir := t.TempDir()
	paths := ResolvePaths(dir)

	missing := paths.Missing()
	if len(missing) != 4 {
		t.Fatalf("Missing() = %v, want 4 entries", missing)
	}

	for _, name := range []string{SenseVoiceModelFile, SenseVoiceTokensFile, SileroVADModelFile, VADFixtureWAVFile} {
		found := false
		for _, entry := range missing {
			if strings.Contains(entry, name) {
				found = true
			}
		}
		if !found {
			t.Errorf("Missing() does not mention %q: %v", name, missing)
		}
	}
}

// TestRecognizeSenseVoice decodes the upstream sample recordings with the
// real model. It skips when the model cache is absent.
func TestRecognizeSenseVoice(t *testing.T) {
	paths := requireModelCache(t)

	opts := SenseVoiceOptions{
		Model:      paths.SenseVoiceModel,
		Tokens:     paths.SenseVoiceTokens,
		NumThreads: 1,
		UseITN:     1,
	}

	for _, name := range []string{"en", "zh"} {
		wav := paths.SenseVoiceFixtureWAV(name)
		if _, err := os.Stat(wav); err != nil {
			t.Skipf("sample recording %s is absent: %v", wav, err)
		}

		result, err := RecognizeSenseVoice(opts, wav)
		if err != nil {
			t.Fatalf("RecognizeSenseVoice(%s) error = %v", wav, err)
		}
		if strings.TrimSpace(result.Text) == "" {
			t.Errorf("RecognizeSenseVoice(%s) text is empty", wav)
		}
		if result.NumSamples == 0 {
			t.Errorf("RecognizeSenseVoice(%s) decoded %d samples, want > 0", wav, result.NumSamples)
		}
		if result.SampleRate != 16000 {
			t.Errorf("RecognizeSenseVoice(%s) sample rate = %d, want 16000", wav, result.SampleRate)
		}
		t.Logf("%s -> %q", name, result.Text)
	}
}

// TestRecognizeSenseVoiceRejectsMissingInputs checks the error paths.
func TestRecognizeSenseVoiceRejectsMissingInputs(t *testing.T) {
	if _, err := RecognizeSenseVoice(SenseVoiceOptions{}, "x.wav"); err == nil {
		t.Fatal("RecognizeSenseVoice() error = nil, want an error for empty options")
	}
	if _, err := RecognizeSenseVoice(SenseVoiceOptions{Model: "m", Tokens: "t"}, "does-not-exist.wav"); err == nil {
		t.Fatal("RecognizeSenseVoice() error = nil, want an error for a missing wave file")
	}
}

// requireModelCache skips the test when the model cache is not available and
// returns the resolved paths otherwise.
func requireModelCache(t *testing.T) Paths {
	t.Helper()

	root, err := CacheRootFromEnv()
	if err != nil {
		t.Skipf("skipping: %v", err)
	}
	paths := ResolvePaths(root)
	if missing := paths.Missing(); len(missing) > 0 {
		t.Skipf("skipping: model cache %s is incomplete: %s", root, strings.Join(missing, ", "))
	}
	return paths
}
