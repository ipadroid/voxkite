package segmenter

import (
	"math"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// State is a state of the custom segmentation state machine.
type State int

const (
	// StateIdle keeps only the most recent pre-roll audio.
	StateIdle State = iota
	// StateCandidate holds speech that is not confirmed yet.
	StateCandidate
	// StateSpeech collects confirmed speech.
	StateSpeech
	// StateTail accumulates the silence that follows speech.
	StateTail
	// StateFinished is the state reached after Flush.
	StateFinished
)

// String returns the name of the state.
func (s State) String() string {
	switch s {
	case StateIdle:
		return "IDLE"
	case StateCandidate:
		return "CANDIDATE"
	case StateSpeech:
		return "SPEECH"
	case StateTail:
		return "TAIL"
	case StateFinished:
		return "FINISHED"
	default:
		return "UNKNOWN"
	}
}

// Defaults of the optional cut search parameters.
const (
	// defaultCutSearchWindow is the range searched for a low energy boundary
	// when Config.CutSearchWindow is zero.
	defaultCutSearchWindow = time.Second
	// defaultCutWindow is the length of the sliding RMS window used by the
	// cut search when Config.CutWindow is zero.
	defaultCutWindow = 20 * time.Millisecond
)

// Config configures a Segmenter.
type Config struct {
	// SampleRate is the rate of the input samples. It must be positive.
	SampleRate int
	// MinSpeech is the shortest span accepted as speech. It must be
	// positive.
	MinSpeech time.Duration
	// SilenceEnd is the silence that closes a segment. It must be positive.
	SilenceEnd time.Duration
	// PreRoll is the audio kept before the speech onset. It must not be
	// negative and must not exceed MaxSegment.
	PreRoll time.Duration
	// MaxSegment is the longest segment the segmenter may emit, the
	// pre-roll included. It must be positive.
	MaxSegment time.Duration
	// CutSearchWindow is the range searched backwards for a low energy
	// boundary when a segment is cut at MaxSegment. Zero selects the
	// default of one second.
	CutSearchWindow time.Duration
	// CutWindow is the length of the sliding RMS window used by the cut
	// search. Zero selects the default of 20 milliseconds.
	CutWindow time.Duration
	// OnSpeech is called when a speech span is confirmed and when it ends.
	// The sample offset is the candidate start for the confirmation and the
	// last speech end for the end. It may be nil. A candidate that never
	// reached MinSpeech calls neither callback.
	OnSpeech func(started bool, sample int64)
}

// Validate reports whether the configuration is usable.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when a
// value violates its constraint.
func (c Config) Validate() error {
	if c.SampleRate <= 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: sample rate must be positive, got %d", c.SampleRate)
	}
	if c.MinSpeech <= 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: min speech must be positive, got %s", c.MinSpeech)
	}
	if c.SilenceEnd <= 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: silence end must be positive, got %s", c.SilenceEnd)
	}
	if c.MaxSegment <= 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: max segment must be positive, got %s", c.MaxSegment)
	}
	if samplesFor(c.MaxSegment, c.SampleRate) < 1 {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: max segment must span at least one sample")
	}
	if c.PreRoll < 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: pre roll must not be negative, got %s", c.PreRoll)
	}
	if c.PreRoll > c.MaxSegment {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: pre roll %s must not exceed max segment %s", c.PreRoll, c.MaxSegment)
	}
	if c.CutSearchWindow < 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: cut search window must not be negative, got %s", c.CutSearchWindow)
	}
	if c.CutWindow < 0 {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: cut window must not be negative, got %s", c.CutWindow)
	}
	return nil
}

// ConfigFromVAD derives a segmenter configuration from the VAD section of the
// runtime configuration.
//
// windowSamples is the window size of the VAD model in samples. It is only
// validated: the segmenter regroups the audio itself and never uses the VAD
// window. Because the signature cannot report an error, a non-positive
// windowSamples yields a configuration that Validate rejects.
func ConfigFromVAD(cfg config.VADConfig, sampleRate, windowSamples int) Config {
	out := Config{
		SampleRate: sampleRate,
		MinSpeech:  cfg.MinSpeech.Std(),
		SilenceEnd: cfg.SilenceEnd.Std(),
		PreRoll:    cfg.PreRoll.Std(),
		MaxSegment: cfg.MaxSegment.Std(),
	}
	if windowSamples <= 0 {
		out.SampleRate = 0
	}
	return out
}

// Segment is a closed speech segment.
type Segment struct {
	// ID starts at one and increases monotonically.
	ID int
	// StartSample is the offset of the first sample of the segment,
	// relative to the first sample the segmenter received.
	StartSample int64
	// EndSample is the offset just after the last sample of the segment.
	EndSample int64
	// Samples holds the mono float32 audio of the segment. Its length is
	// EndSample-StartSample. The ownership passes to the caller: the
	// segmenter never reuses the slice.
	Samples []float32
	// ForcedCut reports whether the segment was cut because it reached
	// MaxSegment.
	ForcedCut bool
}

// Stats reports the accounting of a Segmenter.
type Stats struct {
	// Accepted is the number of samples received.
	Accepted int64
	// Emitted is the number of samples handed out in segments.
	Emitted int64
	// DroppedSilence is the number of samples dropped as silence.
	DroppedSilence int64
	// DroppedShort is the number of speech samples dropped because their
	// segment was shorter than MinSpeech.
	DroppedShort int64
	// Buffered is the number of samples still held by the segmenter.
	Buffered int64
	// Segments is the number of segments handed out.
	Segments int
}

// Segmenter turns per-frame VAD decisions into closed speech segments.
//
// It is not safe for concurrent use: the caller must serialize Process,
// Flush and Reset.
type Segmenter struct {
	cfg   Config
	state State

	accepted       int64
	emitted        int64
	droppedSilence int64
	droppedShort   int64
	segments       int

	buf buffer

	// candidateStart is the offset of the first sample of the current
	// speech run.
	candidateStart int64
	// segmentStart is the offset of the first sample of the segment that is
	// currently being collected.
	segmentStart int64
	// lastSpeechEnd is the offset just after the last sample of the last
	// speech frame.
	lastSpeechEnd int64
	// tailSilenceStart is the offset of the first sample of the silence run
	// that is being accumulated in StateTail.
	tailSilenceStart int64

	nextID int

	minSpeech  int64
	silenceEnd int64
	preRoll    int64
	maxSegment int64
	cutSearch  int64
	cutWindow  int64
}

// New validates the configuration and creates a segmenter.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when the
// configuration is invalid.
func New(cfg Config) (*Segmenter, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	search := cfg.CutSearchWindow
	if search == 0 {
		search = defaultCutSearchWindow
	}
	window := cfg.CutWindow
	if window == 0 {
		window = defaultCutWindow
	}
	return &Segmenter{
		cfg:        cfg,
		state:      StateIdle,
		minSpeech:  samplesFor(cfg.MinSpeech, cfg.SampleRate),
		silenceEnd: samplesFor(cfg.SilenceEnd, cfg.SampleRate),
		preRoll:    samplesFor(cfg.PreRoll, cfg.SampleRate),
		maxSegment: samplesFor(cfg.MaxSegment, cfg.SampleRate),
		cutSearch:  samplesFor(search, cfg.SampleRate),
		cutWindow:  samplesFor(window, cfg.SampleRate),
	}, nil
}

// Process consumes one VAD frame and the audio of that frame.
//
// The audio must be mono float32 and its length must equal frame.NumSamples.
// The frames must arrive without a gap: frame.StartSample must equal the
// number of samples accepted so far. The probability of the frame is ignored:
// only frame.Speech drives the state machine.
//
// It returns the segments closed by this call, which may be empty. A rejected
// input leaves the state and the counters untouched.
//
// After Flush the method returns a *speech.Error carrying
// speech.CodeCanceled.
func (s *Segmenter) Process(frame speech.VADFrame, samples []float32) ([]Segment, error) {
	if s.state == StateFinished {
		return nil, speech.NewError(speech.CodeCanceled, "segmenter: the input is closed")
	}
	if frame.NumSamples <= 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"segmenter: frame must hold at least one sample, got %d", frame.NumSamples)
	}
	if len(samples) != frame.NumSamples {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"segmenter: frame holds %d samples but %d were given", frame.NumSamples, len(samples))
	}
	if frame.StartSample != s.accepted {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"segmenter: frame starts at sample %d but %d samples were accepted",
			frame.StartSample, s.accepted)
	}

	end := frame.StartSample + int64(frame.NumSamples)
	var out []Segment
	switch s.state {
	case StateIdle:
		if frame.Speech {
			s.candidateStart = frame.StartSample
			s.lastSpeechEnd = end
			s.state = StateCandidate
			s.buf.append(samples)
			out = s.handleCandidate(frame, end)
		} else {
			s.buf.append(samples)
		}
	case StateCandidate:
		s.buf.append(samples)
		out = s.handleCandidate(frame, end)
	case StateSpeech, StateTail:
		s.buf.append(samples)
		out = s.handleSpeech(frame, end)
	}
	s.accepted = end
	if s.state == StateIdle {
		s.trimIdle()
	}
	return out, nil
}

// Flush signals that no more audio will arrive.
//
// It closes the speech that is still pending and returns it. A pending span
// shorter than MinSpeech is kept: an explicit end of the input preserves an
// audible short word. It returns nothing when no speech is pending.
//
// After Flush the segmenter reports StateFinished and Process returns a
// *speech.Error carrying speech.CodeCanceled. Flush is idempotent.
func (s *Segmenter) Flush() ([]Segment, error) {
	if s.state == StateFinished {
		return nil, nil
	}
	var out []Segment
	switch s.state {
	case StateIdle:
		s.droppedSilence += int64(s.buf.len())
		s.buf.reset(s.accepted)
	case StateCandidate:
		from := s.buf.start
		to := s.lastSpeechEnd
		if to > from {
			out = append(out, s.emit(from, to, false))
		}
		s.droppedSilence += s.buf.end() - to
		s.buf.reset(s.accepted)
	case StateSpeech, StateTail:
		from := s.segmentStart
		to := s.lastSpeechEnd
		if to > from {
			out = append(out, s.emit(from, to, false))
			s.onSpeech(false, to)
		}
		s.droppedSilence += s.buf.end() - to
		s.buf.reset(s.accepted)
	}
	s.state = StateFinished
	return out, nil
}

// Reset clears the state and the counters and returns to StateIdle.
func (s *Segmenter) Reset() {
	s.state = StateIdle
	s.accepted = 0
	s.emitted = 0
	s.droppedSilence = 0
	s.droppedShort = 0
	s.segments = 0
	s.buf.reset(0)
	s.candidateStart = 0
	s.segmentStart = 0
	s.lastSpeechEnd = 0
	s.tailSilenceStart = 0
	s.nextID = 0
}

// State returns the current state of the state machine.
func (s *Segmenter) State() State { return s.state }

// PreviewPrefix returns the confirmed prefix of the current segment, including
// its actual pre-roll and excluding silence after the last speech frame.
// The returned slice is a synchronous, read-only view, valid only until the
// next state or buffer change. Async users must first copy it under their budget.
func (s *Segmenter) PreviewPrefix(maxSamples int) (start int64, samples []float32) {
	if maxSamples <= 0 || (s.state != StateSpeech && s.state != StateTail) || s.lastSpeechEnd <= s.segmentStart {
		return 0, nil
	}
	length := s.lastSpeechEnd - s.segmentStart
	if int64(maxSamples) < length {
		length = int64(maxSamples)
	}
	view := s.buf.slice(s.segmentStart, s.segmentStart+length)
	return s.segmentStart, view[:len(view):len(view)]
}

// Stats returns the accounting of the segmenter.
func (s *Segmenter) Stats() Stats {
	return Stats{
		Accepted:       s.accepted,
		Emitted:        s.emitted,
		DroppedSilence: s.droppedSilence,
		DroppedShort:   s.droppedShort,
		Buffered:       int64(s.buf.len()),
		Segments:       s.segments,
	}
}

// handleCandidate advances a candidate. The samples of the frame are already
// in the buffer.
func (s *Segmenter) handleCandidate(frame speech.VADFrame, end int64) []Segment {
	if !frame.Speech {
		// The candidate ended before it reached MinSpeech: the audio is
		// dropped and no callback is made.
		s.droppedSilence += int64(s.buf.len())
		s.buf.reset(end)
		s.state = StateIdle
		return nil
	}
	s.lastSpeechEnd = end
	if end-s.candidateStart < s.minSpeech {
		s.trimCandidate()
		return nil
	}
	// The speech is confirmed: the segment starts at the pre-roll.
	s.state = StateSpeech
	s.segmentStart = s.buf.start
	s.onSpeech(true, s.candidateStart)
	return s.maybeForceCut(end)
}

// handleSpeech advances a confirmed segment. The samples of the frame are
// already in the buffer.
func (s *Segmenter) handleSpeech(frame speech.VADFrame, end int64) []Segment {
	var out []Segment
	if frame.Speech {
		if s.state == StateTail {
			s.state = StateSpeech
		}
		s.lastSpeechEnd = end
	} else {
		if s.state == StateSpeech {
			s.state = StateTail
			s.tailSilenceStart = frame.StartSample
		}
		if s.state == StateTail && end-s.tailSilenceStart >= s.silenceEnd {
			if seg, ok := s.closeSegment(); ok {
				out = append(out, seg)
			}
		}
	}
	out = append(out, s.maybeForceCut(end)...)
	return out
}

// closeSegment closes the confirmed segment at the end of the last speech
// frame. It reports whether a segment was handed out.
func (s *Segmenter) closeSegment() (Segment, bool) {
	from := s.segmentStart
	to := s.lastSpeechEnd
	var seg Segment
	var ok bool
	if to-from < s.minSpeech {
		// The segment is too short: the speech is dropped as short speech
		// and the pre-roll around it as silence.
		s.droppedShort += to - s.candidateStart
		s.droppedSilence += s.candidateStart - from
	} else {
		seg = s.emit(from, to, false)
		s.onSpeech(false, to)
		ok = true
	}
	s.buf.dropFront(int(to - s.buf.start))
	s.state = StateIdle
	s.candidateStart = 0
	s.segmentStart = 0
	return seg, ok
}

// maybeForceCut cuts the pending segment when it reached MaxSegment.
func (s *Segmenter) maybeForceCut(end int64) []Segment {
	if s.state != StateSpeech && s.state != StateTail {
		return nil
	}
	var out []Segment
	for end-s.segmentStart >= s.maxSegment {
		from := s.segmentStart
		limit := from + s.maxSegment
		cut := s.findCut(from, end, limit)
		out = append(out, s.emit(from, cut, true))
		s.buf.dropFront(int(cut - s.buf.start))
		s.segmentStart = cut
		s.candidateStart = cut
		if s.lastSpeechEnd < cut {
			s.lastSpeechEnd = cut
		}
		s.state = StateSpeech
	}
	return out
}

// findCut returns the offset of the boundary that cuts the pending segment.
//
// The lowest energy window of the last cut search samples is preferred. The
// cut never exceeds limit, so the emitted segment stays within MaxSegment.
// When no window fits, the segment is cut hard at limit.
func (s *Segmenter) findCut(from, end, limit int64) int64 {
	lo := end - s.cutSearch
	if lo < from+1 {
		lo = from + 1
	}
	if lo < end-s.maxSegment+1 {
		lo = end - s.maxSegment + 1
	}
	hi := end - s.cutWindow
	if hi > limit {
		hi = limit
	}
	if hi < lo {
		return limit
	}
	pre := make([]float64, int(hi-lo+s.cutWindow)+1)
	for i := range pre[1:] {
		v := s.buf.at(lo + int64(i))
		pre[i+1] = pre[i] + float64(v)*float64(v)
	}
	window := int(s.cutWindow)
	best := math.MaxFloat64
	bestCut := lo
	for i := 0; i+window <= len(pre)-1; i++ {
		energy := pre[i+window] - pre[i]
		// The latest window wins a tie, so a uniform signal is cut as late
		// as the search range allows.
		if energy <= best {
			best = energy
			bestCut = lo + int64(i)
		}
	}
	return bestCut
}

// emit copies the samples of [from, to) into a new segment.
func (s *Segmenter) emit(from, to int64, forced bool) Segment {
	samples := make([]float32, int(to-from))
	copy(samples, s.buf.slice(from, to))
	s.emitted += to - from
	s.segments++
	s.nextID++
	return Segment{
		ID:          s.nextID,
		StartSample: from,
		EndSample:   to,
		Samples:     samples,
		ForcedCut:   forced,
	}
}

// trimIdle keeps only the most recent pre-roll samples while idle.
func (s *Segmenter) trimIdle() {
	excess := int64(s.buf.len()) - s.preRoll
	if excess <= 0 {
		return
	}
	s.droppedSilence += excess
	s.buf.dropFront(int(excess))
}

// trimCandidate keeps the buffer of a candidate within the memory bound.
func (s *Segmenter) trimCandidate() {
	excess := int64(s.buf.len()) - s.maxSegment
	if excess <= 0 {
		return
	}
	s.droppedSilence += excess
	s.buf.dropFront(int(excess))
}

// onSpeech reports a speech transition to the callback of the configuration.
func (s *Segmenter) onSpeech(started bool, sample int64) {
	if s.cfg.OnSpeech == nil {
		return
	}
	s.cfg.OnSpeech(started, sample)
}

// samplesFor converts a duration into a number of samples.
func samplesFor(d time.Duration, sampleRate int) int64 {
	if d <= 0 || sampleRate <= 0 {
		return 0
	}
	return int64(math.Round(float64(d) * float64(sampleRate) / float64(time.Second)))
}
