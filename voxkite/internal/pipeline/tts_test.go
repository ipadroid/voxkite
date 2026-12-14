package pipeline

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// --- fakes -----------------------------------------------------------------

// fakeTracker counts the provider streams that are open at the same time.
type fakeTracker struct {
	mu      sync.Mutex
	open    int
	maxOpen int
}

func (t *fakeTracker) opened() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.open++
	if t.open > t.maxOpen {
		t.maxOpen = t.open
	}
}

func (t *fakeTracker) closed() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.open--
}

func (t *fakeTracker) peak() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.maxOpen
}

type fakeChunkStream struct {
	mu      sync.Mutex
	format  speech.AudioFormat
	frames  []speech.AudioFrame
	pos     int
	closed  bool
	reads   int
	tracker *fakeTracker
}

func (f *fakeChunkStream) ReadFrame(ctx context.Context) (speech.AudioFrame, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return speech.AudioFrame{}, err
		}
	}
	if f.pos >= len(f.frames) {
		return speech.AudioFrame{}, io.EOF
	}
	frame := f.frames[f.pos]
	f.pos++
	return frame, nil
}

func (f *fakeChunkStream) Format() speech.AudioFormat { return f.format }

func (f *fakeChunkStream) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		if f.tracker != nil {
			f.tracker.closed()
		}
	}
	return nil
}

func (f *fakeChunkStream) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

type fakeSynth struct {
	mu       sync.Mutex
	requests []speech.SynthesizeRequest
	texts    []string
	formats  []speech.AudioFormat
	errs     []error
	streams  []*fakeChunkStream
	opened   []*fakeChunkStream
	tracker  *fakeTracker
}

func (f *fakeSynth) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	idx := len(f.requests)
	f.requests = append(f.requests, req)
	f.texts = append(f.texts, req.Text)
	if idx < len(f.errs) && f.errs[idx] != nil {
		return nil, f.errs[idx]
	}
	format := speech.FormatPCM16Mono16k
	if idx < len(f.formats) {
		format = f.formats[idx]
	}
	stream := &fakeChunkStream{format: format}
	if idx < len(f.streams) && f.streams[idx] != nil {
		stream = f.streams[idx]
	}
	if f.tracker == nil {
		f.tracker = &fakeTracker{}
	}
	stream.tracker = f.tracker
	f.opened = append(f.opened, stream)
	f.tracker.opened()
	return stream, nil
}

func (f *fakeSynth) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func (f *fakeSynth) receivedTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

// byteCounter counts one token per byte.
type byteCounter struct{}

func (byteCounter) CountTokens(_ context.Context, text string) (int, error) { return len(text), nil }

// fixedCounter returns the same token count for every text.
type fixedCounter struct{ tokens int }

func (c fixedCounter) CountTokens(context.Context, string) (int, error) { return c.tokens, nil }

// --- helpers ---------------------------------------------------------------

// frameOf builds a PCM16 mono frame of samples samples.
func frameOf(startSample int64, samples int) speech.AudioFrame {
	data := make([]byte, samples*2)
	for i := range data {
		data[i] = byte(i + 1)
	}
	return speech.AudioFrame{
		Format:      speech.FormatPCM16Mono16k,
		Data:        data,
		StartSample: startSample,
	}
}

func readAllFrames(t *testing.T, stream speech.AudioStream) ([]speech.AudioFrame, error) {
	t.Helper()
	var frames []speech.AudioFrame
	for {
		frame, err := stream.ReadFrame(context.Background())
		if err != nil {
			if errors.Is(err, io.EOF) {
				return frames, nil
			}
			return frames, err
		}
		frames = append(frames, frame)
	}
}

func concatData(frames []speech.AudioFrame) []byte {
	var out []byte
	for _, f := range frames {
		out = append(out, f.Data...)
	}
	return out
}

// --- tests -----------------------------------------------------------------

func TestSynthesizeChunkedOrderAndConcatenation(t *testing.T) {
	first := frameOf(0, 4)
	second := frameOf(0, 2)
	third := frameOf(0, 6)
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{first}},
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{second}},
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{third}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Model:  "kokoro",
		Voice:  "af_heart",
		Speed:  1.5,
		Text:   "alpha. bravo. charlie.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	for i, req := range synth.requests {
		if req.Model != "kokoro" || req.Voice != "af_heart" || req.Speed != 1.5 || req.Format != speech.FormatPCM16Mono16k {
			t.Fatalf("request %d did not pass through: %+v", i, req)
		}
	}
	frames, err := readAllFrames(t, stream)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := synth.receivedTexts(); len(got) != 3 ||
		got[0] != "alpha." || got[1] != "bravo." || got[2] != "charlie." {
		t.Fatalf("provider received %q", got)
	}
	if len(frames) != 3 {
		t.Fatalf("got %d frames, want 3", len(frames))
	}
	want := append(append(append([]byte{}, first.Data...), second.Data...), third.Data...)
	got := concatData(frames)
	if len(got) != len(want) {
		t.Fatalf("concatenated %d bytes, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("byte %d = %d, want %d", i, got[i], want[i])
		}
	}
	// The provider start sample is relative to its own request and must be
	// rewritten to the timeline of the concatenated output.
	if frames[0].StartSample != 0 || frames[1].StartSample != 4 || frames[2].StartSample != 6 {
		t.Fatalf("start samples = %d %d %d", frames[0].StartSample, frames[1].StartSample, frames[2].StartSample)
	}
	// At most one provider stream may be open at a time: the previous chunk
	// is closed before the next one is started.
	if peak := synth.tracker.peak(); peak != 1 {
		t.Fatalf("%d provider streams were open at the same time, want 1", peak)
	}
	for i, stream := range synth.opened {
		if !stream.isClosed() {
			t.Fatalf("provider stream %d was not closed", i)
		}
	}
}

func TestSynthesizeChunkedStartSampleIsContinuous(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 3), frameOf(0, 5)}},
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha. bravo.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	frames, err := readAllFrames(t, stream)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var offset int64
	for i, frame := range frames {
		if frame.StartSample != offset {
			t.Fatalf("frame %d start sample = %d, want %d", i, frame.StartSample, offset)
		}
		offset += int64(len(frame.Data) / 2)
	}
	if offset != 10 {
		t.Fatalf("total samples = %d, want 10", offset)
	}
}

func TestSynthesizeChunkedGap(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 4)}},
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha. bravo.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{
		Limits:       SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8},
		GapSamples:   800,
		FrameSamples: 160,
	})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	frames, err := readAllFrames(t, stream)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	// 1 audio frame + 5 silence frames (800 samples / 160) + 1 audio frame.
	if len(frames) != 7 {
		t.Fatalf("got %d frames, want 7", len(frames))
	}
	gapSamples := 0
	for i, frame := range frames[1:6] {
		if len(frame.Data) != 160*2 {
			t.Fatalf("gap frame %d has %d bytes, want 320", i, len(frame.Data))
		}
		for _, b := range frame.Data {
			if b != 0 {
				t.Fatalf("gap frame %d is not silent", i)
			}
		}
		gapSamples += len(frame.Data) / 2
	}
	if gapSamples != 800 {
		t.Fatalf("gap has %d samples, want 800", gapSamples)
	}
	if len(frames[0].Data) != 8 || len(frames[6].Data) != 4 {
		t.Fatal("audio frames were replaced by silence")
	}
	if frames[0].StartSample != 0 {
		t.Fatalf("first frame starts at %d", frames[0].StartSample)
	}
	if frames[1].StartSample != 4 {
		t.Fatalf("gap starts at %d, want 4", frames[1].StartSample)
	}
	if frames[6].StartSample != 4+800 {
		t.Fatalf("last frame starts at %d, want %d", frames[6].StartSample, 4+800)
	}
}

func TestSynthesizeChunkedGapNeedsPCM16Mono(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 16000, Channels: 2}, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text: "alpha. bravo.",
	}, SynthesisOptions{
		Limits:       SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8},
		GapSamples:   80,
		FrameSamples: 40,
	})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	_, err = readAllFrames(t, stream)
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("error = %v, want UNSUPPORTED", err)
	}
}

func TestSynthesizeChunkedGapResolver(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 4)}},
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	calls := 0
	var seen speech.AudioFormat
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha. bravo.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{
		Limits:       SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8},
		FrameSamples: 160,
		Gap: func(format speech.AudioFormat) int {
			calls++
			seen = format
			// 10 ms of silence at the rate of the output.
			return format.SampleRate / 100
		},
	})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	frames, err := readAllFrames(t, stream)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if calls != 1 {
		t.Fatalf("the resolver was called %d times, want 1", calls)
	}
	if seen != speech.FormatPCM16Mono16k {
		t.Fatalf("the resolver saw %+v, want the format of the first chunk", seen)
	}
	// 1 audio frame + 1 silence frame (160 samples) + 1 audio frame.
	if len(frames) != 3 {
		t.Fatalf("got %d frames, want 3", len(frames))
	}
	if len(frames[1].Data) != 160*2 {
		t.Fatalf("the gap frame has %d bytes, want 320", len(frames[1].Data))
	}
	for _, b := range frames[1].Data {
		if b != 0 {
			t.Fatal("the gap frame is not silent")
		}
	}
	if frames[1].StartSample != 4 || frames[2].StartSample != 4+160 {
		t.Fatalf("gap starts at %d and the last frame at %d", frames[1].StartSample, frames[2].StartSample)
	}
}

func TestSynthesizeChunkedGapResolverRejectsNegative(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 4)}},
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha. bravo.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{
		Limits:       SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8},
		FrameSamples: 160,
		Gap:          func(speech.AudioFormat) int { return -1 },
	})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	if _, err := readAllFrames(t, stream); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("error = %v, want INVALID_ARGUMENT", err)
	}
}

func TestSynthesizeChunkedGapOptionConflicts(t *testing.T) {
	limits := SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8}
	tests := []struct {
		name string
		opts SynthesisOptions
	}{
		{"gap without frame size", SynthesisOptions{Limits: limits, Gap: func(speech.AudioFormat) int { return 0 }}},
		{"gap and gap samples", SynthesisOptions{Limits: limits, FrameSamples: 16, GapSamples: 8, Gap: func(speech.AudioFormat) int { return 8 }}},
	}
	for _, tt := range tests {
		_, err := SynthesizeChunked(context.Background(), &fakeSynth{}, speech.SynthesizeRequest{
			Text:   "alpha.",
			Format: speech.FormatPCM16Mono16k,
		}, tt.opts)
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Errorf("%s: error = %v, want INVALID_ARGUMENT", tt.name, err)
		}
	}
}

func TestSynthesizeChunkedTokenLimitReSplits(t *testing.T) {
	synth := &fakeSynth{}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha beta gamma delta",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{
		Limits:       SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 200, MaxChunkTokens: 8},
		TokenCounter: byteCounter{},
	})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	if _, err := readAllFrames(t, stream); err != nil {
		t.Fatalf("read: %v", err)
	}
	texts := synth.receivedTexts()
	if len(texts) < 2 {
		t.Fatalf("expected the chunk to be re-split, got %q", texts)
	}
	for _, text := range texts {
		if len(text) > 8 {
			t.Fatalf("provider received %q with %d bytes, want at most 8", text, len(text))
		}
	}
	if got := strings.Join(texts, " "); got != "alpha beta gamma delta" {
		t.Fatalf("re-split text = %q", got)
	}
}

func TestSynthesizeChunkedTokenLimitUnsplittable(t *testing.T) {
	synth := &fakeSynth{}
	_, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text: "秘密",
	}, SynthesisOptions{
		Limits:       SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 200, MaxChunkTokens: 1},
		TokenCounter: fixedCounter{tokens: 99},
	})
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("error = %v, want RESOURCE_EXHAUSTED", err)
	}
	if strings.Contains(err.Error(), "秘密") {
		t.Fatalf("error carries the input text: %v", err)
	}
}

func TestSynthesizeChunkedInvalidArguments(t *testing.T) {
	limits := SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8}
	tests := []struct {
		name   string
		model  ChunkSynthesizer
		text   string
		opts   SynthesisOptions
		format speech.AudioFormat
	}{
		{name: "nil model", model: nil, text: "hello", opts: SynthesisOptions{Limits: limits}},
		{name: "zero input bytes", model: &fakeSynth{}, text: "hello", opts: SynthesisOptions{Limits: SynthesisLimits{MaxChunkBytes: 8}}},
		{name: "zero chunk bytes", model: &fakeSynth{}, text: "hello", opts: SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200}}},
		{name: "chunk above input", model: &fakeSynth{}, text: "hello", opts: SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 4, MaxChunkBytes: 8}}},
		{name: "negative tokens", model: &fakeSynth{}, text: "hello", opts: SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8, MaxChunkTokens: -1}}},
		{name: "negative gap", model: &fakeSynth{}, text: "hello", opts: SynthesisOptions{Limits: limits, GapSamples: -1}},
		{name: "gap without frame size", model: &fakeSynth{}, text: "hello", opts: SynthesisOptions{Limits: limits, GapSamples: 10}},
		{name: "tokens without counter", model: &fakeSynth{}, text: "hello", opts: SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8, MaxChunkTokens: 4}}},
		{name: "empty text", model: &fakeSynth{}, text: "   ", opts: SynthesisOptions{Limits: limits}},
		{name: "text above input", model: &fakeSynth{}, text: "hello world", opts: SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 4, MaxChunkBytes: 4}}},
	}
	for _, tt := range tests {
		_, err := SynthesizeChunked(context.Background(), tt.model, speech.SynthesizeRequest{Text: tt.text, Format: tt.format}, tt.opts)
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Errorf("%s: error = %v, want INVALID_ARGUMENT", tt.name, err)
		}
	}
}

func TestSynthesizeChunkedNilContextUsesBackground(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	//nolint:staticcheck // a nil context must be tolerated.
	stream, err := SynthesizeChunked(nil, synth, speech.SynthesizeRequest{Text: "hello"}, SynthesisOptions{
		Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 200},
	})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	if _, err := readAllFrames(t, stream); err != nil {
		t.Fatalf("read: %v", err)
	}
}

func TestSynthesizeChunkedIsLazy(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2), frameOf(0, 2)}},
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha. bravo.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	if _, err := stream.ReadFrame(context.Background()); err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if got := synth.callCount(); got != 1 {
		t.Fatalf("provider was called %d times after the first frame, want 1", got)
	}
	if _, err := stream.ReadFrame(context.Background()); err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if got := synth.callCount(); got != 1 {
		t.Fatalf("provider was called %d times before the first chunk ended, want 1", got)
	}
}

func TestSynthesizeChunkedCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2), frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(ctx, synth, speech.SynthesizeRequest{
		Text:   "alpha. bravo.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	if _, err := stream.ReadFrame(ctx); err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	cancel()
	_, err = stream.ReadFrame(ctx)
	if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("error = %v, want CANCELED", err)
	}
	if !synth.opened[0].isClosed() {
		t.Fatal("the provider stream was not closed on cancellation")
	}
}

func TestSynthesizeChunkedProviderError(t *testing.T) {
	boom := errors.New("provider boom")
	synth := &fakeSynth{errs: []error{boom}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 200}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	_, err = stream.ReadFrame(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("error = %v, want the provider error", err)
	}
	if err != boom {
		t.Fatalf("error = %v, want the provider error unchanged", err)
	}
}

func TestSynthesizeChunkedFormatMismatch(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
		{format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 22050, Channels: 1}, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha. bravo.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	_, err = readAllFrames(t, stream)
	if speech.CodeOf(err) != speech.CodeInternal {
		t.Fatalf("error = %v, want INTERNAL", err)
	}
	if strings.Contains(err.Error(), "alpha") {
		t.Fatalf("error carries the input text: %v", err)
	}
}

func TestSynthesizeChunkedCloseIsIdempotentAndEndsTheStream(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 200}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	if _, err := stream.ReadFrame(context.Background()); err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if !synth.opened[0].isClosed() {
		t.Fatal("the provider stream was not closed")
	}
	if _, err := stream.ReadFrame(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadFrame after Close = %v, want io.EOF", err)
	}
}

func TestSynthesizeChunkedEndsWithEOF(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 200}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	frames, err := readAllFrames(t, stream)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("got %d frames, want 1", len(frames))
	}
	if _, err := stream.ReadFrame(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadFrame at the end = %v, want io.EOF", err)
	}
}

func TestSynthesizeChunkedConcurrentReadAndClose(t *testing.T) {
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2), frameOf(0, 2)}},
		{format: speech.FormatPCM16Mono16k, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text:   "alpha. bravo.",
		Format: speech.FormatPCM16Mono16k,
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 8}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, err := stream.ReadFrame(context.Background()); err != nil && !errors.Is(err, io.EOF) {
					t.Errorf("ReadFrame: %v", err)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 50; j++ {
			if err := stream.Close(); err != nil {
				t.Errorf("Close: %v", err)
				return
			}
		}
	}()
	wg.Wait()
}

func TestSynthesizeChunkedFormatIsTheFirstChunkFormat(t *testing.T) {
	format := speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 22050, Channels: 1}
	synth := &fakeSynth{streams: []*fakeChunkStream{
		{format: format, frames: []speech.AudioFrame{frameOf(0, 2)}},
	}}
	stream, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text: "alpha.",
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 200}})
	if err != nil {
		t.Fatalf("SynthesizeChunked: %v", err)
	}
	if got := stream.Format(); got != format {
		t.Fatalf("Format() = %+v, want %+v", got, format)
	}
}

func TestSynthesizeChunkedSplitErrorIsPassedThrough(t *testing.T) {
	synth := &fakeSynth{}
	_, err := SynthesizeChunked(context.Background(), synth, speech.SynthesizeRequest{
		Text: "a\x00b",
	}, SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 200, MaxChunkBytes: 200}})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("error = %v, want INVALID_ARGUMENT", err)
	}
	if synth.callCount() != 0 {
		t.Fatal("the provider was called for an invalid text")
	}
}
