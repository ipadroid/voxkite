package session

import (
	"context"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type effectKey struct{}

// OperationSink returns the actor-owned sink for synchronous engine work.
// The returned sink must not be retained or used by asynchronous tasks.
func OperationSink(ctx context.Context, fallback Sink) Sink {
	if effects, ok := ctx.Value(effectKey{}).(*operationEffects); ok {
		return effects
	}
	return fallback
}

type operationEffects struct {
	sink     Sink
	commands []command
	limit    int
	overflow error
}

func (e *operationEffects) SessionID() string               { return e.sink.SessionID() }
func (e *operationEffects) SampleRate() int                 { return e.sink.SampleRate() }
func (e *operationEffects) Budget() *resource.SessionBudget { return e.sink.Budget() }
func (e *operationEffects) add(c command) error {
	if len(e.commands) >= e.limit {
		if e.overflow == nil {
			e.overflow = speech.NewError(speech.CodeInternal, "session: synchronous effect limit exceeded")
		}
		return e.overflow
	}
	e.commands = append(e.commands, c)
	return nil
}
func (e *operationEffects) Segment(s speech.Segment) error {
	return e.add(command{kind: cmdSegment, segment: s})
}
func (e *operationEffects) Partial(s speech.Segment) error {
	return e.add(command{kind: cmdPartial, segment: s})
}
func (e *operationEffects) Speech(started bool, sample int64) {
	_ = e.add(command{kind: cmdSpeech, started: started, sample: sample})
}
func (e *operationEffects) Corrected(p speech.TranscriptCorrectedPayload) {
	_ = e.add(command{kind: cmdCorrected, corrected: p})
}
func (e *operationEffects) Complete(t speech.Transcript) {
	_ = e.add(command{kind: cmdComplete, transcript: t})
}
func (e *operationEffects) Fail(err error) { _ = e.add(command{kind: cmdFail, err: err}) }

// CommittedError reports an error after an engine has irreversibly advanced.
type CommittedError struct{ Err error }

func (e *CommittedError) Error() string { return e.Err.Error() }
func (e *CommittedError) Unwrap() error { return e.Err }
