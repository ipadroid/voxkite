package embedded

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type residentOnlineProvider struct {
	asr.ASRProvider
	model *residentOnlineModel
}

func (p *residentOnlineProvider) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	m, err := p.ASRProvider.Load(ctx, spec)
	if err != nil {
		return nil, err
	}
	p.model.ASRModel = m
	return p.model, nil
}

type residentOnlineModel struct {
	asr.ASRModel
	calls atomic.Int32
	open  func(context.Context) (asr.ASRStream, error)
}

func (m *residentOnlineModel) NewStream(ctx context.Context, _ asr.DecodeOptions) (asr.ASRStream, error) {
	m.calls.Add(1)
	return m.open(ctx)
}

type residentOnlineTestStream struct {
	closes           atomic.Int32
	closeErr         error
	entered, release chan struct{}
}

func (*residentOnlineTestStream) Feed(context.Context, speech.AudioBuffer) error { return nil }
func (*residentOnlineTestStream) DecodeAvailable(context.Context) ([]asr.SegmentResult, error) {
	return nil, nil
}
func (*residentOnlineTestStream) Finish(context.Context) (asr.SegmentResult, error) {
	return asr.SegmentResult{}, nil
}
func (s *residentOnlineTestStream) Close() error {
	s.closes.Add(1)
	if s.entered != nil {
		close(s.entered)
		<-s.release
	}
	return s.closeErr
}

type residentOnlinePartial struct{ *residentOnlineTestStream }

func (*residentOnlinePartial) Partial(context.Context) (asr.SegmentResult, error) {
	return asr.SegmentResult{Text: "partial"}, nil
}

func onlineResidentRuntime(t *testing.T, m *residentOnlineModel, estimate func(context.Context, speech.ModelSpec, asr.DecodeOptions) (int64, error)) *Runtime {
	t.Helper()
	return newTestRuntime(t, func(o *Options) {
		o.Resolver = onlineTestResolver()
		o.OnlineASR = &residentOnlineProvider{ASRProvider: onlineMockProvider(), model: m}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 2}, nil
		}, EstimateOnlineASRStream: estimate}
	})
}
func TestResidentOnlineSessionAdmission(t *testing.T) {
	stream := &residentOnlineTestStream{}
	m := &residentOnlineModel{open: func(context.Context) (asr.ASRStream, error) { return stream, nil }}
	var size int64 = 4
	var estimateErr error
	rt := onlineResidentRuntime(t, m, func(_ context.Context, s speech.ModelSpec, o asr.DecodeOptions) (int64, error) {
		if s.ID != mockOnlineASRModelID || o.Language != "en" {
			t.Errorf("estimate arguments: %+v %+v", s, o)
		}
		return size, estimateErr
	})
	cfg := speech.SessionConfig{Model: mockOnlineASRModelID, Streaming: speech.StreamingTrue, Language: "en"}
	s, err := rt.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.residentBudget.Snapshot().Used.WorkspaceBytes; got != 4 {
		t.Fatalf("workspace=%d", got)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := rt.residentBudget.Snapshot().Used.WorkspaceBytes; got != 0 {
		t.Fatalf("workspace after close=%d", got)
	}
	size = 9
	if _, err = rt.NewSession(context.Background(), cfg); !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("limit: %v", err)
	}
	sentinel := errors.New("estimate")
	estimateErr = sentinel
	if _, err = rt.NewSession(context.Background(), cfg); !errors.Is(err, sentinel) {
		t.Fatalf("estimate: %v", err)
	}
	if m.calls.Load() != 1 {
		t.Fatalf("provider calls=%d", m.calls.Load())
	}
}
func TestResidentOnlineStreamLifecycle(t *testing.T) {
	sentinel := errors.New("close")
	base := &residentOnlineTestStream{closeErr: sentinel, entered: make(chan struct{}), release: make(chan struct{})}
	m := &residentOnlineModel{open: func(context.Context) (asr.ASRStream, error) { return &residentOnlinePartial{base}, nil }}
	rt := onlineResidentRuntime(t, m, func(context.Context, speech.ModelSpec, asr.DecodeOptions) (int64, error) { return 4, nil })
	model, lease, err := rt.acquireOnlineASR(context.Background(), mockOnlineASRModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	s, err := model.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	p, ok := s.(asr.PartialStream)
	if !ok {
		t.Fatal("partial missing")
	}
	if v, _ := p.Partial(context.Background()); v.Text != "partial" {
		t.Fatal(v)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() { defer wg.Done(); errs[0] = s.Close() }()
	<-base.entered
	go func() { defer wg.Done(); errs[1] = s.Close() }()
	if got := rt.residentBudget.Snapshot().Used.WorkspaceBytes; got != 4 {
		t.Fatalf("released before close returned: %d", got)
	}
	close(base.release)
	wg.Wait()
	if !errors.Is(errs[0], sentinel) || !errors.Is(errs[1], sentinel) || base.closes.Load() != 1 {
		t.Fatalf("close: %v %v count %d", errs[0], errs[1], base.closes.Load())
	}
	if got := rt.residentBudget.Snapshot().Used.WorkspaceBytes; got != 0 {
		t.Fatalf("leaked=%d", got)
	}
	m.open = func(context.Context) (asr.ASRStream, error) { return &residentOnlineTestStream{}, nil }
	s, err = model.NewStream(context.Background(), asr.DecodeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok = s.(asr.PartialStream); ok {
		t.Fatal("unexpected partial")
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}
func TestResidentOnlineFailures(t *testing.T) {
	sentinel := errors.New("provider")
	stream := &residentOnlineTestStream{}
	m := &residentOnlineModel{open: func(context.Context) (asr.ASRStream, error) { return stream, sentinel }}
	rt := onlineResidentRuntime(t, m, func(context.Context, speech.ModelSpec, asr.DecodeOptions) (int64, error) { return 4, nil })
	model, lease, err := rt.acquireOnlineASR(context.Background(), mockOnlineASRModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if _, err = model.NewStream(context.Background(), asr.DecodeOptions{}); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if stream.closes.Load() != 1 {
		t.Fatal("error stream not closed")
	}
	var typedNil *residentOnlineTestStream
	for _, v := range []asr.ASRStream{nil, typedNil} {
		m.open = func(context.Context) (asr.ASRStream, error) { return v, nil }
		if _, err = model.NewStream(context.Background(), asr.DecodeOptions{}); err == nil {
			t.Fatal("nil stream accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.open = func(context.Context) (asr.ASRStream, error) { cancel(); return &residentOnlineTestStream{}, nil }
	if _, err = model.NewStream(ctx, asr.DecodeOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if got := rt.residentBudget.Snapshot().Used.WorkspaceBytes; got != 0 {
		t.Fatalf("leaked=%d", got)
	}
}

func TestResidentOnlineLateDrain(t *testing.T) {
	stream := &drainOnlineStream{entered: make(chan struct{}), release: make(chan struct{})}
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(stream.release) }) }
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.Resources.MaxSessions = 1
		o.Resolver = onlineTestResolver()
		o.OnlineASR = &drainOnlineProvider{ASRProvider: onlineMockProvider(), stream: stream}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 2}, nil
		}, EstimateOnlineASRStream: func(context.Context, speech.ModelSpec, asr.DecodeOptions) (int64, error) { return 4, nil }}
	})
	t.Cleanup(release)
	s, err := rt.NewSession(context.Background(), speech.SessionConfig{Model: mockOnlineASRModelID, Streaming: speech.StreamingTrue})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = s.Finish(context.Background()) }()
	select {
	case <-stream.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("finish did not start")
	}
	if err = s.Cancel(); err != nil {
		t.Fatal(err)
	}
	for range s.Events() {
	}
	if err = s.Close(); speech.CodeOf(err) != speech.CodeDeadlineExceeded {
		t.Fatalf("close: %v", err)
	}
	if got := rt.residentBudget.Snapshot().Used.WorkspaceBytes; got != 4 {
		t.Fatalf("premature release: %d", got)
	}
	release()
	deadline := time.Now().Add(3 * time.Second)
	for rt.residentBudget.Snapshot().Used.WorkspaceBytes != 0 {
		if time.Now().After(deadline) {
			t.Fatal("workspace not released")
		}
		time.Sleep(time.Millisecond)
	}
	if stream.closes.Load() != 1 {
		t.Fatalf("close count=%d", stream.closes.Load())
	}
}

func TestResidentOnlineEstimatorCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m := &residentOnlineModel{open: func(context.Context) (asr.ASRStream, error) { t.Error("provider called"); return nil, nil }}
	rt := onlineResidentRuntime(t, m, func(context.Context, speech.ModelSpec, asr.DecodeOptions) (int64, error) { cancel(); return 4, nil })
	model, lease, err := rt.acquireOnlineASR(context.Background(), mockOnlineASRModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	if _, err = model.NewStream(ctx, asr.DecodeOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
	if m.calls.Load() != 0 || rt.residentBudget.Snapshot().Used.WorkspaceBytes != 0 {
		t.Fatal("cancellation retained resources or called provider")
	}
}
