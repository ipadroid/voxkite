package pipeline

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// adapterRuntime is a speech.Runtime that records the synthesis requests and
// answers with a canned stream or a canned error.
type adapterRuntime struct {
	// stream is the answer of a successful synthesis.
	stream speech.AudioStream
	// err is the answer of a failed synthesis.
	err error
	// requests holds the requests the runtime received.
	requests []speech.SynthesizeRequest
	// closed counts the calls of Close.
	closed int
}

// Start implements speech.Runtime.
func (r *adapterRuntime) Start(context.Context) error { return nil }

// Transcribe implements speech.Runtime.
func (r *adapterRuntime) Transcribe(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, speech.ErrUnsupported
}

// NewSession implements speech.Runtime.
func (r *adapterRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, speech.ErrUnsupported
}

// Synthesize implements speech.Runtime.
func (r *adapterRuntime) Synthesize(_ context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	r.requests = append(r.requests, req)
	if r.err != nil {
		return nil, r.err
	}
	return r.stream, nil
}

// Capabilities implements speech.Runtime.
func (r *adapterRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	return speech.Capabilities{}, nil
}

// Close implements speech.Runtime.
func (r *adapterRuntime) Close() error {
	r.closed++
	return nil
}

// The runtime implements the public runtime contract of the SDK.
var _ speech.Runtime = (*adapterRuntime)(nil)

// adapterStream is an audio stream of one frame.
type adapterStream struct {
	format speech.AudioFormat
	frames []speech.AudioFrame
	pos    int
	closed bool
}

// ReadFrame implements speech.AudioStream.
func (s *adapterStream) ReadFrame(context.Context) (speech.AudioFrame, error) {
	if s.pos >= len(s.frames) {
		return speech.AudioFrame{}, io.EOF
	}
	frame := s.frames[s.pos]
	s.pos++
	return frame, nil
}

// Format implements speech.AudioStream.
func (s *adapterStream) Format() speech.AudioFormat { return s.format }

// Close implements speech.AudioStream.
func (s *adapterStream) Close() error {
	s.closed = true
	return nil
}

// The stream implements the public audio stream contract of the SDK.
var _ speech.AudioStream = (*adapterStream)(nil)

func TestRuntimeSynthesizerRejectsAMissingRuntime(t *testing.T) {
	var nilPointer *adapterRuntime
	for name, rt := range map[string]speech.Runtime{
		"nil interface": nil,
		"nil pointer":   nilPointer,
	} {
		t.Run(name, func(t *testing.T) {
			s := NewRuntimeSynthesizer(rt)
			stream, err := s.Synthesize(context.Background(),
				speech.SynthesizeRequest{Text: "hello", Voice: "af"})
			if err == nil {
				t.Fatal("expected an error")
			}
			if stream != nil {
				t.Fatalf("expected no stream, got %T", stream)
			}
			if speech.CodeOf(err) != speech.CodeInvalidArgument {
				t.Fatalf("code %s want INVALID_ARGUMENT", speech.CodeOf(err))
			}
		})
	}
}

func TestRuntimeSynthesizerRejectsANilReceiver(t *testing.T) {
	var s *RuntimeSynthesizer
	stream, err := s.Synthesize(context.Background(),
		speech.SynthesizeRequest{Text: "hello", Voice: "af"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if stream != nil {
		t.Fatalf("expected no stream, got %T", stream)
	}
	if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("code %s want INVALID_ARGUMENT", speech.CodeOf(err))
	}
}

func TestRuntimeSynthesizerPassesTheErrorOfTheRuntime(t *testing.T) {
	failure := speech.NewError(speech.CodeUnsupported, "no synthesis model")
	rt := &adapterRuntime{err: failure}
	s := NewRuntimeSynthesizer(rt)
	stream, err := s.Synthesize(context.Background(),
		speech.SynthesizeRequest{Text: "hello", Voice: "af"})
	if err == nil {
		t.Fatal("expected an error")
	}
	if !errors.Is(err, failure) {
		t.Fatalf("error %v is not the error of the runtime", err)
	}
	if err != failure {
		t.Fatalf("error %v is not the error of the runtime itself", err)
	}
	if stream != nil {
		t.Fatalf("expected no stream, got %T", stream)
	}
	if speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("code %s want UNSUPPORTED", speech.CodeOf(err))
	}
}

func TestRuntimeSynthesizerRejectsAMissingStream(t *testing.T) {
	var nilStream *adapterStream
	for name, stream := range map[string]speech.AudioStream{
		"nil interface": nil,
		"nil pointer":   nilStream,
	} {
		t.Run(name, func(t *testing.T) {
			rt := &adapterRuntime{stream: stream}
			s := NewRuntimeSynthesizer(rt)
			got, err := s.Synthesize(context.Background(),
				speech.SynthesizeRequest{Text: "hello", Voice: "af"})
			if err == nil {
				t.Fatal("expected an error")
			}
			if got != nil {
				t.Fatalf("expected no stream, got %T", got)
			}
			if speech.CodeOf(err) != speech.CodeInternal {
				t.Fatalf("code %s want INTERNAL", speech.CodeOf(err))
			}
			if msg := err.Error(); msg == "" {
				t.Fatal("expected a message")
			}
		})
	}
}

func TestRuntimeSynthesizerReturnsTheStreamOfTheRuntime(t *testing.T) {
	want := &adapterStream{
		format: speech.FormatPCM16Mono16k,
		frames: []speech.AudioFrame{{Data: []byte{1, 2, 3, 4}}},
	}
	rt := &adapterRuntime{stream: want}
	s := NewRuntimeSynthesizer(rt)
	req := speech.SynthesizeRequest{
		Model:  "kokoro",
		Voice:  "af",
		Speed:  1,
		Text:   "hello",
		Format: speech.FormatPCM16Mono16k,
	}
	got, err := s.Synthesize(context.Background(), req)
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	if got != want {
		t.Fatalf("stream %T want %T", got, want)
	}
	if len(rt.requests) != 1 {
		t.Fatalf("requests %d want 1", len(rt.requests))
	}
	if rt.requests[0] != req {
		t.Fatalf("request %+v want %+v", rt.requests[0], req)
	}
	if rt.closed != 0 {
		t.Fatal("the adapter must not close the runtime")
	}
}

func TestRuntimeSynthesizerWorksInsideTheChunkedPipeline(t *testing.T) {
	want := &adapterStream{
		format: speech.FormatPCM16Mono16k,
		frames: []speech.AudioFrame{{Data: []byte{1, 2, 3, 4}}},
	}
	rt := &adapterRuntime{stream: want}
	s := NewRuntimeSynthesizer(rt)
	stream, err := SynthesizeChunked(context.Background(), s,
		speech.SynthesizeRequest{Text: "hello", Voice: "af", Format: speech.FormatPCM16Mono16k},
		SynthesisOptions{Limits: SynthesisLimits{MaxInputBytes: 512, MaxChunkBytes: 256}})
	if err != nil {
		t.Fatalf("synthesize chunked: %v", err)
	}
	defer func() { _ = stream.Close() }()
	frame, err := stream.ReadFrame(context.Background())
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	if len(frame.Data) != 4 {
		t.Fatalf("frame %d bytes want 4", len(frame.Data))
	}
	if len(rt.requests) != 1 {
		t.Fatalf("requests %d want 1", len(rt.requests))
	}
}
