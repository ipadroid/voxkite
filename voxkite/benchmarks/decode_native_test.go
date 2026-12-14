//go:build native

package benchmarks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

const senseVoiceModelSHA256 = "c71f0ce00bec95b07744e116345e33d8cbbe08cef896382cf907bf4b51a2cd51"

func BenchmarkSenseVoiceSegmentDecode(b *testing.B) {
	dir, buf := senseVoiceFixture(b)
	ctx := context.Background()
	model, err := sherpa.NewProvider(sherpa.Options{NumThreads: 1, Device: "cpu"}).Load(ctx, speech.ModelSpec{ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: dir})
	if err != nil {
		b.Fatal("failed to load frozen SenseVoice model")
	}
	b.Cleanup(func() {
		if err := model.Close(); err != nil {
			b.Error("failed to close model")
		}
	})
	opts := asr.DecodeOptions{}
	if _, err := model.Decode(ctx, buf, opts); err != nil {
		b.Fatal("SenseVoice warmup decode failed")
	}
	var totalRTF float64
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, sample, err := MeasureDecode(ctx, model, buf, opts)
		if err != nil {
			b.Fatal("SenseVoice decode failed")
		}
		totalRTF += sample.RTFDecode
	}
	b.StopTimer()
	b.ReportMetric(totalRTF/float64(b.N), "rtf_decode")
	b.ReportMetric(float64(buf.Duration())/1e6, "audio_ms")
}

func senseVoiceFixture(b testing.TB) (string, speech.AudioBuffer) {
	b.Helper()
	root := os.Getenv("VOXKITE_MODEL_CACHE")
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			b.Skip("model cache unavailable; set VOXKITE_MODEL_CACHE")
			return "", speech.AudioBuffer{}
		}
		root = filepath.Join(home, "Library/Caches/voxkite/models")
	}
	var dir string
	const fixture = "test_wavs/en.wav"
findCache:
	for _, name := range []string{"sensevoice-int8-2024-07-17", "sensevoice-int8"} {
		candidate := filepath.Join(root, name)
		for _, file := range []string{"model.int8.onnx", "tokens.txt", fixture} {
			info, err := os.Stat(filepath.Join(candidate, file))
			if errors.Is(err, os.ErrNotExist) {
				continue findCache
			}
			if err != nil || !info.Mode().IsRegular() {
				b.Fatalf("cannot inspect model cache file %s", file)
			}
		}
		dir = candidate
		break
	}
	if dir == "" {
		b.Skip("SenseVoice model missing from cache; provide the frozen model and en.wav")
		return "", speech.AudioBuffer{}
	}
	for _, file := range []struct{ name, digest string }{
		{"model.int8.onnx", senseVoiceModelSHA256},
		{"tokens.txt", "f449eb28dc567533d7fa59be34e2abca8784f771850c78a47fb731a31429a1dc"},
	} {
		f, err := os.Open(filepath.Join(dir, file.name))
		if err != nil {
			b.Fatalf("cannot open %s", file.name)
		}
		h := sha256.New()
		_, readErr := io.Copy(h, f)
		closeErr := f.Close()
		if readErr != nil || closeErr != nil {
			b.Fatalf("cannot hash %s", file.name)
		}
		if fmt.Sprintf("%x", h.Sum(nil)) != file.digest {
			b.Fatalf("SHA-256 mismatch for %s", file.name)
		}
	}
	return dir, readSenseVoiceWAV(b, filepath.Join(dir, fixture))
}

func readSenseVoiceWAV(b testing.TB, path string) speech.AudioBuffer {
	b.Helper()
	f, err := os.Open(path)
	if err != nil {
		b.Fatal("cannot open test_wavs/en.wav")
	}
	reader, err := audio.NewWAVReader(f, 0)
	if err != nil {
		if closeErr := f.Close(); closeErr != nil {
			b.Error("cannot close test_wavs/en.wav")
		}
		b.Fatal("invalid test_wavs/en.wav")
	}
	info := reader.Info()
	var samples []float32
	chunk := make([]float32, 4096)
	for {
		n, readErr := reader.ReadMono(chunk)
		samples = append(samples, chunk[:n]...)
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			if closeErr := f.Close(); closeErr != nil {
				b.Error("cannot close test_wavs/en.wav")
			}
			b.Fatal("cannot read test_wavs/en.wav")
		}
	}
	if err := f.Close(); err != nil {
		b.Fatal("cannot close test_wavs/en.wav")
	}
	buf := speech.AudioBuffer{Format: speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: info.SampleRate, Channels: 1}, Samples: samples}
	if err := buf.Format.Validate(); err != nil || buf.Duration() <= 0 {
		b.Fatal("test_wavs/en.wav has invalid or empty audio")
	}
	return buf
}
