// Package contract_test runs the conformance suite against the embedded
// runtime backed by the mock providers.
//
// The mock providers are deterministic, offline and free of native code: the
// suite runs everywhere and needs neither a model nor a network.
package contract_test

import (
	"context"
	"math"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/pkg/audio"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
	"github.com/ipadroid/voxkite/runtime/embedded"
	"github.com/ipadroid/voxkite/tests/contract"
)

// The identifiers of the mock models.
const (
	mockASRModelID = "mock-asr"
	mockVADModelID = "mock-vad"
)

// testConfig returns a configuration that matches the mock providers.
func testConfig() *config.Config {
	cfg := config.Default()
	cfg.Runtime.Mode = "embedded"
	cfg.ASR.Provider = "mock"
	cfg.ASR.Model = mockASRModelID
	cfg.ASR.Language = ""
	cfg.VAD.Provider = "mock"
	return &cfg
}

// testResolver returns a resolver that knows the two mock models.
func testResolver() embedded.StaticResolver {
	return embedded.StaticResolver{Specs: map[string]speech.ModelSpec{
		mockASRModelID: {ID: mockASRModelID, Version: "v1", Path: "/models/mock-asr"},
		mockVADModelID: {ID: mockVADModelID, Version: "v1", Path: "/models/mock-vad"},
	}}
}

// newEmbedded builds an embedded runtime backed by the mock providers.
//
// The runtime is not started: the conformance suite starts it itself.
func newEmbedded(t *testing.T, rewriter rewrite.Rewriter) *embedded.Runtime {
	t.Helper()
	rt, err := embedded.New(embedded.Options{
		Config: testConfig(),
		ASR: mock.NewASRProvider(mock.ASROptions{
			Capabilities: speech.ModelCapabilities{
				ID:        mockASRModelID,
				Task:      "asr",
				Streaming: speech.StreamingOffline,
			},
		}),
		VAD:        mock.NewVADProvider(mock.VADOptions{Mode: mock.VADFrameProbability}),
		Resolver:   testResolver(),
		VADModelID: mockVADModelID,
		Rewriter:   rewriter,
	})
	if err != nil {
		t.Fatalf("embedded.New: %v", err)
	}
	return rt
}

// TestEmbeddedRuntimeContract runs the whole conformance suite against the
// embedded runtime.
func TestEmbeddedRuntimeContract(t *testing.T) {
	contract.RunWith(t, contract.Options{
		Factory: func(t *testing.T) speech.Runtime {
			return newEmbedded(t, nil)
		},
		Model: mockASRModelID,
	})
}

// TestEmbeddedAssessmentNeverCallsTheRewriter checks the assessment policy
// against the providers themselves.
//
// The generic suite can only observe that an assessment transcript carries no
// processed text and no corrected event. Here the mock rewriter counts its
// calls: an assessment session must not reach it at all.
func TestEmbeddedAssessmentNeverCallsTheRewriter(t *testing.T) {
	rewriter := mock.NewRewriter(mock.RewriterOptions{
		RewriteFunc: func(req rewrite.RewriteRequest) (string, error) {
			return "rewritten: " + req.Text, nil
		},
	})
	rt := newEmbedded(t, rewriter)
	ctx := context.Background()
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() {
		if err := rt.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	}()

	// A general session in the rewrite mode reaches the rewriter and
	// announces the corrected transcript.
	general := openSession(t, rt, speech.SessionConfig{Mode: speech.ModeRewrite})
	generalTranscript, generalEvents := runSession(t, general)
	if generalTranscript.RewrittenText == "" {
		t.Errorf("the general session ran no rewriter: %+v", generalTranscript)
	}
	if got := rewriter.RewriteCalls(); got != 1 {
		t.Errorf("the rewriter was called %d times by a general session, want 1", got)
	}
	if corrected := countEvents(generalEvents, speech.EventTranscriptCorrected); corrected != 1 {
		t.Errorf("the general session announced %d corrected transcripts, want 1", corrected)
	}

	// An assessment session reaches the rewriter never.
	assessment := openSession(t, rt, speech.SessionConfig{
		Mode:    speech.ModeRaw,
		Purpose: speech.PurposeAssessment,
	})
	assessmentTranscript, assessmentEvents := runSession(t, assessment)
	if got := rewriter.RewriteCalls(); got != 1 {
		t.Errorf("the rewriter was called %d times, want 1: an assessment session reached it", got)
	}
	if corrected := countEvents(assessmentEvents, speech.EventTranscriptCorrected); corrected != 0 {
		t.Errorf("the assessment session announced %d corrected transcripts, want none", corrected)
	}
	if assessmentTranscript.NormalizedText != "" || assessmentTranscript.RewrittenText != "" {
		t.Errorf("the assessment produced a processed text: %+v", assessmentTranscript)
	}
	if assessmentTranscript.SelectedText != assessmentTranscript.RawText {
		t.Errorf("SelectedText = %q, want the raw text %q", assessmentTranscript.SelectedText, assessmentTranscript.RawText)
	}
	if assessmentTranscript.Purpose != speech.PurposeAssessment {
		t.Errorf("Purpose = %q, want assessment", assessmentTranscript.Purpose)
	}

	// A general session in the fast mode runs the normalizer but never the
	// rewriter: the rewriter belongs to the modes that rewrite.
	fast := openSession(t, rt, speech.SessionConfig{Mode: speech.ModeFast})
	fastTranscript, fastEvents := runSession(t, fast)
	if got := rewriter.RewriteCalls(); got != 1 {
		t.Errorf("the rewriter was called %d times by a fast session, want 1", got)
	}
	if fastTranscript.NormalizedText == "" {
		t.Errorf("the fast session ran no normalizer: %+v", fastTranscript)
	}
	if corrected := countEvents(fastEvents, speech.EventTranscriptCorrected); corrected != 0 {
		t.Errorf("the fast session announced %d corrected transcripts, want none", corrected)
	}
}

// openSession opens a session of the embedded runtime.
func openSession(t *testing.T, rt *embedded.Runtime, cfg speech.SessionConfig) speech.Session {
	t.Helper()
	if cfg.Format == (speech.AudioFormat{}) {
		cfg.Format = speech.FormatPCM16Mono16k
	}
	if cfg.Model == "" {
		cfg.Model = mockASRModelID
	}
	sess, err := rt.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}
	t.Cleanup(func() {
		if err := sess.Close(); err != nil {
			t.Errorf("the Close of the session: %v", err)
		}
	})
	return sess
}

// runSession feeds three seconds of speech to a session, finishes it and
// returns the transcript and the events of the session.
func runSession(t *testing.T, sess speech.Session) (speech.Transcript, []speech.Event) {
	t.Helper()
	ctx := context.Background()

	const rate = 16000
	samples := make([]float32, 3*rate)
	for i := rate; i < 2*rate; i++ {
		samples[i] = float32(0.5 * math.Sin(2*math.Pi*440*float64(i)/rate))
	}
	pcm, err := audio.Float32ToPCM16(samples, nil)
	if err != nil {
		t.Fatalf("Float32ToPCM16: %v", err)
	}
	const chunk = 8192
	for offset := 0; offset < len(pcm); offset += chunk {
		end := offset + chunk
		if end > len(pcm) {
			end = len(pcm)
		}
		if err := sess.Feed(ctx, speech.AudioFrame{
			Format:      speech.FormatPCM16Mono16k,
			Data:        pcm[offset:end],
			StartSample: int64(offset / 2),
		}); err != nil {
			t.Fatalf("Feed: %v", err)
		}
	}
	transcript, err := sess.Finish(ctx)
	if err != nil {
		t.Fatalf("Finish: %v", err)
	}
	var events []speech.Event
	for ev := range sess.Events() {
		events = append(events, ev)
	}
	return transcript, events
}

// countEvents returns the number of events of a type.
func countEvents(events []speech.Event, eventType speech.EventType) int {
	count := 0
	for _, ev := range events {
		if ev.Type == eventType {
			count++
		}
	}
	return count
}
