package embedded

import (
	"context"
	"errors"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/asr"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type modelSpecRecorder struct {
	asr.ASRProvider
	spec speech.ModelSpec
}

func (p *modelSpecRecorder) Load(ctx context.Context, spec speech.ModelSpec) (asr.ASRModel, error) {
	p.spec = spec
	return p.ASRProvider.Load(ctx, spec)
}

func TestTrustedResolverAliasPreservesProviderSpec(t *testing.T) {
	var provider *modelSpecRecorder
	rt := newTestRuntime(t, func(o *Options) {
		provider = &modelSpecRecorder{ASRProvider: o.ASR}
		o.ASR = provider
		resolver := o.Resolver.(StaticResolver)
		resolver.Specs["alias"] = resolver.Specs[mockASRModelID]
	})
	if err := rt.LoadModel(context.Background(), "alias", TaskASR); err != nil {
		t.Fatal(err)
	}
	if provider.spec.ID != mockASRModelID || provider.spec.Options[TaskOptionKey] != TaskASR {
		t.Fatalf("provider spec = %+v", provider.spec)
	}
}

func TestSameIDOnlineOfflineAggregate(t *testing.T) {
	rt, online, _ := newOnlineTestRuntime(t, true)
	ctx := context.Background()
	_, offlineLease, err := rt.acquireASR(ctx, mockASRModelID)
	if err != nil {
		t.Fatal(err)
	}
	_, onlineLease, err := rt.acquireOnlineASR(ctx, mockASRModelID)
	if err != nil {
		offlineLease.Release()
		t.Fatal(err)
	}
	defer offlineLease.Release()
	defer onlineLease.Release()
	_, again, err := rt.acquireOnlineASR(ctx, mockASRModelID)
	if err != nil {
		t.Fatal(err)
	}
	again.Release()
	status, err := rt.ModelStatus(ctx, mockASRModelID)
	if err != nil || status.State != model.StateReady || status.RefCount != 2 {
		t.Fatalf("status = %+v, %v", status, err)
	}
	if online.LoadCalls() != 1 {
		t.Fatalf("online loads = %d", online.LoadCalls())
	}
	if err := rt.UnloadModel(ctx, mockASRModelID); speech.CodeOf(err) != speech.CodeModelNotReady {
		t.Fatalf("unload leased: %v", err)
	}
	offlineLease.Release()
	onlineLease.Release()
	if err := rt.UnloadModel(ctx, mockASRModelID); err != nil {
		t.Fatal(err)
	}
	status, err = rt.ModelStatus(ctx, mockASRModelID)
	if err != nil || status.State != model.StateAbsent {
		t.Fatalf("after unload: %+v %v", status, err)
	}
	if err := rt.LoadModel(ctx, mockASRModelID, TaskASROnline); err != nil {
		t.Fatal(err)
	}
	if online.LoadCalls() != 2 {
		t.Fatalf("online loads after unload = %d", online.LoadCalls())
	}

}

func TestCatalogIdentityAndTask(t *testing.T) {
	resolver, _, entry := guardFixture(t)
	ctx := context.Background()
	spec, task, digest, err := resolver.resolveIdentity(ctx, entry.ID)
	if err != nil || task != TaskASR || digest == "" || spec.ID != entry.ID {
		t.Fatalf("resolve: %+v %q %q %v", spec, task, digest, err)
	}
	other := entry
	other.Files = append([]model.FileEntry(nil), entry.Files...)
	other.Files = append(other.Files, model.FileEntry{RelativePath: "z", Size: 2, SHA256: "abc"})
	forward := catalogDigest(other)
	other.Files[0], other.Files[1] = other.Files[1], other.Files[0]
	if catalogDigest(other) != forward {
		t.Fatal("file order changed digest")
	}
	other.Files[0].Size++
	if catalogDigest(other) == forward {
		t.Fatal("file size did not change digest")
	}
	other.Files[0].Size--
	other.Files[0].SHA256 = "different"
	if catalogDigest(other) == forward {
		t.Fatal("file hash did not change digest")
	}
	other.Files[0].SHA256 = "abc"
	archive := *other.Archive
	other.Archive = &archive
	other.Archive.SHA256 = "different"
	if catalogDigest(other) == forward {
		t.Fatal("archive hash did not change digest")
	}

	rt := newTestRuntime(t, func(o *Options) { o.Resolver = resolver; o.OnlineASR = onlineMockProvider() })
	if err := rt.LoadModel(ctx, entry.ID, TaskASR); err != nil {
		t.Fatal(err)
	}
	if err := rt.LoadModel(ctx, entry.ID, TaskVAD); speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("cross-task: %v", err)
	}
	status, err := rt.ModelStatus(ctx, entry.ID)
	if err != nil || status.State != model.StateReady {
		t.Fatalf("status: %+v %v", status, err)
	}
}

func TestFailedVariantDoesNotDisplaceReadyVariant(t *testing.T) {
	boom := errors.New("online load failed")
	rt := newTestRuntime(t, func(o *Options) {
		o.Resolver = onlineTestResolver()
		o.OnlineASR = mock.NewASRProvider(mock.ASROptions{LoadError: boom})
	})
	ctx := context.Background()
	if err := rt.LoadModel(ctx, mockASRModelID, TaskASR); err != nil {
		t.Fatal(err)
	}
	if err := rt.LoadModel(ctx, mockASRModelID, TaskASROnline); err == nil {
		t.Fatal("online load unexpectedly succeeded")
	}
	status, err := rt.ModelStatus(ctx, mockASRModelID)
	if err != nil || status.State != model.StateReady {
		t.Fatalf("status: %+v %v", status, err)
	}
	if err := rt.UnloadModel(ctx, mockASRModelID); err != nil {
		t.Fatal(err)
	}
	status, err = rt.ModelStatus(ctx, mockASRModelID)
	if err != nil || status.State != model.StateAbsent {
		t.Fatalf("status after unload: %+v %v", status, err)
	}
}
