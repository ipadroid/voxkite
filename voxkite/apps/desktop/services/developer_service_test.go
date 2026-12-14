package services

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

func TestDeveloperEncodeEmbeddingAndSimilarity(t *testing.T) {
	const testInfToken = "inf-secret-token-for-unit-test"
	const testAdmToken = "adm-secret-token-for-unit-test"

	var serverMode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embedding/encode" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+testInfToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":"UNAUTHENTICATED","message":"unauthorized"}}`))
			return
		}
		switch serverMode {
		case "busy":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"BUSY","message":"worker busy"}}`))
			return
		case "missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"MODEL_NOT_FOUND","message":"model not loaded"}}`))
			return
		case "zero_vector":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":"qwen3-embedding-0.6b-q8_0","version":"1.0.0","vector_space_id":"vxs1:zero","profile":"raw-v1","dimensions":3,"embeddings":[[0,0,0]]}`))
			return
		}

		var req struct {
			Model      string   `json:"model"`
			Profile    string   `json:"profile"`
			Input      []string `json:"input"`
			Dimensions int      `json:"dimensions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		spaceID := "vxs1:space-" + req.Profile
		resp := map[string]any{
			"model":           req.Model,
			"version":         "1.0.0",
			"vector_space_id": spaceID,
			"profile":         req.Profile,
			"dimensions":      4,
			"embeddings": [][]float64{
				{0.6, 0.8, 0.0, 0.0},
				{0.8, 0.6, 0.0, 0.0},
			},
			"usage": map[string]int{
				"prompt_tokens": 6,
				"total_tokens":  6,
			},
		}
		if len(req.Input) == 1 {
			resp["embeddings"] = [][]float64{{1.0, 0.0, 0.0, 0.0}}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          t.TempDir(),
		VoxkiteConfigDir: t.TempDir(),
	})
	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: testInfToken, Admin: testAdmToken})
	if err != nil {
		t.Fatalf("NewRuntimeClient failed: %v", err)
	}
	rt.mu.Lock()
	rt.client = client
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Ownership = OwnershipManaged
	rt.snapshot.Endpoint = srv.URL
	rt.mu.Unlock()

	dev := NewDeveloperService(rt)

	// 1. 正常编码两条向量并计算同空间余弦相似度
	res, err := dev.EncodeEmbedding(EmbeddingEncodeRequest{
		Model:   "qwen3-embedding-0.6b-q8_0",
		Profile: EmbeddingProfileRetrievalQueryV1,
		Input:   []string{"检查磁盘空间", "查看文件系统容量"},
	})
	if err != nil {
		t.Fatalf("EncodeEmbedding failed: %v", err)
	}
	if res.ResolvedModel != "qwen3-embedding-0.6b-q8_0" || res.Dimensions != 4 || len(res.Vectors) != 2 {
		t.Fatalf("unexpected EncodeEmbedding result: %+v", res)
	}
	if res.VectorSpaceID != "vxs1:space-retrieval-query-v1" {
		t.Fatalf("unexpected VectorSpaceID: %s", res.VectorSpaceID)
	}

	simRes, err := dev.ComputeCosineSimilarity(
		res.Vectors[0].Vector,
		res.Vectors[1].Vector,
		res.VectorSpaceID,
		res.VectorSpaceID,
	)
	if err != nil {
		t.Fatalf("ComputeCosineSimilarity failed: %v", err)
	}
	// (0.6*0.8 + 0.8*0.6) / (1 * 1) = 0.96
	if math.Abs(simRes.Similarity-0.96) > 1e-9 {
		t.Fatalf("similarity = %v, want 0.96", simRes.Similarity)
	}

	// 2. 跨空间相似度必须显式拒绝
	if _, err := dev.ComputeCosineSimilarity(
		res.Vectors[0].Vector,
		res.Vectors[1].Vector,
		"vxs1:space-retrieval-query-v1",
		"vxs1:space-raw-v1",
	); err == nil || !strings.Contains(err.Error(), "VECTOR_SPACE_MISMATCH") {
		t.Fatalf("expected VECTOR_SPACE_MISMATCH error, got %v", err)
	}

	// 3. NaN / 零向量 / 维度不等必须显式拒绝
	if _, err := dev.ComputeCosineSimilarity(
		[]float64{math.NaN(), 1},
		[]float64{1, 0},
		"vxs1:a",
		"vxs1:a",
	); err == nil || !strings.Contains(err.Error(), "INVALID_VECTOR") {
		t.Fatalf("expected INVALID_VECTOR for NaN, got %v", err)
	}
	if _, err := dev.ComputeCosineSimilarity(
		[]float64{0, 0},
		[]float64{1, 0},
		"vxs1:a",
		"vxs1:a",
	); err == nil || !strings.Contains(err.Error(), "INVALID_VECTOR") {
		t.Fatalf("expected INVALID_VECTOR for zero vector, got %v", err)
	}
	if _, err := dev.ComputeCosineSimilarity(
		[]float64{1, 0, 0},
		[]float64{1, 0},
		"vxs1:a",
		"vxs1:a",
	); err == nil || !strings.Contains(err.Error(), "INVALID_VECTOR") {
		t.Fatalf("expected INVALID_VECTOR for mismatched dims, got %v", err)
	}

	// 4. 异常服务端响应：无模型 / busy / 零向量 / 非法 profile
	serverMode = "missing"
	if _, err := dev.EncodeEmbedding(EmbeddingEncodeRequest{
		Model:   "missing-model",
		Profile: EmbeddingProfileRawV1,
		Input:   []string{"hello"},
	}); err == nil || !strings.Contains(err.Error(), "MODEL_NOT_FOUND") {
		t.Fatalf("expected MODEL_NOT_FOUND, got %v", err)
	}

	serverMode = "busy"
	if _, err := dev.EncodeEmbedding(EmbeddingEncodeRequest{
		Model:   "qwen3-embedding-0.6b-q8_0",
		Profile: EmbeddingProfileRawV1,
		Input:   []string{"hello"},
	}); err == nil || !strings.Contains(err.Error(), "BUSY") {
		t.Fatalf("expected BUSY, got %v", err)
	}

	serverMode = "zero_vector"
	if _, err := dev.EncodeEmbedding(EmbeddingEncodeRequest{
		Model:   "qwen3-embedding-0.6b-q8_0",
		Profile: EmbeddingProfileRawV1,
		Input:   []string{"hello"},
	}); err == nil || !strings.Contains(err.Error(), "INVALID_VECTOR") {
		t.Fatalf("expected INVALID_VECTOR on zero vector response, got %v", err)
	}

	serverMode = ""
	if _, err := dev.EncodeEmbedding(EmbeddingEncodeRequest{
		Model:   "qwen3-embedding-0.6b-q8_0",
		Profile: "invalid-profile",
		Input:   []string{"hello"},
	}); err == nil || !strings.Contains(err.Error(), "INVALID_ARGUMENT") {
		t.Fatalf("expected INVALID_ARGUMENT on invalid profile, got %v", err)
	}
}

func TestDeveloperDiagnosticsRedactionAndExport(t *testing.T) {
	const secretInf = "super-secret-inference-token-xyz123"
	const secretAdm = "super-secret-admin-token-abc789"
	homeDir, _ := os.UserHomeDir()

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          t.TempDir(),
		VoxkiteConfigDir: t.TempDir(),
	})
	client, err := NewRuntimeClient("http://127.0.0.1:18080", TokenPair{Inference: secretInf, Admin: secretAdm})
	if err != nil {
		t.Fatalf("NewRuntimeClient failed: %v", err)
	}
	rt.mu.Lock()
	rt.client = client
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Ownership = OwnershipManaged
	rt.snapshot.Endpoint = "http://127.0.0.1:18080"
	rt.snapshot.Version = "0.9.0-test"
	rt.snapshot.Healthy = true
	rt.snapshot.Ready = true
	rt.snapshot.LastError = &ServiceError{
		Code:    "UNAVAILABLE",
		Message: "connection failed",
		Detail:  "Authorization: Bearer " + secretInf + " path=" + filepath.Join(homeDir, "private", "secret.txt"),
	}
	rt.mu.Unlock()

	dev := NewDeveloperService(rt)
	preview := dev.BuildDiagnosticsPreview()
	if preview.EndpointSanitized != "http://127.0.0.1:18080" {
		t.Fatalf("unexpected sanitized endpoint: %s", preview.EndpointSanitized)
	}

	outFile := filepath.Join(t.TempDir(), "diag", "redacted.json")
	writtenPath, err := dev.ExportRedactedDiagnostics(outFile)
	if err != nil {
		t.Fatalf("ExportRedactedDiagnostics failed: %v", err)
	}
	info, err := os.Stat(writtenPath)
	if err != nil {
		t.Fatalf("stat diagnostics file: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("diagnostics file perm = %o, want 0600", info.Mode().Perm())
	}

	rawBytes, err := os.ReadFile(writtenPath)
	if err != nil {
		t.Fatalf("read diagnostics file: %v", err)
	}
	content := string(rawBytes)
	for _, forbidden := range []string{secretInf, secretAdm} {
		if strings.Contains(content, forbidden) {
			t.Fatalf("diagnostics leaked secret %q", forbidden)
		}
	}
	if homeDir != "" && strings.Contains(content, homeDir) {
		t.Fatalf("diagnostics leaked user home path %q", homeDir)
	}
	if !strings.Contains(content, "[REDACTED]") {
		t.Fatalf("expected Bearer token to be redacted in diagnostics detail")
	}
}

func TestDeveloperRealServeEndpointAndTokens(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "desktop-data")
	cfgDir := filepath.Join(tmp, "voxkite-cfg")
	extPort, err := allocateLoopbackPort()
	if err != nil {
		t.Fatalf("allocateLoopbackPort failed: %v", err)
	}

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          dataDir,
		VoxkiteConfigDir: cfgDir,
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		ExternalPort:     extPort,
		StartupTimeout:   15 * time.Second,
	})
	defer rt.ShutdownUI(true)

	dev := NewDeveloperService(rt)

	// 1. 启动内部受管服务（关闭外部入口）
	if _, err := rt.StartManaged(false); err != nil {
		t.Fatalf("StartManaged(false) failed: %v", err)
	}
	epInfo := dev.GetEndpointInfo()
	if epInfo.ExternalAccess || epInfo.AccessMode != "desktop_internal" || !epInfo.LoopbackOnly {
		t.Fatalf("unexpected desktop_internal endpoint info: %+v", epInfo)
	}

	// 2. Token 摘要必须脱敏，且与明文不同
	tokSum, err := dev.GetTokenSummary()
	if err != nil || !tokSum.Available || !tokSum.CanRotate {
		t.Fatalf("unexpected token summary: %+v, err=%v", tokSum, err)
	}
	infTok, err := dev.CopyToken("inference")
	if err != nil || infTok == "" {
		t.Fatalf("CopyToken(inference) failed: %v", err)
	}
	if tokSum.InferenceMasked == infTok || strings.Contains(tokSum.InferenceMasked, infTok) {
		t.Fatalf("token summary must be masked, got %s", tokSum.InferenceMasked)
	}

	// 3. 开启外部入口并验证真实 HTTP 请求鉴权
	epExt, err := dev.SetExternalAccess(true)
	if err != nil {
		t.Fatalf("SetExternalAccess(true) failed: %v", err)
	}
	if !epExt.ExternalAccess || epExt.AccessMode != "loopback_external" {
		t.Fatalf("unexpected loopback_external endpoint info: %+v", epExt)
	}

	extInfTok, err := dev.CopyToken("inference")
	if err != nil || extInfTok == "" {
		t.Fatalf("CopyToken(inference) after external toggle failed: %v", err)
	}
	extAdmTok, err := dev.CopyToken("admin")
	if err != nil || extAdmTok == "" {
		t.Fatalf("CopyToken(admin) after external toggle failed: %v", err)
	}

	httpClient := &http.Client{Timeout: 5 * time.Second}
	checkStatus := func(tok string, want int) {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, epExt.Endpoint+"/v1/models", nil)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			t.Fatalf("http GET /v1/models failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("GET /v1/models status = %d, want %d", resp.StatusCode, want)
		}
	}

	checkStatus(extInfTok, http.StatusOK)
	checkStatus("wrong-token", http.StatusUnauthorized)
	checkStatus(extAdmTok, http.StatusForbidden)

	// 4. 轮换 Token 后旧 Token 失效、新 Token 生效
	rotatedSum, err := dev.RotateTokens()
	if err != nil || !rotatedSum.Available {
		t.Fatalf("RotateTokens failed: %v", err)
	}
	newInfTok, err := dev.CopyToken("inference")
	if err != nil || newInfTok == "" || newInfTok == extInfTok {
		t.Fatalf("expected new inference token after rotation, got %q", newInfTok)
	}
	checkStatus(extInfTok, http.StatusUnauthorized)
	checkStatus(newInfTok, http.StatusOK)

	// 5. 关闭外部入口：切回私有凭据，仍优先使用首选端口，且旧外部 Token 失效
	epClosed, err := dev.SetExternalAccess(false)
	if err != nil {
		t.Fatalf("SetExternalAccess(false) failed: %v", err)
	}
	if epClosed.ExternalAccess || epClosed.AccessMode != "desktop_internal" {
		t.Fatalf("expected desktop_internal after closing external access, got %+v", epClosed)
	}
	if epClosed.PreferredPort != extPort || epClosed.ActualPort != extPort {
		t.Fatalf("expected preferred/actual port %d after closing external access, got %+v", extPort, epClosed)
	}
	checkStatus(newInfTok, http.StatusUnauthorized)
	snap := rt.Snapshot()
	if snap.ConnState != ConnConnected || !snap.Healthy {
		t.Fatalf("expected Desktop runtime control link to stay connected, got %+v", snap)
	}
}

func TestDeveloperSetServicePortAndPersistence(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "desktop-data")
	cfgDir := filepath.Join(tmp, "voxkite-cfg")
	prefDir := filepath.Join(tmp, "prefs")

	prefMgr, err := preferences.NewManager(prefDir)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	prefSvc := NewPreferenceService(prefMgr, nil)

	initPort, err := allocateLoopbackPort()
	if err != nil {
		t.Fatalf("allocateLoopbackPort failed: %v", err)
	}
	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          dataDir,
		VoxkiteConfigDir: cfgDir,
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		ExternalPort:     initPort,
		StartupTimeout:   15 * time.Second,
	})
	defer rt.ShutdownUI(true)

	if _, err := rt.StartManaged(false); err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}

	dev := NewDeveloperService(rt)
	dev.SetPreferenceService(prefSvc)

	// 非法端口拒绝且不写偏好
	if _, err := dev.SetServicePort(80); err == nil {
		t.Fatalf("expected error for invalid port 80")
	}
	if gotPrefs, err := prefSvc.GetPreferences(); err != nil || gotPrefs.General.ServicePort != 0 {
		t.Fatalf("expected ServicePort unchanged (0), got %+v, err=%v", gotPrefs.General, err)
	}

	// 切换到新的自定义端口并持久化
	customPort, err := allocateLoopbackPort()
	if err != nil {
		t.Fatalf("allocateLoopbackPort(custom) failed: %v", err)
	}
	info, err := dev.SetServicePort(customPort)
	if err != nil {
		t.Fatalf("SetServicePort(%d) failed: %v", customPort, err)
	}
	if info.ConfiguredPort != customPort || info.PreferredPort != customPort || info.ActualPort != customPort {
		t.Fatalf("unexpected DeveloperServiceInfo: %+v", info)
	}
	if info.Endpoint.Endpoint != "http://127.0.0.1:"+strconvItoa(customPort) {
		t.Fatalf("unexpected endpoint: %q", info.Endpoint.Endpoint)
	}
	if gotPrefs, err := prefSvc.GetPreferences(); err != nil || gotPrefs.General.ServicePort != customPort {
		t.Fatalf("persisted ServicePort = %d, want %d, err=%v", gotPrefs.General.ServicePort, customPort, err)
	}
}

func strconvItoa(v int) string {
	return time.Duration(v).String()[:0] + func() string {
		if v == 0 {
			return "0"
		}
		var buf [20]byte
		i := len(buf)
		for v > 0 {
			i--
			buf[i] = byte('0' + v%10)
			v /= 10
		}
		return string(buf[i:])
	}()
}
