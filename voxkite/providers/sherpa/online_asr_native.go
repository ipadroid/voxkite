//go:build native

package sherpa

// This file holds the native adapter that exposes the online (transducer)
// recognizer of online_native.go through the public ASR SPI of pkg/asr.
//
// The adapter owns no native state of its own: it drives the onlineRecognizer
// and the onlineStream of online_native.go, which serialise every native
// operation under the owner mutex. The adapter adds the SPI semantics on
// top: option validation, the sample timeline, the endpoint handling and the
// idempotent Close.
//
// The capabilities describe the adapter; specific model IDs and artifacts
// are declared by the catalog.

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const (
	// onlineSampleRate is the sample rate the online transducer consumes. The
	// native binding of online_native.go is configured with the same rate.
	onlineSampleRate = 16000
	// onlineFinishTailSilenceSamples 是在正常 Finish 且尚有未完段时一次性补送的
	// 1200ms 16kHz 零样本长度，用于刷新 Zipformer 尾部解码而不延长样本时间轴。
	onlineFinishTailSilenceSamples = 1200 * onlineSampleRate / 1000
	// onlineDecoderThreads is the default number of ONNX Runtime worker
	// threads of the online model.
	onlineDecoderThreads = 1
	// onlineDeviceCPU is the only compute device the online binding uses.
	onlineDeviceCPU = "cpu"
	// onlineDefaultEncoderFile is the default file name of the encoder.
	onlineDefaultEncoderFile = "encoder-epoch-99-avg-1.onnx"
	// onlineDefaultDecoderFile is the default file name of the decoder.
	onlineDefaultDecoderFile = "decoder-epoch-99-avg-1.onnx"
	// onlineDefaultJoinerFile is the default file name of the joiner.
	onlineDefaultJoinerFile = "joiner-epoch-99-avg-1.onnx"
	// onlineDefaultTokensFile is the default file name of the tokens file.
	onlineDefaultTokensFile = "tokens.txt"
	// onlineMaxDecodeSegments bounds the number of closed segments one
	// Decode call collects. It protects against a native binding that keeps
	// reporting endpoints forever.
	onlineMaxDecodeSegments = 64
)

// The keys of the model spec options the adapter understands.
const (
	onlineOptEncoder = "encoder"
	onlineOptDecoder = "decoder"
	onlineOptJoiner  = "joiner"
	onlineOptTokens  = "tokens"
	onlineOptThreads = "threads"
	onlineOptDevice  = "device"
)

// The provider, the model and the stream implement the public ASR SPI. The
// stream also implements the optional partial extension.
var (
	_ asr.ASRProvider   = (*OnlineProvider)(nil)
	_ asr.ASRModel      = (*onlineASRModel)(nil)
	_ asr.ASRStream     = (*onlineASRStream)(nil)
	_ asr.PartialStream = (*onlineASRStream)(nil)
)

// OnlineProvider is the sherpa-onnx provider for online (transducer)
// recognizers. It loads the four files of an online Zipformer model.
//
// The provider is a separate type from Provider, which loads the offline
// SenseVoice model, because the two model families have different file
// layouts and different streaming semantics.
type OnlineProvider struct {
	// newRecognizer builds the native recognizer. It is a field so that the
	// tests can drive the adapter without a real model.
	newRecognizer func(ctx context.Context, paths onlinePaths, threads int) (*onlineRecognizer, error)
}

// NewOnlineProvider creates the provider of the online models.
func NewOnlineProvider() *OnlineProvider {
	return &OnlineProvider{newRecognizer: newOnlineRecognizer}
}

// Name returns the provider id.
func (p *OnlineProvider) Name() string { return ProviderName }

// Capabilities reports the capabilities of the online adapter.
//
// Streaming is true streaming: the adapter only loads online transducer
// models, which decode incrementally. This is a structural property of the
// model family, not a measured performance claim.
//
// Languages and ID stay empty because this provider loads a family of models.
func (p *OnlineProvider) Capabilities() speech.ModelCapabilities {
	return speech.ModelCapabilities{
		Task:          "asr",
		Streaming:     speech.StreamingTrue,
		ITN:           false,
		ContextPrompt: false,
		Timestamps:    speech.TimestampsNone,
		Translation:   false,
		SampleRates:   []int{onlineSampleRate},
		Devices:       []string{onlineDeviceCPU},
		Languages:     nil,
	}
}

// Load loads an online model.
//
// spec.Path is the model directory; when it points at a file, the directory
// of that file is used. The four files of the model are taken from the
// options "encoder", "decoder", "joiner" and "tokens" when they are set,
// and default to the frozen file names otherwise. An option value must be a
// relative file name.
//
// The option "threads" sets the number of ONNX Runtime worker threads and
// defaults to one. The option "device" must be "cpu".
func (p *OnlineProvider) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the online model load was canceled")
	}
	threads, err := onlineThreads(spec.Options)
	if err != nil {
		return nil, err
	}
	device, err := onlineDevice(spec.Options)
	if err != nil {
		return nil, err
	}
	paths, err := resolveOnlineFiles(spec)
	if err != nil {
		return nil, err
	}
	newRecognizer := p.newRecognizer
	if newRecognizer == nil {
		newRecognizer = newOnlineRecognizer
	}
	rec, err := newRecognizer(ctx, paths, threads)
	if err != nil {
		return nil, err
	}
	return &onlineASRModel{rec: rec, device: device}, nil
}

// onlineThreads reads the thread count from the model spec options. It
// defaults to one and rejects every value that is not a positive integer.
func onlineThreads(options map[string]string) (int, error) {
	raw, ok := options[onlineOptThreads]
	if !ok {
		return onlineDecoderThreads, nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, speech.NewError(speech.CodeInvalidArgument, "sherpa: the thread count must not be empty")
	}
	threads, err := strconv.Atoi(raw)
	if err != nil || threads < 1 {
		return 0, speech.NewError(speech.CodeInvalidArgument, "sherpa: the thread count %q is not valid", raw)
	}
	return threads, nil
}

// onlineDevice reads the compute device from the model spec options. Only
// the CPU device exists in this adapter.
func onlineDevice(options map[string]string) (string, error) {
	raw := strings.TrimSpace(options[onlineOptDevice])
	if raw == "" {
		return onlineDeviceCPU, nil
	}
	if raw != onlineDeviceCPU {
		return "", speech.NewError(speech.CodeUnsupported, "sherpa: the device %q is not supported", raw)
	}
	return raw, nil
}

// resolveOnlineFiles returns the paths of the four files of the online model.
//
// The error messages never carry a directory: they carry the base name of the
// offending file only.
func resolveOnlineFiles(spec speech.ModelSpec) (onlinePaths, error) {
	if strings.TrimSpace(spec.Path) == "" {
		return onlinePaths{}, speech.NewError(speech.CodeInvalidArgument, "sherpa: the online model path is required")
	}
	info, err := os.Stat(spec.Path)
	if err != nil {
		// The cause of a failed stat carries the local path, so it is not
		// wrapped: the message must not leak a directory.
		return onlinePaths{}, speech.NewError(speech.CodeModelNotFound,
			"sherpa: the online model path does not exist")
	}
	dir := spec.Path
	if !info.IsDir() {
		dir = filepath.Dir(spec.Path)
	}
	encoder, err := resolveOnlineFile(dir, spec.Options, onlineOptEncoder, onlineDefaultEncoderFile)
	if err != nil {
		return onlinePaths{}, err
	}
	decoder, err := resolveOnlineFile(dir, spec.Options, onlineOptDecoder, onlineDefaultDecoderFile)
	if err != nil {
		return onlinePaths{}, err
	}
	joiner, err := resolveOnlineFile(dir, spec.Options, onlineOptJoiner, onlineDefaultJoinerFile)
	if err != nil {
		return onlinePaths{}, err
	}
	tokens, err := resolveOnlineFile(dir, spec.Options, onlineOptTokens, onlineDefaultTokensFile)
	if err != nil {
		return onlinePaths{}, err
	}
	return onlinePaths{encoder: encoder, decoder: decoder, joiner: joiner, tokens: tokens}, nil
}

// resolveOnlineFile returns the path of one file of the online model.
//
// The file name comes from the option key when it is set and from the
// default name otherwise. The name must be relative and must not leave the
// model directory.
func resolveOnlineFile(dir string, options map[string]string, key, defaultName string) (string, error) {
	name := defaultName
	if raw, ok := options[key]; ok {
		name = strings.TrimSpace(raw)
		if name == "" {
			return "", speech.NewError(speech.CodeInvalidArgument,
				"sherpa: the online model file name of %q must not be empty", key)
		}
		if filepath.IsAbs(name) {
			return "", speech.NewError(speech.CodeInvalidArgument,
				"sherpa: the online model file name of %q must be relative", key)
		}
		if hasParentElement(name) {
			return "", speech.NewError(speech.CodeInvalidArgument,
				"sherpa: the online model file name of %q must not leave the model directory", key)
		}
	}
	path := filepath.Join(dir, name)
	info, err := os.Stat(path)
	if err != nil {
		// The cause of a failed stat carries the local path, so it is not
		// wrapped: the message must not leak a directory.
		return "", speech.NewError(speech.CodeModelNotFound,
			"sherpa: the online model file %q is missing", filepath.Base(name))
	}
	if !info.Mode().IsRegular() {
		return "", speech.NewError(speech.CodeModelNotReady,
			"sherpa: the online model file %q must be a regular file", filepath.Base(name))
	}
	if info.Size() == 0 {
		return "", speech.NewError(speech.CodeModelNotReady,
			"sherpa: the online model file %q is empty", filepath.Base(name))
	}
	return path, nil
}

// hasParentElement reports whether the relative name contains a ".."
// element and would therefore leave the model directory.
func hasParentElement(name string) bool {
	for _, part := range strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return true
		}
	}
	return false
}

// onlineASRModel is a loaded online model. It owns the native recognizer
// and releases it in Close.
type onlineASRModel struct {
	rec *onlineRecognizer

	mu     sync.Mutex
	closed bool
	// device is the compute device the model was loaded for.
	device string
}

// NewStream opens an incremental decoder on the online model.
//
// The online model has no inverse text normalisation, no context prompt and
// no language selection: those options are rejected instead of ignored.
func (m *onlineASRModel) NewStream(ctx context.Context, opts asr.DecodeOptions) (asr.ASRStream, error) {
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the online stream creation was canceled")
	}
	if err := validateOnlineOptions(opts); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: the online ASR model is closed")
	}
	inner, err := m.rec.newStream()
	if err != nil {
		return nil, err
	}
	return &onlineASRStream{inner: inner}, nil
}

// Decode recognises one buffer with a temporary stream.
//
// The stream is created, fed, drained and finished inside the call and
// released before it returns.
func (m *onlineASRModel) Decode(ctx context.Context, buf speech.AudioBuffer, opts asr.DecodeOptions) (asr.SegmentResult, error) {
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, speech.NewError(speech.CodeCanceled, "sherpa: the decode was canceled")
	}
	if err := validateOnlineOptions(opts); err != nil {
		return asr.SegmentResult{}, err
	}
	if err := validateOnlineBuffer(buf); err != nil {
		return asr.SegmentResult{}, err
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return asr.SegmentResult{}, speech.NewError(speech.CodeModelNotReady, "sherpa: the online ASR model is closed")
	}
	m.mu.Unlock()
	inner, err := m.rec.newStream()
	if err != nil {
		return asr.SegmentResult{}, err
	}
	stream := &onlineASRStream{inner: inner}
	defer stream.Close()

	if len(buf.Samples) > 0 {
		if err := stream.Feed(ctx, buf); err != nil {
			return asr.SegmentResult{}, err
		}
	}
	var segments []asr.SegmentResult
	for i := 0; i < onlineMaxDecodeSegments; i++ {
		closed, err := stream.DecodeAvailable(ctx)
		if err != nil {
			return asr.SegmentResult{}, err
		}
		if len(closed) == 0 {
			break
		}
		segments = append(segments, closed...)
	}
	final, err := stream.Finish(ctx)
	if err != nil {
		return asr.SegmentResult{}, err
	}
	segments = append(segments, final)
	last := final
	for _, segment := range segments {
		if strings.TrimSpace(segment.Text) != "" {
			last = segment
		}
	}
	return last, nil
}

// Close releases the native recognizer and every stream it owns. It is
// idempotent.
func (m *onlineASRModel) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	if m.rec != nil {
		return m.rec.close()
	}
	return nil
}

// onlineASRStream is one incremental decoding session of the online model.
//
// It owns the sample timeline of the session: totalSamples counts the
// samples that were fed successfully and segmentStart is the offset of the
// first sample of the segment that is still open.
type onlineASRStream struct {
	inner *onlineStream

	mu sync.Mutex
	// closed reports whether the stream was released.
	closed bool
	// finished reports whether the input was finished.
	finished bool
	// totalSamples is the number of samples fed to the stream.
	totalSamples int64
	// segmentStart is the offset of the first sample of the open segment.
	segmentStart int64
	// final is the result of Finish, kept for the idempotent second call.
	final asr.SegmentResult
}

// Feed appends audio to the stream.
//
// The samples are copied before they are handed to the native binding, so
// the caller may reuse its slice once Feed returns.
func (s *onlineASRStream) Feed(ctx context.Context, buf speech.AudioBuffer) error {
	if err := ctx.Err(); err != nil {
		return speech.NewError(speech.CodeCanceled, "sherpa: the online feed was canceled")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return speech.NewError(speech.CodeModelNotReady, "sherpa: the online ASR stream is closed")
	}
	if s.finished {
		return speech.NewError(speech.CodeInvalidArgument, "sherpa: the online input is finished")
	}
	if err := validateOnlineBuffer(buf); err != nil {
		return err
	}
	if len(buf.Samples) == 0 {
		return nil
	}
	samples := make([]float32, len(buf.Samples))
	copy(samples, buf.Samples)
	if err := s.inner.accept(samples); err != nil {
		return err
	}
	s.totalSamples += int64(len(samples))
	return nil
}

// DecodeAvailable returns the segments that the native endpoint closed.
//
// The returned slice holds at most one segment. A segment whose text is
// empty is not reported, but the native stream is reset anyway so that the
// next segment starts at the current sample.
func (s *onlineASRStream) DecodeAvailable(ctx context.Context) ([]asr.SegmentResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, speech.NewError(speech.CodeCanceled, "sherpa: the online decode was canceled")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, speech.NewError(speech.CodeModelNotReady, "sherpa: the online ASR stream is closed")
	}
	if s.finished {
		return []asr.SegmentResult{}, nil
	}
	for {
		ready, err := s.inner.ready()
		if err != nil {
			return nil, err
		}
		if !ready {
			break
		}
		if err := s.inner.decode(); err != nil {
			return nil, err
		}
	}
	endpoint, err := s.inner.endpoint()
	if err != nil {
		return nil, err
	}
	if !endpoint {
		return []asr.SegmentResult{}, nil
	}
	text, err := s.inner.text()
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(text)
	start := s.segmentStart
	end := s.totalSamples
	if err := s.inner.reset(); err != nil {
		return nil, err
	}
	s.segmentStart = s.totalSamples
	if trimmed == "" {
		return []asr.SegmentResult{}, nil
	}
	return []asr.SegmentResult{{
		Text:        trimmed,
		Language:    "",
		StartSample: start,
		EndSample:   end,
	}}, nil
}

// Partial returns the provisional text of the segment that is still open.
//
// It never decodes: the native state is only read, so the call has no side
// effect on the decoding.
func (s *onlineASRStream) Partial(ctx context.Context) (asr.SegmentResult, error) {
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, speech.NewError(speech.CodeCanceled, "sherpa: the online partial was canceled")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return asr.SegmentResult{}, speech.NewError(speech.CodeModelNotReady, "sherpa: the online ASR stream is closed")
	}
	result := asr.SegmentResult{StartSample: s.segmentStart, EndSample: s.totalSamples}
	if s.finished {
		return result, nil
	}
	text, err := s.inner.text()
	if err != nil {
		return asr.SegmentResult{}, err
	}
	result.Text = strings.TrimSpace(text)
	return result, nil
}

// Finish flushes the stream and returns the final result.
//
// The result carries the time range of the last segment even when the text
// is empty; the caller decides what to do with it. A second call returns the
// same result and does not touch the native stream again.
func (s *onlineASRStream) Finish(ctx context.Context) (asr.SegmentResult, error) {
	if err := ctx.Err(); err != nil {
		return asr.SegmentResult{}, speech.NewError(speech.CodeCanceled, "sherpa: the online finish was canceled")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return asr.SegmentResult{}, speech.NewError(speech.CodeModelNotReady, "sherpa: the online ASR stream is closed")
	}
	if s.finished {
		return s.final, nil
	}
	if s.inner == nil {
		return asr.SegmentResult{}, speech.NewError(speech.CodeModelNotReady, "sherpa: the online ASR stream is closed")
	}
	// 仅在尚有未完段时一次性补送 1200ms 静音尾样本，再调用 InputFinished，
	// 复用现有解码循环，不计入 totalSamples 以保持原始时间轴不变。
	if s.totalSamples > s.segmentStart {
		tail := make([]float32, onlineFinishTailSilenceSamples)
		if err := s.inner.accept(tail); err != nil {
			return asr.SegmentResult{}, err
		}
	}
	if err := s.inner.finish(); err != nil {
		return asr.SegmentResult{}, err
	}
	for {
		ready, err := s.inner.ready()
		if err != nil {
			return asr.SegmentResult{}, err
		}
		if !ready {
			break
		}
		if err := s.inner.decode(); err != nil {
			return asr.SegmentResult{}, err
		}
	}
	text, err := s.inner.text()
	if err != nil {
		return asr.SegmentResult{}, err
	}
	s.finished = true
	s.final = asr.SegmentResult{
		Text:        strings.TrimSpace(text),
		Language:    "",
		StartSample: s.segmentStart,
		EndSample:   s.totalSamples,
	}
	return s.final, nil
}

// Close releases the native stream. It is idempotent. Every method of the
// stream fails with speech.ErrModelNotReady afterwards.
func (s *onlineASRStream) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	return s.inner.close()
}

// validateOnlineOptions rejects the decode options the online model cannot
// honour. The options are never ignored silently.
func validateOnlineOptions(opts asr.DecodeOptions) error {
	if opts.ITN {
		return speech.NewError(speech.CodeUnsupported,
			"sherpa: the online model does not support inverse text normalisation")
	}
	if strings.TrimSpace(opts.ContextPrompt) != "" {
		return speech.NewError(speech.CodeUnsupported,
			"sherpa: the online model does not support context prompts")
	}
	language := strings.TrimSpace(opts.Language)
	if language != "" && !strings.EqualFold(language, "auto") {
		return speech.NewError(speech.CodeUnsupported,
			"sherpa: the language %q is not supported by the online model", opts.Language)
	}
	return nil
}

// validateOnlineBuffer rejects the buffers the online model cannot consume.
// The online binding accepts mono float32 samples at 16 kHz only.
func validateOnlineBuffer(buf speech.AudioBuffer) error {
	if buf.Format.SampleRate != onlineSampleRate {
		return speech.NewError(speech.CodeInvalidArgument,
			"sherpa: the online model requires %d Hz audio", onlineSampleRate)
	}
	if buf.Format.Channels != 1 {
		return speech.NewError(speech.CodeInvalidArgument,
			"sherpa: the online model requires mono audio")
	}
	return nil
}
