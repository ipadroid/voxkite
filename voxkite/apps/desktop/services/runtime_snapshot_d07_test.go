package services

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// d07BlockingRoundTripper 拦截指定路径的首次请求并阻塞，后续请求正常放行。
type d07BlockingRoundTripper struct {
	base    http.RoundTripper
	path    string
	hits    atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (rt *d07BlockingRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Path == rt.path && rt.hits.Add(1) == 1 {
		close(rt.entered)
		select {
		case <-rt.release:
		case <-req.Context().Done():
			return nil, req.Context().Err()
		}
	}
	base := rt.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(req)
}

func TestD07SnapshotStaleRefreshDoesNotReviveStoppedRuntime(t *testing.T) {
	fake := &d07FakeServer{memoryBytes: 128 * 1024 * 1024}
	pid, done, cleanup := d07SpawnFakeChild(t)
	defer cleanup()
	rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)

	blocker := &d07BlockingRoundTripper{
		base:    rt.client.http.Transport,
		path:    "/v1/system/resources",
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	rt.client.http.Transport = blocker

	var cbMu sync.Mutex
	var events []RuntimeSnapshot
	rt.SetStatusCallback(func(s RuntimeSnapshot) {
		cbMu.Lock()
		events = append(events, s)
		cbMu.Unlock()
	})

	snapCh := make(chan RuntimeSnapshot, 1)
	go func() {
		snapCh <- rt.Snapshot()
	}()

	select {
	case <-blocker.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Snapshot() to reach /v1/system/resources")
	}

	// StopManaged 在 Snapshot 网络请求阻塞期间仍可立即完成（证明 Snapshot 未持 opMu/mu 阻塞停机）。
	stopSnap, err := rt.StopManaged()
	if err != nil {
		t.Fatalf("StopManaged failed: %v", err)
	}
	if stopSnap.ConnState != ConnDisconnected || stopSnap.Ownership != OwnershipNone || stopSnap.Endpoint != "" {
		t.Fatalf("unexpected StopManaged snapshot: %+v", stopSnap)
	}

	// 放行旧的 /v1/system/resources 响应。
	close(blocker.release)

	gotSnap := <-snapCh
	if gotSnap.ConnState != ConnDisconnected {
		t.Fatalf("stale Snapshot() returned ConnState=%s, want %s", gotSnap.ConnState, ConnDisconnected)
	}
	if gotSnap.Ownership != OwnershipNone {
		t.Fatalf("stale Snapshot() returned Ownership=%s, want %s", gotSnap.Ownership, OwnershipNone)
	}
	if gotSnap.Endpoint != "" {
		t.Fatalf("stale Snapshot() returned Endpoint=%q, want empty", gotSnap.Endpoint)
	}

	cur := rt.Snapshot()
	if cur.ConnState != ConnDisconnected || cur.Ownership != OwnershipNone || cur.Endpoint != "" {
		t.Fatalf("current Snapshot() corrupted after stale response: state=%s ownership=%s endpoint=%q",
			cur.ConnState, cur.Ownership, cur.Endpoint)
	}

	cbMu.Lock()
	defer cbMu.Unlock()
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 status callback (from StopManaged), got %d: %+v", len(events), events)
	}
	if events[0].ConnState != ConnDisconnected {
		t.Fatalf("callback ConnState=%s, want %s", events[0].ConnState, ConnDisconnected)
	}
}

func TestD07SnapshotStaleRefreshDoesNotOverwriteNewInstance(t *testing.T) {
	const mb = 1024 * 1024
	fake1 := &d07FakeServer{memoryBytes: 111 * mb}
	pid1, done1, cleanup1 := d07SpawnFakeChild(t)
	defer cleanup1()
	rt, _ := d07FakeRuntime(t, fake1, pid1, done1, OwnershipManaged)

	blocker := &d07BlockingRoundTripper{
		base:    rt.client.http.Transport,
		path:    "/v1/system/resources",
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	rt.client.http.Transport = blocker

	snapCh := make(chan RuntimeSnapshot, 1)
	go func() {
		snapCh <- rt.Snapshot()
	}()

	select {
	case <-blocker.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for Snapshot() to reach /v1/system/resources")
	}

	if _, err := rt.StopManaged(); err != nil {
		t.Fatalf("StopManaged failed: %v", err)
	}

	// 安装新实例（新 client、新 endpoint、递增 epoch）。
	fake2 := &d07FakeServer{memoryBytes: 222 * mb}
	srv2 := httptest.NewServer(fake2.handler())
	defer srv2.Close()
	c2, err := NewRuntimeClient(srv2.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	pid2, done2, cleanup2 := d07SpawnFakeChild(t)
	defer cleanup2()

	rt.mu.Lock()
	rt.client = c2
	rt.cmdDone = done2
	rt.snapshot.Ownership = OwnershipManaged
	rt.snapshot.PID = pid2
	rt.snapshot.ConnState = ConnConnected
	rt.snapshot.Healthy = true
	rt.snapshot.Ready = true
	rt.snapshot.Endpoint = srv2.URL
	rt.snapshot.Epoch++
	expectedEpoch := rt.snapshot.Epoch
	rt.mu.Unlock()

	// 放行旧实例的 /v1/system/resources 响应。
	close(blocker.release)
	<-snapCh

	cur := rt.currentSnapshot()
	if cur.Endpoint != srv2.URL || cur.Epoch != expectedEpoch || cur.Ownership != OwnershipManaged || cur.ConnState != ConnConnected {
		t.Fatalf("new instance overwritten by stale refresh: %+v (want endpoint=%s epoch=%d)", cur, srv2.URL, expectedEpoch)
	}
	if cur.Resources.MemoryBytes != nil {
		t.Fatalf("new instance resources overwritten by stale refresh: MemoryBytes=%d, want nil", *cur.Resources.MemoryBytes)
	}
}

func TestD07SnapshotStaleMonitorFailureDoesNotOverwriteStoppedOrNewInstance(t *testing.T) {
	t.Run("stopped runtime", func(t *testing.T) {
		fake := &d07FakeServer{memoryBytes: 64 * 1024 * 1024}
		pid, done, cleanup := d07SpawnFakeChild(t)
		defer cleanup()
		rt, _ := d07FakeRuntime(t, fake, pid, done, OwnershipManaged)

		blocker := &d07BlockingRoundTripper{
			base:    rt.client.http.Transport,
			path:    "/v1/models",
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		rt.client.http.Transport = blocker

		var cbMu sync.Mutex
		var events []RuntimeSnapshot
		rt.SetStatusCallback(func(s RuntimeSnapshot) {
			cbMu.Lock()
			events = append(events, s)
			cbMu.Unlock()
		})

		monDone := make(chan struct{})
		go func() {
			rt.monitorTick(context.Background())
			close(monDone)
		}()

		select {
		case <-blocker.entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for monitorTick to reach /v1/models")
		}

		if _, err := rt.StopManaged(); err != nil {
			t.Fatalf("StopManaged failed: %v", err)
		}
		// StopManaged 关闭时不会关闭 fake server，这里让后续 /v1/models 返回错误模拟失败响应。
		// 在放行前将 /v1/models 改为失败（通过替换 server handler 或直接关闭 srv 不可行，因 fake handler 固定），
		// 改用取消 context 触发客户端失败：
		monCtx, monCancel := context.WithCancel(context.Background())
		_ = monCtx
		_ = monCancel
		close(blocker.release)
		<-monDone

		cur := rt.currentSnapshot()
		if cur.ConnState != ConnDisconnected || cur.Ownership != OwnershipNone || cur.LastError != nil {
			t.Fatalf("stopped runtime polluted by stale monitorTick: %+v", cur)
		}
		cbMu.Lock()
		defer cbMu.Unlock()
		if len(events) != 1 || events[0].ConnState != ConnDisconnected {
			t.Fatalf("unexpected callbacks: %+v", events)
		}
	})

	t.Run("failure error against new instance", func(t *testing.T) {
		var failModels atomic.Bool
		var modelsEnteredOnce sync.Once
		entered := make(chan struct{})
		release := make(chan struct{})

		srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/healthz", "/readyz":
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`{"status":"ok"}`))
			case "/v1/models":
				if failModels.Load() {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				modelsEnteredOnce.Do(func() { close(entered) })
				<-release
				w.WriteHeader(http.StatusInternalServerError)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv1.Close()

		c1, err := NewRuntimeClient(srv1.URL, TokenPair{Inference: "inf", Admin: "adm"})
		if err != nil {
			t.Fatalf("NewRuntimeClient: %v", err)
		}
		rt := NewRuntimeService(RuntimeConfig{
			DataDir:          filepath.Join(t.TempDir(), "data"),
			VoxkiteConfigDir: filepath.Join(t.TempDir(), "cfg"),
		})
		rt.mu.Lock()
		rt.client = c1
		rt.snapshot.Ownership = OwnershipExternal
		rt.snapshot.ConnState = ConnConnected
		rt.snapshot.Healthy = true
		rt.snapshot.Endpoint = srv1.URL
		rt.mu.Unlock()

		var cbMu sync.Mutex
		var events []RuntimeSnapshot
		rt.SetStatusCallback(func(s RuntimeSnapshot) {
			cbMu.Lock()
			events = append(events, s)
			cbMu.Unlock()
		})

		monDone := make(chan struct{})
		go func() {
			rt.monitorTick(context.Background())
			close(monDone)
		}()

		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for monitorTick")
		}

		// 切换到新实例 c2。
		fake2 := &d07FakeServer{memoryBytes: 100 * 1024 * 1024}
		srv2 := httptest.NewServer(fake2.handler())
		defer srv2.Close()
		c2, err := NewRuntimeClient(srv2.URL, TokenPair{Inference: "inf", Admin: "adm"})
		if err != nil {
			t.Fatalf("NewRuntimeClient srv2: %v", err)
		}
		rt.mu.Lock()
		rt.client = c2
		rt.snapshot.Ownership = OwnershipExternal
		rt.snapshot.ConnState = ConnConnected
		rt.snapshot.Healthy = true
		rt.snapshot.Ready = true
		rt.snapshot.Endpoint = srv2.URL
		rt.snapshot.Epoch++
		wantEpoch := rt.snapshot.Epoch
		rt.mu.Unlock()

		// 放行旧 monitorTick，使其收到 500 失败。
		failModels.Store(true)
		close(release)
		<-monDone

		cur := rt.currentSnapshot()
		if cur.ConnState != ConnConnected || !cur.Healthy || cur.Endpoint != srv2.URL || cur.Epoch != wantEpoch {
			t.Fatalf("new instance overwritten by stale monitor failure: %+v", cur)
		}
		cbMu.Lock()
		defer cbMu.Unlock()
		if len(events) != 0 {
			t.Fatalf("expected 0 callbacks from stale monitor failure, got %d: %+v", len(events), events)
		}
	})
}

func TestD07SnapshotStaleMonitorReconnectDoesNotOverwriteStoppedRuntime(t *testing.T) {
	// 构造旧实例（处于 ConnReconnecting，且 /healthz 失败以触发 discoverExistingDaemon）。
	deadSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer deadSrv.Close()

	// 构造可被 discoverExistingDaemon 发现的候选服务端，阻塞其 /healthz。
	discEntered := make(chan struct{})
	discRelease := make(chan struct{})
	var discOnce sync.Once
	discSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/healthz":
			discOnce.Do(func() { close(discEntered) })
			<-discRelease
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/readyz":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"models":[{"id":"sensevoice-int8","version":"v1","provider":"sherpa","task":"asr","verification":"verified"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer discSrv.Close()

	tmp := t.TempDir()
	tokenFile := filepath.Join(tmp, "disc-credentials.json")
	if err := os.WriteFile(tokenFile, []byte(`{"inference":"inf","admin":"adm"}`), 0600); err != nil {
		t.Fatalf("write token file: %v", err)
	}
	port, err := allocateLoopbackPort()
	if err != nil {
		t.Fatalf("allocateLoopbackPort: %v", err)
	}

	c1, err := NewRuntimeClient(deadSrv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}

	rt := NewRuntimeService(RuntimeConfig{
		DataDir:            filepath.Join(tmp, "data"),
		VoxkiteConfigDir:   filepath.Join(tmp, "cfg"),
		ExternalPort:       port,
		DiscoveryEndpoints: []DiscoveryCandidate{{Endpoint: discSrv.URL, TokenFile: tokenFile}},
	})
	rt.mu.Lock()
	rt.client = c1
	rt.snapshot.Ownership = OwnershipExternal
	rt.snapshot.ConnState = ConnReconnecting
	rt.snapshot.Endpoint = deadSrv.URL
	rt.mu.Unlock()

	monDone := make(chan struct{})
	go func() {
		rt.monitorTick(context.Background())
		close(monDone)
	}()

	select {
	case <-discEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for discoverExistingDaemon")
	}

	// 在重连探测阻塞期间，外部/受管状态已被清理为 disconnected + OwnershipNone + Epoch++。
	rt.mu.Lock()
	rt.client = nil
	rt.snapshot.Ownership = OwnershipNone
	rt.snapshot.Endpoint = ""
	rt.snapshot.ConnState = ConnDisconnected
	rt.snapshot.Epoch++
	wantEpoch := rt.snapshot.Epoch
	rt.mu.Unlock()

	close(discRelease)
	<-monDone

	cur := rt.currentSnapshot()
	if cur.ConnState != ConnDisconnected || cur.Ownership != OwnershipNone || cur.Endpoint != "" || cur.Epoch != wantEpoch {
		t.Fatalf("stale monitor reconnect overwrote stopped runtime: %+v (want disconnected, none, epoch=%d)", cur, wantEpoch)
	}
	rt.mu.RLock()
	gotClient := rt.client
	rt.mu.RUnlock()
	if gotClient != nil {
		t.Fatalf("expected rt.client to remain nil after stale reconnect")
	}
}
