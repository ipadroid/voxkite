package benchmarks

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type decodeStub struct {
	calls int
	fn    func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error)
}

func (m *decodeStub) Decode(c context.Context, b speech.AudioBuffer, o asr.DecodeOptions) (asr.SegmentResult, error) {
	m.calls++
	return m.fn(c, b, o)
}
func (*decodeStub) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.ErrUnsupported
}
func (*decodeStub) Close() error { return nil }
func buffer() speech.AudioBuffer {
	return speech.AudioBuffer{Format: speech.FormatPCM16Mono16k, Samples: make([]float32, 16000), StartSample: 42}
}
func clock() func() time.Time {
	times := []time.Time{time.Unix(1, 0), time.Unix(1, 250000000)}
	return func() time.Time { v := times[0]; times = times[1:]; return v }
}
func TestMeasureDecode(t *testing.T) {
	ctx := context.WithValue(context.Background(), struct{}{}, "value")
	b := buffer()
	b.Samples[0] = 0.5
	opts := asr.DecodeOptions{Language: "en", ITN: true, ContextPrompt: "prompt"}
	want := asr.SegmentResult{Text: "result", EndSample: 42}
	m := &decodeStub{fn: func(c context.Context, got speech.AudioBuffer, o asr.DecodeOptions) (asr.SegmentResult, error) {
		if c != ctx || !reflect.DeepEqual(got, b) || &got.Samples[0] != &b.Samples[0] || o != opts {
			t.Error("arguments changed")
		}
		return want, nil
	}}
	result, sample, err := measureDecode(ctx, m, b, opts, clock())
	if err != nil || result != want || sample != (DecodeSample{time.Second, 250 * time.Millisecond, 0.25}) || m.calls != 1 {
		t.Fatalf("result=%+v sample=%+v err=%v calls=%d", result, sample, err, m.calls)
	}
}
func TestValidation(t *testing.T) {
	m := &decodeStub{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
		t.Fatal("unexpected decode")
		return asr.SegmentResult{}, nil
	}}
	bad := buffer()
	bad.Format.SampleRate = 0
	stereo := buffer()
	stereo.Format.Channels = 2
	empty := buffer()
	empty.Samples = nil
	var typedNil *decodeStub
	for _, tc := range []struct {
		name  string
		model asr.ASRModel
		buf   speech.AudioBuffer
	}{{"nil", nil, buffer()}, {"typed nil", typedNil, buffer()}, {"format", m, bad}, {"stereo", m, stereo}, {"empty", m, empty}} {
		t.Run(tc.name, func(t *testing.T) {
			_, s, e := measureDecode(context.Background(), tc.model, tc.buf, asr.DecodeOptions{}, func() time.Time { t.Fatal("clock called"); return time.Time{} })
			if speech.CodeOf(e) != speech.CodeInvalidArgument || s != (DecodeSample{}) {
				t.Fatalf("sample=%+v err=%v", s, e)
			}
		})
	}
	if m.calls != 0 {
		t.Fatalf("calls=%d", m.calls)
	}
}
func TestProviderErrorIsPreserved(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		ctx, cancel := context.WithCancel(context.Background())
		expected := errors.New("provider failure")
		if cancelled {
			expected = context.Canceled
		}
		want := asr.SegmentResult{Text: "partial"}
		m := &decodeStub{fn: func(c context.Context, _ speech.AudioBuffer, _ asr.DecodeOptions) (asr.SegmentResult, error) {
			if c != ctx {
				t.Error("context changed")
			}
			if cancelled {
				cancel()
			}
			return want, expected
		}}
		got, s, err := measureDecode(ctx, m, buffer(), asr.DecodeOptions{}, clock())
		cancel()
		if got != want || s != (DecodeSample{}) || err != expected || m.calls != 1 {
			t.Fatalf("got=%+v sample=%+v err=%v calls=%d", got, s, err, m.calls)
		}
	}
}

func TestMeasureDecodeCancellation(t *testing.T) {
	t.Run("before decode", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		m := &decodeStub{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
			return asr.SegmentResult{}, nil
		}}
		_, sample, err := measureDecode(ctx, m, buffer(), asr.DecodeOptions{}, clock())
		if !errors.Is(err, context.Canceled) || sample != (DecodeSample{}) || m.calls != 0 {
			t.Fatalf("sample=%+v err=%v calls=%d", sample, err, m.calls)
		}
	})
	t.Run("during decode", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		want := asr.SegmentResult{Text: "provider result"}
		m := &decodeStub{fn: func(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
			cancel()
			return want, nil
		}}
		got, sample, err := measureDecode(ctx, m, buffer(), asr.DecodeOptions{}, clock())
		if !errors.Is(err, context.Canceled) || got != want || sample != (DecodeSample{}) || m.calls != 1 {
			t.Fatalf("result=%+v sample=%+v err=%v calls=%d", got, sample, err, m.calls)
		}
	})
}
