package main

import (
	"bytes"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// The catalog of the repository, relative to the package directory.
const catalogRelativePath = "../../models/catalog.json"

// writeWAV writes a WAV file that holds one second of silence, one second of
// tone and one second of silence.
func writeWAV(t *testing.T, dir string) string {
	t.Helper()
	const rate = 16000
	const second = 16000
	samples := make([]float32, 0, 3*second)
	for i := 0; i < second; i++ {
		samples = append(samples, 0)
	}
	for i := 0; i < second; i++ {
		samples = append(samples, float32(0.5*math.Sin(2*math.Pi*440*float64(i)/float64(rate))))
	}
	for i := 0; i < second; i++ {
		samples = append(samples, 0)
	}
	path := filepath.Join(dir, "demo.wav")
	file, err := os.Create(path)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer file.Close()
	writer, err := audio.NewWAVWriter(file, rate, 1)
	if err != nil {
		t.Fatalf("NewWAVWriter: %v", err)
	}
	if err := writer.WriteFloat32(samples); err != nil {
		t.Fatalf("WriteFloat32: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return path
}

// mockArgs returns the arguments that select the mock providers.
func mockArgs(t *testing.T, dir string) []string {
	t.Helper()
	return []string{"--asr-provider", "mock", "--vad-provider", "mock", "--model-cache", filepath.Join(dir, "cache")}
}

func TestRunRejectsAnUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"frobnicate"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "unknown command") {
		t.Errorf("stderr = %q, want it to name the unknown command", stderr.String())
	}
}

func TestRunWithoutArgumentsIsAUsageError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
}

func TestRunPrintsTheVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"version"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d", code, exitOK)
	}
	if !strings.Contains(stdout.String(), "voxkite") {
		t.Errorf("stdout = %q, want it to name the program", stdout.String())
	}
}

func TestSplitArgs(t *testing.T) {
	cases := []struct {
		name       string
		args       []string
		positional []string
		flags      []string
	}{
		{
			name:       "a flag after the file",
			args:       []string{"demo.wav", "--mode", "raw"},
			positional: []string{"demo.wav"},
			flags:      []string{"--mode", "raw"},
		},
		{
			name:       "a flag before the file",
			args:       []string{"--mode", "raw", "demo.wav"},
			positional: []string{"demo.wav"},
			flags:      []string{"--mode", "raw"},
		},
		{
			name:       "a flag with an equal sign",
			args:       []string{"demo.wav", "--mode=raw"},
			positional: []string{"demo.wav"},
			flags:      []string{"--mode=raw"},
		},
		{
			name:       "the end of the flags",
			args:       []string{"--mode", "raw", "--", "demo.wav"},
			positional: []string{"demo.wav"},
			flags:      []string{"--mode", "raw"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			positional, flags := splitArgs(tc.args)
			if strings.Join(positional, ",") != strings.Join(tc.positional, ",") {
				t.Errorf("positional = %v, want %v", positional, tc.positional)
			}
			if strings.Join(flags, ",") != strings.Join(tc.flags, ",") {
				t.Errorf("flags = %v, want %v", flags, tc.flags)
			}
		})
	}
}

func TestTranscribeWithTheMockProviders(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	args := append([]string{"transcribe", path}, mockArgs(t, dir)...)
	args = append(args, "--mode", "raw")
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) == "" {
		t.Fatal("the command wrote no transcript")
	}
	if !strings.Contains(stderr.String(), "synthetic") {
		t.Errorf("stderr = %q, want it to warn that the transcript is synthetic", stderr.String())
	}
}

func TestTranscribeWritesJSON(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	args := append([]string{"transcribe", path}, mockArgs(t, dir)...)
	args = append(args, "--format", "json")
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	var output transcribeOutput
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatalf("the output is not JSON: %v (%q)", err, stdout.String())
	}
	if output.SchemaVersion != 1 {
		t.Errorf("the schema version is %d, want 1", output.SchemaVersion)
	}
	if output.File != path {
		t.Errorf("the file is %q, want %q", output.File, path)
	}
	if !output.Synthetic {
		t.Error("the output does not mark the transcript as synthetic")
	}
	if output.Transcript.RawText == "" {
		t.Error("the transcript holds no raw text")
	}
	if output.Transcript.SelectedText != output.Transcript.RawText {
		t.Errorf("the selected text %q differs from the raw text", output.Transcript.SelectedText)
	}
}

func TestTranscribeRefusesANonRawAssessment(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	args := append([]string{"transcribe", path}, mockArgs(t, dir)...)
	args = append(args, "--purpose", "assessment", "--mode", "fast")
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "ASSESSMENT_POLICY") {
		t.Errorf("stderr = %q, want it to name the assessment policy", stderr.String())
	}
}

func TestTranscribeKeepsTheRawTextOfAnAssessment(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	args := append([]string{"transcribe", path}, mockArgs(t, dir)...)
	args = append(args, "--purpose", "assessment", "--mode", "raw", "--format", "json")
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitOK, stderr.String())
	}
	var output transcribeOutput
	if err := json.Unmarshal(stdout.Bytes(), &output); err != nil {
		t.Fatalf("the output is not JSON: %v", err)
	}
	if output.Transcript.Purpose != "assessment" {
		t.Errorf("the purpose is %q, want assessment", output.Transcript.Purpose)
	}
	if output.Transcript.NormalizedText != "" || output.Transcript.RewrittenText != "" {
		t.Errorf("the assessment produced a processed text: %+v", output.Transcript)
	}
	if output.Transcript.SelectedText != output.Transcript.RawText {
		t.Error("the selected text differs from the raw text")
	}
}

// TestTranscribeSaysThatTheModelIsNotInstalled checks that the command fails
// clearly when the model of the catalog is not installed.
//
// The Silero detection is the provider of the sherpa runtime (G06-3, G06-4),
// so the command no longer refuses the provider at the startup: it fails when
// the model is missing. What matters is that the command never pretends to
// have recognised the audio.
func TestTranscribeSaysThatTheModelIsNotInstalled(t *testing.T) {
	dir := t.TempDir()
	path := writeWAV(t, dir)
	args := []string{"transcribe", path, "--model-cache", filepath.Join(dir, "cache"),
		"--catalog", filepath.Join(catalogRelativePath)}
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	if code != exitFailure {
		t.Fatalf("exit code = %d, want %d (stderr=%q)", code, exitFailure, stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != "" {
		t.Errorf("stdout = %q, want it to stay empty", stdout.String())
	}
	if !strings.Contains(stderr.String(), "MODEL_NOT_FOUND") {
		t.Errorf("stderr = %q, want it to name the missing model", stderr.String())
	}
}

func TestTranscribeRefusesAMissingFile(t *testing.T) {
	dir := t.TempDir()
	args := append([]string{"transcribe", filepath.Join(dir, "missing.wav")}, mockArgs(t, dir)...)
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
}

func TestTranscribeRefusesAFileThatIsNotAWAV(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "broken.wav")
	if err := os.WriteFile(path, []byte("this is not a wav file"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	args := append([]string{"transcribe", path}, mockArgs(t, dir)...)
	var stdout, stderr bytes.Buffer
	if code := run(args, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stderr.String(), "INVALID_ARGUMENT") {
		t.Errorf("stderr = %q, want it to name the invalid argument", stderr.String())
	}
}

func TestTranscribeNeedsExactlyOneFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"transcribe"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
}

// TestDoctorReportsTheProviders checks that the doctor reports the state of
// the two models of the catalog.
//
// The doctor reports the error of the load of a model, never the capability
// table (ADR 0001-M). The code of that error depends on the build, so the
// build specific assertions live in the files that carry the build tag.
func TestDoctorReportsTheProviders(t *testing.T) {
	dir := t.TempDir()
	args := []string{"doctor", "--model-cache", filepath.Join(dir, "cache"),
		"--catalog", filepath.Join(catalogRelativePath), "--format", "json"}
	var stdout, stderr bytes.Buffer
	run(args, &stdout, &stderr)
	report := decodeDoctorReport(t, stdout.Bytes())
	if report.Runtime != "embedded" {
		t.Errorf("the runtime is %q, want embedded", report.Runtime)
	}
	if len(report.Models) != 2 {
		t.Fatalf("the report holds %d models, want 2", len(report.Models))
	}
	for _, m := range report.Models {
		if m.Available {
			t.Errorf("the model %q is reported as available, want it to be unavailable", m.ID)
		}
		if m.Reason == "" {
			t.Errorf("the model %q has no reason", m.ID)
		}
		if m.Code == "" {
			t.Errorf("the model %q has no code, want the code of the error of the load", m.ID)
		}
	}
}

// decodeDoctorReport decodes the report of the doctor.
func decodeDoctorReport(t *testing.T, raw []byte) doctorReport {
	t.Helper()
	var report doctorReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("the output is not JSON: %v (%q)", err, raw)
	}
	return report
}

func TestDoctorWritesPlainText(t *testing.T) {
	dir := t.TempDir()
	args := []string{"doctor", "--model-cache", filepath.Join(dir, "cache"),
		"--catalog", filepath.Join(catalogRelativePath)}
	var stdout, stderr bytes.Buffer
	run(args, &stdout, &stderr)
	text := stdout.String()
	for _, want := range []string{"voxkite doctor", "asr sensevoice-int8", "vad silero-vad", "provider:"} {
		if !strings.Contains(text, want) {
			t.Errorf("the report does not contain %q:\n%s", want, text)
		}
	}
}

func TestDoctorRefusesAnUnknownFormat(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"doctor", "--format", "yaml"}, &stdout, &stderr); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
}

// TestSpeakIsRegistered checks that the usage names the speak command.
func TestSpeakIsRegistered(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("exit code = %d, want %d", code, exitOK)
	}
	if !strings.Contains(stdout.String(), "voxkite speak") {
		t.Errorf("the usage does not name the speak command:\n%s", stdout.String())
	}
}

func TestExitCodeFor(t *testing.T) {
	cases := []struct {
		want int
		err  error
	}{
		{want: exitOK, err: nil},
		{want: exitUsage, err: speech.NewError(speech.CodeInvalidArgument, "x")},
		{want: exitUsage, err: speech.NewError(speech.CodeAssessmentPolicy, "x")},
		{want: exitUnsupported, err: speech.NewError(speech.CodeUnsupported, "x")},
		{want: exitFailure, err: speech.NewError(speech.CodeModelNotFound, "x")},
		{want: exitFailure, err: speech.NewError(speech.CodeInternal, "x")},
	}
	for _, tc := range cases {
		if got := exitCodeFor(tc.err); got != tc.want {
			t.Errorf("exitCodeFor(%v) = %d, want %d", tc.err, got, tc.want)
		}
	}
}
