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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

const sessionASRThreads = 1

type sessionDecodeObserver struct {
	now     func() time.Time
	elapsed atomic.Int64
	calls   atomic.Int64
}

func (o *sessionDecodeObserver) BeforeDecode() any { return o.now() }

func (o *sessionDecodeObserver) AfterDecode(state any, _ sherpa.CopyFactorEvent) {
	o.elapsed.Add(int64(o.now().Sub(state.(time.Time))))
	o.calls.Add(1)
}

func (o *sessionDecodeObserver) consume() (time.Duration, int64) {
	return time.Duration(o.elapsed.Swap(0)), o.calls.Swap(0)
}

type sessionFixture struct {
	rt        *embedded.Runtime
	cfg       speech.SessionConfig
	frames    []speech.AudioFrame
	observer  *sessionDecodeObserver
	duration  time.Duration
	measure   func() (time.Duration, error)
	safeError func(error) string
}

func newSessionFixture(b testing.TB) sessionFixture {
	b.Helper()
	asrDir, buf := senseVoiceFixture(b)
	vadDir := filepath.Join(filepath.Dir(asrDir), "silero-vad")
	f, err := os.Open(filepath.Join(vadDir, "silero_vad.onnx"))
	if errors.Is(err, os.ErrNotExist) {
		b.Skip("Silero VAD model missing from cache")
	}
	if err != nil {
		b.Fatal("cannot open Silero VAD model")
	}
	h := sha256.New()
	_, readErr := io.Copy(h, f)
	closeErr := f.Close()
	if readErr != nil || closeErr != nil {
		b.Fatal("cannot hash Silero VAD model")
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != "9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6" {
		b.Fatal("SHA-256 mismatch for Silero VAD model")
	}
	pcm, err := audio.Float32ToPCM16(buf.Samples, nil)
	if err != nil {
		b.Fatal("cannot convert fixture to PCM16")
	}
	format := speech.AudioFormat{Encoding: speech.EncodingPCM16, SampleRate: buf.Format.SampleRate, Channels: 1}
	var frames []speech.AudioFrame
	chunk := format.SampleRate / 10
	for start := 0; start < len(buf.Samples); start += chunk {
		end := start + chunk
		if end > len(buf.Samples) {
			end = len(buf.Samples)
		}
		frames = append(frames, speech.AudioFrame{Format: format, Data: pcm[2*start : 2*end], StartSample: int64(start)})
	}
	observer := &sessionDecodeObserver{now: time.Now}
	rt, err := embedded.New(embedded.Options{
		ASR: sherpa.NewProvider(sherpa.Options{NumThreads: sessionASRThreads, Device: "cpu", CopyFactorObserver: observer}),
		VAD: sherpa.NewVADProvider(sherpa.VADOptions{NumThreads: 1, Device: "cpu"}),
		Resolver: embedded.StaticResolver{Specs: map[string]speech.ModelSpec{
			sherpa.SenseVoiceModelID: {ID: sherpa.SenseVoiceModelID, Version: "2024-07-17", Path: asrDir},
			sherpa.SileroVADModelID:  {ID: sherpa.SileroVADModelID, Version: "v4", Path: vadDir},
		}},
	})
	if err != nil {
		b.Fatal("cannot create embedded runtime")
	}
	if err := rt.Start(context.Background()); err != nil {
		b.Fatal("cannot start embedded runtime")
	}
	b.Cleanup(func() {
		if err := rt.Close(); err != nil {
			b.Error("cannot close embedded runtime")
		}
	})
	cfg := speech.SessionConfig{Model: sherpa.SenseVoiceModelID, Mode: speech.ModeRaw, Format: format, Segmentation: speech.SegmentationNative}
	measure := func() (time.Duration, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		return MeasureSessionFinish(ctx, rt, cfg, frames)
	}
	safeError := func(err error) string {
		message := strings.ReplaceAll(err.Error(), asrDir, "[ASR model]")
		return strings.ReplaceAll(message, vadDir, "[VAD model]")
	}
	return sessionFixture{rt: rt, cfg: cfg, frames: frames, observer: observer, duration: buf.Duration(), measure: measure, safeError: safeError}
}

func BenchmarkEmbeddedSessionFinish(b *testing.B) {
	fixture := newSessionFixture(b)
	measure, safeError, observer := fixture.measure, fixture.safeError, fixture.observer
	if _, err := measure(); err != nil {
		b.Fatalf("warmup session failed: %s", safeError(err))
	}
	observer.consume() // Discard the complete warmup session.
	var total time.Duration
	var totalRTF float64
	var totalCalls int64
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		duration, err := measure()
		if err != nil {
			b.Fatalf("measured session failed: %s", safeError(err))
		}
		decodeTime, calls := observer.consume()
		if calls < 1 || decodeTime <= 0 {
			b.Fatal("measured session has no valid native decode timing")
		}
		totalRTF += float64(decodeTime) / float64(fixture.duration)
		totalCalls += calls
		total += duration
	}
	b.StopTimer()
	b.ReportMetric(totalRTF/float64(b.N), "rtf_session")
	b.ReportMetric(float64(totalCalls)/float64(b.N), "decode_calls/op")
	b.ReportMetric(float64(total)/float64(b.N)/float64(time.Millisecond), "finish_ms")
	b.ReportMetric(float64(fixture.duration)/float64(time.Millisecond), "audio_ms")
}

func TestSessionDecodeObserver(t *testing.T) {
	now := time.Unix(0, 0)
	observer := sessionDecodeObserver{now: func() time.Time { return now }}
	for _, duration := range []time.Duration{2 * time.Millisecond, 3 * time.Millisecond} {
		state := observer.BeforeDecode()
		now = now.Add(duration)
		observer.AfterDecode(state, sherpa.CopyFactorEvent{})
	}
	elapsed, calls := observer.consume()
	if elapsed != 5*time.Millisecond || calls != 2 {
		t.Fatalf("got %v and %d calls, want 5ms and 2", elapsed, calls)
	}
	elapsed, calls = observer.consume()
	if elapsed != 0 || calls != 0 {
		t.Fatalf("consume did not clear: %v, %d", elapsed, calls)
	}
	state := observer.BeforeDecode()
	now = now.Add(time.Millisecond)
	observer.AfterDecode(state, sherpa.CopyFactorEvent{})
	elapsed, calls = observer.consume()
	if elapsed != time.Millisecond || calls != 1 {
		t.Fatalf("next session got %v and %d calls", elapsed, calls)
	}
}
