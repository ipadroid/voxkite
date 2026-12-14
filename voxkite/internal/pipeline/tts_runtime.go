package pipeline

import (
	"context"
	"reflect"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// RuntimeSynthesizer adapts a speech.Runtime to ChunkSynthesizer.
//
// One chunk is one call of Runtime.Synthesize: the adapter never loads a
// model, never closes the runtime and never starts a goroutine. The error of
// the runtime is returned unchanged, so the code of the provider reaches the
// caller of the pipeline.
type RuntimeSynthesizer struct {
	// Runtime synthesizes one chunk. It is never closed by the adapter.
	Runtime speech.Runtime
}

// NewRuntimeSynthesizer returns an adapter over rt.
//
// A nil runtime is kept in the adapter: the Synthesize method reports it as
// an invalid argument, so a caller never has to check the runtime itself.
func NewRuntimeSynthesizer(rt speech.Runtime) *RuntimeSynthesizer {
	return &RuntimeSynthesizer{Runtime: rt}
}

// Synthesize synthesizes one chunk with the runtime.
//
// The error of the runtime is returned as it is: neither the code nor the
// message is changed and the error is not wrapped. A runtime that returns no
// stream and no error is an internal failure.
func (s *RuntimeSynthesizer) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	if s == nil || nilRuntime(s.Runtime) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "a runtime is required")
	}
	stream, err := s.Runtime.Synthesize(ctx, req)
	if err != nil {
		// The error of the runtime is the answer of the server: its code
		// decides the HTTP status of the request.
		return nil, err
	}
	if nilAudioStream(stream) {
		return nil, speech.NewError(speech.CodeInternal, "the runtime returned no audio stream")
	}
	return stream, nil
}

// The adapter is the provider side of the pipeline.
var _ ChunkSynthesizer = (*RuntimeSynthesizer)(nil)

// nilRuntime reports whether rt is nil or a nil pointer held in the
// interface.
func nilRuntime(rt speech.Runtime) bool {
	if rt == nil {
		return true
	}
	return nilValue(reflect.ValueOf(rt))
}

// nilAudioStream reports whether stream is nil or a nil pointer held in the
// interface.
func nilAudioStream(stream speech.AudioStream) bool {
	if stream == nil {
		return true
	}
	return nilValue(reflect.ValueOf(stream))
}

// nilValue reports whether v holds a nil pointer, a nil interface, a nil map,
// a nil slice, a nil function, a nil channel or a nil unsafe pointer.
func nilValue(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan, reflect.UnsafePointer:
		return v.IsNil()
	default:
		return false
	}
}
