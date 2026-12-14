package session

import (
	"context"
	"math"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// AudioChunk is one admitted chunk of audio handed to the engine.
//
// The chunk is valid only for the duration of the Engine.Audio call: the
// engine copies whatever it needs before it returns.
type AudioChunk struct {
	// Format is the format of Data. It is the format of the session.
	Format speech.AudioFormat
	// Data holds the raw PCM bytes of the chunk. The session owns the slice
	// and reuses it after the call, so the engine must copy it.
	Data []byte
	// StartSample is the offset of the first sample from the start of the
	// session, on the session timeline.
	StartSample int64
	// SampleCount is the number of samples in Data.
	SampleCount int64
}

// Engine performs the work of a session: it turns the admitted audio into
// transcript segments.
//
// Every method is called from the session actor. Audio and Flush must return
// promptly: the engine hands the heavy work to the scheduler itself and
// reports the results through the Sink.
type Engine interface {
	// Segmentation returns the segmentation authority of the session. It is
	// resolved when the session is created and never changes afterwards.
	Segmentation() speech.Segmentation
	// Streaming returns the streaming behaviour of the session.
	Streaming() speech.Streaming
	// Audio consumes one chunk of audio. A regular error refuses the entire
	// chunk; CommittedError reports failure after irreversible progress.
	// Synchronous callbacks must use OperationSink(ctx, sink), while async
	// work must use the original sink.
	Audio(ctx context.Context, chunk AudioChunk) error
	// Flush is called when the input has ended. It must return promptly: the
	// drain of the admitted work is reported through Sink.Complete. Its
	// synchronous callbacks must use OperationSink(ctx, sink).
	Flush(ctx context.Context) error
	// Cancel discards the pending work of the engine. It may be called
	// concurrently with Audio.
	Cancel()
	// Close releases the resources of the engine. It is called once, after
	// the session is finished.
	Close() error
}

// Sink is the channel an engine reports its results on.
//
// Every method may be called from any goroutine and must not block for long:
// the session forwards the result to its event channel.
type Sink interface {
	// SessionID returns the id of the session.
	SessionID() string
	// SampleRate returns the rate of the session timeline.
	SampleRate() int
	// Budget returns the audio budget of the session. The engine uses it to
	// account for the bytes of the segments it queues and for the bytes
	// that are in flight.
	Budget() *resource.SessionBudget
	// Segment reports a final transcript segment. The finals of a session
	// must be reported in ascending order of their id: an out-of-order
	// final ends the session with an internal error.
	Segment(seg speech.Segment) error
	// Partial offers a provisional transcript segment without blocking.
	// A partial may be dropped and never replaces a final.
	Partial(seg speech.Segment) error
	// Speech reports a voice activity transition. The sample is the offset
	// of the transition on the session timeline.
	Speech(started bool, sample int64)
	// Corrected reports a corrected transcript. It is never emitted for an
	// assessment session.
	Corrected(payload speech.TranscriptCorrectedPayload)
	// Complete reports that every admitted work has been drained. It carries
	// the final transcript of the session.
	Complete(transcript speech.Transcript)
	// Fail reports a fatal error that ends the session.
	Fail(err error)
}

// EngineFactory builds the engine of a session.
//
// The session calls the factory once, when the session is created, and hands
// the engine the sink it reports its results on.
type EngineFactory func(ctx context.Context, sink Sink) (Engine, error)

// sink is the Sink implementation of a session. It forwards the results of
// the engine to the actor, which assigns the sequence numbers and delivers
// the events to the consumer.
type sink struct {
	s *Session
}

// SessionID returns the id of the session.
func (k *sink) SessionID() string { return k.s.id }

// SampleRate returns the rate of the session timeline.
func (k *sink) SampleRate() int { return k.s.format.SampleRate }

// Budget returns the audio budget of the session.
func (k *sink) Budget() *resource.SessionBudget { return k.s.budget }

// postResult publishes one asynchronous result using a reserved inbox slot.
func (k *sink) postResult(bytes int, apply func(Sink)) error {
	slot, err := k.ReserveResultBytes(bytes)
	if err != nil {
		return err
	}
	if err := slot.Publish(apply); err != nil {
		slot.Release()
		return err
	}
	return nil
}
func (k *sink) Segment(seg speech.Segment) error {
	return k.postResult(segmentSize(seg), func(s Sink) { _ = s.Segment(seg) })
}
func (k *sink) Partial(seg speech.Segment) error {
	// Preview is lossy and must never displace a reserved final.
	err := k.postResult(segmentSize(seg), func(s Sink) { _ = s.Partial(seg) })
	if speech.CodeOf(err) == speech.CodeCanceled {
		return err
	}
	return nil
}
func (k *sink) Speech(started bool, sample int64) {
	if err := k.postResult(0, func(s Sink) { s.Speech(started, sample) }); err != nil {
		k.Fail(err)
	}
}
func (k *sink) Corrected(payload speech.TranscriptCorrectedPayload) {
	size, ok := correctedSize(payload)
	if !ok {
		k.Fail(speech.NewError(speech.CodeResourceExhausted, "session: corrected payload exceeds limit"))
		return
	}
	if err := k.postResult(size, func(s Sink) { s.Corrected(payload) }); err != nil {
		k.Fail(err)
	}
}
func (k *sink) Complete(transcript speech.Transcript) {
	size, ok := transcriptSize(transcript)
	if !ok {
		k.Fail(speech.NewError(speech.CodeResourceExhausted, "session: transcript payload exceeds limit"))
		return
	}
	if err := k.postResult(size, func(s Sink) { s.Complete(transcript) }); err != nil {
		k.Fail(err)
	}
}
func (k *sink) Fail(err error) {
	if err == nil {
		return
	}
	k.s.resultMu.Lock()
	if !k.s.resultsClosed {
		k.s.fatalOnce.Do(func() { k.s.fatal <- err })
	}
	k.s.resultMu.Unlock()
}

func segmentSize(seg speech.Segment) int {
	if len(seg.Text) > math.MaxInt-len(seg.Language) {
		return math.MaxInt
	}
	return len(seg.Text) + len(seg.Language)
}

func correctedSize(p speech.TranscriptCorrectedPayload) (int, bool) {
	const limit = 4 << 20
	if len(p.Warnings) > 256 {
		return 0, false
	}
	remaining := limit
	charge := func(s string) bool {
		if len(s) > remaining {
			return false
		}
		remaining -= len(s)
		return true
	}
	if !charge(p.Text) || !charge(string(p.Mode)) {
		return 0, false
	}
	for _, w := range p.Warnings {
		if !charge(w) {
			return 0, false
		}
	}
	return limit - remaining, true
}
