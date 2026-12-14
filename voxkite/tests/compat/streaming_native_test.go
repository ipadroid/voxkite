//go:build native

package compat_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const sdkZipformerModel = "zipformer-streaming-zh-en"

func streamingSDK(t *testing.T, mode string) *client.Client {
	t.Helper()
	endpoint := os.Getenv("VOXKITE_STREAMING_" + mode + "_URL")
	if endpoint == "" {
		t.Skipf("set VOXKITE_STREAMING_%s_URL and the matching TOKEN_FILE for a local native server", mode)
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" {
		t.Fatal("loopback HTTP endpoint required")
	}
	raw, err := os.ReadFile(os.Getenv("VOXKITE_STREAMING_" + mode + "_TOKEN_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	var tokens struct {
		Inference string `json:"inference"`
	}
	if json.Unmarshal(raw, &tokens) != nil || tokens.Inference == "" {
		t.Fatal("invalid inference credentials")
	}
	c, err := client.New(client.Options{
		Endpoint: endpoint, RequestTimeout: 20 * time.Second, ConfirmAudioAdmission: true,
		Token: func(context.Context) (string, error) { return tokens.Inference, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func streamingPCM(t *testing.T) []byte {
	t.Helper()
	path := os.Getenv("VOXKITE_STREAMING_WAV")
	if path == "" {
		t.Skip("set VOXKITE_STREAMING_WAV to a short 16 kHz mono PCM16 speech sample")
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	r, err := audio.NewWAVReader(f, 10*time.Second)
	if err != nil || r.Info().SampleRate != 16000 || r.Info().Channels != 1 {
		t.Fatal("fixture must be a short 16 kHz mono PCM16 WAV")
	}
	size := r.Info().DataBytes
	if size <= 0 || size > 320000 || size%2 != 0 {
		t.Fatalf("invalid PCM16 data size: %d", size)
	}
	// The header reader leaves f at the beginning of the data chunk.
	samples := make([]byte, size)
	if _, err := io.ReadFull(f, samples); err != nil {
		t.Fatal(err)
	}
	return samples
}

type streamingEvents struct {
	seq     uint64
	id      string
	last    speech.Event
	finals  []speech.Segment
	partial speech.Segment
	first   time.Duration
}

func (e *streamingEvents) record(t *testing.T, ev speech.Event, start time.Time) {
	t.Helper()
	if ev.Seq <= e.seq || ev.SessionID != e.id {
		t.Fatalf("event out of order: %+v after %+v", ev, e.last)
	}
	e.seq, e.last = ev.Seq, ev
	switch ev.Type {
	case speech.EventTranscriptPartial, speech.EventTranscriptFinal:
		segment := ev.Payload.(speech.Segment)
		if segment.Text != "" && e.first == 0 {
			e.first = time.Since(start)
			t.Logf("first useful %s at %s: %q", ev.Type, e.first, segment.Text)
		}
		if ev.Type == speech.EventTranscriptPartial {
			e.partial = segment
		} else {
			e.finals = append(e.finals, segment)
		}
	case speech.EventError, speech.EventTranscriptCorrected:
		t.Fatalf("unexpected event in raw session: %+v", ev)
	}
}

func (e *streamingEvents) drain(t *testing.T, s speech.Session, start time.Time) {
	t.Helper()
	for {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				t.Fatalf("session closed before finish or cancel: %+v", e.last)
			}
			e.record(t, ev, start)
		default:
			return
		}
	}
}

func (e *streamingEvents) terminal(t *testing.T, ctx context.Context, s speech.Session, start time.Time, want speech.EventType) {
	t.Helper()
	for {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				if e.last.Type != want {
					t.Fatalf("terminal event = %+v, want %s", e.last, want)
				}
				return
			}
			if e.last.Type == want {
				t.Fatalf("event after terminal: %+v", ev)
			}
			e.record(t, ev, start)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func openStreamingSession(t *testing.T, ctx context.Context, c *client.Client, cfg speech.SessionConfig, want speech.Streaming) (speech.Session, *streamingEvents) {
	t.Helper()
	opened := time.Now()
	s, err := c.NewSession(ctx, cfg)
	// A terminal event may arrive before the server releases its session slot.
	for errors.Is(err, speech.ErrResourceExhausted) && time.Since(opened) < 2*time.Second {
		time.Sleep(20 * time.Millisecond)
		s, err = c.NewSession(ctx, cfg)
	}
	if err != nil {
		t.Fatalf("open %s with streaming %q: %v", cfg.Model, cfg.Streaming, err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ev := <-s.Events()
	p, ok := ev.Payload.(speech.SessionCreatedPayload)
	if ev.Type != speech.EventSessionCreated || !ok || p.Streaming != want {
		t.Fatalf("session.created = %+v, want streaming %q", ev, want)
	}
	if want == speech.StreamingTrue && p.Segmentation != speech.SegmentationNative {
		t.Fatalf("true streaming segmentation = %q, want native", p.Segmentation)
	}
	return s, &streamingEvents{seq: ev.Seq, id: ev.SessionID, last: ev}
}

func feedStreamingSample(t *testing.T, ctx context.Context, s speech.Session, events *streamingEvents, pcm []byte, start time.Time) {
	t.Helper()
	for len(pcm) > 0 {
		n := min(3200, len(pcm))
		if err := s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: pcm[:n]}); err != nil {
			t.Fatal(err)
		}
		pcm = pcm[n:]
		events.drain(t, s, start)
		// Pace 100 ms frames so the service can decode while input is arriving.
		time.Sleep(50 * time.Millisecond)
	}
	events.drain(t, s, start)
}

func checkStreamingRaw(t *testing.T, result speech.Transcript, events *streamingEvents) {
	t.Helper()
	if result.RawText == "" || result.SelectedText != result.RawText || result.NormalizedText != "" || result.RewrittenText != "" ||
		result.Mode != speech.ModeRaw || result.Purpose != speech.PurposeAssessment ||
		!slices.Equal(result.Segments, events.finals) {
		t.Fatalf("unexpected raw result %+v, final events %+v", result, events.finals)
	}
	rest := result.RawText
	for i, seg := range result.Segments {
		gap, next, ok := strings.Cut(rest, seg.Text)
		if !ok || (gap != "" && (i == 0 || gap != " ")) || seg.Text == "" || seg.EndSample <= seg.StartSample {
			t.Fatalf("segment %+v missing from raw text %q", seg, result.RawText)
		}
		rest = next
	}
	if rest != "" {
		t.Fatalf("raw text has an unrecognized suffix: %q", rest)
	}
}

func TestNativeEmbeddedStreamingSDK(t *testing.T) {
	c := streamingSDK(t, "EMBEDDED")
	pcm := streamingPCM(t)
	ctx, cancel := context.WithTimeout(context.Background(), 75*time.Second)
	defer cancel()
	cfg := speech.SessionConfig{Model: sdkZipformerModel, Streaming: speech.StreamingTrue, Preview: true, Mode: speech.ModeRaw, Purpose: speech.PurposeAssessment}
	if s, err := c.NewSession(ctx, speech.SessionConfig{Model: cfg.Model, Streaming: speech.StreamingOffline}); s != nil || !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("Zipformer with offline: session=%v, error=%v", s, err)
	}

	opened := time.Now()
	s, events := openStreamingSession(t, ctx, c, cfg, speech.StreamingTrue)
	t.Logf("handshake %s, sample %d frames", time.Since(opened), len(pcm)/2)
	if err := s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 3202)}); !errors.Is(err, speech.ErrInvalidArgument) {
		t.Fatalf("oversized frame with confirmed admission: %v", err)
	}
	start := time.Now()
	feedStreamingSample(t, ctx, s, events, pcm, start)
	feedStreamingSample(t, ctx, s, events, make([]byte, 4*32000), start)
	if events.first == 0 || events.partial.Text == "" || len(events.finals) == 0 {
		t.Fatalf("missing useful partial or endpoint final before finish: %+v", events)
	}
	t.Logf("endpoint finals before tail input: %+v", events.finals)
	feedStreamingSample(t, ctx, s, events, pcm, start)
	beforeFinish := len(events.finals)
	closedAt := time.Now()
	result, err := s.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	events.terminal(t, ctx, s, start, speech.EventSessionCompleted)
	checkStreamingRaw(t, result, events)
	if len(events.finals) <= beforeFinish || events.finals[beforeFinish].StartSample < int64(len(pcm)/2) {
		t.Fatalf("missing tail final at finish: before=%d finals=%+v", beforeFinish, events.finals)
	}
	t.Logf("finish %s, tail %+v, raw %q", time.Since(closedAt), events.finals[beforeFinish:], result.RawText)

	s, events = openStreamingSession(t, ctx, c, cfg, speech.StreamingTrue)
	start = time.Now()
	feedStreamingSample(t, ctx, s, events, pcm, start)
	if events.partial.Text == "" {
		t.Fatal("missing live recognition before cancel")
	}
	cancelAt := time.Now()
	if err := s.Cancel(); err != nil {
		t.Fatal(err)
	}
	events.terminal(t, ctx, s, start, speech.EventSessionCanceled)
	if _, err := s.Finish(ctx); !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("finish after cancel: %v", err)
	}
	if err := s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: pcm[:3200]}); !errors.Is(err, speech.ErrCanceled) {
		t.Fatalf("feed after cancel: %v", err)
	}
	t.Logf("canceled and closed event stream in %s", time.Since(cancelAt))

	cfg.Model, cfg.Streaming, cfg.Preview = "sensevoice-int8", "", false
	s, events = openStreamingSession(t, ctx, c, cfg, speech.StreamingSimulated)
	start = time.Now()
	feedStreamingSample(t, ctx, s, events, pcm, start)
	result, err = s.Finish(ctx)
	if err != nil {
		t.Fatal(err)
	}
	events.terminal(t, ctx, s, start, speech.EventSessionCompleted)
	checkStreamingRaw(t, result, events)
	t.Logf("Zipformer rejected an offline request; SenseVoice default retry raw %q in %s", result.RawText, time.Since(start))

	for _, mode := range []speech.Streaming{speech.StreamingOffline, speech.StreamingSimulated} {
		cfg.Streaming = mode
		s, events = openStreamingSession(t, ctx, c, cfg, speech.StreamingSimulated)
		start = time.Now()
		if err := s.Cancel(); err != nil {
			t.Fatal(err)
		}
		events.terminal(t, ctx, s, start, speech.EventSessionCanceled)
		t.Logf("SenseVoice handshake %q negotiated simulated_streaming", mode)
	}
}

func TestNativeWorkerRejectsStreamingSDK(t *testing.T) {
	c := streamingSDK(t, "WORKER")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	models, err := c.Models(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, model := range models {
		if model.ID == sdkZipformerModel && slices.Contains(model.Capabilities, "streaming:true_streaming") {
			t.Fatalf("Worker advertises a true streaming model: %+v", model)
		}
	}
	start := time.Now()
	s, err := c.NewSession(ctx, speech.SessionConfig{Model: sdkZipformerModel, Streaming: speech.StreamingTrue})
	if s != nil || !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("session=%v error=%v, want UNSUPPORTED", s, err)
	}
	t.Logf("Worker rejected true_streaming in %s: %v", time.Since(start), err)
}
