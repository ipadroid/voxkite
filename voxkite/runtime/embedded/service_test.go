package embedded

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

func TestServiceLifecycle(t *testing.T) {
	rt, err := New(Options{Config: testConfig(), ASR: mock.NewASRProvider(mock.ASROptions{}), VAD: mock.NewVADProvider(mock.VADOptions{}), Resolver: testResolver(), VADModelID: mockVADModelID})
	if err != nil {
		t.Fatal(err)
	}
	checkUnavailable := func() {
		t.Helper()
		if rt.Ready() || !reflect.DeepEqual(rt.BudgetSnapshot(), resource.Snapshot{}) {
			t.Fatal("runtime should be unavailable with zero snapshot")
		}
		if _, err := rt.ModelStatus(nil, mockASRModelID); speech.CodeOf(err) != speech.CodeUnavailable {
			t.Fatalf("status: %v", err)
		}
		if err := rt.LoadModel(nil, mockASRModelID, TaskASR); speech.CodeOf(err) != speech.CodeUnavailable {
			t.Fatalf("load: %v", err)
		}
		if err := rt.UnloadModel(nil, mockASRModelID); speech.CodeOf(err) != speech.CodeUnavailable {
			t.Fatalf("unload: %v", err)
		}
	}
	checkUnavailable()
	if err := rt.Start(nil); err != nil {
		t.Fatal(err)
	}
	if !rt.Ready() || rt.BudgetSnapshot().TotalBytes <= 0 {
		t.Fatal("started runtime must be ready with a real budget")
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	checkUnavailable()
}

func TestServiceModelAndBudget(t *testing.T) {
	rt := newTestRuntime(t, nil)
	status, err := rt.ModelStatus(nil, mockASRModelID)
	if err != nil || status.State != model.StateAbsent {
		t.Fatalf("initial status = %+v, %v", status, err)
	}
	if err := rt.LoadModel(nil, mockASRModelID, TaskASR); err != nil {
		t.Fatal(err)
	}
	status, err = rt.ModelStatus(nil, mockASRModelID)
	if err != nil || status.State != model.StateReady || status.RefCount != 0 {
		t.Fatalf("loaded status = %+v, %v", status, err)
	}
	before := rt.BudgetSnapshot()
	sess, err := rt.NewSession(context.Background(), speech.SessionConfig{Format: speech.FormatPCM16Mono16k})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := rt.budget.Reserve(3200, resource.CategoryRing)
	if err != nil {
		t.Fatal(err)
	}
	during := rt.BudgetSnapshot()
	if during.UsedBytes != before.UsedBytes+3200 || during.ActiveLeases != before.ActiveLeases+1 {
		t.Fatalf("budget before=%+v during=%+v", before, during)
	}
	lease.Release()
	if err := rt.UnloadModel(nil, mockASRModelID); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("active unload: %v", err)
	}
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	after := rt.BudgetSnapshot()
	if after.UsedBytes != before.UsedBytes || after.ActiveLeases != before.ActiveLeases {
		t.Fatalf("budget before=%+v after=%+v", before, after)
	}
	if err := rt.UnloadModel(nil, mockASRModelID); err != nil {
		t.Fatal(err)
	}
	status, err = rt.ModelStatus(nil, mockASRModelID)
	if err != nil || status.State != model.StateAbsent {
		t.Fatalf("unloaded status = %+v, %v", status, err)
	}
}

func TestServiceValidation(t *testing.T) {
	rt := newTestRuntime(t, nil)
	if _, err := rt.ModelStatus(nil, ""); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("empty status: %v", err)
	}
	if err := rt.UnloadModel(nil, ""); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("empty unload: %v", err)
	}
	if err := rt.LoadModel(nil, "", TaskASR); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("empty load: %v", err)
	}
	if err := rt.LoadModel(nil, mockASRModelID, "unknown"); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("unknown task: %v", err)
	}
	if err := rt.LoadModel(nil, mockASRModelID, TaskTTS); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("missing TTS: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := rt.ModelStatus(ctx, mockASRModelID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled status: %v", err)
	}
	if err := rt.LoadModel(ctx, mockVADModelID, TaskVAD); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled load: %v", err)
	}
	if err := rt.UnloadModel(ctx, mockASRModelID); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled unload: %v", err)
	}
	status, err := rt.ModelStatus(nil, mockVADModelID)
	if err != nil || status.State != model.StateAbsent {
		t.Fatalf("canceled load changed status: %+v, %v", status, err)
	}
}

func TestServiceLoadChecksAlreadyLoadedModelTask(t *testing.T) {
	rt := newTestRuntime(t, func(o *Options) {
		resolver := onlineTestResolver()
		spec := resolver.Specs[mockASRModelID]
		spec.Options = map[string]string{TaskOptionKey: TaskASR}
		resolver.Specs[mockASRModelID] = spec
		o.Resolver = resolver
	})
	if err := rt.LoadModel(nil, mockASRModelID, TaskASR); err != nil {
		t.Fatal(err)
	}
	if err := rt.LoadModel(nil, mockASRModelID, TaskTTS); speech.CodeOf(err) != speech.CodeUnsupported {
		t.Fatalf("TTS without a provider: %v", err)
	}
	if err := rt.LoadModel(nil, mockASRModelID, TaskVAD); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("cached ASR model used as VAD: %v", err)
	}
	status, err := rt.ModelStatus(nil, mockASRModelID)
	if err != nil || status.State != model.StateReady || status.RefCount != 0 {
		t.Fatalf("model after rejected loads: %+v, %v", status, err)
	}
}
