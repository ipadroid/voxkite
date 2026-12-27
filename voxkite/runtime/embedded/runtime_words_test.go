package embedded

import (
	"bytes"
	"context"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type wordTestASRProvider struct {
	mu   sync.Mutex
	seen []asr.DecodeOptions
}

func (p *wordTestASRProvider) Name() string { return "mock" }

func (p *wordTestASRProvider) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{
		ID:          speech.WordTimestampModel,
		Task:        "asr",
		Languages:   []string{"en"},
		Streaming:   speech.StreamingOffline,
		Timestamps:  speech.TimestampsToken,
		SampleRates: []int{16000},
		Devices:     []string{"cpu"},
	}
}

func (p *wordTestASRProvider) CapabilitiesFor(modelID string) (speech.ModelCapabilities, error) {
	if modelID == speech.WordTimestampModel {
		return p.Capabilities(), nil
	}
	return speech.ModelCapabilities{
		ID:         modelID,
		Task:       "asr",
		Languages:  []string{"en"},
		Streaming:  speech.StreamingOffline,
		Timestamps: speech.TimestampsNone,
	}, nil
}

func (p *wordTestASRProvider) Load(context.Context, speech.ModelSpec) (asr.ASRModel, error) {
	return &wordTestASRModel{provider: p}, nil
}

func (p *wordTestASRProvider) options() []asr.DecodeOptions {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]asr.DecodeOptions(nil), p.seen...)
}

type wordTestASRModel struct {
	provider *wordTestASRProvider
}

func (m *wordTestASRModel) Decode(ctx context.Context, buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, err
	}
	m.provider.mu.Lock()
	m.provider.seen = append(m.provider.seen, opts)
	m.provider.mu.Unlock()
	start := float64(buf.StartSample) / float64(buf.Format.SampleRate)
	res := asr.SegmentResult{
		Text:        "hello",
		StartSample: buf.StartSample,
		EndSample:   buf.StartSample + int64(len(buf.Samples)),
	}
	if opts.WordTimestamps {
		res.Words = &asr.WordTimings{Words: []speech.Word{{Word: "hello", Start: start, End: start + 0.1}}}
	}
	return res, nil
}

func (m *wordTestASRModel) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.ErrUnsupported
}

func (m *wordTestASRModel) Close() error { return nil }

func TestEmbeddedWordTimestampsValidationAndPropagation(t *testing.T) {
	provider := &wordTestASRProvider{}
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = provider
		o.Resolver = StaticResolver{Specs: map[string]speech.ModelSpec{
			mockVADModelID:            {ID: mockVADModelID, Version: "v1", Path: "/models/mock-vad"},
			speech.WordTimestampModel: {ID: speech.WordTimestampModel, Version: "v1", Path: "/models/parakeet"},
			"sensevoice-int8":         {ID: "sensevoice-int8", Version: "v1", Path: "/models/sensevoice"},
		}}
	})

	wav := speechWAV(t, 16000)

	// 不支持模型被拒绝
	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model:          "sensevoice-int8",
		WordTimestamps: true,
		Audio:          bytes.NewReader(wav),
	})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("unsupported model error = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
	}

	// 非 raw 模式被拒绝
	_, err = rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model:          speech.WordTimestampModel,
		Mode:           speech.ModeFast,
		WordTimestamps: true,
		Audio:          bytes.NewReader(wav),
	})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("fast mode error = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
	}

	// 流式会话被拒绝
	_, err = rt.NewSession(context.Background(), speech.SessionConfig{
		Model:          speech.WordTimestampModel,
		Streaming:      speech.StreamingTrue,
		WordTimestamps: true,
	})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("streaming session error = %v (code %v), want %v", err, speech.CodeOf(err), speech.CodeUnsupported)
	}

	// 正常请求 parakeet 返回词时间戳
	tr, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model:          speech.WordTimestampModel,
		WordTimestamps: true,
		Audio:          bytes.NewReader(wav),
	})
	if err != nil {
		t.Fatalf("Transcribe with WordTimestamps: %v", err)
	}
	if len(tr.Words) != 1 || tr.Words[0].Word != "hello" {
		t.Fatalf("tr.Words = %+v, want [hello]", tr.Words)
	}
	seen := provider.options()
	if len(seen) == 0 || !seen[len(seen)-1].WordTimestamps {
		t.Fatalf("DecodeOptions.WordTimestamps was not set: %+v", seen)
	}

	// 默认不请求时既不设置 DecodeOptions 也不返回 Words
	tr, err = rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Model: speech.WordTimestampModel,
		Audio: bytes.NewReader(wav),
	})
	if err != nil {
		t.Fatalf("Transcribe default: %v", err)
	}
	if tr.Words != nil {
		t.Fatalf("default Words = %+v, want nil", tr.Words)
	}
	seen = provider.options()
	if seen[len(seen)-1].WordTimestamps {
		t.Fatal("default request set DecodeOptions.WordTimestamps")
	}
}
