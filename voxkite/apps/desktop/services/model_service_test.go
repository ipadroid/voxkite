package services

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

func TestModelServiceCatalogBasicAndAdvanced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": "silero-vad", "version": "v4", "provider": "sherpa-onnx", "task": "vad", "verification": "verified", "capabilities": []string{"vad:speech_detection"}},
					{"id": "sensevoice-int8", "version": "2024-07-17", "provider": "sherpa-onnx", "task": "asr", "verification": "verified", "capabilities": []string{"offline"}},
					{"id": "kokoro-int8-multi-lang-v1_1", "version": "v1_1", "provider": "sherpa-onnx", "task": "tts", "verification": "verified", "capabilities": []string{"voices:103"}},
					{"id": "qwen3-0.6b-q4-k-m", "version": "v1", "provider": "llamacpp", "task": "llm", "verification": "verified", "capabilities": []string{"rewrite"}},
					{"id": "parakeet-tdt-0.6b-v3-int8", "version": "v3", "provider": "sherpa-onnx", "task": "asr", "verification": "unverified", "capabilities": []string{"offline"}},
					{"id": "qwen3.5-0.8b-q4-k-m", "version": "v1", "provider": "llamacpp", "task": "llm", "verification": "unverified", "capabilities": []string{"rewrite"}},
					{"id": "qwen3-embedding-0.6b-q8_0", "version": "v1", "provider": "llamacpp", "task": "embedding", "verification": "unverified", "capabilities": []string{"embedding"}},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/models/") && strings.HasSuffix(r.URL.Path, "/status"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/status")
			state := "not_installed"
			refCount := 0
			if id == "sensevoice-int8" {
				state = "loaded"
				refCount = 1
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":        id,
				"state":     state,
				"ref_count": refCount,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	catalogPath, err := filepath.Abs(filepath.Join("..", "..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatalf("abs catalog path: %v", err)
	}

	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
		PollInterval:   20 * time.Millisecond,
	})
	svc := NewModelService(ModelServiceOptions{
		Installer:   installer,
		CatalogPath: catalogPath,
	})

	// 1. 普通模式：仅返回已批准的 verified 模型，绝不返回 unverified 模型。
	basic, err := svc.ListCatalog(false)
	if err != nil {
		t.Fatalf("ListCatalog(false) failed: %v", err)
	}
	if len(basic) != 4 {
		t.Fatalf("expected 4 approved models in basic mode, got %d", len(basic))
	}
	for _, m := range basic {
		if m.Verification != "verified" || !m.ApprovedForBasic {
			t.Fatalf("unexpected unverified/unapproved model in basic mode: %+v", m)
		}
	}

	// 2. 高级模式：返回全部 7 个模型，并包含真实状态、引用计数与兼容性信息。
	advanced, err := svc.ListCatalog(true)
	if err != nil {
		t.Fatalf("ListCatalog(true) failed: %v", err)
	}
	if len(advanced) != 7 {
		t.Fatalf("expected 7 models in advanced mode, got %d", len(advanced))
	}

	// 3. 详情查询：包含文件列表、SHA256 与 lease 保护标志。
	detail, err := svc.GetModelDetail("sensevoice-int8")
	if err != nil {
		t.Fatalf("GetModelDetail failed: %v", err)
	}
	if !detail.LeaseProtected || detail.RefCount != 1 || detail.CanUnload || detail.CanDelete {
		t.Fatalf("expected sensevoice-int8 to be lease protected, got %+v", detail)
	}
	if len(detail.Files) == 0 || detail.TotalFileBytes <= 0 {
		t.Fatalf("expected files metadata in detail, got %+v", detail)
	}

	vad, err := svc.GetModelDetail("silero-vad")
	if err != nil || vad.SourceURL != "https://github.com/snakers4/silero-vad" || vad.DownloadURL != "https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx" || len(vad.DownloadCompanions) != 1 || vad.DownloadCompanions[0].RelativePath != "LICENSE" || !strings.HasPrefix(vad.DownloadCompanions[0].URL, "https://raw.githubusercontent.com/") {
		t.Fatalf("missing actual downloads: %+v, %v", vad, err)
	}
	mismatch, err := svc.GetModelDetail("qwen3-0.6b-q4-k-m")
	if err != nil || mismatch.DownloadURL != "" {
		t.Fatal("mismatching catalog version", err)
	}
	svc.runtime = NewRuntimeService(RuntimeConfig{ModelCacheDir: t.TempDir()})
	svc.runtime.snapshot.Ownership = OwnershipExternal
	remote, err := svc.GetModelDetail("silero-vad")
	if err != nil || remote.DownloadURL != "" || len(remote.DownloadCompanions) != 0 {
		t.Fatal("misleading local artifact for external server", err)
	}
	if _, err := svc.GetModelDetail(""); err == nil {
		t.Fatalf("expected error for empty model id")
	}
	if _, err := svc.GetModelDetail("non-existent"); err == nil {
		t.Fatalf("expected NOT_FOUND for unknown model id")
	}
}

func TestModelServiceInstallCancelRetryAndLicenseGate(t *testing.T) {
	var opSeq atomic.Int32
	var failFirst atomic.Bool
	failFirst.Store(true)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": "silero-vad", "version": "v4", "provider": "sherpa-onnx", "task": "vad", "verification": "verified", "capabilities": []string{"vad:speech_detection"}},
				},
			})
		case r.URL.Path == "/v1/models/silero-vad/status" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "silero-vad", "state": "not_installed", "ref_count": 0})
		case r.URL.Path == "/v1/models/silero-vad/download" && r.Method == http.MethodPost:
			seq := opSeq.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-" + string(rune('0'+seq))})
		case strings.HasPrefix(r.URL.Path, "/v1/operations/") && r.Method == http.MethodDelete:
			opID := strings.TrimPrefix(r.URL.Path, "/v1/operations/")
			if err := json.NewEncoder(w).Encode(map[string]string{"operation_id": opID, "state": "canceled"}); err != nil {
				t.Error(err)
			}
		case strings.HasPrefix(r.URL.Path, "/v1/operations/") && r.Method == http.MethodGet:
			opID := strings.TrimPrefix(r.URL.Path, "/v1/operations/")
			if opID == "op-1" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"operation_id": opID,
					"state":        "failed",
					"error_code":   "CHECKSUM_MISMATCH",
				})
				return
			}
			if opID == "op-2" {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"operation_id": opID,
					"state":        "completed",
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"operation_id": opID,
				"state":        "running",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	catalogPath, _ := filepath.Abs(filepath.Join("..", "..", "models", "catalog.json"))

	var mu sync.Mutex
	var events []ModelProgressEvent

	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
		PollInterval:   15 * time.Millisecond,
	})
	svc := NewModelService(ModelServiceOptions{
		Installer:   installer,
		CatalogPath: catalogPath,
	})
	svc.SetProgressCallback(func(ev ModelProgressEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	defer installer.Wait()

	// 1. 许可门禁：未确认许可返回 LICENSE_NOT_ACCEPTED。
	_, err = svc.InstallModel("silero-vad", false)
	var se *ServiceError
	if !errors.As(err, &se) || se.Code != "LICENSE_NOT_ACCEPTED" {
		t.Fatalf("expected LICENSE_NOT_ACCEPTED, got %v", err)
	}

	// 2. 首次下载失败（校验错误）。
	ref1, err := svc.InstallModel("silero-vad", true)
	if err != nil {
		t.Fatalf("InstallModel #1 failed: %v", err)
	}
	waitForOpStage(t, installer, ref1.OperationID, ModelStageFailed, 2*time.Second)

	// 3. 重试下载并成功完成。
	ref2, err := svc.InstallModel("silero-vad", true)
	if err != nil {
		t.Fatalf("InstallModel #2 failed: %v", err)
	}
	waitForOpStage(t, installer, ref2.OperationID, ModelStageCompleted, 2*time.Second)

	// 4. 取消正在下载的操作。
	ref3, err := svc.InstallModel("silero-vad", true)
	if err != nil {
		t.Fatalf("InstallModel #3 failed: %v", err)
	}
	if err := svc.CancelInstall(ref3.OperationID); err != nil {
		t.Fatalf("CancelInstall failed: %v", err)
	}
	ev, ok := installer.GetOperation(ref3.OperationID)
	if !ok || ev.Stage != ModelStageCancelled {
		t.Fatalf("expected cancelled stage, got %+v", ev)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) < 3 {
		t.Fatalf("expected at least 3 progress events, got %d", len(events))
	}
}

func TestModelServiceLeaseProtectionAndSafeDelete(t *testing.T) {
	var refCount atomic.Int32
	var stateMu sync.Mutex
	modelState := "loaded"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": "silero-vad", "version": "v4", "provider": "sherpa-onnx", "task": "vad", "verification": "verified", "capabilities": []string{"vad:speech_detection"}},
				},
			})
		case r.URL.Path == "/v1/models/silero-vad/status" && r.Method == http.MethodGet:
			stateMu.Lock()
			st := modelState
			stateMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":        "silero-vad",
				"state":     st,
				"ref_count": int(refCount.Load()),
			})
		case r.URL.Path == "/v1/models/silero-vad/unload" && r.Method == http.MethodPost:
			stateMu.Lock()
			modelState = "installed"
			stateMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-unload-1"})
		case r.URL.Path == "/v1/models/silero-vad/load" && r.Method == http.MethodPost:
			stateMu.Lock()
			modelState = "loaded"
			stateMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-load-1"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	catalogPath, _ := filepath.Abs(filepath.Join("..", "..", "models", "catalog.json"))

	var removeArgs []string
	var removeCalled atomic.Bool

	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
	})
	rt := NewRuntimeService(RuntimeConfig{
		CatalogPath:   catalogPath,
		ModelCacheDir: "/tmp/test-voxkite-cache",
	})

	svc := NewModelService(ModelServiceOptions{
		Runtime:       rt,
		Installer:     installer,
		CatalogPath:   catalogPath,
		ModelCacheDir: "/tmp/test-voxkite-cache",
		VoxkiteBinary: "/usr/local/bin/voxkite",
		RemoveRunner: func(ctx context.Context, binary string, args []string) ([]byte, error) {
			removeCalled.Store(true)
			removeArgs = append([]string(nil), args...)
			return []byte(`{"id":"silero-vad","version":"v4","removed":true}`), nil
		},
	})

	// 1. 活动 lease (RefCount = 2) 时，严禁卸载和删除，必须返回 MODEL_IN_USE。
	refCount.Store(2)
	_, err = svc.UnloadModel("silero-vad")
	var se *ServiceError
	if !errors.As(err, &se) || se.Code != "MODEL_IN_USE" {
		t.Fatalf("expected MODEL_IN_USE from UnloadModel, got %v", err)
	}
	_, err = svc.DeleteModel("silero-vad")
	if !errors.As(err, &se) || se.Code != "MODEL_IN_USE" {
		t.Fatalf("expected MODEL_IN_USE from DeleteModel, got %v", err)
	}
	if removeCalled.Load() {
		t.Fatalf("removeRunner must NOT be called when RefCount > 0")
	}

	// 2. 外部服务所有权下禁止删除。
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipExternal
	rt.mu.Unlock()
	refCount.Store(0)
	_, err = svc.DeleteModel("silero-vad")
	if !errors.As(err, &se) || se.Code != "FORBIDDEN" {
		t.Fatalf("expected FORBIDDEN for external daemon delete, got %v", err)
	}

	// 3. 切回受管模式且 RefCount == 0 时，DeleteModel 先安全卸载再调用 `voxkite models remove`。
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipManaged
	rt.mu.Unlock()
	delRes, err := svc.DeleteModel("silero-vad")
	if err != nil {
		t.Fatalf("DeleteModel failed: %v", err)
	}
	if !delRes.Removed || !removeCalled.Load() {
		t.Fatalf("expected safe remove command to be executed, res=%+v", delRes)
	}
	joined := strings.Join(removeArgs, " ")
	if !strings.Contains(joined, "models remove silero-vad") || !strings.Contains(joined, "--model-cache /tmp/test-voxkite-cache") {
		t.Fatalf("unexpected remove args: %s", joined)
	}
}

func TestModelServiceResourceOverviewAndReleaseIdle(t *testing.T) {
	var mu sync.Mutex
	states := map[string]string{
		"silero-vad":                   "READY",
		"sensevoice-int8":              "READY",
		"kokoro-int8-multi-lang-v1_1":  "loaded",
		"qwen3-0.6b-q4-k-m":            "LOADING",
		"qwen3.5-0.8b-q4-k-m":          "READY",
		"qwen2.5-0.5b-instruct-q4-k-m": "READY",
		"parakeet-tdt-0.6b-v3-int8":    "INSTALLED",
	}
	refCounts := map[string]int{"silero-vad": 1}
	var unloaded []string
	unloadCalls := map[string]int{}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz", "/readyz":
			w.WriteHeader(http.StatusOK)
		case "/v1/models":
			if got := r.Header.Get("Authorization"); got != "Bearer inf-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": "silero-vad", "version": "v4", "provider": "sherpa-onnx", "task": "vad", "verification": "verified"},
					{"id": "sensevoice-int8", "version": "2024-07-17", "provider": "sherpa-onnx", "task": "asr", "verification": "verified"},
					{"id": "kokoro-int8-multi-lang-v1_1", "version": "v1_1", "provider": "sherpa-onnx", "task": "tts", "verification": "verified"},
					{"id": "qwen3-0.6b-q4-k-m", "version": "v1", "provider": "llamacpp", "task": "llm", "verification": "verified"},
					{"id": "qwen3.5-0.8b-q4-k-m", "version": "v1", "provider": "llamacpp", "task": "llm", "verification": "unverified"},
					{"id": "qwen2.5-0.5b-instruct-q4-k-m", "version": "v1", "provider": "llamacpp", "task": "llm", "verification": "verified"},
					{"id": "parakeet-tdt-0.6b-v3-int8", "version": "v3", "provider": "sherpa-onnx", "task": "asr", "verification": "unverified"},
				},
			})
		case "/v1/system/resources":
			if got := r.Header.Get("Authorization"); got != "Bearer adm-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"audio_budget": map[string]any{
					"total_bytes":   1048576,
					"used_bytes":    262144,
					"free_bytes":    786432,
					"active_leases": 1,
				},
				"metrics": []map[string]any{
					{"name": "voxkite_active_sessions", "type": "gauge", "value": 1},
					{"name": "process_resident_memory_bytes", "type": "gauge", "value": 134217728},
				},
			})
		default:
			const prefix = "/v1/models/"
			if !strings.HasPrefix(r.URL.Path, prefix) {
				http.NotFound(w, r)
				return
			}
			rest := strings.TrimPrefix(r.URL.Path, prefix)
			parts := strings.Split(rest, "/")
			if len(parts) != 2 {
				http.NotFound(w, r)
				return
			}
			id, action := parts[0], parts[1]
			if got := r.Header.Get("Authorization"); got != "Bearer adm-tok" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			mu.Lock()
			state := states[id]
			refCount := refCounts[id]
			mu.Unlock()
			switch action {
			case "status":
				_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "state": state, "ref_count": refCount})
			case "unload":
				mu.Lock()
				unloadCalls[id]++
				mu.Unlock()
				switch id {
				case "sensevoice-int8", "kokoro-int8-multi-lang-v1_1":
					mu.Lock()
					states[id] = "INSTALLED"
					unloaded = append(unloaded, id)
					mu.Unlock()
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "0123456789abcdef0123456789abcdef"})
				case "qwen3.5-0.8b-q4-k-m":
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error": map[string]any{"code": "INTERNAL", "message": "unload boom"},
					})
				case "qwen2.5-0.5b-instruct-q4-k-m":
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusAccepted)
					_ = json.NewEncoder(w).Encode(map[string]any{})
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			default:
				http.NotFound(w, r)
			}
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	rt := NewRuntimeService(RuntimeConfig{})
	rt.mu.Lock()
	rt.client = client
	rt.snapshot.Ownership = OwnershipManaged
	rt.snapshot.Endpoint = srv.URL
	rt.mu.Unlock()

	svc := NewModelService(ModelServiceOptions{Runtime: rt})

	overview, err := svc.GetResourceOverview()
	if err != nil {
		t.Fatalf("GetResourceOverview failed: %v", err)
	}
	if overview.LoadedModels != 5 || overview.IdleLoadedModels != 4 || overview.InUseModels != 1 {
		t.Fatalf("unexpected overview counts: %+v", overview)
	}
	if len(overview.IdleModelIDs) != 4 {
		t.Fatalf("unexpected IdleModelIDs: %+v", overview.IdleModelIDs)
	}
	if overview.MemoryBytes == nil || *overview.MemoryBytes != 134217728 {
		t.Fatalf("expected memoryBytes=134217728, got %+v", overview.MemoryBytes)
	}

	res, err := svc.ReleaseIdleModels()
	if err != nil {
		t.Fatalf("ReleaseIdleModels failed: %v", err)
	}

	// READY 与 legacy 小写 loaded 空闲模型都应同步卸载成功。
	if len(res.Released) != 2 || res.Released[0] != "sensevoice-int8" || res.Released[1] != "kokoro-int8-multi-lang-v1_1" {
		t.Fatalf("expected sensevoice-int8 and kokoro released, got %+v", res)
	}
	if _, ok := res.Skipped["silero-vad"]; !ok {
		t.Fatalf("expected silero-vad skipped due to active lease, got %+v", res.Skipped)
	}
	if _, ok := res.Skipped["qwen3-0.6b-q4-k-m"]; !ok {
		t.Fatalf("expected busy qwen3 skipped, got %+v", res.Skipped)
	}
	if _, ok := res.Errors["qwen3.5-0.8b-q4-k-m"]; !ok {
		t.Fatalf("expected unload HTTP failure in Errors, got %+v", res.Errors)
	}
	if _, ok := res.Errors["qwen2.5-0.5b-instruct-q4-k-m"]; !ok {
		t.Fatalf("expected missing operation_id response in Errors, got %+v", res.Errors)
	}
	if _, ok := res.Errors["silero-vad"]; ok {
		t.Fatalf("busy/occupied models must not be reported as unload errors: %+v", res.Errors)
	}
	for _, id := range res.Released {
		if id == "qwen3.5-0.8b-q4-k-m" || id == "qwen2.5-0.5b-instruct-q4-k-m" {
			t.Fatalf("failed unload reported as released: %+v", res)
		}
	}
	if _, ok := res.Skipped["parakeet-tdt-0.6b-v3-int8"]; ok {
		t.Fatalf("not-loaded model must stay untouched: %+v", res)
	}
	if _, ok := res.Errors["parakeet-tdt-0.6b-v3-int8"]; ok {
		t.Fatalf("not-loaded model must not be an error: %+v", res.Errors)
	}

	mu.Lock()
	gotCalls := map[string]int{}
	for k, v := range unloadCalls {
		gotCalls[k] = v
	}
	gotUnloaded := append([]string(nil), unloaded...)
	mu.Unlock()
	if len(gotUnloaded) != 2 || gotCalls["silero-vad"] != 0 || gotCalls["qwen3-0.6b-q4-k-m"] != 0 || gotCalls["parakeet-tdt-0.6b-v3-int8"] != 0 {
		t.Fatalf("unexpected unload calls=%v unloaded=%v", gotCalls, gotUnloaded)
	}

	// 成功卸载后应刷新快照，反映最新驻留状态。
	snap := rt.currentSnapshot()
	statesByID := map[string]string{}
	for _, m := range snap.Models {
		statesByID[m.ID] = m.State
	}
	if statesByID["sensevoice-int8"] != "INSTALLED" || statesByID["kokoro-int8-multi-lang-v1_1"] != "INSTALLED" {
		t.Fatalf("snapshot not refreshed after release: %+v", statesByID)
	}
	if snap.Resources.LoadedModels != 3 {
		t.Fatalf("snapshot LoadedModels = %d, want 3 (silero-vad, qwen3.5, qwen2.5)", snap.Resources.LoadedModels)
	}
}

func TestModelServiceRealVoxkiteServeIntegration(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          filepath.Join(tmp, "desktop-data"),
		VoxkiteConfigDir: filepath.Join(tmp, "voxkite-cfg"),
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		StartupTimeout:   15 * time.Second,
	})
	if _, err := rt.StartManaged(false); err != nil {
		t.Fatalf("StartManaged real voxkite serve failed: %v", err)
	}
	defer rt.ShutdownUI(true)

	svc := NewModelService(ModelServiceOptions{
		Runtime:       rt,
		CatalogPath:   catalogPath,
		ModelCacheDir: filepath.Join(tmp, "model-cache"),
		VoxkiteBinary: bin,
		PollInterval:  30 * time.Millisecond,
	})
	defer svc.installer.Wait()

	// 1. 真实查询普通模式与高级模式目录。
	basic, err := svc.ListCatalog(false)
	if err != nil {
		t.Fatalf("ListCatalog(false) real failed: %v", err)
	}
	advanced, err := svc.ListCatalog(true)
	if err != nil {
		t.Fatalf("ListCatalog(true) real failed: %v", err)
	}
	if len(advanced) <= len(basic) {
		t.Fatalf("expected advanced catalog (%d) > basic catalog (%d)", len(advanced), len(basic))
	}

	meta := svc.installer.loadCatalogMeta()
	for _, item := range advanced {
		detail, err := svc.GetModelDetail(item.ID)
		archive := meta[item.ID].Archive
		if err != nil || archive == nil || !strings.HasPrefix(archive.URL, "https://") ||
			detail.DownloadURL != archive.URL || detail.SHA256 != archive.SHA256 ||
			detail.ArchiveSizeBytes != archive.Size || len(detail.DownloadCompanions) != len(archive.Companions) ||
			item.Downloadable != (item.Verification == "verified") {
			t.Fatalf("catalog download mismatch for %s, verification=%s, downloadable=%v, err=%v", item.ID, item.Verification, item.Downloadable, err)
		}
	}

	// 2. 真实查询详情与实时状态。
	detail, err := svc.GetModelDetail("silero-vad")
	if err != nil {
		t.Fatalf("GetModelDetail real failed: %v", err)
	}
	if detail.ID != "silero-vad" || detail.Verification != "verified" {
		t.Fatalf("unexpected detail: %+v", detail)
	}
	st, err := svc.GetModelStatus("silero-vad")
	if err != nil {
		t.Fatalf("GetModelStatus real failed: %v", err)
	}
	if st.ID != "silero-vad" {
		t.Fatalf("unexpected status: %+v", st)
	}

	// 3. 真实获取资源概览与执行空闲释放。
	overview, err := svc.GetResourceOverview()
	if err != nil {
		t.Fatalf("GetResourceOverview real failed: %v", err)
	}
	if overview.ConnState != ConnConnected || overview.Ownership != OwnershipManaged {
		t.Fatalf("unexpected real overview: %+v", overview)
	}
	if _, err := svc.ReleaseIdleModels(); err != nil {
		t.Fatalf("ReleaseIdleModels real failed: %v", err)
	}

	// 4. 对未安装模型触发 LoadModel 返回 NOT_INSTALLED；安全删除未安装模型触发真实 voxkite models remove 并返回 NOT_FOUND。
	_, err = svc.LoadModel("silero-vad")
	var se *ServiceError
	if !errors.As(err, &se) || se.Code != "NOT_INSTALLED" {
		t.Fatalf("expected NOT_INSTALLED for uninstalled silero-vad, got %v", err)
	}
	_, err = svc.DeleteModel("silero-vad")
	if !errors.As(err, &se) || se.Code != "NOT_FOUND" {
		t.Fatalf("expected NOT_FOUND from real voxkite models remove for uninstalled model, got %v", err)
	}
}

func TestModelServiceLocalDiskCacheDetection(t *testing.T) {
	cacheDir := t.TempDir()
	// 1. 标准版本子目录：<cacheDir>/sensevoice-int8/2024-07-17/model.int8.onnx
	svDir := filepath.Join(cacheDir, "sensevoice-int8", "2024-07-17")
	if err := os.MkdirAll(svDir, 0o755); err != nil {
		t.Fatalf("mkdir sensevoice: %v", err)
	}
	if err := os.WriteFile(filepath.Join(svDir, "model.int8.onnx"), []byte("fake-onnx-weights"), 0o644); err != nil {
		t.Fatalf("write sensevoice weight: %v", err)
	}
	// 隐藏/临时文件不应计入已安装或大小
	if err := os.WriteFile(filepath.Join(svDir, ".download.tmp"), []byte("temp"), 0o644); err != nil {
		t.Fatalf("write tmp: %v", err)
	}

	// 2. 兜底目录：<cacheDir>/silero-vad/silero_vad.onnx
	vadDir := filepath.Join(cacheDir, "silero-vad")
	if err := os.MkdirAll(vadDir, 0o755); err != nil {
		t.Fatalf("mkdir silero-vad: %v", err)
	}
	if err := os.WriteFile(filepath.Join(vadDir, "silero_vad.onnx"), []byte("vad-weights"), 0o644); err != nil {
		t.Fatalf("write vad weight: %v", err)
	}

	// 3. 仅有 .lock 临时文件的目录不应误判为已下载
	kokoroDir := filepath.Join(cacheDir, "kokoro-int8-multi-lang-v1_1", "v1_1")
	if err := os.MkdirAll(kokoroDir, 0o755); err != nil {
		t.Fatalf("mkdir kokoro: %v", err)
	}
	if err := os.WriteFile(filepath.Join(kokoroDir, "install.lock"), []byte("locked"), 0o644); err != nil {
		t.Fatalf("write lock: %v", err)
	}

	// A canceled extraction or a different version must not hide the install button.
	for _, dir := range []string{kokoroDir + ".partial", filepath.Join(filepath.Dir(kokoroDir), "v1_0")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("incomplete"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	var loadCalled atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": "silero-vad", "version": "v4", "provider": "sherpa-onnx", "task": "vad", "verification": "verified", "capabilities": []string{"vad:speech_detection"}},
					{"id": "sensevoice-int8", "version": "2024-07-17", "provider": "sherpa-onnx", "task": "asr", "verification": "verified", "capabilities": []string{"offline"}},
					{"id": "kokoro-int8-multi-lang-v1_1", "version": "v1_1", "provider": "sherpa-onnx", "task": "tts", "verification": "verified", "capabilities": []string{"voices:103"}},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/models/") && strings.HasSuffix(r.URL.Path, "/status"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/status")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":        id,
				"state":     "ABSENT",
				"ref_count": 0,
			})
		case r.URL.Path == "/v1/models/sensevoice-int8/load" && r.Method == http.MethodPost:
			loadCalled.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-load-sv"})
		case r.URL.Path == "/v1/operations/op-load-sv" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-load-sv", "state": "completed"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	catalogPath, err := filepath.Abs(filepath.Join("..", "..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatalf("abs catalog: %v", err)
	}

	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
		PollInterval:   20 * time.Millisecond,
	})
	svc := NewModelService(ModelServiceOptions{
		Installer:     installer,
		CatalogPath:   catalogPath,
		ModelCacheDir: cacheDir,
	})

	items, err := svc.ListCatalog(true)
	if err != nil {
		t.Fatalf("ListCatalog failed: %v", err)
	}
	byID := make(map[string]ModelViewItem, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}

	sv := byID["sensevoice-int8"]
	if sv.State != "INSTALLED" || !sv.InstalledOnDisk || sv.DiskSizeBytes != int64(len("fake-onnx-weights")) || sv.LocalPath != svDir {
		t.Fatalf("sensevoice-int8 disk detection mismatch: %+v", sv)
	}
	if !sv.CanLoad || !sv.CanDelete || sv.CanUnload || sv.LeaseProtected || !sv.Downloadable {
		t.Fatalf("sensevoice-int8 action flags mismatch: %+v", sv)
	}

	vad := byID["silero-vad"]
	if vad.State != "INSTALLED" || !vad.InstalledOnDisk || vad.DiskSizeBytes != int64(len("vad-weights")) || vad.LocalPath != vadDir {
		t.Fatalf("silero-vad fallback disk detection mismatch: %+v", vad)
	}

	kokoro := byID["kokoro-int8-multi-lang-v1_1"]
	if kokoro.State != "ABSENT" || kokoro.InstalledOnDisk || kokoro.CanLoad || kokoro.CanDelete {
		t.Fatalf("kokoro with temporary files and stale versions should remain ABSENT: %+v", kokoro)
	}

	// Core 返回 ABSENT 但磁盘已有权重时，LoadModel 应放行触发加载
	res, err := svc.LoadModel("sensevoice-int8")
	if err != nil {
		t.Fatalf("LoadModel for disk-installed model failed: %v", err)
	}
	if !loadCalled.Load() || res.OperationID != "op-load-sv" {
		t.Fatalf("expected LoadModel to invoke daemon load, got %+v (called=%v)", res, loadCalled.Load())
	}
}

func TestModelServiceDirectoryConfigAndPersistence(t *testing.T) {
	prefDir := filepath.Join(t.TempDir(), "VoxkiteDesktop")
	prefMgr, err := preferences.NewManager(prefDir)
	if err != nil {
		t.Fatalf("preferences.NewManager: %v", err)
	}
	prefSvc := NewPreferenceService(prefMgr, nil)

	rt := NewRuntimeService(RuntimeConfig{
		DataDir: filepath.Join(t.TempDir(), "rt"),
	})

	pickedDir := filepath.Join(t.TempDir(), "picked-models")
	svc := NewModelService(ModelServiceOptions{
		Runtime:     rt,
		Preferences: prefSvc,
		DirPicker: func() (string, error) {
			return pickedDir, nil
		},
	})

	picked, err := svc.PickModelDirectory()
	if err != nil {
		t.Fatalf("PickModelDirectory failed: %v", err)
	}
	if picked != pickedDir {
		t.Fatalf("PickModelDirectory = %q, want %q", picked, pickedDir)
	}

	// 传入普通文件路径应拒绝
	filePath := filepath.Join(t.TempDir(), "not-a-dir.txt")
	if err := os.WriteFile(filePath, []byte("x"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if _, err := svc.SetModelDirectory(filePath); err == nil {
		t.Fatalf("expected error when setting file path as model directory")
	}

	// 设置自定义目录应自动创建并持久化到 preferences
	customDir := filepath.Join(t.TempDir(), "custom-model-cache")
	info, err := svc.SetModelDirectory(customDir)
	if err != nil {
		t.Fatalf("SetModelDirectory failed: %v", err)
	}
	if info.CurrentDir != customDir || info.ConfiguredDir != customDir || !info.Exists {
		t.Fatalf("unexpected ModelDirectoryInfo: %+v", info)
	}
	if rt.GetModelCacheDir() != customDir {
		t.Fatalf("RuntimeService.GetModelCacheDir = %q, want %q", rt.GetModelCacheDir(), customDir)
	}
	p, err := prefSvc.GetPreferences()
	if err != nil {
		t.Fatalf("GetPreferences: %v", err)
	}
	if p.General.ModelCacheDir != customDir {
		t.Fatalf("persisted ModelCacheDir = %q, want %q", p.General.ModelCacheDir, customDir)
	}

	// 模拟外部独立服务连接时修改目录不报错并给出提示
	rt.mu.Lock()
	rt.snapshot.Ownership = OwnershipExternal
	rt.mu.Unlock()
	extInfo, err := svc.SetModelDirectory("")
	if err != nil {
		t.Fatalf("SetModelDirectory reset on external ownership failed: %v", err)
	}
	if extInfo.ConfiguredDir != "" || extInfo.Ownership != OwnershipExternal || extInfo.Notice == "" {
		t.Fatalf("expected external ownership notice and empty configuredDir, got %+v", extInfo)
	}
}

func TestModelServiceLoadModelPollingSuccessAndFailure(t *testing.T) {
	var stateMu sync.Mutex
	modelState := "INSTALLED"
	opPolls := 0

	var eventsMu sync.Mutex
	var events []ModelProgressEvent

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			stateMu.Lock()
			st := modelState
			stateMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": "sensevoice-int8", "version": "2024-07-17", "provider": "sherpa-onnx", "task": "asr", "verification": "verified", "state": st},
					{"id": "silero-vad", "version": "v4", "provider": "sherpa-onnx", "task": "vad", "verification": "verified", "state": "INSTALLED"},
					{"id": "kokoro-int8-multi-lang-v1_1", "version": "v1_1", "provider": "sherpa-onnx", "task": "tts", "verification": "verified", "state": "INSTALLED"},
				},
			})
		case r.URL.Path == "/v1/models/sensevoice-int8/status" && r.Method == http.MethodGet:
			stateMu.Lock()
			st := modelState
			stateMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "sensevoice-int8", "state": st, "ref_count": 0})
		case r.URL.Path == "/v1/models/silero-vad/status" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "silero-vad", "state": "INSTALLED", "ref_count": 0})
		case r.URL.Path == "/v1/models/kokoro-int8-multi-lang-v1_1/status" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "kokoro-int8-multi-lang-v1_1", "state": "INSTALLED", "ref_count": 0})
		case r.URL.Path == "/v1/models/sensevoice-int8/load" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-load-ok"})
		case r.URL.Path == "/v1/models/silero-vad/load" && r.Method == http.MethodPost:
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-load-fail"})
		case r.URL.Path == "/v1/models/kokoro-int8-multi-lang-v1_1/load" && r.Method == http.MethodPost:
			// 模拟同步完成（无 operation_id）
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": ""})
		case r.URL.Path == "/v1/operations/op-load-ok" && r.Method == http.MethodGet:
			stateMu.Lock()
			opPolls++
			n := opPolls
			if n >= 2 {
				modelState = "READY"
			}
			stateMu.Unlock()
			if n < 2 {
				_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-load-ok", "state": "running"})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-load-ok", "state": "completed"})
			}
		case r.URL.Path == "/v1/operations/op-load-fail" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-load-fail", "state": "failed", "error_code": "MODEL_CORRUPTED"})
		case r.URL.Path == "/healthz" || r.URL.Path == "/readyz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case r.URL.Path == "/v1/system/resources":
			_ = json.NewEncoder(w).Encode(map[string]any{"performance_mode": "balanced"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	rt := NewRuntimeService(RuntimeConfig{DataDir: t.TempDir()})
	rt.mu.Lock()
	rt.client = client
	rt.snapshot.ConnState = ConnConnected
	rt.mu.Unlock()

	catalogPath, _ := filepath.Abs(filepath.Join("..", "..", "..", "models", "catalog.json"))
	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
		PollInterval:   10 * time.Millisecond,
	})
	svc := NewModelService(ModelServiceOptions{
		Runtime:      rt,
		Installer:    installer,
		CatalogPath:  catalogPath,
		PollInterval: 10 * time.Millisecond,
		OnProgress: func(ev ModelProgressEvent) {
			eventsMu.Lock()
			events = append(events, ev)
			eventsMu.Unlock()
		},
	})

	// 1. 异步 operation 轮询成功：应等待完成并刷新快照返回 READY
	res, err := svc.LoadModel("sensevoice-int8")
	if err != nil {
		t.Fatalf("LoadModel(sensevoice-int8) failed: %v", err)
	}
	if res.State != "READY" || res.OperationID != "op-load-ok" {
		t.Fatalf("unexpected LoadModel result: %+v", res)
	}
	snap := rt.Snapshot()
	if snap.Resources.LoadedModels != 1 {
		t.Fatalf("expected runtime LoadedModels=1 after READY, got %d", snap.Resources.LoadedModels)
	}

	// 2. 异步 operation 失败：应返回结构化 ServiceError 并推送 failed 事件
	_, err = svc.LoadModel("silero-vad")
	if err == nil {
		t.Fatalf("expected LoadModel(silero-vad) to fail")
	}
	var se *ServiceError
	if !errors.As(err, &se) || se.Code == "" {
		t.Fatalf("expected ServiceError, got %v", err)
	}

	// 3. 验证进度事件包含 loading / completed / failed
	eventsMu.Lock()
	hasLoading := false
	hasCompleted := false
	hasFailed := false
	for _, ev := range events {
		if ev.ModelID == "sensevoice-int8" && ev.Stage == "loading" {
			hasLoading = true
		}
		if ev.ModelID == "sensevoice-int8" && ev.Stage == ModelStageCompleted {
			hasCompleted = true
		}
		if ev.ModelID == "silero-vad" && ev.Stage == ModelStageFailed {
			hasFailed = true
		}
	}
	eventsMu.Unlock()
	if !hasLoading || !hasCompleted || !hasFailed {
		t.Fatalf("expected loading/completed/failed progress events, got loading=%v completed=%v failed=%v", hasLoading, hasCompleted, hasFailed)
	}
}

func TestModelServiceAutoLoadModelsAndStartupTrigger(t *testing.T) {
	cacheDir := t.TempDir()
	// 仅在磁盘上创建 sensevoice-int8 和 silero-vad 权重，kokoro 未下载
	for _, id := range []string{"sensevoice-int8", "silero-vad"} {
		dir := filepath.Join(cacheDir, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		if err := os.WriteFile(filepath.Join(dir, "model.onnx"), []byte("weights"), 0o644); err != nil {
			t.Fatalf("write weights: %v", err)
		}
	}

	var loadedCalls []string
	var callsMu sync.Mutex

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{"id": "sensevoice-int8", "version": "2024-07-17", "provider": "sherpa-onnx", "task": "asr", "verification": "verified"},
					{"id": "silero-vad", "version": "v4", "provider": "sherpa-onnx", "task": "vad", "verification": "verified"},
					{"id": "kokoro-int8-multi-lang-v1_1", "version": "v1_1", "provider": "sherpa-onnx", "task": "tts", "verification": "verified"},
				},
			})
		case r.URL.Path == "/v1/models/sensevoice-int8/status":
			// sensevoice-int8 尚未加载
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "sensevoice-int8", "state": "ABSENT", "ref_count": 0})
		case r.URL.Path == "/v1/models/silero-vad/status":
			// silero-vad 已经加载
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "silero-vad", "state": "READY", "ref_count": 0})
		case r.URL.Path == "/v1/models/kokoro-int8-multi-lang-v1_1/status":
			// kokoro 未下载
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "kokoro-int8-multi-lang-v1_1", "state": "ABSENT", "ref_count": 0})
		case strings.HasSuffix(r.URL.Path, "/load") && r.Method == http.MethodPost:
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/load")
			callsMu.Lock()
			loadedCalls = append(loadedCalls, id)
			callsMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": ""})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	prefMgr, err := preferences.NewManager(t.TempDir())
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	prefSvc := NewPreferenceService(prefMgr, nil)

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	catalogPath, _ := filepath.Abs(filepath.Join("..", "..", "..", "models", "catalog.json"))
	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
		PollInterval:   10 * time.Millisecond,
	})
	svc := NewModelService(ModelServiceOptions{
		Installer:     installer,
		Preferences:   prefSvc,
		ModelCacheDir: cacheDir,
		CatalogPath:   catalogPath,
		PollInterval:  10 * time.Millisecond,
	})

	// 配置 3 个自启加载模型（1 个未加载但已下载、1 个已加载、1 个未下载）
	for _, id := range []string{"sensevoice-int8", "silero-vad", "kokoro-int8-multi-lang-v1_1"} {
		if _, err := svc.SetAutoLoadModel(id, true); err != nil {
			t.Fatalf("SetAutoLoadModel(%s): %v", id, err)
		}
	}
	if got := svc.GetAutoLoadModels(); len(got) != 3 {
		t.Fatalf("GetAutoLoadModels = %v, want 3 items", got)
	}

	// 验证 ListCatalog 正确标记 AutoLoad
	list, err := svc.ListCatalog(false)
	if err != nil {
		t.Fatalf("ListCatalog: %v", err)
	}
	for _, m := range list {
		if (m.ID == "sensevoice-int8" || m.ID == "silero-vad" || m.ID == "kokoro-int8-multi-lang-v1_1") && !m.AutoLoad {
			t.Fatalf("expected AutoLoad=true for %s", m.ID)
		}
	}

	// 取消一个
	if _, err := svc.SetAutoLoadModel("kokoro-int8-multi-lang-v1_1", false); err != nil {
		t.Fatalf("SetAutoLoadModel(false): %v", err)
	}
	// 再加回一个不存在磁盘缓存的，验证 AutoLoadConfiguredModels 跳过未下载与已加载的
	if _, err := svc.SetAutoLoadModel("kokoro-int8-multi-lang-v1_1", true); err != nil {
		t.Fatalf("SetAutoLoadModel(true): %v", err)
	}

	svc.AutoLoadConfiguredModels(context.Background())

	callsMu.Lock()
	defer callsMu.Unlock()
	if len(loadedCalls) != 1 || loadedCalls[0] != "sensevoice-int8" {
		t.Fatalf("expected only sensevoice-int8 to be auto-loaded, got %v", loadedCalls)
	}
}

// deleteModelFakeCfg 配置删除前置条件测试的假 Daemon 行为。
type deleteModelFakeCfg struct {
	state            string
	refCount         int
	includeInList    bool
	unloadFails      bool
	afterUnloadState string
	external         bool
	seedDisk         bool
}

// newDeleteModelFakeSvc 构造带假 remove runner 计数的 ModelService。
func newDeleteModelFakeSvc(t *testing.T, cfg deleteModelFakeCfg) (*ModelService, *atomic.Int32) {
	t.Helper()
	const modelID = "silero-vad"
	const version = "v4"

	var mu sync.Mutex
	state := cfg.state
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			models := []map[string]any{}
			if cfg.includeInList {
				models = append(models, map[string]any{
					"id": modelID, "version": version, "provider": "sherpa-onnx", "task": "vad", "verification": "verified", "capabilities": []string{"vad:speech_detection"},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": models})
		case r.URL.Path == "/v1/models/"+modelID+"/status" && r.Method == http.MethodGet:
			mu.Lock()
			st := state
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id": modelID, "state": st, "ref_count": cfg.refCount,
			})
		case r.URL.Path == "/v1/models/"+modelID+"/unload" && r.Method == http.MethodPost:
			if cfg.unloadFails {
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{"code": "INTERNAL", "message": "unload boom"},
				})
				return
			}
			if cfg.afterUnloadState != "" {
				mu.Lock()
				state = cfg.afterUnloadState
				mu.Unlock()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"operation_id": "op-unload-del"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)

	cacheDir := t.TempDir()
	if cfg.seedDisk {
		dir := filepath.Join(cacheDir, modelID, version)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("seed disk cache: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "model.bin"), []byte("weights"), 0o644); err != nil {
			t.Fatalf("seed disk weight: %v", err)
		}
	}

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	catalogPath, _ := filepath.Abs(filepath.Join("..", "..", "..", "models", "catalog.json"))
	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
	})
	rt := NewRuntimeService(RuntimeConfig{CatalogPath: catalogPath, ModelCacheDir: cacheDir})
	if cfg.external {
		rt.mu.Lock()
		rt.snapshot.Ownership = OwnershipExternal
		rt.mu.Unlock()
	}
	var removeCalls atomic.Int32
	svc := NewModelService(ModelServiceOptions{
		Runtime:       rt,
		Installer:     installer,
		CatalogPath:   catalogPath,
		ModelCacheDir: cacheDir,
		VoxkiteBinary: "/usr/local/bin/voxkite",
		RemoveRunner: func(ctx context.Context, binary string, args []string) ([]byte, error) {
			removeCalls.Add(1)
			return []byte(`{"id":"silero-vad","version":"v4","removed":true}`), nil
		},
	})
	return svc, &removeCalls
}

// TestModelServiceDeleteModelRequiresProvableSafeState 覆盖删除前置条件：
// 状态不可证明安全（查询失败、未知状态、占用、忙、卸载失败、卸载后复查异常）
// 一律拒绝且假 runner 零调用；正常已安装未加载可删；已加载卸载并复查通过才删。
func TestModelServiceDeleteModelRequiresProvableSafeState(t *testing.T) {
	cases := []struct {
		name      string
		cfg       deleteModelFakeCfg
		wantCode  string
		wantCalls int32
	}{
		{name: "busy loading rejected", cfg: deleteModelFakeCfg{state: "LOADING", includeInList: true}, wantCode: "MODEL_IN_USE", wantCalls: 0},
		{name: "occupied lease rejected", cfg: deleteModelFakeCfg{state: "READY", refCount: 2, includeInList: true}, wantCode: "MODEL_IN_USE", wantCalls: 0},
		{name: "external ownership rejected", cfg: deleteModelFakeCfg{state: "VERIFIED", includeInList: true, external: true}, wantCode: "FORBIDDEN", wantCalls: 0},
		{name: "not found in catalog", cfg: deleteModelFakeCfg{state: "VERIFIED", includeInList: false}, wantCode: "NOT_FOUND", wantCalls: 0},
		{name: "unknown state rejected", cfg: deleteModelFakeCfg{state: "mystery-state", includeInList: true}, wantCode: "UNAVAILABLE", wantCalls: 0},
		{name: "empty state rejected", cfg: deleteModelFakeCfg{state: "", includeInList: true}, wantCode: "UNAVAILABLE", wantCalls: 0},
		{name: "unload failure rejected", cfg: deleteModelFakeCfg{state: "READY", includeInList: true, unloadFails: true}, wantCode: "INTERNAL", wantCalls: 0},
		{name: "still loaded after unload rejected", cfg: deleteModelFakeCfg{state: "READY", includeInList: true}, wantCode: "MODEL_IN_USE", wantCalls: 0},
		{name: "verified unloaded deletes", cfg: deleteModelFakeCfg{state: "VERIFIED", includeInList: true}, wantCode: "", wantCalls: 1},
		{name: "installed unloaded deletes", cfg: deleteModelFakeCfg{state: "INSTALLED", includeInList: true}, wantCode: "", wantCalls: 1},
		{name: "loaded unload rechecked then deletes", cfg: deleteModelFakeCfg{state: "READY", includeInList: true, afterUnloadState: "VERIFIED"}, wantCode: "", wantCalls: 1},
		{name: "absent without disk is not found", cfg: deleteModelFakeCfg{state: "ABSENT", includeInList: true}, wantCode: "NOT_FOUND", wantCalls: 0},
		{name: "absent with disk deletes", cfg: deleteModelFakeCfg{state: "ABSENT", includeInList: true, seedDisk: true}, wantCode: "", wantCalls: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, removeCalls := newDeleteModelFakeSvc(t, tc.cfg)
			res, err := svc.DeleteModel("silero-vad")
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("DeleteModel failed: %v", err)
				}
				if !res.Removed {
					t.Fatalf("expected Removed=true, got %+v", res)
				}
			} else {
				var se *ServiceError
				if !errors.As(err, &se) || se.Code != tc.wantCode {
					t.Fatalf("expected %s, got %v", tc.wantCode, err)
				}
			}
			if got := removeCalls.Load(); got != tc.wantCalls {
				t.Fatalf("removeRunner calls = %d, want %d (err=%v res=%+v)", got, tc.wantCalls, err, res)
			}
		})
	}
}

// TestModelServiceDeleteModelStatusTimeoutAndDisconnectRejected 覆盖状态查询超时
// 与服务断开时删除必须拒绝且不调用 remove runner，并保留具体错误。
func TestModelServiceDeleteModelStatusTimeoutAndDisconnectRejected(t *testing.T) {
	t.Run("status timeout rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// 阻塞直至客户端超时断开（RuntimeClient 总超时 5s）。
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		}))
		defer srv.Close()

		client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
		if err != nil {
			t.Fatalf("NewRuntimeClient: %v", err)
		}
		installer := NewModelInstaller(ModelInstallerOptions{
			ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		})
		var removeCalls atomic.Int32
		svc := NewModelService(ModelServiceOptions{
			Installer:     installer,
			ModelCacheDir: t.TempDir(),
			RemoveRunner: func(ctx context.Context, binary string, args []string) ([]byte, error) {
				removeCalls.Add(1)
				return []byte(`{"id":"silero-vad","version":"v4","removed":true}`), nil
			},
		})
		_, err = svc.DeleteModel("silero-vad")
		var se *ServiceError
		if !errors.As(err, &se) || se.Code != "UNAVAILABLE" {
			t.Fatalf("expected UNAVAILABLE on status timeout, got %v", err)
		}
		if se.Detail == "" {
			t.Fatalf("expected timeout detail preserved, got %+v", se)
		}
		if got := removeCalls.Load(); got != 0 {
			t.Fatalf("removeRunner calls = %d, want 0 on timeout", got)
		}
	})

	t.Run("service disconnect rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{}})
		}))
		url := srv.URL
		srv.Close()

		client, err := NewRuntimeClient(url, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
		if err != nil {
			t.Fatalf("NewRuntimeClient: %v", err)
		}
		installer := NewModelInstaller(ModelInstallerOptions{
			ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		})
		var removeCalls atomic.Int32
		svc := NewModelService(ModelServiceOptions{
			Installer:     installer,
			ModelCacheDir: t.TempDir(),
			RemoveRunner: func(ctx context.Context, binary string, args []string) ([]byte, error) {
				removeCalls.Add(1)
				return []byte(`{"id":"silero-vad","version":"v4","removed":true}`), nil
			},
		})
		_, err = svc.DeleteModel("silero-vad")
		var se *ServiceError
		if !errors.As(err, &se) || se.Code != "UNAVAILABLE" {
			t.Fatalf("expected UNAVAILABLE on disconnect, got %v", err)
		}
		if got := removeCalls.Load(); got != 0 {
			t.Fatalf("removeRunner calls = %d, want 0 on disconnect", got)
		}
	})
}

func TestModelServicePunctuationCatalogAndLifecycle(t *testing.T) {
	catalogPath := filepath.Join("..", "..", "..", "models", "catalog.json")
	cacheDir := t.TempDir()

	var loadedID string
	var unloadedID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			state := "ABSENT"
			if loadedID == "ct-transformer-zh-en-int8" {
				state = "READY"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{
						"id":          "ct-transformer-zh-en-int8",
						"version":     "2024-04-12",
						"provider":    "sherpa-onnx",
						"task":        "punctuation",
						"state":       state,
						"ref_count":   0,
						"recommended": false,
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models/ct-transformer-zh-en-int8/status":
			state := "INSTALLED"
			if loadedID == "ct-transformer-zh-en-int8" {
				state = "READY"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":        "ct-transformer-zh-en-int8",
				"version":   "2024-04-12",
				"state":     state,
				"ref_count": 0,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/models/ct-transformer-zh-en-int8/load":
			loadedID = "ct-transformer-zh-en-int8"
			_ = json.NewEncoder(w).Encode(map[string]any{"id": loadedID, "state": "READY"})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/models/ct-transformer-zh-en-int8/unload":
			unloadedID = "ct-transformer-zh-en-int8"
			loadedID = ""
			_ = json.NewEncoder(w).Encode(map[string]any{"id": unloadedID, "state": "INSTALLED"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
	})
	svc := NewModelService(ModelServiceOptions{
		Installer:     installer,
		CatalogPath:   catalogPath,
		ModelCacheDir: cacheDir,
	})

	items, err := svc.ListCatalog(true)
	if err != nil {
		t.Fatalf("ListCatalog(true): %v", err)
	}
	var punct *ModelViewItem
	for i := range items {
		if items[i].ID == "ct-transformer-zh-en-int8" {
			punct = &items[i]
			break
		}
	}
	if punct == nil {
		t.Fatal("ListCatalog(true) did not include ct-transformer-zh-en-int8")
	}
	if punct.Task != "punctuation" || punct.AbilityGroup != AbilityText {
		t.Fatalf("unexpected punctuation view item: task=%q abilityGroup=%q", punct.Task, punct.AbilityGroup)
	}
	if punct.ApprovedForBasic {
		t.Fatal("unverified punctuation model must not be approvedForBasic")
	}

	detail, err := svc.GetModelDetail("ct-transformer-zh-en-int8")
	if err != nil {
		t.Fatalf("GetModelDetail: %v", err)
	}
	if detail.TotalFileBytes <= 0 || len(detail.Files) != 4 {
		t.Fatalf("unexpected punctuation detail files: len=%d bytes=%d", len(detail.Files), detail.TotalFileBytes)
	}

	loadRes, err := svc.LoadModel("ct-transformer-zh-en-int8")
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	if loadRes.State != "READY" || loadedID != "ct-transformer-zh-en-int8" {
		t.Fatalf("unexpected load result: %+v", loadRes)
	}

	unloadRes, err := svc.UnloadModel("ct-transformer-zh-en-int8")
	if err != nil {
		t.Fatalf("UnloadModel: %v", err)
	}
	if unloadRes.State != "unloaded" || unloadedID != "ct-transformer-zh-en-int8" {
		t.Fatalf("unexpected unload result: %+v", unloadRes)
	}
}
