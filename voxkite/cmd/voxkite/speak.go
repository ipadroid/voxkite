package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/ipadroid/voxkite/internal/pipeline"
	"github.com/ipadroid/voxkite/internal/residentprofile"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// The limits of the text the command synthesizes. They are the limits of the
// configuration when it holds usable ones.
const (
	// defaultSpeakInputBytes is the largest text the command synthesizes
	// when the configuration holds no limit.
	defaultSpeakInputBytes = 8192
	// defaultSpeakChunkBytes is the largest text of one provider request
	// when the configuration holds no limit.
	defaultSpeakChunkBytes = 512
	// minSpeakSpeed and maxSpeakSpeed are the playback rate multipliers
	// the Kokoro provider accepts.
	minSpeakSpeed = 0.5
	maxSpeakSpeed = 2.0
)

// runSpeak runs the speak command.
//
// The text comes from the arguments or from the standard input. The audio is
// written as a WAV file, either to a file or to the standard output.
func runSpeak(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	positional, flagArgs := splitArgs(args)
	fs := newFlagSet("speak", stderr)
	var (
		configPath  = fs.String("config", "", "read the configuration from a YAML file")
		catalogPath = fs.String("catalog", "", "the path of the model catalog")
		cacheDir    = fs.String("model-cache", "", "the root of the model cache")
		asrProvider = fs.String("asr-provider", "", "the recognition provider")
		vadProvider = fs.String("vad-provider", "", "the detection provider")
		ttsProvider = fs.String("tts-provider", "", "the synthesis provider")
		modelID     = fs.String("model", "", "the identifier of the synthesis model")
		voice       = fs.String("voice", defaultSpeakVoice, "the voice of the synthesis")
		speed       = fs.Float64("speed", 1, "the playback rate multiplier")
		output      = fs.String("output", "-", "the WAV file to write, - for the standard output")
	)
	fs.Usage = func() {
		fmt.Fprint(stderr, `Usage: voxkite speak [text] [flags]

Synthesizes a text and writes it as a WAV file (RIFF, PCM16). The text comes
from the arguments or from the standard input. The synthesis needs a model in
the local store and a build with the "native" build tag.

Flags:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.Usage()
			return exitOK
		}
		return exitUsage
	}
	if strings.TrimSpace(*output) == "" {
		fmt.Fprintln(stderr, "voxkite speak: the output file is needed")
		fs.Usage()
		return exitUsage
	}
	if *speed < minSpeakSpeed || *speed > maxSpeakSpeed {
		fmt.Fprintf(stderr, "voxkite speak: the playback rate %g is out of the range [%g, %g]\n",
			*speed, minSpeakSpeed, maxSpeakSpeed)
		return exitUsage
	}
	if strings.TrimSpace(*voice) == "" {
		fmt.Fprintln(stderr, "voxkite speak: the voice is needed")
		return exitUsage
	}

	env, err := newEnvironment(environmentOptions{
		ConfigPath:  *configPath,
		CatalogPath: *catalogPath,
		CacheDir:    *cacheDir,
		ASRProvider: *asrProvider,
		VADProvider: *vadProvider,
		TTSProvider: *ttsProvider,
	})
	if err != nil {
		return reportError(stderr, err)
	}
	if env.synthetic {
		fmt.Fprintln(stderr,
			"voxkite: the mock providers are in use: the audio is synthetic, it is not speech")
	}
	if env.catalogErr != nil && !env.synthetic {
		// The mock providers read no file, so they need no catalog.
		return reportError(stderr, env.catalogErr)
	}
	if env.asrProviderErr != nil {
		return reportError(stderr, env.asrProviderErr)
	}
	if env.vadProviderErr != nil {
		return reportError(stderr, env.vadProviderErr)
	}
	if env.ttsProviderErr != nil {
		return reportError(stderr, env.ttsProviderErr)
	}
	if !env.config.TTS.Enabled {
		// The synthesis is turned off in the configuration: the command
		// refuses it, like the speech endpoint of the service.
		return reportError(stderr, speech.NewError(speech.CodeUnsupported,
			"the speech synthesis is turned off in the configuration (tts.enabled)"))
	}

	text, err := speakText(positional, stdin, speakInputLimit(env))
	if err != nil {
		return reportError(stderr, err)
	}
	if strings.TrimSpace(text) == "" {
		fmt.Fprintln(stderr, "voxkite speak: no text to synthesize")
		fs.Usage()
		return exitUsage
	}

	resident, err := residentprofile.Build(env.config.Resources.ResidentMemory)
	if err != nil {
		return reportError(stderr, err)
	}
	runtime, err := embedded.New(embedded.Options{
		ResidentMemory: resident,
		Config:         &env.config,
		ASR:            env.asrProvider,
		VAD:            env.vadProvider,
		TTS:            env.ttsProvider,
		Resolver:       env.resolver(),
		VADModelID:     env.vadModelID,
	})
	if err != nil {
		return reportError(stderr, err)
	}
	ctx := context.Background()
	if err := runtime.Start(ctx); err != nil {
		return reportError(stderr, err)
	}
	defer func() {
		if err := runtime.Close(); err != nil {
			fmt.Fprintf(stderr, "voxkite: %s: %v\n", speech.CodeOf(err), err)
		}
	}()

	modelName := firstNonEmpty(*modelID, env.ttsModelID)
	rate, err := speakRate(runtime, ctx, modelName)
	if err != nil {
		return reportError(stderr, err)
	}
	options, err := speakSynthesisOptions(env, rate)
	if err != nil {
		return reportError(stderr, err)
	}
	stream, err := speakChunked(ctx, runtime, speech.SynthesizeRequest{
		Model: modelName,
		Voice: strings.TrimSpace(*voice),
		Speed: *speed,
		Text:  text,
		Format: speech.AudioFormat{
			Encoding:   speech.EncodingPCM16,
			SampleRate: rate,
			Channels:   1,
		},
	}, options)
	if err != nil {
		return reportError(stderr, err)
	}
	defer func() { _ = stream.Close() }()

	data, err := speakWAV(ctx, stream, rate)
	if err != nil {
		return reportError(stderr, err)
	}
	if *output == "-" {
		if _, err := stdout.Write(data); err != nil {
			return reportError(stderr, speech.WrapError(speech.CodeInternal, err,
				"cannot write the audio to the standard output"))
		}
		return exitOK
	}
	if err := os.WriteFile(*output, data, 0o644); err != nil {
		return reportError(stderr, speech.WrapError(speech.CodeInternal, err,
			"cannot write the audio file %q", *output))
	}
	return exitOK
}

// speakInputLimit returns the largest text the command accepts.
func speakInputLimit(env *environment) int {
	limit := env.config.TTS.MaxInputBytes
	if limit <= 0 {
		return defaultSpeakInputBytes
	}
	return limit
}

// speakSynthesisOptions builds the options of the chunked synthesis.
//
// The limits come from the configuration: tts.max_input_bytes bounds the
// text of the whole request and tts.max_chunk_bytes the text of one
// provider request. The silence between two chunks is tts.gap_ms.
//
// The gap is expressed in milliseconds and the output rate is only known
// once the first chunk is open: the pipeline resolves it from the format of
// that chunk (ADR 0001-AI), like the speech endpoint of the service.
func speakSynthesisOptions(env *environment, rate int) (pipeline.SynthesisOptions, error) {
	limits, err := speakSynthesisLimits(env)
	if err != nil {
		return pipeline.SynthesisOptions{}, err
	}
	options := pipeline.SynthesisOptions{Limits: limits}
	if env.config.TTS.GapMS > 0 {
		gapMS := env.config.TTS.GapMS
		options.Gap = func(f speech.AudioFormat) int {
			return f.SampleRate * gapMS / 1000
		}
		frame := rate / 10
		if frame < 1 {
			frame = 1
		}
		options.FrameSamples = frame
	}
	return options, nil
}

// speakSynthesisLimits returns the limits of the chunked synthesis.
//
// The limits of the configuration must be usable: the chunk limit may not
// exceed the input limit. A configuration that breaks the rule is a fault
// of the configuration, not of the caller.
func speakSynthesisLimits(env *environment) (pipeline.SynthesisLimits, error) {
	limit := speakInputLimit(env)
	chunk := env.config.TTS.MaxChunkBytes
	if chunk <= 0 {
		chunk = defaultSpeakChunkBytes
	}
	if chunk > limit {
		return pipeline.SynthesisLimits{}, speech.NewError(speech.CodeInternal,
			"the chunk limit of the configuration is larger than the input limit")
	}
	return pipeline.SynthesisLimits{
		MaxInputBytes:  limit,
		MaxChunkBytes:  chunk,
		MaxChunkTokens: 0,
	}, nil
}

// speakChunked synthesizes the text in chunks and returns one stream.
//
// The chunks are synthesized in the order of the text and the silence of
// the gap is inserted between two chunks. The runtime is the provider side
// of the pipeline: one chunk is one call of the runtime.
func speakChunked(ctx context.Context, runtime speech.Runtime, req speech.SynthesizeRequest,
	options pipeline.SynthesisOptions) (speech.AudioStream, error) {
	return pipeline.SynthesizeChunked(ctx, pipeline.NewRuntimeSynthesizer(runtime), req, options)
}

// speakText returns the text to synthesize.
//
// The arguments hold the text when there are some. Without them the text
// comes from the standard input, which makes the command usable in a
// pipeline. The text is bounded by the limit of the configuration.
func speakText(positional []string, stdin io.Reader, limit int) (string, error) {
	text := strings.Join(positional, " ")
	if strings.TrimSpace(text) != "" {
		if len(text) > limit {
			return "", speech.NewError(speech.CodeInvalidArgument,
				"the text is longer than the %d bytes of the configuration", limit)
		}
		return text, nil
	}
	if stdin == nil {
		return "", speech.NewError(speech.CodeInvalidArgument, "no text to synthesize")
	}
	if isTerminal(stdin) {
		return "", speech.NewError(speech.CodeInvalidArgument,
			"no text to synthesize: the standard input is a terminal")
	}
	raw, err := io.ReadAll(io.LimitReader(stdin, int64(limit)+1))
	if err != nil {
		return "", speech.WrapError(speech.CodeInvalidArgument, err, "cannot read the standard input")
	}
	if len(raw) > limit {
		return "", speech.NewError(speech.CodeInvalidArgument,
			"the text is longer than the %d bytes of the configuration", limit)
	}
	return string(raw), nil
}

// isTerminal reports whether r is a terminal.
//
// The command does not wait for the end of the input of a terminal: the user
// has to pipe the text or to name it in the arguments.
func isTerminal(r io.Reader) bool {
	file, ok := r.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// speakRate returns the sample rate of the synthesis model of the runtime.
//
// A model that the runtime does not report, or that reports several rates,
// cannot be used: the WAV file holds exactly one rate.
func speakRate(runtime *embedded.Runtime, ctx context.Context, modelID string) (int, error) {
	caps, err := runtime.Capabilities(ctx)
	if err != nil {
		return 0, err
	}
	for _, model := range caps.Models {
		if model.Task != "tts" || model.ID != modelID {
			continue
		}
		if len(model.SampleRates) != 1 || model.SampleRates[0] <= 0 {
			return 0, speech.NewError(speech.CodeUnsupported,
				"the synthesis model %q has no single sample rate", modelID)
		}
		return model.SampleRates[0], nil
	}
	return 0, speech.NewError(speech.CodeModelNotFound,
		"the runtime has no synthesis model %q", modelID)
}

// speakWAV reads the whole stream and returns it as a WAV file.
//
// The audio is buffered in memory: the header of a WAV file holds the size
// of the samples, and the sizes are only known once the stream is complete.
func speakWAV(ctx context.Context, stream speech.AudioStream, rate int) ([]byte, error) {
	format := stream.Format()
	if format.Encoding == "" {
		// The provider did not announce its format: the requested one is
		// the only one the command knows.
		format = speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: rate, Channels: 1}
	}
	if format.Encoding != speech.EncodingPCM16 || format.Channels != 1 {
		return nil, speech.NewError(speech.CodeUnsupported,
			"the synthesis returned audio that is not PCM16 mono")
	}
	buffer := &wavBuffer{}
	writer, err := audio.NewWAVWriter(buffer, format.SampleRate, format.Channels)
	if err != nil {
		return nil, err
	}
	frameSize := format.BytesPerFrame()
	for {
		frame, err := stream.ReadFrame(ctx)
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if len(frame.Data)%frameSize != 0 {
			return nil, speech.NewError(speech.CodeUnsupported,
				"the synthesis returned audio that is not PCM16")
		}
		if err := writer.WritePCM16(frame.Data); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

// wavBuffer is a byte buffer that can be rewound.
//
// The WAV writer needs a seekable writer to backfill the sizes of the header:
// the standard output of a command is not seekable.
type wavBuffer struct {
	data []byte
	pos  int
}

// Write appends the bytes at the current position.
func (b *wavBuffer) Write(p []byte) (int, error) {
	if b.pos+len(p) > len(b.data) {
		grown := make([]byte, b.pos+len(p))
		copy(grown, b.data)
		b.data = grown
	}
	copy(b.data[b.pos:], p)
	b.pos += len(p)
	return len(p), nil
}

// Seek moves the current position.
func (b *wavBuffer) Seek(offset int64, whence int) (int64, error) {
	var target int64
	switch whence {
	case io.SeekStart:
		target = offset
	case io.SeekCurrent:
		target = int64(b.pos) + offset
	case io.SeekEnd:
		target = int64(len(b.data)) + offset
	default:
		return 0, speech.NewError(speech.CodeInvalidArgument, "speak: unknown seek origin")
	}
	if target < 0 {
		return 0, speech.NewError(speech.CodeInvalidArgument, "speak: negative seek")
	}
	b.pos = int(target)
	return target, nil
}

// Bytes returns the content of the buffer.
func (b *wavBuffer) Bytes() []byte { return b.data }
