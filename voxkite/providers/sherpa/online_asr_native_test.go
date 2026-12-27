//go:build native

package sherpa

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

// stubRecognizer is a controllable fake of the native online recognizer. It
// lets the tests drive the readiness, the endpoint and the text of the
// adapter without a real model.
type stubRecognizer struct {
	mu      sync.Mutex
	streams []*stubStream
	closed  int

	// budget is the number of times a new stream reports "ready".
	budget int
	// result is the text every stream reports.
	result string
	// endpointOnDecode makes a stream report an endpoint once it decoded.
	endpointOnDecode bool
}

type stubStream struct {
	rec *stubRecognizer

	accepted []float32
	decoded  int
	resets   int
	finishes int
	closes   int

	readyBudget      int
	text             string
	endpoint         bool
	endpointOnDecode bool
}

func (r *stubRecognizer) newStream() onlineNativeStream {
	s := &stubStream{
		rec:              r,
		readyBudget:      r.budget,
		text:             r.result,
		endpointOnDecode: r.endpointOnDecode,
	}
	r.streams = append(r.streams, s)
	return s
}

func (r *stubRecognizer) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed++
}

func (r *stubRecognizer) ready(s onlineNativeStream) bool {
	st := s.(*stubStream)
	return st.readyBudget > 0
}

func (r *stubRecognizer) decode(s onlineNativeStream) {
	st := s.(*stubStream)
	st.decoded++
	if st.readyBudget > 0 {
		st.readyBudget--
	}
	if st.endpointOnDecode {
		st.endpoint = true
	}
}

func (r *stubRecognizer) text(s onlineNativeStream) (string, error) {
	return s.(*stubStream).text, nil
}

func (r *stubRecognizer) endpoint(s onlineNativeStream) bool {
	return s.(*stubStream).endpoint
}

func (r *stubRecognizer) reset(s onlineNativeStream) {
	st := s.(*stubStream)
	st.resets++
	st.endpoint = false
}

func (s *stubStream) accept(v []float32) { s.accepted = append(s.accepted, v...) }
func (s *stubStream) finish()            { s.finishes++ }
func (s *stubStream) close()             { s.closes++ }

// stubModel builds an online model on top of a stub recognizer.
func stubModel(t *testing.T, rec *stubRecognizer) *onlineASRModel {
	t.Helper()
	paths, err := resolveOnlineFiles(speech.ModelSpec{Path: stubDir(t)})
	if err != nil {
		t.Fatal(err)
	}
	inner, err := newOnlineRecognizerWith(context.Background(), paths, 1, func(onlinePaths, int) onlineNativeRecognizer {
		return rec
	})
	if err != nil {
		t.Fatal(err)
	}
	return &onlineASRModel{rec: inner, device: onlineDeviceCPU}
}

// stubDir creates a model directory that holds the four default files.
func stubDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{
		onlineDefaultEncoderFile,
		onlineDefaultDecoderFile,
		onlineDefaultJoinerFile,
		onlineDefaultTokensFile,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func stubBuffer(samples int) speech.AudioBuffer {
	return speech.AudioBuffer{
		Format:  speech.AudioFormat{Encoding: speech.EncodingFloat32, SampleRate: 16000, Channels: 1},
		Samples: make([]float32, samples),
	}
}

func TestOnlineResolveFiles(t *testing.T) {
	dir := stubDir(t)
	t.Run("defaults", func(t *testing.T) {
		paths, err := resolveOnlineFiles(speech.ModelSpec{Path: dir})
		if err != nil {
			t.Fatal(err)
		}
		if paths.encoder != filepath.Join(dir, onlineDefaultEncoderFile) ||
			paths.decoder != filepath.Join(dir, onlineDefaultDecoderFile) ||
			paths.joiner != filepath.Join(dir, onlineDefaultJoinerFile) ||
			paths.tokens != filepath.Join(dir, onlineDefaultTokensFile) {
			t.Fatalf("unexpected paths: %+v", paths)
		}
	})
	t.Run("file path uses its directory", func(t *testing.T) {
		paths, err := resolveOnlineFiles(speech.ModelSpec{Path: filepath.Join(dir, onlineDefaultTokensFile)})
		if err != nil {
			t.Fatal(err)
		}
		if paths.encoder != filepath.Join(dir, onlineDefaultEncoderFile) {
			t.Fatalf("unexpected encoder: %s", paths.encoder)
		}
	})
	t.Run("options override", func(t *testing.T) {
		if err := os.WriteFile(filepath.Join(dir, "enc.onnx"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		paths, err := resolveOnlineFiles(speech.ModelSpec{Path: dir, Options: map[string]string{"encoder": "enc.onnx"}})
		if err != nil {
			t.Fatal(err)
		}
		if paths.encoder != filepath.Join(dir, "enc.onnx") {
			t.Fatalf("unexpected encoder: %s", paths.encoder)
		}
	})
	t.Run("empty path", func(t *testing.T) {
		_, err := resolveOnlineFiles(speech.ModelSpec{})
		if !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatal(err)
		}
	})
	t.Run("absolute option is rejected", func(t *testing.T) {
		abs := filepath.Join(dir, onlineDefaultEncoderFile)
		_, err := resolveOnlineFiles(speech.ModelSpec{Path: dir, Options: map[string]string{"encoder": abs}})
		if !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatal(err)
		}
	})
	t.Run("missing file", func(t *testing.T) {
		broken := t.TempDir()
		for _, name := range []string{onlineDefaultDecoderFile, onlineDefaultJoinerFile, onlineDefaultTokensFile} {
			if err := os.WriteFile(filepath.Join(broken, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := resolveOnlineFiles(speech.ModelSpec{Path: broken})
		if !errors.Is(err, speech.ErrModelNotFound) {
			t.Fatal(err)
		}
		if !strings.Contains(err.Error(), onlineDefaultEncoderFile) {
			t.Fatalf("the error does not name the file: %v", err)
		}
		if strings.Contains(err.Error(), broken) {
			t.Fatalf("the error leaks the directory: %v", err)
		}
	})
	t.Run("empty file", func(t *testing.T) {
		broken := t.TempDir()
		if err := os.WriteFile(filepath.Join(broken, onlineDefaultEncoderFile), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{onlineDefaultDecoderFile, onlineDefaultJoinerFile, onlineDefaultTokensFile} {
			if err := os.WriteFile(filepath.Join(broken, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := resolveOnlineFiles(speech.ModelSpec{Path: broken})
		if !errors.Is(err, speech.ErrModelNotReady) {
			t.Fatal(err)
		}
		if strings.Contains(err.Error(), broken) {
			t.Fatalf("the error leaks the directory: %v", err)
		}
	})
	t.Run("directory is not a model file", func(t *testing.T) {
		broken := t.TempDir()
		if err := os.Mkdir(filepath.Join(broken, onlineDefaultEncoderFile), 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{onlineDefaultDecoderFile, onlineDefaultJoinerFile, onlineDefaultTokensFile} {
			if err := os.WriteFile(filepath.Join(broken, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := resolveOnlineFiles(speech.ModelSpec{Path: broken})
		if !errors.Is(err, speech.ErrModelNotReady) {
			t.Fatal(err)
		}
	})
	t.Run("missing directory", func(t *testing.T) {
		abs := filepath.Join(t.TempDir(), "absent")
		_, err := resolveOnlineFiles(speech.ModelSpec{Path: abs})
		if !errors.Is(err, speech.ErrModelNotFound) {
			t.Fatal(err)
		}
		if strings.Contains(err.Error(), abs) {
			t.Fatalf("the error leaks the path: %v", err)
		}
	})
}

func TestOnlineProviderLoad(t *testing.T) {
	provider := NewOnlineProvider()
	if provider.Name() != ProviderName {
		t.Fatalf("unexpected name: %s", provider.Name())
	}
	caps := provider.Capabilities()
	if caps.Task != "asr" || caps.Streaming != speech.StreamingTrue || caps.ITN || caps.ContextPrompt ||
		caps.Timestamps != speech.TimestampsNone || caps.Translation {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}
	if len(caps.SampleRates) != 1 || caps.SampleRates[0] != 16000 {
		t.Fatalf("unexpected sample rates: %v", caps.SampleRates)
	}
	if len(caps.Devices) != 1 || caps.Devices[0] != "cpu" {
		t.Fatalf("unexpected devices: %v", caps.Devices)
	}
	if caps.Languages != nil {
		t.Fatalf("no language may be claimed: %v", caps.Languages)
	}
	dir := stubDir(t)
	t.Run("threads are invalid", func(t *testing.T) {
		for _, value := range []string{"0", "-1", "abc", ""} {
			_, err := provider.Load(context.Background(), speech.ModelSpec{Path: dir, Options: map[string]string{"threads": value}})
			if !errors.Is(err, speech.ErrInvalidArgument) {
				t.Fatalf("threads %q: %v", value, err)
			}
		}
	})
	t.Run("device must be cpu", func(t *testing.T) {
		_, err := provider.Load(context.Background(), speech.ModelSpec{Path: dir, Options: map[string]string{"device": "cuda"}})
		if !errors.Is(err, speech.ErrUnsupported) {
			t.Fatal(err)
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := provider.Load(ctx, speech.ModelSpec{Path: dir})
		if !errors.Is(err, speech.ErrCanceled) {
			t.Fatal(err)
		}
	})
	t.Run("valid spec loads with a stub binding", func(t *testing.T) {
		rec := &stubRecognizer{budget: 1, result: "hello"}
		p := NewOnlineProvider()
		p.newRecognizer = func(ctx context.Context, paths onlinePaths, threads int) (*onlineRecognizer, error) {
			if threads != 2 {
				t.Fatalf("unexpected thread count: %d", threads)
			}
			return newOnlineRecognizerWith(ctx, paths, threads, func(onlinePaths, int) onlineNativeRecognizer {
				return rec
			})
		}
		model, err := p.Load(context.Background(), speech.ModelSpec{Path: dir, Options: map[string]string{"threads": "2"}})
		if err != nil {
			t.Fatal(err)
		}
		if err := model.Close(); err != nil {
			t.Fatal(err)
		}
		if rec.closed != 1 {
			t.Fatalf("the recognizer was not released: %d", rec.closed)
		}
	})
}

func TestOnlineUnsupportedOptions(t *testing.T) {
	model := stubModel(t, &stubRecognizer{budget: 1, result: "hi"})
	defer model.Close()
	cases := []struct {
		name string
		opts asr.DecodeOptions
	}{
		{"itn", asr.DecodeOptions{ITN: true}},
		{"context prompt", asr.DecodeOptions{ContextPrompt: "hello"}},
		{"language", asr.DecodeOptions{Language: "zh"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := model.NewStream(context.Background(), tc.opts); !errors.Is(err, speech.ErrUnsupported) {
				t.Fatalf("NewStream: %v", err)
			}
			_, err := model.Decode(context.Background(), stubBuffer(4), tc.opts)
			if !errors.Is(err, speech.ErrUnsupported) {
				t.Fatalf("Decode: %v", err)
			}
		})
	}
	t.Run("auto language is accepted", func(t *testing.T) {
		stream, err := model.NewStream(context.Background(), asr.DecodeOptions{Language: "auto"})
		if err != nil {
			t.Fatal(err)
		}
		if err := stream.Close(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := model.NewStream(ctx, asr.DecodeOptions{}); !errors.Is(err, speech.ErrCanceled) {
			t.Fatal(err)
		}
	})
}

func TestOnlineFeed(t *testing.T) {
	rec := &stubRecognizer{budget: 0, result: "hi"}
	model := stubModel(t, rec)
	defer model.Close()
	stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()

	if err := stream.Feed(context.Background(), speech.AudioBuffer{
		Format: speech.AudioFormat{SampleRate: 8000, Channels: 1},
	}); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatal("the sample rate was not rejected")
	}
	if err := stream.Feed(context.Background(), speech.AudioBuffer{
		Format: speech.AudioFormat{SampleRate: 16000, Channels: 2},
	}); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatal("the channel count was not rejected")
	}
	if err := stream.Feed(context.Background(), stubBuffer(0)); err != nil {
		t.Fatalf("an empty buffer must be accepted: %v", err)
	}
	if len(rec.streams[0].accepted) != 0 {
		t.Fatal("an empty buffer must not reach the native stream")
	}
	if err := stream.Feed(context.Background(), stubBuffer(10)); err != nil {
		t.Fatal(err)
	}
	if len(rec.streams[0].accepted) != 10 {
		t.Fatalf("unexpected accepted samples: %d", len(rec.streams[0].accepted))
	}
	partial, err := stream.(asr.PartialStream).Partial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if partial.EndSample != 10 || partial.StartSample != 0 {
		t.Fatalf("unexpected timeline: %+v", partial)
	}
	if _, err := stream.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := stream.Feed(context.Background(), stubBuffer(4)); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatal("the feed after Finish was not rejected")
	}
}

func TestOnlineDecodeAvailable(t *testing.T) {
	t.Run("not ready returns no segment", func(t *testing.T) {
		rec := &stubRecognizer{budget: 0, result: "hi"}
		model := stubModel(t, rec)
		defer model.Close()
		stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		segments, err := stream.DecodeAvailable(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(segments) != 0 {
			t.Fatalf("unexpected segments: %+v", segments)
		}
	})
	t.Run("endpoint closes the segment", func(t *testing.T) {
		rec := &stubRecognizer{budget: 1, result: "hello", endpointOnDecode: true}
		model := stubModel(t, rec)
		defer model.Close()
		stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if err := stream.Feed(context.Background(), stubBuffer(20)); err != nil {
			t.Fatal(err)
		}
		segments, err := stream.DecodeAvailable(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(segments) != 1 {
			t.Fatalf("unexpected segments: %+v", segments)
		}
		if segments[0].Text != "hello" || segments[0].StartSample != 0 || segments[0].EndSample != 20 {
			t.Fatalf("unexpected segment: %+v", segments[0])
		}
		if segments[0].Language != "" {
			t.Fatalf("no language may be claimed: %q", segments[0].Language)
		}
		if rec.streams[0].resets != 1 {
			t.Fatalf("the native stream was not reset: %d", rec.streams[0].resets)
		}
		// The next segment starts after the closed one.
		if err := stream.Feed(context.Background(), stubBuffer(5)); err != nil {
			t.Fatal(err)
		}
		partial, err := stream.(asr.PartialStream).Partial(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if partial.StartSample != 20 || partial.EndSample != 25 {
			t.Fatalf("unexpected timeline: %+v", partial)
		}
	})
	t.Run("empty text closes without a segment", func(t *testing.T) {
		rec := &stubRecognizer{budget: 1, result: "   ", endpointOnDecode: true}
		model := stubModel(t, rec)
		defer model.Close()
		stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if err := stream.Feed(context.Background(), stubBuffer(4)); err != nil {
			t.Fatal(err)
		}
		segments, err := stream.DecodeAvailable(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if len(segments) != 0 {
			t.Fatalf("unexpected segments: %+v", segments)
		}
		if rec.streams[0].resets != 1 {
			t.Fatalf("the native stream was not reset: %d", rec.streams[0].resets)
		}
	})
}

func TestOnlinePartialHasNoSideEffect(t *testing.T) {
	rec := &stubRecognizer{budget: 1, result: "partial text"}
	model := stubModel(t, rec)
	defer model.Close()
	stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := stream.Feed(context.Background(), stubBuffer(30)); err != nil {
		t.Fatal(err)
	}
	before := rec.streams[0].decoded
	partial, err := stream.(asr.PartialStream).Partial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rec.streams[0].decoded != before {
		t.Fatalf("Partial decoded: %d -> %d", before, rec.streams[0].decoded)
	}
	if partial.Text != "partial text" {
		t.Fatalf("unexpected text: %q", partial.Text)
	}
	if partial.StartSample != 0 || partial.EndSample != 30 {
		t.Fatalf("unexpected timeline: %+v", partial)
	}
	if _, err := stream.Finish(context.Background()); err != nil {
		t.Fatal(err)
	}
	partial, err = stream.(asr.PartialStream).Partial(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if partial.Text != "" {
		t.Fatalf("the partial after Finish must be empty: %q", partial.Text)
	}
}

func TestOnlineFinish(t *testing.T) {
	rec := &stubRecognizer{budget: 1, result: "final text"}
	model := stubModel(t, rec)
	defer model.Close()
	stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	if err := stream.Feed(context.Background(), stubBuffer(12)); err != nil {
		t.Fatal(err)
	}
	final, err := stream.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if final.Text != "final text" || final.StartSample != 0 || final.EndSample != 12 {
		t.Fatalf("unexpected final result: %+v", final)
	}
	again, err := stream.Finish(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if again != final {
		t.Fatalf("Finish is not idempotent: %+v vs %+v", again, final)
	}
	if rec.streams[0].finishes != 1 {
		t.Fatalf("the native stream was finished more than once: %d", rec.streams[0].finishes)
	}
	segments, err := stream.DecodeAvailable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(segments) != 0 {
		t.Fatalf("unexpected segments after Finish: %+v", segments)
	}
}

func TestOnlineClose(t *testing.T) {
	rec := &stubRecognizer{budget: 1, result: "hi"}
	model := stubModel(t, rec)
	defer model.Close()
	stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if rec.streams[0].closes != 1 {
		t.Fatalf("the native stream was released more than once: %d", rec.streams[0].closes)
	}
	if err := stream.Feed(context.Background(), stubBuffer(4)); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("Feed after Close: %v", err)
	}
	if _, err := stream.DecodeAvailable(context.Background()); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("DecodeAvailable after Close: %v", err)
	}
	if _, err := stream.Finish(context.Background()); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("Finish after Close: %v", err)
	}
	if _, err := stream.(asr.PartialStream).Partial(context.Background()); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("Partial after Close: %v", err)
	}
}

func TestOnlineConcurrentFeedAndClose(t *testing.T) {
	rec := &stubRecognizer{budget: 1, result: "hi"}
	model := stubModel(t, rec)
	defer model.Close()
	stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = stream.Feed(context.Background(), stubBuffer(4))
			_, _ = stream.DecodeAvailable(context.Background())
			_, _ = stream.(asr.PartialStream).Partial(context.Background())
			_ = stream.Close()
		}()
	}
	wg.Wait()
	if rec.streams[0].closes != 1 {
		t.Fatalf("the native stream was released more than once: %d", rec.streams[0].closes)
	}
}

func TestOnlineDecodeUsesTemporaryStream(t *testing.T) {
	rec := &stubRecognizer{budget: 1, result: "whole buffer"}
	model := stubModel(t, rec)
	defer model.Close()
	result, err := model.Decode(context.Background(), stubBuffer(16), asr.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if result.Text != "whole buffer" || result.StartSample != 0 || result.EndSample != 16 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(rec.streams) != 1 {
		t.Fatalf("unexpected number of native streams: %d", len(rec.streams))
	}
	if rec.streams[0].closes != 1 {
		t.Fatalf("the temporary stream was not released: %d", rec.streams[0].closes)
	}
	if _, err := model.Decode(context.Background(), speech.AudioBuffer{
		Format: speech.AudioFormat{SampleRate: 8000, Channels: 1},
	}, asr.DecodeOptions{}); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("the sample rate was not rejected: %v", err)
	}
}

func TestOnlineFinishFlushesTailSilenceOnlyForOpenSegment(t *testing.T) {
	t.Run("open segment receives 1200ms zero tail without extending timeline", func(t *testing.T) {
		rec := &stubRecognizer{budget: 1, result: "tail ok"}
		model := stubModel(t, rec)
		defer model.Close()
		stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if err := stream.Feed(context.Background(), stubBuffer(12)); err != nil {
			t.Fatal(err)
		}
		final, err := stream.Finish(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if final.StartSample != 0 || final.EndSample != 12 {
			t.Fatalf("timeline extended unexpectedly: %+v", final)
		}
		wantSamples := 12 + 19200
		got := rec.streams[0].accepted
		if len(got) != wantSamples {
			t.Fatalf("accepted sample count = %d, want %d", len(got), wantSamples)
		}
		for i, v := range got[12:] {
			if v != 0 {
				t.Fatalf("tail sample[%d] = %v, want 0", i, v)
			}
		}
		// 重复 Finish 不再追加零样本
		if _, err := stream.Finish(context.Background()); err != nil {
			t.Fatal(err)
		}
		if len(rec.streams[0].accepted) != wantSamples || rec.streams[0].finishes != 1 {
			t.Fatalf("repeat Finish mutated native stream: samples=%d finishes=%d", len(rec.streams[0].accepted), rec.streams[0].finishes)
		}
	})

	t.Run("empty input does not append tail silence", func(t *testing.T) {
		rec := &stubRecognizer{budget: 1, result: ""}
		model := stubModel(t, rec)
		defer model.Close()
		stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		final, err := stream.Finish(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if final.StartSample != 0 || final.EndSample != 0 {
			t.Fatalf("unexpected timeline: %+v", final)
		}
		if len(rec.streams[0].accepted) != 0 || rec.streams[0].finishes != 1 {
			t.Fatalf("empty input unexpectedly fed %d samples (finishes=%d)", len(rec.streams[0].accepted), rec.streams[0].finishes)
		}
	})

	t.Run("after endpoint without new audio does not append tail silence", func(t *testing.T) {
		rec := &stubRecognizer{budget: 1, result: "seg1", endpointOnDecode: true}
		model := stubModel(t, rec)
		defer model.Close()
		stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if err := stream.Feed(context.Background(), stubBuffer(10)); err != nil {
			t.Fatal(err)
		}
		segs, err := stream.DecodeAvailable(context.Background())
		if err != nil || len(segs) != 1 {
			t.Fatalf("DecodeAvailable = %+v, err=%v", segs, err)
		}
		final, err := stream.Finish(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if final.StartSample != 10 || final.EndSample != 10 {
			t.Fatalf("unexpected timeline after endpoint: %+v", final)
		}
		if len(rec.streams[0].accepted) != 10 {
			t.Fatalf("accepted = %d, want 10 (no tail silence)", len(rec.streams[0].accepted))
		}
	})

	t.Run("canceled context skips tail silence and finish", func(t *testing.T) {
		rec := &stubRecognizer{budget: 1, result: "x"}
		model := stubModel(t, rec)
		defer model.Close()
		stream, err := model.NewStream(context.Background(), asr.DecodeOptions{})
		if err != nil {
			t.Fatal(err)
		}
		defer stream.Close()
		if err := stream.Feed(context.Background(), stubBuffer(10)); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := stream.Finish(ctx); !errors.Is(err, speech.ErrCanceled) {
			t.Fatalf("Finish(canceled) = %v, want ErrCanceled", err)
		}
		if len(rec.streams[0].accepted) != 10 || rec.streams[0].finishes != 0 {
			t.Fatalf("canceled Finish touched native stream: samples=%d finishes=%d", len(rec.streams[0].accepted), rec.streams[0].finishes)
		}
	})
}
