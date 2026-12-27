package services

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

func buildRealVoxkiteBinary(t *testing.T) (voxkiteBin, workerBin, catalogPath string) {
	t.Helper()
	dir := t.TempDir()
	voxkiteBin = filepath.Join(dir, "voxkite")
	workerBin = filepath.Join(dir, "voxkite-worker")
	voxkiteRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve voxkite root: %v", err)
	}
	for target, pkg := range map[string]string{
		voxkiteBin: "./cmd/voxkite",
		workerBin:  "./cmd/voxkite-worker",
	} {
		cmd := exec.Command("go", "build", "-o", target, pkg)
		cmd.Dir = voxkiteRoot
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("build %s failed: %v\n%s", pkg, err, string(out))
		}
	}
	catalogPath = filepath.Join(voxkiteRoot, "models", "catalog.json")
	return voxkiteBin, workerBin, catalogPath
}

func TestStartManagedRealVoxkiteServeAndLifecycle(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "desktop-data")
	cfgDir := filepath.Join(tmp, "voxkite-cfg")

	var mu sync.Mutex
	var events []RuntimeSnapshot

	port, err := allocateLoopbackPort()
	if err != nil {
		t.Fatal(err)
	}
	rt := NewRuntimeService(RuntimeConfig{
		ExternalPort:     port,
		DataDir:          dataDir,
		VoxkiteConfigDir: cfgDir,
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		StartupTimeout:   15 * time.Second,
		OnStatusChange: func(s RuntimeSnapshot) {
			mu.Lock()
			events = append(events, s)
			mu.Unlock()
		},
	})

	// 1. 仅发现连接时应失败（尚无服务）
	if _, err := rt.Connect(); err == nil {
		t.Fatalf("expected Connect() to fail when no daemon is running")
	}

	// 2. 启动受管服务（关闭外部接入：随机空闲端口 + 桌面私有 0600 凭据）
	snap, err := rt.StartManaged(false)
	if err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}
	if snap.ConnState != ConnConnected || snap.Ownership != OwnershipManaged || !snap.Healthy || !snap.Ready {
		t.Fatalf("unexpected snapshot after start: %+v", snap)
	}
	if snap.PID <= 0 || snap.ExternalAccess {
		t.Fatalf("unexpected pid=%d externalAccess=%v", snap.PID, snap.ExternalAccess)
	}

	// 验证私有凭据权限为 0600，且未污染标准 credentials.json
	privCred := filepath.Join(dataDir, "managed-credentials.json")
	info, err := os.Stat(privCred)
	if err != nil {
		t.Fatalf("stat private credentials: %v", err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("private credentials perm = %o, want 0600", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(cfgDir, "credentials.json")); !os.IsNotExist(err) {
		t.Fatalf("expected standard credentials.json not to be created when externalAccess=false")
	}

	// 验证真实双 Scope 鉴权：Inference 读模型列表，Admin 读资源与状态
	tokens, err := LoadCredentialsFile(privCred)
	if err != nil {
		t.Fatalf("load private credentials: %v", err)
	}
	wrongClient, err := NewRuntimeClient(snap.Endpoint, TokenPair{Inference: tokens.Admin, Admin: tokens.Inference})
	if err != nil {
		t.Fatalf("new wrong client: %v", err)
	}
	if _, err := wrongClient.ListModels(context.Background()); err == nil {
		t.Fatalf("expected Admin token to be rejected on /v1/models")
	}
	if _, err := wrongClient.SystemResources(context.Background()); err == nil {
		t.Fatalf("expected Inference token to be rejected on /v1/system/resources")
	}

	// 3. 释放空闲模型内存（真实调用 /v1/models/{id}/unload）
	if _, err := rt.ReleaseIdleModels(); err != nil {
		t.Fatalf("ReleaseIdleModels failed: %v", err)
	}

	// 4. 重启受管服务，验证单一事务、PID 变化及 epoch 递增
	oldPID := snap.PID
	oldEpoch := snap.Epoch
	restarted, err := rt.RestartManaged()
	if err != nil {
		t.Fatalf("RestartManaged failed: %v", err)
	}
	if restarted.PID == oldPID || restarted.PID <= 0 {
		t.Fatalf("expected new PID after restart, old=%d new=%d", oldPID, restarted.PID)
	}
	if restarted.Epoch <= oldEpoch {
		t.Fatalf("expected epoch bump after restart, old=%d new=%d", oldEpoch, restarted.Epoch)
	}
	if isProcessAlive(oldPID) {
		t.Fatalf("old managed process %d still alive after restart", oldPID)
	}

	// 5. 停止受管服务，验证 SIGTERM 干净退出无孤儿进程
	newPID := restarted.PID
	stopped, err := rt.StopManaged()
	if err != nil {
		t.Fatalf("StopManaged failed: %v", err)
	}
	if stopped.ConnState != ConnDisconnected || stopped.Ownership != OwnershipNone {
		t.Fatalf("unexpected snapshot after stop: %+v", stopped)
	}
	if isProcessAlive(newPID) {
		t.Fatalf("managed process %d still alive after stop", newPID)
	}

	mu.Lock()
	eventCount := len(events)
	mu.Unlock()
	if eventCount == 0 {
		t.Fatalf("expected status change events to be emitted")
	}
}

func TestSingleFlightPreventsDuplicateDaemon(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "desktop-data")
	cfgDir := filepath.Join(tmp, "voxkite-cfg")

	rt1 := NewRuntimeService(RuntimeConfig{
		DataDir:          dataDir,
		VoxkiteConfigDir: cfgDir,
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		StartupTimeout:   15 * time.Second,
	})
	rt2 := NewRuntimeService(RuntimeConfig{
		DataDir:          dataDir,
		VoxkiteConfigDir: cfgDir,
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		StartupTimeout:   15 * time.Second,
	})

	var wg sync.WaitGroup
	var snap1, snap2 RuntimeSnapshot
	var err1, err2 error

	wg.Add(2)
	go func() {
		defer wg.Done()
		snap1, err1 = rt1.StartManaged(false)
	}()
	go func() {
		defer wg.Done()
		snap2, err2 = rt2.StartManaged(false)
	}()
	wg.Wait()

	if err1 != nil || err2 != nil {
		t.Fatalf("concurrent StartManaged errors: err1=%v err2=%v", err1, err2)
	}
	if snap1.PID != snap2.PID || snap1.Endpoint != snap2.Endpoint {
		t.Fatalf("expected single shared daemon, got pid1=%d(%s) pid2=%d(%s)", snap1.PID, snap1.Endpoint, snap2.PID, snap2.Endpoint)
	}

	_, _ = rt1.StopManaged()
}

func TestExternalDaemonOwnershipProtection(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "desktop-data")
	cfgDir := filepath.Join(tmp, "voxkite-cfg")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}

	port, err := allocateLoopbackPort()
	if err != nil {
		t.Fatal(err)
	}
	extTokenFile := filepath.Join(cfgDir, "credentials.json")
	extEndpoint := fmt.Sprintf("http://127.0.0.1:%d", port)

	extCmd := exec.Command(bin, "serve",
		"--host", "127.0.0.1",
		"--port", fmt.Sprintf("%d", port),
		"--token-file", extTokenFile,
		"--worker-path", workerBin,
		"--catalog", catalogPath,
		"--model-cache", filepath.Join(tmp, "model-cache"),
	)
	extCmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := extCmd.Start(); err != nil {
		t.Fatalf("start external voxkite serve: %v", err)
	}
	extDone := make(chan struct{})
	go func() {
		_ = extCmd.Wait()
		close(extDone)
	}()
	defer func() {
		_ = terminateProcessGroup(extCmd.Process.Pid, extDone, 3*time.Second)
	}()

	// 等待外部 Daemon 就绪
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := verifyVoxkiteIdentity(context.Background(), extEndpoint, extTokenFile); err == nil {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          dataDir,
		VoxkiteConfigDir: cfgDir,
		VoxkiteBinary:    bin,
		ExternalPort:     port,
	})

	snap, err := rt.ConnectOrStart(true)
	if err != nil {
		t.Fatalf("ConnectOrStart external failed: %v", err)
	}
	if snap.Ownership != OwnershipExternal || snap.ConnState != ConnConnected {
		t.Fatalf("expected OwnershipExternal + ConnConnected, got %+v", snap)
	}

	// 外部服务禁止停止或重启
	if _, err := rt.StopManaged(); err == nil {
		t.Fatalf("expected StopManaged to forbid stopping external daemon")
	}
	if _, err := rt.RestartManaged(); err == nil {
		t.Fatalf("expected RestartManaged to forbid restarting external daemon")
	}

	// 退出 UI 绝不误杀外部 Daemon
	rt.ShutdownUI(true)
	if !isProcessAlive(extCmd.Process.Pid) {
		t.Fatalf("ShutdownUI killed external daemon pid=%d", extCmd.Process.Pid)
	}
}

func TestNonVoxkitePortNotMisidentified(t *testing.T) {
	// 启动一个仅返回 200 /healthz 但无合法 /v1/models 身份的普通 HTTP 服务
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "voxkite-cfg")
	if err := os.MkdirAll(cfgDir, 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(cfgDir, "credentials.json"), []byte(`{"inference":"a","admin":"b"}`), 0600)

	addr := srv.Listener.Addr().(*net.TCPAddr)
	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          filepath.Join(tmp, "desktop-data"),
		VoxkiteConfigDir: cfgDir,
		ExternalPort:     addr.Port,
	})

	if _, err := rt.Connect(); err == nil {
		t.Fatalf("expected non-Voxkite server not to be misidentified as valid daemon")
	}
}

func TestMonitorDisconnectAndReconnectEpochBump(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "desktop-data")
	cfgDir := filepath.Join(tmp, "voxkite-cfg")

	var mu sync.Mutex
	var states []ConnState

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          dataDir,
		VoxkiteConfigDir: cfgDir,
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		HealthInterval:   150 * time.Millisecond,
		OnStatusChange: func(s RuntimeSnapshot) {
			mu.Lock()
			states = append(states, s.ConnState)
			mu.Unlock()
		},
	})

	snap, err := rt.StartManaged(false)
	if err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}
	defer func() { _, _ = rt.StopManaged() }()

	monCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	rt.StartMonitor(monCtx)

	// 模拟受管 Daemon 异常崩溃
	_ = syscall.Kill(snap.PID, syscall.SIGKILL)

	deadline := time.Now().Add(3 * time.Second)
	reconnectingSeen := false
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, st := range states {
			if st == ConnReconnecting {
				reconnectingSeen = true
			}
		}
		mu.Unlock()
		if reconnectingSeen {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !reconnectingSeen {
		t.Fatalf("expected monitor to emit ConnReconnecting after daemon crash, got states=%v", states)
	}
}

func TestDefaultExternalPortIs9981(t *testing.T) {
	if DefaultExternalPort != 9981 {
		t.Fatalf("DefaultExternalPort = %d, want 9981", DefaultExternalPort)
	}
}

func TestPreferredPortFallbackWhenOccupied(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	tmp := t.TempDir()

	// 找到一组连续可用端口 preferred 与 preferred+1，然后持续占住 preferred 模拟被非 Voxkite 程序占用
	var blocker net.Listener
	var preferred int
	for i := 0; i < 20; i++ {
		ln1, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			continue
		}
		p := ln1.Addr().(*net.TCPAddr).Port
		ln2, err2 := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p+1))
		if err2 != nil {
			_ = ln1.Close()
			continue
		}
		_ = ln2.Close()
		blocker = ln1
		preferred = p
		break
	}
	if blocker == nil {
		t.Fatalf("failed to reserve a contiguous loopback port pair")
	}
	defer func() { _ = blocker.Close() }()

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          filepath.Join(tmp, "desktop-data"),
		VoxkiteConfigDir: filepath.Join(tmp, "voxkite-cfg"),
		VoxkiteBinary:    bin,
		WorkerBinary:     workerBin,
		CatalogPath:      catalogPath,
		ModelCacheDir:    filepath.Join(tmp, "model-cache"),
		ExternalPort:     preferred,
		StartupTimeout:   15 * time.Second,
	})

	snap, err := rt.StartManaged(false)
	if err != nil {
		t.Fatalf("StartManaged failed: %v", err)
	}
	defer func() { _, _ = rt.StopManaged() }()

	wantActual := preferred + 1
	if snap.PreferredPort != preferred {
		t.Fatalf("PreferredPort = %d, want %d", snap.PreferredPort, preferred)
	}
	if snap.ActualPort != wantActual {
		t.Fatalf("ActualPort = %d, want %d (endpoint=%s)", snap.ActualPort, wantActual, snap.Endpoint)
	}
	wantEndpoint := fmt.Sprintf("http://127.0.0.1:%d", wantActual)
	if snap.Endpoint != wantEndpoint {
		t.Fatalf("Endpoint = %q, want %q", snap.Endpoint, wantEndpoint)
	}
	if snap.PortFallbackNotice == "" ||
		!containsAll(snap.PortFallbackNotice, fmt.Sprintf("%d", preferred), fmt.Sprintf("%d", wantActual)) {
		t.Fatalf("unexpected PortFallbackNotice: %q", snap.PortFallbackNotice)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !containsStr(s, sub) {
			return false
		}
	}
	return true
}

func containsStr(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexStr(s, sub) >= 0)
}

func indexStr(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestRuntimeSnapshotCountsReadyStateAndKeepModelsResidentConfig(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz", "/readyz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"sensevoice-int8","version":"v1","provider":"sherpa","task":"asr","verification":"verified"},{"id":"kokoro-int8-multi-lang-v1_1","version":"v1","provider":"sherpa","task":"tts","verification":"verified"}]}`))
		case "/v1/models/sensevoice-int8/status":
			_, _ = w.Write([]byte(`{"id":"sensevoice-int8","state":"READY","ref_count":1}`))
		case "/v1/models/kokoro-int8-multi-lang-v1_1/status":
			_, _ = w.Write([]byte(`{"id":"kokoro-int8-multi-lang-v1_1","state":"LOADING","ref_count":0}`))
		case "/v1/system/resources":
			_, _ = w.Write([]byte(`{"performance_mode":"balanced"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	dataDir := t.TempDir()
	rt := NewRuntimeService(RuntimeConfig{
		DataDir:            dataDir,
		KeepModelsResident: false,
	})
	rt.mu.Lock()
	rt.client = client
	rt.mu.Unlock()

	snap, err := rt.refreshSnapshot(context.Background())
	if err != nil {
		t.Fatalf("refreshSnapshot failed: %v", err)
	}
	if snap.Resources.LoadedModels != 1 {
		t.Fatalf("LoadedModels = %d, want 1 (READY)", snap.Resources.LoadedModels)
	}
	if snap.Capabilities.ASR.Status != CapabilityAvailable {
		t.Fatalf("ASR capability = %s, want available", snap.Capabilities.ASR.Status)
	}
	if snap.Capabilities.TTS.Status != CapabilityLoading {
		t.Fatalf("TTS capability = %s, want loading", snap.Capabilities.TTS.Status)
	}

	// 验证 KeepModelsResident 开关与生成的 managed-serve.yaml 内容及真实 voxkite 校验
	if rt.GetKeepModelsResident() {
		t.Fatalf("expected GetKeepModelsResident = false initially")
	}
	updated, err := rt.SetKeepModelsResident(true)
	if err != nil {
		t.Fatalf("SetKeepModelsResident(true) failed: %v", err)
	}
	if !updated.KeepModelsResident || !rt.GetKeepModelsResident() {
		t.Fatalf("expected KeepModelsResident = true after SetKeepModelsResident(true)")
	}

	cfgPath, err := writeManagedServeConfig(dataDir, true, "")
	if err != nil {
		t.Fatalf("writeManagedServeConfig failed: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatalf("read managed-serve.yaml: %v", err)
	}
	content := string(raw)
	if !containsAll(content, "model_idle_timeout: 8760h", "idle_unload: 8760h") {
		t.Fatalf("unexpected managed-serve.yaml content:\n%s", content)
	}

	// 使用真实 voxkite doctor --config 验证生成的 YAML 能通过 Core 配置加载与校验（不因配置字段报错）
	voxkiteRoot, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatalf("resolve voxkite root: %v", err)
	}
	cmd := exec.Command("go", "run", "./cmd/voxkite", "doctor", "--config", cfgPath)
	cmd.Dir = voxkiteRoot
	out, cmdErr := cmd.CombinedOutput()
	// doctor 在无 native tag 时返回 exit code 3，但不应出现 config: 解析或校验错误
	if containsStr(string(out), "config:") {
		t.Fatalf("voxkite config validation failed (%v):\n%s", cmdErr, string(out))
	}
}

// --- D07 回归（审查 03/17/19）：资源映射、停机保护、驻留事务、限频推送 ---

type d07FakeServer struct {
	mu          sync.Mutex
	leases      int64
	mode        string // ok | timeout | missing | bad | unavailable
	memoryBytes int64
}

func (f *d07FakeServer) setLeases(v int64)      { f.mu.Lock(); f.leases = v; f.mu.Unlock() }
func (f *d07FakeServer) setMode(v string)       { f.mu.Lock(); f.mode = v; f.mu.Unlock() }
func (f *d07FakeServer) setMemoryBytes(v int64) { f.mu.Lock(); f.memoryBytes = v; f.mu.Unlock() }

func (f *d07FakeServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz", "/readyz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"sensevoice-int8","version":"v1","provider":"sherpa","task":"asr","verification":"verified"}]}`))
		case "/v1/models/sensevoice-int8/status":
			f.mu.Lock()
			mode := f.mode
			f.mu.Unlock()
			switch mode {
			case "session":
				_, _ = w.Write([]byte(`{"id":"sensevoice-int8","state":"READY","ref_count":1}`))
			case "unconfirmed":
				_, _ = w.Write([]byte(`{"id":"sensevoice-int8","state":"READY"}`))
			default:
				_, _ = w.Write([]byte(`{"id":"sensevoice-int8","state":"READY","ref_count":0}`))
			}
		case "/v1/system/resources":
			f.mu.Lock()
			mode, leases, mem := f.mode, f.leases, f.memoryBytes
			f.mu.Unlock()
			switch mode {
			case "timeout":
				time.Sleep(3 * time.Second)
				_, _ = w.Write([]byte(realSnakeCaseResourcesBody))
			case "incomplete":
				_, _ = w.Write([]byte(`{"audio_budget":{"used_bytes":30}}`))
			case "null-count":
				_, _ = w.Write([]byte(`{"audio_budget":{"active_leases":null}}`))
			case "missing":
				_, _ = w.Write([]byte(`{"metrics":[]}`))
			case "bad":
				_, _ = w.Write([]byte(`not-json`))
			case "unavailable":
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"code":"UNAVAILABLE","message":"missing budget"}}`))
			default:
				// 真实 snake_case 预算响应（对齐 resources_test.go）。
				_, _ = w.Write([]byte(fmt.Sprintf(`{"audio_budget":{"total_bytes":100,"used_bytes":30,"free_bytes":70,"by_category":{"ring":30},"uncapped_bytes":4,"global_bytes":5,"active_leases":%d,"rejected":3},"metrics":[{"name":"process_resident_memory_bytes","type":"gauge","labels":{},"value":%d}]}`, leases, mem)))
			}
		default:
			http.NotFound(w, r)
		}
	})
}

func d07SpawnFakeChild(t *testing.T) (int, chan struct{}, func()) {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("spawn fake child: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	cleanup := func() {
		if isProcessAlive(cmd.Process.Pid) {
			_ = terminateProcessGroup(cmd.Process.Pid, done, 2*time.Second)
		}
	}
	return cmd.Process.Pid, done, cleanup
}

func d07FakeRuntime(t *testing.T, fake *d07FakeServer, pid int, done chan struct{}, ownership Ownership) (*RuntimeService, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(fake.handler())
	t.Cleanup(srv.Close)
	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	port, err := allocateLoopbackPort()
	if err != nil {
		t.Fatalf("allocateLoopbackPort: %v", err)
	}
	tmp := t.TempDir()
	rt := NewRuntimeService(RuntimeConfig{
		DataDir:          filepath.Join(tmp, "data"),
		VoxkiteConfigDir: filepath.Join(tmp, "cfg"),
		ExternalPort:     port,
		StartupTimeout:   15 * time.Second,
	})
	rt.mu.Lock()
	rt.client = client
	rt.cmdDone = done
	rt.snapshot.Ownership = ownership
	rt.snapshot.PID = pid
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Endpoint = srv.URL
	rt.mu.Unlock()
	return rt, srv
}

func d07ErrorCode(t *testing.T, err error) string {
	t.Helper()
	if err == nil {
		return ""
	}
	var se *ServiceError
	if errors.As(err, &se) {
		return se.Code
	}
	return "UNKNOWN"
}

func TestOrdinaryStopRejectsOnLeasesTimeoutMissingAndBadBudget(t *testing.T) {
	cases := []struct {
		name     string
		mode     string
		leases   int64
		wantCode string
	}{
		{name: "session during silence", mode: "session", wantCode: "BUSY"},
		{name: "unconfirmed model refs", mode: "unconfirmed", wantCode: "UNAVAILABLE"},
		{name: "leases held", leases: 2, wantCode: "BUSY"},
		{name: "timeout", mode: "timeout", wantCode: "UNAVAILABLE"},
		{name: "incomplete", mode: "incomplete", wantCode: "UNAVAILABLE"},
		{name: "null count", mode: "null-count", wantCode: "UNAVAILABLE"},
		{name: "missing budget", mode: "missing", wantCode: "UNAVAILABLE"},
		{name: "bad response", mode: "bad", wantCode: "INTERNAL"},
		{name: "budget unavailable", mode: "unavailable", wantCode: "UNAVAILABLE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &d07FakeServer{mode: tc.mode, leases: tc.leases}
			pid, done, cleanup := d07SpawnFakeChild(t)
			defer cleanup()
			rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)

			_, err := rt.StopManaged()
			if err == nil {
				t.Fatalf("StopManaged(%s) expected refusal, got nil (child alive=%v)", tc.name, isProcessAlive(pid))
			}
			if code := d07ErrorCode(t, err); code != tc.wantCode {
				t.Fatalf("StopManaged(%s) error code = %s, want %s (err=%v)", tc.name, code, tc.wantCode, err)
			}
			if !isProcessAlive(pid) {
				t.Fatalf("StopManaged(%s) killed child despite refusal", tc.name)
			}
		})
	}
}

func TestOrdinaryStopSucceedsWhenIdleAndForceStillWorksWhenBusy(t *testing.T) {
	// 空闲时普通停止应成功。
	fake := &d07FakeServer{leases: 0}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)
	if _, err := rt.StopManaged(); err != nil {
		t.Fatalf("idle StopManaged: %v", err)
	}
	if isProcessAlive(pid) {
		t.Fatalf("idle StopManaged did not stop child")
	}

	// 有租约时显式 force 仍可停（force 语义不变）。
	fake2 := &d07FakeServer{leases: 2}
	pid2, done2, cleanup2 := d07SpawnFakeChild(t)
	defer cleanup2()
	rt2, _ := d07FakeRuntime(t, fake2, pid2, done2, OwnershipManaged)
	if _, err := rt2.ForceStopManaged(); err != nil {
		t.Fatalf("ForceStopManaged with leases: %v", err)
	}
	if isProcessAlive(pid2) {
		t.Fatalf("ForceStopManaged did not stop child")
	}
}

func TestRestartAndConfigRestartsRefuseWhenBusyOrUnknown(t *testing.T) {
	fake := &d07FakeServer{leases: 2}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)

	if _, err := rt.RestartManaged(); err == nil || d07ErrorCode(t, err) != "BUSY" {
		t.Fatalf("RestartManaged with leases err=%v, want BUSY", err)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("RestartManaged killed child despite BUSY")
	}
	if _, err := rt.SetServicePort(0); err == nil {
		t.Fatalf("SetServicePort with leases expected refusal")
	}
	if !isProcessAlive(pid) {
		t.Fatalf("SetServicePort killed child despite refusal")
	}
	if _, err := rt.SetModelCacheDir(t.TempDir()); err == nil {
		t.Fatalf("SetModelCacheDir with leases expected refusal")
	}
	if !isProcessAlive(pid) {
		t.Fatalf("SetModelCacheDir killed child despite refusal")
	}
	// 探测失败时同样拒绝重启（unknown 不放行）。
	fake.setLeases(0)
	fake.setMode("missing")
	if _, err := rt.RestartManaged(); err == nil {
		t.Fatalf("RestartManaged with missing budget expected refusal")
	}
	if !isProcessAlive(pid) {
		t.Fatalf("RestartManaged killed child despite unknown budget")
	}
}

func TestExternalServiceNeverKilledEvenByForce(t *testing.T) {
	fake := &d07FakeServer{leases: 0}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipExternal)

	if _, err := rt.StopManaged(); err == nil || d07ErrorCode(t, err) != "FORBIDDEN" {
		t.Fatalf("external StopManaged err=%v, want FORBIDDEN", err)
	}
	if _, err := rt.ForceStopManaged(); err == nil || d07ErrorCode(t, err) != "FORBIDDEN" {
		t.Fatalf("external ForceStopManaged err=%v, want FORBIDDEN", err)
	}
	if _, err := rt.RestartManaged(); err == nil || d07ErrorCode(t, err) != "FORBIDDEN" {
		t.Fatalf("external RestartManaged err=%v, want FORBIDDEN", err)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("external fake child was killed")
	}
}

func TestSetKeepModelsResidentBusyThenRetryWithRealDaemon(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	fake := &d07FakeServer{leases: 2}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)
	// Register before assertions so a failed restart check cannot orphan a test daemon.
	defer func() {
		rt.ShutdownUI(false)
		if snap := rt.currentSnapshot(); snap.PID > 0 && snap.PID != pid && snap.Ownership == OwnershipManaged {
			if _, err := rt.ForceStopManaged(); err != nil {
				t.Errorf("cleanup test daemon: %v", err)
			}
		}
	}()
	rt.mu.Lock()
	rt.cfg.VoxkiteBinary = bin
	rt.cfg.WorkerBinary = workerBin
	rt.cfg.CatalogPath = catalogPath
	rt.cfg.ModelCacheDir = filepath.Join(t.TempDir(), "model-cache")
	rt.cfg.KeepModelsResident = false
	rt.snapshot.KeepModelsResident = false
	rt.mu.Unlock()

	// BUSY：不得谎报生效，不得杀进程，同值之后可重试。
	if _, err := rt.SetKeepModelsResident(true); err == nil || d07ErrorCode(t, err) != "BUSY" {
		t.Fatalf("SetKeepModelsResident(true) with leases err=%v, want BUSY", err)
	}
	if rt.GetKeepModelsResident() || rt.currentSnapshot().KeepModelsResident {
		t.Fatalf("SetKeepModelsResident BUSY谎报生效: cfg=%v snapshot=%v", rt.GetKeepModelsResident(), rt.currentSnapshot().KeepModelsResident)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("SetKeepModelsResident BUSY killed child")
	}

	// 租约释放后以同值重试：必须真正重启并生效。
	fake.setLeases(0)
	snap, err := rt.SetKeepModelsResident(true)
	if err != nil {
		t.Fatalf("SetKeepModelsResident retry after BUSY: %v", err)
	}
	if !snap.KeepModelsResident || !rt.GetKeepModelsResident() {
		t.Fatalf("retry did not apply KeepModelsResident: snap=%v cfg=%v", snap.KeepModelsResident, rt.GetKeepModelsResident())
	}
	if snap.ManagedIdleTimeout != "8760h" {
		t.Fatalf("managed idle timeout = %q", snap.ManagedIdleTimeout)
	}
	if isProcessAlive(pid) {
		t.Fatalf("retry did not stop fake child (restart skipped?)")
	}
	if snap.Ownership != OwnershipManaged || snap.PID <= 0 || snap.PID == pid {
		t.Fatalf("retry did not start real managed daemon: %+v", snap)
	}

	raw, readErr := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
	if readErr != nil {
		t.Fatalf("read managed-serve.yaml: %v", readErr)
	}
	if !containsAll(string(raw), "model_idle_timeout: 8760h") {
		t.Fatalf("real daemon config not applied:\n%s", raw)
	}
}

func TestRefreshSnapshotNotifiesOnMemoryChangeThrottled(t *testing.T) {
	const mb = 1024 * 1024
	fake := &d07FakeServer{memoryBytes: 100 * mb}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)
	rt.mu.Lock()
	rt.snapshot.PID = 0 // 防止 RSS 回退覆盖假服务端指标
	rt.mu.Unlock()

	var mu sync.Mutex
	count := 0
	var lastMemory int64 = -1
	nestedEnabled := false
	nestedDone := false
	var rtRef *RuntimeService
	rtRef = rt
	rt.SetStatusCallback(func(s RuntimeSnapshot) {
		mu.Lock()
		count++
		if s.Resources.MemoryBytes != nil {
			lastMemory = *s.Resources.MemoryBytes
		}
		doNested := nestedEnabled && !nestedDone
		if doNested {
			nestedDone = true
		}
		mu.Unlock()
		if doNested && rtRef != nil {
			_ = rtRef.Snapshot() // 回调内回拉快照不得形成通知循环
		}
	})

	notifyCount := func() int { mu.Lock(); defer mu.Unlock(); return count }
	notifyMemory := func() int64 { mu.Lock(); defer mu.Unlock(); return lastMemory }

	snap, err := rt.refreshSnapshot(context.Background())
	if err != nil {
		t.Fatalf("refreshSnapshot #1: %v", err)
	}
	if snap.Resources.MemoryBytes == nil || *snap.Resources.MemoryBytes != 100*mb {
		t.Fatalf("refresh #1 memory = %v, want %d", snap.Resources.MemoryBytes, 100*mb)
	}
	if notifyCount() != 1 {
		t.Fatalf("after first refresh notifyCount=%d, want 1", notifyCount())
	}

	// 仅内存变化：快照立即更新，但推送限频（窗口内不重复推送）。
	fake.setMemoryBytes(200 * mb)
	snap, err = rt.refreshSnapshot(context.Background())
	if err != nil {
		t.Fatalf("refreshSnapshot #2: %v", err)
	}
	if snap.Resources.MemoryBytes == nil || *snap.Resources.MemoryBytes != 200*mb {
		t.Fatalf("refresh #2 memory = %v, want %d", snap.Resources.MemoryBytes, 200*mb)
	}
	if notifyCount() != 1 {
		t.Fatalf("throttled refresh notifyCount=%d, want 1", notifyCount())
	}

	// 超出限频窗口且真实指标再变化：应推送一次（含回调内回拉不循环）。
	time.Sleep(1100 * time.Millisecond)
	mu.Lock()
	nestedEnabled = true
	mu.Unlock()
	fake.setMemoryBytes(300 * mb)
	if _, err := rt.refreshSnapshot(context.Background()); err != nil {
		t.Fatalf("refreshSnapshot #3: %v", err)
	}
	if notifyCount() != 2 {
		t.Fatalf("after window refresh notifyCount=%d, want 2", notifyCount())
	}
	if notifyMemory() != 300*mb {
		t.Fatalf("last notified memory=%d, want %d", notifyMemory(), 300*mb)
	}
	mu.Lock()
	nd := nestedDone
	mu.Unlock()
	if !nd {
		t.Fatalf("nested Snapshot() in callback was not exercised")
	}

	// 无真实变化重复刷新不得再推送（仅 CollectedAt 变化不触发）。
	if _, err := rt.refreshSnapshot(context.Background()); err != nil {
		t.Fatalf("refreshSnapshot #4: %v", err)
	}
	if notifyCount() != 2 {
		t.Fatalf("unchanged refresh notifyCount=%d, want 2", notifyCount())
	}
}

// --- D09 回归（审查 17）：性能设置须真实写入 Core 资源参数，常驻优先，profile 不得假生效 ---

func TestManagedIdleTimeoutsMapping(t *testing.T) {
	cases := []struct {
		name          string
		idleEnabled   bool
		idleSeconds   int
		keepResident  bool
		wantModelIdle string
		wantLLMIdle   string
	}{
		{name: "enabled 120s applies to both", idleEnabled: true, idleSeconds: 120, wantModelIdle: "120s", wantLLMIdle: "120s"},
		{name: "enabled 300s applies to both", idleEnabled: true, idleSeconds: 300, wantModelIdle: "300s", wantLLMIdle: "300s"},
		{name: "disabled means effectively resident", idleEnabled: false, idleSeconds: 120, wantModelIdle: "8760h", wantLLMIdle: "8760h"},
		{name: "keep resident overrides idle seconds", idleEnabled: true, idleSeconds: 120, keepResident: true, wantModelIdle: "8760h", wantLLMIdle: "8760h"},
		{name: "keep resident overrides disabled too", idleEnabled: false, idleSeconds: 0, keepResident: true, wantModelIdle: "8760h", wantLLMIdle: "8760h"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			modelIdle, llmIdle := managedIdleTimeouts(tc.idleEnabled, tc.idleSeconds, tc.keepResident)
			if modelIdle != tc.wantModelIdle || llmIdle != tc.wantLLMIdle {
				t.Fatalf("managedIdleTimeouts = (%q, %q), want (%q, %q)", modelIdle, llmIdle, tc.wantModelIdle, tc.wantLLMIdle)
			}
		})
	}
}

func TestApplyPerformanceBusyRollbackThenRetryWithRealDaemon(t *testing.T) {
	bin, workerBin, catalogPath := buildRealVoxkiteBinary(t)
	fake := &d07FakeServer{leases: 2}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)
	rt.mu.Lock()
	rt.cfg.VoxkiteBinary = bin
	rt.cfg.WorkerBinary = workerBin
	rt.cfg.CatalogPath = catalogPath
	rt.cfg.ModelCacheDir = filepath.Join(t.TempDir(), "model-cache")
	rt.cfg.PerformanceProfile = "balanced"
	rt.cfg.IdleUnloadEnabled = boolPtrForTest(true)
	rt.cfg.IdleUnloadSeconds = 300
	rt.snapshot.KeepModelsResident = false
	rt.mu.Unlock()

	if _, err := rt.ApplyPerformancePreferences("eco", true, 120, false); err == nil || d07ErrorCode(t, err) != "BUSY" {
		t.Fatalf("ApplyPerformancePreferences with leases err=%v, want BUSY", err)
	}
	rt.mu.RLock()
	gotProfile, gotEnabled, gotSeconds := rt.cfg.PerformanceProfile, boolValueForTest(rt.cfg.IdleUnloadEnabled), rt.cfg.IdleUnloadSeconds
	rt.mu.RUnlock()
	if gotProfile != "balanced" || !gotEnabled || gotSeconds != 300 {
		t.Fatalf("BUSY谎报生效: profile=%q enabled=%v seconds=%d", gotProfile, gotEnabled, gotSeconds)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("ApplyPerformancePreferences BUSY killed child")
	}

	// 租约释放后同值重试：必须真正重启受管服务并把秒数写入 Core 配置。
	fake.setLeases(0)
	snap, err := rt.ApplyPerformancePreferences("eco", true, 120, false)
	if err != nil {
		t.Fatalf("ApplyPerformancePreferences retry after BUSY: %v", err)
	}
	if snap.ManagedIdleTimeout != "120s" {
		t.Fatalf("managed idle timeout = %q", snap.ManagedIdleTimeout)
	}
	if isProcessAlive(pid) {
		t.Fatalf("retry did not stop fake child (restart skipped?)")
	}
	if snap.Ownership != OwnershipManaged || snap.PID <= 0 || snap.PID == pid {
		t.Fatalf("retry did not start real managed daemon: %+v", snap)
	}
	defer func() { _, _ = rt.StopManaged() }()
	raw, readErr := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
	if readErr != nil {
		t.Fatalf("read managed-serve.yaml: %v", readErr)
	}
	if !containsAll(string(raw), "model_idle_timeout: 120s", "idle_unload: 120s") {
		t.Fatalf("idle seconds not applied to Core config:\n%s", raw)
	}
	// Core 不支持按 profile 自动调整：不得写入 profile 冒充生效。
	if containsStr(string(raw), "profile: eco") || containsStr(string(raw), "profile: balanced") {
		t.Fatalf("unsupported profile must not be written as applied:\n%s", raw)
	}
	rt.mu.RLock()
	gotProfile, gotSeconds = rt.cfg.PerformanceProfile, rt.cfg.IdleUnloadSeconds
	rt.mu.RUnlock()
	if gotProfile != "eco" || gotSeconds != 120 {
		t.Fatalf("applied performance mismatch: profile=%q seconds=%d", gotProfile, gotSeconds)
	}
}

func TestApplyPerformanceExternalKeepsEffectiveAndChildAlive(t *testing.T) {
	fake := &d07FakeServer{leases: 0}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipExternal)
	rt.mu.Lock()
	rt.cfg.PerformanceProfile = "balanced"
	rt.cfg.IdleUnloadEnabled = boolPtrForTest(true)
	rt.cfg.IdleUnloadSeconds = 300
	rt.mu.Unlock()

	snap, err := rt.ApplyPerformancePreferences("eco", true, 120, false)
	if err != nil {
		t.Fatalf("ApplyPerformancePreferences external: %v", err)
	}
	if snap.KeepModelsResident {
		t.Fatalf("external snapshot must not claim resident applied")
	}
	rt.mu.RLock()
	gotSeconds := rt.cfg.IdleUnloadSeconds
	rt.mu.RUnlock()
	if snap.ManagedIdleTimeout != "" || rt.pendingPerformance == nil || rt.pendingPerformance.seconds != 120 {
		t.Fatalf("外部配置不得冒充已生效或丢失待应用值")
	}
	if gotSeconds != 300 {
		t.Fatalf("external effective idle seconds changed to %d, want unchanged 300 (pending)", gotSeconds)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("external child was killed by performance apply")
	}
}

func TestApplyPerformanceValidationRejectsBadValues(t *testing.T) {
	fake := &d07FakeServer{leases: 0}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)

	if _, err := rt.ApplyPerformancePreferences("turbo", true, 120, false); err == nil || d07ErrorCode(t, err) != "INVALID_ARGUMENT" {
		t.Fatalf("unsupported profile err=%v, want INVALID_ARGUMENT", err)
	}
	if _, err := rt.ApplyPerformancePreferences("eco", true, 0, false); err == nil || d07ErrorCode(t, err) != "INVALID_ARGUMENT" {
		t.Fatalf("enabled with zero seconds err=%v, want INVALID_ARGUMENT", err)
	}
	if _, err := rt.ApplyPerformancePreferences("eco", true, -5, false); err == nil || d07ErrorCode(t, err) != "INVALID_ARGUMENT" {
		t.Fatalf("negative seconds err=%v, want INVALID_ARGUMENT", err)
	}
	if !isProcessAlive(pid) {
		t.Fatalf("validation failure killed child")
	}
}

func boolPtrForTest(v bool) *bool { return &v }

func boolValueForTest(p *bool) bool {
	if p == nil {
		return false
	}
	return *p
}

// buildFakeDaemonForProtectionTests 编译一个极简可控假守护进程，不依赖 Core 分支的 protection 字段校验。
func buildFakeDaemonForProtectionTests(t *testing.T) string {
	t.Helper()
	srcDir := t.TempDir()
	binPath := filepath.Join(srcDir, "fake-voxkite")
	src := `package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
)

func main() {
	if len(os.Args) < 2 || os.Args[1] != "serve" {
		os.Exit(2)
	}
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	host := fs.String("host", "127.0.0.1", "")
	port := fs.Int("port", 0, "")
	tokenFile := fs.String("token-file", "", "")
	cfgFile := fs.String("config", "", "")
	_ = fs.String("runtime", "", "")
	_ = fs.String("worker-path", "", "")
	_ = fs.String("model-cache", "", "")
	_ = fs.String("catalog", "", "")
	if err := fs.Parse(os.Args[2:]); err != nil {
		os.Exit(2)
	}

	if os.Getenv("FAKE_REJECT_PROTECTION_OFF") == "1" && *cfgFile != "" {
		raw, err := os.ReadFile(*cfgFile)
		if err != nil || strings.Contains(string(raw), "protection: \"off\"") {
			os.Exit(1)
		}
	}

	if os.Getenv("FAKE_FAIL_START") == "1" {
		os.Exit(1)
	}
	if failMarker := os.Getenv("FAKE_FAIL_ON_MARKER"); failMarker != "" {
		if _, err := os.Stat(failMarker); err == nil {
			os.Exit(1)
		}
	}
	if countFile := os.Getenv("FAKE_START_LOG"); countFile != "" {
		f, err := os.OpenFile(countFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			os.Exit(1)
		}
		if _, err := fmt.Fprintf(f, "%s\n", *cfgFile); err != nil {
			_ = f.Close()
			os.Exit(1)
		}
		if err := f.Close(); err != nil {
			os.Exit(1)
		}
	}

	if err := os.MkdirAll(filepath.Dir(*tokenFile), 0o700); err != nil {
		os.Exit(1)
	}
	tokBytes, err := json.Marshal(map[string]string{
		"inference": "inf-tok",
		"admin":     "adm-tok",
	})
	if err != nil {
		os.Exit(1)
	}
	if err := os.WriteFile(*tokenFile, tokBytes, 0o600); err != nil {
		os.Exit(1)
	}

	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", *host, *port))
	if err != nil {
		os.Exit(1)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{\"status\":\"ok\"}"))
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{\"status\":\"ok\"}"))
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{\"models\":[]}"))
	})
	mux.HandleFunc("/v1/system/resources", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("{\"audio_budget\":{\"total_bytes\":100,\"used_bytes\":0,\"free_bytes\":100,\"active_leases\":0}}"))
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGTERM, syscall.SIGINT)
	<-sigCh
	_ = srv.Close()
}
`
	if err := os.WriteFile(filepath.Join(srcDir, "go.mod"), []byte("module fake\n\ngo 1.21\n"), 0o600); err != nil {
		t.Fatalf("write fake daemon go.mod: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "main.go"), []byte(src), 0o600); err != nil {
		t.Fatalf("write fake daemon src: %v", err)
	}
	cmd := exec.Command("go", "build", "-o", binPath, ".")
	cmd.Dir = srcDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake daemon failed: %v\n%s", err, string(out))
	}
	return binPath
}

func TestWriteManagedServeConfigRewriteProtection(t *testing.T) {
	dataDir := t.TempDir()

	// strict 或空值时可省略 protection 键（兼容未支持该键的 Core）
	for _, prot := range []string{"", "strict"} {
		path, err := writeManagedServeConfigWithProtection(dataDir, "300s", "300s", "", false, false, "", prot)
		if err != nil {
			t.Fatalf("writeManagedServeConfigWithProtection(%q) failed: %v", prot, err)
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read yaml: %v", err)
		}
		if containsStr(string(raw), "protection:") {
			t.Fatalf("strict/empty protection must be omitted for compat, got:\n%s", raw)
		}
	}

	// balanced 时必须显式写入 text.cleanup.protection: balanced
	path, err := writeManagedServeConfigWithProtection(dataDir, "300s", "300s", "", false, false, "", "balanced")
	if err != nil {
		t.Fatalf("writeManagedServeConfigWithProtection(balanced) failed: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read yaml: %v", err)
	}
	if !containsAll(string(raw), "text:\n  cleanup:", "    protection: balanced") {
		t.Fatalf("balanced protection missing in managed-serve.yaml:\n%s", raw)
	}
}

func TestApplyRewriteProtectionLifecycleTransactions(t *testing.T) {
	fakeBin := buildFakeDaemonForProtectionTests(t)

	t.Run("stopped service does not force start and applies on next start", func(t *testing.T) {
		tmp := t.TempDir()
		mgr, err := preferences.NewManager(filepath.Join(tmp, "prefs"))
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		prefSvc := NewPreferenceService(mgr, nil)
		port, _ := allocateLoopbackPort()
		rt := NewRuntimeService(RuntimeConfig{
			DataDir:          filepath.Join(tmp, "data"),
			VoxkiteConfigDir: filepath.Join(tmp, "cfg"),
			VoxkiteBinary:    fakeBin,
			ExternalPort:     port,
			StartupTimeout:   10 * time.Second,
		})
		rt.SetPreferenceService(prefSvc)
		prefSvc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
			_, err := rt.ApplyPerformancePreferences(profile, idleEnabled, idleSeconds, keepResident)
			return err
		})

		p, _ := prefSvc.GetPreferences()
		p.TextProcessing.RewriteProtection = "balanced"
		if _, err := prefSvc.SavePreferences(p); err != nil {
			t.Fatalf("SavePreferences(balanced) when stopped: %v", err)
		}
		if snap := rt.Snapshot(); snap.Ownership != OwnershipNone || snap.PID != 0 {
			t.Fatalf("stopped service must not force start: %+v", snap)
		}

		snap, err := rt.StartManaged(false)
		if err != nil {
			t.Fatalf("StartManaged: %v", err)
		}
		defer func() { _, _ = rt.StopManaged() }()
		if snap.Ownership != OwnershipManaged || snap.PID <= 0 {
			t.Fatalf("unexpected snap after StartManaged: %+v", snap)
		}
		raw, err := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
		if err != nil {
			t.Fatalf("read managed-serve.yaml: %v", err)
		}
		if !containsStr(string(raw), "    protection: balanced") {
			t.Fatalf("next start did not apply balanced protection:\n%s", raw)
		}
	})

	t.Run("default mode change does not restart; strategy and model together restart once", func(t *testing.T) {
		tmp := t.TempDir()
		startLog := filepath.Join(tmp, "starts.log")
		t.Setenv("FAKE_START_LOG", startLog)

		mgr, err := preferences.NewManager(filepath.Join(tmp, "prefs"))
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		prefSvc := NewPreferenceService(mgr, nil)
		port, _ := allocateLoopbackPort()
		rt := NewRuntimeService(RuntimeConfig{
			DataDir:          filepath.Join(tmp, "data"),
			VoxkiteConfigDir: filepath.Join(tmp, "cfg"),
			VoxkiteBinary:    fakeBin,
			ExternalPort:     port,
			StartupTimeout:   10 * time.Second,
		})
		rt.SetPreferenceService(prefSvc)
		prefSvc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
			_, err := rt.ApplyPerformancePreferences(profile, idleEnabled, idleSeconds, keepResident)
			return err
		})

		snap1, err := rt.StartManaged(false)
		if err != nil {
			t.Fatalf("StartManaged: %v", err)
		}
		defer func() { _, _ = rt.StopManaged() }()

		// 仅改 DefaultMode：不重启
		p, _ := prefSvc.GetPreferences()
		p.TextProcessing.DefaultMode = "smart"
		if _, err := prefSvc.SavePreferences(p); err != nil {
			t.Fatalf("SavePreferences(DefaultMode=smart): %v", err)
		}
		if snap := rt.Snapshot(); snap.PID != snap1.PID {
			t.Fatalf("DefaultMode change must not restart daemon: pid %d -> %d", snap1.PID, snap.PID)
		}

		// 同时改策略与模型：只重启一次
		p, _ = prefSvc.GetPreferences()
		p.TextProcessing.RewriteProtection = "balanced"
		p.Audio.LLMModel = "qwen3.5-0.8b-q4-k-m"
		if _, err := prefSvc.SavePreferences(p); err != nil {
			t.Fatalf("SavePreferences(strategy+model): %v", err)
		}
		snap2 := rt.Snapshot()
		if snap2.PID == snap1.PID || snap2.PID <= 0 {
			t.Fatalf("expected single restart with new PID, got old=%d new=%d", snap1.PID, snap2.PID)
		}
		logBytes, err := os.ReadFile(startLog)
		if err != nil {
			t.Fatalf("read start log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(logBytes)), "\n")
		if len(lines) != 2 {
			t.Fatalf("expected exactly 2 starts (initial + 1 combined restart), got %d:\n%s", len(lines), string(logBytes))
		}
		raw, err := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
		if err != nil {
			t.Fatalf("read managed-serve.yaml: %v", err)
		}
		if !containsAll(string(raw), "model: qwen3.5-0.8b-q4-k-m", "    protection: balanced") {
			t.Fatalf("combined restart did not write both model and protection:\n%s", raw)
		}
		st, err := readManagedState(rt.cfg.DataDir)
		if err != nil {
			t.Fatalf("readManagedState: %v", err)
		}
		if st.RewriteProtection != "balanced" {
			t.Fatalf("ManagedRuntimeState.RewriteProtection = %q, want balanced", st.RewriteProtection)
		}
	})

	t.Run("managed busy rejects and start failure rolls back", func(t *testing.T) {
		fake := &d07FakeServer{leases: 1}
		pid, done, cleanup := d07SpawnFakeChild(t)
		defer cleanup()
		rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)
		rt.mu.Lock()
		rt.cfg.VoxkiteBinary = fakeBin
		rt.mu.Unlock()

		mgr, err := preferences.NewManager(filepath.Join(t.TempDir(), "prefs"))
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		prefSvc := NewPreferenceService(mgr, nil)
		rt.SetPreferenceService(prefSvc)
		prefSvc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
			_, err := rt.ApplyPerformancePreferences(profile, idleEnabled, idleSeconds, keepResident)
			return err
		})

		// BUSY 拒绝，不杀原进程且偏好回滚
		p, _ := prefSvc.GetPreferences()
		p.TextProcessing.RewriteProtection = "balanced"
		if _, err := prefSvc.SavePreferences(p); err == nil || d07ErrorCode(t, err) != "BUSY" {
			t.Fatalf("expected BUSY, got %v", err)
		}
		if !isProcessAlive(pid) {
			t.Fatalf("BUSY killed managed child")
		}
		if got := mgr.GetPreferences().TextProcessing.RewriteProtection; got != "strict" {
			t.Fatalf("BUSY did not roll back preference: %q", got)
		}

		// 租约清零，但新启动失败：回滚策略并尝试恢复原服务
		fake.setLeases(0)
		failMarker := filepath.Join(t.TempDir(), "fail-start")
		if err := os.WriteFile(failMarker, []byte("1"), 0o600); err != nil {
			t.Fatalf("write fail marker: %v", err)
		}
		t.Setenv("FAKE_FAIL_ON_MARKER", failMarker)
		go func() {
			time.Sleep(150 * time.Millisecond)
			_ = os.Remove(failMarker)
		}()
		if _, err := prefSvc.SavePreferences(p); err == nil {
			t.Fatalf("expected SavePreferences failure when new daemon fails to start")
		}
		defer func() { _, _ = rt.StopManaged() }()
		if got := mgr.GetPreferences().TextProcessing.RewriteProtection; got != "strict" {
			t.Fatalf("start failure did not roll back preference: %q", got)
		}
		rt.mu.RLock()
		gotProt := rt.rewriteProtection
		rt.mu.RUnlock()
		if gotProt != "strict" {
			t.Fatalf("start failure did not roll back runtime rewriteProtection: %q", gotProt)
		}
	})

	t.Run("external service records pending without restart and applies on next managed start", func(t *testing.T) {
		fake := &d07FakeServer{leases: 0}
		pid, done, cleanup := d07SpawnFakeChild(t)
		defer cleanup()
		rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipExternal)
		rt.mu.Lock()
		rt.cfg.VoxkiteBinary = fakeBin
		rt.mu.Unlock()

		mgr, err := preferences.NewManager(filepath.Join(t.TempDir(), "prefs"))
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		prefSvc := NewPreferenceService(mgr, nil)
		rt.SetPreferenceService(prefSvc)
		prefSvc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
			_, err := rt.ApplyPerformancePreferences(profile, idleEnabled, idleSeconds, keepResident)
			return err
		})

		p, _ := prefSvc.GetPreferences()
		p.TextProcessing.RewriteProtection = "balanced"
		if _, err := prefSvc.SavePreferences(p); err != nil {
			t.Fatalf("SavePreferences(external): %v", err)
		}
		if !isProcessAlive(pid) {
			t.Fatalf("external process must not be killed")
		}
		if rt.pendingPerformance == nil || rt.pendingPerformance.rewriteProtection != "balanced" {
			t.Fatalf("pendingPerformance missing balanced rewriteProtection: %+v", rt.pendingPerformance)
		}

		// 模拟外部服务退出，转入受管启动时应消费 pendingPerformance
		rt.mu.Lock()
		rt.snapshot.Ownership = OwnershipNone
		rt.snapshot.PID = 0
		rt.client = nil
		rt.mu.Unlock()

		snap, err := rt.StartManaged(false)
		if err != nil {
			t.Fatalf("StartManaged after external: %v", err)
		}
		defer func() { _, _ = rt.StopManaged() }()
		if snap.Ownership != OwnershipManaged {
			t.Fatalf("expected OwnershipManaged, got %v", snap.Ownership)
		}
		raw, err := os.ReadFile(filepath.Join(rt.cfg.DataDir, "managed-serve.yaml"))
		if err != nil {
			t.Fatalf("read managed-serve.yaml: %v", err)
		}
		if !containsStr(string(raw), "    protection: balanced") {
			t.Fatalf("pending balanced protection not applied on next managed start:\n%s", raw)
		}
	})
}
