package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sampleStdout = `audio: /tmp/en.wav
  samples:    114432
  duration:   7.152 s
  sample rate 16000 Hz mono float32
model: /tmp/model.gguf -> ok
  backend:    CPU
  name:       SenseVoice Small
  license:    FunASR-Model-License-1.1
  max audio:  30.0 s
run: ok
text: the tribal chieftain called for the boy
detected-language: en
  realtime:   6x (1119.6 ms for 7.2 s)
`

const sampleStderr = `[info] timings: load=317.43 ms  mel=22.78 ms  encode=1092.56 ms  decode=4.22 ms
`

func TestParseIntoExtractsTextLanguageAndTimings(t *testing.T) {
	var res Result
	parseInto(&res, splitLines(sampleStdout), splitLines(sampleStderr))

	if res.Text != "the tribal chieftain called for the boy" {
		t.Errorf("Text = %q, want the transcript line", res.Text)
	}
	if res.DetectedLanguage != "en" {
		t.Errorf("DetectedLanguage = %q, want en", res.DetectedLanguage)
	}
	if got, want := res.AudioDurationMS, 7152.0; got != want {
		t.Errorf("AudioDurationMS = %v, want %v", got, want)
	}
	if got, want := res.LoadMS, 317.43; got != want {
		t.Errorf("LoadMS = %v, want %v", got, want)
	}
	if got, want := res.DecodeMS, 1119.6; got != want {
		t.Errorf("DecodeMS = %v, want %v", got, want)
	}
}

func TestRTFIsTheDecodeTimeOverTheAudioDuration(t *testing.T) {
	res := Result{AudioDurationMS: 1000, DecodeMS: 250}
	if got := res.RTF(); got != 0.25 {
		t.Errorf("RTF() = %v, want 0.25", got)
	}
	empty := Result{}
	if got := empty.RTF(); got != 0 {
		t.Errorf("RTF() = %v, want 0 for an empty result", got)
	}
}

func TestRunRejectsAnIncompleteConfig(t *testing.T) {
	ctx := context.Background()
	if _, err := Run(ctx, Config{}); err == nil {
		t.Error("Run with an empty config returned no error")
	}
	if _, err := Run(ctx, Config{Binary: "x"}); err == nil {
		t.Error("Run without a model returned no error")
	}
	if _, err := Run(ctx, Config{Binary: "x", Model: "y"}); err == nil {
		t.Error("Run without an audio path returned no error")
	}
}

func TestRunReportsANonZeroExitCode(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no shell available")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fail.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexit 3\n"), 0o755); err != nil {
		t.Fatalf("write the script: %v", err)
	}
	res, err := Run(context.Background(), Config{Binary: script, Model: "m", WAV: "w"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.ExitCode != 3 {
		t.Errorf("ExitCode = %d, want 3", res.ExitCode)
	}
}

func TestRunCapturesTheToolOutput(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "tool.sh")
	body := "#!/bin/sh\necho \"text: hello world\"\necho \"detected-language: en\"\necho \"  realtime:   6x (600.0 ms for 7.2 s)\"\necho \"[info] timings: load=300.00 ms  mel=20.00 ms  encode=500.00 ms  decode=80.00 ms\" >&2\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write the script: %v", err)
	}
	res, err := Run(context.Background(), Config{Binary: script, Model: "m", WAV: "w"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Text != "hello world" {
		t.Errorf("Text = %q, want hello world", res.Text)
	}
	if res.DetectedLanguage != "en" {
		t.Errorf("DetectedLanguage = %q, want en", res.DetectedLanguage)
	}
	if res.ExitCode != 0 {
		t.Errorf("ExitCode = %d, want 0", res.ExitCode)
	}
	if res.WallMS <= 0 {
		t.Errorf("WallMS = %v, want a positive wall time", res.WallMS)
	}
}

func TestParseIntoIgnoresATimingLineWithoutEveryPhase(t *testing.T) {
	var res Result
	stderr := []string{"[info] timings: load=10.00 ms  decode=4.00 ms"}
	parseInto(&res, nil, stderr)

	if res.LoadMS != 10.0 {
		t.Errorf("LoadMS = %v, want 10", res.LoadMS)
	}
	if res.DecodeMS != 0 {
		t.Errorf("DecodeMS = %v, want 0 for a line without mel and encode", res.DecodeMS)
	}
}

func TestParseIntoSumsEveryPhaseOfTheTimingLine(t *testing.T) {
	var res Result
	stderr := []string{"[info] timings: load=317.43 ms  mel=22.78 ms  encode=1092.56 ms  decode=4.22 ms"}
	parseInto(&res, nil, stderr)

	want := 22.78 + 1092.56 + 4.22
	if res.DecodeMS != want {
		t.Errorf("DecodeMS = %v, want %v", res.DecodeMS, want)
	}
}

func TestReadLinesReportsAReadFailure(t *testing.T) {
	lines, err := readLines(&failingReader{head: "text: hello\n"})
	if err == nil {
		t.Fatal("readLines returned no error for a failing reader")
	}
	if !strings.Contains(err.Error(), "boom") {
		t.Errorf("error = %v, want it to wrap the reader failure", err)
	}
	if len(lines) != 1 || lines[0] != "text: hello" {
		t.Errorf("lines = %q, want the line read before the failure", lines)
	}
}

func TestReadLinesReportsAnOversizedLine(t *testing.T) {
	huge := strings.Repeat("x", 5*1024*1024)
	if _, err := readLines(strings.NewReader(huge)); err == nil {
		t.Fatal("readLines returned no error for a line beyond the buffer")
	}
}

func TestRunReportsAReadFailure(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "tool.sh")
	body := "#!/bin/sh\nawk 'BEGIN { while (i++ < 5000000) printf \"x\" }'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write the script: %v", err)
	}
	if _, err := Run(context.Background(), Config{Binary: script, Model: "m", WAV: "w"}); err == nil {
		t.Fatal("Run returned no error for an unreadable tool output")
	}
}

// failingReader yields one chunk and then fails.
type failingReader struct {
	head string
	done bool
}

func (f *failingReader) Read(p []byte) (int, error) {
	if f.done {
		return 0, errors.New("boom")
	}
	f.done = true
	return copy(p, f.head), nil
}

// splitLines splits a captured output into lines.
func splitLines(s string) []string {
	var lines []string
	for _, line := range splitOn(s, "\n") {
		lines = append(lines, line)
	}
	return lines
}

// splitOn splits a string on a separator.
func splitOn(s, sep string) []string {
	var out []string
	start := 0
	for {
		i := indexOf(s[start:], sep)
		if i < 0 {
			out = append(out, s[start:])
			return out
		}
		out = append(out, s[start:start+i])
		start = start + i + len(sep)
	}
}

// indexOf returns the index of the first occurrence of sub, or -1.
func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
