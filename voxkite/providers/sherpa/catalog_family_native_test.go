//go:build native && cgo

package sherpa

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	catalogmodel "github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Opt in with an isolated, read-only copy of the listed artifacts. Never
// search a user's cache, grant local trust or fetch weights in a unit test.
func TestCatalogFamilyNativeAliases(t *testing.T) {
	root := os.Getenv("VOXKITE_ASR_FAMILY_FIXTURES")
	if root == "" {
		t.Skip("VOXKITE_ASR_FAMILY_FIXTURES is not configured")
	}
	catalog, err := catalogmodel.Load(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	check := func(entry catalogmodel.Entry, name string) string {
		t.Helper()
		path := filepath.Join(root, entry.ID, name)
		for _, f := range entry.Files {
			if f.RelativePath != name {
				continue
			}
			file, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			hash := sha256.New()
			n, err := io.Copy(hash, file)
			if closeErr := file.Close(); closeErr != nil {
				t.Fatal(closeErr)
			}
			if err != nil || n != f.Size || fmt.Sprintf("%x", hash.Sum(nil)) != f.SHA256 {
				t.Fatalf("fixture mismatch: %s", name)
			}
			return path
		}
		t.Fatalf("unlisted fixture: %s", name)
		return ""
	}
	sense, _ := catalog.Find(SenseVoiceModelID, "")
	samples := readFixture(t, check(sense, "test_wavs/zh.wav"))
	for i, id := range []string{XASRZipformerModelID, "x-asr-160ms-streaming-zipformer-zh-en-punct-int8", "x-asr-480ms-streaming-zipformer-zh-en-punct-int8"} {
		t.Run(id, func(t *testing.T) {
			entry, ok := catalog.Find(id, "")
			if !ok || entry.Verification == catalogmodel.VerificationBlocked {
				t.Fatal("missing or blocked model")
			}
			for _, f := range entry.Files {
				check(entry, f.RelativePath)
			}
			options, err := entry.ZipformerOptions()
			if err != nil {
				t.Fatal(err)
			}
			spec := speech.ModelSpec{ID: fmt.Sprintf("fixture-future-%d", i), Version: "fixture-v2", Path: filepath.Join(root, id), Options: options}
			ctx := context.Background()
			var result string
			if !entry.IsOnlineASR() {
				provider := NewProvider(Options{ITN: true})
				caps, err := provider.CapabilitiesForSpec(spec)
				if err != nil || caps.ID != spec.ID {
					t.Fatalf("unexpected alias capabilities: %+v: %v", caps, err)
				}
				loaded, err := provider.Load(ctx, spec)
				if err != nil {
					t.Fatal(err)
				}
				defer loaded.Close()
				seg, err := loaded.Decode(ctx, samples, asr.DecodeOptions{Language: "auto"})
				if err != nil {
					t.Fatal(err)
				}
				result = seg.Text
			} else {
				loaded, err := NewOnlineProvider().Load(ctx, spec)
				if err != nil {
					t.Fatal(err)
				}
				defer loaded.Close()
				stream, err := loaded.NewStream(ctx, asr.DecodeOptions{})
				if err != nil {
					t.Fatal(err)
				}
				defer stream.Close()
				for offset := 0; offset < len(samples.Samples); offset += 1600 {
					b := samples
					b.StartSample = int64(offset)
					b.Samples = samples.Samples[offset:min(offset+1600, len(samples.Samples))]
					if err := stream.Feed(ctx, b); err != nil {
						t.Fatal(err)
					}
					available, err := stream.DecodeAvailable(ctx)
					if err != nil {
						t.Fatal(err)
					}
					for _, seg := range available {
						result += seg.Text
					}
				}
				final, err := stream.Finish(ctx)
				if err != nil {
					t.Fatal(err)
				}
				result += final.Text
			}
			if strings.TrimSpace(result) == "" {
				t.Fatal("no transcription from verified fixture")
			}
			t.Logf("alias %s: %q", spec.ID, result)
		})
	}
}
