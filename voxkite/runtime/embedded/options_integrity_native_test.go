//go:build native

package embedded

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

// The context callback is read by the test-only Store overlay documented in
// evidence/R31-10.md. Without the overlay, this test still exercises native ASR.
type integrityStage struct {
	name, id    string
	wall        time.Duration
	verifyStart time.Time
	beforeOpen  time.Duration
	verifyWall  time.Duration
	hashWall    time.Duration
	hashBytes   int64
}

type integrityResolver struct {
	CatalogResolver
	mu     sync.Mutex
	stages []integrityStage
}

func (r *integrityResolver) measure(ctx context.Context, name, id string) (context.Context, func()) {
	started := time.Now()
	stage := integrityStage{name: name, id: id}
	ctx = context.WithValue(ctx, "voxkite-r31-10-probe", func(start time.Time, beforeOpen, wall, hashWall time.Duration, n int64) {
		stage.verifyStart, stage.beforeOpen, stage.verifyWall = start, beforeOpen, wall
		stage.hashWall, stage.hashBytes = hashWall, n
	})
	return ctx, func() {
		stage.wall = time.Since(started)
		r.mu.Lock()
		r.stages = append(r.stages, stage)
		r.mu.Unlock()
	}
}

func (r *integrityResolver) resolveIdentity(ctx context.Context, id string) (speech.ModelSpec, string, string, error) {
	ctx, done := r.measure(ctx, "resolve", id)
	defer done()
	return r.CatalogResolver.resolveIdentity(ctx, id)
}

func (r *integrityResolver) guardLoad(ctx context.Context, spec speech.ModelSpec) (func(), error) {
	ctx, done := r.measure(ctx, "guard", spec.ID)
	defer done()
	return r.CatalogResolver.guardLoad(ctx, spec)
}

func TestNativeCatalogIntegrityMeasurements(t *testing.T) {
	source := os.Getenv("VOXKITE_R31_STORE")
	if source == "" {
		t.Skip("set VOXKITE_R31_STORE to run against a private copy of installed SenseVoice and Silero")
	}
	if !filepath.IsAbs(source) {
		t.Fatal("VOXKITE_R31_STORE must be an absolute path")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	catalog, err := model.Load("../../models/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	const sense, silero = sherpa.SenseVoiceModelID, sherpa.SileroVADModelID
	for _, id := range []string{sense, silero} {
		entry, ok := catalog.Find(id, "")
		if !ok {
			t.Fatalf("catalog missing %s", id)
		}
		dst := store.Dir(id, entry.Version)
		if err := os.CopyFS(dst, os.DirFS(filepath.Join(source, id, entry.Version))); err != nil {
			t.Fatal(err)
		}
	}
	entry, _ := catalog.Find(sense, "")
	dir := store.Dir(sense, entry.Version)
	wav, err := os.ReadFile(filepath.Join(dir, "test_wavs/en.wav"))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("fixture=%s/%s/test_wavs/en.wav sha256=%x wav_bytes=%d", sense, entry.Version, sha256.Sum256(wav), len(wav))

	resolver := &integrityResolver{CatalogResolver: CatalogResolver{Catalog: catalog, Store: store}}
	rt := newTestRuntime(t, func(o *Options) {
		o.Resolver = resolver
		o.ASR = sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"})
		o.VAD = sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"})
		o.Config.ASR.Provider, o.Config.ASR.Model, o.Config.ASR.Language = "sherpa", sense, "en"
		o.Config.VAD.Provider, o.VADModelID = "sherpa", silero
	})

	type result struct {
		raw string
		err error
	}
	request := func() result {
		response, err := rt.Transcribe(ctx, speech.TranscribeRequest{
			Model: sense, Language: "en", Mode: speech.ModeRaw, Audio: bytes.NewReader(wav),
		})
		return result{strings.TrimSpace(response.RawText), err}
	}
	requireProbe := os.Getenv("VOXKITE_R31_PROBE") == "1"
	var reference string
	run := func(phase string, requests, wantGuards int, wantCode speech.Code) {
		t.Helper()
		start := make(chan struct{})
		results := make(chan result, requests)
		for range requests {
			go func() {
				<-start
				results <- request()
			}()
		}
		phaseStart := time.Now()
		close(start)
		for range requests {
			got := <-results
			if wantCode != "" {
				guardCode(t, got.err, wantCode)
				t.Logf("phase=%s code=%s", phase, speech.CodeOf(got.err))
				continue
			}
			if got.err != nil || got.raw == "" {
				t.Fatalf("%s: raw=%q error=%v", phase, got.raw, got.err)
			}
			if reference == "" {
				reference = got.raw
				t.Logf("transcript=%q", reference)
			}
			if got.raw != reference {
				t.Fatalf("%s: raw=%q differs from cold response %q", phase, got.raw, reference)
			}
		}
		t.Logf("phase=%s requests=%d wall=%s", phase, requests, time.Since(phaseStart))

		resolver.mu.Lock()
		stages := resolver.stages
		resolver.stages = nil
		resolver.mu.Unlock()
		guards, resolves := 0, 0
		for _, s := range stages {
			if requireProbe && s.verifyStart.IsZero() && wantCode == "" {
				t.Fatalf("%s: missing probe for %s %s", phase, s.id, s.name)
			}
			t.Logf("phase=%s model=%s stage=%s wall=%s verify_start=%s before_open=%s verify=%s hash=%s SHA_bytes=%d",
				phase, s.id, s.name, s.wall, s.verifyStart.Sub(phaseStart), s.beforeOpen, s.verifyWall, s.hashWall, s.hashBytes)
			if s.id != sense {
				continue
			}
			switch s.name {
			case "guard":
				guards++
			case "resolve":
				resolves++
			}
			if requireProbe && wantCode == "" {
				var expected int64
				for _, file := range entry.Files {
					expected += file.Size
				}
				if s.hashBytes != expected {
					t.Fatalf("%s: %s SHA bytes = %d, want %d", phase, s.name, s.hashBytes, expected)
				}
			}
		}
		if guards != wantGuards || resolves != requests {
			t.Fatalf("%s: SenseVoice resolves=%d guards=%d, want %d and %d", phase, resolves, guards, requests, wantGuards)
		}
	}

	run("cold", 1, 1, "")
	for _, phase := range []string{"hot-1", "hot-2", "hot-3"} {
		run(phase, 1, 0, "")
	}
	run("parallel-hot", 3, 0, "")

	artifact := filepath.Join(dir, "model.int8.onnx")
	info, err := os.Stat(artifact)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.OpenFile(artifact, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil {
			t.Error(err)
		}
	})
	original := make([]byte, 1)
	if _, err := file.ReadAt(original, 0); err != nil {
		t.Fatal(err)
	}
	edit := func(data []byte) {
		t.Helper()
		if _, err := file.WriteAt(data, 0); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(artifact, info.ModTime(), info.ModTime()); err != nil {
			t.Fatal(err)
		}
		actual, err := file.Stat()
		if err != nil || actual.Size() != info.Size() || !actual.ModTime().Equal(info.ModTime()) {
			t.Fatalf("size or mtime changed after replacement: %v (%v)", actual, err)
		}
	}
	edit([]byte{original[0] ^ 1})
	run("tampered", 1, 0, speech.CodeModelNotReady)
	edit(original)
	run("restored", 1, 0, "")
	if err := rt.UnloadModel(ctx, sense); err != nil {
		t.Fatal(err)
	}
	run("reloaded", 1, 1, "")
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
}
