package embedded

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type contentionASRProvider struct{ model *residentDecodeModel }

func (*contentionASRProvider) Name() string { return "contention-test" }
func (*contentionASRProvider) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline}
}
func (p *contentionASRProvider) Load(context.Context, speech.ModelSpec) (asr.ASRModel, error) {
	return p.model, nil
}

func TestResidentSharedASRTTSContention(t *testing.T) {
	ctx := context.Background()
	model := &residentDecodeModel{}
	raw := &synthStream{}
	ttsProvider := &synthProvider{model: &synthModel{run: func(context.Context) (speech.AudioStream, error) { return raw, nil }}}
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = &contentionASRProvider{model: model}
		o.TTS = ttsProvider
		resolver := testResolver()
		resolver.Specs["tts"] = speech.ModelSpec{ID: "tts", Version: "v1", Path: "/models/tts"}
		o.Resolver = resolver
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10,
			EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
				return resource.ResidentEstimate{ModelBytes: 1}, nil
			},
			EstimateASRDecode: func(context.Context, speech.ModelSpec, speech.AudioFormat, int) (int64, error) { return 5, nil },
			EstimateSynthesis: func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error) { return 5, nil },
		}
	})
	_, lease, err := rt.acquireASR(ctx, mockASRModelID)
	if err != nil {
		t.Fatalf("preload ASR: %v", err)
	}
	lease.Release()
	stream, err := rt.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts", Text: "hello"})
	if err != nil {
		t.Fatalf("Synthesize: %v", err)
	}
	defer stream.Close()
	if s := rt.residentBudget.Snapshot(); s.Used.ModelBytes != 2 || s.Used.WorkspaceBytes != 5 {
		t.Fatalf("both models and TTS workspace: %+v", s)
	}
	wav := speechWAV(t, 16000)
	transcribe := func() (speech.Transcript, error) {
		return rt.Transcribe(ctx, speech.TranscribeRequest{Model: mockASRModelID, Audio: bytes.NewReader(wav), Mode: speech.ModeRaw})
	}
	_, err = transcribe()
	var typed *speech.Error
	if !errors.As(err, &typed) || speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Errorf("Transcribe with TTS stream open: %v, want typed RESOURCE_EXHAUSTED", err)
	}
	if n := model.calls.Load(); n != 0 {
		t.Fatalf("Decode calls during contention = %d", n)
	}
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 5 {
		t.Fatalf("workspace after rejected decode: %+v", s)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("close stream: %v", err)
	}
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 0 {
		t.Fatalf("workspace after stream close: %+v", s)
	}
	transcript, err := transcribe()
	if err != nil {
		t.Fatalf("Transcribe after stream close: %v", err)
	}
	if model.calls.Load() == 0 || transcript.RawText != "ok" || transcript.SelectedText != "ok" {
		t.Fatalf("result = %+v, Decode calls = %d", transcript, model.calls.Load())
	}
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 0 {
		t.Fatalf("workspace after decode: %+v", s)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("close runtime: %v", err)
	}
	if s := rt.residentBudget.Snapshot(); s.Used != (resource.ResidentEstimate{}) || s.Active != 0 {
		t.Fatalf("resources after close: %+v", s)
	}
}
