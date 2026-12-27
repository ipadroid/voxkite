package services

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type vocabFakeSession struct {
	cfg       speech.SessionConfig
	events    chan speech.Event
	partial   string
	finalSeg  string
	tr        speech.Transcript
	fedCh     chan struct{}
	mu        sync.Mutex
	finished  bool
	canceled  bool
	closeOnce sync.Once
	fedOnce   sync.Once
}

func (s *vocabFakeSession) Events() <-chan speech.Event { return s.events }

func (s *vocabFakeSession) Feed(ctx context.Context, _ speech.AudioFrame) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.canceled || s.finished {
		return speech.ErrCanceled
	}
	if s.partial != "" {
		s.events <- speech.Event{
			Type:    speech.EventTranscriptPartial,
			Payload: speech.Segment{SegmentID: 1, Revision: 1, StartSample: 0, EndSample: 3200, Text: s.partial},
		}
		s.partial = ""
	}
	if s.finalSeg != "" {
		s.events <- speech.Event{
			Type:    speech.EventTranscriptFinal,
			Payload: speech.Segment{SegmentID: 1, Revision: 2, StartSample: 0, EndSample: 6400, Text: s.finalSeg},
		}
		s.finalSeg = ""
	}
	if s.fedCh != nil {
		s.fedOnce.Do(func() { close(s.fedCh) })
	}
	return nil
}

func (s *vocabFakeSession) Finish(_ context.Context) (speech.Transcript, error) {
	s.mu.Lock()
	s.finished = true
	s.mu.Unlock()
	tr := s.tr
	s.events <- speech.Event{Type: speech.EventSessionCompleted, Payload: tr}
	s.closeOnce.Do(func() { close(s.events) })
	return tr, nil
}

func (s *vocabFakeSession) Cancel() error {
	s.mu.Lock()
	s.canceled = true
	s.mu.Unlock()
	s.events <- speech.Event{Type: speech.EventSessionCanceled}
	s.closeOnce.Do(func() { close(s.events) })
	return nil
}

func (s *vocabFakeSession) Close() error {
	s.mu.Lock()
	s.canceled = true
	s.mu.Unlock()
	s.closeOnce.Do(func() { close(s.events) })
	return nil
}

type vocabFakeClient struct {
	sessionFn  func(cfg speech.SessionConfig) *vocabFakeSession
	transcribe func(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error)
}

func (c *vocabFakeClient) NewSession(_ context.Context, cfg speech.SessionConfig) (speech.Session, error) {
	return c.sessionFn(cfg), nil
}

func (c *vocabFakeClient) Transcribe(ctx context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
	if _, err := io.ReadAll(in.Audio); err != nil {
		return speech.Transcript{}, err
	}
	return c.transcribe(ctx, in)
}

func newVocabTestPreferenceService(t *testing.T, terms ...preferences.VocabularyTerm) *PreferenceService {
	t.Helper()
	mgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	svc := NewPreferenceService(mgr, nil)
	for _, term := range terms {
		if _, err := svc.UpsertTerm(term); err != nil {
			t.Fatalf("UpsertTerm(%s): %v", term.Source, err)
		}
	}
	return svc
}

func newVocabTestHarness(t *testing.T, prefSvc *PreferenceService, cli SpeechClient) (*SpeechService, *fakeCaptureProvider) {
	t.Helper()
	var rt *RuntimeService
	if prefSvc != nil {
		rt = NewRuntimeService(RuntimeConfig{
			DataDir:     t.TempDir(),
			Preferences: prefSvc,
		})
	}
	capProv := &fakeCaptureProvider{
		devices: []audio.Device{{ID: "default", Name: "Default Mic", IsDefault: true}},
		perm:    audio.PermissionStatus{Microphone: "granted"},
	}
	svc := NewSpeechService(rt, NewAudioService(capProv))
	svc.clientFactory = func() (SpeechClient, error) { return cli, nil }
	return svc, capProv
}

func emitSingleAudioFrame(t *testing.T, capProv *fakeCaptureProvider, fedCh <-chan struct{}) {
	t.Helper()
	capProv.mu.Lock()
	var st *fakeCaptureStream
	if len(capProv.streams) > 0 {
		st = capProv.streams[len(capProv.streams)-1]
	}
	capProv.mu.Unlock()
	if st == nil || st.emit == nil {
		t.Fatal("missing capture stream emit callback")
	}
	st.emit(make([]byte, 640))
	select {
	case <-fedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for audio frame feed")
	}
}

func TestVocab_PublicRealtimeAppliesGlobalOnce_ChainedNoDoubleApply(t *testing.T) {
	prefSvc := newVocabTestPreferenceService(t,
		preferences.VocabularyTerm{ID: "t1", Source: "foo", Target: "bar", Scope: "global", Enabled: true},
		preferences.VocabularyTerm{ID: "t2", Source: "bar", Target: "baz", Scope: "global", Enabled: true},
		preferences.VocabularyTerm{ID: "t3", Source: "hello", Target: "hi", Scope: "global", Enabled: false},
		preferences.VocabularyTerm{ID: "t4", Source: "voxkite", Target: "VK", Scope: "app:notes", Enabled: true},
	)

	fedCh := make(chan struct{})
	cli := &vocabFakeClient{
		sessionFn: func(cfg speech.SessionConfig) *vocabFakeSession {
			return &vocabFakeSession{
				cfg:      cfg,
				events:   make(chan speech.Event, 16),
				partial:  "hello foo partial",
				finalSeg: "hello foo final",
				fedCh:    fedCh,
				tr: speech.Transcript{
					RawText:        "hello foo voxkite",
					NormalizedText: "Hello foo voxkite.",
					SelectedText:   "Hello foo voxkite.",
					Mode:           speech.ModeFast,
					Segments: []speech.Segment{
						{SegmentID: 1, Revision: 2, StartSample: 1600, EndSample: 8000, Text: "hello foo voxkite", Language: "en"},
					},
				},
			}
		},
	}
	svc, capProv := newVocabTestHarness(t, prefSvc, cli)

	var mu sync.Mutex
	var partials, finals, completed []ASRTextEvent
	pfDone := make(chan struct{})
	var pfOnce sync.Once
	svc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
		mu.Lock()
		switch name {
		case EventASRPartial:
			partials = append(partials, ev)
		case EventASRFinal:
			finals = append(finals, ev)
		case EventASRCompleted:
			completed = append(completed, ev)
		}
		ready := len(partials) >= 1 && len(finals) >= 1
		mu.Unlock()
		if ready {
			pfOnce.Do(func() { close(pfDone) })
		}
	}, nil)

	ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8", Mode: "fast"})
	if err != nil {
		t.Fatalf("StartRealtime: %v", err)
	}
	emitSingleAudioFrame(t, capProv, fedCh)
	select {
	case <-pfDone:
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for partial and final events")
	}

	ev, err := svc.StopRealtime(ref.SessionID)
	if err != nil {
		t.Fatalf("StopRealtime: %v", err)
	}

	const wantSelected = "Hello bar voxkite."
	if ev.SelectedText != wantSelected || ev.Text != wantSelected {
		t.Fatalf("StopRealtime got SelectedText=%q Text=%q, want %q", ev.SelectedText, ev.Text, wantSelected)
	}
	if ev.RawText != "hello foo voxkite" {
		t.Fatalf("RawText mutated: got %q", ev.RawText)
	}
	if len(ev.Segments) != 1 || ev.Segments[0].Text != "hello foo voxkite" || ev.Segments[0].StartSample != 1600 || ev.Segments[0].EndSample != 8000 || ev.Segments[0].StartMs == nil || *ev.Segments[0].StartMs != 100 || ev.Segments[0].EndMs == nil || *ev.Segments[0].EndMs != 500 {
		t.Fatalf("Segments/timeline mutated: %+v", ev.Segments)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(completed) != 1 || completed[0].SelectedText != wantSelected || completed[0].Text != wantSelected || completed[0].RawText != "hello foo voxkite" {
		t.Fatalf("unexpected completed events: %+v", completed)
	}
	if len(partials) != 1 || partials[0].Text != "hello foo partial" {
		t.Fatalf("partial must emit once without vocab, got %+v", partials)
	}
	if len(finals) != 1 || finals[0].Text != "hello foo final" {
		t.Fatalf("final must emit once without vocab, got %+v", finals)
	}
}

func TestVocab_ModesAndStructuredFallback(t *testing.T) {
	cases := []struct {
		name         string
		reqMode      string
		tr           speech.Transcript
		wantSelected string
	}{
		{
			name:    "raw_skips_even_if_returned_fast",
			reqMode: "raw",
			tr: speech.Transcript{
				RawText:        "foo",
				NormalizedText: "foo",
				SelectedText:   "foo",
				Mode:           speech.ModeFast,
			},
			wantSelected: "foo",
		},
		{
			name:    "returned_raw_skips",
			reqMode: "fast",
			tr: speech.Transcript{
				RawText:      "foo",
				SelectedText: "foo",
				Mode:         speech.ModeRaw,
			},
			wantSelected: "foo",
		},
		{
			name:    "returned_assessment_skips",
			reqMode: "fast",
			tr: speech.Transcript{
				RawText:        "foo",
				NormalizedText: "foo",
				SelectedText:   "foo",
				Mode:           speech.Mode("assessment"),
				Purpose:        speech.PurposeAssessment,
			},
			wantSelected: "foo",
		},
		{
			name:    "returned_unknown_mode_skips",
			reqMode: "fast",
			tr: speech.Transcript{
				RawText:        "foo",
				NormalizedText: "foo",
				SelectedText:   "foo",
				Mode:           speech.Mode("experimental"),
			},
			wantSelected: "foo",
		},
		{
			name:    "fast_applies_vocab",
			reqMode: "fast",
			tr: speech.Transcript{
				RawText:        "foo",
				NormalizedText: "Foo.",
				SelectedText:   "Foo.",
				Mode:           speech.ModeFast,
			},
			wantSelected: "bar.",
		},
		{
			name:    "smart_applies_vocab",
			reqMode: "smart",
			tr: speech.Transcript{
				RawText:       "foo",
				RewrittenText: "Foo, updated.",
				SelectedText:  "Foo, updated.",
				Mode:          speech.ModeSmart,
			},
			wantSelected: "bar, updated.",
		},
		{
			name:    "rewrite_applies_vocab",
			reqMode: "rewrite",
			tr: speech.Transcript{
				RawText:       "foo",
				RewrittenText: "Foo rewritten.",
				SelectedText:  "Foo rewritten.",
				Mode:          speech.ModeRewrite,
			},
			wantSelected: "bar rewritten.",
		},
		{
			name:    "unknown_fallback_warning_with_empty_rewritten_skips",
			reqMode: "smart",
			tr: speech.Transcript{
				RawText:        "foo",
				NormalizedText: "Foo.",
				RewrittenText:  "",
				SelectedText:   "foo",
				Mode:           speech.ModeSmart,
				Warnings:       []string{"custom fallback: unknown reason"},
			},
			wantSelected: "foo",
		},
		{
			name:    "unknown_fallback_warning_fast_empty_normalized_skips",
			reqMode: "fast",
			tr: speech.Transcript{
				RawText:        "foo",
				NormalizedText: "",
				SelectedText:   "foo",
				Mode:           speech.ModeFast,
				Warnings:       []string{"任意未知中文回退提示"},
			},
			wantSelected: "foo",
		},
		{
			name:    "real_success_same_as_raw_with_unrelated_warning_applies",
			reqMode: "smart",
			tr: speech.Transcript{
				RawText:        "foo",
				NormalizedText: "foo",
				RewrittenText:  "foo",
				SelectedText:   "foo",
				Mode:           speech.ModeSmart,
				Warnings:       []string{"unrelated notice: high latency"},
			},
			wantSelected: "bar",
		},
		{
			name:    "fast_success_same_as_raw_with_unrelated_warning_applies",
			reqMode: "fast",
			tr: speech.Transcript{
				RawText:        "foo",
				NormalizedText: "foo",
				SelectedText:   "foo",
				Mode:           speech.ModeFast,
				Warnings:       []string{"unrelated notice"},
			},
			wantSelected: "bar",
		},
	}

	wavPath := filepath.Join(t.TempDir(), "modes.wav")
	buildTestWAV(t, wavPath, 1600)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prefSvc := newVocabTestPreferenceService(t,
				preferences.VocabularyTerm{ID: "t1", Source: "foo", Target: "bar", Scope: "global", Enabled: true},
			)
			cli := &vocabFakeClient{
				sessionFn: func(cfg speech.SessionConfig) *vocabFakeSession {
					return &vocabFakeSession{cfg: cfg, events: make(chan speech.Event, 8), tr: tc.tr}
				},
				transcribe: func(_ context.Context, _ speech.TranscribeRequest) (speech.Transcript, error) {
					return tc.tr, nil
				},
			}
			svc, _ := newVocabTestHarness(t, prefSvc, cli)

			ref, err := svc.StartRealtime(RealtimeStartRequest{Model: "sensevoice-int8", Mode: tc.reqMode})
			if err != nil {
				t.Fatalf("StartRealtime: %v", err)
			}
			ev, err := svc.StopRealtime(ref.SessionID)
			if err != nil {
				t.Fatalf("StopRealtime: %v", err)
			}
			if ev.SelectedText != tc.wantSelected || ev.Text != tc.wantSelected {
				t.Fatalf("realtime got SelectedText=%q Text=%q, want %q", ev.SelectedText, ev.Text, tc.wantSelected)
			}
			if len(ev.Warnings) != len(tc.tr.Warnings) {
				t.Fatalf("realtime warnings mutated: got %v, want %v", ev.Warnings, tc.tr.Warnings)
			}

			res, err := svc.TranscribeWAVSync(context.Background(), TranscribeFileRequest{
				FilePath: wavPath, Model: "sensevoice-int8", Mode: tc.reqMode,
			})
			if err != nil {
				t.Fatalf("TranscribeWAVSync: %v", err)
			}
			if res.SelectedText != tc.wantSelected {
				t.Fatalf("sync got SelectedText=%q, want %q", res.SelectedText, tc.wantSelected)
			}
			if len(res.Warnings) != len(tc.tr.Warnings) {
				t.Fatalf("sync warnings mutated: got %v, want %v", res.Warnings, tc.tr.Warnings)
			}
		})
	}
}

func TestVocab_TranscribeFile_AppliesGlobalOnceAndPreservesTimeline(t *testing.T) {
	prefSvc := newVocabTestPreferenceService(t,
		preferences.VocabularyTerm{ID: "t1", Source: "alpha", Target: "beta", Scope: "global", Enabled: true},
		preferences.VocabularyTerm{ID: "t2", Source: "beta", Target: "gamma", Scope: "global", Enabled: true},
	)
	cli := &vocabFakeClient{
		transcribe: func(_ context.Context, in speech.TranscribeRequest) (speech.Transcript, error) {
			return speech.Transcript{
				RawText:        "alpha test",
				NormalizedText: "Alpha test.",
				RewrittenText:  "Alpha test!",
				SelectedText:   "Alpha test!",
				Mode:           in.Mode,
				Segments:       []speech.Segment{{SegmentID: 1, StartSample: 0, EndSample: 16000, Text: "alpha test"}},
			}, nil
		},
	}
	svc, _ := newVocabTestHarness(t, prefSvc, cli)

	wavPath := filepath.Join(t.TempDir(), "sample.wav")
	buildTestWAV(t, wavPath, 1600)

	var mu sync.Mutex
	var completed *ASRTextEvent
	done := make(chan struct{})
	svc.SetCallbacks(nil, func(name string, ev ASRTextEvent) {
		if name == EventASRCompleted {
			mu.Lock()
			copyEv := ev
			completed = &copyEv
			mu.Unlock()
		}
	}, func(_ string, ev TaskProgressEvent) {
		if ev.Terminal {
			close(done)
		}
	})

	ref, err := svc.TranscribeFile(TranscribeFileRequest{FilePath: wavPath, Model: "sensevoice-int8", Mode: "smart"})
	if err != nil {
		t.Fatalf("TranscribeFile: %v", err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout waiting TranscribeFile")
	}

	res, err := svc.GetFileTaskResult(ref.TaskID)
	if err != nil {
		t.Fatalf("GetFileTaskResult: %v", err)
	}
	const wantSelected = "beta test!"
	if res.SelectedText != wantSelected || res.RawText != "alpha test" {
		t.Fatalf("unexpected file result: %+v", res)
	}
	if len(res.Segments) != 1 || res.Segments[0].Text != "alpha test" || res.Segments[0].EndMs == nil || *res.Segments[0].EndMs != 1000 {
		t.Fatalf("Segments mutated: %+v", res.Segments)
	}

	mu.Lock()
	defer mu.Unlock()
	if completed == nil || completed.SelectedText != wantSelected || completed.Text != wantSelected {
		t.Fatalf("unexpected completed event: %+v", completed)
	}
}

func TestVocab_DictationPrivateStartRealtimeDoesNotDuplicate(t *testing.T) {
	prefSvc := newVocabTestPreferenceService(t,
		preferences.VocabularyTerm{ID: "t1", Source: "foo", Target: "bar", Scope: "global", Enabled: true},
		preferences.VocabularyTerm{ID: "t2", Source: "bar", Target: "baz", Scope: "global", Enabled: true},
	)
	fedCh := make(chan struct{})
	cli := &vocabFakeClient{
		sessionFn: func(cfg speech.SessionConfig) *vocabFakeSession {
			return &vocabFakeSession{
				cfg:    cfg,
				events: make(chan speech.Event, 8),
				fedCh:  fedCh,
				tr: speech.Transcript{
					RawText:        "foo",
					NormalizedText: "foo",
					SelectedText:   "foo",
					Mode:           speech.ModeFast,
				},
			}
		},
	}
	svc, capProv := newVocabTestHarness(t, prefSvc, cli)

	ref, err := svc.startRealtime(context.Background(), RealtimeStartRequest{Model: "sensevoice-int8", Mode: "fast"})
	if err != nil {
		t.Fatalf("startRealtime: %v", err)
	}
	emitSingleAudioFrame(t, capProv, fedCh)

	ev, err := svc.StopRealtime(ref.SessionID)
	if err != nil {
		t.Fatalf("StopRealtime: %v", err)
	}
	if ev.SelectedText != "foo" || ev.Text != "foo" {
		t.Fatalf("dictation private path must not apply vocab, got SelectedText=%q Text=%q", ev.SelectedText, ev.Text)
	}
	finalOut, err := prefSvc.ApplyEnabledTerms(ev.SelectedText, preferences.GlobalScope)
	if err != nil || finalOut != "bar" {
		t.Fatalf("Coordinator single-pass got (%q, %v), want %q", finalOut, err, "bar")
	}
}

func TestVocab_NilRuntimeOrPreferencesSafe_AndToggleTerm(t *testing.T) {
	wavPath := filepath.Join(t.TempDir(), "vocab.wav")
	buildTestWAV(t, wavPath, 1600)

	newClient := func() *vocabFakeClient {
		return &vocabFakeClient{
			sessionFn: func(cfg speech.SessionConfig) *vocabFakeSession {
				return &vocabFakeSession{
					cfg:    cfg,
					events: make(chan speech.Event, 8),
					tr:     speech.Transcript{RawText: "foo", NormalizedText: "foo", SelectedText: "foo", Mode: speech.ModeFast},
				}
			},
			transcribe: func(_ context.Context, _ speech.TranscribeRequest) (speech.Transcript, error) {
				return speech.Transcript{RawText: "foo", NormalizedText: "foo", SelectedText: "foo", Mode: speech.ModeFast}, nil
			},
		}
	}

	for _, tc := range []struct {
		name    string
		prefSvc *PreferenceService
		withRT  bool
	}{
		{name: "nil_runtime", prefSvc: nil, withRT: false},
		{name: "nil_preferences", prefSvc: nil, withRT: true},
		{name: "unready_preferences", prefSvc: &PreferenceService{}, withRT: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newVocabTestHarness(t, tc.prefSvc, newClient())
			if tc.withRT && svc.runtime == nil {
				svc.runtime = NewRuntimeService(RuntimeConfig{DataDir: t.TempDir(), Preferences: tc.prefSvc})
			}
			res, err := svc.TranscribeWAVSync(context.Background(), TranscribeFileRequest{
				FilePath: wavPath, Model: "sensevoice-int8", Mode: "fast",
			})
			if err != nil || res.SelectedText != "foo" {
				t.Fatalf("TranscribeWAVSync got (%+v, %v)", res, err)
			}
		})
	}

	prefSvc := newVocabTestPreferenceService(t,
		preferences.VocabularyTerm{ID: "t1", Source: "foo", Target: "bar", Scope: "global", Enabled: true},
	)
	svc, _ := newVocabTestHarness(t, prefSvc, newClient())
	if res, err := svc.TranscribeWAVSync(context.Background(), TranscribeFileRequest{
		FilePath: wavPath, Model: "sensevoice-int8", Mode: "fast",
	}); err != nil || res.SelectedText != "bar" {
		t.Fatalf("enabled got (%+v, %v)", res, err)
	}
	if _, err := prefSvc.ToggleTerm("t1", false); err != nil {
		t.Fatalf("ToggleTerm(false): %v", err)
	}
	if res, err := svc.TranscribeWAVSync(context.Background(), TranscribeFileRequest{
		FilePath: wavPath, Model: "sensevoice-int8", Mode: "fast",
	}); err != nil || res.SelectedText != "foo" {
		t.Fatalf("disabled got (%+v, %v)", res, err)
	}
}
