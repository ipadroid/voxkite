//go:build native

package embedded

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	core "github.com/ipadroid/voxkite/internal/embedding"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	embedprovider "github.com/ipadroid/voxkite/providers/embedding"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

func TestNativeSharedColdLoads(t *testing.T) {
	store, llama := os.Getenv("VOXKITE_R3103_STORE"), os.Getenv("VOXKITE_R3103_LLAMA")
	if store == "" || llama == "" {
		t.Skip("set VOXKITE_R3103_STORE and VOXKITE_R3103_LLAMA for real local models")
	}
	const sense, broken, online = "sensevoice-int8", "broken-sensevoice", "zipformer-streaming-zh-en"
	const vadID, ttsID, embID = sherpa.SileroVADModelID, sherpa.KokoroModelID, embedprovider.ManagedModelID
	embSpec := speech.ModelSpec{ID: embID, Version: embedprovider.ManagedModelVersion, Path: filepath.Join(store, embID, embedprovider.ManagedModelVersion)}
	senseDir := filepath.Join(store, sense, "2024-07-17")
	wav, err := os.ReadFile(filepath.Join(senseDir, "test_wavs", "en.wav"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := embedprovider.NewManagedProvider(embedprovider.ManagedOptions{RuntimeDir: llama, Threads: 1})
	if err != nil {
		t.Fatal(err)
	}
	asr := sherpa.NewProvider(sherpa.Options{NumThreads: 1, Warmup: true, Device: "cpu"})
	vad := sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"})
	tts := sherpa.NewTTSProvider(sherpa.TTSOptions{})
	zipformer := sherpa.NewOnlineProvider()
	zipDirs, err := filepath.Glob(filepath.Join(store, online, "asr-models-*"))
	if err != nil || len(zipDirs) != 1 {
		t.Fatalf("want one installed Zipformer directory: %v (glob error %v)", zipDirs, err)
	}
	type loadEvent struct {
		id   string
		wall time.Duration
		err  error
	}
	entered := make(chan struct{}, 16)
	loaded := make(chan loadEvent, 16)
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR, o.VAD, o.TTS, o.OnlineASR, o.EmbeddingProvider = asr, vad, tts, zipformer, p
		o.Config.ASR.Provider, o.Config.ASR.Model, o.Config.VAD.Provider = "sherpa", sense, "sherpa"
		o.VADModelID = vadID
		o.Config.Timeouts.QueueWait.Base = config.Duration(45 * time.Second)
		o.Config.Timeouts.ModelLoad.Max = config.Duration(75 * time.Second)
		o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{
			sense:  {ID: sense, Version: "2024-07-17", Path: senseDir},
			broken: {ID: sense, Version: "2024-07-17", Path: t.TempDir()},
			online: {ID: online, Path: zipDirs[0], Options: map[string]string{TaskOptionKey: TaskASROnline}},
			vadID:  {ID: vadID, Version: "v4", Path: filepath.Join(store, vadID, "v4")},
			ttsID:  {ID: ttsID, Version: "v1_1", Path: filepath.Join(store, ttsID, "v1_1")},
			embID:  embSpec,
		}}
		o.Loader = func(ctx context.Context, spec speech.ModelSpec) (m io.Closer, err error) {
			start := time.Now()
			entered <- struct{}{}
			defer func() { loaded <- loadEvent{spec.ID, time.Since(start), err} }()
			switch spec.Options[TaskOptionKey] {
			case TaskASR:
				return asr.Load(ctx, spec)
			case TaskASROnline:
				return zipformer.Load(ctx, spec)
			case TaskVAD:
				return vad.Load(ctx, spec)
			case TaskTTS:
				return tts.Load(ctx, spec)
			case TaskEmbedding:
				return p.Load(ctx, spec)
			}
			return nil, fmt.Errorf("unexpected task %q", spec.Options[TaskOptionKey])
		}
		o.BindEmbedding = func(_ context.Context, spec speech.ModelSpec, m speech.EmbeddingModel) (speech.EmbeddingRuntime, error) {
			return core.New(core.Identity{Model: spec.ID, Version: spec.Version, EngineBuild: "b13051", Tokenizer: "qwen3",
				Templates: "qwen3-embedding-v1", Pooling: "last", Projection: "none", Normalization: "l2-f32-v1",
				Artifacts: []core.Artifact{{Path: embedprovider.ManagedModelFile, SHA256: embedprovider.ManagedModelSHA256}},
			}, m, core.Limits{})
		}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 1}, nil
		}}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	transcribe := func(id string) error {
		start := time.Now()
		got, err := rt.Transcribe(ctx, speech.TranscribeRequest{Model: id, Audio: bytes.NewReader(wav), Mode: speech.ModeRaw, Purpose: speech.PurposeAssessment})
		if err == nil && (strings.TrimSpace(got.RawText) == "" || got.RawText != got.SelectedText) {
			return fmt.Errorf("invalid raw transcript: %+v", got)
		}
		t.Logf("ASR %s raw=%q segments=%d wall=%s code=%s", id, got.RawText, len(got.Segments), time.Since(start), speech.CodeOf(err))
		return err
	}
	synthesize := func(voice string) (retErr error) {
		start := time.Now()
		s, err := rt.Synthesize(ctx, speech.SynthesizeRequest{
			Model: ttsID, Text: "Hello world.", Voice: voice,
			Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 24000, Channels: 1},
		})
		if err != nil {
			return err
		}
		defer func() { retErr = errors.Join(retErr, s.Close()) }()
		var samples int
		for {
			f, err := s.ReadFrame(ctx)
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			samples += len(f.Data) / 2
		}
		if samples == 0 || s.Format().SampleRate != 24000 {
			return fmt.Errorf("unexpected TTS output %d samples, %+v", samples, s.Format())
		}
		t.Logf("TTS voice=%s samples=%d rate=%d wall=%s", voice, samples, s.Format().SampleRate, time.Since(start))
		return nil
	}
	embed := func(dimensions int) error {
		start := time.Now()
		got, err := rt.Embed(ctx, speech.EmbeddingRequest{Model: embID, Profile: speech.EmbeddingRawV1, Dimensions: dimensions, Input: []string{"A small synthetic sentence."}})
		if err != nil {
			return err
		}
		if len(got.Embeddings) != 1 || len(got.Embeddings[0]) != 1024 || got.Usage == nil {
			return fmt.Errorf("invalid embedding shape or usage")
		}
		var squareNorm float64
		for _, value := range got.Embeddings[0] {
			squareNorm += float64(value) * float64(value)
		}
		norm := math.Sqrt(squareNorm)
		if math.IsNaN(norm) || math.Abs(norm-1) > 1e-5 {
			return fmt.Errorf("invalid embedding norm %g", norm)
		}
		t.Logf("embedding dimensions=%d tokens=%d norm=%.8f wall=%s", got.Dimensions, got.Usage.TotalTokens, norm, time.Since(start))
		return nil
	}

	hold, release := holdLoadTestSlot(t, rt)
	managementCtx, stop := context.WithCancel(ctx)
	management := make(chan error, 1)
	go func() { management <- rt.LoadModel(managementCtx, sense, TaskASR) }()
	defer stop()
	waitLoadTestQueue(t, rt.sched, 1, entered)
	results := make(chan error, 4)
	go func() { results <- transcribe(sense) }()
	go func() { results <- synthesize("af_maple") }()
	go func() { results <- embed(0) }()
	go func() {
		s, err := rt.NewSession(ctx, speech.SessionConfig{Model: online, Streaming: speech.StreamingTrue})
		if err == nil {
			err = s.Close()
		}
		results <- err
	}()
	waitLoadTestQueue(t, rt.sched, 4, entered)
	for _, id := range []string{sense, ttsID, embID, online} {
		s, err := rt.ModelStatus(ctx, id)
		if err != nil || s.State != model.StateLoading || s.RefCount != 0 {
			t.Fatalf("%s while blocked: %+v %v", id, s, err)
		}
	}
	stop()
	if err := loadTestResult(t, management); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("management cancel: %v", err)
	}
	t.Log("four cold tasks queued and LOADING, zero provider entries; management canceled before release")
	release()
	await(t, hold.Done())
	var failures []error
	for range 4 {
		select {
		case err := <-results:
			if err != nil {
				failures = append(failures, err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if err := errors.Join(failures...); err != nil {
		t.Fatal(err)
	}
	counts := make(map[string]int)
	for range 5 {
		select {
		case ev := <-loaded:
			t.Logf("load %s wall=%s code=%s", ev.id, ev.wall, speech.CodeOf(ev.err))
			if ev.err != nil {
				t.Fatal(ev.err)
			}
			counts[ev.id]++
		default:
			t.Fatal("missing successful provider load")
		}
	}
	for _, id := range []string{sense, vadID, ttsID, embID, online} {
		s, err := rt.ModelStatus(ctx, id)
		if counts[id] != 1 || err != nil || s.State != model.StateReady || s.RefCount != 0 {
			t.Fatalf("%s loads=%d status=%+v err=%v", id, counts[id], s, err)
		}
	}
	if err := transcribe(broken); err == nil {
		t.Fatal("invalid ASR artifact accepted")
	}
	if s, err := rt.ModelStatus(ctx, sense); err != nil || s.State != model.StateReady {
		t.Fatalf("healthy ASR residency after failure: %+v %v", s, err)
	}
	if err := synthesize("no-such-voice"); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("bad TTS voice: %v", err)
	}
	if err := embed(7); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("bad embedding dimensions: %v", err)
	}
	for _, err := range []error{transcribe(sense), synthesize("af_maple"), embed(0)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(loaded) != 1 {
		t.Fatalf("recovery should only attempt the one invalid artifact, pending load events=%d", len(loaded))
	}
	failed := <-loaded
	t.Logf("invalid artifact load wall=%s code=%s; all three healthy models recovered warm", failed.wall, speech.CodeOf(failed.err))
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if s := rt.residentBudget.Snapshot(); !s.Closed || s.Active != 0 {
		t.Fatalf("resident budget leaked: %+v", s)
	}
}
