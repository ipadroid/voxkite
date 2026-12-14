package segmenter

import (
	"context"
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
	"github.com/ipadroid/voxkite/providers/mock"
)

const (
	// testRate is the sample rate of the synthetic audio.
	testRate = 16000
	// frameSize is the number of samples of one VAD frame.
	frameSize = 160
	// speechAmp is the amplitude of the synthetic speech.
	speechAmp = 0.5
)

// block is a span of synthetic audio.
type block struct {
	dur    time.Duration
	speech bool
}

// testConfig returns the configuration used by most tests.
func testConfig() Config {
	return Config{
		SampleRate: testRate,
		MinSpeech:  250 * time.Millisecond,
		SilenceEnd: 600 * time.Millisecond,
		PreRoll:    400 * time.Millisecond,
		MaxSegment: 30 * time.Second,
	}
}

// synth builds the audio of the given blocks.
func synth(blocks ...block) []float32 {
	total := 0
	for _, b := range blocks {
		total += int(b.dur.Seconds() * testRate)
	}
	out := make([]float32, total)
	off := 0
	for _, b := range blocks {
		n := int(b.dur.Seconds() * testRate)
		for i := 0; i < n; i++ {
			if b.speech {
				out[off+i] = speechAmp
			}
		}
		off += n
	}
	return out
}

// samples converts a duration into a number of samples.
func samples(d time.Duration) int64 {
	return int64(d) * testRate / int64(time.Second)
}

// energySpeech reports speech for every frame whose energy is above the
// threshold of the mock VAD provider.
func energySpeech(audio []float32) func(off int, n int) bool {
	return func(off int, n int) bool {
		return rms(audio[off:off+n]) > 0.02
	}
}

// alwaysSpeech reports speech for every frame.
func alwaysSpeech(off int, n int) bool { return true }

// feedFrames feeds the audio to the segmenter in frames of frameSize samples
// and returns the segments handed out.
func feedFrames(t *testing.T, s *Segmenter, audio []float32, size int, speechOf func(off int, n int) bool) []Segment {
	t.Helper()
	return feedFrom(t, s, audio, size, speechOf, 0)
}

// feedFrom feeds the audio to the segmenter. The frames continue the stream
// at the given offset.
func feedFrom(t *testing.T, s *Segmenter, audio []float32, size int, speechOf func(off int, n int) bool, start int64) []Segment {
	t.Helper()
	var out []Segment
	stream := start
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
		segs, err := s.Process(frame, audio[off:end])
		if err != nil {
			t.Fatalf("Process at sample %d: %v", stream, err)
		}
		out = append(out, segs...)
		stream += int64(end - off)
	}
	return out
}

// rms returns the root mean square of the samples.
func rms(samples []float32) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, v := range samples {
		sum += float64(v) * float64(v)
	}
	return math.Sqrt(sum / float64(len(samples)))
}

// checkConservation asserts the sample accounting of the segmenter.
func checkConservation(t *testing.T, s *Segmenter) Stats {
	t.Helper()
	st := s.Stats()
	sum := st.Emitted + st.DroppedSilence + st.DroppedShort + st.Buffered
	if sum != st.Accepted {
		t.Fatalf("sample conservation broken: accepted=%d emitted=%d silence=%d short=%d buffered=%d (sum=%d)",
			st.Accepted, st.Emitted, st.DroppedSilence, st.DroppedShort, st.Buffered, sum)
	}
	return st
}

// checkIntervals asserts that the segments are ordered, disjoint and inside
// the accepted audio.
func checkIntervals(t *testing.T, segs []Segment, accepted int64) {
	t.Helper()
	prev := int64(-1)
	for i, seg := range segs {
		if seg.EndSample <= seg.StartSample {
			t.Fatalf("segment %d is empty: [%d,%d)", i, seg.StartSample, seg.EndSample)
		}
		if seg.StartSample < prev {
			t.Fatalf("segment %d starts at %d, before the previous end %d", i, seg.StartSample, prev)
		}
		if seg.StartSample < 0 || seg.EndSample > accepted {
			t.Fatalf("segment %d is outside [0,%d): [%d,%d)", i, accepted, seg.StartSample, seg.EndSample)
		}
		if int64(len(seg.Samples)) != seg.EndSample-seg.StartSample {
			t.Fatalf("segment %d holds %d samples but spans %d", i, len(seg.Samples), seg.EndSample-seg.StartSample)
		}
		prev = seg.EndSample
	}
}

func TestConfigValidate(t *testing.T) {
	base := testConfig()
	if err := base.Validate(); err != nil {
		t.Fatalf("valid configuration rejected: %v", err)
	}
	cases := map[string]func(c *Config){
		"sample rate zero":     func(c *Config) { c.SampleRate = 0 },
		"sample rate negative": func(c *Config) { c.SampleRate = -16000 },
		"min speech zero":      func(c *Config) { c.MinSpeech = 0 },
		"min speech negative":  func(c *Config) { c.MinSpeech = -time.Millisecond },
		"silence end zero":     func(c *Config) { c.SilenceEnd = 0 },
		"silence end negative": func(c *Config) { c.SilenceEnd = -time.Millisecond },
		"max segment zero":     func(c *Config) { c.MaxSegment = 0 },
		"max segment negative": func(c *Config) { c.MaxSegment = -time.Second },
		"pre roll negative":    func(c *Config) { c.PreRoll = -time.Millisecond },
		"pre roll too long":    func(c *Config) { c.PreRoll = c.MaxSegment + time.Millisecond },
		"cut search negative":  func(c *Config) { c.CutSearchWindow = -time.Second },
		"cut window negative":  func(c *Config) { c.CutWindow = -time.Second },
	}
	for name, mutate := range cases {
		cfg := base
		mutate(&cfg)
		err := cfg.Validate()
		if err == nil {
			t.Fatalf("%s: expected an error", name)
		}
		if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("%s: expected INVALID_ARGUMENT, got %v", name, err)
		}
	}
}

func TestConfigFromVAD(t *testing.T) {
	cfg := config.Default()
	derived := ConfigFromVAD(cfg.VAD, testRate, 512)
	if err := derived.Validate(); err != nil {
		t.Fatalf("derived configuration rejected: %v", err)
	}
	if derived.SampleRate != testRate {
		t.Fatalf("sample rate = %d, want %d", derived.SampleRate, testRate)
	}
	if derived.MinSpeech != cfg.VAD.MinSpeech.Std() {
		t.Fatalf("min speech = %s, want %s", derived.MinSpeech, cfg.VAD.MinSpeech.Std())
	}
	if derived.SilenceEnd != cfg.VAD.SilenceEnd.Std() {
		t.Fatalf("silence end = %s, want %s", derived.SilenceEnd, cfg.VAD.SilenceEnd.Std())
	}
	if derived.PreRoll != cfg.VAD.PreRoll.Std() {
		t.Fatalf("pre roll = %s, want %s", derived.PreRoll, cfg.VAD.PreRoll.Std())
	}
	if derived.MaxSegment != cfg.VAD.MaxSegment.Std() {
		t.Fatalf("max segment = %s, want %s", derived.MaxSegment, cfg.VAD.MaxSegment.Std())
	}
	// A non-positive window size makes the derived configuration unusable.
	broken := ConfigFromVAD(cfg.VAD, testRate, 0)
	if err := broken.Validate(); err == nil {
		t.Fatal("expected an invalid configuration for a non-positive window")
	} else if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("expected INVALID_ARGUMENT, got %v", err)
	}
	if _, err := New(broken); err == nil {
		t.Fatal("expected New to reject the broken configuration")
	}
}

func TestNewRejectsInvalidConfig(t *testing.T) {
	cfg := testConfig()
	cfg.SampleRate = 0
	if _, err := New(cfg); err == nil {
		t.Fatal("expected an error")
	} else if speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("expected INVALID_ARGUMENT, got %v", err)
	}
}

func TestPreRollStart(t *testing.T) {
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// The speech starts at sample 16000, the pre-roll is 400 ms.
	audio := synth(block{dur: time.Second}, block{dur: 2 * time.Second, speech: true}, block{dur: time.Second})
	segs := feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if len(segs) != 1 {
		t.Fatalf("got %d segments, want 1", len(segs))
	}
	seg := segs[0]
	if seg.StartSample != 9600 {
		t.Fatalf("start = %d, want 9600", seg.StartSample)
	}
	if seg.EndSample != 48000 {
		t.Fatalf("end = %d, want 48000", seg.EndSample)
	}
	if len(seg.Samples) != 38400 {
		t.Fatalf("segment holds %d samples, want 38400", len(seg.Samples))
	}
	for i, v := range seg.Samples {
		if v != audio[9600+i] {
			t.Fatalf("sample %d = %v, want %v", i, v, audio[9600+i])
		}
	}
	if seg.ID != 1 {
		t.Fatalf("id = %d, want 1", seg.ID)
	}
	if seg.ForcedCut {
		t.Fatal("the segment was not cut")
	}
	st := checkConservation(t, s)
	if st.Emitted != 38400 {
		t.Fatalf("emitted = %d, want 38400", st.Emitted)
	}
}

func TestPureSilenceProducesNoSegment(t *testing.T) {
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	audio := synth(block{dur: 10 * time.Second})
	segs := feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if len(segs) != 0 {
		t.Fatalf("got %d segments, want none", len(segs))
	}
	closed, err := s.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(closed) != 0 {
		t.Fatalf("Flush returned %d segments, want none", len(closed))
	}
	st := checkConservation(t, s)
	if st.DroppedSilence != st.Accepted {
		t.Fatalf("dropped silence = %d, want %d", st.DroppedSilence, st.Accepted)
	}
	if st.Emitted != 0 || st.Segments != 0 {
		t.Fatalf("emitted = %d in %d segments, want none", st.Emitted, st.Segments)
	}
	if st.Buffered != 0 {
		t.Fatalf("buffered = %d, want 0", st.Buffered)
	}
}

func TestShortWord(t *testing.T) {
	// A word shorter than MinSpeech followed by silence is dropped.
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	audio := synth(block{dur: 100 * time.Millisecond, speech: true}, block{dur: time.Second})
	segs := feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if len(segs) != 0 {
		t.Fatalf("got %d segments, want none", len(segs))
	}
	closed, err := s.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(closed) != 0 {
		t.Fatalf("Flush returned %d segments, want none", len(closed))
	}
	st := checkConservation(t, s)
	if st.DroppedSilence != st.Accepted {
		t.Fatalf("dropped silence = %d, want %d", st.DroppedSilence, st.Accepted)
	}

	// The same word flushed instead of followed by silence is kept.
	other, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	short := synth(block{dur: 100 * time.Millisecond, speech: true})
	segs = feedFrames(t, other, short, frameSize, energySpeech(short))
	if len(segs) != 0 {
		t.Fatalf("got %d segments before the flush, want none", len(segs))
	}
	closed, err = other.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(closed) != 1 {
		t.Fatalf("Flush returned %d segments, want 1", len(closed))
	}
	if closed[0].EndSample-closed[0].StartSample != 1600 {
		t.Fatalf("segment spans %d samples, want 1600", closed[0].EndSample-closed[0].StartSample)
	}
	checkConservation(t, other)
}

func TestSilenceEndBoundary(t *testing.T) {
	// A pause shorter than SilenceEnd keeps the speech in one segment.
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	audio := synth(
		block{dur: time.Second, speech: true},
		block{dur: 590 * time.Millisecond},
		block{dur: time.Second, speech: true},
		block{dur: time.Second},
	)
	segs := feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if len(segs) != 1 {
		t.Fatalf("got %d segments, want 1", len(segs))
	}
	if segs[0].StartSample != 0 || segs[0].EndSample != 41440 {
		t.Fatalf("segment = [%d,%d), want [0,41440)", segs[0].StartSample, segs[0].EndSample)
	}
	checkConservation(t, s)

	// A pause longer than SilenceEnd closes the segment.
	other, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	audio = synth(
		block{dur: time.Second, speech: true},
		block{dur: 610 * time.Millisecond},
		block{dur: time.Second, speech: true},
		block{dur: time.Second},
	)
	segs = feedFrames(t, other, audio, frameSize, energySpeech(audio))
	if len(segs) != 2 {
		t.Fatalf("got %d segments, want 2", len(segs))
	}
	if segs[0].StartSample != 0 || segs[0].EndSample != 16000 {
		t.Fatalf("first segment = [%d,%d), want [0,16000)", segs[0].StartSample, segs[0].EndSample)
	}
	if segs[1].StartSample != 19360 || segs[1].EndSample != 41760 {
		t.Fatalf("second segment = [%d,%d), want [19360,41760)", segs[1].StartSample, segs[1].EndSample)
	}
	checkIntervals(t, segs, other.Stats().Accepted)
	checkConservation(t, other)
}

func TestForcedCutAtMaxSegment(t *testing.T) {
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// 65 seconds of continuous speech with a maximum segment of 30 seconds.
	audio := synth(block{dur: 65 * time.Second, speech: true}, block{dur: time.Second})
	segs := feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if len(segs) != 3 {
		t.Fatalf("got %d segments, want 3", len(segs))
	}
	maxSamples := samples(30 * time.Second)
	for i, seg := range segs {
		if seg.EndSample-seg.StartSample > maxSamples {
			t.Fatalf("segment %d spans %d samples, more than %d", i, seg.EndSample-seg.StartSample, maxSamples)
		}
	}
	if !segs[0].ForcedCut || !segs[1].ForcedCut {
		t.Fatalf("the first two segments must be forced cuts: %v %v", segs[0].ForcedCut, segs[1].ForcedCut)
	}
	if segs[2].ForcedCut {
		t.Fatal("the last segment must not be a forced cut")
	}
	// The segments cover the speech without a gap.
	if segs[0].StartSample != 0 {
		t.Fatalf("first segment starts at %d, want 0", segs[0].StartSample)
	}
	if segs[1].StartSample != segs[0].EndSample || segs[2].StartSample != segs[1].EndSample {
		t.Fatalf("the segments are not contiguous: %v", segs)
	}
	if segs[2].EndSample != samples(65*time.Second) {
		t.Fatalf("last segment ends at %d, want %d", segs[2].EndSample, samples(65*time.Second))
	}
	closed, err := s.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(closed) != 0 {
		t.Fatalf("Flush returned %d segments, want none", len(closed))
	}
	st := checkConservation(t, s)
	if st.Emitted != samples(65*time.Second) {
		t.Fatalf("emitted = %d, want %d", st.Emitted, samples(65*time.Second))
	}
	if st.Segments != 3 {
		t.Fatalf("segments = %d, want 3", st.Segments)
	}
	checkIntervals(t, segs, st.Accepted)
}

func TestForcedCutPrefersLowEnergy(t *testing.T) {
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// A dip of 300 ms at low energy inside the first segment.
	audio := synth(block{dur: 65 * time.Second, speech: true})
	gapStart := samples(29 * time.Second)
	gapEnd := gapStart + samples(300*time.Millisecond)
	for i := gapStart; i < gapEnd; i++ {
		audio[i] = 0.001
	}
	segs := feedFrames(t, s, audio, frameSize, alwaysSpeech)
	if len(segs) < 2 {
		t.Fatalf("got %d segments, want at least 2", len(segs))
	}
	cut := segs[0].EndSample
	if cut < gapStart || cut > gapEnd {
		t.Fatalf("the cut at %d is outside the dip [%d,%d]", cut, gapStart, gapEnd)
	}
	window := int64(samples(20 * time.Millisecond))
	cutRMS := rms(audio[cut-window : cut])
	segRMS := rms(segs[0].Samples)
	if cutRMS > 0.1*segRMS {
		t.Fatalf("the energy at the cut is %g, want far below the segment energy %g", cutRMS, segRMS)
	}
	checkConservation(t, s)
}

func TestRandomFramesPreserveSamples(t *testing.T) {
	cfg := Config{
		SampleRate:      testRate,
		MinSpeech:       100 * time.Millisecond,
		SilenceEnd:      200 * time.Millisecond,
		PreRoll:         150 * time.Millisecond,
		MaxSegment:      time.Second,
		CutSearchWindow: 200 * time.Millisecond,
		CutWindow:       20 * time.Millisecond,
	}
	maxSamples := samples(time.Second)
	rng := rand.New(rand.NewSource(20261205))
	for round := 0; round < 200; round++ {
		s, err := New(cfg)
		if err != nil {
			t.Fatalf("round %d: New: %v", round, err)
		}
		var blocks []block
		for i := 0; i < 6; i++ {
			dur := time.Duration(50+rng.Intn(450)) * time.Millisecond
			blocks = append(blocks, block{dur: dur, speech: rng.Intn(2) == 0})
		}
		audio := synth(blocks...)
		var segs []Segment
		for off := 0; off < len(audio); {
			size := 1 + rng.Intn(2048)
			end := off + size
			if end > len(audio) {
				end = len(audio)
			}
			frame := speech.VADFrame{
				StartSample: int64(off),
				NumSamples:  end - off,
				Speech:      energySpeech(audio)(off, end-off),
			}
			out, err := s.Process(frame, audio[off:end])
			if err != nil {
				t.Fatalf("round %d: Process: %v", round, err)
			}
			segs = append(segs, out...)
			off = end
		}
		closed, err := s.Flush()
		if err != nil {
			t.Fatalf("round %d: Flush: %v", round, err)
		}
		segs = append(segs, closed...)
		st := checkConservation(t, s)
		if st.Buffered > maxSamples {
			t.Fatalf("round %d: buffered = %d, want at most %d", round, st.Buffered, maxSamples)
		}
		checkIntervals(t, segs, st.Accepted)
		for i, seg := range segs {
			if seg.EndSample-seg.StartSample > maxSamples {
				t.Fatalf("round %d: segment %d spans %d samples, more than %d", round, i, seg.EndSample-seg.StartSample, maxSamples)
			}
			if seg.ID != i+1 {
				t.Fatalf("round %d: segment %d has the id %d", round, i, seg.ID)
			}
		}
	}
}

func TestStateTransitions(t *testing.T) {
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// The layout of the audio: 100 ms of silence, one second of speech,
	// one second of silence, one second of speech and two seconds of
	// silence. One frame holds 10 ms.
	steps := []struct {
		frames int
		speech bool
		want   State
	}{
		{frames: 10, speech: false, want: StateIdle},
		{frames: 24, speech: true, want: StateCandidate},
		{frames: 76, speech: true, want: StateSpeech},
		{frames: 59, speech: false, want: StateTail},
		{frames: 41, speech: false, want: StateIdle},
		{frames: 24, speech: true, want: StateCandidate},
		{frames: 76, speech: true, want: StateSpeech},
		{frames: 59, speech: false, want: StateTail},
		{frames: 141, speech: false, want: StateIdle},
	}
	var audio []float32
	for _, step := range steps {
		dur := time.Duration(step.frames*frameSize) * time.Second / testRate
		audio = append(audio, synth(block{dur: dur, speech: step.speech})...)
	}
	off := 0
	for _, step := range steps {
		for i := 0; i < step.frames; i++ {
			frame := speech.VADFrame{
				StartSample: int64(off),
				NumSamples:  frameSize,
				Speech:      step.speech,
			}
			if _, err := s.Process(frame, audio[off:off+frameSize]); err != nil {
				t.Fatalf("Process at %d: %v", off, err)
			}
			if s.State() != step.want {
				t.Fatalf("frame at sample %d: state = %s, want %s", off, s.State(), step.want)
			}
			off += frameSize
		}
	}
	if _, err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if s.State() != StateFinished {
		t.Fatalf("state = %s, want FINISHED", s.State())
	}
}

func TestProcessRejectsInvalidInput(t *testing.T) {
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	audio := synth(block{dur: time.Second, speech: true})
	if _, err := s.Process(speech.VADFrame{StartSample: 0, NumSamples: 160, Speech: true}, audio[:160]); err != nil {
		t.Fatalf("Process: %v", err)
	}
	before := s.Stats()
	if s.State() != StateCandidate {
		t.Fatalf("state = %s, want CANDIDATE", s.State())
	}

	cases := []struct {
		name  string
		frame speech.VADFrame
		data  []float32
	}{
		{
			name:  "no samples",
			frame: speech.VADFrame{StartSample: 160, NumSamples: 0},
			data:  nil,
		},
		{
			name:  "length mismatch",
			frame: speech.VADFrame{StartSample: 160, NumSamples: 160},
			data:  audio[:100],
		},
		{
			name:  "gap",
			frame: speech.VADFrame{StartSample: 320, NumSamples: 160},
			data:  audio[160:320],
		},
	}
	for _, tc := range cases {
		if _, err := s.Process(tc.frame, tc.data); err == nil {
			t.Fatalf("%s: expected an error", tc.name)
		} else if speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("%s: expected INVALID_ARGUMENT, got %v", tc.name, err)
		}
		if got := s.Stats(); got != before {
			t.Fatalf("%s: the counters changed: %+v, want %+v", tc.name, got, before)
		}
		if s.State() != StateCandidate {
			t.Fatalf("%s: the state changed to %s", tc.name, s.State())
		}
	}

	if _, err := s.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if _, err := s.Process(speech.VADFrame{StartSample: 160, NumSamples: 160}, audio[160:320]); err == nil {
		t.Fatal("expected an error after the flush")
	} else if speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("expected CANCELED, got %v", err)
	}
}

func TestOnSpeechCallbacks(t *testing.T) {
	type call struct {
		started bool
		sample  int64
	}
	var calls []call
	cfg := testConfig()
	cfg.OnSpeech = func(started bool, sample int64) {
		calls = append(calls, call{started: started, sample: sample})
	}
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	audio := synth(block{dur: time.Second, speech: true}, block{dur: time.Second})
	feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if len(calls) != 2 {
		t.Fatalf("got %d callbacks, want 2: %+v", len(calls), calls)
	}
	if !calls[0].started || calls[0].sample != 0 {
		t.Fatalf("the confirmation callback is %+v, want {true 0}", calls[0])
	}
	if calls[1].started || calls[1].sample != 16000 {
		t.Fatalf("the end callback is %+v, want {false 16000}", calls[1])
	}

	// A candidate that never reaches MinSpeech calls neither callback.
	var short []call
	shortCfg := testConfig()
	shortCfg.OnSpeech = func(started bool, sample int64) {
		short = append(short, call{started: started, sample: sample})
	}
	other, err := New(shortCfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	word := synth(block{dur: 100 * time.Millisecond, speech: true}, block{dur: time.Second})
	feedFrames(t, other, word, frameSize, energySpeech(word))
	if _, err := other.Flush(); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(short) != 0 {
		t.Fatalf("got %d callbacks for a short candidate, want none: %+v", len(short), short)
	}
}

func TestReset(t *testing.T) {
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	audio := synth(block{dur: time.Second, speech: true}, block{dur: time.Second})
	feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if s.Stats().Accepted == 0 {
		t.Fatal("no sample was accepted")
	}
	s.Reset()
	st := s.Stats()
	if st.Accepted != 0 || st.Emitted != 0 || st.DroppedSilence != 0 || st.DroppedShort != 0 || st.Buffered != 0 || st.Segments != 0 {
		t.Fatalf("the counters were not cleared: %+v", st)
	}
	if s.State() != StateIdle {
		t.Fatalf("state = %s, want IDLE", s.State())
	}
	segs := feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if len(segs) != 1 {
		t.Fatalf("got %d segments after the reset, want 1", len(segs))
	}
	if segs[0].ID != 1 {
		t.Fatalf("id = %d, want 1", segs[0].ID)
	}
	checkConservation(t, s)
}

func TestSegmentSamplesAreOwned(t *testing.T) {
	s, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	audio := synth(block{dur: time.Second, speech: true}, block{dur: time.Second})
	segs := feedFrames(t, s, audio, frameSize, energySpeech(audio))
	if len(segs) != 1 {
		t.Fatalf("got %d segments, want 1", len(segs))
	}
	for i := range segs[0].Samples {
		segs[0].Samples[i] = 42
	}
	more := synth(block{dur: time.Second, speech: true})
	feedFrom(t, s, more, frameSize, energySpeech(more), int64(len(audio)))
	next, err := s.Flush()
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if len(next) != 1 {
		t.Fatalf("got %d segments, want 1", len(next))
	}
	for i, v := range next[0].Samples {
		if v == 42 {
			t.Fatalf("sample %d of the second segment was reused", i)
		}
	}
	checkConservation(t, s)
}

func TestBufferedBounds(t *testing.T) {
	cfg := testConfig()
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// An idle segmenter keeps only the pre-roll.
	silence := synth(block{dur: 5 * time.Second})
	feedFrames(t, s, silence, frameSize, energySpeech(silence))
	if s.State() != StateIdle {
		t.Fatalf("state = %s, want IDLE", s.State())
	}
	if got := s.Stats().Buffered; got != samples(cfg.PreRoll) {
		t.Fatalf("buffered = %d, want %d", got, samples(cfg.PreRoll))
	}
	// The buffer never holds more than the maximum segment.
	maxSamples := samples(cfg.MaxSegment)
	audio := synth(block{dur: 65 * time.Second, speech: true})
	for off := len(silence); off < len(audio); off += frameSize {
		end := off + frameSize
		if end > len(audio) {
			end = len(audio)
		}
		frame := speech.VADFrame{StartSample: int64(off), NumSamples: end - off, Speech: true}
		if _, err := s.Process(frame, audio[off:end]); err != nil {
			t.Fatalf("Process at %d: %v", off, err)
		}
		if got := s.Stats().Buffered; got > maxSamples {
			t.Fatalf("buffered = %d at sample %d, want at most %d", got, off, maxSamples)
		}
	}
}

func TestMockProvidersAgree(t *testing.T) {
	audio := synth(
		block{dur: 3 * time.Second, speech: true},
		block{dur: 2 * time.Second},
		block{dur: 3 * time.Second, speech: true},
		block{dur: 2 * time.Second},
	)
	modes := []mock.VADMode{mock.VADFrameProbability, mock.VADSpeechDetection}
	var reference []string
	for _, mode := range modes {
		provider := mock.NewVADProvider(mock.VADOptions{Mode: mode, WindowSamples: 512, SampleRate: testRate})
		model, err := provider.Load(context.Background(), speech.ModelSpec{ID: "mock-vad", Path: "mock"})
		if err != nil {
			t.Fatalf("mode %d: Load: %v", mode, err)
		}
		session, err := model.NewSession(context.Background(), vad.VADConfig{
			EnterThreshold: 0.5,
			ExitThreshold:  0.35,
			MinSpeech:      250 * time.Millisecond,
			SilenceEnd:     600 * time.Millisecond,
			PreRoll:        400 * time.Millisecond,
			MaxSegment:     30 * time.Second,
		})
		if err != nil {
			t.Fatalf("mode %d: NewSession: %v", mode, err)
		}
		frames, err := session.Process(context.Background(), audio)
		if err != nil {
			t.Fatalf("mode %d: Process: %v", mode, err)
		}
		if err := session.Close(); err != nil {
			t.Fatalf("mode %d: Close: %v", mode, err)
		}
		if err := model.Close(); err != nil {
			t.Fatalf("mode %d: Close model: %v", mode, err)
		}

		s, err := New(testConfig())
		if err != nil {
			t.Fatalf("mode %d: New: %v", mode, err)
		}
		var segs []Segment
		for _, frame := range frames {
			start := int(frame.StartSample)
			end := start + frame.NumSamples
			out, err := s.Process(frame, audio[start:end])
			if err != nil {
				t.Fatalf("mode %d: Process: %v", mode, err)
			}
			segs = append(segs, out...)
		}
		if len(segs) != 2 {
			t.Fatalf("mode %d: got %d segments, want 2", mode, len(segs))
		}
		var got []string
		for _, seg := range segs {
			got = append(got, fmt.Sprintf("%d:%d", seg.StartSample, seg.EndSample))
		}
		if reference == nil {
			reference = got
			continue
		}
		if len(got) != len(reference) {
			t.Fatalf("mode %d: got %v, want %v", mode, got, reference)
		}
		for i := range got {
			if got[i] != reference[i] {
				t.Fatalf("mode %d: got %v, want %v", mode, got, reference)
			}
		}
	}
}
