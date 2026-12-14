package nativesmoke

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"
)

// VADConfig holds the knobs the native Silero voice activity detector
// exposes. The field set mirrors sherpa.VadModelConfig exactly; the probe
// below reports the upstream field names it observed.
type VADConfig struct {
	// Model is the path of the Silero VAD ONNX model.
	Model string
	// Threshold is the speech probability threshold. The native API offers a
	// single threshold only.
	Threshold float32
	// MinSilenceDuration is the silence length in seconds that closes a
	// segment.
	MinSilenceDuration float32
	// MinSpeechDuration is the minimum segment length in seconds.
	MinSpeechDuration float32
	// MaxSpeechDuration is the maximum segment length in seconds.
	MaxSpeechDuration float32
	// WindowSize is the number of samples per inference window.
	WindowSize int
	// SampleRate is the sample rate of the input audio in Hz.
	SampleRate int
	// NumThreads is the number of ONNX Runtime worker threads.
	NumThreads int
	// BufferSizeInSeconds is the internal buffering capacity in seconds.
	BufferSizeInSeconds float32
}

// DefaultSileroVADConfig returns the configuration the upstream Go example
// uses for the Silero VAD model.
func DefaultSileroVADConfig(modelPath string) VADConfig {
	return VADConfig{
		Model:               modelPath,
		Threshold:           0.5,
		MinSilenceDuration:  0.5,
		MinSpeechDuration:   0.25,
		MaxSpeechDuration:   10,
		WindowSize:          512,
		SampleRate:          16000,
		NumThreads:          1,
		BufferSizeInSeconds: 5,
	}
}

// VADSegment is one closed speech segment returned by the native detector.
type VADSegment struct {
	// Start is the absolute index of the first sample of the segment in the
	// input stream.
	Start int64
	// NumSamples is the number of samples in the segment.
	NumSamples int
	// DurationSeconds is the segment length in seconds.
	DurationSeconds float64
}

// VADProbe is the record of one real run of the native voice activity
// detector. Every field is an observation, not an assumption.
type VADProbe struct {
	// Config is the configuration the detector was created with.
	Config VADConfig
	// NumWindows is the number of inference windows that were fed.
	NumWindows int
	// NumSpeechWindows is the number of windows for which the detector
	// reported speech.
	NumSpeechWindows int
	// SpeechFlags holds the per-window speech decision in feed order.
	SpeechFlags []bool
	// SegmentsBeforeFlush are the segments the detector had already closed
	// when the input was exhausted.
	SegmentsBeforeFlush []VADSegment
	// SegmentsAfterFlush are the segments available after Flush was called.
	SegmentsAfterFlush []VADSegment
	// DetectorMethods lists the exported methods of the native detector type.
	DetectorMethods []string
	// ConfigFields lists the exported fields of the native VAD config types.
	ConfigFields []string
	// ThresholdFields lists the exported config fields whose name mentions a
	// threshold.
	ThresholdFields []string
}

// ProbeVAD feeds wavPath through the native voice activity detector and
// records what the API actually exposes.
//
// The detector is fed window by window, exactly like the upstream Go example,
// so that the per-window speech decision can be observed.
func ProbeVAD(cfg VADConfig, wavPath string) (VADProbe, error) {
	if cfg.Model == "" {
		return VADProbe{}, errors.New("vad: model path is required")
	}
	if cfg.WindowSize <= 0 {
		return VADProbe{}, errors.New("vad: window size must be positive")
	}
	if cfg.SampleRate <= 0 {
		return VADProbe{}, errors.New("vad: sample rate must be positive")
	}
	if cfg.NumThreads <= 0 {
		cfg.NumThreads = 1
	}
	if cfg.BufferSizeInSeconds <= 0 {
		cfg.BufferSizeInSeconds = 5
	}

	wave := sherpa.ReadWave(wavPath)
	if wave == nil {
		return VADProbe{}, fmt.Errorf("vad: cannot read wave %q", wavPath)
	}
	if len(wave.Samples) == 0 {
		return VADProbe{}, fmt.Errorf("vad: wave %q has no samples", wavPath)
	}
	if wave.SampleRate != cfg.SampleRate {
		return VADProbe{}, fmt.Errorf("vad: wave %q is %d Hz but the detector is configured for %d Hz",
			wavPath, wave.SampleRate, cfg.SampleRate)
	}

	nativeCfg := sherpa.VadModelConfig{}
	nativeCfg.SileroVad.Model = cfg.Model
	nativeCfg.SileroVad.Threshold = cfg.Threshold
	nativeCfg.SileroVad.MinSilenceDuration = cfg.MinSilenceDuration
	nativeCfg.SileroVad.MinSpeechDuration = cfg.MinSpeechDuration
	nativeCfg.SileroVad.MaxSpeechDuration = cfg.MaxSpeechDuration
	nativeCfg.SileroVad.WindowSize = cfg.WindowSize
	nativeCfg.SampleRate = cfg.SampleRate
	nativeCfg.NumThreads = cfg.NumThreads
	nativeCfg.Provider = "cpu"

	detector := sherpa.NewVoiceActivityDetector(&nativeCfg, cfg.BufferSizeInSeconds)
	if detector == nil {
		return VADProbe{}, fmt.Errorf("vad: cannot create detector for model %q", cfg.Model)
	}
	defer sherpa.DeleteVoiceActivityDetector(detector)

	probe := VADProbe{Config: cfg}
	probe.DetectorMethods = exportedMethodNames(reflect.TypeOf(detector))
	probe.ConfigFields = exportedFieldNames(reflect.TypeOf(nativeCfg))
	probe.ThresholdFields = thresholdFieldNames(nativeCfg)

	samples := wave.Samples
	for offset := 0; offset < len(samples); offset += cfg.WindowSize {
		end := offset + cfg.WindowSize
		if end > len(samples) {
			end = len(samples)
		}
		detector.AcceptWaveform(samples[offset:end])
		probe.NumWindows++
		speech := detector.IsSpeech()
		probe.SpeechFlags = append(probe.SpeechFlags, speech)
		if speech {
			probe.NumSpeechWindows++
		}
	}

	probe.SegmentsBeforeFlush = drainSegments(detector, cfg.SampleRate)
	detector.Flush()
	probe.SegmentsAfterFlush = drainSegments(detector, cfg.SampleRate)

	return probe, nil
}

// drainSegments removes and returns every closed segment the detector holds.
func drainSegments(detector *sherpa.VoiceActivityDetector, sampleRate int) []VADSegment {
	var segments []VADSegment
	for !detector.IsEmpty() {
		segment := detector.Front()
		if segment == nil {
			break
		}
		segments = append(segments, VADSegment{
			Start:           segment.Start,
			NumSamples:      len(segment.Samples),
			DurationSeconds: float64(len(segment.Samples)) / float64(sampleRate),
		})
		detector.Pop()
	}
	return segments
}

// exportedMethodNames lists the exported methods of t in a stable order.
func exportedMethodNames(t reflect.Type) []string {
	var names []string
	for i := 0; i < t.NumMethod(); i++ {
		names = append(names, t.Method(i).Name)
	}
	sort.Strings(names)
	return names
}

// exportedFieldNames lists the exported fields of t in a stable order.
func exportedFieldNames(t reflect.Type) []string {
	var names []string
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.IsExported() {
			names = append(names, field.Name)
		}
	}
	sort.Strings(names)
	return names
}

// thresholdFieldNames lists the exported config fields whose name mentions a
// threshold, including the nested model specific configurations.
func thresholdFieldNames(cfg sherpa.VadModelConfig) []string {
	var names []string
	collect := func(t reflect.Type) {
		for i := 0; i < t.NumField(); i++ {
			field := t.Field(i)
			if !field.IsExported() {
				continue
			}
			if strings.Contains(strings.ToLower(field.Name), "threshold") {
				names = append(names, field.Name)
			}
		}
	}
	collect(reflect.TypeOf(cfg))
	collect(reflect.TypeOf(cfg.SileroVad))
	collect(reflect.TypeOf(cfg.TenVad))
	sort.Strings(names)
	return names
}
