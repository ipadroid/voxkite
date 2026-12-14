package services

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// parakeetModelID 是唯一可经显式授权在本机受管服务中启用的 Parakeet 制品 ID。
const parakeetModelID = "parakeet-tdt-0.6b-v3-int8"

// parakeetAuthorizationFileName 是 DataDir 下专用显式授权标记文件名；
// 不复用通用偏好设置，避免通用设置保存覆盖/丢失该授权。
const parakeetAuthorizationFileName = "local-parakeet-authorization"

func parakeetAuthorizationPath(dataDir string) string {
	return filepath.Join(dataDir, parakeetAuthorizationFileName)
}

func parakeetAuthorizationContent() string {
	return parakeetModelID + "\n"
}

// readLocalParakeetAuthorization 仅在标记文件为普通文件（拒绝符号链接）且内容精确匹配时返回 true；
// 缺失、不可读或内容不精确一律视为未授权（默认关）。
func readLocalParakeetAuthorization(dataDir string) bool {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return false
	}
	path := parakeetAuthorizationPath(dataDir)
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	// 精确内容之外多一个字节即坏文件；用 LimitReader 避免读入超大文件。
	raw, err := io.ReadAll(io.LimitReader(f, int64(len(parakeetAuthorizationContent())+1)))
	if err != nil {
		return false
	}
	return string(raw) == parakeetAuthorizationContent()
}

// writeLocalParakeetAuthorization 原子写入 0600 授权标记：同目录临时文件写满并 sync 后 rename。
// 目标为符号链接或非普通文件时拒绝，绝不跟随。
func writeLocalParakeetAuthorization(dataDir string) error {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return &ServiceError{Code: "UNAVAILABLE", Message: "未配置桌面数据目录，无法保存本地 Parakeet 授权"}
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "创建桌面数据目录失败", Detail: err.Error()}
	}
	target := parakeetAuthorizationPath(dataDir)
	if info, err := os.Lstat(target); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return &ServiceError{Code: "FORBIDDEN", Message: "本地 Parakeet 授权标记路径不安全（符号链接或非普通文件），已拒绝写入"}
		}
	} else if !os.IsNotExist(err) {
		return &ServiceError{Code: "INTERNAL", Message: "无法检查本地 Parakeet 授权标记", Detail: err.Error()}
	}

	tmp, err := os.CreateTemp(dataDir, ".local-parakeet-authorization.tmp-*")
	if err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "创建本地 Parakeet 授权临时文件失败", Detail: err.Error()}
	}
	tmpPath := tmp.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return &ServiceError{Code: "INTERNAL", Message: "设置本地 Parakeet 授权文件权限失败", Detail: err.Error()}
	}
	if _, err := io.WriteString(tmp, parakeetAuthorizationContent()); err != nil {
		_ = tmp.Close()
		return &ServiceError{Code: "INTERNAL", Message: "写入本地 Parakeet 授权失败", Detail: err.Error()}
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return &ServiceError{Code: "INTERNAL", Message: "同步本地 Parakeet 授权失败", Detail: err.Error()}
	}
	if err := tmp.Close(); err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "关闭本地 Parakeet 授权文件失败", Detail: err.Error()}
	}
	if err := os.Rename(tmpPath, target); err != nil {
		return &ServiceError{Code: "INTERNAL", Message: "保存本地 Parakeet 授权失败", Detail: err.Error()}
	}
	committed = true
	// 目录项落盘（best-effort：不支持的平台忽略）。
	if dir, dirErr := os.Open(dataDir); dirErr == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}

// removeLocalParakeetAuthorization 撤销授权：删除标记文件本身（符号链接只删链接，不跟随目标）。
func removeLocalParakeetAuthorization(dataDir string) error {
	dataDir = strings.TrimSpace(dataDir)
	if dataDir == "" {
		return &ServiceError{Code: "UNAVAILABLE", Message: "未配置桌面数据目录，无法撤销本地 Parakeet 授权"}
	}
	path := parakeetAuthorizationPath(dataDir)
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return &ServiceError{Code: "INTERNAL", Message: "无法检查本地 Parakeet 授权标记", Detail: err.Error()}
	}
	if info.IsDir() {
		return &ServiceError{Code: "FORBIDDEN", Message: "本地 Parakeet 授权标记路径是目录，已拒绝删除"}
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return &ServiceError{Code: "INTERNAL", Message: "撤销本地 Parakeet 授权失败", Detail: err.Error()}
	}
	return nil
}

func restoreLocalParakeetAuthorization(dataDir string, authorized bool) error {
	if authorized {
		return writeLocalParakeetAuthorization(dataDir)
	}
	return removeLocalParakeetAuthorization(dataDir)
}

// isLocalParakeetActive 报告本次受管服务进程是否确以授权配置启用 Parakeet。
// 该标志仅在受管进程以授权配置成功启动时置位，不由标记文件存在或外部会话推导。
func (s *RuntimeService) isLocalParakeetActive() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.localParakeetActive && s.snapshot.Ownership == OwnershipManaged
}

// setLocalParakeetEnabled 串行切换本地 Parakeet 显式授权并持久化标记；
// 仅受管服务可改，外部/断连直接拒绝（不改文件、不杀进程）。
// 受管事务与 SetKeepModelsResident 一致：先落盘目标标记，再做普通停机检查（含探测失败/BUSY 拒绝），
// 检查通过才停机并以新配置重启；任一步失败都回滚标记文件并尝试恢复原服务，
// 使同值重试能再次真正尝试，而不是被已落盘的标记短路。撤销时不重载 Parakeet。
func (s *RuntimeService) setLocalParakeetEnabled(enabled bool) error {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.RLock()
	dataDir := s.cfg.DataDir
	ownership := s.snapshot.Ownership
	extAccess := s.snapshot.ExternalAccess
	prevActive := s.localParakeetActive
	startupTimeout := s.cfg.StartupTimeout
	s.mu.RUnlock()

	if ownership == OwnershipExternal {
		return &ServiceError{
			Code:      "FORBIDDEN",
			Message:   "当前连接的是外部独立服务，桌面端无权修改本地 Parakeet 授权",
			Retryable: false,
		}
	}
	if ownership != OwnershipManaged {
		return &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "当前未连接受管 AI 服务，无法修改本地 Parakeet 授权",
			Retryable: true,
		}
	}

	prevAuthorized := readLocalParakeetAuthorization(dataDir)
	// 同值且已对本次受管服务生效时无操作；仅文件同值但未生效（或反之）必须真正重启。
	if enabled == prevAuthorized && enabled == prevActive {
		return nil
	}

	toReload := s.collectModelsToReloadLocked()
	if !enabled {
		// 关闭不重载 Parakeet：避免重启后向未启用配置的服务重复发起加载。
		// toReload 为 collect 新建切片，原地过滤安全。
		filtered := toReload[:0]
		for _, id := range toReload {
			if id != parakeetModelID {
				filtered = append(filtered, id)
			}
		}
		toReload = filtered
	}

	// 先持久化目标标记；写失败时原标记与原服务均未动。
	if err := restoreLocalParakeetAuthorization(dataDir, enabled); err != nil {
		return err
	}

	// 普通停机检查：忙/探测失败拒绝，不杀进程，并回滚刚写入的标记。
	if _, err := s.stopManagedLocked(false); err != nil {
		rbErr := restoreLocalParakeetAuthorization(dataDir, prevAuthorized)
		return withRollbackFailure(err, rbErr)
	}

	ctx, cancel := context.WithTimeout(context.Background(), startupTimeout)
	_, err := s.startManagedLocked(ctx, extAccess)
	cancel()
	if err != nil {
		rbErr := restoreLocalParakeetAuthorization(dataDir, prevAuthorized)
		err = withRollbackFailure(err, rbErr)
		return s.restoreManagedLocked(extAccess, err)
	}

	if s.isLocalParakeetActive() != enabled {
		var primary error = &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "本地 Parakeet 授权未按预期生效，已回滚",
			Retryable: true,
		}
		rbErr := restoreLocalParakeetAuthorization(dataDir, prevAuthorized)
		if _, stopErr := s.stopManagedLocked(false); stopErr != nil {
			primary = withRollbackFailure(primary, fmt.Errorf("停止未预期生效的服务失败: %w", stopErr))
		} else {
			primary = withRollbackFailure(primary, rbErr)
		}
		return s.restoreManagedLocked(extAccess, primary)
	}

	if len(toReload) > 0 {
		go s.reloadModelsAfterRestart(toReload)
	}
	return nil
}

// SetLocalParakeetEnabled 切换本机 Parakeet 的显式授权（默认关）。
// 授权独立持久化到受管 DataDir 的专用标记文件；仅当前受管服务可改，
// 并在停机检查通过后以新配置重启受管服务，失败回滚标记与原服务。
func (s *ModelService) SetLocalParakeetEnabled(enabled bool) error {
	if s == nil || s.runtime == nil {
		return &ServiceError{Code: "UNAVAILABLE", Message: "未配置运行时服务", Retryable: false}
	}
	return s.runtime.setLocalParakeetEnabled(enabled)
}
