package embedded

import (
	"context"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func holdLoadTestSlot(t *testing.T, rt *Runtime) (scheduler.Handle, func()) {
	t.Helper()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	h, err := rt.sched.Submit(context.Background(), scheduler.Task{
		ID: "hold-load-test", Lane: scheduler.LaneHeavy,
		Run: func(ctx context.Context) error {
			close(entered)
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	await(t, entered)
	return h, unblock
}

func waitLoadTestQueue(t *testing.T, sched *scheduler.Scheduler, count int, entered <-chan struct{}) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for sched.Stats().HeavyQueued != count {
		select {
		case <-entered:
			t.Fatal("provider entered while the heavy slot was occupied")
		case <-timer.C:
			t.Fatalf("heavy queue never reached %d: %+v", count, sched.Stats())
		default:
			runtime.Gosched()
		}
	}
	select {
	case <-entered:
		t.Fatal("provider entered while the heavy slot was occupied")
	default:
	}
}

func TestColdLoadSharesHeavySlot(t *testing.T) {
	entered := make(chan struct{})
	rt := newTestRuntime(t, func(o *Options) {
		provider := o.ASR
		o.Loader = func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			close(entered)
			return provider.Load(ctx, spec)
		}
	})
	hold, release := holdLoadTestSlot(t, rt)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	canceled := make(chan error, 1)
	go func() { canceled <- rt.LoadModel(ctx, mockASRModelID, TaskASR) }()
	waitLoadTestQueue(t, rt.sched, 1, entered)

	checkStatus := func(want model.ModelState) {
		t.Helper()
		statusCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		done := make(chan struct{})
		go func() {
			defer close(done)
			s, err := rt.ModelStatus(statusCtx, mockASRModelID)
			if err != nil || s.State != want || s.RefCount != 0 {
				t.Errorf("status=%+v err=%v, want %s with no leases", s, err, want)
			}
		}()
		await(t, done)
	}
	checkStatus(model.StateLoading)
	other := make(chan error, 1)
	go func() { other <- rt.LoadModel(context.Background(), mockASRModelID, TaskASR) }()
	cancel()
	if err := loadTestResult(t, canceled); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("canceled waiter: %v", err)
	}
	waitLoadTestQueue(t, rt.sched, 1, entered)
	release()
	await(t, hold.Done())
	if err := loadTestResult(t, other); err != nil {
		t.Fatal(err)
	}
	await(t, entered)
	checkStatus(model.StateReady)

	_, releaseWarm := holdLoadTestSlot(t, rt)
	defer releaseWarm()
	warm := make(chan error, 1)
	go func() { warm <- rt.LoadModel(context.Background(), mockASRModelID, TaskASR) }()
	if err := loadTestResult(t, warm); err != nil {
		t.Fatalf("warm load: %v", err)
	}
	if got := rt.sched.Stats().HeavyQueued; got != 0 {
		t.Fatalf("warm hit queued %d heavy tasks", got)
	}
}

func loadTestResult(t *testing.T, done <-chan error) error {
	t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("operation did not finish")
		return nil
	}
}

func TestColdLoadFailureAndQueueRejectionCanRetry(t *testing.T) {
	var calls atomic.Int32
	failed := speech.NewError(speech.CodeUnavailable, "test provider failed")
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.Resources.MaxSessions = 1
		o.Config.Resources.MaxPendingSegments = 1
		o.Config.Resources.MaxSessionPendingSegments = 1
		o.ResidentMemory = embeddingResidentOptions(nil)
		p := o.ASR
		o.Loader = func(ctx context.Context, spec speech.ModelSpec) (io.Closer, error) {
			if calls.Add(1) == 1 {
				return nil, failed
			}
			return p.Load(ctx, spec)
		}
	})
	ctx := context.Background()
	hold, release := holdLoadTestSlot(t, rt)
	pending, err := rt.sched.Submit(ctx, scheduler.Task{
		ID: "fill-load-test-queue", Lane: scheduler.LaneHeavy,
		Run: func(context.Context) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.LoadModel(ctx, mockASRModelID, TaskASR); speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("queue admission: %v", err)
	}
	if calls.Load() != 0 || rt.residentBudget.Snapshot().Active != 0 {
		t.Fatal("rejected load entered provider or retained a reservation")
	}
	pending.Cancel()
	await(t, pending.Done())
	release()
	await(t, hold.Done())
	if err := rt.LoadModel(ctx, mockASRModelID, TaskASR); err != failed {
		t.Fatalf("provider error: %v", err)
	}
	s, err := rt.ModelStatus(ctx, mockASRModelID)
	if err != nil || s.State != model.StateVerified || s.LastErr != failed || s.RefCount != 0 || rt.residentBudget.Snapshot().Active != 0 {
		t.Fatalf("failed attempt leaked state: %+v %v", s, err)
	}
	if err := rt.LoadModel(ctx, mockASRModelID, TaskASR); err != nil || calls.Load() != 2 {
		t.Fatalf("retry: %v with %d provider calls", err, calls.Load())
	}
}

func TestQueuedInferenceReleasesWarmLeases(t *testing.T) {
	for _, mode := range []string{"cancel", "reject", "close"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			tts := &synthModel{run: func(context.Context) (speech.AudioStream, error) {
				t.Error("unexpected TTS inference")
				return &synthStream{}, nil
			}}
			embedding := &managedProvider{model: &managedModel{}}
			rt := newTestRuntime(t, func(o *Options) {
				if mode == "reject" {
					o.Config.Resources.MaxSessions = 1
					o.Config.Resources.MaxPendingSegments = 1
					o.Config.Resources.MaxSessionPendingSegments = 1
				}
				o.TTS = &synthProvider{model: tts}
				o.EmbeddingProvider = embedding
				o.BindEmbedding = func(context.Context, speech.ModelSpec, speech.EmbeddingModel) (speech.EmbeddingRuntime, error) {
					t.Error("unexpected embedding binding")
					return nil, speech.ErrInternal
				}
				resolver := testResolver()
				resolver.Specs["tts"] = speech.ModelSpec{ID: "tts"}
				resolver.Specs["model"] = speech.ModelSpec{ID: "model"}
				o.Resolver = resolver
			})
			manager := rt.manager
			if err := rt.LoadModel(ctx, "tts", TaskTTS); err != nil {
				t.Fatal(err)
			}
			lease, err := rt.acquire(ctx, "model", TaskEmbedding)
			if err != nil {
				t.Fatal(err)
			}
			lease.Release()
			hold, release := holdLoadTestSlot(t, rt)
			defer release()
			if mode == "reject" {
				if _, err := rt.sched.Submit(ctx, scheduler.Task{
					ID: "fill-inference-queue", Lane: scheduler.LaneHeavy,
					Run: func(context.Context) error { return nil },
				}); err != nil {
					t.Fatal(err)
				}
			}
			requestCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			done := make(chan error, 2)
			go func() {
				_, err := rt.Synthesize(requestCtx, speech.SynthesizeRequest{Model: "tts"})
				done <- err
			}()
			go func() {
				_, err := rt.Embed(requestCtx, embeddingRequest())
				done <- err
			}()
			want := speech.CodeCanceled
			if mode == "reject" {
				want = speech.CodeBackpressure
			} else {
				waitLoadTestQueue(t, rt.sched, 2, nil)
				for _, id := range []string{"tts", "model"} {
					if n := manager.Status(id).RefCount; n != 1 {
						t.Fatalf("%s while queued: refcount=%d", id, n)
					}
				}
				if mode == "cancel" {
					cancel()
				} else if err := rt.Close(); err != nil {
					t.Fatal(err)
				}
			}
			for range 2 {
				if err := loadTestResult(t, done); speech.CodeOf(err) != want {
					t.Fatalf("inference returned %v, want %s", err, want)
				}
			}
			for _, id := range []string{"tts", "model"} {
				if n := manager.Status(id).RefCount; n != 0 {
					t.Fatalf("%s leaked lease: refcount=%d", id, n)
				}
			}
			release()
			await(t, hold.Done())
			if err := rt.Close(); err != nil {
				t.Fatal(err)
			}
			if tts.closes.Load() != 1 || embedding.model.closes.Load() != 1 {
				t.Fatalf("model closes: TTS=%d embedding=%d", tts.closes.Load(), embedding.model.closes.Load())
			}
		})
	}
}

func TestCloseDrainsSynchronousColdLoad(t *testing.T) {
	entered, canceled, unblock := make(chan struct{}), make(chan struct{}), make(chan struct{})
	finish := sync.OnceFunc(func() { close(unblock) })
	defer finish()
	var closes atomic.Int32
	rt := newTestRuntime(t, func(o *Options) {
		o.ResidentMemory = embeddingResidentOptions(nil)
		o.Loader = func(ctx context.Context, _ speech.ModelSpec) (io.Closer, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			<-unblock
			return residentTestCloser{close: func() { closes.Add(1) }}, nil
		}
	})
	sched := rt.sched
	load := make(chan error, 1)
	go func() { load <- rt.LoadModel(context.Background(), mockASRModelID, TaskASR) }()
	await(t, entered)
	done := make(chan error, 1)
	go func() { done <- rt.Close() }()
	await(t, canceled)
	if err := loadTestResult(t, load); speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("management wait: %v", err)
	}
	if sched.Stats().HeavyRunning != 1 || rt.residentBudget.Snapshot().Active != 1 || closes.Load() != 0 {
		t.Fatal("load lost its slot or reservation before native returned")
	}
	select {
	case err := <-done:
		t.Fatalf("runtime returned before native load: %v", err)
	default:
	}
	finish()
	if err := loadTestResult(t, done); err != nil {
		t.Fatal(err)
	}
	if closes.Load() != 1 || rt.residentBudget.Snapshot().Active != 0 {
		t.Fatal("runtime did not reclaim late model and reservation")
	}
}
