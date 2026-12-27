package embedded

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/mock"
)

type fakePunctProvider struct {
	loads   atomic.Int32
	closes  atomic.Int32
	last    speech.ModelSpec
	loadErr error
	addFn   func(context.Context, string) (string, error)
}

func (p *fakePunctProvider) Name() string { return "fake-punct" }

func (p *fakePunctProvider) Load(_ context.Context, spec speech.ModelSpec) (PunctuationModel, error) {
	p.loads.Add(1)
	p.last = spec
	if p.loadErr != nil {
		return nil, p.loadErr
	}
	return &fakePunctModel{provider: p}, nil
}

type fakePunctModel struct {
	provider *fakePunctProvider
}

func (m *fakePunctModel) AddPunct(ctx context.Context, text string) (string, error) {
	if m.provider.addFn != nil {
		return m.provider.addFn(ctx, text)
	}
	return text + "。", nil
}

func (m *fakePunctModel) Close() error {
	m.provider.closes.Add(1)
	return nil
}

func startPunctuationRuntime(t *testing.T, p PunctuationProvider) *Runtime {
	t.Helper()
	dir := t.TempDir()
	data := []byte("onnx-punct")
	sum := sha256.Sum256(data)
	version := "2024-04-12"
	store, err := model.NewStore(model.StoreOptions{Root: dir})
	if err != nil {
		t.Fatal(err)
	}
	entry := model.Entry{
		ID:             speech.PunctuationModelID,
		Version:        version,
		Task:           TaskPunctuation,
		Provider:       "sherpa-onnx",
		Format:         "onnx",
		Quantization:   "int8",
		Verification:   model.VerificationVerified,
		VerifiedAt:     "2026-12-27T00:00:00Z",
		VerifiedBy:     "test",
		Evidence:       "evidence/G25-NATIVE.md",
		License:        "MIT",
		LicenseURL:     "https://example.invalid/license",
		SourceURL:      "https://example.invalid/source",
		SourceCommit:   "2024-04-12",
		CommercialUse:  model.PermissionAllowed,
		Redistribution: model.PermissionAllowed,
		Files: []model.FileEntry{{
			RelativePath: "model.int8.onnx",
			Size:         int64(len(data)),
			SHA256:       hex.EncodeToString(sum[:]),
		}},
		Archive: &model.Archive{
			URL:    "https://example.invalid/model",
			Size:   int64(len(data)),
			SHA256: hex.EncodeToString(sum[:]),
		},
	}
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "model.int8.onnx"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Import(context.Background(), entry, src); err != nil {
		t.Fatal(err)
	}
	cat := &model.Catalog{Entries: []model.Entry{entry}}
	rt, err := New(Options{
		ASR:         mock.NewASRProvider(mock.ASROptions{}),
		VAD:         mock.NewVADProvider(mock.VADOptions{}),
		Punctuation: p,
		Resolver: CatalogResolver{
			Catalog: cat,
			Store:   store,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

func TestEmbeddedPunctuateSuccessAndLifecycle(t *testing.T) {
	p := &fakePunctProvider{
		addFn: func(_ context.Context, s string) (string, error) {
			return "今天天气不错，我们走吧。", nil
		},
	}
	rt := startPunctuationRuntime(t, p)
	ctx := context.Background()

	resp, err := rt.Punctuate(ctx, speech.PunctuationRequest{
		Text:    "今天天气不错我们走吧",
		Purpose: speech.PurposeGeneral,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != "今天天气不错，我们走吧。" {
		t.Fatalf("Punctuate() = %q", resp.Text)
	}
	if p.loads.Load() != 1 {
		t.Fatalf("loads = %d, want 1", p.loads.Load())
	}

	// 复用已加载模型，不重复加载
	if _, err := rt.Punctuate(ctx, speech.PunctuationRequest{Text: "今天天气不错我们走吧"}); err != nil {
		t.Fatal(err)
	}
	if p.loads.Load() != 1 {
		t.Fatalf("loads = %d, want 1 (reused)", p.loads.Load())
	}

	// 状态、显式加载与卸载均通过 ModelManager 管理
	status, err := rt.ModelStatus(ctx, speech.PunctuationModelID)
	if err != nil {
		t.Fatal(err)
	}
	if status.State != model.StateReady || status.RefCount != 0 {
		t.Fatalf("unexpected status: %+v", status)
	}
	if err := rt.UnloadModel(ctx, speech.PunctuationModelID); err != nil {
		t.Fatal(err)
	}
	if p.closes.Load() != 1 {
		t.Fatalf("closes = %d, want 1", p.closes.Load())
	}
	if err := rt.LoadModel(ctx, speech.PunctuationModelID, TaskPunctuation); err != nil {
		t.Fatal(err)
	}
	if p.loads.Load() != 2 {
		t.Fatalf("loads after LoadModel = %d, want 2", p.loads.Load())
	}
}

func TestEmbeddedPunctuateRejectsDriftAndPolicies(t *testing.T) {
	p := &fakePunctProvider{
		addFn: func(_ context.Context, _ string) (string, error) {
			// 模型篡改了原文内容，必须被 ProjectPunctuation 拒绝
			return "明天天气不错。", nil
		},
	}
	rt := startPunctuationRuntime(t, p)
	ctx := context.Background()

	if _, err := rt.Punctuate(ctx, speech.PunctuationRequest{
		Text:    "今天天气不错",
		Purpose: speech.PurposeAssessment,
	}); !errors.Is(err, speech.ErrAssessmentPolicy) {
		t.Fatalf("assessment err = %v, want ErrAssessmentPolicy", err)
	}
	if p.loads.Load() != 0 {
		t.Fatalf("assessment triggered model load")
	}

	for _, bad := range []string{"", "   ", "bad\x00text", strings.Repeat("a", speech.MaxPunctuationRunes+1)} {
		if _, err := rt.Punctuate(ctx, speech.PunctuationRequest{Text: bad}); !errors.Is(err, speech.ErrInvalidArgument) {
			t.Fatalf("bad text %q err = %v, want ErrInvalidArgument", bad, err)
		}
	}

	if _, err := rt.Punctuate(ctx, speech.PunctuationRequest{Text: "今天天气不错"}); speech.CodeOf(err) != speech.CodeInternal {
		t.Fatalf("drifted output err = %v, want CodeInternal", err)
	}
}

func TestEmbeddedPunctuateWithoutProviderReturnsUnsupported(t *testing.T) {
	rt := startPunctuationRuntime(t, nil)
	if _, err := rt.Punctuate(context.Background(), speech.PunctuationRequest{Text: "你好"}); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("Punctuate without provider = %v, want ErrUnsupported", err)
	}
	if err := rt.LoadModel(context.Background(), speech.PunctuationModelID, TaskPunctuation); !errors.Is(err, speech.ErrUnsupported) {
		t.Fatalf("LoadModel without provider = %v, want ErrUnsupported", err)
	}
}

func TestEmbeddedPunctuateReservesWorkspaceOnceWithPurpose(t *testing.T) {
	dir := t.TempDir()
	data := []byte("onnx-punct")
	sum := sha256.Sum256(data)
	version := "2024-04-12"
	store, err := model.NewStore(model.StoreOptions{Root: dir})
	if err != nil {
		t.Fatal(err)
	}
	entry := model.Entry{
		ID:             speech.PunctuationModelID,
		Version:        version,
		Task:           TaskPunctuation,
		Provider:       "sherpa-onnx",
		Format:         "onnx",
		Quantization:   "int8",
		Verification:   model.VerificationVerified,
		VerifiedAt:     "2026-12-27T00:00:00Z",
		VerifiedBy:     "test",
		Evidence:       "evidence/G25-NATIVE.md",
		License:        "MIT",
		LicenseURL:     "https://example.invalid/license",
		SourceURL:      "https://example.invalid/source",
		SourceCommit:   "2024-04-12",
		CommercialUse:  model.PermissionAllowed,
		Redistribution: model.PermissionAllowed,
		Files: []model.FileEntry{{
			RelativePath: "model.int8.onnx",
			Size:         int64(len(data)),
			SHA256:       hex.EncodeToString(sum[:]),
		}},
		Archive: &model.Archive{
			URL:    "https://example.invalid/model",
			Size:   int64(len(data)),
			SHA256: hex.EncodeToString(sum[:]),
		},
	}
	src := t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "model.int8.onnx"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Import(context.Background(), entry, src); err != nil {
		t.Fatal(err)
	}
	cat := &model.Catalog{Entries: []model.Entry{entry}}

	const modelBytes = int64(100)
	const workspaceBytes = int64(50)
	var estimateCalls atomic.Int32
	var gotPurpose atomic.Value
	p := &fakePunctProvider{
		addFn: func(_ context.Context, s string) (string, error) {
			return s + "。", nil
		},
	}
	rt, err := New(Options{
		ASR:         mock.NewASRProvider(mock.ASROptions{}),
		VAD:         mock.NewVADProvider(mock.VADOptions{}),
		Punctuation: p,
		Resolver:    CatalogResolver{Catalog: cat, Store: store},
		ResidentMemory: &ResidentMemoryOptions{
			// 预算恰好够模型 + 单次 workspace，双扣必然 RESOURCE_EXHAUSTED
			LimitBytes: modelBytes + workspaceBytes,
			EstimateModel: func(context.Context, speech.ModelSpec) (resource.ResidentEstimate, error) {
				return resource.ResidentEstimate{ModelBytes: modelBytes}, nil
			},
			EstimatePunctuation: func(_ context.Context, _ speech.ModelSpec, req speech.PunctuationRequest) (int64, error) {
				estimateCalls.Add(1)
				gotPurpose.Store(req.Purpose)
				return workspaceBytes, nil
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rt.Close() }()

	resp, err := rt.Punctuate(context.Background(), speech.PunctuationRequest{
		Text:    "你好世界",
		Purpose: speech.PurposeGeneral,
	})
	if err != nil {
		t.Fatalf("Punctuate() failed under single-reservation budget: %v", err)
	}
	if resp.Text != "你好世界。" {
		t.Fatalf("Punctuate() = %q", resp.Text)
	}
	if estimateCalls.Load() != 1 {
		t.Fatalf("EstimatePunctuation called %d times, want 1", estimateCalls.Load())
	}
	if got, _ := gotPurpose.Load().(speech.Purpose); got != speech.PurposeGeneral {
		t.Fatalf("EstimatePunctuation purpose = %q, want %q", got, speech.PurposeGeneral)
	}
	// 确认 workspace 已释放：第二次调用在同样紧预算下也能通过
	if _, err := rt.Punctuate(context.Background(), speech.PunctuationRequest{
		Text:    "再试一次",
		Purpose: speech.PurposeGeneral,
	}); err != nil {
		t.Fatalf("second Punctuate() failed (workspace leak?): %v", err)
	}
	if estimateCalls.Load() != 2 {
		t.Fatalf("EstimatePunctuation total calls = %d, want 2", estimateCalls.Load())
	}
	snap := rt.residentBudget.Snapshot()
	if snap.Used.ModelBytes != modelBytes || snap.Used.WorkspaceBytes != 0 {
		t.Fatalf("resident Used = %+v, want ModelBytes=%d WorkspaceBytes=0", snap.Used, modelBytes)
	}
}
