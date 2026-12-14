//go:build native && darwin

package benchmarks

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
)

func resourceAudio(path string) (result speech.AudioBuffer, resultErr error) {
	var buf speech.AudioBuffer
	if !filepath.IsAbs(path) {
		return buf, errors.New("invalid audio")
	}
	f, err := os.Open(path)
	if err != nil {
		return buf, errors.New("invalid audio")
	}
	defer func() {
		if f.Close() != nil && resultErr == nil {
			result, resultErr = speech.AudioBuffer{}, errors.New("invalid audio")
		}
	}()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > parakeetAudioLimit {
		return buf, errors.New("invalid audio")
	}
	reader, err := audio.NewWAVReader(io.LimitReader(f, parakeetAudioLimit+1), 10*time.Minute)
	if err != nil {
		return buf, errors.New("invalid audio")
	}
	wi := reader.Info()
	if wi.SampleRate != 16000 || wi.Channels != 1 || wi.BitsPerSample != 16 {
		return buf, errors.New("invalid audio")
	}
	chunk := make([]float32, 4096)
	for {
		n, readErr := reader.ReadMono(chunk)
		buf.Samples = append(buf.Samples, chunk[:n]...)
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return speech.AudioBuffer{}, errors.New("invalid audio")
		}
	}
	buf.Format = speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1}
	if buf.Duration() <= 0 {
		return speech.AudioBuffer{}, errors.New("invalid audio")
	}
	return buf, nil
}

func resourceRSS() (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid())).Output()
	if err != nil {
		return 0, errors.New("rss unavailable")
	}
	kb, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil || kb < 0 || kb > (1<<63-1)/1024 {
		return 0, errors.New("rss unavailable")
	}
	return kb * 1024, nil
}

func TestParakeetResourcesNative(t *testing.T) {
	if os.Getenv("VOXKITE_PARAKEET_RESOURCES") != "1" {
		t.Skip("set VOXKITE_PARAKEET_RESOURCES=1 to run local resource collection")
	}
	models := []struct {
		id, version, dir string
		files            []string
	}{
		{"parakeet-tdt-0.6b-v3-int8", "v3", os.Getenv("VOXKITE_PARAKEET_DIR"), []string{"encoder.int8.onnx", "decoder.int8.onnx", "joiner.int8.onnx", "tokens.txt"}},
		{sherpa.SenseVoiceModelID, "2024-07-17", os.Getenv("VOXKITE_SENSEVOICE_DIR"), []string{"model.int8.onnx", "tokens.txt"}},
	}
	for _, m := range models {
		if !filepath.IsAbs(m.dir) {
			t.Fatal("CONFIG_INVALID")
		}
		info, err := os.Stat(m.dir)
		if err != nil || !info.IsDir() {
			t.Fatal("CONFIG_INVALID")
		}
		for _, name := range m.files {
			info, err := os.Stat(filepath.Join(m.dir, name))
			if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
				t.Fatal("CONFIG_INVALID")
			}
		}
	}
	buf, err := resourceAudio(os.Getenv("VOXKITE_ASR_RESOURCES_WAV"))
	if err != nil {
		t.Fatal("AUDIO_INVALID")
	}
	t.Log("RSS is current in-process RSS after decode, including allocator carryover; it is neither model-exclusive nor peak RSS")
	var samples []resourceSample
	failures := 0
	for _, m := range models {
		for _, threads := range []int{1, 2} {
			start := time.Now()
			model, loadErr := sherpa.NewProvider(sherpa.Options{NumThreads: threads, Device: "cpu"}).Load(context.Background(), speech.ModelSpec{ID: m.id, Version: m.version, Path: m.dir})
			elapsed := time.Since(start)
			if loadErr != nil {
				failures++
				t.Logf("model=%s threads=%d load_failed=1", m.id, threads)
			} else {
				t.Logf("model=%s threads=%d load_ns=%d", m.id, threads, elapsed.Nanoseconds())
			}
			for i := 0; i < 4; i++ {
				phase := "warm"
				if i == 0 {
					phase = "cold"
				}
				s := resourceSample{modelID: m.id, threads: threads, phase: phase, audio: buf.Duration()}
				if loadErr == nil {
					start = time.Now()
					_, decodeErr := model.Decode(context.Background(), buf, asr.DecodeOptions{})
					s.elapsed = time.Since(start)
					rss, rssErr := resourceRSS()
					s.rssBytes = rss
					s.success = decodeErr == nil && rssErr == nil
				}
				if !s.success {
					failures++
				}
				samples = append(samples, s)
			}
			if loadErr == nil && model.Close() != nil {
				failures++
				t.Logf("model=%s threads=%d close_failed=1", m.id, threads)
			}
		}
	}
	groups, err := aggregateResources(samples)
	if err != nil {
		t.Fatal("AGGREGATION_FAILED")
	}
	for _, g := range groups {
		if g.stats == nil {
			t.Logf("model=%s threads=%d phase=%s attempts=%d failures=%d", g.modelID, g.threads, g.phase, g.attempts, g.failures)
			continue
		}
		t.Logf("model=%s threads=%d phase=%s attempts=%d failures=%d elapsed_ns_p50=%.0f elapsed_ns_p95=%.0f rtf_p50=%.6f rtf_p95=%.6f rss_bytes_p50=%.0f rss_bytes_p95=%.0f", g.modelID, g.threads, g.phase, g.attempts, g.failures, g.stats.elapsedNanoseconds.p50, g.stats.elapsedNanoseconds.p95, g.stats.rtf.p50, g.stats.rtf.p95, g.stats.rssBytes.p50, g.stats.rssBytes.p95)
	}
	if failures != 0 {
		t.Errorf("collection_failures=%d", failures)
	}
}
