package mock

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// loadASR loads a mock model and returns the concrete type so that the call
// counters can be asserted.
func loadASR(t *testing.T, p *ASRProvider) *ASRModel {
	t.Helper()
	m, err := p.Load(context.Background(), speech.ModelSpec{ID: "mock"})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	concrete, ok := m.(*ASRModel)
	if !ok {
		t.Fatalf("Load() returned %T, want *ASRModel", m)
	}
	return concrete
}

func testBuffer(samples ...float32) speech.AudioBuffer {
	return speech.AudioBuffer{
		Format:      speech.FormatPCM16Mono16k,
		Samples:     samples,
		StartSample: 1000,
	}
}

func TestASRProviderDefaultCapabilities(t *testing.T) {
	p := NewASRProvider(ASROptions{})
	caps := p.Capabilities()
	if caps.Task != "asr" {
		t.Errorf("Capabilities().Task = %q, want %q", caps.Task, "asr")
	}
	if caps.Streaming != speech.StreamingOffline {
		t.Errorf("Capabilities().Streaming = %q, want %q", caps.Streaming, speech.StreamingOffline)
	}
	if p.Name() == "" {
		t.Error("Name() is empty")
	}
}

func TestASRProviderExplicitCapabilities(t *testing.T) {
	want := speech.ModelCapabilities{ID: "mock-asr", Task: "asr", Streaming: speech.StreamingSimulated, Languages: []string{"zh"}}
	p := NewASRProvider(ASROptions{Capabilities: want})
	if got := p.Capabilities(); got.ID != want.ID || got.Streaming != want.Streaming {
		t.Errorf("Capabilities() = %+v, want %+v", got, want)
	}
}

func TestASRProviderLoadCountsAndError(t *testing.T) {
	p := NewASRProvider(ASROptions{})
	if got := p.LoadCalls(); got != 0 {
		t.Fatalf("LoadCalls() = %d, want 0", got)
	}
	m := loadASR(t, p)
	if m == nil {
		t.Fatal("Load() returned a nil model")
	}
	if got := p.LoadCalls(); got != 1 {
		t.Fatalf("LoadCalls() = %d, want 1", got)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}

	boom := speech.NewError(speech.CodeUnavailable, "load failed")
	p2 := NewASRProvider(ASROptions{LoadError: boom})
	if _, err := p2.Load(context.Background(), speech.ModelSpec{ID: "mock"}); !errors.Is(err, boom) {
		t.Fatalf("Load() error = %v, want %v", err, boom)
	}
	if got := p2.LoadCalls(); got != 1 {
		t.Fatalf("LoadCalls() = %d, want 1", got)
	}
}

func TestChecksum(t *testing.T) {
	// FNV-1a 32 over the little-endian IEEE-754 bit patterns of the samples.
	// 1.0 = 0x3F800000, -1.0 = 0xBF800000, 0.5 = 0x3F000000.
	const want = uint32(0xea57a4c8)
	if got := Checksum([]float32{1.0, -1.0, 0.5}); got != want {
		t.Errorf("Checksum() = 0x%08x, want 0x%08x", got, want)
	}
	if got := Checksum(nil); got != 0x811c9dc5 {
		t.Errorf("Checksum(nil) = 0x%08x, want 0x811c9dc5", got)
	}
	if Checksum([]float32{1.0}) == Checksum([]float32{-1.0}) {
		t.Error("Checksum() collided for +1.0 and -1.0")
	}
}

func TestASRDecodeIsDeterministic(t *testing.T) {
	buf := testBuffer(1.0, -1.0, 0.5)
	checksum := Checksum(buf.Samples)

	// The same buffer decoded by two independent models yields the same text.
	p1 := NewASRProvider(ASROptions{})
	m1 := loadASR(t, p1)
	p2 := NewASRProvider(ASROptions{})
	m2 := loadASR(t, p2)

	res1, err := m1.Decode(context.Background(), buf, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	res2, err := m2.Decode(context.Background(), buf, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	want := "seg-1-" + hex8(checksum)
	if res1.Text != want {
		t.Errorf("Decode().Text = %q, want %q", res1.Text, want)
	}
	if res1.Text != res2.Text {
		t.Errorf("two models produced different text: %q vs %q", res1.Text, res2.Text)
	}

	// A second decode of the same buffer keeps the checksum part and only
	// advances the call counter.
	res3, err := m1.Decode(context.Background(), buf, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if res3.Text != "seg-2-"+hex8(checksum) {
		t.Errorf("second Decode().Text = %q, want %q", res3.Text, "seg-2-"+hex8(checksum))
	}
	if got := m1.DecodeCalls(); got != 2 {
		t.Errorf("DecodeCalls() = %d, want 2", got)
	}
}

func hex8(v uint32) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		out[i] = digits[v&0xf]
		v >>= 4
	}
	return string(out)
}

func TestASRDecodeResultFields(t *testing.T) {
	p := NewASRProvider(ASROptions{Language: "zh"})
	m := loadASR(t, p)
	buf := testBuffer(0.1, 0.2, 0.3)
	res, err := m.Decode(context.Background(), buf, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if res.Language != "zh" {
		t.Errorf("Language = %q, want %q", res.Language, "zh")
	}
	if res.StartSample != buf.StartSample {
		t.Errorf("StartSample = %d, want %d", res.StartSample, buf.StartSample)
	}
	if want := buf.StartSample + int64(len(buf.Samples)); res.EndSample != want {
		t.Errorf("EndSample = %d, want %d", res.EndSample, want)
	}
}

func TestASRDecodeEmptyBuffer(t *testing.T) {
	p := NewASRProvider(ASROptions{})
	m := loadASR(t, p)
	res, err := m.Decode(context.Background(), speech.AudioBuffer{Format: speech.FormatPCM16Mono16k}, asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if res.Text != "" {
		t.Errorf("Text = %q, want empty", res.Text)
	}
	if res.StartSample != 0 || res.EndSample != 0 {
		t.Errorf("StartSample/EndSample = %d/%d, want 0/0", res.StartSample, res.EndSample)
	}
}

func TestASRDecodeUsesTextFunc(t *testing.T) {
	p := NewASRProvider(ASROptions{
		TextFunc: func(buf speech.AudioBuffer, call int) string {
			return "custom-" + hex8(uint32(call))
		},
	})
	m := loadASR(t, p)
	res, err := m.Decode(context.Background(), testBuffer(0.1), asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("Decode() error = %v", err)
	}
	if res.Text != "custom-00000001" {
		t.Errorf("Text = %q, want %q", res.Text, "custom-00000001")
	}
}

func TestASRDecodeErrorScript(t *testing.T) {
	first := speech.NewError(speech.CodeUnavailable, "first")
	second := speech.NewError(speech.CodeDeadlineExceeded, "second")
	p := NewASRProvider(ASROptions{DecodeErrors: []error{first, nil, second}})
	m := loadASR(t, p)
	ctx := context.Background()
	if _, err := m.Decode(ctx, testBuffer(0.1), asr.DecodeOptions{}); !errors.Is(err, first) {
		t.Fatalf("first Decode error = %v, want %v", err, first)
	}
	if _, err := m.Decode(ctx, testBuffer(0.1), asr.DecodeOptions{}); err != nil {
		t.Fatalf("second Decode error = %v, want nil", err)
	}
	if _, err := m.Decode(ctx, testBuffer(0.1), asr.DecodeOptions{}); !errors.Is(err, second) {
		t.Fatalf("third Decode error = %v, want %v", err, second)
	}
	if _, err := m.Decode(ctx, testBuffer(0.1), asr.DecodeOptions{}); err != nil {
		t.Fatalf("fourth Decode error = %v, want nil (script exhausted)", err)
	}
}

func TestASRDecodeDelayUsesFakeClock(t *testing.T) {
	clk := NewFakeClock(testStart())
	p := NewASRProviderWithClock(ASROptions{Delay: 250 * time.Millisecond}, clk)
	m := loadASR(t, p)
	type outcome struct {
		res asr.SegmentResult
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := m.Decode(context.Background(), testBuffer(0.1), asr.DecodeOptions{})
		done <- outcome{res: res, err: err}
	}()

	waitFor(t, "the decode delay timer", func() bool { return clk.PendingTimers() == 1 })
	select {
	case o := <-done:
		t.Fatalf("Decode returned before the clock advanced: %+v", o)
	default:
	}
	clk.Advance(250 * time.Millisecond)
	select {
	case o := <-done:
		if o.err != nil {
			t.Fatalf("Decode() error = %v", o.err)
		}
		if o.res.Text == "" {
			t.Error("Decode() returned empty text")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Decode did not return after the clock advanced")
	}
}

func TestASRDecodeDelayHonoursContext(t *testing.T) {
	clk := NewFakeClock(testStart())
	p := NewASRProviderWithClock(ASROptions{Delay: time.Hour}, clk)
	m := loadASR(t, p)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := m.Decode(ctx, testBuffer(0.1), asr.DecodeOptions{})
		done <- err
	}()
	waitFor(t, "the decode delay timer", func() bool { return clk.PendingTimers() == 1 })
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Decode() error = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Decode did not return after the context was cancelled")
	}
}

func TestASRCloseIsIdempotentAndFinal(t *testing.T) {
	p := NewASRProvider(ASROptions{})
	m := loadASR(t, p)
	if err := m.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if got := m.CloseCalls(); got != 2 {
		t.Errorf("CloseCalls() = %d, want 2", got)
	}
	if !m.Closed() {
		t.Error("Closed() = false, want true")
	}
	_, err := m.Decode(context.Background(), testBuffer(0.1), asr.DecodeOptions{})
	if !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("Decode() after Close error = %v, want ErrModelNotReady", err)
	}
}

func TestASRNewStreamUnsupported(t *testing.T) {
	p := NewASRProvider(ASROptions{})
	m := loadASR(t, p)
	if _, err := m.NewStream(context.Background(), asr.DecodeOptions{}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("NewStream() error = %v, want ErrUnsupported", err)
	}
	if got := m.NewStreamCalls(); got != 1 {
		t.Errorf("NewStreamCalls() = %d, want 1", got)
	}
}

func TestASRStreamScriptedResults(t *testing.T) {
	results := [][]asr.SegmentResult{
		{{Text: "a", StartSample: 0, EndSample: 10}},
		{{Text: "b", StartSample: 10, EndSample: 20}, {Text: "c", StartSample: 20, EndSample: 30}},
	}
	p := NewASRProvider(ASROptions{StreamResults: results})
	m := loadASR(t, p)
	stream, err := m.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("NewStream() error = %v", err)
	}
	ctx := context.Background()
	if err := stream.Feed(ctx, testBuffer(0.1)); err != nil {
		t.Fatalf("Feed() error = %v", err)
	}
	got, err := stream.DecodeAvailable(ctx)
	if err != nil {
		t.Fatalf("DecodeAvailable() error = %v", err)
	}
	if len(got) != 1 || got[0].Text != "a" {
		t.Fatalf("first DecodeAvailable() = %+v, want one result %q", got, "a")
	}
	got, err = stream.DecodeAvailable(ctx)
	if err != nil {
		t.Fatalf("DecodeAvailable() error = %v", err)
	}
	if len(got) != 2 || got[0].Text != "b" || got[1].Text != "c" {
		t.Fatalf("second DecodeAvailable() = %+v, want two results", got)
	}
	got, err = stream.DecodeAvailable(ctx)
	if err != nil {
		t.Fatalf("DecodeAvailable() error = %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("third DecodeAvailable() = %+v, want empty", got)
	}
	final, err := stream.Finish(ctx)
	if err != nil {
		t.Fatalf("Finish() error = %v", err)
	}
	if final.Text != "c" {
		t.Errorf("Finish() text = %q, want %q", final.Text, "c")
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
}

func TestASRStreamFinishWithoutResults(t *testing.T) {
	p := NewASRProvider(ASROptions{StreamResults: [][]asr.SegmentResult{{}}})
	m := loadASR(t, p)
	stream, err := m.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatalf("NewStream() error = %v", err)
	}
	final, err := stream.Finish(context.Background())
	if err != nil {
		t.Fatalf("Finish() error = %v", err)
	}
	if final != (asr.SegmentResult{}) {
		t.Errorf("Finish() = %+v, want the zero result", final)
	}
}
