package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// speakConfig writes a configuration file that turns the synthesis on or
// off and returns its path.
func speakConfig(t *testing.T, dir string, enabled bool) string {
	t.Helper()
	path := filepath.Join(dir, "speak.yaml")
	body := "tts:\n  enabled: false\n"
	if enabled {
		body = "tts:\n  enabled: true\n"
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}
	return path
}

// speakArgs returns the flags that select the mock providers and a
// configuration that turns the synthesis on.
func speakArgs(t *testing.T, dir string) []string {
	t.Helper()
	return []string{"--asr-provider", "mock", "--vad-provider", "mock",
		"--model-cache", filepath.Join(dir, "cache"),
		"--config", speakConfig(t, dir, true)}
}

// speakWAVInfo holds the fields of a parsed WAV file.
type speakWAVInfo struct {
	// riffSize is the size field of the RIFF chunk.
	riffSize uint32
	// dataSize is the size field of the data chunk.
	dataSize uint32
	// sampleRate is the rate of the file.
	sampleRate uint32
	// channels is the number of channels of the file.
	channels uint16
	// bitsPerSample is the number of bits of one sample.
	bitsPerSample uint16
	// data holds the samples of the file.
	data []byte
}

// parseSpeakWAV parses the header and the samples of a WAV file.
func parseSpeakWAV(t *testing.T, raw []byte) speakWAVInfo {
	t.Helper()
	if len(raw) < 44 {
		t.Fatalf("the file holds %d bytes, want at least 44", len(raw))
	}
	if string(raw[0:4]) != "RIFF" || string(raw[8:12]) != "WAVE" {
		t.Fatalf("the file is not a RIFF/WAVE file: %q", raw[0:12])
	}
	if string(raw[12:16]) != "fmt " || string(raw[36:40]) != "data" {
		t.Fatalf("the file holds no fmt and data chunks: %q", raw[12:16])
	}
	info := speakWAVInfo{
		riffSize:      binary.LittleEndian.Uint32(raw[4:8]),
		dataSize:      binary.LittleEndian.Uint32(raw[40:44]),
		channels:      binary.LittleEndian.Uint16(raw[22:24]),
		sampleRate:    binary.LittleEndian.Uint32(raw[24:28]),
		bitsPerSample: binary.LittleEndian.Uint16(raw[34:36]),
		data:          raw[44:],
	}
	return info
}

// TestSpeakWritesAWAVFile checks that the command writes a readable WAV
// file with the mock provider.
func TestSpeakWritesAWAVFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "speech.wav")
	args := append([]string{"speak", "hello world", "--output", path}, speakArgs(t, dir)...)
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the audio file: %v", err)
	}
	info := parseSpeakWAV(t, raw)
	if info.riffSize != uint32(len(raw)-8) {
		t.Errorf("the size of the RIFF chunk is %d, want %d", info.riffSize, len(raw)-8)
	}
	if info.dataSize != uint32(len(info.data)) {
		t.Errorf("the size of the data chunk is %d, want %d", info.dataSize, len(info.data))
	}
	if info.sampleRate != mockTTSSampleRate {
		t.Errorf("the sample rate is %d, want %d", info.sampleRate, mockTTSSampleRate)
	}
	if info.channels != 1 {
		t.Errorf("the number of channels is %d, want 1", info.channels)
	}
	if info.bitsPerSample != 16 {
		t.Errorf("the number of bits per sample is %d, want 16", info.bitsPerSample)
	}
	if len(info.data) == 0 {
		t.Fatal("the file holds no sample")
	}
	if len(info.data)%2 != 0 {
		t.Errorf("the file holds %d bytes of samples, want an even count", len(info.data))
	}
	if !hasSound(info.data) {
		t.Error("the file holds only silence")
	}
	if !strings.Contains(stderr.String(), "synthetic") {
		t.Errorf("stderr = %q, want it to warn that the audio is synthetic", stderr.String())
	}
}

// TestSpeakWritesToTheStandardOutput checks that the command writes the
// WAV file to the standard output when no file is named.
func TestSpeakWritesToTheStandardOutput(t *testing.T) {
	dir := t.TempDir()
	args := append([]string{"speak", "hello"}, speakArgs(t, dir)...)
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	info := parseSpeakWAV(t, stdout.Bytes())
	if info.dataSize != uint32(len(info.data)) || len(info.data) == 0 {
		t.Errorf("the standard output holds %d bytes of samples, want a whole WAV file", len(info.data))
	}
}

// TestSpeakReadsTheStandardInput checks that the command reads the text
// from the standard input when no argument names it.
func TestSpeakReadsTheStandardInput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "speech.wav")
	args := append([]string{"--output", path}, speakArgs(t, dir)...)
	var stdout, stderr bytes.Buffer
	code := runSpeak(args, strings.NewReader("from the pipe"), &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the audio file: %v", err)
	}
	info := parseSpeakWAV(t, raw)
	if len(info.data) == 0 {
		t.Fatal("the file holds no sample")
	}
}

// TestSpeakRefusesWhenTheSynthesisIsOff checks that the command refuses to
// speak when the synthesis is turned off in the configuration.
func TestSpeakRefusesWhenTheSynthesisIsOff(t *testing.T) {
	dir := t.TempDir()
	args := []string{"speak", "hello", "--asr-provider", "mock", "--vad-provider", "mock",
		"--model-cache", filepath.Join(dir, "cache"),
		"--config", speakConfig(t, dir, false)}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	if code != exitUnsupported {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitUnsupported, stderr.String())
	}
	if !strings.Contains(stderr.String(), "UNSUPPORTED") {
		t.Errorf("stderr = %q, want it to name the unsupported capability", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want it to stay empty", stdout.String())
	}
}

// TestSpeakRefusesAnEmptyText checks that the command refuses to
// synthesize nothing.
func TestSpeakRefusesAnEmptyText(t *testing.T) {
	dir := t.TempDir()
	args := append([]string{"--output", filepath.Join(dir, "speech.wav")}, speakArgs(t, dir)...)
	var stdout, stderr bytes.Buffer
	code := runSpeak(args, strings.NewReader("  \n"), &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no text") {
		t.Errorf("stderr = %q, want it to name the missing text", stderr.String())
	}
}

// TestSpeakRefusesAnUnknownVoice checks that the command reports the
// refusal of the provider instead of writing a silent file.
func TestSpeakRefusesAnUnknownVoice(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "speech.wav")
	args := append([]string{"speak", "hello", "--voice", "zf_999", "--output", path}, speakArgs(t, dir)...)
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	if code != exitUnsupported {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitUnsupported, stderr.String())
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("the command wrote the audio file %q", path)
	}
}

// TestSpeakRefusesAnOutOfRangeSpeed checks that the command refuses a
// playback rate that the provider cannot use.
func TestSpeakRefusesAnOutOfRangeSpeed(t *testing.T) {
	dir := t.TempDir()
	args := append([]string{"speak", "hello", "--speed", "3"}, speakArgs(t, dir)...)
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitUsage, stderr.String())
	}
}

// TestSpeakRefusesALongText checks that the command refuses a text that is
// longer than the limit of the configuration.
func TestSpeakRefusesALongText(t *testing.T) {
	dir := t.TempDir()
	args := speakArgs(t, dir)
	var stdout, stderr bytes.Buffer
	code := runSpeak(args, strings.NewReader(strings.Repeat("a", defaultSpeakInputBytes+1)), &stdout, &stderr)
	if code != exitUsage {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitUsage, stderr.String())
	}
}

// hasSound reports whether the PCM16 samples hold something else than
// silence.
func hasSound(pcm []byte) bool {
	for i := 0; i+1 < len(pcm); i += 2 {
		if binary.LittleEndian.Uint16(pcm[i:i+2]) != 0 {
			return true
		}
	}
	return false
}

// speakLimitsConfig writes a configuration that turns the synthesis on and
// sets the limits of the synthesis.
//
// The chunk limit may not exceed the input limit: the configuration refuses
// any other rule.
func speakLimitsConfig(t *testing.T, dir string, maxInput, maxChunk, gapMS int) string {
	t.Helper()
	path := filepath.Join(dir, "speak-limits.yaml")
	body := "tts:\n  enabled: true\n" +
		"  max_input_bytes: " + strconv.Itoa(maxInput) + "\n" +
		"  max_chunk_bytes: " + strconv.Itoa(maxChunk) + "\n" +
		"  gap_ms: " + strconv.Itoa(gapMS) + "\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("write the configuration: %v", err)
	}
	return path
}

// speakFakeRuntime is a runtime that records the texts it is asked to
// synthesize.
//
// Every call returns a stream of the same length, whose samples hold the
// index of the call: the test can therefore tell the chunks apart.
type speakFakeRuntime struct {
	mu sync.Mutex
	// texts holds the text of every call, in the order of the calls.
	texts []string
	// samples is the number of samples of every stream.
	samples int
	// err is returned by every call when it is not nil.
	err error
}

// Synthesize records the text of the request and returns a stream.
func (f *speakFakeRuntime) Synthesize(ctx context.Context, req speech.SynthesizeRequest) (speech.AudioStream, error) {
	f.mu.Lock()
	index := len(f.texts)
	f.texts = append(f.texts, req.Text)
	f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	return &speakFakeStream{
		format: speech.AudioFormat{
			Encoding:   speech.EncodingPCM16,
			SampleRate: mockTTSSampleRate,
			Channels:   1,
		},
		value:   int16(index + 1),
		samples: f.samples,
	}, nil
}

// recordedTexts returns the texts of the calls, in order.
func (f *speakFakeRuntime) recordedTexts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

// Start does nothing.
func (f *speakFakeRuntime) Start(context.Context) error { return nil }

// Transcribe refuses the transcription.
func (f *speakFakeRuntime) Transcribe(context.Context, speech.TranscribeRequest) (speech.Transcript, error) {
	return speech.Transcript{}, speech.NewError(speech.CodeUnsupported, "the fake runtime cannot transcribe")
}

// NewSession refuses the session.
func (f *speakFakeRuntime) NewSession(context.Context, speech.SessionConfig) (speech.Session, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "the fake runtime cannot open a session")
}

// Capabilities reports no model.
func (f *speakFakeRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	return speech.Capabilities{}, nil
}

// Close does nothing.
func (f *speakFakeRuntime) Close() error { return nil }

// speakFakeStream is the audio stream of a fake runtime.
//
// Every sample holds the same value: the value tells the chunk the sample
// belongs to.
type speakFakeStream struct {
	format  speech.AudioFormat
	value   int16
	samples int
	pos     int
}

// ReadFrame returns the next frame of the stream.
func (s *speakFakeStream) ReadFrame(context.Context) (speech.AudioFrame, error) {
	if s.pos >= s.samples {
		return speech.AudioFrame{}, io.EOF
	}
	count := s.samples - s.pos
	if count > 400 {
		count = 400
	}
	data := make([]byte, 2*count)
	for i := 0; i < count; i++ {
		binary.LittleEndian.PutUint16(data[2*i:], uint16(s.value))
	}
	s.pos += count
	return speech.AudioFrame{Format: s.format, Data: data}, nil
}

// Format returns the format of the stream.
func (s *speakFakeStream) Format() speech.AudioFormat { return s.format }

// Close does nothing.
func (s *speakFakeStream) Close() error { return nil }

// speakCollect reads the whole stream and returns its samples.
func speakCollect(t *testing.T, stream speech.AudioStream) []int16 {
	t.Helper()
	var out []int16
	for {
		frame, err := stream.ReadFrame(context.Background())
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatalf("read the frame: %v", err)
		}
		for i := 0; i+1 < len(frame.Data); i += 2 {
			out = append(out, int16(binary.LittleEndian.Uint16(frame.Data[i:i+2])))
		}
	}
	return out
}

// speakEnvironment builds an environment with the given synthesis limits.
func speakEnvironment(maxInput, maxChunk, gapMS int) *environment {
	cfg := config.Default()
	cfg.TTS.Enabled = true
	cfg.TTS.MaxInputBytes = maxInput
	cfg.TTS.MaxChunkBytes = maxChunk
	cfg.TTS.GapMS = gapMS
	return &environment{config: cfg}
}

// TestSpeakChunkedKeepsTheOrderOfTheChunks checks that the chunks are
// synthesized in the order of the text and that the silence of the gap
// separates two chunks.
func TestSpeakChunkedKeepsTheOrderOfTheChunks(t *testing.T) {
	env := speakEnvironment(8192, 20, 300)
	options, err := speakSynthesisOptions(env, mockTTSSampleRate)
	if err != nil {
		t.Fatalf("build the options: %v", err)
	}
	runtime := &speakFakeRuntime{samples: 100}
	stream, err := speakChunked(context.Background(), runtime, speech.SynthesizeRequest{
		Text:   "Hello world. The sky is blue.",
		Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: mockTTSSampleRate, Channels: 1},
	}, options)
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	defer func() { _ = stream.Close() }()
	samples := speakCollect(t, stream)
	texts := runtime.recordedTexts()
	if len(texts) != 2 {
		t.Fatalf("the runtime was asked %d times, want 2 (texts=%q)", len(texts), texts)
	}
	if texts[0] != "Hello world." || texts[1] != "The sky is blue." {
		t.Errorf("the texts are %q, want the chunks of the text in order", texts)
	}
	gap := mockTTSSampleRate * 300 / 1000
	if len(samples) != 100+gap+100 {
		t.Fatalf("the stream holds %d samples, want %d", len(samples), 100+gap+100)
	}
	for i, sample := range samples {
		want := int16(1)
		switch {
		case i < 100:
			want = 1
		case i >= 100+gap:
			want = 2
		default:
			want = 0
		}
		if sample != want {
			t.Fatalf("the sample %d is %d, want %d", i, sample, want)
		}
	}
}

// TestSpeakChunkedWithoutGapKeepsTheChunksTogether checks that no silence
// is inserted between the chunks when the gap is zero.
func TestSpeakChunkedWithoutGapKeepsTheChunksTogether(t *testing.T) {
	env := speakEnvironment(8192, 20, 0)
	options, err := speakSynthesisOptions(env, mockTTSSampleRate)
	if err != nil {
		t.Fatalf("build the options: %v", err)
	}
	runtime := &speakFakeRuntime{samples: 100}
	stream, err := speakChunked(context.Background(), runtime, speech.SynthesizeRequest{
		Text:   "Hello world. The sky is blue.",
		Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: mockTTSSampleRate, Channels: 1},
	}, options)
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	defer func() { _ = stream.Close() }()
	samples := speakCollect(t, stream)
	if len(samples) != 200 {
		t.Fatalf("the stream holds %d samples, want 200", len(samples))
	}
	for i, sample := range samples {
		want := int16(1)
		if i >= 100 {
			want = 2
		}
		if sample != want {
			t.Fatalf("the sample %d is %d, want %d", i, sample, want)
		}
	}
}

// TestSpeakChunkedWithOneChunkKeepsTheText checks that a text that fits in
// one chunk is synthesized in one call and that no silence is inserted.
func TestSpeakChunkedWithOneChunkKeepsTheText(t *testing.T) {
	env := speakEnvironment(8192, 512, 300)
	options, err := speakSynthesisOptions(env, mockTTSSampleRate)
	if err != nil {
		t.Fatalf("build the options: %v", err)
	}
	runtime := &speakFakeRuntime{samples: 100}
	stream, err := speakChunked(context.Background(), runtime, speech.SynthesizeRequest{
		Text:   "Hello world. The sky is blue.",
		Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: mockTTSSampleRate, Channels: 1},
	}, options)
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	defer func() { _ = stream.Close() }()
	samples := speakCollect(t, stream)
	texts := runtime.recordedTexts()
	if len(texts) != 1 {
		t.Fatalf("the runtime was asked %d times, want 1 (texts=%q)", len(texts), texts)
	}
	if texts[0] != "Hello world. The sky is blue." {
		t.Errorf("the text is %q, want the whole text", texts[0])
	}
	if len(samples) != 100 {
		t.Fatalf("the stream holds %d samples, want 100", len(samples))
	}
	for i, sample := range samples {
		if sample != 1 {
			t.Fatalf("the sample %d is %d, want 1", i, sample)
		}
	}
}

// TestSpeakChunkedReportsAFailedSynthesis checks that the failure of the
// runtime reaches the caller with its code.
func TestSpeakChunkedReportsAFailedSynthesis(t *testing.T) {
	env := speakEnvironment(8192, 20, 0)
	options, err := speakSynthesisOptions(env, mockTTSSampleRate)
	if err != nil {
		t.Fatalf("build the options: %v", err)
	}
	failure := speech.NewError(speech.CodeUnavailable, "the provider is not ready")
	runtime := &speakFakeRuntime{samples: 100, err: failure}
	stream, err := speakChunked(context.Background(), runtime, speech.SynthesizeRequest{
		Text:   "Hello world. The sky is blue.",
		Format: speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: mockTTSSampleRate, Channels: 1},
	}, options)
	if err != nil {
		t.Fatalf("synthesize: %v", err)
	}
	defer func() { _ = stream.Close() }()
	_, err = stream.ReadFrame(context.Background())
	if err == nil {
		t.Fatal("the stream returned no error, want the failure of the provider")
	}
	if speech.CodeOf(err) != speech.CodeUnavailable {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeUnavailable)
	}
}

// TestSpeakSynthesisLimitsRefuseABrokenConfiguration checks that a
// configuration whose chunk limit exceeds its input limit is refused.
func TestSpeakSynthesisLimitsRefuseABrokenConfiguration(t *testing.T) {
	env := speakEnvironment(20, 40, 0)
	if _, err := speakSynthesisLimits(env); err == nil {
		t.Fatal("the limits were accepted, want a failure")
	} else if speech.CodeOf(err) != speech.CodeInternal {
		t.Errorf("the code of the error is %s, want %s", speech.CodeOf(err), speech.CodeInternal)
	}
}

// TestSpeakSynthesisOptionsUseTheConfiguration checks that the limits and
// the gap of the configuration reach the pipeline.
func TestSpeakSynthesisOptionsUseTheConfiguration(t *testing.T) {
	env := speakEnvironment(1000, 100, 250)
	options, err := speakSynthesisOptions(env, mockTTSSampleRate)
	if err != nil {
		t.Fatalf("build the options: %v", err)
	}
	if options.Limits.MaxInputBytes != 1000 || options.Limits.MaxChunkBytes != 100 {
		t.Errorf("the limits are %+v, want the limits of the configuration", options.Limits)
	}
	if options.Gap == nil {
		t.Fatal("the options hold no gap, want the gap of the configuration")
	}
	got := options.Gap(speech.AudioFormat{
		Encoding:   speech.EncodingPCM16,
		SampleRate: mockTTSSampleRate,
		Channels:   1,
	})
	if want := mockTTSSampleRate * 250 / 1000; got != want {
		t.Errorf("the gap holds %d samples, want %d", got, want)
	}
	if options.FrameSamples <= 0 {
		t.Errorf("the frame holds %d samples, want a positive count", options.FrameSamples)
	}
}

// TestSpeakWritesTheChunksWithTheGap checks that the command writes the
// chunks of a long text and the silence of the gap between them.
func TestSpeakWritesTheChunksWithTheGap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "speech.wav")
	args := []string{"speak", "Hello world. The sky is blue.", "--output", path,
		"--asr-provider", "mock", "--vad-provider", "mock",
		"--model-cache", filepath.Join(dir, "cache"),
		"--config", speakLimitsConfig(t, dir, 8192, 20, 300)}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read the audio file: %v", err)
	}
	info := parseSpeakWAV(t, raw)
	// The mock provider returns one sample of the text per rune: the two
	// chunks hold 12 and 16 runes. The gap holds the silence of 300 ms.
	want := (12+16)*100 + mockTTSSampleRate*300/1000
	if len(info.data)/2 != want {
		t.Errorf("the file holds %d samples, want %d", len(info.data)/2, want)
	}
}

// TestSpeakRefusesATextLongerThanTheInputLimit checks that the command
// refuses a text that is longer than the input limit of the configuration.
func TestSpeakRefusesATextLongerThanTheInputLimit(t *testing.T) {
	dir := t.TempDir()
	args := []string{"speak", "a text that is longer than the limit", "--output", filepath.Join(dir, "speech.wav"),
		"--asr-provider", "mock", "--vad-provider", "mock",
		"--model-cache", filepath.Join(dir, "cache"),
		"--config", speakLimitsConfig(t, dir, 20, 20, 0)}
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "INVALID_ARGUMENT") {
		t.Errorf("stderr = %q, want it to name the invalid argument", stderr.String())
	}
}
