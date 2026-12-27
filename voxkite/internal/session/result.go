package session

import (
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// transcriptSize bounds the logical text payload before it is retained
// or published. Repeated strings are charged for each occurrence.
func transcriptSize(t speech.Transcript) (int, bool) {
	const maxBytes = 8 << 20
	if len(t.Segments) > 8192 || len(t.Warnings) > 512 || len(t.Words) > speech.MaxTimedWords {
		return 0, false
	}
	remaining := maxBytes
	charge := func(value string) bool {
		if len(value) > remaining {
			return false
		}
		remaining -= len(value)
		return true
	}
	if !charge(t.RawText) || !charge(t.NormalizedText) || !charge(t.RewrittenText) ||
		!charge(t.SelectedText) || !charge(string(t.Mode)) || !charge(string(t.Purpose)) {
		return 0, false
	}
	for _, segment := range t.Segments {
		if !charge(segment.Text) || !charge(segment.Language) {
			return 0, false
		}
	}
	for _, warning := range t.Warnings {
		if !charge(warning) {
			return 0, false
		}
	}
	const wordOverhead = 16
	for _, word := range t.Words {
		if wordOverhead > remaining {
			return 0, false
		}
		remaining -= wordOverhead
		if !charge(word.Word) {
			return 0, false
		}
	}
	return maxBytes - remaining, true
}

func transcriptWithinLimits(t speech.Transcript) bool {
	_, ok := transcriptSize(t)
	return ok
}

// ResultSlot reserves one batch in the actor's asynchronous result inbox.
// A slot is held from before task submission until the actor consumes the
// batch, or until the session closes. Publish is nonblocking.
type ResultSlot interface {
	Publish(func(Sink)) error
	Release()
}

type resultSlot struct {
	s         *Session
	apply     func(Sink)
	published bool
	bytes     int
}

func (k *sink) ReserveResult() (ResultSlot, error) {
	return k.ReserveResultBytes(0)
}

// ReserveResultBytes reserves a result slot and its pending payload budget.
func (k *sink) ReserveResultBytes(bytes int) (ResultSlot, error) {
	s := k.s
	s.resultMu.Lock()
	defer s.resultMu.Unlock()
	if s.resultsClosed {
		return nil, speech.NewError(speech.CodeCanceled, "session: the session %q is closed", s.id)
	}
	if bytes < 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "session: negative result reservation")
	}
	if bytes > s.maxPendingResultBytes {
		return nil, speech.NewError(speech.CodeResourceExhausted, "session: result reservation exceeds byte limit")
	}
	if bytes > s.maxPendingResultBytes-s.pendingResultBytes || len(s.resultSlots) >= cap(s.results) {
		return nil, speech.NewError(speech.CodeBackpressure, "session: the result inbox is full")
	}
	slot := &resultSlot{s: s, bytes: bytes}
	s.pendingResultBytes += bytes
	s.resultSlots[slot] = struct{}{}
	return slot, nil
}

func (r *resultSlot) Publish(apply func(Sink)) error {
	s := r.s
	s.resultMu.Lock()
	defer s.resultMu.Unlock()
	if _, ok := s.resultSlots[r]; !ok || s.resultsClosed {
		return speech.NewError(speech.CodeCanceled, "session: the result slot is closed")
	}
	if r.published {
		return speech.NewError(speech.CodeInvalidArgument, "session: the result slot was already published")
	}
	r.apply, r.published = apply, true
	s.results <- r // every queued batch owns a reserved slot
	return nil
}

// Release relinquishes an unpublished reservation. A published slot remains
// charged until the actor consumes it or the session closes.
func (r *resultSlot) Release() {
	r.s.resultMu.Lock()
	if !r.published {
		r.s.removeResultSlot(r)
	}
	r.s.resultMu.Unlock()
}
func (r *resultSlot) consumed() {
	r.s.resultMu.Lock()
	r.s.removeResultSlot(r)
	r.apply = nil
	r.s.resultMu.Unlock()
}

// removeResultSlot requires resultMu and makes refunding idempotent.
func (s *Session) removeResultSlot(slot *resultSlot) {
	if _, ok := s.resultSlots[slot]; ok {
		s.pendingResultBytes -= slot.bytes
		delete(s.resultSlots, slot)
	}
}
func (s *Session) closeResults() {
	s.resultMu.Lock()
	s.resultsClosed = true
	select {
	case <-s.fatal:
	default:
	}
	for slot := range s.resultSlots {
		slot.apply = nil
		s.removeResultSlot(slot)
	}
	for {
		select {
		case <-s.results:
		default:
			s.resultMu.Unlock()
			return
		}
	}
}

type actorSink struct{ s *Session }

func (a actorSink) SessionID() string               { return a.s.id }
func (a actorSink) SampleRate() int                 { return a.s.format.SampleRate }
func (a actorSink) Budget() *resource.SessionBudget { return a.s.budget }
func (a actorSink) Segment(seg speech.Segment) error {
	a.s.handleSegment(command{segment: seg})
	return nil
}
func (a actorSink) Partial(seg speech.Segment) error {
	a.s.handlePartial(command{segment: seg})
	return nil
}
func (a actorSink) Speech(started bool, sample int64) {
	a.s.handleSpeech(command{started: started, sample: sample})
}
func (a actorSink) Corrected(p speech.TranscriptCorrectedPayload) {
	a.s.handleCorrected(command{corrected: p})
}
func (a actorSink) Complete(t speech.Transcript) { a.s.handleComplete(command{transcript: t}) }
func (a actorSink) Fail(err error)               { a.s.handleFail(command{err: err}) }
