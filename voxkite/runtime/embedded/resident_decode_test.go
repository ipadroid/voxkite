package embedded

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type residentDecodeModel struct {
	calls atomic.Int32
	err   error
}

func (m *residentDecodeModel) Decode(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
	m.calls.Add(1)
	return asr.SegmentResult{Text: "ok"}, m.err
}
func (*residentDecodeModel) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.ErrUnsupported
}
func (*residentDecodeModel) Close() error { return nil }

func TestResidentDecodeAdmission(t *testing.T) {
	var calls atomic.Int32
	var estimateErr error
	size := int64(3)
	opts := &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
		return resource.ResidentEstimate{ModelBytes: 2}, nil
	}, EstimateASRDecode: func(_ context.Context, s speech.ModelSpec, f speech.AudioFormat, n int) (int64, error) {
		calls.Add(1)
		if s.ID != mockASRModelID || f != speech.FormatPCM16Mono16k || n != 3 {
			t.Errorf("estimate arguments: %+v %+v %d", s, f, n)
		}
		if s.Options != nil {
			if s.Options["mutated"] != "" {
				t.Error("estimator mutated a later spec")
			}
			s.Options["mutated"] = "yes"
		}
		return size, estimateErr
	}}
	rt := newTestRuntime(t, func(o *Options) { o.ResidentMemory = opts })
	m, lease, err := rt.acquireASR(context.Background(), mockASRModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	provider := &residentDecodeModel{}
	m.(*residentASRModel).ASRModel = provider
	buf := speech.AudioBuffer{Format: speech.FormatPCM16Mono16k, Samples: make([]float32, 3)}
	if _, err = m.Decode(context.Background(), buf, asr.DecodeOptions{}); err != nil {
		t.Fatal(err)
	}
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 0 || s.Used.ModelBytes != 2 {
		t.Fatalf("after decode: %+v", s)
	}
	size = 9
	if _, err = m.Decode(context.Background(), buf, asr.DecodeOptions{}); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("exhaustion: %v", err)
	}
	sentinel := errors.New("estimate failed")
	estimateErr = sentinel
	if _, err = m.Decode(context.Background(), buf, asr.DecodeOptions{}); !errors.Is(err, sentinel) {
		t.Fatalf("estimator: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("estimator calls %d", calls.Load())
	}
	if provider.calls.Load() != 1 {
		t.Fatalf("provider calls %d", provider.calls.Load())
	}
	estimateErr = nil
	size = 3
	provider.err = errors.New("provider error")
	if _, err = m.Decode(context.Background(), buf, asr.DecodeOptions{}); !errors.Is(err, provider.err) {
		t.Fatalf("provider error: %v", err)
	}
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 0 || s.Used.ModelBytes != 2 {
		t.Fatalf("after error: %+v", s)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = m.Decode(ctx, buf, asr.DecodeOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if provider.calls.Load() != 2 {
		t.Fatalf("provider calls after cancellation: %d", provider.calls.Load())
	}
}

func TestResidentDecodeTranscribe(t *testing.T) {
	var calls atomic.Int32
	rt := newTestRuntime(t, func(o *Options) {
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 100, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 1}, nil
		}, EstimateASRDecode: func(_ context.Context, _ speech.ModelSpec, _ speech.AudioFormat, n int) (int64, error) {
			if n <= 0 {
				t.Error("empty audio")
			}
			calls.Add(1)
			return 3, nil
		}}
	})
	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{Audio: bytes.NewReader(speechWAV(t, 16000)), Mode: speech.ModeRaw})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() == 0 {
		t.Fatal("decode was not estimated")
	}
	if got := rt.residentBudget.Snapshot().Used.WorkspaceBytes; got != 0 {
		t.Fatalf("workspace remains: %d", got)
	}
}

func TestResidentDecodeBlockingCancellation(t *testing.T) {
	m := &deadlineASR{entered: make(chan struct{}), release: make(chan struct{})}
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = m
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 2}, nil
		}, EstimateASRDecode: func(context.Context, speech.ModelSpec, speech.AudioFormat, int) (int64, error) { return 4, nil }}
	})
	model, lease, err := rt.acquireASR(context.Background(), mockASRModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _, _ = model.Decode(ctx, speech.AudioBuffer{}, asr.DecodeOptions{}) }()
	select {
	case <-m.entered:
	case <-time.After(time.Second):
		t.Fatal("decode did not start")
	}
	cancel()
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 4 || s.Used.ModelBytes != 2 {
		t.Fatalf("while blocked: %+v", s)
	}
	close(m.release)
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("decode did not finish")
	}
	if s := rt.residentBudget.Snapshot(); s.Used.WorkspaceBytes != 0 || s.Used.ModelBytes != 2 {
		t.Fatalf("after return: %+v", s)
	}
}
