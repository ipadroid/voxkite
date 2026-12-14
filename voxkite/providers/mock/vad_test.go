package mock

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

// loadVAD loads a mock model and returns the concrete type so that the call
// counters can be asserted.
func loadVAD(t *testing.T, p *VADProvider) *VADModel {
	t.Helper()
	m, err := p.Load(context.Background(), speech.ModelSpec{ID: "mock", Path: "/models/mock"})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	concrete, ok := m.(*VADModel)
	if !ok {
		t.Fatalf("Load() returned %T, want *VADModel", m)
	}
	return concrete
}

// newSession creates a session of a freshly loaded model.
func newSession(t *testing.T, p *VADProvider, cfg vad.VADConfig) *VADSession {
	t.Helper()
	m := loadVAD(t, p)
	s, err := m.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	concrete, ok := s.(*VADSession)
	if !ok {
		t.Fatalf("NewSession() returned %T, want *VADSession", s)
	}
	return concrete
}

func constantSamples(n int, value float32) []float32 {
	out := make([]float32, n)
	for i := range out {
		out[i] = value
	}
	return out
}

// alternatingSpeechFunc returns a SpeechFunc that reports speech on even
// windows and silence on odd windows, so every two windows close a segment
// pair. (Script clamps to its last entry and cannot alternate.)
func alternatingSpeechFunc() func(window []float32) (bool, float32) {
	var window int
	return func([]float32) (bool, float32) {
		defer func() { window++ }()
		if window%2 == 0 {
			return true, 1.0
		}
		return false, 0.0
	}
}

func TestVADProviderCapabilitiesPerMode(t *testing.T) {
	cases := []struct {
		mode                    VADMode
		frameProbability        bool
		speechDetection         bool
		nativeSegmentation      bool
		wantWindow, wantRate    int
		wantConfigurableExitThr bool
	}{
		{mode: VADFrameProbability, frameProbability: true, speechDetection: true, wantWindow: 512, wantRate: 16000},
		{mode: VADSpeechDetection, speechDetection: true, wantWindow: 512, wantRate: 16000},
		{mode: VADNative, nativeSegmentation: true, wantWindow: 512, wantRate: 16000},
	}
	for _, tc := range cases {
		p := NewVADProvider(VADOptions{Mode: tc.mode})
		caps := p.Capabilities()
		if caps.FrameProbability != tc.frameProbability {
			t.Errorf("mode %d: FrameProbability = %v, want %v", tc.mode, caps.FrameProbability, tc.frameProbability)
		}
		if caps.SpeechDetection != tc.speechDetection {
			t.Errorf("mode %d: SpeechDetection = %v, want %v", tc.mode, caps.SpeechDetection, tc.speechDetection)
		}
		if caps.NativeSegmentation != tc.nativeSegmentation {
			t.Errorf("mode %d: NativeSegmentation = %v, want %v", tc.mode, caps.NativeSegmentation, tc.nativeSegmentation)
		}
		if caps.WindowSamples != tc.wantWindow {
			t.Errorf("mode %d: WindowSamples = %d, want %d", tc.mode, caps.WindowSamples, tc.wantWindow)
		}
		if caps.SampleRate != tc.wantRate {
			t.Errorf("mode %d: SampleRate = %d, want %d", tc.mode, caps.SampleRate, tc.wantRate)
		}
		if caps.ConfigurableExitThreshold != tc.wantConfigurableExitThr {
			t.Errorf("mode %d: ConfigurableExitThreshold = %v, want %v", tc.mode, caps.ConfigurableExitThreshold, tc.wantConfigurableExitThr)
		}
	}
}

func TestVADProviderCustomWindowAndRate(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, WindowSamples: 256, SampleRate: 8000, ConfigurableExitThreshold: true})
	caps := p.Capabilities()
	if caps.WindowSamples != 256 || caps.SampleRate != 8000 {
		t.Errorf("capabilities window/rate = %d/%d, want 256/8000", caps.WindowSamples, caps.SampleRate)
	}
	if !caps.ConfigurableExitThreshold {
		t.Error("ConfigurableExitThreshold = false, want true")
	}
}

func TestVADProviderLoadRequiresPath(t *testing.T) {
	p := NewVADProvider(VADOptions{})
	_, err := p.Load(context.Background(), speech.ModelSpec{ID: "mock"})
	if !errors.Is(err, speech.ErrModelNotFound) {
		t.Fatalf("Load() error = %v, want ErrModelNotFound", err)
	}
	if got := p.LoadCalls(); got != 1 {
		t.Errorf("LoadCalls() = %d, want 1", got)
	}
}

func TestVADModelNewSessionCounts(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability})
	m := loadVAD(t, p)
	if got := m.NewSessionCalls(); got != 0 {
		t.Fatalf("NewSessionCalls() = %d, want 0", got)
	}
	if _, err := m.NewSession(context.Background(), vad.VADConfig{}); err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	if got := m.NewSessionCalls(); got != 1 {
		t.Errorf("NewSessionCalls() = %d, want 1", got)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close() error = %v", err)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
}

func TestVADProcessWindowsAndOffsets(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, WindowSamples: 4, SampleRate: 16000})
	s := newSession(t, p, vad.VADConfig{})

	frames, err := s.Process(context.Background(), constantSamples(6, 0.5))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process() returned %d frames, want 1", len(frames))
	}
	if frames[0].StartSample != 0 {
		t.Errorf("StartSample = %d, want 0", frames[0].StartSample)
	}
	if frames[0].NumSamples != 4 {
		t.Errorf("NumSamples = %d, want 4", frames[0].NumSamples)
	}
	if frames[0].Probability == nil {
		t.Error("Probability = nil, want a probability in frame probability mode")
	}
	if !frames[0].Speech {
		t.Error("Speech = false, want true for a loud window")
	}

	// The tail of the first call is prepended to the next call, so the second
	// window starts at sample 4.
	frames, err = s.Process(context.Background(), constantSamples(2, 0.5))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process() returned %d frames, want 1", len(frames))
	}
	if frames[0].StartSample != 4 {
		t.Errorf("StartSample = %d, want 4", frames[0].StartSample)
	}
}

func TestVADProcessKeepsPartialWindow(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, WindowSamples: 4, SampleRate: 16000})
	s := newSession(t, p, vad.VADConfig{})
	frames, err := s.Process(context.Background(), constantSamples(3, 0.5))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 0 {
		t.Fatalf("Process() returned %d frames, want 0", len(frames))
	}
	frames, err = s.Process(context.Background(), constantSamples(1, 0.5))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process() returned %d frames, want 1", len(frames))
	}
	if frames[0].StartSample != 0 {
		t.Errorf("StartSample = %d, want 0", frames[0].StartSample)
	}
}

func TestVADSpeechDetectionModeHasNoProbability(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADSpeechDetection, WindowSamples: 4, SampleRate: 16000})
	s := newSession(t, p, vad.VADConfig{})
	frames, err := s.Process(context.Background(), constantSamples(4, 0.5))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process() returned %d frames, want 1", len(frames))
	}
	if frames[0].Probability != nil {
		t.Errorf("Probability = %v, want nil in speech detection mode", *frames[0].Probability)
	}
	if !frames[0].Speech {
		t.Error("Speech = false, want true for a loud window")
	}
}

func TestVADProcessScriptDrivesSpeech(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADSpeechDetection, WindowSamples: 4, SampleRate: 16000, Script: []bool{true, false}})
	s := newSession(t, p, vad.VADConfig{})
	frames, err := s.Process(context.Background(), constantSamples(8, 0.0))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("Process() returned %d frames, want 2", len(frames))
	}
	if !frames[0].Speech {
		t.Error("first frame Speech = false, want true")
	}
	if frames[1].Speech {
		t.Error("second frame Speech = true, want false")
	}
}

func TestVADProcessScriptRepeatsLastValue(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADSpeechDetection, WindowSamples: 4, SampleRate: 16000, Script: []bool{true}})
	s := newSession(t, p, vad.VADConfig{})
	frames, err := s.Process(context.Background(), constantSamples(12, 0.0))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("Process() returned %d frames, want 3", len(frames))
	}
	for i, f := range frames {
		if !f.Speech {
			t.Errorf("frame %d Speech = false, want true (script repeats)", i)
		}
	}
}

func TestVADProcessEnterAndExitThresholds(t *testing.T) {
	probs := []float32{0.95, 0.5, 0.05}
	i := 0
	p := NewVADProvider(VADOptions{
		Mode:           VADFrameProbability,
		WindowSamples:  4,
		SampleRate:     16000,
		EnterThreshold: 0.9,
		ExitThreshold:  0.1,
		SpeechFunc: func(window []float32) (bool, float32) {
			prob := probs[i]
			if i < len(probs)-1 {
				i++
			}
			return prob >= 0.5, prob
		},
	})
	s := newSession(t, p, vad.VADConfig{})
	frames, err := s.Process(context.Background(), constantSamples(12, 0.0))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 3 {
		t.Fatalf("Process() returned %d frames, want 3", len(frames))
	}
	want := []bool{true, true, false}
	for idx, f := range frames {
		if f.Speech != want[idx] {
			t.Errorf("frame %d Speech = %v, want %v", idx, f.Speech, want[idx])
		}
	}
}

func TestVADProcessUsesSessionThresholds(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, WindowSamples: 4, SampleRate: 16000})
	s := newSession(t, p, vad.VADConfig{EnterThreshold: 0.9, ExitThreshold: 0.1})
	frames, err := s.Process(context.Background(), constantSamples(4, 0.05))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process() returned %d frames, want 1", len(frames))
	}
	// RMS 0.05 -> probability 0.5, which is below the session enter
	// threshold of 0.9 and above the provider default of 0.5.
	if frames[0].Speech {
		t.Error("Speech = true, want false (the session enter threshold applies)")
	}
}

func TestVADProcessError(t *testing.T) {
	boom := speech.NewError(speech.CodeInternal, "process failed")
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, ProcessError: boom})
	s := newSession(t, p, vad.VADConfig{})
	if _, err := s.Process(context.Background(), constantSamples(4, 0.5)); !errors.Is(err, boom) {
		t.Fatalf("Process() error = %v, want %v", err, boom)
	}
}

func TestVADUnsupportedMethods(t *testing.T) {
	custom := newSession(t, NewVADProvider(VADOptions{Mode: VADFrameProbability}), vad.VADConfig{})
	if err := custom.Feed(context.Background(), constantSamples(4, 0.5)); !errors.Is(err, speech.ErrUnsupported) {
		t.Errorf("Feed() error = %v, want ErrUnsupported", err)
	}
	if err := custom.Flush(context.Background()); !errors.Is(err, speech.ErrUnsupported) {
		t.Errorf("Flush() error = %v, want ErrUnsupported", err)
	}
	if _, err := custom.NextSegment(context.Background()); !errors.Is(err, speech.ErrUnsupported) {
		t.Errorf("NextSegment() error = %v, want ErrUnsupported", err)
	}

	native := newSession(t, NewVADProvider(VADOptions{Mode: VADNative}), vad.VADConfig{})
	if _, err := native.Process(context.Background(), constantSamples(4, 0.5)); !errors.Is(err, speech.ErrUnsupported) {
		t.Errorf("Process() error = %v, want ErrUnsupported", err)
	}
}

func TestVADNativeSegmentDerivation(t *testing.T) {
	// Two speech windows, then silence. The silence closes the speech segment.
	p := NewVADProvider(VADOptions{
		Mode:          VADNative,
		WindowSamples: 4,
		SampleRate:    16000,
		Script:        []bool{true, true, false, false, false, false, false, false},
	})
	s := newSession(t, p, vad.VADConfig{})
	ctx := context.Background()
	if err := s.Feed(ctx, constantSamples(32, 0.5)); err != nil {
		t.Fatalf("Feed() error = %v", err)
	}
	seg, err := s.NextSegment(ctx)
	if err != nil {
		t.Fatalf("NextSegment() error = %v", err)
	}
	want := speech.VADSegment{StartSample: 0, EndSample: 8, Speech: true}
	if seg != want {
		t.Errorf("NextSegment() = %+v, want %+v", seg, want)
	}
	if _, err := s.NextSegment(ctx); !errors.Is(err, vad.ErrNoSegment) {
		t.Errorf("NextSegment() error = %v, want ErrNoSegment", err)
	}
	if err := s.Flush(ctx); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	seg, err = s.NextSegment(ctx)
	if err != nil {
		t.Fatalf("NextSegment() error = %v", err)
	}
	want = speech.VADSegment{StartSample: 8, EndSample: 32, Speech: false}
	if seg != want {
		t.Errorf("NextSegment() = %+v, want %+v", seg, want)
	}
	if _, err := s.NextSegment(ctx); !errors.Is(err, io.EOF) {
		t.Errorf("NextSegment() error = %v, want io.EOF", err)
	}
}

func TestVADNativeSilenceEndDelaysClosure(t *testing.T) {
	// The silence run is shorter than SilenceEnd, so the speech segment
	// swallows it and merges with the next speech run.
	p := NewVADProvider(VADOptions{
		Mode:          VADNative,
		WindowSamples: 4,
		SampleRate:    16000,
		Script:        []bool{true, true, false, false, false, true, true},
	})
	// 16 samples at 16 kHz is 1 ms; a window holds 4 samples (0.25 ms).
	s := newSession(t, p, vad.VADConfig{SilenceEnd: time.Millisecond})
	ctx := context.Background()
	if err := s.Feed(ctx, constantSamples(28, 0.5)); err != nil {
		t.Fatalf("Feed() error = %v", err)
	}
	if err := s.Flush(ctx); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	seg, err := s.NextSegment(ctx)
	if err != nil {
		t.Fatalf("NextSegment() error = %v", err)
	}
	want := speech.VADSegment{StartSample: 0, EndSample: 28, Speech: true}
	if seg != want {
		t.Errorf("NextSegment() = %+v, want %+v", seg, want)
	}
	if _, err := s.NextSegment(ctx); !errors.Is(err, io.EOF) {
		t.Errorf("NextSegment() error = %v, want io.EOF", err)
	}
}

func TestVADNativeSilenceEndClosesSegment(t *testing.T) {
	// The silence run reaches SilenceEnd and closes the speech segment.
	p := NewVADProvider(VADOptions{
		Mode:          VADNative,
		WindowSamples: 4,
		SampleRate:    16000,
		Script:        []bool{true, true, false, false, false, false, false, false},
	})
	s := newSession(t, p, vad.VADConfig{SilenceEnd: time.Millisecond})
	ctx := context.Background()
	if err := s.Feed(ctx, constantSamples(32, 0.5)); err != nil {
		t.Fatalf("Feed() error = %v", err)
	}
	seg, err := s.NextSegment(ctx)
	if err != nil {
		t.Fatalf("NextSegment() error = %v", err)
	}
	want := speech.VADSegment{StartSample: 0, EndSample: 8, Speech: true}
	if seg != want {
		t.Errorf("NextSegment() = %+v, want %+v", seg, want)
	}
}

func TestVADNativeSegmentsScript(t *testing.T) {
	script := []speech.VADSegment{
		{StartSample: 0, EndSample: 100, Speech: true},
		{StartSample: 100, EndSample: 200, Speech: false},
	}
	p := NewVADProvider(VADOptions{Mode: VADNative, WindowSamples: 4, SampleRate: 16000, SegmentsScript: script})
	s := newSession(t, p, vad.VADConfig{})
	ctx := context.Background()
	for _, want := range script {
		seg, err := s.NextSegment(ctx)
		if err != nil {
			t.Fatalf("NextSegment() error = %v", err)
		}
		if seg != want {
			t.Errorf("NextSegment() = %+v, want %+v", seg, want)
		}
	}
	if _, err := s.NextSegment(ctx); !errors.Is(err, vad.ErrNoSegment) {
		t.Errorf("NextSegment() error = %v, want ErrNoSegment", err)
	}
	if err := s.Flush(ctx); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	if _, err := s.NextSegment(ctx); !errors.Is(err, io.EOF) {
		t.Errorf("NextSegment() error = %v, want io.EOF", err)
	}
}

func TestVADNativeNextSegmentDoesNotBlock(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADNative, WindowSamples: 4, SampleRate: 16000})
	s := newSession(t, p, vad.VADConfig{})
	done := make(chan error, 1)
	go func() {
		_, err := s.NextSegment(context.Background())
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, vad.ErrNoSegment) {
			t.Fatalf("NextSegment() error = %v, want ErrNoSegment", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("NextSegment blocked")
	}
}

func TestVADNativeFeedErrors(t *testing.T) {
	boom := speech.NewError(speech.CodeInternal, "feed failed")
	p := NewVADProvider(VADOptions{Mode: VADNative, WindowSamples: 4, SampleRate: 16000, FeedError: boom})
	s := newSession(t, p, vad.VADConfig{})
	if err := s.Feed(context.Background(), constantSamples(4, 0.5)); !errors.Is(err, boom) {
		t.Fatalf("Feed() error = %v, want %v", err, boom)
	}

	segBoom := speech.NewError(speech.CodeInternal, "next failed")
	p2 := NewVADProvider(VADOptions{Mode: VADNative, WindowSamples: 4, SampleRate: 16000, NextSegmentError: segBoom})
	s2 := newSession(t, p2, vad.VADConfig{})
	if _, err := s2.NextSegment(context.Background()); !errors.Is(err, segBoom) {
		t.Fatalf("NextSegment() error = %v, want %v", err, segBoom)
	}
}

func TestVADNativeFeedBackpressure(t *testing.T) {
	const sampleRate = 1000
	limit := 30 * sampleRate
	// Alternating windows close a segment pair every two windows, so every
	// sample that is fed stays held until the caller reads it back.
	p := NewVADProvider(VADOptions{Mode: VADNative, WindowSamples: 4, SampleRate: sampleRate, SpeechFunc: alternatingSpeechFunc()})
	s := newSession(t, p, vad.VADConfig{})
	if err := s.Feed(context.Background(), constantSamples(limit, 0.5)); err != nil {
		t.Fatalf("Feed() error = %v", err)
	}
	// One more window ends the trailing silence run, so the whole limit is
	// now held as unread segments.
	if err := s.Feed(context.Background(), constantSamples(4, 0.5)); err != nil {
		t.Fatalf("Feed() of the closing window error = %v", err)
	}
	err := s.Feed(context.Background(), constantSamples(1, 0.5))
	if !errors.Is(err, speech.ErrBackpressure) {
		t.Fatalf("Feed() error = %v, want ErrBackpressure", err)
	}
}

func TestVADNativeFeedIsUnboundedWhileDrained(t *testing.T) {
	const sampleRate = 1000
	p := NewVADProvider(VADOptions{Mode: VADNative, WindowSamples: 4, SampleRate: sampleRate, SpeechFunc: alternatingSpeechFunc()})
	s := newSession(t, p, vad.VADConfig{})
	ctx := context.Background()
	// Twice the backpressure limit in total, fed in chunks and drained after
	// every chunk: a long session must never be rejected.
	var covered int64
	for i := 0; i < 120; i++ {
		if err := s.Feed(ctx, constantSamples(500, 0.5)); err != nil {
			t.Fatalf("Feed() chunk %d error = %v", i, err)
		}
		for {
			seg, err := s.NextSegment(ctx)
			if errors.Is(err, vad.ErrNoSegment) {
				break
			}
			if err != nil {
				t.Fatalf("NextSegment() error = %v", err)
			}
			covered += seg.EndSample - seg.StartSample
		}
	}
	if err := s.Flush(ctx); err != nil {
		t.Fatalf("Flush() error = %v", err)
	}
	for {
		seg, err := s.NextSegment(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("NextSegment() after Flush error = %v", err)
		}
		covered += seg.EndSample - seg.StartSample
	}
	if covered != 60000 {
		t.Fatalf("segments cover %d samples, want 60000 (no gaps, no overlaps)", covered)
	}
}

func TestVADSessionThresholdsOverrideProvider(t *testing.T) {
	probs := []float32{0.6}
	p := NewVADProvider(VADOptions{
		Mode:           VADFrameProbability,
		WindowSamples:  4,
		SampleRate:     16000,
		EnterThreshold: 0.9,
		ExitThreshold:  0.1,
		SpeechFunc: func(window []float32) (bool, float32) {
			return probs[0] >= 0.5, probs[0]
		},
	})
	s := newSession(t, p, vad.VADConfig{EnterThreshold: 0.5, ExitThreshold: 0.4})
	frames, err := s.Process(context.Background(), constantSamples(4, 0.0))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 1 || !frames[0].Speech {
		t.Fatalf("frames = %+v, want one speech frame (the session enter threshold 0.5 applies, not the provider 0.9)", frames)
	}
}

func TestVADSessionsAreIndependent(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, WindowSamples: 4, SampleRate: 16000})
	m := loadVAD(t, p)
	ctx := context.Background()
	s1, err := m.NewSession(ctx, vad.VADConfig{})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	s2, err := m.NewSession(ctx, vad.VADConfig{})
	if err != nil {
		t.Fatalf("NewSession() error = %v", err)
	}
	frames, err := s1.(*VADSession).Process(ctx, constantSamples(8, 0.5))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 2 {
		t.Fatalf("Process() returned %d frames, want 2", len(frames))
	}
	frames, err = s2.(*VADSession).Process(ctx, constantSamples(4, 0.5))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process() returned %d frames, want 1", len(frames))
	}
	if frames[0].StartSample != 0 {
		t.Errorf("second session StartSample = %d, want 0", frames[0].StartSample)
	}
}

func TestVADResetClearsState(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, WindowSamples: 4, SampleRate: 16000})
	s := newSession(t, p, vad.VADConfig{})
	ctx := context.Background()
	if _, err := s.Process(ctx, constantSamples(8, 0.5)); err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if err := s.Reset(); err != nil {
		t.Fatalf("Reset() error = %v", err)
	}
	frames, err := s.Process(ctx, constantSamples(4, 0.5))
	if err != nil {
		t.Fatalf("Process() error = %v", err)
	}
	if len(frames) != 1 {
		t.Fatalf("Process() returned %d frames, want 1", len(frames))
	}
	if frames[0].StartSample != 0 {
		t.Errorf("StartSample after Reset = %d, want 0", frames[0].StartSample)
	}
}

func TestVADCloseIsIdempotentAndFinal(t *testing.T) {
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, WindowSamples: 4, SampleRate: 16000})
	s := newSession(t, p, vad.VADConfig{})
	ctx := context.Background()
	if err := s.Close(); err != nil {
		t.Fatalf("first Close() error = %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close() error = %v", err)
	}
	if _, err := s.Process(ctx, constantSamples(4, 0.5)); !errors.Is(err, speech.ErrModelNotReady) {
		t.Errorf("Process() error = %v, want ErrModelNotReady", err)
	}
	if err := s.Feed(ctx, constantSamples(4, 0.5)); !errors.Is(err, speech.ErrModelNotReady) {
		t.Errorf("Feed() error = %v, want ErrModelNotReady", err)
	}
	if _, err := s.NextSegment(ctx); !errors.Is(err, speech.ErrModelNotReady) {
		t.Errorf("NextSegment() error = %v, want ErrModelNotReady", err)
	}
	if err := s.Flush(ctx); !errors.Is(err, speech.ErrModelNotReady) {
		t.Errorf("Flush() error = %v, want ErrModelNotReady", err)
	}
	if err := s.Reset(); !errors.Is(err, speech.ErrModelNotReady) {
		t.Errorf("Reset() error = %v, want ErrModelNotReady", err)
	}
}

func TestVADSessionCloseErrorIsReported(t *testing.T) {
	boom := speech.NewError(speech.CodeInternal, "close failed")
	p := NewVADProvider(VADOptions{Mode: VADFrameProbability, CloseError: boom})
	s := newSession(t, p, vad.VADConfig{})
	if err := s.Close(); !errors.Is(err, boom) {
		t.Fatalf("Close() error = %v, want %v", err, boom)
	}
	// The session is closed even though Close reported an error.
	if _, err := s.Process(context.Background(), constantSamples(4, 0.5)); !errors.Is(err, speech.ErrModelNotReady) {
		t.Errorf("Process() error = %v, want ErrModelNotReady", err)
	}
}
