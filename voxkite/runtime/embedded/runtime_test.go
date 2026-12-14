package embedded

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// The identifiers of the mock models used by the tests.
const (
	mockASRModelID = "mock-asr"
	mockVADModelID = "mock-vad"
)

// testConfig returns a configuration that matches the mock providers.
func testConfig() *config.Config {
	cfg := config.Default()
	cfg.Runtime.Mode = "embedded"
	cfg.ASR.Provider = "mock"
	cfg.ASR.Model = mockASRModelID
	cfg.ASR.Language = ""
	cfg.VAD.Provider = "mock"
	return &cfg
}

// testResolver returns a resolver that knows the two mock models.
func testResolver() StaticResolver {
	return StaticResolver{Specs: map[string]speech.ModelSpec{
		mockASRModelID: {ID: mockASRModelID, Version: "v1", Path: "/models/mock-asr"},
		mockVADModelID: {ID: mockVADModelID, Version: "v1", Path: "/models/mock-vad"},
	}}
}

// newTestRuntime builds a started runtime backed by the mock providers.
func newTestRuntime(t *testing.T, mutate func(*Options)) *Runtime {
	t.Helper()
	opts := Options{
		Config:     testConfig(),
		ASR:        mock.NewASRProvider(mock.ASROptions{Capabilities: speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline}}),
		VAD:        mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}),
		Resolver:   testResolver(),
		VADModelID: mockVADModelID,
	}
	if mutate != nil {
		mutate(&opts)
	}
	rt, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

// speechWAV builds a WAV stream that holds one second of silence, one second
// of tone and one second of silence.
func speechWAV(t *testing.T, rate int) []byte {
	t.Helper()
	const second = 16000
	samples := make([]float32, 0, 3*second)
	for i := 0; i < second; i++ {
		samples = append(samples, 0)
	}
	for i := 0; i < second; i++ {
		samples = append(samples, float32(0.5*math.Sin(2*math.Pi*440*float64(i)/float64(rate))))
	}
	for i := 0; i < second; i++ {
		samples = append(samples, 0)
	}
	var buf bytes.Buffer
	writer, err := audio.NewWAVWriter(&buf, rate, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	if err := writer.WriteFloat32(samples); err != nil {
		t.Fatalf("WriteFloat32: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return buf.Bytes()
}

func TestNewRejectsMissingProviders(t *testing.T) {
	cases := map[string]func(*Options){
		"asr":      func(o *Options) { o.ASR = nil },
		"vad":      func(o *Options) { o.VAD = nil },
		"resolver": func(o *Options) { o.Resolver = nil },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			opts := Options{
				Config:   testConfig(),
				ASR:      mock.NewASRProvider(mock.ASROptions{}),
				VAD:      mock.NewVADProvider(mock.VADOptions{}),
				Resolver: testResolver(),
			}
			mutate(&opts)
			if _, err := New(opts); speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Fatalf("New error = %v, want INVALID_ARGUMENT", err)
			}
		})
	}
}

func TestRuntimeMustBeStarted(t *testing.T) {
	rt, err := New(Options{
		Config:   testConfig(),
		ASR:      mock.NewASRProvider(mock.ASROptions{}),
		VAD:      mock.NewVADProvider(mock.VADOptions{}),
		Resolver: testResolver(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{}); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("Transcribe before Start = %v, want UNAVAILABLE", err)
	}
	if _, err := rt.NewSession(context.Background(), speech.SessionConfig{}); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("NewSession before Start = %v, want UNAVAILABLE", err)
	}
	if _, err := rt.Capabilities(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("Capabilities before Start = %v, want UNAVAILABLE", err)
	}
}

func TestStartIsIdempotent(t *testing.T) {
	rt, err := New(Options{
		Config:   testConfig(),
		ASR:      mock.NewASRProvider(mock.ASROptions{}),
		VAD:      mock.NewVADProvider(mock.VADOptions{}),
		Resolver: testResolver(),
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := rt.Start(context.Background()); err != nil {
			t.Fatalf("Start %d: %v", i, err)
		}
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if err := rt.Start(context.Background()); speech.CodeOf(err) != speech.CodeUnavailable {
		t.Fatalf("Start after Close = %v, want UNAVAILABLE", err)
	}
}

func TestTranscribeWAVEndToEnd(t *testing.T) {
	rt := newTestRuntime(t, nil)
	wav := speechWAV(t, 16000)

	tr, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio: bytes.NewReader(wav),
		Mode:  speech.ModeRaw,
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if tr.RawText == "" {
		t.Fatal("the transcript is empty")
	}
	if tr.SelectedText != tr.RawText {
		t.Errorf("SelectedText = %q, want the raw text", tr.SelectedText)
	}
	if tr.NormalizedText != "" || tr.RewrittenText != "" {
		t.Errorf("the raw mode produced a processed text: %+v", tr)
	}
	if len(tr.Segments) == 0 {
		t.Fatal("the transcript holds no segment")
	}
	for _, seg := range tr.Segments {
		if seg.Text == "" {
			t.Errorf("the segment %d holds no text", seg.SegmentID)
		}
		if seg.EndSample <= seg.StartSample {
			t.Errorf("the segment %d has an empty range: %+v", seg.SegmentID, seg)
		}
	}
}

func TestTranscribeDrainsPrivateSession(t *testing.T) {
	const (
		rate          = 16000
		prefixSamples = 90 * rate
		rawText       = "  tail speech.  "
	)
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = mock.NewASRProvider(mock.ASROptions{
			Capabilities: speech.ModelCapabilities{Streaming: speech.StreamingOffline},
			TextFunc:     func(speech.AudioBuffer, int) string { return rawText },
		})
		o.VAD = mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability, WindowSamples: 320})
	})
	short := speechWAV(t, rate)
	want, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio: bytes.NewReader(short), Mode: speech.ModeRaw,
	})
	if err != nil || len(want.Segments) != 1 {
		t.Fatalf("short transcription: %+v, %v", want, err)
	}

	var long bytes.Buffer
	writer, err := audio.NewWAVWriter(&long, rate, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.WritePCM16(make([]byte, 2*prefixSamples)); err != nil {
		t.Fatal(err)
	}
	if err := writer.WritePCM16(short[44:]); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	got, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{Audio: &long, Mode: speech.ModeRaw})
	if err != nil {
		t.Fatal(err)
	}
	if got.RawText != rawText || got.SelectedText != rawText || len(got.Segments) != 1 {
		t.Fatalf("tail transcription: %+v", got)
	}
	seg := got.Segments[0]
	if seg.Text != rawText || seg.StartSample != prefixSamples+want.Segments[0].StartSample ||
		seg.EndSample != prefixSamples+want.Segments[0].EndSample {
		t.Fatalf("tail segment = %+v, want the short segment %+v shifted by %d samples", seg, want.Segments[0], prefixSamples)
	}
	assertTranscriptionReleased(t, rt)
}

func TestPublicSessionReportsSlowConsumer(t *testing.T) {
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.Resources.SlowConsumerTimeout = config.Duration(20 * time.Millisecond)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	sess, err := rt.NewSession(ctx, speech.SessionConfig{Mode: speech.ModeRaw})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := sess.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	frame := speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 8192)}
	for frame.StartSample < 90*16000 {
		if err := sess.Feed(ctx, frame); err != nil {
			break
		}
		frame.StartSample += int64(len(frame.Data) / 2)
	}
	if _, err := sess.Finish(ctx); speech.CodeOf(err) != speech.CodeSlowConsumer {
		t.Fatalf("Finish: %v, want SLOW_CONSUMER", err)
	}
	if first := <-sess.Events(); first.Type != speech.EventSessionCreated {
		t.Fatalf("first queued event = %s, want %s", first.Type, speech.EventSessionCreated)
	}
}

type transcriptionReaderFunc func([]byte) (int, error)

func (f transcriptionReaderFunc) Read(p []byte) (int, error) { return f(p) }

func TestTranscribeClosesPrivateSessionOnError(t *testing.T) {
	readErr := errors.New("PCM read failed")
	decodeErr := speech.NewError(speech.CodeUnavailable, "decode failed")
	closeErr := errors.New("detector close failed")
	for _, tc := range []struct {
		name string
		want error
	}{
		{"read", readErr},
		{"cancel", context.Canceled},
		{"finish", decodeErr},
		{"success", closeErr},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newTestRuntime(t, func(o *Options) {
				o.VAD = mock.NewVADProvider(mock.VADOptions{
					Mode:       mock.VADFrameProbability,
					CloseError: speech.WrapError(speech.CodeInternal, closeErr, "closing mock detector"),
				})
				if tc.name == "finish" {
					o.Config.VAD.SilenceEnd = config.Duration(2 * time.Second)
					o.ASR = mock.NewASRProvider(mock.ASROptions{
						Capabilities: speech.ModelCapabilities{Streaming: speech.StreamingOffline},
						DecodeErrors: []error{decodeErr},
					})
				}
			})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			wav := speechWAV(t, 16000)
			var input io.Reader = bytes.NewReader(wav)
			if tc.name == "read" || tc.name == "cancel" {
				// Pass the header and already feed a silent prefix before failing or canceling.
				const split = 44 + 8192
				input = io.MultiReader(bytes.NewReader(wav[:split]), transcriptionReaderFunc(func(p []byte) (int, error) {
					if tc.name == "read" {
						return 0, readErr
					}
					cancel()
					return copy(p, wav[split:]), nil
				}))
			}
			got, err := rt.Transcribe(ctx, speech.TranscribeRequest{Audio: input, Mode: speech.ModeRaw})
			if !errors.Is(err, tc.want) || !errors.Is(err, closeErr) || speech.CodeOf(err) != speech.CodeOf(tc.want) {
				t.Fatalf("Transcribe error = %v, want %v and %v with code %s", err, tc.want, closeErr, speech.CodeOf(tc.want))
			}
			if (got.RawText != "") != (tc.name == "success") {
				t.Fatalf("unexpected transcript: %+v", got)
			}
			assertTranscriptionReleased(t, rt)
		})
	}
}

func TestConcurrentTranscriptionsReleasePrivateSessions(t *testing.T) {
	const n = 3
	rt := newTestRuntime(t, func(o *Options) { o.Config.Resources.MaxSessions = n })
	wav := speechWAV(t, 16000)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ready := make(chan struct{}, n)
	start := make(chan struct{})
	t.Run("overlapping", func(t *testing.T) {
		for i := 0; i < n; i++ {
			t.Run(fmt.Sprintf("session-%d", i), func(t *testing.T) {
				t.Parallel()
				data := bytes.NewReader(wav[44:])
				gate := transcriptionReaderFunc(func([]byte) (int, error) {
					ready <- struct{}{}
					select {
					case <-start:
						return 0, io.EOF
					case <-ctx.Done():
						return 0, ctx.Err()
					}
				})
				input := io.MultiReader(bytes.NewReader(wav[:44]), gate, data)
				got, err := rt.Transcribe(ctx, speech.TranscribeRequest{Audio: input, Mode: speech.ModeRaw})
				if err != nil || len(got.Segments) != 1 || got.RawText == "" {
					t.Fatalf("Transcribe: %+v, %v", got, err)
				}
			})
		}
		go func() {
			defer close(start)
			for i := 0; i < n; i++ {
				select {
				case <-ready:
				case <-ctx.Done():
					return
				}
			}
		}()
	})
	assertTranscriptionReleased(t, rt)
}

func assertTranscriptionReleased(t *testing.T, rt *Runtime) {
	t.Helper()
	if got := rt.BudgetSnapshot(); got.ActiveLeases != 0 || got.UsedBytes != 0 {
		t.Errorf("audio budget after Transcribe: %+v", got)
	}
	rt.mu.Lock()
	count := rt.sessionCount
	rt.mu.Unlock()
	if count != 0 {
		t.Errorf("session count = %d, want 0", count)
	}
}

func TestTranscribeRejectsNilAudio(t *testing.T) {
	rt := newTestRuntime(t, nil)
	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{Mode: speech.ModeRaw})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("Transcribe error = %v, want INVALID_ARGUMENT", err)
	}
}

func TestTranscribeRejectsBrokenWAV(t *testing.T) {
	rt := newTestRuntime(t, nil)
	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio: bytes.NewReader([]byte("not a wav file at all")),
	})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("Transcribe error = %v, want INVALID_ARGUMENT", err)
	}
}

func TestTranscribeEnforcesAssessmentPolicy(t *testing.T) {
	rt := newTestRuntime(t, nil)
	wav := speechWAV(t, 16000)
	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio:   bytes.NewReader(wav),
		Mode:    speech.ModeFast,
		Purpose: speech.PurposeAssessment,
	})
	if speech.CodeOf(err) != speech.CodeAssessmentPolicy {
		t.Fatalf("Transcribe error = %v, want ASSESSMENT_POLICY", err)
	}
}

func TestTranscribeAssessmentKeepsTheRawText(t *testing.T) {
	rt := newTestRuntime(t, nil)
	wav := speechWAV(t, 16000)
	tr, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio:   bytes.NewReader(wav),
		Mode:    speech.ModeRaw,
		Purpose: speech.PurposeAssessment,
	})
	if err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	if tr.Purpose != speech.PurposeAssessment {
		t.Errorf("Purpose = %q, want assessment", tr.Purpose)
	}
	if tr.NormalizedText != "" || tr.RewrittenText != "" {
		t.Errorf("the assessment produced a processed text: %+v", tr)
	}
	if tr.SelectedText != tr.RawText {
		t.Errorf("SelectedText = %q, want the raw text", tr.SelectedText)
	}
}

func TestTranscribeReportsAnUnsupportedProvider(t *testing.T) {
	// A provider that cannot load a model reports UNSUPPORTED. The runtime
	// must pass that error through instead of pretending that it recognised
	// the audio.
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = mock.NewASRProvider(mock.ASROptions{
			LoadError: speech.NewError(speech.CodeUnsupported, "this build has no native support"),
		})
	})
	wav := speechWAV(t, 16000)
	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio: bytes.NewReader(wav),
	})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("Transcribe error = %v, want UNSUPPORTED", err)
	}
}

func TestTranscribeReportsAnUnknownModel(t *testing.T) {
	rt := newTestRuntime(t, nil)
	wav := speechWAV(t, 16000)
	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio: bytes.NewReader(wav),
		Model: "does-not-exist",
	})
	if speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("Transcribe error = %v, want MODEL_NOT_FOUND", err)
	}
}

func TestNewSessionStreamsTheEvents(t *testing.T) {
	rt := newTestRuntime(t, nil)
	wav := speechWAV(t, 16000)

	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	events := sess.Events()
	first, ok := <-events
	if !ok {
		t.Fatal("the event channel closed before the first event")
	}
	if first.Type != speech.EventSessionCreated {
		t.Fatalf("the first event is %q, want session.created", first.Type)
	}
	created, ok := first.Payload.(speech.SessionCreatedPayload)
	if !ok {
		t.Fatalf("the payload of session.created is %T", first.Payload)
	}
	if created.SampleRate != 16000 {
		t.Errorf("the sample rate of the session is %d, want 16000", created.SampleRate)
	}

	// The audio of the WAV file is fed in the same chunks the runtime uses.
	pcm, err := audio.Float32ToPCM16(wavSamples(t, wav), nil)
	if err != nil {
		t.Fatalf("Float32ToPCM16: %v", err)
	}
	// The chunk must be a multiple of the window of the detection
	// provider, otherwise the detection lags behind the chunk boundaries.
	const chunk = 8192
	for offset := 0; offset < len(pcm); offset += chunk {
		end := offset + chunk
		if end > len(pcm) {
			end = len(pcm)
		}
		err := sess.Feed(context.Background(), speech.AudioFrame{
			Format:      speech.FormatPCM16Mono16k,
			Data:        pcm[offset:end],
			StartSample: int64(offset / 2),
		})
		if err != nil {
			t.Fatalf("Feed: %v", err)
		}
	}

	tr, err := sess.Finish(context.Background())
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if tr.RawText == "" {
		t.Fatal("the transcript is empty")
	}
}

// wavSamples decodes the samples of a WAV stream.
func wavSamples(t *testing.T, wav []byte) []float32 {
	t.Helper()
	reader, err := audio.NewWAVReader(bytes.NewReader(wav), 0)
	if err != nil {
		t.Fatalf("NewWAVReader: %v", err)
	}
	var out []float32
	buf := make([]float32, 4096)
	for {
		n, err := reader.ReadMono(buf)
		out = append(out, buf[:n]...)
		if err != nil {
			if errors.Is(err, bytes.ErrTooLarge) {
				t.Fatal("unreachable")
			}
			break
		}
	}
	return out
}

// missingASRProvider loads no model. The provider answers with a nil model
// and without an error: the model of the catalog exists, but the provider
// holds nothing that could recognise audio.
type missingASRProvider struct {
	loadCalls atomic.Int64
}

func (*missingASRProvider) Name() string { return "missing" }

func (p *missingASRProvider) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline}
}

func (p *missingASRProvider) Load(context.Context, speech.ModelSpec) (asr.ASRModel, error) {
	p.loadCalls.Add(1)
	return nil, nil
}

// typedNilASRProvider loads a model whose pointer is nil. The interface that
// carries the model is not nil, the pointer behind it is.
type typedNilASRProvider struct {
	loadCalls atomic.Int64
}

func (*typedNilASRProvider) Name() string { return "typed-nil" }

func (p *typedNilASRProvider) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline}
}

func (p *typedNilASRProvider) Load(context.Context, speech.ModelSpec) (asr.ASRModel, error) {
	p.loadCalls.Add(1)
	var model *typedNilASRModel
	return model, nil
}

// typedNilASRModel is a recognition model whose pointer is nil. Its methods
// tolerate a nil receiver, so the runtime decides what happens with it.
type typedNilASRModel struct{}

func (*typedNilASRModel) Decode(context.Context, speech.AudioBuffer, asr.DecodeOptions) (asr.SegmentResult, error) {
	return asr.SegmentResult{}, nil
}

func (*typedNilASRModel) NewStream(context.Context, asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.ErrUnsupported
}

func (*typedNilASRModel) Close() error { return nil }

// TestNewSessionRefusesAModelThatIsMissing asserts that a session whose model
// is missing is refused with a nil session and with the code of a missing
// model. The runtime must not hide the missing model behind INTERNAL.
func TestNewSessionRefusesAModelThatIsMissing(t *testing.T) {
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = &missingASRProvider{}
	})
	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Format: speech.FormatPCM16Mono16k,
	})
	if err == nil {
		t.Fatal("the session was created although the model is missing")
	}
	if sess != nil {
		t.Errorf("the session is %T, want a nil interface", sess)
	}
	code := speech.CodeOf(err)
	if code != speech.CodeModelNotFound && code != speech.CodeModelNotReady {
		t.Errorf("the session failed with %q, want MODEL_NOT_FOUND or MODEL_NOT_READY", code)
	}
}

// TestNewSessionRefusesATypedNilModel asserts that a model whose pointer is
// nil never reaches the pipeline. The runtime must detect the nil pointer
// behind the interface, release the lease and refuse the session.
func TestNewSessionRefusesATypedNilModel(t *testing.T) {
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = &typedNilASRProvider{}
	})
	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Format: speech.FormatPCM16Mono16k,
	})
	if err == nil {
		t.Fatal("the session was created although the model is a nil pointer")
	}
	if sess != nil {
		t.Errorf("the session is %T, want a nil interface", sess)
	}
	code := speech.CodeOf(err)
	if code != speech.CodeModelNotFound && code != speech.CodeModelNotReady {
		t.Errorf("the session failed with %q, want MODEL_NOT_FOUND or MODEL_NOT_READY", code)
	}
}

// TestTranscribeRefusesATypedNilModel asserts that a transcription whose
// model is a nil pointer fails with an error instead of handing the nil model
// to the pipeline.
func TestTranscribeRefusesATypedNilModel(t *testing.T) {
	rt := newTestRuntime(t, func(o *Options) {
		o.ASR = &typedNilASRProvider{}
	})
	wav := speechWAV(t, 16000)
	_, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio: bytes.NewReader(wav),
	})
	if err == nil {
		t.Fatal("the transcription succeeded although the model is a nil pointer")
	}
	code := speech.CodeOf(err)
	if code != speech.CodeModelNotFound && code != speech.CodeModelNotReady {
		t.Errorf("the transcription failed with %q, want MODEL_NOT_FOUND or MODEL_NOT_READY", code)
	}
}

func TestNewSessionRejectsAMismatchedFormat(t *testing.T) {
	rt := newTestRuntime(t, nil)
	_, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: 48000, Channels: 2},
	})
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("NewSession error = %v, want INVALID_ARGUMENT", err)
	}
}

func TestSynthesizeIsUnsupportedWithoutAProvider(t *testing.T) {
	rt := newTestRuntime(t, nil)
	_, err := rt.Synthesize(context.Background(), speech.SynthesizeRequest{Text: "hello"})
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("Synthesize error = %v, want UNSUPPORTED", err)
	}
}

func TestCapabilitiesReportTheProviders(t *testing.T) {
	rt := newTestRuntime(t, nil)
	caps, err := rt.Capabilities(context.Background())
	if err != nil {
		t.Fatalf("Capabilities: %v", err)
	}
	if caps.Mode != "embedded" {
		t.Errorf("Mode = %q, want embedded", caps.Mode)
	}
	if len(caps.Models) != 2 {
		t.Fatalf("the capability report holds %d models, want 2", len(caps.Models))
	}
	if caps.VAD.SampleRate != 16000 {
		t.Errorf("the detection rate is %d, want 16000", caps.VAD.SampleRate)
	}
	if caps.MaxAudioBytes <= 0 {
		t.Errorf("MaxAudioBytes = %d, want a positive budget", caps.MaxAudioBytes)
	}
}

func TestStaticResolverRefusesAnUnknownModel(t *testing.T) {
	_, err := testResolver().Resolve(context.Background(), "missing")
	if speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("Resolve error = %v, want MODEL_NOT_FOUND", err)
	}
}

func TestCatalogResolverRefusesAMissingModel(t *testing.T) {
	catalog := &model.Catalog{SchemaVersion: 1, Entries: []model.Entry{{
		ID:           "silero-vad",
		Version:      "v4",
		Task:         "vad",
		Files:        []model.FileEntry{{RelativePath: "silero_vad.onnx", SHA256: "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"}},
		Archive:      &model.Archive{URL: "https://example.invalid/model", SHA256: "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"},
		Verification: model.VerificationVerified,
	}}}
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	resolver := CatalogResolver{Catalog: catalog, Store: store}
	_, err = resolver.Resolve(context.Background(), "silero-vad")
	if speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("Resolve error = %v, want MODEL_NOT_FOUND", err)
	}
	_, err = resolver.Resolve(context.Background(), "unknown")
	if speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("Resolve error = %v, want MODEL_NOT_FOUND", err)
	}
}

func TestCatalogResolverRefusesAnUnverifiedModel(t *testing.T) {
	catalog := &model.Catalog{SchemaVersion: 1, Entries: []model.Entry{{
		ID:           "silero-vad",
		Version:      "v4",
		Task:         "vad",
		Files:        []model.FileEntry{{RelativePath: "silero_vad.onnx", SHA256: "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"}},
		Archive:      &model.Archive{URL: "https://example.invalid/model", SHA256: "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6"},
		Verification: model.VerificationUnverified,
	}}}
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	resolver := CatalogResolver{Catalog: catalog, Store: store}
	_, err = resolver.Resolve(context.Background(), "silero-vad")
	if speech.CodeOf(err) != speech.CodeForbidden {
		t.Fatalf("Resolve error = %v, want FORBIDDEN", err)
	}
}

func TestUnalignedFramesAreAccepted(t *testing.T) {
	// A caller of NewSession may hand frames of any size to a session. The
	// pipeline keeps the samples that no detection frame has covered yet, so
	// a detection frame may reach back into an earlier frame.
	rt := newTestRuntime(t, nil)
	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = sess.Close() }()

	pcm := make([]byte, 3200) // 1600 samples, not a multiple of 512
	for i := 0; i < 8; i++ {
		err = sess.Feed(context.Background(), speech.AudioFrame{
			Format:      speech.FormatPCM16Mono16k,
			Data:        pcm,
			StartSample: int64(i) * 1600,
		})
		if err != nil {
			t.Fatalf("feed %d: %v", i, err)
		}
	}
	if _, err := sess.Finish(context.Background()); err != nil {
		t.Fatalf("Finish: %v", err)
	}
}

func TestCloseAfterATranscriptionSucceeds(t *testing.T) {
	rt := newTestRuntime(t, nil)
	wav := speechWAV(t, 16000)
	if _, err := rt.Transcribe(context.Background(), speech.TranscribeRequest{
		Audio: bytes.NewReader(wav),
	}); err != nil {
		t.Fatalf("Transcribe: %v", err)
	}
	// The session of the transcription is closed already. Closing the
	// runtime must not fail because of it.
	if err := rt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestCloseUnloadsTheModels(t *testing.T) {
	asrProvider := mock.NewASRProvider(mock.ASROptions{
		Capabilities: speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline},
	})
	rt, err := New(Options{
		Config:     testConfig(),
		ASR:        asrProvider,
		VAD:        mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}),
		Resolver:   testResolver(),
		VADModelID: mockVADModelID,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The session was closed with the runtime, so its lease is gone and the
	// model may be unloaded.
	_ = sess.Close()
	if got := asrProvider.LoadCalls(); got != 1 {
		t.Errorf("the recognition model was loaded %d times, want 1", got)
	}
}

func TestCloseClosesTheOpenSessions(t *testing.T) {
	rt := newTestRuntime(t, nil)
	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Format: speech.FormatPCM16Mono16k,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// The session was canceled by the runtime: its events channel is closed.
	for range sess.Events() {
	}
}

func TestSessionAdmissionLimit(t *testing.T) {
	rt := newTestRuntime(t, nil)
	var sessions []speech.Session
	for i := 0; i < rt.cfg.Resources.MaxSessions; i++ {
		s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		sessions = append(sessions, s)
	}
	extra, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if extra != nil {
		_ = extra.Close()
	}
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("extra session: %v", err)
	}
	_, err = rt.Transcribe(context.Background(), speech.TranscribeRequest{Audio: bytes.NewReader(speechWAV(t, 16000))})
	if speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("batch admission: %v", err)
	}
	for _, s := range sessions {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

type admissionResolver struct {
	entered chan struct{}
	unblock chan struct{}
}

func (r *admissionResolver) Resolve(ctx context.Context, id string) (speech.ModelSpec, error) {
	select {
	case r.entered <- struct{}{}:
	default:
	}
	select {
	case <-r.unblock:
		return testResolver().Resolve(ctx, id)
	case <-ctx.Done():
		return speech.ModelSpec{}, ctx.Err()
	}
}

func TestConcurrentOpeningReservesSlotsAndCancelReturnsThem(t *testing.T) {
	resolver := &admissionResolver{entered: make(chan struct{}, 32), unblock: make(chan struct{})}
	rt := newTestRuntime(t, func(o *Options) { o.Resolver = resolver })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	results := make(chan error, 32)
	for i := 0; i < 32; i++ {
		go func() { _, err := rt.NewSession(ctx, speech.SessionConfig{}); results <- err }()
	}
	for i := 0; i < rt.cfg.Resources.MaxSessions; i++ {
		select {
		case <-resolver.entered:
		case <-time.After(2 * time.Second):
			t.Fatal("opening did not reach resolver")
		}
	}
	for i := 0; i < 32-rt.cfg.Resources.MaxSessions; i++ {
		select {
		case err := <-results:
			if speech.CodeOf(err) != speech.CodeResourceExhausted {
				t.Fatalf("rejection: %v", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("missing rejection")
		}
	}
	cancel()
	for i := 0; i < rt.cfg.Resources.MaxSessions; i++ {
		if err := <-results; !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel: %v", err)
		}
	}
	close(resolver.unblock)
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatalf("after cancellation: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTerminalSessionReturnsSlotWithoutClose(t *testing.T) {
	rt := newTestRuntime(t, func(o *Options) { o.Config.Resources.MaxSessions = 1 })
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	var terminal bool
	for ev := range s.Events() {
		if ev.Type == speech.EventSessionCanceled {
			terminal = true
		}
	}
	if !terminal {
		t.Fatal("terminal event missing")
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		rt.mu.Lock()
		remaining := rt.sessionCount
		rt.mu.Unlock()
		if remaining == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("terminal session retained slot")
		}
		runtime.Gosched()
	}
	next, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatalf("slot not returned: %v", err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestOpeningCannotPublishAfterRuntimeClose(t *testing.T) {
	resolver := &admissionResolver{entered: make(chan struct{}, 1), unblock: make(chan struct{})}
	rt := newTestRuntime(t, func(o *Options) { o.Resolver = resolver })
	result := make(chan error, 1)
	go func() {
		s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
		if s != nil {
			_ = s.Close()
			result <- errors.New("published session after close")
			return
		}
		result <- err
	}()
	<-resolver.entered
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	close(resolver.unblock)
	if err := <-result; err == nil {
		t.Fatal("opening succeeded after close")
	}
}

func TestFailedInitializationReturnsSlot(t *testing.T) {
	rt := newTestRuntime(t, func(o *Options) { o.Config.Resources.MaxSessions = 1 })
	_, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: "missing"})
	if err == nil {
		t.Fatal("missing model accepted")
	}
	next, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatalf("slot retained after initialization error: %v", err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}

func blockingDecodeSession(t *testing.T) (*Runtime, speech.Session, <-chan struct{}, func()) {
	t.Helper()
	entered := make(chan struct{})
	unblock := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(unblock) }) }
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.Resources.MaxSessions = 1
		o.ASR = mock.NewASRProvider(mock.ASROptions{
			Capabilities: speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline},
			TextFunc:     func(speech.AudioBuffer, int) string { close(entered); <-unblock; return "decoded" },
		})
	})
	t.Cleanup(release)
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	pcm, err := audio.Float32ToPCM16(wavSamples(t, speechWAV(t, 16000)), nil)
	if err != nil {
		t.Fatal(err)
	}
	for offset := 0; offset < len(pcm); offset += 8192 {
		end := offset + 8192
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := s.Feed(context.Background(), speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: pcm[offset:end], StartSample: int64(offset / 2)}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("decode did not start")
	}
	return rt, s, entered, release
}

func TestTerminalRetainsModelsUntilDecodeReturns(t *testing.T) {
	rt, s, _, release := blockingDecodeSession(t)
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	if err := s.Close(); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("Close while decode runs: %v", err)
	}
	for _, id := range []string{mockASRModelID, mockVADModelID} {
		if got := rt.manager.Status(id).RefCount; got != 1 {
			t.Errorf("%s lease count = %d, want 1", id, got)
		}
	}
	if _, err := rt.NewSession(context.Background(), speech.SessionConfig{}); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("slot while decode runs: %v", err)
	}
	release()
	deadline := time.Now().Add(2 * time.Second)
	for {
		rt.mu.Lock()
		count := rt.sessionCount
		rt.mu.Unlock()
		if count == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("slot was not returned")
		}
		runtime.Gosched()
	}
	for _, id := range []string{mockASRModelID, mockVADModelID} {
		if got := rt.manager.Status(id).RefCount; got != 0 {
			t.Errorf("%s lease count after drain = %d", id, got)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("retry Close: %v", err)
	}
	next, err := rt.NewSession(context.Background(), speech.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := next.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeCloseSucceedsAfterBlockedDecodeDrains(t *testing.T) {
	rt, s, _, release := blockingDecodeSession(t)
	sched := rt.sched
	done := make(chan error, 1)
	go func() { done <- rt.Close() }()
	for range s.Events() {
	}
	if err := s.Close(); speech.CodeOf(err) != speech.CodeResourceExhausted {
		t.Fatalf("session Close while decode runs: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, err := sched.Submit(context.Background(), scheduler.Task{ID: "close-probe", Lane: scheduler.LaneHeavy, IdleOnly: true, Run: func(context.Context) error { return nil }})
		if speech.CodeOf(err) == speech.CodeUnavailable {
			break
		}
		if speech.CodeOf(err) != speech.CodeBackpressure {
			t.Fatalf("scheduler probe: %v", err)
		}
		if time.Now().After(deadline) {
			t.Fatal("scheduler did not start closing")
		}
		runtime.Gosched()
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runtime Close after drain: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runtime Close did not finish")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("session Close after drain: %v", err)
	}
}

func TestSessionWallLimitsUseResourceConfig(t *testing.T) {
	clk := mock.NewFakeClock(time.Unix(0, 0))
	rt := newTestRuntime(t, func(o *Options) {
		o.Clock = clk
		o.Config.Resources.MaxSessionDuration = config.Duration(10 * time.Second)
		o.Config.Resources.SessionIdleTimeout = config.Duration(3 * time.Second)
		o.Config.Server.MaxAudioDuration = config.Duration(20 * time.Second)
	})
	if rt.opts.MaxAudioDuration != 20*time.Second {
		t.Fatalf("audio limit = %v", rt.opts.MaxAudioDuration)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s, err := rt.NewSession(ctx, speech.SessionConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	<-s.Events()
	cancel()
	clk.Advance(3 * time.Second)
	select {
	case ev := <-s.Events():
		payload, ok := ev.Payload.(speech.ErrorPayload)
		if ev.Type != speech.EventError || !ok || payload.Error.Code != speech.CodeDeadlineExceeded {
			t.Fatalf("event = %#v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("session did not expire")
	}
}
