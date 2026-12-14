// Command hygiene measures what the native sherpa-onnx library writes to the
// standard output and the standard error of the process, and checks that the
// IPC frame stream stays intact while the native log runs at full verbosity.
//
// The probe is an experiment of the packaging task G00C-2. It is never part
// of the product build.
//
// The probe redirects the file descriptors 1 and 2 into two files before it
// creates any native object, runs a fixed workload, and reports how many
// bytes the native library wrote to each stream.
//
//   - The standard output must stay empty. The stdio transport of the worker
//     protocol carries the IPC frames on the standard output, so any byte
//     written there by the native library would corrupt the frame stream.
//   - The standard error carries the native log. It must stay bounded for a
//     fixed workload and must not contain the transcript text.
//
// The probe writes one JSON object to the standard output of the caller, on
// the file descriptor it started with, so the report itself never lands in
// the captured streams.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	sherpa "github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx"

	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/protocol/ipc"
)

// startMarker is written to the standard error before anything else happens.
// Everything that the native library writes before this marker comes from
// the dynamic loader and not from the redirected stream.
const startMarker = "== voxkite hygiene probe start =="

// vadWindowSamples is the window size of the Silero VAD model. Any other
// value makes the ONNX runtime abort the process.
const vadWindowSamples = 512

// sampleRate is the sample rate of the models.
const sampleRate = 16000

// config holds the options of the probe.
type config struct {
	vadModel      string
	sensevoiceDir string
	wav           string
	seconds       float64
	boundBytes    int64
	keepCapture   string
}

// report is the machine readable result of the probe.
type report struct {
	WorkloadSeconds   float64  `json:"workload_seconds"`
	StdoutBytes       int64    `json:"stdout_bytes"`
	StderrBytes       int64    `json:"stderr_bytes"`
	StderrLines       int      `json:"stderr_lines"`
	StderrSample      []string `json:"stderr_sample"`
	BoundBytes        int64    `json:"bound_bytes"`
	StdoutClean       bool     `json:"stdout_clean"`
	BoundOK           bool     `json:"bound_ok"`
	Transcript        string   `json:"transcript,omitempty"`
	TranscriptKept    bool     `json:"transcript_not_leaked"`
	IPCJSONOK         bool     `json:"ipc_json_ok"`
	IPCAudioOK        bool     `json:"ipc_audio_ok"`
	IPCJSONFrames     int      `json:"ipc_json_frames"`
	IPCAudioFrames    int      `json:"ipc_audio_frames"`
	IPCLogBytes       int64    `json:"ipc_log_bytes"`
	PollutionDetected bool     `json:"stdout_pollution_detected"`
	PollutionError    string   `json:"stdout_pollution_error,omitempty"`
	VADSegments       int      `json:"vad_segments"`
	NativeVersion     string   `json:"native_version"`
	ASRAvailable      bool     `json:"asr_available"`
	Notes             []string `json:"notes,omitempty"`
}

func main() {
	cfg := parseFlags()

	// The marker separates the output of the dynamic loader from the output
	// of the redirected streams.
	fmt.Fprintln(os.Stderr, startMarker)

	capture, err := newCapture(cfg.keepCapture)
	if err != nil {
		fail(err)
	}
	if err := capture.redirect(); err != nil {
		fail(err)
	}

	res := report{
		WorkloadSeconds: cfg.seconds,
		BoundBytes:      cfg.boundBytes,
		NativeVersion:   sherpa.GetVersion(),
	}

	// The native objects are created while the streams are redirected, so
	// every byte the library writes is captured.
	detector, cleanup, err := newDetector(cfg)
	if err != nil {
		cleanup()
		capture.restore()
		res.Notes = append(res.Notes, "the native detector could not be created: "+err.Error())
		stdout, stderr, lines := capture.read()
		res.StdoutBytes = stdout
		res.StderrBytes = stderr
		res.StderrLines = lines
		res.StdoutClean = stdout == 0
		res.BoundOK = stderr <= cfg.boundBytes
		finish(capture, res)
	}

	// The native workload runs in the background while the IPC frames travel
	// over a socket pair, so the frames have to survive a noisy native
	// library.
	quit := make(chan struct{})
	finished := make(chan struct{})
	workloadCh := make(chan workloadResult, 1)
	go func() {
		segments, err := runWorkload(detector, cfg, quit)
		workloadCh <- workloadResult{segments: segments, err: err}
		close(finished)
	}()

	before := capture.stderrSize()
	jsonFrames, audioFrames, jsonOK, audioOK, err := ipcLoop(finished)
	res.IPCJSONFrames = jsonFrames
	res.IPCAudioFrames = audioFrames
	res.IPCJSONOK = jsonOK
	res.IPCAudioOK = audioOK
	res.IPCLogBytes = capture.stderrSize() - before
	workload := <-workloadCh
	res.VADSegments = workload.segments
	if workload.err != nil {
		res.Notes = append(res.Notes, "the native workload failed: "+workload.err.Error())
	}
	cleanup()

	// The negative control shows that a byte on the standard output really
	// breaks the frame stream of the stdio transport, so the check for an
	// empty standard output is not vacuous.
	res.PollutionDetected, res.PollutionError = stdoutPollutionBreaksFrame()

	// The transcription runs last, so that its text can be searched in the
	// captured log.
	transcript, err := transcribe(cfg)
	if err != nil {
		res.Notes = append(res.Notes, "the transcription was skipped: "+err.Error())
	} else {
		res.Transcript = transcript
		res.ASRAvailable = true
	}

	capture.restore()

	stdout, stderr, lines := capture.read()
	res.StdoutBytes = stdout
	res.StderrBytes = stderr
	res.StderrLines = lines
	res.StderrSample = capture.sample(8)
	res.StdoutClean = stdout == 0
	res.BoundOK = stderr <= cfg.boundBytes
	if transcript != "" {
		res.TranscriptKept = !strings.Contains(stderrText(capture), transcript)
	}
	finish(capture, res)
}

// parseFlags reads the options of the probe.
func parseFlags() config {
	cache := os.Getenv("VOXKITE_MODEL_CACHE")
	if cache == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			cache = filepath.Join(home, "Library", "Caches", "voxkite", "models")
		}
	}
	var cfg config
	flag.StringVar(&cfg.vadModel, "vad-model", filepath.Join(cache, "silero-vad", "silero_vad.onnx"),
		"path of the Silero VAD model")
	flag.StringVar(&cfg.sensevoiceDir, "sensevoice-dir", filepath.Join(cache, "sensevoice-int8-2024-07-17"),
		"directory of the SenseVoice model and its tokens")
	flag.StringVar(&cfg.wav, "wav", filepath.Join(cache, "fixtures", "test_silero_vad.wav"),
		"path of the recording that feeds the workload")
	flag.Float64Var(&cfg.seconds, "seconds", 10, "length of the native workload in seconds")
	flag.Int64Var(&cfg.boundBytes, "max-log-bytes", 1<<18, "maximum number of log bytes of the workload")
	flag.StringVar(&cfg.keepCapture, "keep-capture", "", "directory that keeps the captured streams")
	flag.Parse()
	return cfg
}

// newDetector creates the native voice activity detector.
//
// The debug flag of the model configuration turns the native log on at full
// verbosity, and the small ring buffer makes the native library warn about
// every sample that does not fit into it.
func newDetector(cfg config) (*sherpa.VoiceActivityDetector, func(), error) {
	if _, err := os.Stat(cfg.vadModel); err != nil {
		return nil, func() {}, err
	}
	model := sherpa.VadModelConfig{
		SileroVad: sherpa.SileroVadModelConfig{
			Model:              cfg.vadModel,
			Threshold:          0.5,
			MinSilenceDuration: 0.5,
			MinSpeechDuration:  0.25,
			WindowSize:         vadWindowSamples,
			MaxSpeechDuration:  30,
		},
		SampleRate: sampleRate,
		NumThreads: 1,
		Provider:   "cpu",
		Debug:      1,
	}
	detector := sherpa.NewVoiceActivityDetector(&model, 1)
	if detector == nil {
		return nil, func() {}, fmt.Errorf("the native detector could not be created")
	}
	return detector, func() { sherpa.DeleteVoiceActivityDetector(detector) }, nil
}

// workloadResult is the outcome of the native workload.
type workloadResult struct {
	segments int
	err      error
}

// runWorkload feeds the recording into the detector until the requested
// length is reached and returns the number of speech segments it found.
//
// The workload stops early when quit is closed.
func runWorkload(detector *sherpa.VoiceActivityDetector, cfg config, quit <-chan struct{}) (int, error) {
	wave := sherpa.ReadWave(cfg.wav)
	if wave == nil || len(wave.Samples) == 0 {
		return 0, fmt.Errorf("the recording %s could not be read", cfg.wav)
	}
	target := int(cfg.seconds * sampleRate)
	fed := 0
	segments := 0
	for fed < target {
		select {
		case <-quit:
			return segments, nil
		default:
		}
		end := fed + vadWindowSamples
		if end > len(wave.Samples) {
			end = len(wave.Samples)
		}
		detector.AcceptWaveform(wave.Samples[fed:end])
		fed = end
		for !detector.IsEmpty() {
			detector.Front()
			detector.Pop()
			segments++
		}
		if fed == len(wave.Samples) {
			// The recording is shorter than the workload, so it is fed
			// again from the beginning.
			fed = 0
		}
	}
	detector.Flush()
	for !detector.IsEmpty() {
		detector.Front()
		detector.Pop()
		segments++
	}
	return segments, nil
}

// transcribe decodes the recording with the SenseVoice model and returns the
// transcript text.
func transcribe(cfg config) (string, error) {
	model := filepath.Join(cfg.sensevoiceDir, "model.int8.onnx")
	tokens := filepath.Join(cfg.sensevoiceDir, "tokens.txt")
	if _, err := os.Stat(model); err != nil {
		return "", err
	}
	if _, err := os.Stat(tokens); err != nil {
		return "", err
	}
	recognizerCfg := sherpa.OfflineRecognizerConfig{
		FeatConfig: sherpa.FeatureConfig{
			SampleRate: sampleRate,
			FeatureDim: 80,
		},
		ModelConfig: sherpa.OfflineModelConfig{
			SenseVoice: sherpa.OfflineSenseVoiceModelConfig{
				Model:                       model,
				Language:                    "auto",
				UseInverseTextNormalization: 1,
			},
			Tokens:     tokens,
			NumThreads: 1,
			Provider:   "cpu",
		},
		DecodingMethod: "greedy_search",
	}
	recognizer := sherpa.NewOfflineRecognizer(&recognizerCfg)
	if recognizer == nil {
		return "", fmt.Errorf("the native recognizer could not be created")
	}
	defer sherpa.DeleteOfflineRecognizer(recognizer)

	wave := sherpa.ReadWave(cfg.wav)
	if wave == nil || len(wave.Samples) == 0 {
		return "", fmt.Errorf("the recording %s could not be read", cfg.wav)
	}
	stream := sherpa.NewOfflineStream(recognizer)
	defer sherpa.DeleteOfflineStream(stream)
	stream.AcceptWaveform(sampleRate, wave.Samples)
	recognizer.Decode(stream)
	result := stream.GetResult()
	if result == nil {
		return "", fmt.Errorf("the native recognizer returned no result")
	}
	return strings.TrimSpace(result.Text), nil
}

// stdoutPollutionBreaksFrame shows that a byte that a native library writes
// into the frame stream of the stdio transport destroys the frame.
//
// The stream is a pipe that stands for the standard output of the worker.
// The first two bytes of a frame, one stray byte and the rest of the frame
// are written in that order, which is what happens when the native library
// writes to the standard output while the worker sends a frame. The reader
// must reject the result.
func stdoutPollutionBreaksFrame() (bool, string) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return false, err.Error()
	}
	defer reader.Close()

	envelope, err := protocol.NewEnvelope(protocol.CmdHello,
		map[string]any{"version": protocol.Version})
	if err != nil {
		return false, err.Error()
	}
	envelope.RequestID = "11111111-2222-3333-4444-555555555555"

	var frame bytes.Buffer
	if err := ipc.WriteJSONFrame(&frame, envelope); err != nil {
		return false, err.Error()
	}
	raw := frame.Bytes()
	if len(raw) < 3 {
		return false, "the frame is too short"
	}
	if _, err := writer.Write(raw[:2]); err != nil {
		return false, err.Error()
	}
	if _, err := writer.Write([]byte{'x'}); err != nil {
		return false, err.Error()
	}
	if _, err := writer.Write(raw[2:]); err != nil {
		return false, err.Error()
	}
	// The writer is closed, so the reader sees the end of the stream instead
	// of waiting for bytes that never arrive.
	if err := writer.Close(); err != nil {
		return false, err.Error()
	}

	if _, err := ipc.ReadFrame(reader); err != nil {
		return true, err.Error()
	}
	return false, "the polluted frame was accepted"
}

// ipcLoop sends JSON frames and audio frames over a Unix socket pair until
// the native workload is over, and reports how many frames arrived unchanged.
//
// The native library keeps running while the frames travel, so a frame that
// is corrupted by the native log would be counted as a failure.
func ipcLoop(finished <-chan struct{}) (jsonFrames, audioFrames int, jsonOK, audioOK bool, err error) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		return 0, 0, false, false, err
	}
	local := os.NewFile(uintptr(fds[0]), "ipc-local")
	remote := os.NewFile(uintptr(fds[1]), "ipc-remote")
	defer remote.Close()

	conn := ipc.NewConn(local, 0)
	defer conn.Close()

	pcm := make([]byte, 320)
	for i := range pcm {
		pcm[i] = byte(i)
	}

	for seq := uint64(1); ; seq++ {
		select {
		case <-finished:
			return jsonFrames, audioFrames, jsonOK, audioOK, nil
		default:
		}

		envelope, err := protocol.NewEnvelope(protocol.CmdHello,
			map[string]any{"version": protocol.Version})
		if err != nil {
			return jsonFrames, audioFrames, jsonOK, audioOK, err
		}
		envelope.RequestID = "11111111-2222-3333-4444-555555555555"
		if err := conn.SendJSON(envelope); err != nil {
			return jsonFrames, audioFrames, jsonOK, audioOK, err
		}
		frame, err := ipc.ReadFrame(remote)
		if err != nil {
			return jsonFrames, audioFrames, jsonOK, audioOK, err
		}
		if frame.Kind != ipc.KindJSON || len(frame.JSON) == 0 {
			return jsonFrames, audioFrames, false, audioOK, fmt.Errorf("the JSON frame arrived damaged")
		}
		jsonFrames++
		jsonOK = true

		audio := ipc.AudioFrame{
			SessionID:   [16]byte{1, 2, 3, 4},
			Seq:         seq,
			StartSample: seq * 160,
			PCM:         pcm,
		}
		if err := conn.SendAudio(audio); err != nil {
			return jsonFrames, audioFrames, jsonOK, audioOK, err
		}
		audioFrame, err := ipc.ReadFrame(remote)
		if err != nil {
			return jsonFrames, audioFrames, jsonOK, audioOK, err
		}
		if audioFrame.Kind != ipc.KindAudio ||
			audioFrame.Audio.Seq != audio.Seq ||
			audioFrame.Audio.StartSample != audio.StartSample ||
			len(audioFrame.Audio.PCM) != len(pcm) {
			return jsonFrames, audioFrames, jsonOK, false, fmt.Errorf("the audio frame arrived damaged")
		}
		audioFrames++
		audioOK = true

		time.Sleep(time.Millisecond)
	}
}

// finish writes the report and returns the exit code of the probe.
func finish(capture *capture, res report) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(os.Stderr, "hygiene: cannot write the report: %v\n", err)
		os.Exit(2)
	}
	capture.cleanup()
	if !res.StdoutClean || !res.BoundOK || !res.IPCJSONOK || !res.IPCAudioOK {
		os.Exit(1)
	}
}

// fail writes an error to the standard error and stops the probe.
func fail(err error) {
	fmt.Fprintf(os.Stderr, "hygiene: ERROR: %v\n", err)
	os.Exit(2)
}

// capture redirects the standard output and the standard error of the
// process into two files.
type capture struct {
	dir       string
	stdout    *os.File
	stderr    *os.File
	savedOut  int
	savedErr  int
	keep      bool
	ownStdout bool
}

// newCapture creates the two capture files.
func newCapture(keep string) (*capture, error) {
	dir := keep
	own := false
	if dir == "" {
		var err error
		dir, err = os.MkdirTemp("", "voxkite-hygiene-")
		if err != nil {
			return nil, err
		}
		own = true
	} else if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	c := &capture{dir: dir, keep: keep != "", ownStdout: own}
	var err error
	c.stdout, err = os.Create(filepath.Join(dir, "stdout.log"))
	if err != nil {
		return nil, err
	}
	c.stderr, err = os.Create(filepath.Join(dir, "stderr.log"))
	if err != nil {
		return nil, err
	}
	return c, nil
}

// redirect points the standard output and the standard error at the capture
// files.
func (c *capture) redirect() error {
	var err error
	c.savedOut, err = syscall.Dup(1)
	if err != nil {
		return err
	}
	c.savedErr, err = syscall.Dup(2)
	if err != nil {
		return err
	}
	if err := syscall.Dup2(int(c.stdout.Fd()), 1); err != nil {
		return err
	}
	if err := syscall.Dup2(int(c.stderr.Fd()), 2); err != nil {
		return err
	}
	return nil
}

// restore puts the original standard output and standard error back.
func (c *capture) restore() {
	if c.savedOut > 0 {
		_ = syscall.Dup2(c.savedOut, 1)
	}
	if c.savedErr > 0 {
		_ = syscall.Dup2(c.savedErr, 2)
	}
}

// read returns the number of bytes and the number of lines of the captured
// streams.
func (c *capture) read() (int64, int64, int) {
	stdout := fileSize(c.stdout)
	stderr := fileSize(c.stderr)
	return stdout, stderr, lineCount(c.stderr)
}

// sample returns the first lines of the captured standard error.
func (c *capture) sample(n int) []string {
	data, err := os.ReadFile(c.stderr.Name())
	if err != nil {
		return nil
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return lines
}

// stderrSize returns the number of bytes that the captured standard error
// holds at this moment.
func (c *capture) stderrSize() int64 {
	return fileSize(c.stderr)
}

// cleanup closes the capture files and removes the temporary directory.
func (c *capture) cleanup() {
	c.stdout.Close()
	c.stderr.Close()
	if c.ownStdout && !c.keep {
		os.RemoveAll(c.dir)
	}
}

// fileSize returns the number of bytes of a file.
func fileSize(f *os.File) int64 {
	info, err := f.Stat()
	if err != nil {
		return 0
	}
	return info.Size()
}

// lineCount returns the number of lines of a file.
func lineCount(f *os.File) int {
	data, err := os.ReadFile(f.Name())
	if err != nil {
		return 0
	}
	if len(data) == 0 {
		return 0
	}
	return strings.Count(strings.TrimRight(string(data), "\n"), "\n") + 1
}

// stderrText returns the captured standard error as text.
func stderrText(c *capture) string {
	data, err := os.ReadFile(c.stderr.Name())
	if err != nil {
		return ""
	}
	return string(data)
}
