//go:build native

package benchmarks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

const coldMarker = "VOXKITE_FIRST_RESULT_OK"

func checkedFirstResultFixture(b testing.TB) (string, speech.AudioBuffer) {
	b.Helper()
	dir, buf := senseVoiceFixture(b)
	f, err := os.Open(filepath.Join(dir, "test_wavs/en.wav"))
	if err != nil {
		b.Fatal("cannot open fixture for hash")
	}
	h := sha256.New()
	_, readErr := io.Copy(h, f)
	closeErr := f.Close()
	if readErr != nil || closeErr != nil {
		b.Fatal("cannot hash fixture")
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != "eb1eb008904465b74c304aad8342e8c7d3c6e61ffe9f66adcaca9cf0f76a93f4" {
		b.Fatal("SHA-256 mismatch for test_wavs/en.wav")
	}
	return dir, buf
}

func loadFirstResultModel(ctx context.Context, dir string) (asr.ASRModel, error) {
	return sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu", Warmup: true}).Load(ctx, speech.ModelSpec{ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: dir})
}

func BenchmarkSenseVoiceWarmFirstResult(b *testing.B) {
	dir, buf := checkedFirstResultFixture(b)
	ctx := context.Background()
	model, err := loadFirstResultModel(ctx, dir)
	if err != nil {
		b.Fatal("failed to load and warm SenseVoice")
	}
	b.Cleanup(func() {
		if err := model.Close(); err != nil {
			b.Error("failed to close model")
		}
	})
	var elapsed time.Duration
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, sample, err := MeasureDecode(ctx, model, buf, asr.DecodeOptions{})
		if err != nil {
			b.Fatal("SenseVoice decode failed")
		}
		elapsed += sample.DecodeDuration
	}
	b.StopTimer()
	b.ReportMetric(float64(elapsed)/float64(b.N)/float64(time.Millisecond), "warm_first_result_ms")
	b.ReportMetric(float64(buf.Duration())/float64(time.Millisecond), "audio_ms")
}

func readColdMarker(r io.Reader) error {
	marker := make([]byte, len(coldMarker))
	if _, err := io.ReadFull(r, marker); err != nil {
		return err
	}
	if !bytes.Equal(marker, []byte(coldMarker)) {
		return fmt.Errorf("invalid cold marker")
	}
	return nil
}

func TestColdMarkerValidation(t *testing.T) {
	for _, tc := range []struct {
		input string
		valid bool
	}{{coldMarker, true}, {"short", false}, {"XXXXXXXXXXXXXXXXXXXXXXX", false}} {
		if got := readColdMarker(bytes.NewBufferString(tc.input)) == nil; got != tc.valid {
			t.Errorf("marker validation: got %v, want %v", got, tc.valid)
		}
	}
}

func BenchmarkSenseVoiceColdFirstResult(b *testing.B) {
	dir, buf := checkedFirstResultFixture(b)
	executable, err := os.Executable()
	if err != nil {
		b.Fatal("cannot locate test executable")
	}
	var elapsed time.Duration
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		duration, err := measureColdFirstResult(context.Background(), executable, dir)
		if err != nil {
			b.Fatal("cold helper failed, timed out, or did not report a valid marker")
		}
		elapsed += duration
	}
	b.StopTimer()
	b.ReportMetric(float64(elapsed)/float64(b.N)/float64(time.Millisecond), "cold_first_result_ms")
	b.ReportMetric(float64(buf.Duration())/float64(time.Millisecond), "audio_ms")
}

func measureColdFirstResult(parent context.Context, executable, dir string) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(parent, 2*time.Minute)
	defer cancel()
	reader, writer, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestSenseVoiceColdHelper$", "-test.count=1")
	cmd.Env = append(os.Environ(), "VOXKITE_COLD_HELPER=1", "VOXKITE_COLD_MODEL_DIR="+dir)
	cmd.ExtraFiles = []*os.File{writer}
	start := time.Now()
	if err := cmd.Start(); err != nil {
		return 0, errors.Join(err, reader.Close(), writer.Close())
	}
	markerErr := writer.Close()
	if markerErr == nil {
		markerErr = readColdMarker(reader)
	}
	duration := time.Since(start)
	closeErr := reader.Close()
	if markerErr != nil || closeErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if err := errors.Join(markerErr, closeErr, waitErr, ctx.Err()); err != nil {
		return 0, err
	}
	return duration, nil
}

func TestSenseVoiceColdHelper(t *testing.T) {
	if os.Getenv("VOXKITE_COLD_HELPER") != "1" {
		t.Skip("internal cold helper only")
	}
	dir := os.Getenv("VOXKITE_COLD_MODEL_DIR")
	if dir == "" {
		t.Fatal("missing preflight model directory")
	}
	marker := os.NewFile(3, "marker")
	if marker == nil {
		t.Fatal("missing marker pipe")
	}
	t.Cleanup(func() {
		if err := marker.Close(); err != nil {
			t.Error("cannot close marker pipe")
		}
	})
	buf := readSenseVoiceWAV(t, filepath.Join(dir, "test_wavs/en.wav"))
	model, err := loadFirstResultModel(context.Background(), dir)
	if err != nil {
		t.Fatal("failed to load and warm SenseVoice")
	}
	t.Cleanup(func() {
		if err := model.Close(); err != nil {
			t.Error("failed to close model")
		}
	})
	if _, err := model.Decode(context.Background(), buf, asr.DecodeOptions{}); err != nil {
		t.Fatal("SenseVoice decode failed")
	}
	if _, err := io.WriteString(marker, coldMarker); err != nil {
		t.Fatal("cannot write result marker")
	}
}
