package pipeline

import "math"

// previewState holds the revision state of the provisional preview of one
// session.
//
// The preview is disabled by default: the zero value accepts nothing and
// changes nothing. An enabled state is created with newPreviewState.
//
// A session has at most one active segment: the segment that was started last
// and was not ended yet. The state hands out the revision of the provisional
// text of that segment. Every revision replaces the previous provisional text
// of the same segment instead of being appended to it.
//
// The state is not safe for concurrent use: the pipeline drives it from the
// single owner of the session, which calls the methods in sequence. The state
// holds no map, no goroutine and no provider: it uses constant space.
type previewState struct {
	// enabled reports whether the preview is on. The zero value is off.
	enabled bool
	// canceled reports whether the session canceled the preview. A canceled
	// session never previews again.
	canceled bool
	// activeID is the identifier of the active segment. Zero means that no
	// segment is active.
	activeID int
	// lastID is the greatest identifier that was ever accepted. It keeps the
	// identifiers strictly increasing, so an identifier that was ended or
	// superseded can never be reopened.
	lastID int
	// revision is the greatest revision that was handed out for the active
	// segment. It starts at zero: the first revision of a segment is one.
	revision int
}

// newPreviewState creates the preview state of a session.
//
// The preview is enabled only when enabled is true: the zero value of the
// state and a disabled state behave the same way.
func newPreviewState(enabled bool) previewState {
	return previewState{enabled: enabled}
}

// begin opens the preview of a segment.
//
// It reports whether the segment became the active one. Only a strictly
// increasing positive identifier is accepted: an identifier that is not
// positive, that was already seen or that is lower than the last accepted one
// is refused. A refused begin changes nothing, in particular it does not
// reset the revision of the active segment.
//
// Accepting an identifier supersedes the previous active segment: the
// previous one can no longer yield a revision and can never be reopened.
func (p *previewState) begin(segmentID int) bool {
	if !p.enabled || p.canceled {
		return false
	}
	if segmentID <= 0 || segmentID <= p.lastID {
		return false
	}
	p.lastID = segmentID
	p.activeID = segmentID
	p.revision = 0
	return true
}

// next returns the revision of the next provisional text of a segment.
//
// It reports whether a revision was handed out. Only the active segment
// yields a revision; an identifier that is not active, that was superseded or
// that was ended is refused with a zero revision. The first revision of a
// segment is one and the revisions increase by one.
//
// The revision is refused when the counter would overflow: no revision is
// handed out beyond the maximum integer.
func (p *previewState) next(segmentID int) (int, bool) {
	if !p.enabled || p.canceled {
		return 0, false
	}
	if p.activeID == 0 || segmentID != p.activeID {
		return 0, false
	}
	if p.revision >= math.MaxInt {
		return 0, false
	}
	p.revision++
	return p.revision, true
}

// end closes the preview of a segment.
//
// Only the active segment is closed: an identifier that is not the active one
// changes nothing and does not close the active segment. A closed segment
// yields no revision anymore and can never be reopened, because the
// identifiers stay strictly increasing.
func (p *previewState) end(segmentID int) {
	if !p.enabled || p.canceled {
		return
	}
	if p.activeID == 0 || segmentID != p.activeID {
		return
	}
	p.activeID = 0
}

// cancel ends the preview of the session.
//
// The active segment is closed and the session never previews again: every
// later begin is refused and every later next yields no revision. The call is
// idempotent.
func (p *previewState) cancel() {
	if !p.enabled {
		return
	}
	p.canceled = true
	p.activeID = 0
}
