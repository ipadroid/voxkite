// Package harness drives the upstream transcribe.cpp command line tool as an
// external subprocess and measures it. It is an experiment of the feasibility
// task G26-1. It is never part of the product build.
//
// The harness deliberately shells out to the "transcribe-cli" binary instead of
// linking the native library through cgo. The upstream ABI is documented as
// unstable across 0.x minor releases, and a subprocess boundary keeps the
// experiment free of any cgo dependency while the route is still under
// evaluation.
package harness

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"time"
)

// Config describes one transcribe.cpp invocation.
type Config struct {
	// Binary is the path of the transcribe-cli executable.
	Binary string
	// Model is the path of the GGUF model file.
	Model string
	// WAV is the path of the 16 kHz mono PCM WAV file to transcribe.
	WAV string
	// Threads is the CPU thread count handed to the tool. Zero means the
	// tool default, which is every core.
	Threads int
	// Language is the BCP-47-ish language hint. An empty string lets the
	// model detect the language.
	Language string
	// ITN enables inverse text normalisation.
	ITN bool
	// Repeat is the number of decode repetitions in one process.
	Repeat int
}

// Result holds what one invocation produced.
type Result struct {
	// Text is the transcript the tool printed.
	Text string
	// DetectedLanguage is the language the tool reported, if any.
	DetectedLanguage string
	// AudioDurationMS is the duration of the input audio in milliseconds,
	// as reported by the tool.
	AudioDurationMS float64
	// DecodeMS is the tool reported total decode time in milliseconds. It
	// covers mel, encode and decode of the last repetition.
	DecodeMS float64
	// LoadMS is the tool reported model load time in milliseconds.
	LoadMS float64
	// WallMS is the wall time of the whole process, measured by the
	// harness. It includes the process start and the model load.
	WallMS float64
	// ExitCode is the exit status of the process.
	ExitCode int
}

// RTF returns the real time factor of the decode: the decode time divided
// by the audio duration. A value below one means the decode was faster
// than real time.
func (r Result) RTF() float64 {
	if r.AudioDurationMS <= 0 {
		return 0
	}
	return r.DecodeMS / r.AudioDurationMS
}

var (
	reTextRe     = regexp.MustCompile(`^text: (.*)$`)
	reLangRe     = regexp.MustCompile(`^detected-language: (.*)$`)
	reDurationRe = regexp.MustCompile(`^\s*duration:\s+([0-9.]+) s`)
	reRealtimeRe = regexp.MustCompile(`^\s*realtime:\s+\S+ \(([0-9.]+) ms for ([0-9.]+) s\)`)
	reTimingRe   = regexp.MustCompile(`load=([0-9.]+) ms`)
	reTimingMel  = regexp.MustCompile(`mel=([0-9.]+) ms`)
	reTimingEnc  = regexp.MustCompile(`encode=([0-9.]+) ms`)
	reTimingDec  = regexp.MustCompile(`decode=([0-9.]+) ms`)
)

// Run executes the transcribe.cpp tool once and parses its output.
//
// The process is started with a context, so a cancelled context kills the
// tool instead of leaking it.
func Run(ctx context.Context, cfg Config) (Result, error) {
	if cfg.Binary == "" {
		return Result{}, errors.New("harness: the tool binary path is empty")
	}
	if cfg.Model == "" {
		return Result{}, errors.New("harness: the model path is empty")
	}
	if cfg.WAV == "" {
		return Result{}, errors.New("harness: the audio path is empty")
	}

	args := []string{"-m", cfg.Model}
	if cfg.Threads > 0 {
		args = append(args, "--threads", strconv.Itoa(cfg.Threads))
	}
	if cfg.Language != "" {
		args = append(args, "--language", cfg.Language)
	}
	if cfg.ITN {
		args = append(args, "--itn")
	}
	if cfg.Repeat > 1 {
		args = append(args, "--repeat", strconv.Itoa(cfg.Repeat))
	}
	args = append(args, cfg.WAV)

	cmd := exec.CommandContext(ctx, cfg.Binary, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Result{}, fmt.Errorf("harness: stdout pipe: %w", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Result{}, fmt.Errorf("harness: stderr pipe: %w", err)
	}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, fmt.Errorf("harness: start: %w", err)
	}

	type readResult struct {
		lines []string
		err   error
	}
	outCh := make(chan readResult, 1)
	errCh := make(chan readResult, 1)
	go func() {
		lines, err := readLines(stdout)
		outCh <- readResult{lines: lines, err: err}
	}()
	go func() {
		lines, err := readLines(stderr)
		errCh <- readResult{lines: lines, err: err}
	}()
	out := <-outCh
	errOut := <-errCh
	waitErr := cmd.Wait()
	wall := time.Since(start)

	res := Result{WallMS: float64(wall.Microseconds()) / 1000.0}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
		} else {
			res.ExitCode = -1
		}
	}
	parseInto(&res, out.lines, errOut.lines)
	if out.err != nil {
		return res, out.err
	}
	if errOut.err != nil {
		return res, errOut.err
	}
	return res, nil
}

// readLines reads every line of the reader. A read failure is reported
// instead of being dropped, so a truncated or oversized tool output never
// looks like a complete one.
func readLines(r interface{ Read([]byte) (int, error) }) ([]string, error) {
	var lines []string
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		lines = append(lines, scanner.Text())
	}
	if err := scanner.Err(); err != nil {
		// Drain the rest so the tool never blocks on a full pipe while the
		// caller waits for it to exit.
		if _, drainErr := io.Copy(io.Discard, r); drainErr != nil {
			return lines, fmt.Errorf("harness: read the tool output: %w (drain: %v)", err, drainErr)
		}
		return lines, fmt.Errorf("harness: read the tool output: %w", err)
	}
	return lines, nil
}

// parseInto fills the result from the tool output.
func parseInto(res *Result, outLines, errLines []string) {
	for _, line := range outLines {
		if m := reTextRe.FindStringSubmatch(line); m != nil {
			res.Text = m[1]
			continue
		}
		if m := reLangRe.FindStringSubmatch(line); m != nil {
			res.DetectedLanguage = m[1]
			continue
		}
		if m := reDurationRe.FindStringSubmatch(line); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				res.AudioDurationMS = v * 1000
			}
			continue
		}
		if m := reRealtimeRe.FindStringSubmatch(line); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil {
				res.DecodeMS = v
			}
			if v, err := strconv.ParseFloat(m[2], 64); err == nil && res.AudioDurationMS == 0 {
				res.AudioDurationMS = v * 1000
			}
			continue
		}
	}
	for _, line := range errLines {
		if reTimingRe.MatchString(line) {
			res.LoadMS = firstFloat(reTimingRe, line)
		}
		// The decode timing line carries mel, encode and decode. The sum
		// is the total decode time the tool reports. A line that does not
		// carry all three phases is not a decode timing line, so it never
		// contributes a partial sum.
		if res.DecodeMS == 0 &&
			reTimingMel.MatchString(line) &&
			reTimingEnc.MatchString(line) &&
			reTimingDec.MatchString(line) {
			res.DecodeMS = firstFloat(reTimingMel, line) +
				firstFloat(reTimingEnc, line) +
				firstFloat(reTimingDec, line)
		}
	}
}

// firstFloat returns the first capture group of re in line as a float. A
// line that does not match, or whose value does not parse, yields zero.
func firstFloat(re *regexp.Regexp, line string) float64 {
	m := re.FindStringSubmatch(line)
	if m == nil {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	return v
}
