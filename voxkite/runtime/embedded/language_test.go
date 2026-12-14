package embedded

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type languageRecorder struct {
	asr.ASRProvider
	name       string
	beforeLoad func(speech.ModelSpec)
	mu         sync.Mutex
	loads      []speech.ModelSpec
}

func (p *languageRecorder) Name() string { return p.name }

func (p *languageRecorder) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	p.mu.Lock()
	p.loads = append(p.loads, spec)
	p.mu.Unlock()
	if p.beforeLoad != nil {
		p.beforeLoad(spec)
	}
	if spec.Options["language"] == "de" && p.name == "sherpa" && spec.ID == "sensevoice-int8" {
		return nil, speech.ErrUnsupported
	}
	return p.ASRProvider.Load(ctx, spec)
}

func (p *languageRecorder) languages() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var languages []string
	for _, spec := range p.loads {
		languages = append(languages, spec.Options["language"])
	}
	return languages
}

func newLanguageRuntime(t *testing.T, provider, id, defaultLanguage string, options map[string]string, residentLimit int64) (*Runtime, *languageRecorder) {
	t.Helper()
	var recorder *languageRecorder
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.ASR.Model = id
		o.Config.ASR.Language = defaultLanguage
		o.Config.Resources.MaxSessions = 8
		o.Config.Resources.MaxPendingSegments = 16
		caps := speech.ModelCapabilities{
			ID: id, Task: TaskASR, Streaming: speech.StreamingOffline,
			Languages: []string{"auto", "zh", "en", "ja", "ko", "yue"},
		}
		recorder = &languageRecorder{ASRProvider: mock.NewASRProvider(mock.ASROptions{Capabilities: caps}), name: provider}
		o.ASR = recorder
		o.Resolver.(StaticResolver).Specs[id] = speech.ModelSpec{ID: id, Options: options}
		if residentLimit > 0 {
			o.ResidentMemory = &ResidentMemoryOptions{
				LimitBytes: residentLimit,
				EstimateModel: func(_ context.Context, spec speech.ModelSpec) (resource.ResidentEstimate, error) {
					if spec.Options[TaskOptionKey] == TaskVAD {
						return resource.ResidentEstimate{ModelBytes: 1}, nil
					}
					return resource.ResidentEstimate{ModelBytes: 5}, nil
				},
			}
		}
	})
	return rt, recorder
}

func TestSenseVoiceEffectiveLanguageLoadOptions(t *testing.T) {
	for _, tc := range []struct {
		name, provider, id, defaultLanguage, specLanguage string
		want                                              []string
	}{
		{"sensevoice", "sherpa", "sensevoice-int8", "zh", "ja", []string{"zh", "en", "auto"}},
		{"empty default", "sherpa", "sensevoice-int8", "", "", []string{"auto", "en", "zh"}},
		{"other provider", "mock", "sensevoice-int8", "zh", "ja", []string{"ja"}},
		{"parakeet", "sherpa", "parakeet-tdt-0.6b-v3-int8", "auto", "en", []string{"en"}},
		{"zipformer", "sherpa", "zipformer-streaming-zh-en", "auto", "", []string{""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			options := map[string]string{"language": tc.specLanguage, "threads": "2"}
			rt, recorder := newLanguageRuntime(t, tc.provider, tc.id, tc.defaultLanguage, options, 0)
			if err := rt.LoadModel(ctx, tc.id, TaskASR); err != nil {
				t.Fatal(err)
			}
			for _, language := range []string{"", tc.defaultLanguage, "en", "auto", "zh", ""} {
				session, err := rt.NewSession(ctx, speech.SessionConfig{Language: language})
				if err != nil {
					t.Fatalf("language %q: %v", language, err)
				}
				if err := session.Close(); err != nil {
					t.Fatal(err)
				}
			}
			if got := recorder.languages(); !slices.Equal(got, tc.want) {
				t.Errorf("provider ModelSpec language options = %q, want %q", got, tc.want)
			}
			if !maps.Equal(options, map[string]string{"language": tc.specLanguage, "threads": "2"}) {
				t.Errorf("resolver options changed: %v", options)
			}
			for _, spec := range recorder.loads {
				if spec.Options["threads"] != "2" {
					t.Errorf("provider ModelSpec lost threads: %v", spec.Options)
				}
			}
		})
	}
}

func TestSenseVoiceLanguageVariantsShareLifecycleAndBudget(t *testing.T) {
	const id = "sensevoice-int8"
	ctx := context.Background()
	rt, recorder := newLanguageRuntime(t, "sherpa", id, "zh", nil, 11)
	type opening struct {
		session speech.Session
		err     error
	}
	start := make(chan struct{})
	results := make(chan opening, 6)
	for _, language := range []string{"", "zh", "", "en", "en", "en"} {
		go func() {
			<-start
			session, err := rt.NewSession(ctx, speech.SessionConfig{Language: language})
			results <- opening{session, err}
		}()
	}
	close(start)
	var sessions []speech.Session
	for range cap(results) {
		result := <-results
		if result.err != nil {
			t.Error(result.err)
			continue
		}
		sessions = append(sessions, result.session)
		t.Cleanup(func() {
			if err := result.session.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	got := recorder.languages()
	slices.Sort(got)
	if !slices.Equal(got, []string{"en", "zh"}) {
		t.Fatalf("provider ModelSpec language options = %q, want one zh and one en", got)
	}
	if got := rt.residentBudget.Snapshot(); got.Active != 3 || got.Used.ModelBytes != 11 {
		t.Fatalf("resident variants and VAD: %+v", got)
	}
	if _, err := rt.NewSession(ctx, speech.SessionConfig{Language: "auto"}); !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("budget exhaustion: %v", err)
	}
	if _, err := rt.NewSession(ctx, speech.SessionConfig{Language: "de"}); !errors.Is(err, speech.ErrUnsupported) {
		t.Errorf("invalid variant while capacity is exhausted: %v", err)
	}
	if err := rt.UnloadModel(ctx, id); !errors.Is(err, speech.ErrModelNotReady) {
		t.Fatalf("unload while active: %v", err)
	}
	for _, session := range sessions {
		if err := session.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := rt.UnloadModel(ctx, id); err != nil {
		t.Fatal(err)
	}
	if status, err := rt.ModelStatus(ctx, id); err != nil || status.State != model.StateAbsent {
		t.Fatalf("unload variants: %+v, %v", status, err)
	}
	if got := rt.residentBudget.Snapshot(); got.Active != 1 || got.Used.ModelBytes != 1 {
		t.Fatalf("resident VAD after unload: %+v", got)
	}

	if _, err := rt.NewSession(ctx, speech.SessionConfig{Language: "de"}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("invalid variant: %v", err)
	}
	if got := rt.residentBudget.Snapshot(); got.Active != 1 || got.Used.ModelBytes != 1 {
		t.Fatalf("resident VAD after rejection: %+v", got)
	}
	entered, resume := make(chan struct{}), make(chan struct{})
	markEntered := sync.OnceFunc(func() { close(entered) })
	releaseLoad := sync.OnceFunc(func() { close(resume) })
	t.Cleanup(releaseLoad)
	recorder.beforeLoad = func(spec speech.ModelSpec) {
		if spec.Options["language"] == "auto" {
			markEntered()
			<-resume
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		session, err := rt.NewSession(canceled, speech.SessionConfig{Language: "auto"})
		results <- opening{session, err}
	}()
	guardWait(t, entered)
	cancel()
	releaseLoad()
	result := <-results
	if result.session != nil {
		t.Errorf("canceled variant returned a session: %v", result.session.Close())
	}
	if !errors.Is(result.err, context.Canceled) && !errors.Is(result.err, speech.ErrCanceled) {
		t.Fatalf("canceled variant: %v", result.err)
	}
	s, err := rt.NewSession(ctx, speech.SessionConfig{Language: "auto"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := recorder.languages(); !slices.Equal(got[2:], []string{"auto"}) {
		t.Fatalf("provider loads after exhaustion, cancellation, and recovery: %q", got)
	}
	if status, err := rt.ModelStatus(ctx, id); err != nil || status.State != model.StateReady || status.RefCount != 0 {
		t.Fatalf("recovered model status: %+v, %v", status, err)
	}
}
