package services

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/wake"
)

func isWakeActivePhase(phase string) bool {
	return phase == "listening" || phase == "starting" || phase == "paused"
}

// inspectWakeLibrary 每次调用均重新校验 5 个白名单普通文件的大小与 SHA-256。
// 拒绝跟随根目录叶子、模型父目录、版本目录及文件符号链接。
func inspectWakeLibrary(dir string) (integrity string, diskSize int64) {
	if dir == "" || !filepath.IsAbs(dir) {
		return "missing", 0
	}
	if checkWakeInstallDirSafe(dir) != nil {
		return "damaged", 0
	}
	present := false
	for name := range wake.Sizes() {
		fi, err := os.Lstat(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			continue
		}
		present = true
		if err == nil && fi.Mode().IsRegular() {
			diskSize += fi.Size()
		}
	}
	if !present {
		return "missing", 0
	}
	if wake.Valid(dir) {
		return "valid", diskSize
	}
	return "damaged", diskSize
}

// wakeLibraryDetail 每次重算 SHA-256，并将实际完整性同步到 GetWakeStatus（不发事件避免回环）。
// 不包含任何个人口令文本。
func (s *DictationService) wakeLibraryDetail() ModelDetail {
	dir := s.wakeDir()
	integrity, diskSize := inspectWakeLibrary(dir)
	installed := integrity == "valid"
	st := s.syncWakeInstalled(installed)
	external := s.wakeExternal()
	installing := st.Phase == "installing"
	active := st.Enabled || isWakeActivePhase(st.Phase)

	sizes := wake.Sizes()
	names := make([]string, 0, len(sizes))
	for name := range sizes {
		names = append(names, name)
	}
	sort.Strings(names)

	files := make([]ModelFileEntry, 0, len(names))
	var totalBytes int64
	for _, name := range names {
		sz := sizes[name]
		files = append(files, ModelFileEntry{
			RelativePath: name,
			Size:         sz,
			SHA256:       wake.FileHash(name),
		})
		totalBytes += sz
	}

	state := "ABSENT"
	switch {
	case st.Phase == "listening" && installed:
		state = "READY"
	case installed:
		state = "INSTALLED"
	case integrity == "damaged":
		state = "FAILED"
	default:
		state = "ABSENT"
	}

	localPath := ""
	if integrity != "missing" {
		localPath = dir
	}

	var activeOp *ModelProgressEvent
	s.wake.mu.RLock()
	if installing && s.wake.activeOp != nil {
		cp := *s.wake.activeOp
		activeOp = &cp
	}
	s.wake.mu.RUnlock()

	refs := 0
	if st.Phase == "listening" {
		refs = 1
	}
	return ModelDetail{
		DownloadURL: wakeURL,
		ModelViewItem: ModelViewItem{
			CatalogModelItem: CatalogModelItem{
				ID:               wake.ModelID,
				Version:          wake.Version,
				Provider:         "sherpa-onnx",
				Task:             AbilityKWS,
				Format:           "onnx",
				Quantization:     "int8",
				Verification:     "unverified",
				Capabilities:     []string{"zh", "en"},
				License:          "unknown",
				CommercialUse:    "unknown",
				Redistribution:   "unknown",
				SourceURL:        wakeURL,
				ArchiveSizeBytes: wake.ArchiveSize,
				SHA256:           wake.ArchiveSHA256,
				State:            state,
				RefCount:         refs,
			},
			WakePhase:        st.Phase,
			WakeReason:       st.Reason,
			WakeEnabled:      st.Enabled,
			Integrity:        integrity,
			AbilityGroup:     AbilityKWS,
			ApprovedForBasic: true,
			ActiveOperation:  activeOp,
			InstalledOnDisk:  installed,
			LocalPath:        localPath,
			DiskSizeBytes:    diskSize,
			Downloadable:     !installed && !active && !installing && !external && runtime.GOOS == "darwin",
			CanLoad:          false,
			CanUnload:        false,
			CanDelete:        integrity != "missing" && !installing && !active && !external,
			LeaseProtected:   active,
			AutoLoad:         false,
		},
		Files:          files,
		TotalFileBytes: totalBytes,
	}
}

func (s *DictationService) dispatchWakeProgress(ev ModelProgressEvent) {
	s.wake.mu.RLock()
	cb := s.wake.progress
	s.wake.mu.RUnlock()
	if cb != nil {
		cb(ev)
	}
}

func (s *DictationService) emitWakeProgress(ev ModelProgressEvent) {
	s.wake.mu.Lock()
	if isTerminalStage(ev.Stage) {
		s.wake.activeOp = nil
	} else {
		s.wake.activeOp = &ev
	}
	cb := s.wake.progress
	s.wake.mu.Unlock()
	if cb != nil {
		cb(ev)
	}
}

// startWakeInstallLocked 由 voiceWriteMu 保护，供 InstallWakeModel 与 installWakeLibrary 共用。
// 返回的初始进度事件必须在释放 voiceWriteMu 后派发，随后关闭 begin 启动后台下载，确保事件严格有序且无死锁。
func (s *DictationService) startWakeInstallLocked() (InstallOperationRef, *ModelProgressEvent, chan struct{}, error) {
	st := s.GetWakeStatus()
	if s.wake.closed {
		return InstallOperationRef{}, nil, nil, &ServiceError{Code: "UNAVAILABLE", Message: "语音服务已关闭"}
	}
	if s.wakeExternal() {
		return InstallOperationRef{}, nil, nil, &ServiceError{Code: "EXTERNAL_SERVICE", Message: "外部连接模式下只允许读取，不能安装离线唤醒模型"}
	}
	if runtime.GOOS != "darwin" {
		return InstallOperationRef{}, nil, nil, &ServiceError{Code: "UNSUPPORTED", Message: "当前平台暂不支持离线唤醒模型"}
	}
	if st.Phase == "installing" {
		return InstallOperationRef{}, nil, nil, &ServiceError{Code: "BUSY", Message: "离线唤醒模型正在安装中", Retryable: true}
	}
	dir := s.wakeDir()
	if err := checkWakeInstallDirSafe(dir); err != nil {
		st.Phase, st.Reason = "error", "download"
		s.publishWake(st)
		return InstallOperationRef{}, nil, nil, &ServiceError{Code: "INVALID_PATH", Message: fmt.Sprintf("模型目录不可用：%v", err)}
	}
	if wake.Valid(dir) {
		s.syncWakeInstalled(true)
		return InstallOperationRef{}, nil, nil, &ServiceError{Code: "ALREADY_INSTALLED", Message: "离线唤醒模型已安装且校验通过"}
	}
	if st.Enabled || s.wakeEnabledPref() || isWakeActivePhase(st.Phase) {
		return InstallOperationRef{}, nil, nil, &ServiceError{Code: "MODEL_IN_USE", Message: "请先关闭唤醒词，再修复模型"}
	}
	s.stopWakeLocked()

	s.wake.mu.Lock()
	s.wake.opSeq++
	opID := fmt.Sprintf("wake-install-%d-%d", time.Now().UnixNano(), s.wake.opSeq)
	downloader := s.wake.downloadFn
	if downloader == nil {
		downloader = downloadWakeModelWithProgress
	}
	initEv := ModelProgressEvent{
		OperationID: opID,
		ModelID:     wake.ModelID,
		Stage:       ModelStageDownloading,
		BytesDone:   0,
		BytesTotal:  wake.ArchiveSize,
		UpdatedAt:   time.Now(),
	}
	cp := initEv
	s.wake.activeOp = &cp
	s.wake.mu.Unlock()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	begin := make(chan struct{})
	s.wake.cancel, s.wake.done = cancel, done
	st.Enabled, st.Installed, st.Phase, st.Reason = false, false, "installing", ""
	s.publishWake(st)

	go func() {
		defer close(done)
		select {
		case <-begin:
		case <-ctx.Done():
		}
		var lastEmit time.Time
		onProgress := func(bytesDone, bytesTotal int64) {
			now := time.Now()
			if bytesDone < bytesTotal && now.Sub(lastEmit) < 100*time.Millisecond {
				return
			}
			lastEmit = now
			stage := ModelStageDownloading
			if bytesDone >= bytesTotal {
				stage = ModelStageVerifying
			}
			s.emitWakeProgress(ModelProgressEvent{
				OperationID: opID,
				ModelID:     wake.ModelID,
				Stage:       stage,
				BytesDone:   bytesDone,
				BytesTotal:  bytesTotal,
				UpdatedAt:   now,
			})
		}
		err := ctx.Err()
		if err == nil {
			err = downloader(ctx, dir, onProgress)
		}
		final := s.wakeBase()
		if err == nil && final.Installed {
			s.publishWake(final)
			s.emitWakeProgress(ModelProgressEvent{
				OperationID: opID,
				ModelID:     wake.ModelID,
				Stage:       ModelStageCompleted,
				BytesDone:   wake.ArchiveSize,
				BytesTotal:  wake.ArchiveSize,
				UpdatedAt:   time.Now(),
			})
			return
		}
		if ctx.Err() != nil {
			s.publishWake(final)
			s.emitWakeProgress(ModelProgressEvent{
				OperationID: opID,
				ModelID:     wake.ModelID,
				Stage:       ModelStageCancelled,
				BytesTotal:  wake.ArchiveSize,
				Error: &ServiceError{
					Code:      "CANCELLED",
					Message:   "已取消离线唤醒模型下载",
					Retryable: true,
				},
				UpdatedAt: time.Now(),
			})
			return
		}
		final.Phase, final.Reason = "error", "download"
		s.publishWake(final)
		s.emitWakeProgress(ModelProgressEvent{
			OperationID: opID,
			ModelID:     wake.ModelID,
			Stage:       ModelStageFailed,
			BytesTotal:  wake.ArchiveSize,
			Error: &ServiceError{
				Code:      "DOWNLOAD_FAILED",
				Message:   "未能下载或校验唤醒模型，请检查网络和磁盘后重试。",
				Retryable: true,
			},
			UpdatedAt: time.Now(),
		})
	}()

	return InstallOperationRef{
		OperationID: opID,
		ModelID:     wake.ModelID,
		Stage:       ModelStageDownloading,
	}, &initEv, begin, nil
}

func (s *DictationService) installWakeLibrary() (InstallOperationRef, error) {
	s.voiceWriteMu.Lock()
	ref, ev, begin, err := s.startWakeInstallLocked()
	s.voiceWriteMu.Unlock()
	if ev != nil {
		s.dispatchWakeProgress(*ev)
	}
	if begin != nil {
		close(begin)
	}
	return ref, err
}

func (s *DictationService) cancelWakeLibrary(opID string) error {
	opID = strings.TrimSpace(opID)
	if opID == "" {
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "安装操作 ID 不能为空"}
	}
	s.voiceWriteMu.Lock()
	defer s.voiceWriteMu.Unlock()
	if s.wakeExternal() {
		return &ServiceError{Code: "EXTERNAL_SERVICE", Message: "外部连接模式下只允许读取，不能取消安装"}
	}
	if s.GetWakeStatus().Phase != "installing" {
		return &ServiceError{Code: "NOT_FOUND", Message: "当前没有正在进行的离线唤醒模型安装"}
	}
	s.wake.mu.RLock()
	activeID := ""
	if s.wake.activeOp != nil {
		activeID = s.wake.activeOp.OperationID
	}
	s.wake.mu.RUnlock()
	if activeID != opID {
		return &ServiceError{Code: "NOT_FOUND", Message: "安装操作 ID 不匹配或已结束"}
	}
	s.stopWakeLocked()
	return nil
}

func (s *DictationService) deleteWakeLibrary() (ModelDeleteResult, error) {
	s.voiceWriteMu.Lock()
	defer s.voiceWriteMu.Unlock()
	if s.wake.closed {
		return ModelDeleteResult{}, &ServiceError{Code: "UNAVAILABLE", Message: "语音服务已关闭"}
	}
	if s.wakeExternal() {
		return ModelDeleteResult{}, &ServiceError{Code: "EXTERNAL_SERVICE", Message: "外部连接模式下只允许读取，不能删除离线唤醒模型"}
	}
	st := s.GetWakeStatus()
	if st.Phase == "installing" {
		return ModelDeleteResult{}, &ServiceError{Code: "BUSY", Message: "离线唤醒模型正在安装中，不能删除", Retryable: true}
	}
	if st.Enabled || s.wakeEnabledPref() || isWakeActivePhase(st.Phase) {
		return ModelDeleteResult{}, &ServiceError{Code: "MODEL_IN_USE", Message: "离线唤醒功能已启用，请先关闭后再删除模型"}
	}
	dir := s.wakeDir()
	if dir == "" {
		return ModelDeleteResult{ModelID: wake.ModelID, Version: wake.Version, Removed: false}, nil
	}
	if err := checkWakeInstallDirSafe(dir); err != nil {
		return ModelDeleteResult{}, &ServiceError{Code: "INVALID_PATH", Message: "模型目录不可用，拒绝删除"}
	}
	// 先逐一校验白名单路径，任一为符号链接或非普通文件则整体拒绝，避免部分删除。
	sizes := wake.Sizes()
	var targets []string
	for name := range sizes {
		path := filepath.Join(dir, name)
		fi, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return ModelDeleteResult{}, &ServiceError{Code: "IO_ERROR", Message: fmt.Sprintf("检查模型文件失败：%v", err)}
		}
		if !fi.Mode().IsRegular() {
			return ModelDeleteResult{}, &ServiceError{Code: "INVALID_PATH", Message: "检测到非普通文件或符号链接，拒绝删除"}
		}
		targets = append(targets, path)
	}

	defer func() { s.publishWake(s.wakeBase()) }()
	removed := false
	for _, path := range targets {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return ModelDeleteResult{}, &ServiceError{Code: "IO_ERROR", Message: fmt.Sprintf("删除模型文件失败：%v", err)}
		}
		removed = true
	}

	return ModelDeleteResult{ModelID: wake.ModelID, Version: wake.Version, Removed: removed}, nil
}

// lockWakeDirectory 供 ModelService.SetModelDirectory 在切换目录前串行锁定唤醒生命周期。
// 返回的闭包在释放锁前刷新并发布新目录的唤醒状态。
func (s *DictationService) lockWakeDirectory() (func(), error) {
	s.voiceWriteMu.Lock()
	if s.wake.closed {
		s.voiceWriteMu.Unlock()
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "语音服务已关闭"}
	}
	st := s.GetWakeStatus()
	if st.Phase == "installing" {
		s.voiceWriteMu.Unlock()
		return nil, &ServiceError{Code: "BUSY", Message: "离线唤醒模型正在安装中，请先取消或等待完成", Retryable: true}
	}
	if st.Enabled || s.wakeEnabledPref() || isWakeActivePhase(st.Phase) {
		s.voiceWriteMu.Unlock()
		return nil, &ServiceError{Code: "MODEL_IN_USE", Message: "离线唤醒功能已启用，请先关闭后再切换模型目录"}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			defer s.voiceWriteMu.Unlock()
			s.publishWake(s.wakeBase())
		})
	}, nil
}
