package embedded

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/pkg/vad"
)

const switchSense = "sensevoice-int8"
const switchParakeet = "parakeet-tdt-0.6b-v3-int8"

type switchResolver struct {
	StaticResolver
	mu    sync.Mutex
	calls map[string]int
}

func (r *switchResolver) Resolve(ctx context.Context, id string) (speech.ModelSpec, error) {
	r.mu.Lock()
	r.calls[id]++
	r.mu.Unlock()
	return r.StaticResolver.Resolve(ctx, id)
}
func (r *switchResolver) count(id string) int { r.mu.Lock(); defer r.mu.Unlock(); return r.calls[id] }

type switchProvider struct {
	asr.ASRProvider
	mu            sync.Mutex
	loads, closes map[string]int
}

func (p *switchProvider) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	p.mu.Lock()
	p.loads[spec.ID]++
	p.mu.Unlock()
	m, err := p.ASRProvider.Load(ctx, spec)
	if err != nil {
		return nil, err
	}
	return &switchModel{ASRModel: m, id: spec.ID, provider: p}, nil
}
func (p *switchProvider) counts(id string) (int, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loads[id], p.closes[id]
}

type switchModel struct {
	asr.ASRModel
	id       string
	provider *switchProvider
}

func (m *switchModel) Close() error {
	err := m.ASRModel.Close()
	m.provider.mu.Lock()
	m.provider.closes[m.id]++
	m.provider.mu.Unlock()
	return err
}

func TestOfflineASRModelSwitchResidentAdmission(t *testing.T) {
	ctx := context.Background()
	resolver := &switchResolver{StaticResolver: StaticResolver{Specs: map[string]speech.ModelSpec{
		switchSense:    {ID: switchSense, Version: "v1", Path: "/models/sensevoice"},
		switchParakeet: {ID: switchParakeet, Version: "v1", Path: "/models/parakeet"},
		mockVADModelID: {ID: mockVADModelID, Version: "v1", Path: "/models/vad"},
	}}, calls: map[string]int{}}
	var provider *switchProvider
	rt := newTestRuntime(t, func(o *Options) {
		o.Config.ASR.Model = switchSense
		o.Resolver = resolver
		provider = &switchProvider{ASRProvider: o.ASR, loads: map[string]int{}, closes: map[string]int{}}
		o.ASR = provider
		o.ResidentMemory = &ResidentMemoryOptions{LimitBytes: 9, EstimateModel: func(_ context.Context, spec speech.ModelSpec) (resource.ResidentEstimate, error) {
			if spec.ID == mockVADModelID {
				return resource.ResidentEstimate{ModelBytes: 2}, nil
			}
			return resource.ResidentEstimate{ModelBytes: 6}, nil
		}, EstimateVADSession: func(context.Context, speech.ModelSpec, vad.VADConfig) (int64, error) { return 1, nil }}
	})
	status := func(id string, state model.ModelState, refs int) {
		t.Helper()
		s, err := rt.ModelStatus(ctx, id)
		if err != nil || s.State != state || s.RefCount != refs {
			t.Fatalf("%s status = %+v, %v; want %s refs %d", id, s, err, state, refs)
		}
	}
	budget := func(modelBytes, workspace int64, active int) {
		t.Helper()
		s := rt.residentBudget.Snapshot()
		if s.LimitBytes != 9 || s.Used.ModelBytes != modelBytes || s.Used.WorkspaceBytes != workspace || s.Active != active {
			t.Fatalf("resident snapshot = %+v", s)
		}
	}
	counts := func(id string, loads, closes int) {
		t.Helper()
		l, c := provider.counts(id)
		if l != loads || c != closes {
			t.Fatalf("%s loads=%d closes=%d; want %d,%d", id, l, c, loads, closes)
		}
	}
	open := func(id string) speech.Session {
		t.Helper()
		s, err := rt.NewSession(ctx, speech.SessionConfig{Model: id})
		if err != nil {
			t.Fatalf("open %q: %v", id, err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	closeSession := func(s speech.Session) {
		t.Helper()
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}

	first := open("")
	if resolver.count(switchSense) == 0 {
		t.Fatal("default SenseVoice was not resolved")
	}
	counts(switchSense, 1, 0)
	status(switchSense, model.StateReady, 1)
	budget(8, 1, 3)
	if s, err := rt.NewSession(ctx, speech.SessionConfig{Model: switchParakeet}); !errors.Is(err, speech.ErrResourceExhausted) || speech.CodeOf(err) != speech.CodeResourceExhausted {
		if s != nil {
			_ = s.Close()
		}
		t.Fatalf("active switch: %v", err)
	}
	if resolver.count(switchParakeet) == 0 {
		t.Fatal("explicit Parakeet was not resolved")
	}
	counts(switchSense, 1, 0)
	counts(switchParakeet, 0, 0)
	status(switchSense, model.StateReady, 1)
	budget(8, 1, 3)
	closeSession(first)
	status(switchSense, model.StateReady, 0)
	budget(8, 0, 2)
	second := open(switchParakeet)
	counts(switchSense, 1, 1)
	counts(switchParakeet, 1, 0)
	status(switchSense, model.StateAbsent, 0)
	status(switchParakeet, model.StateReady, 1)
	budget(8, 1, 3)
	closeSession(second)
	third := open(switchParakeet)
	counts(switchParakeet, 1, 0)
	status(switchParakeet, model.StateReady, 1)
	budget(8, 1, 3)
	closeSession(third)
	fourth := open("")
	counts(switchParakeet, 1, 1)
	counts(switchSense, 2, 1)
	status(switchParakeet, model.StateAbsent, 0)
	status(switchSense, model.StateReady, 1)
	budget(8, 1, 3)
	closeSession(fourth)
	status(switchSense, model.StateReady, 0)
	budget(8, 0, 2)
}
