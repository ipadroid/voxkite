//go:build native

package sherpa

// This file holds the native offline ASR adapter of the sherpa provider. It is
// compiled only with the "native" build tag. The stub in asr_stub.go exposes
// the same exported surface for builds without native support, so the two
// files must be kept in sync: same exported names, same semantics.
//
// The native dependency is github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.3, frozen
// in docs/upstream-lock.md §1 and docs/native-contract.md §1. The model
// capabilities implemented here are the ones frozen in docs/native-contract.md
// §2; they were measured by G00A on macOS amd64 and must not be widened
// without new evidence.

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	sherpaonnx "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// Frozen constants of the SenseVoice model family. The values come from
// docs/native-contract.md §2 and must not be changed without new native
// evidence.
const (
	// ProviderName is the stable id of this provider.
	ProviderName = "sherpa"
	// SenseVoiceModelID is the catalog id of the default model family.
	SenseVoiceModelID = "sensevoice-int8"
	// ModelSampleRate is the sample rate the SenseVoice model consumes. Audio
	// at another rate is resampled before it reaches the model.
	ModelSampleRate = 16000
	// ModelFeatureDim is the feature dimension of the SenseVoice model.
	ModelFeatureDim = 80
	// DefaultMaxSegmentSeconds is the longest segment Decode accepts when
	// Options.MaxSegmentSeconds is not set.
	DefaultMaxSegmentSeconds = 30
	// senseVoiceModelFileName is the file name of the SenseVoice ONNX model
	// inside the model directory.
	senseVoiceModelFileName = "model.int8.onnx"
	// senseVoiceTokensFileName is the file name of the SenseVoice tokens file
	// inside the model directory.
	senseVoiceTokensFileName = "tokens.txt"
	// sampleBytes is the size in bytes of one float32 audio sample.
	sampleBytes = 4
)

// SenseVoiceLanguages lists the language tags the frozen SenseVoice model
// reports. "auto" lets the model decide.
var SenseVoiceLanguages = []string{"auto", "zh", "en", "ja", "ko", "yue"}

// CopyFactorEvent reports the byte accounting of one native decode.
//
// The provider hands the audio to the native library and keeps no copy of it
// itself, so the only copy of the input that exists during the decode is the
// one inside the native library. G00B uses the events to derive
// resources.provider_copy_factor by pairing InputBytes with the resident set
// size delta it observes around the native call.
type CopyFactorEvent struct {
	// InputBytes is the number of audio bytes handed to the native library.
	InputBytes int64
	// InputSamples is the number of audio samples handed to the native
	// library.
	InputSamples int
	// SampleBytes is the size in bytes of one audio sample.
	SampleBytes int64
	// RetainedBytes is the number of audio bytes the provider still holds
	// when the event is delivered. The provider retains none.
	RetainedBytes int64
}

// CopyFactorObserver observes the native decode window of every segment.
//
// BeforeDecode is called immediately before the audio is handed to the native
// library and its result is passed to AfterDecode unchanged. G00B uses the
// two calls to sample the resident set size around the native call.
//
// The observer runs on the decode path and must not block.
type CopyFactorObserver interface {
	// BeforeDecode opens the measurement window.
	BeforeDecode() any
	// AfterDecode closes the measurement window and reports the byte
	// accounting of the decode.
	AfterDecode(state any, event CopyFactorEvent)
}

// Options configures the sherpa provider.
//
// The option names mirror the keys of internal/config.ASRConfig, so a caller
// that builds the provider from the configuration file does not have to
// translate them.
type Options struct {
	// NumThreads is the number of ONNX Runtime worker threads. Values below
	// one are replaced by one.
	NumThreads int
	// Language is the recognition language. It must be one of
	// SenseVoiceLanguages; an empty value means "auto".
	Language string
	// ITN enables inverse text normalisation. The SenseVoice model supports
	// it.
	ITN bool
	// Device selects the compute device. Only "cpu" is supported in v1.
	Device string
	// Warmup runs a short silent decode right after the model is loaded so
	// that the first real decode does not pay the lazy initialisation cost.
	Warmup bool
	// MaxSegmentSeconds is the longest segment Decode accepts. Values below
	// one are replaced by DefaultMaxSegmentSeconds.
	MaxSegmentSeconds int
	// CopyFactorObserver observes the native decode window. A nil observer
	// disables the notification.
	CopyFactorObserver CopyFactorObserver
}

// Provider is the sherpa-onnx offline ASR provider.
type Provider struct {
	opts Options
}

// The provider and the model implement the public ASR SPI.
var (
	_ asr.ASRProvider = (*Provider)(nil)
	_ asr.ASRModel    = (*model)(nil)
)

// NewProvider creates a provider. The options are normalised: an empty
// language becomes "auto", the device becomes "cpu", the thread count becomes
// one and the segment limit becomes DefaultMaxSegmentSeconds.
func NewProvider(opts Options) *Provider {
	if opts.NumThreads <= 0 {
		opts.NumThreads = 1
	}
	if opts.Language == "" {
		opts.Language = "auto"
	}
	if opts.Device == "" {
		opts.Device = "cpu"
	}
	if opts.MaxSegmentSeconds <= 0 {
		opts.MaxSegmentSeconds = DefaultMaxSegmentSeconds
	}
	return &Provider{opts: opts}
}

// Name returns the provider id.
func (p *Provider) Name() string { return ProviderName }

// Capabilities reports the frozen capabilities of the SenseVoice model family.
//
// The values were measured by G00A and frozen in docs/native-contract.md §2.
// The model is an offline recognizer: it has no true streaming, no context
// prompt, no word level timestamps and no translation.
func (p *Provider) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{
		ID:            SenseVoiceModelID,
		Task:          "asr",
		Languages:     append([]string(nil), SenseVoiceLanguages...),
		Streaming:     speech.StreamingOffline,
		ITN:           true,
		ContextPrompt: false,
		Timestamps:    speech.TimestampsNone,
		Translation:   false,
		SampleRates:   []int{ModelSampleRate},
		Devices:       []string{"cpu"},
	}
}

// Load loads a supported offline model.
//
// spec.Path is the model directory. SenseVoice requires model.int8.onnx and
// tokens.txt; Parakeet requires encoder, decoder and joiner INT8 graphs and
// tokens.txt. spec.Options may override the provider options with the keys
// "threads", "language", "itn" and "device", the same names the
// configuration file uses.
//
// The model is rejected with speech.ErrModelNotFound when the files are
// missing, with speech.ErrModelNotReady when the model file is empty and with
// speech.ErrInvalidArgument or speech.ErrUnsupported when the requested
// options are not supported by the model.
func (p *Provider) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the model load was canceled")
	}
	if spec.ID == "" {
		spec.ID = SenseVoiceModelID
	}
	family, err := offlineFamilyFor(spec)
	if err != nil {
		return nil, err
	}
	opts := p.opts
	applySpecOptions(&opts, spec.Options)
	switch family {
	case parakeet:
		if spec.Options["context_prompt"] != "" {
			return nil, speech.NewError(speech.CodeUnsupported, "sherpa: Parakeet does not support context prompts")
		}
		if opts.ITN {
			return nil, speech.NewError(speech.CodeUnsupported, "sherpa: Parakeet does not support ITN")
		}
		if err := validateParakeetLanguage(opts.Language); err != nil {
			return nil, err
		}
	case zipformer2:
		if spec.Options["context_prompt"] != "" {
			return nil, speech.NewError(speech.CodeUnsupported, "sherpa: X-ASR Zipformer does not support context prompts")
		}
		if err := validateXASRZipformerLanguage(opts.Language); err != nil {
			return nil, err
		}
	}
	if err := validateOptions(opts); err != nil {
		return nil, err
	}
	config := &sherpaonnx.OfflineRecognizerConfig{}
	config.FeatConfig.SampleRate = ModelSampleRate
	config.FeatConfig.FeatureDim = ModelFeatureDim
	switch family {
	case parakeet:
		paths, err := resolveParakeetFiles(spec.Path)
		if err != nil {
			return nil, err
		}
		config.ModelConfig.ModelType = "nemo_transducer"
		config.ModelConfig.Transducer.Encoder = paths[0]
		config.ModelConfig.Transducer.Decoder = paths[1]
		config.ModelConfig.Transducer.Joiner = paths[2]
		config.ModelConfig.Tokens = paths[3]
	case zipformer2:
		// X-ASR Zipformer 为离线 zipformer2 transducer，权重原生输出中英文标点。
		paths, err := resolveOfflineZipformerSpec(spec)
		if err != nil {
			return nil, err
		}
		config.ModelConfig.Transducer.Encoder = paths[0]
		config.ModelConfig.Transducer.Decoder = paths[1]
		config.ModelConfig.Transducer.Joiner = paths[2]
		config.ModelConfig.Tokens = paths[3]
	default:
		modelPath, tokensPath, err := resolveSenseVoiceFiles(spec.Path)
		if err != nil {
			return nil, err
		}
		config.ModelConfig.SenseVoice.Model = modelPath
		config.ModelConfig.SenseVoice.Language = opts.Language
		config.ModelConfig.SenseVoice.UseInverseTextNormalization = boolToInt(opts.ITN)
		config.ModelConfig.Tokens = tokensPath
		config.ModelConfig.ModelingUnit = "cjkchar"
	}
	config.ModelConfig.NumThreads = opts.NumThreads
	config.ModelConfig.Provider = opts.Device
	config.DecodingMethod = "greedy_search"

	recognizer := sherpaonnx.NewOfflineRecognizer(config)
	if recognizer == nil {
		return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: the offline model could not be loaded")
	}
	m := &model{
		provider:   p,
		family:     family,
		recognizer: recognizer,
		language:   config.ModelConfig.SenseVoice.Language,
		itn:        opts.ITN,
		device:     opts.Device,
		threads:    opts.NumThreads,
	}
	if opts.Warmup {
		if err := m.warmup(ctx); err != nil {
			sherpaonnx.DeleteOfflineRecognizer(recognizer)
			return nil, err
		}
	}
	return m, nil
}

// model is a loaded offline recognizer. It owns the native
// recognizer and releases it in Close.
type model struct {
	provider   *Provider
	family     offlineFamily
	recognizer *sherpaonnx.OfflineRecognizer

	mu     sync.Mutex
	closed bool
	// warmups counts the warmup decodes the model ran.
	warmups int
	// language is the value passed to the native SenseVoice recognizer.
	language string
	// itn reports whether inverse text normalisation is enabled.
	itn bool
	// device is the compute device the model runs on.
	device string
	// threads is the number of ONNX Runtime worker threads.
	threads int
}

// Decode recognises one buffer.
//
// The decoding is synchronous: the context is observed before and after the
// native call, but the native call itself cannot be interrupted. The buffer
// is read-only for the provider.
func (m *model) Decode(ctx context.Context, buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
	return m.decode(ctx, buf, opts, true)
}

// decode is the shared implementation of Decode and of the warmup. notify
// controls whether the copy factor observer is called.
func (m *model) decode(ctx context.Context, buf speech.AudioBuffer, opts asr.DecodeOptions, notify bool) (asr.SegmentResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return asr.SegmentResult{}, speech.NewError(speech.CodeModelNotReady, "sherpa: the ASR model is closed")
	}
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, speech.NewError(speech.CodeCanceled, "sherpa: the decode was canceled")
	}
	if opts.ContextPrompt != "" {
		return asr.SegmentResult{}, speech.NewError(speech.CodeUnsupported, "sherpa: the offline model does not support context prompts")
	}
	if opts.WordTimestamps && m.family != parakeet {
		return asr.SegmentResult{}, speech.NewError(speech.CodeUnsupported, "sherpa: the model does not support word timestamps")
	}
	switch m.family {
	case parakeet:
		if opts.ITN {
			return asr.SegmentResult{}, speech.NewError(speech.CodeUnsupported, "sherpa: Parakeet does not support ITN")
		}
		if err := validateParakeetLanguage(opts.Language); err != nil {
			return asr.SegmentResult{}, err
		}
	case zipformer2:
		if err := validateXASRZipformerLanguage(opts.Language); err != nil {
			return asr.SegmentResult{}, err
		}
	default:
		if err := validateLanguage(opts.Language); err != nil {
			return asr.SegmentResult{}, err
		} else if opts.Language != "" && opts.Language != m.language {
			return asr.SegmentResult{}, speech.NewError(speech.CodeUnsupported,
				"sherpa: SenseVoice is loaded with language %q and cannot decode with language %q", m.language, opts.Language)
		}
	}

	samples, err := m.prepareSamples(buf)
	if err != nil {
		return asr.SegmentResult{}, err
	}

	result := asr.SegmentResult{
		StartSample: buf.StartSample,
		EndSample:   buf.StartSample + int64(len(buf.Samples)),
	}
	if len(samples) == 0 {
		if opts.WordTimestamps {
			result.Words = &asr.WordTimings{Words: []speech.Word{}}
		}
		return result, nil
	}

	var state any
	observer := m.provider.opts.CopyFactorObserver
	if notify && observer != nil {
		state = observer.BeforeDecode()
	}
	native, err := m.decodeNative(samples)
	if notify && observer != nil {
		observer.AfterDecode(state, CopyFactorEvent{
			InputBytes:    int64(len(samples)) * sampleBytes,
			InputSamples:  len(samples),
			SampleBytes:   sampleBytes,
			RetainedBytes: 0,
		})
	}
	if err != nil {
		return asr.SegmentResult{}, err
	}
	// The native call cannot be interrupted, so the context is observed once
	// more afterwards: a result that was computed for a canceled call is
	// dropped.
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, speech.NewError(speech.CodeCanceled, "sherpa: the decode was canceled")
	}

	switch m.family {
	case parakeet:
		result.Text = native.Text
		if opts.WordTimestamps {
			words, err := buildParakeetWords(native.Tokens, native.Timestamps, native.Durations,
				buf.StartSample, buf.StartSample+int64(len(buf.Samples)), buf.Format.SampleRate)
			if err != nil {
				return asr.SegmentResult{}, err
			}
			result.Words = &asr.WordTimings{Words: words}
		}
	case zipformer2:
		result.Text = strings.TrimSpace(native.Text)
	default:
		result.Text = stripTags(native.Text)
		result.Language = normalizeLanguage(native.Lang)
	}
	return result, nil
}

// decodeNative runs the native decode of one buffer. The offline stream is
// created and released inside the call, the recognizer is reused.
func (m *model) decodeNative(samples []float32) (*sherpaonnx.OfflineRecognizerResult, error) {
	stream := sherpaonnx.NewOfflineStream(m.recognizer)
	if stream == nil {
		return nil, speech.NewError(speech.CodeInternal, "sherpa: the offline stream could not be created")
	}
	defer sherpaonnx.DeleteOfflineStream(stream)

	stream.AcceptWaveform(ModelSampleRate, samples)
	m.recognizer.Decode(stream)

	result := stream.GetResult()
	if result == nil {
		return nil, speech.NewError(speech.CodeInternal, "sherpa: the recognizer returned no result")
	}
	return result, nil
}

// NewStream is not supported by these offline recognizers.
func (m *model) NewStream(ctx context.Context, opts asr.DecodeOptions) (asr.ASRStream, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "sherpa: the model is offline and does not support streaming")
}

// Close releases the native recognizer. It is idempotent.
func (m *model) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	if m.recognizer != nil {
		sherpaonnx.DeleteOfflineRecognizer(m.recognizer)
		m.recognizer = nil
	}
	return nil
}

// warmup runs a short silent decode so that the lazy initialisation of the
// native library is paid during the load and not during the first real
// decode.
func (m *model) warmup(ctx context.Context) error {
	samples := make([]float32, ModelSampleRate/2)
	buf := speech.AudioBuffer{
		Format: speech.AudioFormat{
			Encoding:   speech.EncodingFloat32,
			SampleRate: ModelSampleRate,
			Channels:   1,
		},
		Samples: samples,
	}
	if _, err := m.decode(ctx, buf, asr.DecodeOptions{}, false); err != nil {
		return err
	}
	m.warmups++
	return nil
}

// prepareSamples turns the buffer into the mono float32 samples at the model
// sample rate. It rejects a segment that is longer than the configured limit.
func (m *model) prepareSamples(buf speech.AudioBuffer) ([]float32, error) {
	rate := buf.Format.SampleRate
	if rate <= 0 {
		return nil, speech.NewError(speech.CodeInvalidArgument, "sherpa: the audio sample rate is missing")
	}
	limit := int64(m.provider.opts.MaxSegmentSeconds) * int64(rate)
	if int64(len(buf.Samples)) > limit {
		return nil, speech.NewError(speech.CodeInvalidArgument,
			"sherpa: the segment is longer than the %d second limit", m.provider.opts.MaxSegmentSeconds)
	}

	samples := buf.Samples
	switch buf.Format.Channels {
	case 0, 1:
		// The buffer is already mono.
	case 2:
		mono, err := audio.DownmixToMono(samples, 2)
		if err != nil {
			return nil, speech.WrapError(speech.CodeInvalidArgument, err, "sherpa: the audio cannot be mixed down to mono")
		}
		samples = mono
	default:
		return nil, speech.NewError(speech.CodeInvalidArgument, "sherpa: the channel count %d is not supported", buf.Format.Channels)
	}

	if rate == ModelSampleRate {
		return samples, nil
	}
	resampler, err := audio.NewResampler(rate, ModelSampleRate)
	if err != nil {
		return nil, err
	}
	out := resampler.Process(samples)
	out = append(out, resampler.Flush()...)
	return out, nil
}

// resolveSenseVoiceFiles returns the paths of the ONNX model and of the
// tokens file. The error messages never carry a local path.
func resolveSenseVoiceFiles(path string) (string, string, error) {
	if path == "" {
		return "", "", speech.NewError(speech.CodeInvalidArgument, "sherpa: the model path is required")
	}
	info, err := os.Stat(path)
	if err != nil {
		return "", "", speech.WrapError(speech.CodeModelNotFound, err, "sherpa: the model path %q does not exist", filepath.Base(path))
	}
	modelPath := path
	dir := path
	if !info.IsDir() {
		dir = filepath.Dir(path)
	} else {
		modelPath = filepath.Join(dir, senseVoiceModelFileName)
	}
	tokensPath := filepath.Join(dir, senseVoiceTokensFileName)

	modelInfo, err := os.Stat(modelPath)
	if err != nil {
		return "", "", speech.WrapError(speech.CodeModelNotFound, err, "sherpa: the model file %q is missing", filepath.Base(modelPath))
	}
	if modelInfo.Size() == 0 {
		return "", "", speech.NewError(speech.CodeModelNotReady, "sherpa: the model file %q is empty", filepath.Base(modelPath))
	}
	if _, err := os.Stat(tokensPath); err != nil {
		return "", "", speech.WrapError(speech.CodeModelNotFound, err, "sherpa: the tokens file %q is missing", filepath.Base(tokensPath))
	}
	return modelPath, tokensPath, nil
}

// applySpecOptions overrides the provider options with the values of the
// model spec. The option names mirror the keys of internal/config.ASRConfig.
func applySpecOptions(opts *Options, values map[string]string) {
	if len(values) == 0 {
		return
	}
	if v, ok := values["threads"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			opts.NumThreads = n
		}
	}
	if v, ok := values["language"]; ok && v != "" {
		opts.Language = v
	}
	if v, ok := values["itn"]; ok {
		opts.ITN = v == "1" || strings.EqualFold(v, "true")
	}
	if v, ok := values["device"]; ok && v != "" {
		opts.Device = v
	}
}

// validateOptions rejects the options the model cannot honour.
func validateOptions(opts Options) error {
	if opts.NumThreads < 1 {
		return speech.NewError(speech.CodeInvalidArgument, "sherpa: the thread count must be at least one")
	}
	if opts.Device != "cpu" {
		return speech.NewError(speech.CodeUnsupported, "sherpa: the device %q is not supported", opts.Device)
	}
	return validateLanguage(opts.Language)
}

// validateLanguage rejects a language the model does not know.
func validateLanguage(language string) error {
	if language == "" || language == "auto" {
		return nil
	}
	for _, known := range SenseVoiceLanguages {
		if language == known {
			return nil
		}
	}
	return speech.NewError(speech.CodeUnsupported, "sherpa: the language %q is not supported", language)
}

// stripTags removes the "<|...|>" tags the SenseVoice model emits. The
// upstream v2.0.3 already returns a clean text, but the adapter strips the
// tags defensively.
func stripTags(text string) string {
	if !strings.Contains(text, "<|") {
		return strings.TrimSpace(text)
	}
	var b strings.Builder
	rest := text
	for {
		start := strings.Index(rest, "<|")
		if start < 0 {
			b.WriteString(rest)
			break
		}
		b.WriteString(rest[:start])
		end := strings.Index(rest[start:], "|>")
		if end < 0 {
			// An unterminated tag swallows the rest of the text.
			break
		}
		rest = rest[start+end+2:]
	}
	return strings.TrimSpace(b.String())
}

// normalizeLanguage turns "<|zh|>" into "zh". An empty language stays empty:
// the model did not report one.
func normalizeLanguage(language string) string {
	language = strings.TrimSpace(language)
	language = strings.TrimPrefix(language, "<|")
	language = strings.TrimSuffix(language, "|>")
	return strings.TrimSpace(language)
}

// boolToInt maps a flag to the 0/1 value the native API expects.
func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func validateParakeetLanguage(language string) error {
	if language == "" || language == "auto" || language == "en" {
		return nil
	}
	return speech.NewError(speech.CodeUnsupported, "sherpa: Parakeet language %q is not supported", language)
}

func resolveParakeetFiles(dir string) ([4]string, error) {
	return resolveTransducerFiles(dir, [4]string{"encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt"})
}

func validateXASRZipformerLanguage(language string) error {
	if language == "" || language == "auto" || language == "zh" || language == "en" {
		return nil
	}
	return speech.NewError(speech.CodeUnsupported, "sherpa: X-ASR Zipformer language %q is not supported", language)
}

func resolveOfflineZipformerSpec(spec speech.ModelSpec) ([4]string, error) {
	if spec.Options["asr_family"] == "" {
		return resolveXASRZipformerFiles(spec.Path)
	}
	var names [4]string
	for i, role := range []string{"encoder", "decoder", "joiner", "tokens"} {
		name := spec.Options[role]
		if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." || strings.Contains(name, "\\") {
			return names, speech.NewError(speech.CodeInvalidArgument, "sherpa: invalid transducer %s filename", role)
		}
		names[i] = name
	}
	return resolveTransducerFiles(spec.Path, names)
}

func resolveXASRZipformerFiles(dir string) ([4]string, error) {
	return resolveTransducerFiles(dir, [4]string{
		"encoder-epoch-99-avg-1.int8.onnx",
		"decoder-epoch-99-avg-1.onnx",
		"joiner-epoch-99-avg-1.int8.onnx",
		"tokens.txt",
	})
}

func resolveTransducerFiles(dir string, names [4]string) ([4]string, error) {
	var paths [4]string
	if dir == "" {
		return paths, speech.NewError(speech.CodeInvalidArgument, "sherpa: the model path is required")
	}
	for i, name := range names {
		paths[i] = filepath.Join(dir, name)
		info, err := os.Stat(paths[i])
		if err != nil {
			return paths, speech.WrapError(speech.CodeModelNotFound, err, "sherpa: model file %q is missing", name)
		}
		if !info.Mode().IsRegular() || info.Size() == 0 {
			return paths, speech.NewError(speech.CodeModelNotReady, "sherpa: model file %q is not a nonempty regular file", name)
		}
	}
	return paths, nil
}
