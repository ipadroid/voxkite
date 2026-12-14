package mock

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// loadTTS loads a mock model and returns the concrete type so that the call
// counters can be asserted.
func loadTTS(t *testing.T, p *TTSProvider) *TTSModel {
	t.Helper()
	m, err := p.Load(context.Background(), speech.ModelSpec{ID: "mock"})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	concrete, ok := m.(*TTSModel)
	if !ok {
		t.Fatalf("Load() returned %T, want *TTSModel", m)
	}
	return concrete
}

// expectedSample is the deterministic sample value of the mock synthesiser.
func expectedSample(i int) float32 {
	return float32((i%256)-128) / 128 * 0.1
}

// expectedPCM16 is the little-endian PCM16 encoding of a mock sample.
func expectedPCM16(i int) []byte {
	v := float64(expectedSample(i))
	if v > 1 {
		v = 1
	}
	if v < -1 {
		v = -1
	}
	out := make([]byte, 2)
	binary.LittleEndian.PutUint16(out, uint16(int16(math.Round(v*32767))))
	return out
}

func TestTTSProviderCapabilities(t *testing.T) {
	p := NewTTSProvider(TTSOptions{})
	caps := p.Capabilities()
	if caps.Task != "tts" {
		t.Errorf("Capabilities().Task = %q, want %q", caps.Task, "tts")
	}
	if p.Name() == "" {
		t.Error("Name() is empty")
	}
}

func TestTTSSynthesizeSampleCountAndContent(t *testing.T) {
	p := NewTTSProvider(TTSOptions{SampleRate: 16000, MaxFrameSamples: 1000})
	m := loadTTS(t, p)
	// "你好" is two runes, so the mock produces 200 samples.
	stream, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "mock",
		Text:   "你好",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("Synthesize() error = %v", err)
	}
	frame, err := stream.ReadFrame(context.Background())
	if err != nil {
		t.Fatalf("ReadFrame() error = %v", err)
	}
	if frame.StartSample != 0 {
		t.Errorf("StartSample = %d, want 0", frame.StartSample)
	}
	if len(frame.Data) != 2*200 {
		t.Fatalf("frame holds %d bytes, want %d", len(frame.Data), 2*200)
	}
	for i := 0; i < 200; i++ {
		want := expectedPCM16(i)
		got := frame.Data[2*i : 2*i+2]
		if got[0] != want[0] || got[1] != want[1] {
			t.Fatalf("sample %d = %v, want %v", i, got, want)
		}
	}
	if _, err := stream.ReadFrame(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadFrame() error = %v, want io.EOF", err)
	}
}

func TestTTSFramesAreContinuous(t *testing.T) {
	p := NewTTSProvider(TTSOptions{SampleRate: 16000, MaxFrameSamples: 64})
	m := loadTTS(t, p)
	stream, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "mock",
		Text:   "ab",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("Synthesize() error = %v", err)
	}
	ctx := context.Background()
	wantSizes := []int{64, 64, 64, 8}
	for i, wantSize := range wantSizes {
		frame, err := stream.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame(%d) error = %v", i, err)
		}
		if frame.StartSample != int64(i*64) {
			t.Errorf("frame %d StartSample = %d, want %d", i, frame.StartSample, i*64)
		}
		if len(frame.Data) != 2*wantSize {
			t.Errorf("frame %d holds %d bytes, want %d", i, len(frame.Data), 2*wantSize)
		}
	}
	if _, err := stream.ReadFrame(ctx); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadFrame() error = %v, want io.EOF", err)
	}
}

func TestTTSStreamFormat(t *testing.T) {
	p := NewTTSProvider(TTSOptions{SampleRate: 16000, MaxFrameSamples: 64})
	m := loadTTS(t, p)
	stream, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "mock",
		Text:   "ab",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("Synthesize() error = %v", err)
	}
	want := speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 1}
	if got := stream.Format(); got != want {
		t.Errorf("Format() = %+v, want %+v", got, want)
	}
}

func TestTTSEmptyTextIsInvalid(t *testing.T) {
	p := NewTTSProvider(TTSOptions{})
	m := loadTTS(t, p)
	_, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "mock",
		Text:   "",
		Format: speech.FormatPCM16Mono16k,
	})
	if !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("Synthesize() error = %v, want ErrInvalidArgument", err)
	}
}

func TestTTSUnknownVoice(t *testing.T) {
	p := NewTTSProvider(TTSOptions{Voices: []speech.Voice{{ID: "alice"}, {ID: "bob"}}})
	m := loadTTS(t, p)
	if _, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "carol",
		Text:   "ab",
		Format: speech.FormatPCM16Mono16k,
	}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("Synthesize() error = %v, want ErrUnsupported", err)
	}
	if _, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "alice",
		Text:   "ab",
		Format: speech.FormatPCM16Mono16k,
	}); err != nil {
		t.Fatalf("Synthesize() error = %v, want nil", err)
	}
}

func TestTTSEmptyVoiceIsRejected(t *testing.T) {
	p := NewTTSProvider(TTSOptions{})
	m := loadTTS(t, p)
	if _, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Text:   "ab",
		Format: speech.FormatPCM16Mono16k,
	}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("Synthesize() error = %v, want ErrUnsupported", err)
	}
}

func TestTTSUnsupportedFormat(t *testing.T) {
	p := NewTTSProvider(TTSOptions{})
	m := loadTTS(t, p)
	cases := []speech.AudioFormat{
		{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1},
		{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 2},
	}
	for _, format := range cases {
		if _, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
			Voice:  "mock",
			Text:   "ab",
			Format: format,
		}); !errors.Is(err, speech.ErrUnsupported) {
			t.Errorf("Synthesize(%+v) error = %v, want ErrUnsupported", format, err)
		}
	}
}

func TestTTSSynthError(t *testing.T) {
	boom := speech.NewError(speech.CodeUnavailable, "synthesis failed")
	p := NewTTSProvider(TTSOptions{SynthError: boom})
	m := loadTTS(t, p)
	if _, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "mock",
		Text:   "ab",
		Format: speech.FormatPCM16Mono16k,
	}); !errors.Is(err, boom) {
		t.Fatalf("Synthesize() error = %v, want %v", err, boom)
	}
}

func TestTTSDelayUsesFakeClock(t *testing.T) {
	clk := NewFakeClock(testStart())
	p := NewTTSProviderWithClock(TTSOptions{Delay: 300 * time.Millisecond}, clk)
	m := loadTTS(t, p)
	type outcome struct {
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		_, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
			Voice:  "mock",
			Text:   "ab",
			Format: speech.FormatPCM16Mono16k,
		})
		done <- outcome{err: err}
	}()
	waitFor(t, "the synthesis delay timer", func() bool { return clk.PendingTimers() == 1 })
	select {
	case o := <-done:
		t.Fatalf("Synthesize returned before the clock advanced: %+v", o)
	default:
	}
	clk.Advance(300 * time.Millisecond)
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatalf("Synthesize() error = %v", o.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Synthesize did not return after the clock advanced")
	}
}

func TestTTSStreamCloseIsIdempotent(t *testing.T) {
	p := NewTTSProvider(TTSOptions{})
	m := loadTTS(t, p)
	stream, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "mock",
		Text:   "ab",
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("Synthesize() error = %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if _, err := stream.ReadFrame(context.Background()); !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("ReadFrame() after Close error = %v, want ErrCanceled", err)
	}
}

func TestTTSModelCloseIsIdempotent(t *testing.T) {
	p := NewTTSProvider(TTSOptions{})
	m := loadTTS(t, p)
	if err := m.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if got := m.CloseCalls(); got != 2 {
		t.Errorf("CloseCalls() = %d, want 2", got)
	}
	if _, err := m.Synthesize(context.Background(), speech.SynthesizeRequest{
		Voice:  "mock",
		Text:   "ab",
		Format: speech.FormatPCM16Mono16k,
	}); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("Synthesize() after Close error = %v, want ErrModelNotReady", err)
	}
}

func TestTTSSynthCallsCounter(t *testing.T) {
	p := NewTTSProvider(TTSOptions{})
	m := loadTTS(t, p)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := m.Synthesize(ctx, speech.SynthesizeRequest{
			Voice:  "mock",
			Text:   "ab",
			Format: speech.FormatPCM16Mono16k,
		}); err != nil {
			t.Fatalf("Synthesize() error = %v", err)
		}
	}
	if got := m.SynthCalls(); got != 3 {
		t.Errorf("SynthCalls() = %d, want 3", got)
	}
}
