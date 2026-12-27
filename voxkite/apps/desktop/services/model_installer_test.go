package services

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestModelInstallerAdmissionAndLicenseGate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{
						"id":           "silero-vad",
						"version":      "v4",
						"provider":     "sherpa-onnx",
						"task":         "vad",
						"verification": "verified",
						"capabilities": []string{"vad:speech_detection"},
					},
					{
						"id":           "sensevoice-int8",
						"version":      "2024-07-17",
						"provider":     "sherpa-onnx",
						"task":         "asr",
						"verification": "verified",
						"capabilities": []string{"offline"},
					},
					{
						"id":           "parakeet-tdt-0.6b-v3-int8",
						"version":      "v3",
						"provider":     "sherpa-onnx",
						"task":         "asr",
						"verification": "unverified",
						"capabilities": []string{"offline"},
					},
					{
						"id":           "kokoro-int8-multi-lang-v1_1",
						"version":      "v1_1",
						"provider":     "sherpa-onnx",
						"task":         "tts",
						"verification": "verified",
						"capabilities": []string{"voices:103"},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/models/") && strings.HasSuffix(r.URL.Path, "/status"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/status")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":        id,
				"state":     "not_installed",
				"ref_count": 0,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("new runtime client: %v", err)
	}
	catalogPath, err := filepath.Abs(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatalf("abs catalog path: %v", err)
	}

	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		CatalogPath:    catalogPath,
		PollInterval:   20 * time.Millisecond,
	})

	// 1. 推荐模型仅包含 verified 的 silero-vad 和 sensevoice-int8，绝不包含 unverified 或 tts。
	recommended, err := installer.RecommendedModels(context.Background())
	if err != nil {
		t.Fatalf("RecommendedModels failed: %v", err)
	}
	if len(recommended) != 2 {
		t.Fatalf("expected 2 recommended models, got %d: %+v", len(recommended), recommended)
	}
	for _, m := range recommended {
		if m.Verification != "verified" {
			t.Fatalf("unverified model %s leaked into RecommendedModels", m.ID)
		}
		if m.ID == "parakeet-tdt-0.6b-v3-int8" || m.ID == "kokoro-int8-multi-lang-v1_1" {
			t.Fatalf("unexpected model %s in RecommendedModels", m.ID)
		}
	}

	// 2. 未勾选许可确认（acceptedLicense=false）时必须拒绝下载并返回 LICENSE_NOT_ACCEPTED。
	_, err = installer.InstallModel(context.Background(), "sensevoice-int8", false)
	if err == nil {
		t.Fatalf("expected LICENSE_NOT_ACCEPTED error when acceptedLicense=false")
	}
	var se *ServiceError
	if !errors.As(err, &se) || se.Code != "LICENSE_NOT_ACCEPTED" {
		t.Fatalf("expected LICENSE_NOT_ACCEPTED, got %v", err)
	}
}

func TestModelInstallerProgressCancelAndRetry(t *testing.T) {
	var opCounter atomic.Int64
	var mu sync.Mutex
	opStates := make(map[string]string)
	opPollCounts := make(map[string]int)
	opErrCodes := make(map[string]string)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/models" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{
						"id":           "silero-vad",
						"version":      "v4",
						"provider":     "sherpa-onnx",
						"task":         "vad",
						"verification": "verified",
						"capabilities": []string{"vad:speech_detection"},
					},
					{
						"id":           "sensevoice-int8",
						"version":      "2024-07-17",
						"provider":     "sherpa-onnx",
						"task":         "asr",
						"verification": "verified",
						"capabilities": []string{"offline"},
					},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/models/") && strings.HasSuffix(r.URL.Path, "/status"):
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/status")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":        id,
				"state":     "not_installed",
				"ref_count": 0,
			})
		case strings.HasPrefix(r.URL.Path, "/v1/models/") && strings.HasSuffix(r.URL.Path, "/download") && r.Method == http.MethodPost:
			id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/download")
			n := opCounter.Add(1)
			opID := "op-" + id + "-" + string(rune('0'+n))
			mu.Lock()
			opStates[opID] = "pending"
			opPollCounts[opID] = 0
			// 第 1 次 sensevoice-int8 模拟哈希失败，第 2 次重试成功；silero-vad 保持运行以便测试取消。
			if id == "sensevoice-int8" && n == 1 {
				opErrCodes[opID] = "CHECKSUM_MISMATCH"
			}
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]string{"operation_id": opID})
		case strings.HasPrefix(r.URL.Path, "/v1/operations/") && r.Method == http.MethodDelete:
			opID := strings.TrimPrefix(r.URL.Path, "/v1/operations/")
			if strings.Contains(opID, "sensevoice-int8") {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			if err := json.NewEncoder(w).Encode(map[string]string{"operation_id": opID, "state": "canceled"}); err != nil {
				t.Error(err)
			}
		case strings.HasPrefix(r.URL.Path, "/v1/operations/") && r.Method == http.MethodGet:
			opID := strings.TrimPrefix(r.URL.Path, "/v1/operations/")
			mu.Lock()
			count := opPollCounts[opID] + 1
			opPollCounts[opID] = count
			errCode := opErrCodes[opID]
			state := "running"
			if strings.Contains(opID, "sensevoice-int8") {
				if count == 1 {
					state = "running"
				} else if errCode != "" {
					state = "failed"
				} else {
					state = "completed"
				}
			}
			opStates[opID] = state
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"operation_id": opID,
				"state":        state,
				"error_code":   errCode,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("new runtime client: %v", err)
	}

	var evMu sync.Mutex
	var events []ModelProgressEvent
	installer := NewModelInstaller(ModelInstallerOptions{
		ClientProvider: func() (*RuntimeClient, error) { return client, nil },
		PollInterval:   15 * time.Millisecond,
		OnProgress: func(ev ModelProgressEvent) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	defer installer.Wait()

	// 1. 首次下载 sensevoice-int8 触发 CHECKSUM_MISMATCH 失败
	ref1, err := installer.InstallModel(context.Background(), "sensevoice-int8", true)
	if err != nil {
		t.Fatalf("InstallModel #1 failed: %v", err)
	}
	waitForOpStage(t, installer, ref1.OperationID, ModelStageFailed, 2*time.Second)
	ev1, ok := installer.GetOperation(ref1.OperationID)
	if !ok || ev1.Error == nil || ev1.Error.Code != "CHECKSUM_MISMATCH" || ev1.BytesTotal != -1 {
		t.Fatalf("unexpected failed event: %+v", ev1)
	}

	// 2. 失败后重试 sensevoice-int8 成功完成
	ref2, err := installer.InstallModel(context.Background(), "sensevoice-int8", true)
	if err != nil {
		t.Fatalf("InstallModel #2 retry failed: %v", err)
	}
	waitForOpStage(t, installer, ref2.OperationID, ModelStageCompleted, 2*time.Second)

	// 3. 启动 silero-vad 后立即取消，验证状态转为 cancelled
	ref3, err := installer.InstallModel(context.Background(), "silero-vad", true)
	if err != nil {
		t.Fatalf("InstallModel silero-vad failed: %v", err)
	}
	if err := installer.CancelInstall(ref3.OperationID); err != nil {
		t.Fatalf("CancelInstall failed: %v", err)
	}
	ev3, ok := installer.GetOperation(ref3.OperationID)
	if !ok || ev3.Stage != ModelStageCancelled {
		t.Fatalf("expected cancelled stage, got %+v", ev3)
	}

	// An older daemon may reject DELETE. Keep observing its actual result.
	ref4, err := installer.InstallModel(context.Background(), "sensevoice-int8", true)
	if err != nil {
		t.Fatal(err)
	}
	if err := installer.CancelInstall(ref4.OperationID); err == nil {
		t.Fatal("reported cancellation without daemon support")
	}
	waitForOpStage(t, installer, ref4.OperationID, ModelStageCompleted, 2*time.Second)

	evMu.Lock()
	defer evMu.Unlock()
	if len(events) < 4 {
		t.Fatalf("expected at least 4 progress events, got %d", len(events))
	}
	for _, e := range events {
		if e.BytesTotal != -1 {
			t.Fatalf("expected indeterminate bytesTotal=-1, got %d", e.BytesTotal)
		}
	}
}

func TestModelInstallerRealVoxkiteServeEndpoints(t *testing.T) {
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

	installer := NewModelInstaller(ModelInstallerOptions{
		Runtime:      rt,
		CatalogPath:  catalogPath,
		PollInterval: 30 * time.Millisecond,
	})
	defer installer.Wait()

	// 1. 真实请求 GET /v1/models 与 GET /v1/models/{id}/status
	catalog, err := installer.ListCatalog(context.Background())
	if err != nil {
		t.Fatalf("ListCatalog against real voxkite serve failed: %v", err)
	}
	if len(catalog) < 2 {
		t.Fatalf("expected catalog entries from real voxkite serve, got %d", len(catalog))
	}

	recommended, err := installer.RecommendedModels(context.Background())
	if err != nil {
		t.Fatalf("RecommendedModels against real voxkite serve failed: %v", err)
	}
	if len(recommended) != 2 {
		t.Fatalf("expected 2 recommended models, got %d", len(recommended))
	}

	// 2. 对 unverified 模型触发真实 POST /v1/models/{id}/download，验证真实服务端策略拦截 (403 FORBIDDEN)
	_, err = installer.InstallModel(context.Background(), "parakeet-tdt-0.6b-v3-int8", true)
	if err == nil {
		t.Fatalf("expected real voxkite serve to reject unverified model download")
	}
	var se *ServiceError
	if !errors.As(err, &se) || se.Code != "FORBIDDEN" {
		t.Fatalf("expected FORBIDDEN from real voxkite serve, got %v", err)
	}
}

func waitForOpStage(t *testing.T, installer *ModelInstaller, opID, wantStage string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if ev, ok := installer.GetOperation(opID); ok && ev.Stage == wantStage {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	ev, _ := installer.GetOperation(opID)
	t.Fatalf("timed out waiting for op %s stage %s, last=%+v", opID, wantStage, ev)
}
