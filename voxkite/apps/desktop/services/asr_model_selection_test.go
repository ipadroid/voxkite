package services

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func newTestASRRuntimeWithModels(t *testing.T, asrPref string, capModelID string, models []ModelResidencyInfo) *RuntimeService {
	t.Helper()
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := mgr.GetPreferences()
	p.Audio.ASRModel = asrPref
	if _, err := mgr.SavePreferences(p); err != nil {
		t.Fatal(err)
	}
	rt := &RuntimeService{
		snapshot: RuntimeSnapshot{
			ConnState: ConnConnected,
			Ownership: OwnershipManaged,
			Capabilities: CapabilitySet{
				ASR: CapabilityItem{
					Task:    "asr",
					Status:  CapabilityAvailable,
					ModelID: capModelID,
				},
			},
			Models: models,
		},
	}
	rt.SetPreferenceService(&PreferenceService{mgr: mgr})
	return rt
}

func newTestWAVFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sample.wav")
	buildTestWAV(t, path, 3200)
	return path
}

func TestASRModelSelection_ExcludesStreamingOnlyAndPrefersLoadedThenOffline(t *testing.T) {
	t.Run("reproduces zipformer ready with sensevoice absent verified offline", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "zipformer-streaming-zh-en", []ModelResidencyInfo{
			{
				ID:           "zipformer-streaming-zh-en",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"true_streaming"},
				State:        "READY",
			},
			{
				ID:           "sensevoice-int8",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"offline"},
				State:        "ABSENT",
			},
		})
		s := &SpeechService{runtime: rt}
		id, err := s.resolveASRModel("")
		if err != nil {
			t.Fatalf("resolveASRModel failed: %v", err)
		}
		if id != "sensevoice-int8" {
			t.Fatalf("resolveASRModel = %q, want sensevoice-int8", id)
		}
	})

	t.Run("excludes unknown id with true_streaming capability and blocked models", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "custom-stream-only-asr", []ModelResidencyInfo{
			{
				ID:           "custom-stream-only-asr",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"true_streaming"},
				State:        "READY",
			},
			{
				ID:           "blocked-offline-asr",
				Task:         "asr",
				Verification: "blocked",
				Capabilities: []string{"offline"},
				State:        "READY",
			},
			{
				ID:           "parakeet-tdt-0.6b-v3-int8",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"offline"},
				State:        "ABSENT",
			},
		})
		s := &SpeechService{runtime: rt}
		id, err := s.resolveASRModel("")
		if err != nil {
			t.Fatalf("resolveASRModel failed: %v", err)
		}
		if id != "parakeet-tdt-0.6b-v3-int8" {
			t.Fatalf("resolveASRModel = %q, want parakeet-tdt-0.6b-v3-int8", id)
		}
	})

	t.Run("prefers compatible loaded offline model over absent verified offline model", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "zipformer-streaming-zh-en", []ModelResidencyInfo{
			{
				ID:           "zipformer-streaming-zh-en",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"true_streaming"},
				State:        "READY",
			},
			{
				ID:           "sensevoice-int8",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"offline"},
				State:        "ABSENT",
			},
			{
				ID:           "parakeet-tdt-0.6b-v3-int8",
				Task:         "asr",
				Verification: "unverified",
				Capabilities: []string{"offline"},
				State:        "LOADED",
			},
		})
		s := &SpeechService{runtime: rt}
		id, err := s.resolveASRModel("")
		if err != nil {
			t.Fatalf("resolveASRModel failed: %v", err)
		}
		if id != "parakeet-tdt-0.6b-v3-int8" {
			t.Fatalf("resolveASRModel = %q, want parakeet-tdt-0.6b-v3-int8", id)
		}
	})

	t.Run("does not break legacy daemon without capabilities or verification", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "legacy-offline-asr", []ModelResidencyInfo{
			{
				ID:   "legacy-offline-asr",
				Task: "asr",
			},
		})
		s := &SpeechService{runtime: rt}
		id, err := s.resolveASRModel("")
		if err != nil {
			t.Fatalf("resolveASRModel failed: %v", err)
		}
		if id != "legacy-offline-asr" {
			t.Fatalf("resolveASRModel = %q, want legacy-offline-asr", id)
		}
	})

	t.Run("returns MODEL_NOT_FOUND when only streaming-only or blocked models exist", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "zipformer-streaming-zh-en", []ModelResidencyInfo{
			{
				ID:           "zipformer-streaming-zh-en",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"true_streaming"},
				State:        "READY",
			},
			{
				ID:           "blocked-asr",
				Task:         "asr",
				Verification: "blocked",
				Capabilities: []string{"offline"},
				State:        "READY",
			},
		})
		s := &SpeechService{runtime: rt}
		if id, err := s.resolveASRModel(""); err == nil {
			t.Fatalf("expected MODEL_NOT_FOUND error, got model %q", id)
		} else if svcErr, ok := err.(*ServiceError); !ok || svcErr.Code != "MODEL_NOT_FOUND" {
			t.Fatalf("err = %v, want MODEL_NOT_FOUND", err)
		}
	})
}

func TestASRModelSelection_ExplicitAndPaths(t *testing.T) {
	models := []ModelResidencyInfo{
		{
			ID:           "zipformer-streaming-zh-en",
			Task:         "asr",
			Verification: "verified",
			Capabilities: []string{"true_streaming"},
			State:        "READY",
		},
		{
			ID:           "new-streaming-asr",
			Task:         "asr",
			Verification: "verified",
			Capabilities: []string{"true_streaming"},
			State:        "READY",
		},
		{
			ID:           "sensevoice-int8",
			Task:         "asr",
			Verification: "verified",
			Capabilities: []string{"offline"},
			State:        "ABSENT",
		},
	}

	t.Run("explicit streaming-only rejected across realtime, segmented captions, wav sync and file", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "zipformer-streaming-zh-en", models)
		audioSvc := NewAudioService(&fakeCaptureProvider{
			devices: []audio.Device{{ID: "mic-1", Name: "Mic", IsDefault: true}},
		})
		cli := &fakeSpeechClient{}
		s := NewSpeechService(rt, audioSvc)
		s.clientFactory = func() (SpeechClient, error) { return cli, nil }
		wavPath := newTestWAVFile(t)

		for _, badModel := range []string{"zipformer-streaming-zh-en", "new-streaming-asr"} {
			if _, err := s.StartRealtime(RealtimeStartRequest{Model: badModel}); err == nil {
				t.Fatalf("StartRealtime(%s) expected error", badModel)
			} else if svcErr, ok := err.(*ServiceError); !ok || svcErr.Code != "INVALID_ARGUMENT" {
				t.Fatalf("StartRealtime(%s) err = %v, want INVALID_ARGUMENT", badModel, err)
			}

			if _, err := s.StartRealtime(RealtimeStartRequest{
				Captions:    true,
				CaptionMode: "segmented",
				Model:       badModel,
			}); err == nil {
				t.Fatalf("StartRealtime segmented(%s) expected error", badModel)
			} else if svcErr, ok := err.(*ServiceError); !ok || svcErr.Code != "INVALID_ARGUMENT" {
				t.Fatalf("StartRealtime segmented(%s) err = %v, want INVALID_ARGUMENT", badModel, err)
			}

			if _, err := s.TranscribeWAVSync(context.Background(), TranscribeFileRequest{
				FilePath: wavPath,
				Model:    badModel,
			}); err == nil {
				t.Fatalf("TranscribeWAVSync(%s) expected error", badModel)
			} else if svcErr, ok := err.(*ServiceError); !ok || svcErr.Code != "INVALID_ARGUMENT" {
				t.Fatalf("TranscribeWAVSync(%s) err = %v, want INVALID_ARGUMENT", badModel, err)
			}

			if _, err := s.TranscribeFile(TranscribeFileRequest{
				FilePath: wavPath,
				Model:    badModel,
			}); err == nil {
				t.Fatalf("TranscribeFile(%s) expected error", badModel)
			} else if svcErr, ok := err.(*ServiceError); !ok || svcErr.Code != "INVALID_ARGUMENT" {
				t.Fatalf("TranscribeFile(%s) err = %v, want INVALID_ARGUMENT", badModel, err)
			}
		}

		if len(cli.sessions) != 0 {
			t.Fatalf("rejected requests should not open sessions, got %d", len(cli.sessions))
		}
	})

	t.Run("automatic selection routes realtime, segmented captions, wav sync and batch to sensevoice-int8", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "zipformer-streaming-zh-en", models)
		rt.snapshot.Ownership = OwnershipExternal
		audioSvc := NewAudioService(&fakeCaptureProvider{
			devices: []audio.Device{{ID: "mic-1", Name: "Mic", IsDefault: true}},
		})
		var seenTranscribeModels []string
		cli := &fakeSpeechClient{
			transcribeFn: func(_ context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
				seenTranscribeModels = append(seenTranscribeModels, in.Model)
				return speech.Transcript{RawText: "ok", SelectedText: "ok", Mode: in.Mode}, nil
			},
		}
		s := NewSpeechService(rt, audioSvc)
		s.clientFactory = func() (SpeechClient, error) { return cli, nil }
		wavPath := newTestWAVFile(t)

		// 普通实时
		ref, err := s.StartRealtime(RealtimeStartRequest{})
		if err != nil {
			t.Fatalf("StartRealtime failed: %v", err)
		}
		if ref.Model != "sensevoice-int8" {
			t.Fatalf("StartRealtime ref.Model = %q, want sensevoice-int8", ref.Model)
		}
		_ = s.CancelRealtime(ref.SessionID)

		// 分段字幕
		ref, err = s.StartRealtime(RealtimeStartRequest{Captions: true, CaptionMode: "segmented"})
		if err != nil {
			t.Fatalf("StartRealtime segmented failed: %v", err)
		}
		if ref.Model != "sensevoice-int8" {
			t.Fatalf("StartRealtime segmented ref.Model = %q, want sensevoice-int8", ref.Model)
		}
		_ = s.CancelRealtime(ref.SessionID)

		// 同步 WAV
		if _, err := s.TranscribeWAVSync(context.Background(), TranscribeFileRequest{FilePath: wavPath}); err != nil {
			t.Fatalf("TranscribeWAVSync failed: %v", err)
		}
		if len(seenTranscribeModels) != 1 || seenTranscribeModels[0] != "sensevoice-int8" {
			t.Fatalf("seenTranscribeModels = %v, want [sensevoice-int8]", seenTranscribeModels)
		}

		// 批量队列入队
		batch := NewBatchTranscriptionService(s, BatchServiceOptions{})
		snap, err := batch.EnqueueFiles(BatchEnqueueRequest{FilePaths: []string{wavPath}})
		if err != nil {
			t.Fatalf("EnqueueFiles failed: %v", err)
		}
		if len(snap.Items) != 1 || snap.Items[0].Model != "sensevoice-int8" {
			t.Fatalf("batch item model = %q, want sensevoice-int8", snap.Items[0].Model)
		}
	})

	t.Run("true streaming captions preserve dedicated streaming path", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "zipformer-streaming-zh-en", models)
		audioSvc := NewAudioService(&fakeCaptureProvider{
			devices: []audio.Device{{ID: "mic-1", Name: "Mic", IsDefault: true}},
		})
		cli := &fakeSpeechClient{}
		s := NewSpeechService(rt, audioSvc)
		s.clientFactory = func() (SpeechClient, error) { return cli, nil }

		ref, err := s.StartRealtime(RealtimeStartRequest{Captions: true, CaptionMode: "streaming"})
		if err != nil {
			t.Fatalf("StartRealtime streaming captions failed: %v", err)
		}
		if ref.Model != "zipformer-streaming-zh-en" {
			t.Fatalf("streaming captions model = %q, want zipformer-streaming-zh-en", ref.Model)
		}
		_ = s.CancelRealtime(ref.SessionID)
	})

	t.Run("explicit absent offline model does not probe runtime Snapshot or switch model", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "zipformer-streaming-zh-en", models)
		s := &SpeechService{runtime: rt}
		id, err := s.resolveASRModel("parakeet-tdt-0.6b-v3-int8")
		if err != nil {
			t.Fatalf("resolveASRModel explicit failed: %v", err)
		}
		if id != "parakeet-tdt-0.6b-v3-int8" {
			t.Fatalf("resolveASRModel = %q, want parakeet-tdt-0.6b-v3-int8", id)
		}
	})

	t.Run("streaming capability is ignored for auto selection without mutating preferences", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "parakeet-tdt-0.6b-v3-int8", "zipformer-streaming-zh-en", models)
		s := &SpeechService{runtime: rt}
		id, err := s.resolveASRModel("")
		if err != nil {
			t.Fatalf("resolveASRModel failed: %v", err)
		}
		if id != "parakeet-tdt-0.6b-v3-int8" {
			t.Fatalf("resolveASRModel = %q, want parakeet-tdt-0.6b-v3-int8", id)
		}
		if got := rt.audioDefaults().ASRModel; got != "parakeet-tdt-0.6b-v3-int8" {
			t.Fatalf("preference mutated to %q", got)
		}
	})

	t.Run("does not pick FAILED, UNLOADING or DOWNLOADING ahead of available offline model", func(t *testing.T) {
		for _, badState := range []string{"FAILED", "UNLOADING", "DOWNLOADING"} {
			rt := newTestASRRuntimeWithModels(t, "", "", []ModelResidencyInfo{
				{
					ID:           "bad-state-asr",
					Task:         "asr",
					Verification: "verified",
					Capabilities: []string{"offline"},
					State:        badState,
				},
				{
					ID:           "sensevoice-int8",
					Task:         "asr",
					Verification: "verified",
					Capabilities: []string{"offline"},
					State:        "ABSENT",
				},
			})
			s := &SpeechService{runtime: rt}
			id, err := s.resolveASRModel("")
			if err != nil {
				t.Fatalf("state %s: resolveASRModel failed: %v", badState, err)
			}
			if id != "sensevoice-int8" {
				t.Fatalf("state %s: resolveASRModel = %q, want sensevoice-int8", badState, id)
			}
		}
	})

	t.Run("capability ModelID cannot bypass incompatible capabilities or FAILED state", func(t *testing.T) {
		rt := newTestASRRuntimeWithModels(t, "", "non-offline-asr", []ModelResidencyInfo{
			{
				ID:           "non-offline-asr",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"vad"},
				State:        "READY",
			},
			{
				ID:           "failed-asr",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"offline"},
				State:        "FAILED",
			},
			{
				ID:           "sensevoice-int8",
				Task:         "asr",
				Verification: "verified",
				Capabilities: []string{"offline"},
				State:        "ABSENT",
			},
		})
		s := &SpeechService{runtime: rt}
		id, err := s.resolveASRModel("")
		if err != nil {
			t.Fatalf("resolveASRModel failed: %v", err)
		}
		if id != "sensevoice-int8" {
			t.Fatalf("resolveASRModel = %q, want sensevoice-int8", id)
		}

		rt.snapshot.Capabilities.ASR.ModelID = "failed-asr"
		id, err = s.resolveASRModel("")
		if err != nil {
			t.Fatalf("resolveASRModel with failed capID failed: %v", err)
		}
		if id != "sensevoice-int8" {
			t.Fatalf("resolveASRModel with failed capID = %q, want sensevoice-int8", id)
		}
	})

	t.Run("explicit blocked model is rejected without silent fallback", func(t *testing.T) {
		blockedModels := append(append([]ModelResidencyInfo(nil), models...), ModelResidencyInfo{
			ID:           "parakeet-tdt-0.6b-v3-int8",
			Task:         "asr",
			Verification: "blocked",
			Capabilities: []string{"offline"},
			State:        "READY",
		})
		rt := newTestASRRuntimeWithModels(t, "parakeet-tdt-0.6b-v3-int8", "sensevoice-int8", blockedModels)
		s := &SpeechService{runtime: rt}

		// 显式传参 blocked 模型应拒绝
		if id, err := s.resolveASRModel("parakeet-tdt-0.6b-v3-int8"); err == nil {
			t.Fatalf("expected error for explicit blocked model, got %q", id)
		} else if svcErr, ok := err.(*ServiceError); !ok || (svcErr.Code != "INVALID_ARGUMENT" && svcErr.Code != "FORBIDDEN") {
			t.Fatalf("explicit blocked err = %v, want INVALID_ARGUMENT or FORBIDDEN", err)
		}

		// 显式偏好配置为 blocked 模型时，也不得静默替换成 sensevoice-int8
		if id, err := s.resolveASRModel(""); err == nil {
			t.Fatalf("expected error for blocked preference, got %q", id)
		} else if svcErr, ok := err.(*ServiceError); !ok || (svcErr.Code != "INVALID_ARGUMENT" && svcErr.Code != "FORBIDDEN") {
			t.Fatalf("blocked preference err = %v, want INVALID_ARGUMENT or FORBIDDEN", err)
		}
	})
}
