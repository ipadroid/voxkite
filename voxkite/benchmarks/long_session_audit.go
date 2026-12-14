package benchmarks

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// Feed counters and event observations have separate owners until the event
// reader has drained; validation runs only after that reader exits.
type longSessionAudit struct {
	seconds      int
	frames       int
	samples      int64
	progress     []int64
	finals       []speech.Segment
	terminal     speech.Transcript
	terminalSeen bool
	invalid      bool
	coverage     int
}

func (a *longSessionAudit) feed(f speech.AudioFrame) {
	a.frames++
	a.samples += int64(len(f.Data) / f.Format.BytesPerFrame())
}

func (a *longSessionAudit) event(e speech.Event) {
	if a.terminalSeen {
		a.invalid = true
		return
	}
	switch e.Type {
	case speech.EventAudioAccepted:
		p, ok := e.Payload.(speech.AudioAcceptedPayload)
		if !ok {
			a.invalid = true
			return
		}
		a.progress = append(a.progress, p.AcceptedSamples)
	case speech.EventTranscriptFinal:
		s, ok := e.Payload.(speech.Segment)
		if !ok {
			a.invalid = true
			return
		}
		a.finals = append(a.finals, s)
	case speech.EventSessionCompleted:
		p, ok := e.Payload.(speech.Transcript)
		if !ok {
			a.invalid = true
			return
		}
		a.terminal = p
		a.terminalSeen = true
	}
}

func (a *longSessionAudit) validate(finish speech.Transcript) error {
	total := int64(a.seconds) * 16000
	if a.frames != a.seconds*10 || a.samples != total {
		return fmt.Errorf("long session admitted %d of %d frames and %d of %d samples", a.frames, a.seconds*10, a.samples, total)
	}
	if a.invalid || !a.terminalSeen {
		return errors.New("long session has an invalid event payload or terminal sequence")
	}
	if len(a.progress) == 0 {
		return errors.New("long session emitted no acceptance progress")
	}
	var prev int64
	for _, n := range a.progress {
		if n <= prev || n > total {
			return fmt.Errorf("long session acceptance progress moved from %d to %d for %d total samples", prev, n, total)
		}
		prev = n
	}
	if total-prev >= 16000 {
		return fmt.Errorf("long session reported %d of %d samples in its last acceptance event", prev, total)
	}
	var end int64
	id := 0
	for _, s := range a.finals {
		if s.SegmentID <= id || strings.TrimSpace(s.Text) == "" || s.StartSample < end || s.StartSample < 0 || s.EndSample <= s.StartSample || s.EndSample > total {
			return fmt.Errorf("long session final segment %d has invalid text, order, or sample range", s.SegmentID)
		}
		id = s.SegmentID
		end = s.EndSample
	}
	if !slices.Equal(a.finals, a.terminal.Segments) || !slices.Equal(a.finals, finish.Segments) {
		return errors.New("long session final segments disagree with the completion event or Finish")
	}
	// Each segment can cover at most one block; the source speech occupies the
	// first 7152 ms of each 10 second block, followed by silence.
	next := 0
	for block := 0; block < a.seconds/10; block++ {
		start := int64(block) * 160000
		speechEnd := start + 7152*16
		for next < len(a.finals) && a.finals[next].EndSample <= start {
			next++
		}
		if next == len(a.finals) || a.finals[next].StartSample >= speechEnd {
			return fmt.Errorf("long session audio block %d has no independent final segment", block+1)
		}
		next++
		a.coverage++
	}
	return nil
}
