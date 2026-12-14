package embedded

import (
	"context"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

// mockOnlineASRModelID is the identifier of the online mock model.
const mockOnlineASRModelID = "mock-asr-online"

// onlineTestResolver resolves the offline and the online mock models.
func onlineTestResolver() StaticResolver {
	return StaticResolver{Specs: map[string]speech.ModelSpec{
		mockASRModelID:       {ID: mockASRModelID, Version: "v1", Path: "/models/mock-asr"},
		mockVADModelID:       {ID: mockVADModelID, Version: "v1", Path: "/models/mock-vad"},
		mockOnlineASRModelID: {ID: mockOnlineASRModelID, Version: "v1", Path: "/models/mock-asr-online"},
	}}
}

// onlineMockProvider builds the mock provider of the incremental decoders.
// The scripted results are the ones of the offline mock provider: the mock
// decoder has no audio of its own.
func onlineMockProvider() *mock.ASRProvider {
	return mock.NewASRProvider(mock.ASROptions{
		Capabilities: speech.ModelCapabilities{ID: mockOnlineASRModelID, Task: "asr", Streaming: speech.StreamingTrue},
		StreamResults: [][]asr.SegmentResult{
			{{Text: "hello  world", StartSample: 0, EndSample: 160}},
			{},
		},
	})
}

// newOnlineTestRuntime builds a started runtime with the mock providers and
// with the provider of the incremental decoders.
func newOnlineTestRuntime(t *testing.T, online bool) (*Runtime, *mock.ASRProvider, *mock.VADProvider) {
	t.Helper()
	vad := mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability})
	opts := Options{
		Config:     testConfig(),
		ASR:        mock.NewASRProvider(mock.ASROptions{Capabilities: speech.ModelCapabilities{ID: mockASRModelID, Task: "asr", Streaming: speech.StreamingOffline}}),
		VAD:        vad,
		Resolver:   onlineTestResolver(),
		VADModelID: mockVADModelID,
	}
	var provider *mock.ASRProvider
	if online {
		provider = onlineMockProvider()
		opts.OnlineASR = provider
	}
	rt, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt, provider, vad
}

func TestTheStreamingSessionIsUnsupportedWithoutAnOnlineProvider(t *testing.T) {
	rt, _, _ := newOnlineTestRuntime(t, false)
	_, err := rt.NewSession(context.Background(), speech.SessionConfig{
		Model:     mockOnlineASRModelID,
		Streaming: speech.StreamingTrue,
	})
	if err == nil {
		t.Fatal("expected an error")
	}
	if got := speech.CodeOf(err); got != speech.CodeUnsupported {
		t.Fatalf("code = %s, want %s (err=%v)", got, speech.CodeUnsupported, err)
	}
	// The offline sessions are not affected.
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: mockASRModelID})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestTheStreamingSessionUsesTheOnlineProviderAndNoDetectionModel(t *testing.T) {
	rt, provider, vad := newOnlineTestRuntime(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := rt.NewSession(ctx, speech.SessionConfig{
		Model:     mockOnlineASRModelID,
		Streaming: speech.StreamingTrue,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = s.Close() }()

	if got := vad.LoadCalls(); got != 0 {
		t.Fatalf("the detection provider was loaded %d times, want none", got)
	}
	if got := provider.LoadCalls(); got != 1 {
		t.Fatalf("the online provider was loaded %d times, want 1", got)
	}
	// The session declares the true streaming: the decoder delivers the
	// results while the session runs.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		for _, ev := range drainEvents(s) {
			if ev.Type != speech.EventSessionCreated {
				continue
			}
			payload, ok := ev.Payload.(speech.SessionCreatedPayload)
			if !ok {
				t.Fatalf("payload = %T, want speech.SessionCreatedPayload", ev.Payload)
			}
			if payload.Streaming != speech.StreamingTrue {
				t.Fatalf("streaming = %s, want %s", payload.Streaming, speech.StreamingTrue)
			}
			if payload.Segmentation != speech.SegmentationNative {
				t.Fatalf("segmentation = %s, want %s", payload.Segmentation, speech.SegmentationNative)
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the session.created event was not delivered")
}

func TestTheStreamingSessionReportsTheTranscriptOfTheDecoder(t *testing.T) {
	rt, _, _ := newOnlineTestRuntime(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := rt.NewSession(ctx, speech.SessionConfig{
		Model:     mockOnlineASRModelID,
		Streaming: speech.StreamingTrue,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 320)}); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	transcript, err := s.Finish(ctx)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if transcript.RawText != "hello  world" {
		t.Fatalf("raw text = %q, want %q", transcript.RawText, "hello  world")
	}
	if transcript.SelectedText != transcript.RawText {
		t.Fatalf("selected text = %q, want %q", transcript.SelectedText, transcript.RawText)
	}
	if len(transcript.Segments) != 1 {
		t.Fatalf("segments = %+v, want one", transcript.Segments)
	}
	if transcript.Segments[0].SegmentID != 1 {
		t.Fatalf("segment = %+v, want the identifier 1", transcript.Segments[0])
	}
}

func TestTheStreamingSessionAppliesTheTextPolicy(t *testing.T) {
	rt, _, _ := newOnlineTestRuntime(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := rt.NewSession(ctx, speech.SessionConfig{
		Model:     mockOnlineASRModelID,
		Streaming: speech.StreamingTrue,
		Mode:      speech.ModeFast,
	})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Feed(ctx, speech.AudioFrame{Format: speech.FormatPCM16Mono16k, Data: make([]byte, 320)}); err != nil {
		t.Fatalf("Feed: %v", err)
	}
	transcript, err := s.Finish(ctx)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if transcript.Mode != speech.ModeFast {
		t.Fatalf("mode = %q, want %q", transcript.Mode, speech.ModeFast)
	}
	// The normalizer of the runtime collapses the whitespace: the selected
	// text differs from the raw text and the session reports it.
	if transcript.NormalizedText != "hello world" {
		t.Fatalf("normalized text = %q, want %q", transcript.NormalizedText, "hello world")
	}
	if transcript.SelectedText != "hello world" {
		t.Fatalf("selected text = %q, want %q", transcript.SelectedText, "hello world")
	}
	corrected := false
	for _, ev := range drainEvents(s) {
		if ev.Type != speech.EventTranscriptCorrected {
			continue
		}
		payload, ok := ev.Payload.(speech.TranscriptCorrectedPayload)
		if !ok {
			t.Fatalf("payload = %T, want speech.TranscriptCorrectedPayload", ev.Payload)
		}
		if payload.Text != "hello world" {
			t.Fatalf("corrected text = %q, want %q", payload.Text, "hello world")
		}
		if payload.Mode != speech.ModeFast {
			t.Fatalf("corrected mode = %q, want %q", payload.Mode, speech.ModeFast)
		}
		corrected = true
	}
	if !corrected {
		t.Fatal("the session reported no corrected text")
	}
}

func TestTheOfflineSessionStillLoadsTheDetectionModel(t *testing.T) {
	rt, _, vad := newOnlineTestRuntime(t, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := rt.NewSession(ctx, speech.SessionConfig{Model: mockASRModelID})
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	defer func() { _ = s.Close() }()
	if got := vad.LoadCalls(); got != 1 {
		t.Fatalf("the detection provider was loaded %d times, want 1", got)
	}
}

// drainEvents collects the events of a session that are ready.
func drainEvents(s speech.Session) []speech.Event {
	var out []speech.Event
	for {
		select {
		case ev, ok := <-s.Events():
			if !ok {
				return out
			}
			out = append(out, ev)
		default:
			return out
		}
	}
}
