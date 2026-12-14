package segmenter

import (
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// AdaptivePlan is the slicing plan of one adaptive state of the scheduler.
//
// The plan maps the state of the adaptive slicing state machine to the
// parameters of the custom segmentation, as described in docs/SCHEDULER.md and
// docs/AUDIO-PIPELINE.md. The plan never redefines the behaviour of the
// segmenter itself: it only says how the audio is cut and whether new audio
// is admitted.
type AdaptivePlan struct {
	// State is the adaptive state the plan belongs to.
	State scheduler.AdaptiveState
	// SilenceEnd is the pause that closes a segment. It is the effective
	// silence end of the state.
	SilenceEnd time.Duration
	// MinSpeech is the shortest span accepted as speech.
	MinSpeech time.Duration
	// MaxSegment is the longest segment a session may produce, the pre-roll
	// included.
	MaxSegment time.Duration
	// Preview reports whether the preview events may be emitted. The preview
	// is closed in every state but the normal one.
	Preview bool
	// Merge reports whether the adjacent uncommitted fragments are merged
	// into one segment.
	Merge bool
	// AcceptAudio reports whether new audio is admitted.
	AcceptAudio bool
	// RejectCode is the code of the error that refuses new audio.
	RejectCode speech.Code
}

// AdaptiveConfig configures an AdaptiveController.
//
// The base configuration of the segmenter must be valid. The zero values of
// the other fields select the defaults.
type AdaptiveConfig struct {
	// Base is the configuration of the segmenter in the normal state.
	Base Config
	// DegradedSilenceEnd is the pause that closes a segment in the degraded
	// state. It must not be shorter than the silence end of the base. A zero
	// value selects twice the silence end of the base.
	DegradedSilenceEnd time.Duration
	// OverloadedSilenceEnd is the pause that closes a segment in the
	// overloaded state. It must not be shorter than the silence end of the
	// base. A zero value selects the silence end of the base.
	OverloadedSilenceEnd time.Duration
	// Preview enables the preview events in the normal state. The preview is
	// closed in the degraded and the overloaded state.
	Preview bool
	// MaxBacklog is the audio that may wait for a segment. A zero value
	// selects the max segment of the base.
	MaxBacklog time.Duration
}

// withDefaults returns a copy of c with the zero values replaced by the
// defaults.
func (c AdaptiveConfig) withDefaults() AdaptiveConfig {
	if c.DegradedSilenceEnd <= 0 {
		c.DegradedSilenceEnd = 2 * c.Base.SilenceEnd
	}
	if c.OverloadedSilenceEnd <= 0 {
		c.OverloadedSilenceEnd = c.Base.SilenceEnd
	}
	if c.MaxBacklog <= 0 {
		c.MaxBacklog = c.Base.MaxSegment
	}
	return c
}

// Validate reports whether the configuration is usable.
//
// It returns a *speech.Error carrying speech.CodeInvalidArgument when a
// value violates its constraint.
func (c AdaptiveConfig) Validate() error {
	if err := c.Base.Validate(); err != nil {
		return err
	}
	if c.DegradedSilenceEnd > 0 && c.DegradedSilenceEnd < c.Base.SilenceEnd {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: the degraded silence end %s must not be shorter than the silence end %s",
			c.DegradedSilenceEnd, c.Base.SilenceEnd)
	}
	if c.OverloadedSilenceEnd > 0 && c.OverloadedSilenceEnd < c.Base.SilenceEnd {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: the overloaded silence end %s must not be shorter than the silence end %s",
			c.OverloadedSilenceEnd, c.Base.SilenceEnd)
	}
	if c.MaxBacklog > 0 && c.MaxBacklog < c.Base.SilenceEnd {
		return speech.NewError(speech.CodeInvalidArgument,
			"segmenter: the backlog %s must hold at least the silence end %s",
			c.MaxBacklog, c.Base.SilenceEnd)
	}
	return nil
}

// PlanFor returns the slicing plan of an adaptive state.
//
// The mapping follows docs/SCHEDULER.md:
//
//   - The normal state slices the audio as configured and keeps the preview.
//   - The degraded state closes the preview and merges the adjacent
//     uncommitted fragments: the pause that closes a segment grows, so a
//     short pause does not start a new segment.
//   - The overloaded state closes the preview and refuses new audio with a
//     retryable BACKPRESSURE. The audio that was admitted keeps draining.
//
// An unknown state is handled like the overloaded state: the controller
// refuses new audio instead of letting the backlog grow.
func (c AdaptiveConfig) PlanFor(state scheduler.AdaptiveState) AdaptivePlan {
	cfg := c.withDefaults()
	plan := AdaptivePlan{
		State:       state,
		SilenceEnd:  cfg.Base.SilenceEnd,
		MinSpeech:   cfg.Base.MinSpeech,
		MaxSegment:  cfg.Base.MaxSegment,
		Preview:     cfg.Preview && state == scheduler.StateNormal,
		Merge:       state == scheduler.StateDegraded,
		AcceptAudio: state == scheduler.StateNormal || state == scheduler.StateDegraded,
		RejectCode:  speech.CodeBackpressure,
	}
	switch state {
	case scheduler.StateDegraded:
		plan.SilenceEnd = cfg.DegradedSilenceEnd
	case scheduler.StateOverloaded:
		plan.SilenceEnd = cfg.OverloadedSilenceEnd
	}
	return plan
}

// AdaptiveController drives a segmenter with the adaptive state of the
// scheduler.
//
// The controller owns one segmenter and applies the plan of the current
// state:
//
//   - The normal state slices the audio as the segmenter is configured.
//   - The degraded state merges the adjacent uncommitted fragments: a pause
//     that is shorter than the effective silence end does not close the
//     segment, so the fragments around the pause become one segment. The
//     merged segment never exceeds the max segment.
//   - The overloaded state refuses new audio with a retryable BACKPRESSURE.
//     The audio that was admitted keeps draining.
//
// The backlog is bounded: the audio that waits for a segment never exceeds
// the bound of the configuration. When the bound is reached the controller
// refuses new audio instead of dropping samples.
//
// The controller is not safe for concurrent use: the caller must serialize
// Process, Flush and Reset.
type AdaptiveController struct {
	cfg  AdaptiveConfig
	plan AdaptivePlan
	seg  *Segmenter

	// mergeWindow is the number of samples of a pause that may be merged
	// into the segment.
	mergeWindow int64
	// speechRun reports that the VAD reported speech, so a pause may follow.
	speechRun bool
	// inPause reports that a pause is running.
	inPause bool
	// pauseStart is the sample offset of the pause that follows the speech.
	pauseStart int64

	// refused counts the frames the controller refused.
	refused int64
	// merged counts the pauses that were merged into a segment.
	merged int
}

// NewAdaptiveController creates a controller for cfg.
//
// The controller creates the segmenter of the base configuration and starts
// in the normal state.
func NewAdaptiveController(cfg AdaptiveConfig) (*AdaptiveController, error) {
	cfg = cfg.withDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	seg, err := New(cfg.Base)
	if err != nil {
		return nil, err
	}
	c := &AdaptiveController{cfg: cfg, seg: seg}
	c.SetState(scheduler.StateNormal)
	return c, nil
}

// SetState switches the controller to the plan of the given adaptive state
// and returns the new plan.
//
// The parameters of a segmenter are fixed when it is created, so the
// controller realises a change of the silence end by delaying the cut
// instead of rebuilding the segmenter: no audio is lost and the sample
// offsets stay continuous.
func (c *AdaptiveController) SetState(state scheduler.AdaptiveState) AdaptivePlan {
	c.plan = c.cfg.PlanFor(state)
	window := c.plan.SilenceEnd - c.cfg.Base.SilenceEnd
	if window < 0 {
		window = 0
	}
	c.mergeWindow = samplesFor(window, c.cfg.Base.SampleRate)
	return c.plan
}

// Plan returns the plan of the current state.
func (c *AdaptiveController) Plan() AdaptivePlan { return c.plan }

// PreviewPrefix returns the segmenter's confirmed prefix when the current
// plan enables preview. The slice is a synchronous, read-only view valid only
// until the next state or buffer change; async users must copy it under their
// budget before use.
func (c *AdaptiveController) PreviewPrefix(maxSamples int) (start int64, samples []float32) {
	if !c.plan.Preview {
		return 0, nil
	}
	return c.seg.PreviewPrefix(maxSamples)
}

// State returns the current adaptive state.
func (c *AdaptiveController) State() scheduler.AdaptiveState { return c.plan.State }

// Process consumes one VAD frame and the audio of that frame.
//
// The audio must be mono float32 and its length must equal frame.NumSamples,
// and the frames must arrive without a gap, exactly as the segmenter
// requires.
//
// The controller returns the segments that the frame closed. It refuses the
// frame with a retryable BACKPRESSURE when the pipeline is overloaded or when
// the backlog is full. A refused frame is not consumed: the caller may send
// it again once the backlog has drained.
func (c *AdaptiveController) Process(frame speech.VADFrame, samples []float32) ([]Segment, error) {
	if !c.plan.AcceptAudio {
		c.refused++
		return nil, speech.NewError(c.plan.RejectCode,
			"segmenter: the pipeline is %s, the audio is refused", c.plan.State)
	}
	if c.backlogSamples() >= c.maxBacklogSamples() {
		c.refused++
		return nil, speech.NewError(speech.CodeBackpressure,
			"segmenter: the backlog of %s is full", c.cfg.MaxBacklog)
	}

	return c.process(frame, samples)
}

// ProcessAdmitted processes a frame whose entire chunk was already admitted.
// The active plan must accept audio and the backlog bound must cover a segment.
func (c *AdaptiveController) ProcessAdmitted(frame speech.VADFrame, samples []float32) ([]Segment, error) {
	if !c.plan.AcceptAudio || c.cfg.MaxBacklog < c.cfg.Base.MaxSegment {
		return nil, speech.NewError(speech.CodeInvalidArgument, "segmenter: invalid admitted processing plan or backlog")
	}
	return c.process(frame, samples)
}

func (c *AdaptiveController) process(frame speech.VADFrame, samples []float32) ([]Segment, error) {
	c.track(frame)
	forward := frame
	if c.plan.Merge {
		forward = c.mergeFrame(frame)
	}

	out, err := c.seg.Process(forward, samples)
	if err != nil {
		return nil, err
	}
	if len(out) > 0 {
		// The speech run is over: the next pause starts a new run.
		c.speechRun = false
		c.inPause = false
		c.pauseStart = 0
	}
	return out, nil
}

// Flush signals that no more audio will arrive.
//
// It closes the speech that is still pending and returns it, exactly as the
// segmenter does.
func (c *AdaptiveController) Flush() ([]Segment, error) {
	out, err := c.seg.Flush()
	if err != nil {
		return nil, err
	}
	c.speechRun = false
	c.inPause = false
	c.pauseStart = 0
	return out, nil
}

// Reset clears the state and the counters of the controller and of its
// segmenter.
func (c *AdaptiveController) Reset() {
	c.seg.Reset()
	c.speechRun = false
	c.inPause = false
	c.pauseStart = 0
	c.refused = 0
	c.merged = 0
}

// Backlog returns the audio that waits for a segment.
func (c *AdaptiveController) Backlog() time.Duration {
	if c.cfg.Base.SampleRate <= 0 {
		return 0
	}
	return time.Duration(c.backlogSamples()) * time.Second /
		time.Duration(c.cfg.Base.SampleRate)
}

// AdaptiveStats reports the accounting of an AdaptiveController.
type AdaptiveStats struct {
	// State is the current adaptive state.
	State scheduler.AdaptiveState
	// Backlog is the audio that waits for a segment.
	Backlog time.Duration
	// MaxBacklog is the bound of the backlog.
	MaxBacklog time.Duration
	// Refused is the number of frames the controller refused.
	Refused int64
	// Merged is the number of pauses that were merged into a segment.
	Merged int
	// Segments is the number of segments the segmenter handed out.
	Segments int
	// Accepted is the number of samples the segmenter accepted.
	Accepted int64
	// Emitted is the number of samples the segmenter handed out.
	Emitted int64
	// DroppedSilence is the number of samples the segmenter dropped as
	// silence.
	DroppedSilence int64
	// DroppedShort is the number of samples the segmenter dropped because
	// their segment was too short.
	DroppedShort int64
}

// Stats returns the accounting of the controller.
func (c *AdaptiveController) Stats() AdaptiveStats {
	stats := c.seg.Stats()
	return AdaptiveStats{
		State:          c.plan.State,
		Backlog:        c.Backlog(),
		MaxBacklog:     c.cfg.MaxBacklog,
		Refused:        c.refused,
		Merged:         c.merged,
		Segments:       stats.Segments,
		Accepted:       stats.Accepted,
		Emitted:        stats.Emitted,
		DroppedSilence: stats.DroppedSilence,
		DroppedShort:   stats.DroppedShort,
	}
}

// track records the decisions of the VAD.
//
// The controller needs them to know whether a pause may be merged into the
// segment that is being collected.
func (c *AdaptiveController) track(frame speech.VADFrame) {
	if frame.Speech {
		c.speechRun = true
		c.inPause = false
		return
	}
	if !c.speechRun || c.inPause {
		return
	}
	c.inPause = true
	c.pauseStart = frame.StartSample
}

// mergeFrame returns the frame that the segmenter receives.
//
// A pause that follows a confirmed speech run is merged into the segment when
// it is shorter than the merge window: the segmenter keeps the segment open,
// so the fragments around the pause become one segment. The pause is only
// merged while the speech is confirmed, so a word that never reaches the
// minimum speech is still dropped.
func (c *AdaptiveController) mergeFrame(frame speech.VADFrame) speech.VADFrame {
	if frame.Speech || !c.inPause || c.mergeWindow <= 0 {
		return frame
	}
	if c.seg.State() != StateSpeech {
		return frame
	}
	end := frame.StartSample + int64(frame.NumSamples)
	if end-c.pauseStart >= c.mergeWindow {
		return frame
	}
	c.merged++
	forward := frame
	forward.Speech = true
	return forward
}

// backlogSamples returns the number of samples that wait for a segment.
func (c *AdaptiveController) backlogSamples() int64 {
	return c.seg.Stats().Buffered
}

// maxBacklogSamples returns the bound of the backlog in samples.
func (c *AdaptiveController) maxBacklogSamples() int64 {
	return samplesFor(c.cfg.MaxBacklog, c.cfg.Base.SampleRate)
}
