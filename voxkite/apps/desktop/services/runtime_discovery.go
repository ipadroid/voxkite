package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// ManagedRuntimeState 记录由 Desktop 启动的受管 Daemon 元数据，用于重启恢复与防双启动。
type ManagedRuntimeState struct {
	CatalogPath          string    `json:"catalogPath,omitempty"`
	CleanupModel         string    `json:"cleanupModel,omitempty"`
	AllowLocalUnverified bool      `json:"allowLocalUnverified,omitempty"`
	LocalParakeetActive  bool      `json:"localParakeetActive,omitempty"`
	PID                  int       `json:"pid"`
	Endpoint             string    `json:"endpoint"`
	TokenFile            string    `json:"tokenFile"`
	ExternalAccess       bool      `json:"externalAccess"`
	StartedAt            time.Time `json:"startedAt"`
}

type daemonLock struct {
	file *os.File
}

func acquireDaemonLock(dataDir string) (*daemonLock, error) {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(dataDir, "daemon.lock")
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &daemonLock{file: f}, nil
}

func (l *daemonLock) release() {
	if l == nil || l.file == nil {
		return
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	_ = l.file.Close()
	l.file = nil
}

func readManagedState(dataDir string) (ManagedRuntimeState, error) {
	path := filepath.Join(dataDir, "runtime.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return ManagedRuntimeState{}, err
	}
	var st ManagedRuntimeState
	if err := json.Unmarshal(data, &st); err != nil {
		return ManagedRuntimeState{}, err
	}
	return st, nil
}

func writeManagedState(dataDir string, st ManagedRuntimeState) error {
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, ".runtime-*.json")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, filepath.Join(dataDir, "runtime.json"))
}

func clearManagedState(dataDir string) {
	_ = os.Remove(filepath.Join(dataDir, "runtime.json"))
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func allocateLoopbackPort() (int, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer ln.Close()
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("unexpected listener addr type")
	}
	return addr.Port, nil
}

// allocatePreferredLoopbackPort 优先探测 preferred，若被占用则顺延最多 10 个端口，仍不可用时回退随机空闲 loopback 端口。
func allocatePreferredLoopbackPort(preferred int) (int, error) {
	if preferred <= 0 {
		preferred = DefaultExternalPort
	}
	for offset := 0; offset <= 10; offset++ {
		cand := preferred + offset
		if cand < 1024 || cand > 65535 {
			continue
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", cand))
		if err == nil {
			_ = ln.Close()
			return cand, nil
		}
	}
	return allocateLoopbackPort()
}

type discoveredDaemon struct {
	catalogPath          string
	allowLocalUnverified bool
	localParakeetActive  bool
	client               *RuntimeClient
	ownership            Ownership
	pid                  int
	externalAccess       bool
	tokenFile            string
}

// verifyVoxkiteIdentity 通过 /healthz + /v1/models 严格验证目标是否为合法 Voxkite 实例，禁止仅凭端口占用误认。
func verifyVoxkiteIdentity(ctx context.Context, endpoint, tokenFile string) (*RuntimeClient, error) {
	tokens, err := LoadCredentialsFile(tokenFile)
	if err != nil {
		return nil, err
	}
	client, err := NewRuntimeClient(endpoint, tokens)
	if err != nil {
		return nil, err
	}
	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := client.ProbeHealth(probeCtx); err != nil {
		return nil, err
	}
	if _, err := client.ListModels(probeCtx); err != nil {
		return nil, err
	}
	return client, nil
}

// discoverExistingDaemon 先检查受管元数据，再探测默认外部服务端点。
// A live PID without a successful identity check is neither a connected
// daemon nor proof that the port is free. Never erase ownership on I/O errors.
func discoverExistingDaemon(ctx context.Context, cfg RuntimeConfig) (*discoveredDaemon, *ServiceError) {
	// 1. 检查此前记录的受管实例（需同时校验 PID 存活 + HTTP/Token 身份，防止 PID 重用误判）
	st, stateErr := readManagedState(cfg.DataDir)
	if stateErr != nil && !errors.Is(stateErr, os.ErrNotExist) {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "暂时无法读取本地服务状态，请稍后重试", Retryable: true}
	}
	if stateErr == nil && isProcessAlive(st.PID) {
		if client, err := verifyVoxkiteIdentity(ctx, st.Endpoint, st.TokenFile); err == nil {
			client.cleanupModel = st.CleanupModel
			return &discoveredDaemon{
				client:               client,
				ownership:            OwnershipManaged,
				catalogPath:          st.CatalogPath,
				allowLocalUnverified: st.AllowLocalUnverified, localParakeetActive: st.LocalParakeetActive,
				pid:            st.PID,
				externalAccess: st.ExternalAccess,
				tokenFile:      st.TokenFile,
			}, nil
		}
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "本地服务仍在运行，暂时无法确认其状态，请稍后重试", Retryable: true}
	}
	// Leave dead records for the next owner to replace under the daemon lock.
	// An unlocked discovery must not remove a concurrent launcher's newer state.

	// 2. 检查默认外部客户端端点（如 CLI 或其他客户端先启动的 voxkite serve）
	extEndpoint := fmt.Sprintf("http://127.0.0.1:%d", cfg.ExternalPort)
	extTokenFile := filepath.Join(cfg.VoxkiteConfigDir, "credentials.json")
	if client, err := verifyVoxkiteIdentity(ctx, extEndpoint, extTokenFile); err == nil {
		return &discoveredDaemon{
			client:         client,
			ownership:      OwnershipExternal,
			pid:            0, // 外部进程不追踪或假定 PID，绝不误杀
			externalAccess: true,
			tokenFile:      extTokenFile,
		}, nil
	}

	// 3. 若测试或配置指定了额外的候选发现端点
	for _, cand := range cfg.DiscoveryEndpoints {
		if cand.Endpoint == "" || cand.TokenFile == "" {
			continue
		}
		if client, err := verifyVoxkiteIdentity(ctx, cand.Endpoint, cand.TokenFile); err == nil {
			return &discoveredDaemon{
				client:         client,
				ownership:      OwnershipExternal,
				pid:            0,
				externalAccess: true,
				tokenFile:      cand.TokenFile,
			}, nil
		}
	}

	return nil, nil
}
