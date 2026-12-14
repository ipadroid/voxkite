//go:build native

package embedded

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

// The values below are logical accounting units, not estimates of RSS.
func TestNativeASRSwitchResidentAdmission(t *testing.T) {
	if os.Getenv("VOXKITE_NATIVE_ASR_SWITCH") != "1" {
		t.Skip("set VOXKITE_NATIVE_ASR_SWITCH=1 for exclusive native ASR switch validation")
	}
	required := func(key string) string {
		t.Helper()
		value := os.Getenv(key)
		if value == "" || !filepath.IsAbs(value) {
			t.Fatalf("%s must be an explicit absolute local path", key)
		}
		return value
	}
	senseDir := required("VOXKITE_SWITCH_SENSEVOICE_DIR")
	parakeetDir := required("VOXKITE_SWITCH_PARAKEET_DIR")
	vadDir := required("VOXKITE_SWITCH_SILERO_DIR")
	wavPath := required("VOXKITE_SWITCH_ENGLISH_WAV")
	for _, path := range []string{
		filepath.Join(senseDir, "model.int8.onnx"), filepath.Join(senseDir, "tokens.txt"),
		filepath.Join(parakeetDir, "encoder.int8.onnx"), filepath.Join(parakeetDir, "decoder.int8.onnx"),
		filepath.Join(parakeetDir, "joiner.int8.onnx"), filepath.Join(parakeetDir, "tokens.txt"),
		filepath.Join(vadDir, "silero_vad.onnx"), wavPath,
	} {
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			t.Fatal("required local fixture is missing, empty, or not a regular file")
		}
	}
	wav, err := os.ReadFile(wavPath)
	if err != nil {
		t.Fatal("cannot read local WAV fixture")
	}
	reader, err := audio.NewWAVReader(bytes.NewReader(wav), 0)
	if err != nil {
		t.Fatalf("fixture WAV: %v", err)
	}
	info := reader.Info()
	if info.SampleRate != 16000 || info.Channels != 1 || info.BitsPerSample != 16 || info.DataBytes == 0 {
		t.Fatalf("fixture must be nonempty mono PCM16 16 kHz WAV: %+v", info)
	}
	t.Logf("synthetic English fixture sha256=%x; logical quota is not RSS", sha256.Sum256(wav))

	ctx := context.Background()
	provider := &switchProvider{ASRProvider: sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"}), loads: map[string]int{}, closes: map[string]int{}}
	r := newTestRuntime(t, func(o *Options) {
		o.ASR = provider
		o.VAD = sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"})
		o.Config.ASR.Provider, o.Config.ASR.Model = "sherpa", switchSense
		o.Config.ASR.Language = "en"
		o.Config.VAD.Provider = "sherpa"
		o.VADModelID = sherpa.SileroVADModelID
		o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{
			switchSense:             {ID: switchSense, Version: "2024-07-17", Path: senseDir},
			switchParakeet:          {ID: switchParakeet, Version: "v3", Path: parakeetDir},
			sherpa.SileroVADModelID: {ID: sherpa.SileroVADModelID, Version: "v4", Path: vadDir},
		}}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(_ context.Context, spec speech.ModelSpec) (resource.ResidentEstimate, error) {
			if spec.ID == sherpa.SileroVADModelID {
				return resource.ResidentEstimate{ModelBytes: 2}, nil
			}
			return resource.ResidentEstimate{ModelBytes: 6}, nil
		}, EstimateVADSession: func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error) { return 1, nil },
			EstimateASRDecode: func(context.Context, speech.ModelSpec, speech.AudioFormat, int) (int64, error) { return 1, nil }}
	})
	status := func(id string, state model.ModelState, refs int) {
		t.Helper()
		s, err := r.ModelStatus(ctx, id)
		if err != nil || s.State != state || s.RefCount != refs {
			t.Fatalf("%s status=%+v error=%v; want %s refs=%d", id, s, err, state, refs)
		}
	}
	counts := func(id string, loads, closes int) {
		t.Helper()
		l, c := provider.counts(id)
		if l != loads || c != closes {
			t.Fatalf("%s loads=%d closes=%d; want %d,%d", id, l, c, loads, closes)
		}
	}
	budget := func(models, workspace int64, active int) {
		t.Helper()
		s := r.residentBudget.Snapshot()
		if s.LimitBytes != 10 || s.Used.ModelBytes != models || s.Used.WorkspaceBytes != workspace || s.Used.KVBytes != 0 || s.Active != active {
			t.Fatalf("logical budget: %+v", s)
		}
	}
	open := func(id string) speech.Session {
		t.Helper()
		s, err := r.NewSession(ctx, speech.SessionConfig{Model: id})
		if err != nil {
			t.Fatalf("open %s failed", id)
		}
		t.Cleanup(func() {
			if err := s.Close(); err != nil {
				t.Errorf("session cleanup: %v", err)
			}
		})
		return s
	}
	closeSession := func(s speech.Session) {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	t.Log("transcribe wall time covers the full call; current process RSS includes allocator carryover and is neither model memory nor peak RSS")
	transcribe := func(stage, id string) {
		t.Helper()
		started := time.Now()
		result, err := r.Transcribe(ctx, speech.TranscribeRequest{Model: id, Language: "en", Purpose: speech.PurposeAssessment, Mode: speech.ModeRaw, Audio: bytes.NewReader(wav)})
		elapsed := time.Since(started)
		if err != nil || strings.TrimSpace(result.RawText) == "" {
			t.Fatalf("assessment/raw transcription failed or returned empty text at stage %s", stage)
		}
		if runtime.GOOS != "darwin" {
			t.Logf("stage=%s transcribe_wall=%s current_process_rss=unavailable", stage, elapsed)
			return
		}
		out, rssErr := exec.Command("/bin/ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
		if rssErr != nil {
			t.Fatalf("stage=%s current process RSS unavailable", stage)
		}
		kib, rssErr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
		if rssErr != nil || kib <= 0 || kib > (1<<63-1)/1024 {
			t.Fatalf("stage=%s invalid current process RSS", stage)
		}
		t.Logf("stage=%s transcribe_wall=%s current_process_rss_bytes=%d", stage, elapsed, kib*1024)
	}
	first := open("")
	status(switchSense, model.StateReady, 1)
	counts(switchSense, 1, 0)
	budget(8, 1, 3)
	if s, err := r.NewSession(ctx, speech.SessionConfig{Model: switchParakeet}); !errors.Is(err, speech.ErrResourceExhausted) || speech.CodeOf(err) != speech.CodeResourceExhausted {
		if s != nil {
			_ = s.Close()
		}
		t.Fatalf("active switch must be RESOURCE_EXHAUSTED: %v", err)
	}
	status(switchSense, model.StateReady, 1)
	counts(switchSense, 1, 0)
	counts(switchParakeet, 0, 0)
	budget(8, 1, 3)
	closeSession(first)
	status(switchSense, model.StateReady, 0)
	budget(8, 0, 2)
	transcribe("initial_sensevoice", "")
	second := open(switchParakeet)
	status(switchSense, model.StateAbsent, 0)
	status(switchParakeet, model.StateReady, 1)
	counts(switchSense, 1, 1)
	counts(switchParakeet, 1, 0)
	budget(8, 1, 3)
	closeSession(second)
	transcribe("first_parakeet", switchParakeet)
	transcribe("reuse_parakeet", switchParakeet)
	counts(switchParakeet, 1, 0)
	status(switchParakeet, model.StateReady, 0)
	budget(8, 0, 2)
	transcribe("return_sensevoice", "")
	counts(switchParakeet, 1, 1)
	counts(switchSense, 2, 1)
	status(switchParakeet, model.StateAbsent, 0)
	status(switchSense, model.StateReady, 0)
	budget(8, 0, 2)
	for _, id := range []string{switchSense, sherpa.SileroVADModelID} {
		if err := r.UnloadModel(ctx, id); err != nil {
			t.Fatalf("unload %s failed", id)
		}
	}
	budget(0, 0, 0)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	budget(0, 0, 0)
}
