package embedded

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type deadlineASR struct{ entered, release chan struct{} }

func (*deadlineASR) Name() string { return "deadline-test" }
func (*deadlineASR) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline}
}
func (m *deadlineASR) Load(context.Context, speech.ModelSpec) (asr.ASRModel, error) { return m, nil }
func (m *deadlineASR) Decode(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
	close(m.entered)
	<-m.release
	return asr.SegmentResult{Text: "late"}, nil
}
func (*deadlineASR) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.ErrUnsupported
}
func (*deadlineASR) Close() error { return nil }

func TestRuntimeDecodeDeadlineRetainsModelLease(t *testing.T) {
	m := &deadlineASR{entered: make(chan struct{}), release: make(chan struct{})}
	var once sync.Once
	unblock := func() { once.Do(func() { close(m.release) }) }
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = m
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 2}, nil
		}, EstimateASRDecode: func(context.Context, speech.ModelSpec, speech.AudioFormat, int) (int64, error) { return 4, nil }}
		o.Config.Timeouts.Decode = config.AudioTimeout{Base: config.Duration(40 * time.Millisecond), Max: config.Duration(40 * time.Millisecond)}
	})
	defer unblock()
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{Format: speech.FormatPCM16Mono16k})
	if err != nil {
		t.Fatal(err)
	}
	eventsDone := make(chan struct{})
	go func() {
		for range s.Events() {
		}
		close(eventsDone)
	}()
	data, err := audio.Float32ToPCM16(wavSamples(t, speechWAV(t, 16000)), nil)
	if err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < len(data); offset += 8192 {
		end := offset + 8192
		if end > len(data) {
			end = len(data)
		}
		if err := s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: data[offset:end], StartSample: int64(offset / 2)}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-m.entered:
	case <-time.After(time.Second):
		t.Fatal("decode did not start")
	}
	select {
	case <-eventsDone:
	case <-time.After(time.Second):
		t.Fatal("session did not terminate")
	}
	if n := rt.manager.Status(mockASRModelID).RefCount; n != 1 {
		t.Fatalf("ASR references while decoding = %d", n)
	}
	if n := rt.manager.Status(mockVADModelID).RefCount; n != 1 {
		t.Fatalf("VAD references while decoding = %d", n)
	}
	if s := rt.residentBudget.Snapshot(); s.Used.ModelBytes != 4 || s.Used.WorkspaceBytes != 4 {
		t.Fatalf("while deadline expired: %+v", s)
	}
	unblock()
	deadline := time.After(2 * time.Second)
	for rt.manager.Status(mockASRModelID).RefCount != 0 || rt.manager.Status(mockVADModelID).RefCount != 0 {
		select {
		case <-deadline:
			t.Fatal("model references not released")
		default:
			runtime.Gosched()
		}
	}
	if s := rt.residentBudget.Snapshot(); s.Used.ModelBytes != 4 || s.Used.WorkspaceBytes != 0 {
		t.Fatalf("after decode: %+v", s)
	}
}
