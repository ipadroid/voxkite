package segmenter

import (
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestAdmittedSafety(t *testing.T) {
	cfg := adaptiveConfig()
	cfg.Base.PreRoll = cfg.Base.MaxSegment
	c, err := NewAdaptiveController(cfg)
	if err != nil {
		t.Fatal(err)
	}
	n := int(samplesFor(cfg.Base.MaxSegment, cfg.Base.SampleRate))
	frame := speech.VADFrame{NumSamples: n}
	if _, err = c.ProcessAdmitted(frame, make([]float32, n)); err != nil {
		t.Fatal(err)
	}
	frame.StartSample = int64(n)
	frame.NumSamples = 1
	if _, err = c.Process(frame, []float32{1}); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("ordinary process: %v", err)
	}
	if _, err = c.ProcessAdmitted(frame, []float32{1}); err != nil {
		t.Fatalf("admitted at bound: %v", err)
	}
	before := c.Stats().Accepted
	for _, state := range []scheduler.AdaptiveState{scheduler.StateOverloaded, scheduler.AdaptiveState(99)} {
		c.SetState(state)
		_, err = c.ProcessAdmitted(speech.VADFrame{StartSample: int64(n + 1), NumSamples: 1}, []float32{1})
		if speech.CodeOf(err) != speech.CodeInvalidArgument || speech.Retryable(err) || c.Stats().Accepted != before {
			t.Fatalf("state %s: %v", state, err)
		}
	}
	cfg.MaxBacklog = cfg.Base.SilenceEnd + time.Millisecond
	c, err = NewAdaptiveController(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.Process(speech.VADFrame{NumSamples: 1}, []float32{1}); err != nil {
		t.Fatal(err)
	}
	_, err = c.ProcessAdmitted(speech.VADFrame{StartSample: 1, NumSamples: 1}, []float32{1})
	if speech.CodeOf(err) != speech.CodeInvalidArgument || speech.Retryable(err) || c.Stats().Accepted != 1 {
		t.Fatalf("tight bound: %v", err)
	}
}
