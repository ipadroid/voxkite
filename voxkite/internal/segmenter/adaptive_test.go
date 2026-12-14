package segmenter

import (
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// adaptiveConfig returns the configuration of the controller used by most
// tests.
func adaptiveConfig() AdaptiveConfig {
	return AdaptiveConfig{
		Base:    testConfig(),
		Preview: true,
	}
}

// feedAdaptive feeds the audio to the controller in frames of frameSize
// samples and returns the segments handed out.
func feedAdaptive(t *testing.T, c *AdaptiveController, audio []float32, size int, speechOf func(off int, n int) bool) []Segment {
	t.Helper()
	segs, err := feedAdaptiveErr(c, audio, size, speechOf)
	if err != nil {
		t.Fatalf("Process error = %v; want nil", err)
	}
	return segs
}

// feedAndFlush feeds the audio to the controller, flushes it and returns the
// segments.
//
// The flush closes the speech that is still pending, so the last segment of
// the stream is part of the result.
func feedAndFlush(t *testing.T, c *AdaptiveController, audio []float32) []Segment {
	t.Helper()
	segs := feedAdaptive(t, c, audio, frameSize, energySpeech(audio))
	tail, err := c.Flush()
	if err != nil {
		t.Fatalf("Flush error = %v; want nil", err)
	}
	return append(segs, tail...)
}

// feedAdaptiveErr feeds the audio to the controller and returns the segments
// and the first error.
func feedAdaptiveErr(c *AdaptiveController, audio []float32, size int, speechOf func(off int, n int) bool) ([]Segment, error) {
	var out []Segment
	stream := int64(0)
	for off := 0; off < len(audio); off += size {
		end := off + size
		if end > len(audio) {
			end = len(audio)
		}
		frame := speech.VADFrame{
			StartSample: stream,
			NumSamples:  end - off,
			Speech:      speechOf(off, end-off),
		}
		segs, err := c.Process(frame, audio[off:end])
		if err != nil {
			return out, err
		}
		out = append(out, segs...)
		stream += int64(end - off)
	}
	return out, nil
}

// TestAdaptivePlanMapsTheStates checks the mapping of the adaptive state to
// the slicing parameters.
func TestAdaptivePlanMapsTheStates(t *testing.T) {
	cfg := adaptiveConfig()

	normal := cfg.PlanFor(scheduler.StateNormal)
	if normal.State != scheduler.StateNormal {
		t.Fatalf("State = %v; want %v", normal.State, scheduler.StateNormal)
	}
	if normal.SilenceEnd != cfg.Base.SilenceEnd {
		t.Fatalf("SilenceEnd = %s; want %s", normal.SilenceEnd, cfg.Base.SilenceEnd)
	}
	if normal.Merge {
		t.Fatal("Merge = true; want false in the normal state")
	}
	if !normal.AcceptAudio {
		t.Fatal("AcceptAudio = false; want true in the normal state")
	}
	if !normal.Preview {
		t.Fatal("Preview = false; want true in the normal state")
	}

	degraded := cfg.PlanFor(scheduler.StateDegraded)
	if degraded.SilenceEnd != 2*cfg.Base.SilenceEnd {
		t.Fatalf("SilenceEnd = %s; want %s", degraded.SilenceEnd, 2*cfg.Base.SilenceEnd)
	}
	if !degraded.Merge {
		t.Fatal("Merge = false; want true in the degraded state")
	}
	if !degraded.AcceptAudio {
		t.Fatal("AcceptAudio = false; want true in the degraded state")
	}
	if degraded.Preview {
		t.Fatal("Preview = true; want false in the degraded state")
	}

	overloaded := cfg.PlanFor(scheduler.StateOverloaded)
	if overloaded.AcceptAudio {
		t.Fatal("AcceptAudio = true; want false in the overloaded state")
	}
	if overloaded.Preview {
		t.Fatal("Preview = true; want false in the overloaded state")
	}
	if overloaded.RejectCode != speech.CodeBackpressure {
		t.Fatalf("RejectCode = %s; want %s", overloaded.RejectCode, speech.CodeBackpressure)
	}
	if !overloaded.RejectCode.Retryable() {
		t.Fatal("the error that refuses the audio is not retryable")
	}
}

// TestAdaptivePlanRefusesTheAudioInAnUnknownState checks that a state the
// controller does not know protects the pipeline.
func TestAdaptivePlanRefusesTheAudioInAnUnknownState(t *testing.T) {
	plan := adaptiveConfig().PlanFor(scheduler.AdaptiveState(42))
	if plan.AcceptAudio {
		t.Fatal("AcceptAudio = true; want false in an unknown state")
	}
}

// TestAdaptivePlanKeepsTheBaseParameters checks that the plan never changes
// the minimum speech and the max segment of the base.
func TestAdaptivePlanKeepsTheBaseParameters(t *testing.T) {
	cfg := adaptiveConfig()
	for _, state := range []scheduler.AdaptiveState{
		scheduler.StateNormal,
		scheduler.StateDegraded,
		scheduler.StateOverloaded,
	} {
		plan := cfg.PlanFor(state)
		if plan.MinSpeech != cfg.Base.MinSpeech {
			t.Fatalf("MinSpeech = %s; want %s", plan.MinSpeech, cfg.Base.MinSpeech)
		}
		if plan.MaxSegment != cfg.Base.MaxSegment {
			t.Fatalf("MaxSegment = %s; want %s", plan.MaxSegment, cfg.Base.MaxSegment)
		}
	}
}

// TestAdaptiveConfigRejectsAnInvalidConfiguration checks the constraints of
// the configuration of the controller.
func TestAdaptiveConfigRejectsAnInvalidConfiguration(t *testing.T) {
	base := testConfig()

	cfg := adaptiveConfig()
	cfg.Base.SampleRate = 0
	if _, err := NewAdaptiveController(cfg); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("NewAdaptiveController error code = %s; want %s",
			speech.CodeOf(err), speech.CodeInvalidArgument)
	}

	cfg = adaptiveConfig()
	cfg.DegradedSilenceEnd = 100 * time.Millisecond
	if _, err := NewAdaptiveController(cfg); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("NewAdaptiveController error code = %s; want %s",
			speech.CodeOf(err), speech.CodeInvalidArgument)
	}

	cfg = adaptiveConfig()
	cfg.OverloadedSilenceEnd = 100 * time.Millisecond
	if _, err := NewAdaptiveController(cfg); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("NewAdaptiveController error code = %s; want %s",
			speech.CodeOf(err), speech.CodeInvalidArgument)
	}

	cfg = adaptiveConfig()
	cfg.MaxBacklog = 100 * time.Millisecond
	if _, err := NewAdaptiveController(cfg); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("NewAdaptiveController error code = %s; want %s",
			speech.CodeOf(err), speech.CodeInvalidArgument)
	}

	cfg = adaptiveConfig()
	cfg.Base = base
	if _, err := NewAdaptiveController(cfg); err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
}

// TestAdaptiveControllerSlicesAsConfigured checks that the normal state cuts
// the audio at the configured silence end.
func TestAdaptiveControllerSlicesAsConfigured(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	audio := synth(
		block{dur: time.Second, speech: true},
		block{dur: 700 * time.Millisecond},
		block{dur: time.Second, speech: true},
	)
	segs := feedAndFlush(t, c, audio)
	if len(segs) != 2 {
		t.Fatalf("the controller handed out %d segments; want 2", len(segs))
	}
	checkIntervals(t, segs, c.Stats().Accepted)
}

// TestAdaptiveControllerMergesThePausesInTheDegradedState checks that the
// degraded state merges the adjacent uncommitted fragments.
func TestAdaptiveControllerMergesThePausesInTheDegradedState(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	c.SetState(scheduler.StateDegraded)

	audio := synth(
		block{dur: time.Second, speech: true},
		block{dur: 700 * time.Millisecond},
		block{dur: time.Second, speech: true},
	)
	segs := feedAndFlush(t, c, audio)
	if len(segs) != 1 {
		t.Fatalf("the controller handed out %d segments; want 1", len(segs))
	}
	// The merged segment covers both speech runs and the pause between
	// them.
	if segs[0].EndSample <= samples(time.Second) {
		t.Fatalf("the merged segment ends at %d; want more than %d",
			segs[0].EndSample, samples(time.Second))
	}
	if got := c.Stats().Merged; got == 0 {
		t.Fatal("the controller did not merge a pause")
	}
	checkIntervals(t, segs, c.Stats().Accepted)
}

// TestAdaptiveControllerKeepsTheLongPauseInTheDegradedState checks that the
// degraded state still cuts a pause that is longer than the effective silence
// end.
func TestAdaptiveControllerKeepsTheLongPauseInTheDegradedState(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	c.SetState(scheduler.StateDegraded)

	audio := synth(
		block{dur: time.Second, speech: true},
		block{dur: 1300 * time.Millisecond},
		block{dur: time.Second, speech: true},
	)
	segs := feedAndFlush(t, c, audio)
	if len(segs) != 2 {
		t.Fatalf("the controller handed out %d segments; want 2", len(segs))
	}
	checkIntervals(t, segs, c.Stats().Accepted)
}

// TestAdaptiveControllerDoesNotMergeBeforeTheSpeechIsConfirmed checks that
// the degraded state does not turn a short word into a segment.
func TestAdaptiveControllerDoesNotMergeBeforeTheSpeechIsConfirmed(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	c.SetState(scheduler.StateDegraded)

	audio := synth(
		block{dur: 100 * time.Millisecond, speech: true},
		block{dur: 700 * time.Millisecond},
		block{dur: time.Second, speech: true},
	)
	segs := feedAndFlush(t, c, audio)
	if len(segs) != 1 {
		t.Fatalf("the controller handed out %d segments; want 1", len(segs))
	}
	// The segment starts at the pre-roll of the second speech run, so the
	// short word before the pause is not part of it.
	if want := samples(400 * time.Millisecond); segs[0].StartSample != want {
		t.Fatalf("the segment starts at %d; want %d", segs[0].StartSample, want)
	}
}

// TestAdaptiveControllerRefusesTheAudioWhenOverloaded checks that the
// overloaded state refuses new audio with a retryable error and that the
// refused frame is not consumed.
func TestAdaptiveControllerRefusesTheAudioWhenOverloaded(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	c.SetState(scheduler.StateOverloaded)

	audio := synth(block{dur: time.Second, speech: true})
	_, err = feedAdaptiveErr(c, audio, frameSize, energySpeech(audio))
	if err == nil {
		t.Fatal("the controller accepted the audio in the overloaded state")
	}
	if got := speech.CodeOf(err); got != speech.CodeBackpressure {
		t.Fatalf("the error code = %s; want %s", got, speech.CodeBackpressure)
	}
	if !speech.Retryable(err) {
		t.Fatal("the error is not retryable")
	}
	if got := c.Stats().Accepted; got != 0 {
		t.Fatalf("the controller accepted %d samples; want 0", got)
	}
	if got := c.Stats().Refused; got == 0 {
		t.Fatal("the controller did not count the refused frame")
	}
}

// TestAdaptiveControllerAcceptsTheAudioAgainAfterTheRecovery checks that the
// controller takes the audio again when the pipeline recovers.
func TestAdaptiveControllerAcceptsTheAudioAgainAfterTheRecovery(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	c.SetState(scheduler.StateOverloaded)
	audio := synth(block{dur: time.Second, speech: true})
	if _, err := feedAdaptiveErr(c, audio, frameSize, energySpeech(audio)); err == nil {
		t.Fatal("the controller accepted the audio in the overloaded state")
	}

	c.SetState(scheduler.StateNormal)
	segs := feedAdaptive(t, c, audio, frameSize, energySpeech(audio))
	if len(segs) != 0 {
		t.Fatalf("the controller handed out %d segments; want 0", len(segs))
	}
	if got := c.Stats().Accepted; got != int64(len(audio)) {
		t.Fatalf("the controller accepted %d samples; want %d", got, len(audio))
	}
}

// TestAdaptiveControllerBoundsTheBacklog checks that the controller refuses
// new audio when the backlog is full and that it never grows past the bound.
func TestAdaptiveControllerBoundsTheBacklog(t *testing.T) {
	cfg := adaptiveConfig()
	cfg.MaxBacklog = 700 * time.Millisecond
	c, err := NewAdaptiveController(cfg)
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}

	audio := synth(block{dur: 2 * time.Second, speech: true})
	_, err = feedAdaptiveErr(c, audio, frameSize, energySpeech(audio))
	if err == nil {
		t.Fatal("the controller accepted the audio although the backlog was full")
	}
	if got := speech.CodeOf(err); got != speech.CodeBackpressure {
		t.Fatalf("the error code = %s; want %s", got, speech.CodeBackpressure)
	}
	bound := cfg.MaxBacklog + time.Duration(frameSize)*time.Second/time.Duration(testRate)
	if got := c.Backlog(); got > bound {
		t.Fatalf("the backlog is %s; want at most %s", got, bound)
	}
	// The refused frame was not consumed.
	if got := c.Stats().Accepted; got == 0 {
		t.Fatal("the controller consumed the refused frame")
	}
}

// TestAdaptiveControllerKeepsTheBacklogBoundedByTheMaxSegment checks that
// the backlog of a long speech never exceeds the max segment.
func TestAdaptiveControllerKeepsTheBacklogBoundedByTheMaxSegment(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	audio := synth(block{dur: 40 * time.Second, speech: true})
	feedAdaptive(t, c, audio, frameSize, energySpeech(audio))
	if got := c.Backlog(); got > c.Stats().MaxBacklog {
		t.Fatalf("the backlog is %s; want at most %s", got, c.Stats().MaxBacklog)
	}
}

// TestAdaptiveControllerReportsTheBacklog checks that the controller reports
// the audio that waits for a segment.
func TestAdaptiveControllerReportsTheBacklog(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	if got := c.Backlog(); got != 0 {
		t.Fatalf("the backlog is %s; want 0", got)
	}

	audio := synth(block{dur: time.Second, speech: true})
	feedAdaptive(t, c, audio, frameSize, energySpeech(audio))
	if got := c.Backlog(); got <= 0 {
		t.Fatalf("the backlog is %s; want more than 0", got)
	}
	if got := c.Stats().Backlog; got != c.Backlog() {
		t.Fatalf("the backlog of the stats is %s; want %s", got, c.Backlog())
	}
}

// TestAdaptiveControllerFlushClosesThePendingSpeech checks that the flush of
// the controller closes the speech that is still pending.
func TestAdaptiveControllerFlushClosesThePendingSpeech(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	audio := synth(block{dur: time.Second, speech: true})
	feedAdaptive(t, c, audio, frameSize, energySpeech(audio))

	segs, err := c.Flush()
	if err != nil {
		t.Fatalf("Flush error = %v; want nil", err)
	}
	if len(segs) != 1 {
		t.Fatalf("the flush handed out %d segments; want 1", len(segs))
	}
	if _, err := c.Flush(); err != nil {
		t.Fatalf("the second Flush error = %v; want nil", err)
	}
}

// TestAdaptiveControllerResetClearsTheState checks that the reset of the
// controller clears the segmenter and the counters.
func TestAdaptiveControllerResetClearsTheState(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	c.SetState(scheduler.StateOverloaded)
	audio := synth(block{dur: time.Second, speech: true})
	if _, err := feedAdaptiveErr(c, audio, frameSize, energySpeech(audio)); err == nil {
		t.Fatal("the controller accepted the audio in the overloaded state")
	}

	c.Reset()
	if got := c.Stats().Refused; got != 0 {
		t.Fatalf("the controller refused %d frames after the reset; want 0", got)
	}
	if got := c.Stats().Accepted; got != 0 {
		t.Fatalf("the controller accepted %d samples after the reset; want 0", got)
	}
}

// TestAdaptiveControllerSwitchesThePlan checks that the controller follows
// the state of the scheduler.
func TestAdaptiveControllerSwitchesThePlan(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	if got := c.State(); got != scheduler.StateNormal {
		t.Fatalf("State = %v; want %v", got, scheduler.StateNormal)
	}
	plan := c.SetState(scheduler.StateDegraded)
	if plan.State != scheduler.StateDegraded {
		t.Fatalf("the plan is in the state %v; want %v", plan.State, scheduler.StateDegraded)
	}
	if got := c.State(); got != scheduler.StateDegraded {
		t.Fatalf("State = %v; want %v", got, scheduler.StateDegraded)
	}
	if got := c.Plan().Merge; !got {
		t.Fatal("the plan does not merge the pauses")
	}
}

// TestAdaptiveControllerKeepsTheSampleAccounting checks that the controller
// does not lose a sample.
func TestAdaptiveControllerKeepsTheSampleAccounting(t *testing.T) {
	c, err := NewAdaptiveController(adaptiveConfig())
	if err != nil {
		t.Fatalf("NewAdaptiveController error = %v; want nil", err)
	}
	c.SetState(scheduler.StateDegraded)
	audio := synth(
		block{dur: time.Second, speech: true},
		block{dur: 700 * time.Millisecond},
		block{dur: 500 * time.Millisecond, speech: true},
		block{dur: 300 * time.Millisecond},
	)
	feedAndFlush(t, c, audio)
	stats := c.Stats()
	buffered := int64(c.Backlog() * time.Duration(testRate) / time.Second)
	sum := stats.Emitted + stats.DroppedSilence + stats.DroppedShort + buffered
	if sum != stats.Accepted {
		t.Fatalf("sample conservation broken: accepted=%d emitted=%d silence=%d short=%d buffered=%d (sum=%d)",
			stats.Accepted, stats.Emitted, stats.DroppedSilence, stats.DroppedShort, buffered, sum)
	}
}
