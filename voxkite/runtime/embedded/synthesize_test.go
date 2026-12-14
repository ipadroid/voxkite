package embedded

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/scheduler"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/tts"
)

type synthProvider struct {
	loads atomic.Int32
	model *synthModel
}

func (*synthProvider) Name() string                           { return "test" }
func (*synthProvider) Capabilities() speech.ModelCapabilities { return speech.ModelCapabilities{} }
func (p *synthProvider) Load(context.Context, speech.ModelSpec) (tts.TTSModel, error) {
	p.loads.Add(1)
	return p.model, nil
}

type synthModel struct {
	run    func(context.Context) (speech.AudioStream, error)
	closes atomic.Int32
}

func (m *synthModel) Synthesize(ctx context.Context, _ speech.SynthesizeRequest) (speech.AudioStream, error) {
	return m.run(ctx)
}
func (m *synthModel) Close() error { m.closes.Add(1); return nil }

type synthStream struct {
	closes  atomic.Int32
	err     error
	onClose func()
}

func (*synthStream) ReadFrame(context.Context) (speech.AudioFrame, error) {
	return speech.AudioFrame{}, io.EOF
}
func (*synthStream) Format() speech.AudioFormat { return speech.AudioFormat{} }
func (s *synthStream) Close() error {
	s.closes.Add(1)
	if s.onClose != nil {
		s.onClose()
	}
	return s.err
}
func synthRuntime(t *testing.T, p *synthProvider) *Runtime {
	t.Helper()
	return newTestRuntime(t, func(o *Options) {
		o.TTS = p
		r := testResolver()
		r.Specs["tts"] = speech.ModelSpec{ID: "tts", Version: "v1", Path: "/models/tts"}
		o.Resolver = r
	})
}
func await(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out")
	}
}
func TestSynthesizeQueuedCancellationDoesNotLoad(t *testing.T) {
	p := &synthProvider{model: &synthModel{run: func(context.Context) (speech.AudioStream, error) { return &synthStream{}, nil }}}
	r := synthRuntime(t, p)
	entered := make(chan struct{})
	release := make(chan struct{})
	h, err := r.sched.Submit(context.Background(), scheduler.Task{ID: "block", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(entered); <-release; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	await(t, entered)
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan struct{})
	go func() { defer close(result); _, _ = r.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts"}) }()
	deadline := time.After(3 * time.Second)
	for r.sched.Stats().HeavyQueued == 0 {
		select {
		case <-time.After(time.Millisecond):
		case <-deadline:
			close(release)
			t.Fatal("queue timeout")
		}
	}
	cancel()
	await(t, result)
	if p.loads.Load() != 0 {
		t.Fatal("loaded while queued")
	}
	close(release)
	await(t, h.Done())
}
func TestSynthesizeCanceledReturnsAndClosesLateStream(t *testing.T) {
	for _, lateErr := range []bool{false, true} {
		t.Run(fmt.Sprintf("error=%t", lateErr), func(t *testing.T) {
			entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			stream := &synthStream{}
			m := &synthModel{run: func(ctx context.Context) (speech.AudioStream, error) {
				close(entered)
				<-ctx.Done()
				close(canceled)
				<-release
				if lateErr {
					return stream, errors.New("late error")
				}
				return stream, nil
			}}
			r := synthRuntime(t, &synthProvider{model: m})
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() { _, err := r.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts"}); result <- err }()
			await(t, entered)
			cancel()
			await(t, canceled)
			select {
			case err := <-result:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("error: %v", err)
				}
			case <-time.After(500 * time.Millisecond):
				t.Fatal("caller waited for provider")
			}
			if r.sched.Stats().HeavyRunning != 1 {
				t.Fatal("slot released early")
			}
			if err := r.UnloadModel(context.Background(), "tts"); speech.CodeOf(err) != speech.CodeModelNotReady {
				t.Fatalf("active lease: %v", err)
			}
			if stream.closes.Load() != 0 {
				t.Fatal("stream closed before provider returned")
			}
			unblock()
			deadline := time.After(3 * time.Second)
			for r.sched.Stats().HeavyRunning != 0 {
				select {
				case <-time.After(time.Millisecond):
				case <-deadline:
					t.Fatal("slot not released")
				}
			}
			if stream.closes.Load() != 1 {
				t.Fatalf("closes %d", stream.closes.Load())
			}
			if err := r.UnloadModel(context.Background(), "tts"); err != nil {
				t.Fatalf("unload: %v", err)
			}
		})
	}
}
func TestSynthesizeCloseTracksStream(t *testing.T) {
	expected := errors.New("close")
	stream := &synthStream{err: expected}
	m := &synthModel{run: func(context.Context) (speech.AudioStream, error) { return stream, nil }}
	r := synthRuntime(t, &synthProvider{model: m})
	s, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.UnloadModel(context.Background(), "tts"); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("stream lease: %v", err)
	}
	if err = s.Close(); !errors.Is(err, expected) {
		t.Fatal(err)
	}
	if err = s.Close(); !errors.Is(err, expected) {
		t.Fatal(err)
	}
	if stream.closes.Load() != 1 {
		t.Fatalf("closes %d", stream.closes.Load())
	}
}

func TestRuntimeCloseCancelsSynthesisAndClosesStreams(t *testing.T) {
	entered := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	late := &synthStream{}
	m := &synthModel{}
	m.run = func(ctx context.Context) (speech.AudioStream, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-release
		return late, nil
	}
	r := synthRuntime(t, &synthProvider{model: m})
	result := make(chan error, 1)
	go func() {
		_, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
		result <- err
	}()
	await(t, entered)
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	await(t, canceled)
	if m.closes.Load() != 0 {
		t.Fatal("model closed while synthesis running")
	}
	select {
	case <-closed:
		t.Fatal("close returned early")
	default:
	}
	close(release)
	select {
	case <-result:
	case <-time.After(3 * time.Second):
		t.Fatal("synthesis timeout")
	}
	select {
	case err := <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close timeout")
	}
	if late.closes.Load() != 1 || m.closes.Load() != 1 {
		t.Fatalf("stream closes %d, model closes %d", late.closes.Load(), m.closes.Load())
	}
}
func TestRuntimeCloseClosesOutstandingStream(t *testing.T) {
	stream := &synthStream{}
	m := &synthModel{run: func(context.Context) (speech.AudioStream, error) { return stream, nil }}
	r := synthRuntime(t, &synthProvider{model: m})
	s, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.ReadFrame(context.Background()); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if stream.closes.Load() != 1 || m.closes.Load() != 1 {
		t.Fatalf("stream closes %d, model closes %d", stream.closes.Load(), m.closes.Load())
	}
}

func TestSynthesizeProviderErrorsAndNilStream(t *testing.T) {
	providerErr := errors.New("provider")
	for _, tc := range []struct {
		name string
		run  func(context.Context) (speech.AudioStream, error)
		want error
	}{
		{"error", func(context.Context) (speech.AudioStream, error) { return nil, providerErr }, providerErr},
		{"nil", func(context.Context) (speech.AudioStream, error) { return nil, nil }, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := synthRuntime(t, &synthProvider{model: &synthModel{run: tc.run}})
			_, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error %v", err)
			}
			if tc.want == nil && speech.CodeOf(err) != speech.CodeInternal {
				t.Fatalf("error %v", err)
			}
			if err := r.UnloadModel(context.Background(), "tts"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSynthesizeFullQueueDoesNotLoad(t *testing.T) {
	p := &synthProvider{model: &synthModel{run: func(context.Context) (speech.AudioStream, error) { return &synthStream{}, nil }}}
	r := newTestRuntime(t, func(o *Options) {
		o.TTS = p
		o.Config.Resources.MaxPendingSegments = 1
		o.Config.Resources.MaxSessions = 1
		o.Config.Resources.MaxSessionPendingSegments = 1
		resolver := testResolver()
		resolver.Specs["tts"] = speech.ModelSpec{ID: "tts", Version: "v1", Path: "/models/tts"}
		o.Resolver = resolver
	})
	entered := make(chan struct{})
	release := make(chan struct{})
	h, err := r.sched.Submit(context.Background(), scheduler.Task{ID: "blocking", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { close(entered); <-release; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	await(t, entered)
	queued, err := r.sched.Submit(context.Background(), scheduler.Task{ID: "queued", Lane: scheduler.LaneHeavy, Run: func(context.Context) error { return nil }})
	if err != nil {
		close(release)
		t.Fatal(err)
	}
	_, err = r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
	queued.Cancel()
	close(release)
	await(t, h.Done())
	await(t, queued.Done())
	if speech.CodeOf(err) != speech.CodeBackpressure {
		t.Fatalf("error %v", err)
	}
	if p.loads.Load() != 0 {
		t.Fatal("loaded on rejection")
	}
}

func TestSynthesizeDeadlineReturnsBeforeProvider(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	unblock := func() { once.Do(func() { close(release) }) }
	defer unblock()
	stream := &synthStream{}
	r := synthRuntime(t, &synthProvider{model: &synthModel{run: func(context.Context) (speech.AudioStream, error) {
		close(entered)
		<-release
		return stream, nil
	}}})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := r.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts"}); result <- err }()
	await(t, entered)
	select {
	case err := <-result:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("deadline did not return")
	}
	if r.sched.Stats().HeavyRunning != 1 {
		t.Fatal("slot released early")
	}
	unblock()
	deadline := time.After(3 * time.Second)
	for r.sched.Stats().HeavyRunning != 0 {
		select {
		case <-time.After(time.Millisecond):
		case <-deadline:
			t.Fatal("slot not released")
		}
	}
	if stream.closes.Load() != 1 {
		t.Fatalf("closes %d", stream.closes.Load())
	}
}

func TestSynthesizeCancellationSuccessAndRuntimeCloseRace(t *testing.T) {
	for i := 0; i < 50; i++ {
		entered, release, start := make(chan struct{}), make(chan struct{}), make(chan struct{})
		stream := &synthStream{}
		model := &synthModel{run: func(context.Context) (speech.AudioStream, error) { close(entered); <-release; return stream, nil }}
		r := synthRuntime(t, &synthProvider{model: model})
		ctx, cancel := context.WithCancel(context.Background())
		result := make(chan struct{}, 1)
		go func() {
			s, _ := r.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts"})
			if s != nil {
				_ = s.Close()
			}
			result <- struct{}{}
		}()
		await(t, entered)
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); <-start; cancel() }()
		go func() { defer wg.Done(); <-start; close(release) }()
		go func() { defer wg.Done(); <-start; _ = r.Close() }()
		close(start)
		wg.Wait()
		await(t, result)
		if stream.closes.Load() != 1 || model.closes.Load() != 1 {
			t.Fatalf("iteration %d: stream closes %d, model closes %d", i, stream.closes.Load(), model.closes.Load())
		}
	}
}

func TestSynthesizeLateStreamClosePrecedesLeaseRelease(t *testing.T) {
	t.Run("provider error", func(t *testing.T) { testLateStreamClose(t, errors.New("late error")) })
	t.Run("provider success", func(t *testing.T) { testLateStreamClose(t, nil) })
}

func testLateStreamClose(t *testing.T, providerErr error) {
	t.Helper()
	entered, releaseProvider := make(chan struct{}), make(chan struct{})
	closing, releaseClose := make(chan struct{}), make(chan struct{})
	var providerOnce, closeOnce sync.Once
	unblockProvider := func() { providerOnce.Do(func() { close(releaseProvider) }) }
	unblockClose := func() { closeOnce.Do(func() { close(releaseClose) }) }
	defer unblockProvider()
	defer unblockClose()
	stream := &synthStream{onClose: func() { close(closing); <-releaseClose }}
	r := synthRuntime(t, &synthProvider{model: &synthModel{run: func(context.Context) (speech.AudioStream, error) {
		close(entered)
		<-releaseProvider
		return stream, providerErr
	}}})
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := r.Synthesize(ctx, speech.SynthesizeRequest{Model: "tts"}); result <- err }()
	await(t, entered)
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("caller waited for provider")
	}
	unblockProvider()
	await(t, closing)
	if providerErr == nil {
		// Keep the cleanup blocked longer than the public stream Close deadline.
		<-time.After(streamCloseTimeout + 200*time.Millisecond)
	}
	if r.sched.Stats().HeavyRunning != 1 {
		t.Fatal("slot released before stream close")
	}
	if err := r.UnloadModel(context.Background(), "tts"); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("lease released before stream close: %v", err)
	}
	unblockClose()
	deadline := time.After(3 * time.Second)
	for r.sched.Stats().HeavyRunning != 0 {
		select {
		case <-time.After(time.Millisecond):
		case <-deadline:
			t.Fatal("slot not released")
		}
	}
	if stream.closes.Load() != 1 {
		t.Fatalf("closes %d", stream.closes.Load())
	}
	if err := r.UnloadModel(context.Background(), "tts"); err != nil {
		t.Fatal(err)
	}
}

type guardedReadStream struct {
	entered, release, canceled chan struct{}
	reads, closes, formatCalls atomic.Int32
	closeErr                   error
}

func (s *guardedReadStream) ReadFrame(ctx context.Context) (speech.AudioFrame, error) {
	s.reads.Add(1)
	close(s.entered)
	<-ctx.Done()
	close(s.canceled)
	<-s.release
	return speech.AudioFrame{}, ctx.Err()
}
func (s *guardedReadStream) Format() speech.AudioFormat {
	s.formatCalls.Add(1)
	return speech.FormatPCM16Mono16k
}
func (s *guardedReadStream) Close() error { s.closes.Add(1); return s.closeErr }

func TestDeliveredStreamCloseWaitsForRead(t *testing.T) {
	raw := &guardedReadStream{entered: make(chan struct{}), release: make(chan struct{}), canceled: make(chan struct{}), closeErr: errors.New("provider close")}
	var once sync.Once
	unblock := func() { once.Do(func() { close(raw.release) }) }
	defer unblock()
	m := &synthModel{run: func(context.Context) (speech.AudioStream, error) { return raw, nil }}
	r := synthRuntime(t, &synthProvider{model: m})
	s, err := r.Synthesize(context.Background(), speech.SynthesizeRequest{Model: "tts"})
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan error, 1)
	go func() { _, e := s.ReadFrame(context.Background()); read <- e }()
	await(t, raw.entered)
	ctx, cancel := context.WithCancel(context.Background())
	queued := make(chan error, 1)
	go func() { _, e := s.ReadFrame(ctx); queued <- e }()
	cancel()
	select {
	case err := <-queued:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("queued: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("queued read ignored context")
	}
	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	await(t, raw.canceled)
	select {
	case err := <-closed:
		if speech.CodeOf(err) != speech.CodeDeadlineExceeded || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("close unbounded")
	}
	if raw.closes.Load() != 0 || m.closes.Load() != 0 {
		t.Fatal("closed while read running")
	}
	if err := r.UnloadModel(context.Background(), "tts"); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("lease: %v", err)
	}
	if _, err := s.ReadFrame(context.Background()); err == nil {
		t.Fatal("read admitted after close")
	}
	if got := s.Format(); got != speech.FormatPCM16Mono16k {
		t.Fatalf("format: %v", got)
	}
	unblock()
	if err := <-read; !errors.Is(err, context.Canceled) {
		t.Fatalf("read: %v", err)
	}
	if err := s.Close(); !errors.Is(err, raw.closeErr) {
		t.Fatalf("real close: %v", err)
	}
	if raw.reads.Load() != 1 || raw.closes.Load() != 1 || raw.formatCalls.Load() != 1 {
		t.Fatalf("reads=%d closes=%d formats=%d", raw.reads.Load(), raw.closes.Load(), raw.formatCalls.Load())
	}
	if err := r.UnloadModel(context.Background(), "tts"); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeCloseRetainsLeaseDuringDeliveredRead(t *testing.T) {
	raw := &guardedReadStream{entered: make(chan struct{}), release: make(chan struct{}), canceled: make(chan struct{}), closeErr: errors.New("close failure")}
	var once sync.Once
	unblock := func() { once.Do(func() { close(raw.release) }) }
	defer unblock()
	m := &synthModel{run: func(context.Context) (speech.AudioStream, error) { return raw, nil }}
	r := synthRuntime(t, &synthProvider{model: m})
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
	select {
	case err := <-closed:
		if speech.CodeOf(err) != speech.CodeDeadlineExceeded || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("runtime close: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("runtime close unbounded")
	}
	if raw.closes.Load() != 0 || m.closes.Load() != 0 {
		t.Fatal("closed while read running")
	}
	unblock()
	await(t, read)
	if err := s.Close(); !errors.Is(err, raw.closeErr) {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for m.closes.Load() == 0 {
		select {
		case <-deadline:
			t.Fatal("model not unloaded after stream closed")
		case <-time.After(time.Millisecond):
		}
	}
	if err := r.Close(); !errors.Is(err, raw.closeErr) {
		t.Fatalf("repeated runtime close: %v", err)
	}
	if raw.closes.Load() != 1 || m.closes.Load() != 1 {
		t.Fatalf("closes stream=%d model=%d", raw.closes.Load(), m.closes.Load())
	}
}
