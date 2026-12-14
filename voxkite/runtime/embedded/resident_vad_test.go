package embedded

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

type residentVADProvider struct {
	vad.VADProvider
	model *residentVADTestModel
}

func (p *residentVADProvider) Load(ctx context.Context, spec speech.ModelSpec) (vad.VADModel, error) {
	m, e := p.VADProvider.Load(ctx, spec)
	if e != nil {
		return nil, e
	}
	p.model.VADModel = m
	return p.model, nil
}

type residentVADTestModel struct {
	vad.VADModel
	calls atomic.Int32
	open  func(context.Context, vad.VADConfig) (vad.VADSession, error)
}

func (m *residentVADTestModel) NewSession(ctx context.Context, c vad.VADConfig) (vad.VADSession, error) {
	m.calls.Add(1)
	return m.open(ctx, c)
}

type residentVADTestSession struct {
	vad.VADSession
	closes           atomic.Int32
	entered, release chan struct{}
	err              error
}

func (s *residentVADTestSession) Close() error {
	s.closes.Add(1)
	if s.entered != nil {
		close(s.entered)
		<-s.release
	}
	return s.err
}
func residentVADRuntime(t *testing.T, m *residentVADTestModel, est func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error)) *Runtime {
	t.Helper()
	return newTestRuntime(t, func(o *Options) {
		o.VAD = &residentVADProvider{VADProvider: o.VAD, model: m}
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 10, EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
			return resource.ResidentEstimate{ModelBytes: 2}, nil
		}, EstimateVADSession: est}
	})
}
func TestResidentVADAdmission(t *testing.T) {
	m := &residentVADTestModel{}
	m.open = func(ctx context.Context, cfg vad.VADConfig) (vad.VADSession, error) {
		return m.VADModel.NewSession(ctx, cfg)
	}
	size := int64(4)
	var got vad.VADConfig
	rt := residentVADRuntime(t, m, func(_ context.Context, s speech.ModelSpec, c vad.VADConfig) (int64, error) {
		if s.ID != mockVADModelID {
			t.Errorf("spec=%+v", s)
		}
		got = c
		return size, nil
	})
	cfg := speech.SessionConfig{Model: mockASRModelID}
	s, err := rt.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got.EnterThreshold != float32(rt.cfg.VAD.EnterThreshold) || got.MaxSegment != rt.cfg.VAD.MaxSegment.Std() || rt.residentBudget.Snapshot().Used.WorkspaceBytes != 4 {
		t.Fatalf("config=%+v workspace=%d", got, rt.residentBudget.Snapshot().Used.WorkspaceBytes)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	size = 7
	if _, err = rt.NewSession(context.Background(), cfg); !errors.Is(err, speech.ErrResourceExhausted) {
		t.Fatalf("admission: %v", err)
	}
	if m.calls.Load() != 1 {
		t.Fatalf("calls=%d", m.calls.Load())
	}
	size = 4
	s, err = rt.NewSession(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}
func TestResidentVADLifecycle(t *testing.T) {
	closeErr := errors.New("close")
	base := &residentVADTestSession{entered: make(chan struct{}), release: make(chan struct{}), err: closeErr}
	m := &residentVADTestModel{open: func(context.Context, vad.VADConfig) (vad.VADSession, error) { return base, nil }}
	rt := residentVADRuntime(t, m, func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error) { return 4, nil })
	raw, lease, err := rt.acquireVAD(context.Background(), mockVADModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	model := &residentVADModel{VADModel: raw, lease: lease, budget: rt.residentBudget, estimate: rt.opts.ResidentMemory.EstimateVADSession}
	s, err := model.NewSession(context.Background(), vad.VADConfig{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 2)
	go func() { done <- s.Close() }()
	<-base.entered
	go func() { done <- s.Close() }()
	if rt.residentBudget.Snapshot().Used.WorkspaceBytes != 4 {
		t.Fatal("released before close returned")
	}
	close(base.release)
	for i := 0; i < 2; i++ {
		if !errors.Is(<-done, closeErr) {
			t.Fatal("close error lost")
		}
	}
	if base.closes.Load() != 1 || rt.residentBudget.Snapshot().Used.WorkspaceBytes != 0 {
		t.Fatal("close did not release once")
	}
}
func TestResidentVADFailures(t *testing.T) {
	sentinel := errors.New("provider")
	closeErr := errors.New("close")
	live := &residentVADTestSession{err: closeErr}
	m := &residentVADTestModel{open: func(context.Context, vad.VADConfig) (vad.VADSession, error) { return live, sentinel }}
	rt := residentVADRuntime(t, m, func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error) { return 4, nil })
	raw, lease, err := rt.acquireVAD(context.Background(), mockVADModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	model := &residentVADModel{VADModel: raw, lease: lease, budget: rt.residentBudget, estimate: rt.opts.ResidentMemory.EstimateVADSession}
	if _, err = model.NewSession(context.Background(), vad.VADConfig{}); !errors.Is(err, sentinel) || !errors.Is(err, closeErr) {
		t.Fatalf("errors: %v", err)
	}
	var typedNil *residentVADTestSession
	for _, v := range []vad.VADSession{nil, typedNil} {
		m.open = func(context.Context, vad.VADConfig) (vad.VADSession, error) { return v, nil }
		if _, err = model.NewSession(context.Background(), vad.VADConfig{}); err == nil {
			t.Fatal("nil accepted")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.open = func(context.Context, vad.VADConfig) (vad.VADSession, error) {
		cancel()
		return &residentVADTestSession{}, nil
	}
	if _, err = model.NewSession(ctx, vad.VADConfig{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if rt.residentBudget.Snapshot().Used.WorkspaceBytes != 0 {
		t.Fatal("workspace leaked")
	}
	m.open = func(context.Context, vad.VADConfig) (vad.VADSession, error) { return &residentVADTestSession{}, nil }
	s, err := model.NewSession(context.Background(), vad.VADConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestResidentVADCancellationDoesNotReleaseLiveSession(t *testing.T) {
	m := &residentVADTestModel{open: func(context.Context, vad.VADConfig) (vad.VADSession, error) { return &residentVADTestSession{}, nil }}
	rt := residentVADRuntime(t, m, func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error) { return 4, nil })
	raw, lease, err := rt.acquireVAD(context.Background(), mockVADModelID)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Release()
	model := &residentVADModel{VADModel: raw, lease: lease, budget: rt.residentBudget, estimate: rt.opts.ResidentMemory.EstimateVADSession}
	ctx, cancel := context.WithCancel(context.Background())
	session, err := model.NewSession(ctx, vad.VADConfig{})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if rt.residentBudget.Snapshot().Used.WorkspaceBytes != 4 {
		t.Fatal("cancellation released live session")
	}
	if err = session.Close(); err != nil {
		t.Fatal(err)
	}
	if rt.residentBudget.Snapshot().Used.WorkspaceBytes != 0 {
		t.Fatal("close leaked workspace")
	}
}
