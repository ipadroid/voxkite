package embedded

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/internal/scheduler"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func residentSynthRuntime(t *testing.T, m *synthModel, estimate func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error)) *Runtime {
	t.Helper()
	return newTestRuntime(t, func(o *Options) {
		o.TTS = &synthProvider{model: m}
		resolver := testResolver()
		resolver.Specs["tts"] = speech.ModelSpec{ID: "tts", Version: "v1", Path: "/models/tts", Options: map[string]string{"key": "original"}}
		o.Resolver = resolver
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 4}, nil
		}, EstimateSynthesis: estimate}
	})
}
func workspace(t *testing.T, r *Runtime, want int64) {
	t.Helper()
	if got := r.residentBudget.Snapshot().Used.WorkspaceBytes; got != want {
		t.Fatalf("workspace = %d, want %d", got, want)
	}
}
func TestSynthesisResidentAdmission(t *testing.T) {
	var calls atomic.Int32
	m := &synthModel{run: func(context.Context) (speech.AudioStream, error) { calls.Add(1); return &synthStream{}, nil }}
	r := residentSynthRuntime(t, m, func(_ context.Context, spec speech.ModelSpec, req speech.SynthesizeRequest) (int64, error) {
		if spec.ID != "tts" || spec.Version != "v1" || req.Text != "hello" {
			t.Errorf("unexpected estimate arguments: %+v %+v", spec, req)
		}
		spec.Options["key"] = "changed"
		return 7, nil
	})
	_, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts", Text: "hello"})
	if speech.CodeOf(err) != speech.CodeResourceExhausted || calls.Load() != 0 {
		t.Fatalf("err=%v calls=%d", err, calls.Load())
	}
	workspace(t, r, 0)
	if got := r.residentBudget.Snapshot().Used.ModelBytes; got != 4 {
		t.Fatalf("model evicted: %d", got)
	}
}
func TestSynthesisResidentLifetime(t *testing.T) {
	raw := &guardedReadStream{entered: make(chan struct{}), release: make(chan struct{}), canceled: make(chan struct{})}
	r := residentSynthRuntime(t, &synthModel{run: func(context.Context) (speech.AudioStream, error) { return raw, nil }}, func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error) { return 6, nil })
	s, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
	if err != nil {
		t.Fatal(err)
	}
	workspace(t, r, 6)
	read := make(chan struct{})
	go func() { defer close(read); _, _ = s.ReadFrame(context.Background()) }()
	await(t, raw.entered)
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	await(t, raw.canceled)
	workspace(t, r, 6)
	close(raw.release)
	await(t, read)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	workspace(t, r, 0)
}
func TestSynthesisResidentCanceledLateProvider(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "success", true: "error"}[fail], func(t *testing.T) {
			entered, release, closing, finish := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			raw := &synthStream{onClose: func() { close(closing); <-finish }}
			r := residentSynthRuntime(t, &synthModel{run: func(context.Context) (speech.AudioStream, error) {
				close(entered)
				<-release
				if fail {
					return raw, errors.New("provider")
				}
				return raw, nil
			}}, func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error) { return 6, nil })
			ctx, cancel := context.WithCancel(context.Background())
			result := make(chan error, 1)
			go func() { _, err := r.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts"}); result <- err }()
			await(t, entered)
			cancel()
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			workspace(t, r, 6)
			close(release)
			await(t, closing)
			workspace(t, r, 6)
			close(finish)
			deadline := time.After(3 * time.Second)
			for r.sched.Stats().HeavyRunning != 0 {
				select {
				case <-deadline:
					t.Fatal("task did not finish")
				case <-time.After(time.Millisecond):
				}
			}
			workspace(t, r, 0)
		})
	}
}

func TestSynthesisResidentFailures(t *testing.T) {
	for _, tc := range []struct {
		name        string
		estimate    int64
		estimateErr error
		stream      speech.AudioStream
		providerErr error
		code        speech.Code
	}{
		{name: "zero", code: speech.CodeInvalidArgument},
		{name: "negative", estimate: -1, code: speech.CodeInvalidArgument},
		{name: "estimate error", estimateErr: errors.New("estimate")},
		{name: "nil stream", estimate: 1, code: speech.CodeInternal},
		{name: "provider error", estimate: 1, providerErr: errors.New("provider")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			r := residentSynthRuntime(t, &synthModel{run: func(context.Context) (speech.AudioStream, error) { calls.Add(1); return tc.stream, tc.providerErr }}, func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error) {
				return tc.estimate, tc.estimateErr
			})
			_, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
			if tc.estimateErr != nil && !errors.Is(err, tc.estimateErr) || tc.providerErr != nil && !errors.Is(err, tc.providerErr) || tc.code != "" && speech.CodeOf(err) != tc.code {
				t.Fatalf("error: %v", err)
			}
			if (tc.estimateErr != nil || tc.estimate <= 0) && calls.Load() != 0 {
				t.Fatal("provider called on rejected estimate")
			}
			workspace(t, r, 0)
		})
	}
}

func TestSynthesisResidentRuntimeClose(t *testing.T) {
	raw := &guardedReadStream{entered: make(chan struct{}), release: make(chan struct{}), canceled: make(chan struct{})}
	r := residentSynthRuntime(t, &synthModel{run: func(context.Context) (speech.AudioStream, error) { return raw, nil }}, func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error) { return 6, nil })
	s, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan struct{})
	go func() { defer close(read); _, _ = s.ReadFrame(context.Background()) }()
	await(t, raw.entered)
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	await(t, raw.canceled)
	workspace(t, r, 6)
	close(raw.release)
	await(t, read)
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	workspace(t, r, 0)
}

func TestSynthesisResidentQueuedCancellation(t *testing.T) {
	var estimates atomic.Int32
	r := residentSynthRuntime(t, &synthModel{run: func(context.Context) (speech.AudioStream, error) { return &synthStream{}, nil }}, func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error) {
		estimates.Add(1)
		return 6, nil
	})
	entered, release := make(chan struct{}), make(chan struct{})
	h, err := r.sched.Submit(context.Background(), scheduler.Task{ID: "resident-block", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(entered); <-release; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	await(t, entered)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := r.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts"}); result <- err }()
	deadline := time.After(3 * time.Second)
	for r.sched.Stats().HeavyQueued == 0 {
		select {
		case <-deadline:
			close(release)
			t.Fatal("queue timeout")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	await(t, h.Done())
	if estimates.Load() != 0 {
		t.Fatal("estimated while queued")
	}
	workspace(t, r, 0)
}

func TestSynthesisResidentEstimateCanceled(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	r := residentSynthRuntime(t, &synthModel{run: func(context.Context) (speech.AudioStream, error) { calls.Add(1); return &synthStream{}, nil }}, func(context.Context, speech.ModelSpec, speech.SynthesizeRequest) (int64, error) {
		close(entered)
		<-release
		return 6, nil
	})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := r.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts"}); result <- err }()
	await(t, entered)
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	close(release)
	deadline := time.After(3 * time.Second)
	for r.sched.Stats().HeavyRunning != 0 {
		select {
		case <-deadline:
			t.Fatal("estimate task did not finish")
		case <-time.After(time.Millisecond):
		}
	}
	if calls.Load() != 0 {
		t.Fatal("provider called after cancellation")
	}
	workspace(t, r, 0)
}
