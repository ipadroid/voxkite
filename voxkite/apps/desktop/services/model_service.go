package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/internal/wake"
)

// 能力分组常量（对应 UI06 普通模式的能力视图）。
const (
	AbilityASRVAD    = "asr_vad"
	AbilityTTS       = "tts"
	AbilityText      = "text"
	AbilityEmbedding = "embedding"
	AbilityKWS       = "kws"
)

// ModelFileEntry 描述 catalog.json 中单个模型制品文件的元数据。
type ModelFileEntry struct {
	RelativePath string `json:"relativePath"`
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
}

// ModelViewItem 聚合了 CatalogModelItem、能力分组、兼容性、活跃操作及可执行动作状态。
type ModelViewItem struct {
	CatalogModelItem
	WakePhase            string              `json:"wakePhase,omitempty"`
	WakeReason           string              `json:"wakeReason,omitempty"`
	WakeEnabled          bool                `json:"wakeEnabled,omitempty"`
	Integrity            string              `json:"integrity,omitempty"`
	LocalStartupAllowed  bool                `json:"localStartupAllowed,omitempty"`
	LocalParakeetEnabled bool                `json:"localParakeetEnabled,omitempty"`
	AbilityGroup         string              `json:"abilityGroup"`
	ApprovedForBasic     bool                `json:"approvedForBasic"`
	DefaultForAbility    bool                `json:"defaultForAbility"`
	NativeCompat         []string            `json:"nativeCompat,omitempty"`
	SourceCommit         string              `json:"sourceCommit,omitempty"`
	VerifiedAt           string              `json:"verifiedAt,omitempty"`
	VerifiedBy           string              `json:"verifiedBy,omitempty"`
	ActiveOperation      *ModelProgressEvent `json:"activeOperation,omitempty"`
	InstalledOnDisk      bool                `json:"installedOnDisk"`
	LocalPath            string              `json:"localPath,omitempty"`
	DiskSizeBytes        int64               `json:"diskSizeBytes"`
	Downloadable         bool                `json:"downloadable"`
	CanLoad              bool                `json:"canLoad"`
	CanUnload            bool                `json:"canUnload"`
	CanDelete            bool                `json:"canDelete"`
	LeaseProtected       bool                `json:"leaseProtected"`
	AutoLoad             bool                `json:"autoLoad"`
}

// ModelDirectoryInfo 描述当前模型存储目录配置与服务归属提示。
type ModelDirectoryInfo struct {
	CurrentDir    string    `json:"currentDir"`
	ConfiguredDir string    `json:"configuredDir"`
	DefaultDir    string    `json:"defaultDir"`
	Exists        bool      `json:"exists"`
	Ownership     Ownership `json:"ownership"`
	Notice        string    `json:"notice,omitempty"`
}

// ModelDownloadCompanion identifies a separately downloaded catalog file.
type ModelDownloadCompanion struct {
	RelativePath string `json:"relativePath"`
	URL          string `json:"url"`
}

// ModelDetail 描述单个模型的完整详情，用于 UI15 详情弹窗。
type ModelDetail struct {
	ModelViewItem
	DownloadURL        string                   `json:"downloadUrl,omitempty"`
	DownloadCompanions []ModelDownloadCompanion `json:"downloadCompanions,omitempty"`
	Files              []ModelFileEntry         `json:"files,omitempty"`
	TotalFileBytes     int64                    `json:"totalFileBytes"`
}

// ModelActionResult 描述加载或卸载模型的操作结果。
type ModelActionResult struct {
	ModelID     string `json:"modelId"`
	Action      string `json:"action"`
	OperationID string `json:"operationId,omitempty"`
	State       string `json:"state"`
}

// ModelDeleteResult 描述安全删除本地模型缓存的结果。
type ModelDeleteResult struct {
	ModelID string `json:"modelId"`
	Version string `json:"version,omitempty"`
	Removed bool   `json:"removed"`
}

// ResourceOverview 汇总 Daemon + 受管 Worker 的实时资源、驻留模型与空闲可释放情况。
type ResourceOverview struct {
	ConnState        ConnState       `json:"connState"`
	Ownership        Ownership       `json:"ownership"`
	Endpoint         string          `json:"endpoint"`
	Healthy          bool            `json:"healthy"`
	Ready            bool            `json:"ready"`
	CPUPercent       *float64        `json:"cpuPercent"`
	MemoryBytes      *int64          `json:"memoryBytes"`
	ActiveTasks      int64           `json:"activeTasks"`
	LoadedModels     int             `json:"loadedModels"`
	IdleLoadedModels int             `json:"idleLoadedModels"`
	InUseModels      int             `json:"inUseModels"`
	AudioBudget      AudioBudgetInfo `json:"audioBudget"`
	PerformanceMode  string          `json:"performanceMode"`
	IdleModelIDs     []string        `json:"idleModelIds"`
	InUseModelIDs    []string        `json:"inUseModelIds"`
	CollectedAt      time.Time       `json:"collectedAt"`
}

// ModelRemoveRunner 抽象本机 `voxkite models remove` 命令执行，便于单测注入与真实调用。
type ModelRemoveRunner func(ctx context.Context, binary string, args []string) ([]byte, error)

// ModelServiceOptions 配置 ModelService。
type ModelServiceOptions struct {
	Wake          *DictationService
	Runtime       *RuntimeService
	Installer     *ModelInstaller
	Preferences   *PreferenceService
	DirPicker     func() (string, error)
	ImportPicker  func() (string, error)
	OpenInbox     func(string) error
	CatalogPath   string
	ModelCacheDir string
	VoxkiteBinary string
	PollInterval  time.Duration
	OnProgress    func(ModelProgressEvent)
	RemoveRunner  ModelRemoveRunner
}

// ModelService 为 D07 模型管理（UI06/UI15）提供目录查询、详情、许可门禁安装、
// 加载/卸载、lease 保护、安全删除与空闲内存释放能力。
type ModelService struct {
	dictation     *DictationService
	runtime       *RuntimeService
	installer     *ModelInstaller
	preferences   *PreferenceService
	dirPicker     func() (string, error)
	imports       modelImportSession
	catalogPath   string
	modelCacheDir string
	voxkiteBinary string
	removeRunner  ModelRemoveRunner
	pollInterval  time.Duration
	transitions   sync.Map

	mu           sync.RWMutex
	activeOps    map[string]ModelProgressEvent
	userProgress func(ModelProgressEvent)
}

// NewModelService 创建 ModelService，直接复用 D02 的 ModelInstaller 与 RuntimeService。
func NewModelService(opts ModelServiceOptions) *ModelService {
	catalogPath := opts.CatalogPath
	if catalogPath == "" && opts.Runtime != nil {
		catalogPath = opts.Runtime.cfg.CatalogPath
	}
	cacheDir := opts.ModelCacheDir
	if cacheDir == "" && opts.Runtime != nil {
		cacheDir = opts.Runtime.GetModelCacheDir()
	}
	bin := opts.VoxkiteBinary
	if bin == "" && opts.Runtime != nil {
		bin = opts.Runtime.cfg.VoxkiteBinary
	}
	if bin == "" {
		bin = resolveVoxkiteBinary()
	}

	pollInterval := opts.PollInterval
	if pollInterval <= 0 {
		pollInterval = 150 * time.Millisecond
	}

	s := &ModelService{
		runtime:       opts.Runtime,
		preferences:   opts.Preferences,
		dirPicker:     opts.DirPicker,
		imports:       modelImportSession{pick: opts.ImportPicker, open: opts.OpenInbox},
		catalogPath:   catalogPath,
		modelCacheDir: cacheDir,
		voxkiteBinary: bin,
		removeRunner:  opts.RemoveRunner,
		pollInterval:  pollInterval,
		activeOps:     make(map[string]ModelProgressEvent),
		userProgress:  opts.OnProgress,
	}
	// Only the macOS desktop owns the wake detector. It is not a daemon install target.
	if opts.Wake != nil && runtime.GOOS == "darwin" {
		s.dictation = opts.Wake
		s.dictation.wake.progress = s.handleProgressEvent
		if s.runtime != nil {
			s.runtime.mu.Lock()
			s.runtime.wake = &s.dictation.wake
			s.runtime.mu.Unlock()
		}
	}
	if s.removeRunner == nil {
		s.removeRunner = defaultModelRemoveRunner
	}

	if opts.Installer != nil {
		s.installer = opts.Installer
	} else {
		s.installer = NewModelInstaller(ModelInstallerOptions{
			Runtime:      opts.Runtime,
			CatalogPath:  catalogPath,
			PollInterval: opts.PollInterval,
			OnProgress:   s.handleProgressEvent,
		})
	}
	return s
}

func (s *ModelService) isWakeModel(id string) bool {
	return s.dictation != nil && strings.TrimSpace(id) == wake.ModelID
}

func wakeLifecycleError() error {
	return &ServiceError{Code: "FORBIDDEN", Message: "请在语音控制中开启或关闭唤醒词"}
}

// SetProgressCallback 设置或更新 model.progress 事件回调。
func (s *ModelService) SetProgressCallback(cb func(ModelProgressEvent)) {
	s.mu.Lock()
	s.userProgress = cb
	s.mu.Unlock()
	if s.installer != nil {
		s.installer.SetProgressCallback(s.handleProgressEvent)
	}
}

func (s *ModelService) handleProgressEvent(ev ModelProgressEvent) {
	s.mu.Lock()
	if isTerminalStage(ev.Stage) {
		delete(s.activeOps, ev.ModelID)
	} else {
		s.activeOps[ev.ModelID] = ev
	}
	cb := s.userProgress
	s.mu.Unlock()

	if cb != nil {
		cb(ev)
	}
}

// GetModelDirectory 返回当前模型存储目录配置、默认路径、目录存在性及外部服务提示。
func (s *ModelService) GetModelDirectory() ModelDirectoryInfo {
	currentDir := s.effectiveCacheDir()
	configuredDir := ""
	if s.preferences != nil {
		if prefs, err := s.preferences.GetPreferences(); err == nil {
			configuredDir = strings.TrimSpace(prefs.General.ModelCacheDir)
		}
	}
	defaultDir := defaultModelCacheDir()
	exists := false
	if currentDir != "" {
		if info, err := os.Stat(currentDir); err == nil && info.IsDir() {
			exists = true
		}
	}
	ownership := OwnershipNone
	notice := ""
	if s.runtime != nil {
		snap := s.runtime.currentSnapshot()
		ownership = snap.Ownership
		if ownership == OwnershipExternal {
			notice = "当前连接的是外部独立服务，修改模型目录仅更新桌面端本地识别与配置，外部服务需自行重启以使用新目录"
		}
	}
	return ModelDirectoryInfo{
		CurrentDir:    currentDir,
		ConfiguredDir: configuredDir,
		DefaultDir:    defaultDir,
		Exists:        exists,
		Ownership:     ownership,
		Notice:        notice,
	}
}

// SetModelDirectory 更新并持久化模型存储目录，必要时优雅重启受管服务使其立即生效。
func (s *ModelService) SetModelDirectory(dir string) (ModelDirectoryInfo, error) {
	// 与本地导入扫描/安装互斥，避免目录切换与导入发生竞态。
	if !s.imports.mu.TryLock() {
		return s.GetModelDirectory(), importBusy()
	}
	defer s.imports.mu.Unlock()
	if s.dictation != nil {
		unlock, err := s.dictation.lockWakeDirectory()
		if err != nil {
			return s.GetModelDirectory(), err
		}
		defer unlock()
	}
	cleaned := strings.TrimSpace(dir)
	if cleaned != "" {
		cleaned = filepath.Clean(cleaned)
	}

	if s.runtime != nil {
		if _, err := s.runtime.SetModelCacheDir(cleaned); err != nil {
			return s.GetModelDirectory(), err
		}
		s.mu.Lock()
		s.modelCacheDir = s.runtime.GetModelCacheDir()
		s.mu.Unlock()
	} else {
		effective := cleaned
		if effective != "" {
			if info, err := os.Stat(effective); err == nil {
				if !info.IsDir() {
					return s.GetModelDirectory(), &ServiceError{
						Code:    "INVALID_ARGUMENT",
						Message: "模型存储路径必须是文件夹，不能是文件",
					}
				}
			} else if os.IsNotExist(err) {
				if mkErr := os.MkdirAll(effective, 0o755); mkErr != nil {
					return s.GetModelDirectory(), &ServiceError{
						Code:    "INVALID_ARGUMENT",
						Message: fmt.Sprintf("创建模型目录失败：%v", mkErr),
					}
				}
			} else {
				return s.GetModelDirectory(), &ServiceError{
					Code:    "INVALID_ARGUMENT",
					Message: fmt.Sprintf("无法访问模型目录：%v", err),
				}
			}
		} else {
			effective = resolveModelCacheDir()
		}
		s.mu.Lock()
		s.modelCacheDir = effective
		s.mu.Unlock()
	}
	// 目录变更后立即使旧的导入预览令牌失效（即使后续切回原目录）。
	s.imports.candidates = nil
	s.imports.cache = ""

	if s.preferences != nil {
		prefs, err := s.preferences.GetPreferences()
		if err != nil {
			return s.GetModelDirectory(), err
		}
		prefs.General.ModelCacheDir = cleaned
		if _, err := s.preferences.SavePreferences(prefs); err != nil {
			return s.GetModelDirectory(), err
		}
	}

	return s.GetModelDirectory(), nil
}

// PickModelDirectory 调用原生文件夹选择器选取模型存储目录；取消选择时返回空串。
func (s *ModelService) PickModelDirectory() (string, error) {
	if s.dirPicker == nil {
		return "", &ServiceError{
			Code:    "UNSUPPORTED",
			Message: "当前环境不支持原生目录选择",
		}
	}
	picked, err := s.dirPicker()
	if err != nil {
		return "", err
	}
	picked = strings.TrimSpace(picked)
	if picked == "" {
		return "", nil
	}
	return filepath.Clean(picked), nil
}

// ListCatalog 返回模型目录视图。
// 当 advanced == false（普通模式）时，仅返回已批准且 verified 的模型，禁止推荐或展示 unverified 候选。
// 当 advanced == true（高级模式）时，返回全部真实目录条目。
func (s *ModelService) ListCatalog(advanced bool) ([]ModelViewItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	items, extMeta, err := s.installer.listCatalogWithMeta(ctx)
	if err != nil {
		return nil, err
	}

	s.mu.RLock()
	opsSnapshot := make(map[string]ModelProgressEvent, len(s.activeOps))
	for k, v := range s.activeOps {
		opsSnapshot[k] = v
	}
	s.mu.RUnlock()

	out := make([]ModelViewItem, 0, len(items)+1)
	for _, item := range items {
		if s.dictation != nil && item.ID == wake.ModelID {
			continue
		}
		view := s.buildViewItem(item, extMeta[item.ID], opsSnapshot)
		if !advanced && !view.ApprovedForBasic {
			continue
		}
		out = append(out, view)
	}
	if s.dictation != nil {
		out = append(out, s.dictation.wakeLibraryDetail().ModelViewItem)
	}
	return out, nil
}

// GetModelDetail 返回单个模型的完整详情（含文件清单、校验摘要、许可与实时状态）。
func (s *ModelService) GetModelDetail(id string) (ModelDetail, error) {
	if s.isWakeModel(id) {
		return s.dictation.wakeLibraryDetail(), nil
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ModelDetail{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "模型 ID 不能为空"}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	items, extMeta, err := s.installer.listCatalogWithMeta(ctx)
	if err != nil {
		return ModelDetail{}, err
	}

	s.mu.RLock()
	opsSnapshot := make(map[string]ModelProgressEvent, len(s.activeOps))
	for k, v := range s.activeOps {
		opsSnapshot[k] = v
	}
	s.mu.RUnlock()

	for _, item := range items {
		if item.ID != id {
			continue
		}
		meta := extMeta[item.ID]
		view := s.buildViewItem(item, meta, opsSnapshot)
		detail := ModelDetail{
			ModelViewItem: view,
			Files:         make([]ModelFileEntry, 0, len(meta.Files)),
		}
		if meta.Version != item.Version || (s.runtime != nil && s.runtime.currentSnapshot().Ownership == OwnershipExternal) {
			// A locally bundled artifact may differ from the one a remote daemon serves.
			detail.SHA256 = ""
			detail.ArchiveSizeBytes = 0
			detail.SourceURL = ""
			return detail, nil
		}
		if meta.Archive != nil {
			detail.DownloadURL = meta.Archive.URL
			for _, c := range meta.Archive.Companions {
				detail.DownloadCompanions = append(detail.DownloadCompanions, ModelDownloadCompanion{RelativePath: c.RelativePath, URL: c.URL})
			}
		}
		var total int64
		for _, f := range meta.Files {
			detail.Files = append(detail.Files, ModelFileEntry{
				RelativePath: f.RelativePath,
				Size:         f.Size,
				SHA256:       f.SHA256,
			})
			total += f.Size
		}
		if total == 0 {
			total = view.ArchiveSizeBytes
		}
		detail.TotalFileBytes = total
		return detail, nil
	}

	return ModelDetail{}, &ServiceError{
		Code:    "NOT_FOUND",
		Message: fmt.Sprintf("未在目录中找到模型 %s", id),
	}
}

// GetModelStatus 查询单个模型的实时驻留状态与引用计数。
func (s *ModelService) GetModelStatus(id string) (ModelResidencyInfo, error) {
	if s.isWakeModel(id) {
		m := s.dictation.wakeLibraryDetail()
		return ModelResidencyInfo{
			ID: m.ID, Version: m.Version, Provider: m.Provider, Task: m.Task,
			Verification: m.Verification, Capabilities: m.Capabilities, State: m.State,
			RefCount: m.RefCount, ErrorCode: m.ErrorCode, Retryable: m.Retryable,
		}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.installer.GetModelStatus(ctx, id)
}

// InstallModel 校验许可确认后向 Daemon 发起异步安装，并通过 model.progress 推送进度。
func (s *ModelService) InstallModel(id string, acceptedLicense bool) (InstallOperationRef, error) {
	if s.isWakeModel(id) {
		return s.dictation.installWakeLibrary()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return s.installer.InstallModel(ctx, id, acceptedLicense)
}

// CancelInstall 取消正在进行的模型安装操作。
func (s *ModelService) CancelInstall(opID string) error {
	opID = strings.TrimSpace(opID)
	if s.dictation != nil && opID != "" {
		s.mu.RLock()
		active := s.activeOps[wake.ModelID]
		s.mu.RUnlock()
		if active.OperationID == opID {
			return s.dictation.cancelWakeLibrary(opID)
		}
	}
	return s.installer.CancelInstall(opID)
}

// LoadModel 将已安装的模型加载到内存；若服务端返回异步 operationId，则在 60s 内轮询直至完成或失败。
func (s *ModelService) LoadModel(id string) (ModelActionResult, error) {
	if s.isWakeModel(id) {
		return ModelActionResult{}, wakeLifecycleError()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ModelActionResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "模型 ID 不能为空"}
	}

	slots := s.modelTransitions()
	if _, busy := slots.LoadOrStore(id, struct{}{}); busy {
		return ModelActionResult{}, modelTransitionBusy()
	}
	defer slots.Delete(id)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	status, err := s.installer.GetModelStatus(ctx, id)
	if err != nil {
		return ModelActionResult{}, err
	}
	installedOnDisk, _, _ := inspectLocalModelCache(s.effectiveCacheDir(), status.ID, status.Version)
	if isUninstalledState(status.State) && !installedOnDisk {
		return ModelActionResult{}, &ServiceError{
			Code:      "NOT_INSTALLED",
			Message:   fmt.Sprintf("模型 %s 尚未下载，请先下载并校验", id),
			Retryable: false,
		}
	}
	if isLoadedState(status.State) {
		return ModelActionResult{
			ModelID: id,
			Action:  "load",
			State:   status.State,
		}, nil
	}

	opID, err := s.installer.LoadModel(ctx, id)
	if err != nil {
		return ModelActionResult{}, modelActionError(status.Task, err)
	}

	if opID == "" {
		if s.runtime != nil {
			_, _ = s.runtime.refreshSnapshot(ctx)
		}
		latestState := "READY"
		if st, stErr := s.installer.GetModelStatus(ctx, id); stErr == nil && st.State != "" {
			latestState = st.State
		}
		return ModelActionResult{
			ModelID: id,
			Action:  "load",
			State:   latestState,
		}, nil
	}

	// 推送加载中进度事件
	s.handleProgressEvent(ModelProgressEvent{
		OperationID: opID,
		ModelID:     id,
		Stage:       "loading",
		BytesDone:   0,
		BytesTotal:  -1,
		UpdatedAt:   time.Now(),
	})

	client, err := s.installer.resolveClient()
	if err != nil {
		se := normalizeToServiceError(err, "UNAVAILABLE", fmt.Sprintf("加载模型 %s 失败：无法连接 AI 服务", id))
		s.handleProgressEvent(ModelProgressEvent{
			OperationID: opID,
			ModelID:     id,
			Stage:       ModelStageFailed,
			Error:       se,
			UpdatedAt:   time.Now(),
		})
		return ModelActionResult{}, se
	}

	ticker := time.NewTicker(s.pollInterval)
	defer ticker.Stop()

	for {
		reqCtx, reqCancel := context.WithTimeout(ctx, 5*time.Second)
		opStatus, opErr := clientGetOperation(reqCtx, client, opID)
		reqCancel()

		if opErr == nil {
			switch strings.ToLower(strings.TrimSpace(opStatus.State)) {
			case "completed":
				s.handleProgressEvent(ModelProgressEvent{
					OperationID: opID,
					ModelID:     id,
					Stage:       ModelStageCompleted,
					UpdatedAt:   time.Now(),
				})
				if s.runtime != nil {
					_, _ = s.runtime.refreshSnapshot(ctx)
				}
				latestState := "READY"
				if st, stErr := s.installer.GetModelStatus(ctx, id); stErr == nil && st.State != "" {
					latestState = st.State
				}
				return ModelActionResult{
					ModelID:     id,
					Action:      "load",
					OperationID: opID,
					State:       latestState,
				}, nil
			case "failed":
				se := mapLoadFailureError(id, opStatus.ErrorCode)
				s.handleProgressEvent(ModelProgressEvent{
					OperationID: opID,
					ModelID:     id,
					Stage:       ModelStageFailed,
					Error:       se,
					UpdatedAt:   time.Now(),
				})
				return ModelActionResult{}, se
			case "canceled", "cancelled":
				se := &ServiceError{
					Code:      "CANCELLED",
					Message:   fmt.Sprintf("模型 %s 加载已取消", id),
					Retryable: true,
				}
				s.handleProgressEvent(ModelProgressEvent{
					OperationID: opID,
					ModelID:     id,
					Stage:       ModelStageCancelled,
					Error:       se,
					UpdatedAt:   time.Now(),
				})
				return ModelActionResult{}, se
			}
		} else if ctx.Err() == nil {
			var se *ServiceError
			if errors.As(opErr, &se) && se != nil && !se.Retryable {
				s.handleProgressEvent(ModelProgressEvent{
					OperationID: opID,
					ModelID:     id,
					Stage:       ModelStageFailed,
					Error:       se,
					UpdatedAt:   time.Now(),
				})
				return ModelActionResult{}, se
			}
		}

		select {
		case <-ctx.Done():
			se := &ServiceError{
				Code:      "DEADLINE_EXCEEDED",
				Message:   fmt.Sprintf("加载模型 %s 超时（60s），请检查服务日志或重试", id),
				Retryable: true,
			}
			s.handleProgressEvent(ModelProgressEvent{
				OperationID: opID,
				ModelID:     id,
				Stage:       ModelStageFailed,
				Error:       se,
				UpdatedAt:   time.Now(),
			})
			return ModelActionResult{}, se
		case <-ticker.C:
		}
	}
}

// GetAutoLoadModels 返回配置为启动时默认加载的模型 ID 列表。
func (s *ModelService) GetAutoLoadModels() []string {
	if s.preferences == nil {
		return nil
	}
	prefs, err := s.preferences.GetPreferences()
	if err != nil {
		return nil
	}
	return append([]string(nil), prefs.General.AutoLoadModels...)
}

// SetAutoLoadModel 设置或取消指定模型在 AI 服务连接后自动加载，并持久化到偏好设置。
func (s *ModelService) SetAutoLoadModel(id string, enabled bool) ([]string, error) {
	if s.isWakeModel(id) {
		return nil, wakeLifecycleError()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, &ServiceError{Code: "INVALID_ARGUMENT", Message: "模型 ID 不能为空"}
	}
	if s.preferences == nil {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "偏好设置服务未初始化"}
	}
	prefs, err := s.preferences.GetPreferences()
	if err != nil {
		return nil, err
	}

	next := make([]string, 0, len(prefs.General.AutoLoadModels)+1)
	found := false
	for _, item := range prefs.General.AutoLoadModels {
		if item == id {
			found = true
			if enabled {
				next = append(next, item)
			}
			continue
		}
		next = append(next, item)
	}
	if enabled && !found {
		next = append(next, id)
	}
	prefs.General.AutoLoadModels = next
	saved, err := s.preferences.SavePreferences(prefs)
	if err != nil {
		return nil, err
	}
	return append([]string(nil), saved.General.AutoLoadModels...), nil
}

// AutoLoadConfiguredModels 按配置在后台自动加载「磁盘已下载且尚未加载」的模型，单个失败不中断其他模型。
func (s *ModelService) AutoLoadConfiguredModels(ctx context.Context) {
	models := s.GetAutoLoadModels()
	if len(models) == 0 {
		return
	}
	for _, id := range models {
		if s.isWakeModel(id) {
			continue
		}
		if ctx != nil && ctx.Err() != nil {
			return
		}
		checkCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		st, err := s.installer.GetModelStatus(checkCtx, id)
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "[AutoLoad] 查询模型 %s 状态失败: %v\n", id, err)
			continue
		}
		if isLoadedState(st.State) || isBusyState(st.State) {
			continue
		}
		installedOnDisk, _, _ := inspectLocalModelCache(s.effectiveCacheDir(), st.ID, st.Version)
		if isUninstalledState(st.State) && !installedOnDisk {
			continue
		}
		if _, loadErr := s.LoadModel(id); loadErr != nil {
			fmt.Fprintf(os.Stderr, "[AutoLoad] 自动加载模型 %s 失败: %v\n", id, loadErr)
		}
	}
}

// UnloadModel 卸载空闲模型；若 RefCount > 0（存在活动 lease）则严禁卸载并返回 MODEL_IN_USE。
func (s *ModelService) UnloadModel(id string) (ModelActionResult, error) {
	if s.isWakeModel(id) {
		return ModelActionResult{}, wakeLifecycleError()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ModelActionResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "模型 ID 不能为空"}
	}

	slots := s.modelTransitions()
	if _, busy := slots.LoadOrStore(id, struct{}{}); busy {
		return ModelActionResult{}, modelTransitionBusy()
	}
	defer slots.Delete(id)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	status, err := s.installer.GetModelStatus(ctx, id)
	if err != nil {
		return ModelActionResult{}, err
	}
	if status.RefCount > 0 {
		return ModelActionResult{}, &ServiceError{
			Code:      "MODEL_IN_USE",
			Message:   fmt.Sprintf("模型 %s 正在被 %d 个活动任务占用，请结束任务后再卸载", id, status.RefCount),
			Retryable: false,
		}
	}
	if isBusyState(status.State) {
		return ModelActionResult{}, &ServiceError{
			Code:      "MODEL_IN_USE",
			Message:   fmt.Sprintf("模型 %s 当前处于 %s 状态，请等待操作完成后再卸载", id, status.State),
			Retryable: true,
		}
	}
	if !isLoadedState(status.State) {
		return ModelActionResult{
			ModelID: id,
			Action:  "unload",
			State:   status.State,
		}, nil
	}

	client, err := s.installer.resolveClient()
	if err != nil {
		return ModelActionResult{}, err
	}
	opID, err := client.UnloadModel(ctx, id)
	if err != nil {
		return ModelActionResult{}, modelActionError(status.Task, err)
	}
	if strings.TrimSpace(opID) == "" {
		// Older services can return the final state directly, without an operation ID.
		// Confirm with the same daemon before declaring the action complete.
		current, err := client.ModelStatus(ctx, id)
		if err != nil {
			return ModelActionResult{}, err
		}
		switch strings.ToUpper(strings.TrimSpace(current.State)) {
		case "ABSENT", "NOT_INSTALLED", "INSTALLED", "VERIFIED", "UNLOADED":
		default:
			return ModelActionResult{}, &ServiceError{Code: "UNAVAILABLE", Message: "未能确认卸载结果，请刷新模型状态", Retryable: true}
		}
	}

	if s.runtime != nil {
		_, _ = s.runtime.refreshSnapshot(ctx)
	}
	return ModelActionResult{
		ModelID:     id,
		Action:      "unload",
		OperationID: opID,
		State:       "unloaded",
	}, nil
}

// DeleteModel 将唤醒模型交给桌面监听器保护，其余守护进程模型按以下步骤删除。
// 1. 拒绝外部独立服务场景；
// 2. 删除前必须成功查询实时状态，查询失败（超时、断开、NOT_FOUND 等）原样拒绝，
// 不得调用 remove；RefCount > 0 或忙状态返回 MODEL_IN_USE 禁止删除；
// 3. 若已加载且无占用则先安全卸载，卸载后复查租约与状态，确认未加载且状态
// 可证明安全（VERIFIED/INSTALLED，或 ABSENT 但磁盘有权重文件）才执行 remove，
// 未知/空状态一律拒绝，避免误报成功；
// 4. 调用本机 `voxkite models remove <id> --model-cache <dir>` 通过 Core 文件锁安全删除，绝不暴力 rm -rf。
func (s *ModelService) DeleteModel(id string) (ModelDeleteResult, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return ModelDeleteResult{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "模型 ID 不能为空"}
	}

	if s.runtime != nil {
		snap := s.runtime.currentSnapshot()
		if snap.Ownership == OwnershipExternal {
			return ModelDeleteResult{}, &ServiceError{
				Code:      "FORBIDDEN",
				Message:   "当前连接的是外部独立服务，桌面端无权删除模型缓存",
				Retryable: false,
			}
		}
	}

	if s.dictation != nil && id == wake.ModelID {
		return s.dictation.deleteWakeLibrary()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	status, stErr := s.installer.GetModelStatus(ctx, id)
	if stErr != nil {
		// 删除前状态不可证明安全：保留具体错误（含 NOT_FOUND），不调用 remove。
		return ModelDeleteResult{}, stErr
	}
	version := status.Version
	if status.RefCount > 0 {
		return ModelDeleteResult{}, &ServiceError{
			Code:      "MODEL_IN_USE",
			Message:   fmt.Sprintf("模型 %s 正在被 %d 个活动租约占用，禁止删除", id, status.RefCount),
			Retryable: false,
		}
	}
	if isBusyState(status.State) {
		return ModelDeleteResult{}, &ServiceError{
			Code:      "MODEL_IN_USE",
			Message:   fmt.Sprintf("模型 %s 当前处于 %s 状态，禁止删除", id, status.State),
			Retryable: true,
		}
	}
	if isLoadedState(status.State) {
		if _, unloadErr := s.UnloadModel(id); unloadErr != nil {
			return ModelDeleteResult{}, unloadErr
		}
		// 卸载后必须复查租约与状态，确认已卸载且无占用才允许删除。
		checked, checkErr := s.installer.GetModelStatus(ctx, id)
		if checkErr != nil {
			return ModelDeleteResult{}, checkErr
		}
		if checked.Version != "" {
			version = checked.Version
		}
		if checked.RefCount > 0 {
			return ModelDeleteResult{}, &ServiceError{
				Code:      "MODEL_IN_USE",
				Message:   fmt.Sprintf("模型 %s 卸载后仍被 %d 个活动租约占用，禁止删除", id, checked.RefCount),
				Retryable: false,
			}
		}
		if isBusyState(checked.State) {
			return ModelDeleteResult{}, &ServiceError{
				Code:      "MODEL_IN_USE",
				Message:   fmt.Sprintf("模型 %s 卸载后处于 %s 状态，禁止删除", id, checked.State),
				Retryable: true,
			}
		}
		if isLoadedState(checked.State) {
			return ModelDeleteResult{}, &ServiceError{
				Code:      "MODEL_IN_USE",
				Message:   fmt.Sprintf("模型 %s 卸载后仍处于已加载状态（%s），已拒绝删除", id, checked.State),
				Retryable: true,
				Detail:    checked.State,
			}
		}
		status = checked
	}
	if safeErr := s.checkDeletableUnloadedStatus(status); safeErr != nil {
		return ModelDeleteResult{}, safeErr
	}

	args := []string{"models", "remove", id, "--format", "json"}
	if version != "" {
		args = append(args, "--version", version)
	}
	if s.catalogPath != "" {
		args = append(args, "--catalog", s.catalogPath)
	}
	if cacheDir := s.effectiveCacheDir(); cacheDir != "" {
		args = append(args, "--model-cache", cacheDir)
	}

	out, runErr := s.removeRunner(ctx, s.voxkiteBinary, args)
	if runErr != nil {
		return ModelDeleteResult{}, mapRemoveCommandError(id, out, runErr)
	}

	res := ModelDeleteResult{
		ModelID: id,
		Version: version,
		Removed: true,
	}
	var parsed struct {
		ID      string `json:"id"`
		Version string `json:"version"`
		Removed bool   `json:"removed"`
	}
	if json.Unmarshal(out, &parsed) == nil && parsed.ID != "" {
		res.ModelID = parsed.ID
		if parsed.Version != "" {
			res.Version = parsed.Version
		}
		res.Removed = parsed.Removed
	}

	if s.runtime != nil {
		_, _ = s.runtime.refreshSnapshot(ctx)
	}
	return res, nil
}

// checkDeletableUnloadedStatus 校验已确认未加载的模型状态是否可证明安全删除。
// VERIFIED/INSTALLED（Core 已安装未加载）可删；ABSENT/NOT_INSTALLED 仅在磁盘
// 存在权重文件时可删（Core 内存表与磁盘不一致），否则按未安装返回 NOT_FOUND；
// 未知/空状态无法证明安全，返回 UNAVAILABLE 拒绝删除。
func (s *ModelService) checkDeletableUnloadedStatus(status ModelResidencyInfo) error {
	switch strings.ToUpper(strings.TrimSpace(status.State)) {
	case "VERIFIED", "INSTALLED":
		return nil
	case "ABSENT", "NOT_INSTALLED":
		if installed, _, _ := inspectLocalModelCache(s.effectiveCacheDir(), status.ID, status.Version); installed {
			return nil
		}
		return &ServiceError{
			Code:      "NOT_FOUND",
			Message:   fmt.Sprintf("模型 %s 尚未安装到本地缓存", status.ID),
			Retryable: false,
		}
	default:
		return &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   fmt.Sprintf("无法确认模型 %s 的本地状态，已拒绝删除", status.ID),
			Retryable: true,
			Detail:    status.State,
		}
	}
}

// GetResourceOverview 实时返回 Daemon + Worker 驻留模型数、活动任务数、音频预算与空闲可释放模型数。
func (s *ModelService) GetResourceOverview() (ResourceOverview, error) {
	if s.runtime == nil {
		return ResourceOverview{}, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "未配置运行时服务",
			Retryable: false,
		}
	}

	snap := s.runtime.Snapshot()
	overview := ResourceOverview{
		ConnState:       snap.ConnState,
		Ownership:       snap.Ownership,
		Endpoint:        snap.Endpoint,
		Healthy:         snap.Healthy,
		Ready:           snap.Ready,
		CPUPercent:      snap.Resources.CPUPercent,
		MemoryBytes:     snap.Resources.MemoryBytes,
		ActiveTasks:     snap.Resources.ActiveTasks,
		LoadedModels:    snap.Resources.LoadedModels,
		AudioBudget:     snap.Resources.AudioBudget,
		PerformanceMode: snap.Resources.PerformanceMode,
		IdleModelIDs:    make([]string, 0),
		InUseModelIDs:   make([]string, 0),
		CollectedAt:     snap.Resources.CollectedAt,
	}
	if overview.CollectedAt.IsZero() {
		overview.CollectedAt = time.Now()
	}

	loadedCount := 0
	for _, m := range snap.Models {
		if !isLoadedState(m.State) {
			continue
		}
		loadedCount++
		if m.RefCount > 0 {
			overview.InUseModels++
			overview.InUseModelIDs = append(overview.InUseModelIDs, m.ID)
		} else {
			overview.IdleLoadedModels++
			overview.IdleModelIDs = append(overview.IdleModelIDs, m.ID)
		}
	}
	if loadedCount > 0 {
		overview.LoadedModels = loadedCount
	}

	return overview, nil
}

// ReleaseIdleModels 复用 RuntimeService.ReleaseIdleModels 仅卸载无 lease 的空闲模型。
func (s *ModelService) ReleaseIdleModels() (ReleaseIdleResult, error) {
	if s.runtime == nil {
		return ReleaseIdleResult{}, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "未配置运行时服务",
			Retryable: false,
		}
	}
	return s.runtime.ReleaseIdleModels()
}

func (s *ModelService) buildViewItem(
	item CatalogModelItem,
	meta catalogJSONEntry,
	ops map[string]ModelProgressEvent,
) ModelViewItem {
	installedOnDisk, localPath, diskSizeBytes := inspectLocalModelCache(s.effectiveCacheDir(), item.ID, item.Version)
	downloadable := meta.Archive != nil && strings.TrimSpace(meta.Archive.URL) != "" && item.Verification != "blocked" && meta.Version == item.Version
	autoLoad := false
	for _, configuredID := range s.GetAutoLoadModels() {
		if configuredID == item.ID {
			autoLoad = true
			break
		}
	}

	allowed := false
	if s.runtime != nil {
		s.runtime.mu.RLock()
		if s.runtime.snapshot.Ownership == OwnershipManaged && item.Verification != "verified" {
			downloadable = false
		}
		allowed = s.runtime.snapshot.Ownership == OwnershipManaged && s.runtime.allowLocalUnverified && item.Verification != "blocked"
		s.runtime.mu.RUnlock()
	}
	view := ModelViewItem{
		LocalStartupAllowed:  allowed,
		CatalogModelItem:     item,
		LocalParakeetEnabled: item.ID == parakeetModelID && s.runtime != nil && s.runtime.isLocalParakeetActive(),
		AbilityGroup:         mapTaskToAbilityGroup(item.Task),
		ApprovedForBasic:     isApprovedForBasic(item),
		DefaultForAbility:    isDefaultForAbility(item.ID),
		NativeCompat:         append([]string(nil), meta.NativeCompat...),
		SourceCommit:         meta.SourceCommit,
		VerifiedAt:           meta.VerifiedAt,
		VerifiedBy:           meta.VerifiedBy,
		InstalledOnDisk:      installedOnDisk,
		LocalPath:            localPath,
		DiskSizeBytes:        diskSizeBytes,
		Downloadable:         downloadable,
		LeaseProtected:       item.RefCount > 0,
		AutoLoad:             autoLoad,
	}

	if op, ok := ops[item.ID]; ok {
		cp := op
		view.ActiveOperation = &cp
	} else if opID, exists := s.findInstallerOpID(item.ID); exists {
		if ev, ok := s.installer.GetOperation(opID); ok {
			cp := ev
			view.ActiveOperation = &cp
		}
	}

	isBusy := isBusyState(item.State)
	isLoaded := isLoadedState(item.State)

	// Core /v1/models/{id}/status 仅查询内存生命周期表，未加载的模型常返回 ABSENT；
	// 若本地磁盘目录已有完整权重文件，则应准确识别为 INSTALLED（已下载）。
	if isUninstalledState(item.State) && installedOnDisk {
		view.State = "INSTALLED"
		view.CanLoad = item.Verification != "blocked"
		view.CanUnload = false
		view.CanDelete = true
		view.LeaseProtected = false
		return view
	}

	isInstalled := !isUninstalledState(item.State)
	view.CanLoad = item.Verification != "blocked" && isInstalled && !isLoaded && !isBusy
	view.CanUnload = isLoaded && item.RefCount == 0
	view.CanDelete = isInstalled && item.RefCount == 0 && !isBusy

	return view
}

func (s *ModelService) effectiveCacheDir() string {
	s.mu.RLock()
	dir := strings.TrimSpace(s.modelCacheDir)
	s.mu.RUnlock()
	if dir != "" {
		return dir
	}
	if s.runtime != nil {
		return s.runtime.GetModelCacheDir()
	}
	return resolveModelCacheDir()
}

// inspectLocalModelCache 检测本地模型缓存目录是否存在非空模型权重文件。
// 优先检查 <cacheDir>/<modelID>/<version>，并兜底兼容 <cacheDir>/<modelID>。
// 忽略 .lock / .tmp 及隐藏临时文件。
func inspectLocalModelCache(cacheDir, modelID, version string) (bool, string, int64) {
	cacheDir = strings.TrimSpace(cacheDir)
	modelID = strings.TrimSpace(modelID)
	version = strings.TrimSpace(version)
	if cacheDir == "" || modelID == "" {
		return false, "", 0
	}

	candidates := make([]string, 0, 2)
	if version != "" {
		candidates = append(candidates, filepath.Join(cacheDir, modelID, version))
	}
	flatDir := filepath.Join(cacheDir, modelID)
	candidates = append(candidates, flatDir)

	for _, dir := range candidates {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		var totalSize int64
		var fileCount int
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil || d == nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				// The flat fallback must not count other versions or staging directories.
				if path != dir && (dir == flatDir || isIgnoredCacheFile(name)) {
					return filepath.SkipDir
				}
				return nil
			}
			if isIgnoredCacheFile(name) {
				return nil
			}
			fi, statErr := d.Info()
			if statErr != nil || !fi.Mode().IsRegular() || fi.Size() <= 0 {
				return nil
			}
			fileCount++
			totalSize += fi.Size()
			return nil
		})
		if fileCount > 0 && totalSize > 0 {
			return true, dir, totalSize
		}
	}
	return false, "", 0
}

func isIgnoredCacheFile(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	lower := strings.ToLower(name)
	return strings.HasSuffix(lower, ".lock") || strings.HasSuffix(lower, ".tmp") || strings.HasSuffix(lower, ".part") || strings.HasSuffix(lower, ".partial")
}

func (s *ModelService) findInstallerOpID(modelID string) (string, bool) {
	if s.installer == nil {
		return "", false
	}
	s.installer.mu.RLock()
	defer s.installer.mu.RUnlock()
	id, ok := s.installer.opsByModel[modelID]
	return id, ok
}

func isUninstalledState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "", "ABSENT", "NOT_INSTALLED", "UNKNOWN":
		return true
	default:
		return false
	}
}

func isLoadedState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "READY", "LOADED":
		return true
	default:
		return false
	}
}

func isBusyState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "LOADING", "UNLOADING", "DOWNLOADING", "VERIFYING":
		return true
	default:
		return false
	}
}

func mapTaskToAbilityGroup(task string) string {
	switch strings.ToLower(strings.TrimSpace(task)) {
	case "asr", "vad":
		return AbilityASRVAD
	case "tts":
		return AbilityTTS
	case "llm", "text", "rewrite", "punctuation":
		return AbilityText
	case "embedding":
		return AbilityEmbedding
	default:
		return AbilityText
	}
}

// isApprovedForBasic 严格遵循 D00 §1.5 准入矩阵：
// 普通模式仅展示 verified 且已批准的制品，禁止任何 unverified 候选进入默认推荐列表。
func isApprovedForBasic(item CatalogModelItem) bool {
	if item.Verification != "verified" {
		return false
	}
	switch item.ID {
	case "silero-vad",
		"sensevoice-int8",
		"kokoro-int8-multi-lang-v1_1", "kokoro-multi-lang-v1_1",
		"qwen3-0.6b-q4-k-m",
		"qwen2.5-0.5b-instruct-q4-k-m",
		"qwen3-0.6b-q8_0":
		return true
	default:
		return false
	}
}

func isDefaultForAbility(id string) bool {
	switch id {
	case "silero-vad", "sensevoice-int8", "kokoro-int8-multi-lang-v1_1", "qwen3-0.6b-q4-k-m":
		return true
	default:
		return false
	}
}

func defaultModelRemoveRunner(ctx context.Context, binary string, args []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	return cmd.CombinedOutput()
}

func mapRemoveCommandError(id string, out []byte, err error) *ServiceError {
	text := strings.TrimSpace(string(out))
	lower := strings.ToLower(text)
	switch {
	case strings.Contains(lower, "lock") || strings.Contains(lower, "in use") || strings.Contains(lower, "busy"):
		return &ServiceError{
			Code:      "MODEL_IN_USE",
			Message:   fmt.Sprintf("模型 %s 缓存正被其他进程或任务锁定，无法删除", id),
			Retryable: true,
			Detail:    text,
		}
	case strings.Contains(lower, "not found") || strings.Contains(lower, "model_not_found") || strings.Contains(lower, "not in the catalog") || strings.Contains(lower, "not installed"):
		return &ServiceError{
			Code:      "NOT_FOUND",
			Message:   fmt.Sprintf("未找到模型 %s 或其缓存记录", id),
			Retryable: false,
			Detail:    text,
		}
	case strings.Contains(lower, "permission") || strings.Contains(lower, "denied"):
		return &ServiceError{
			Code:      "FORBIDDEN",
			Message:   fmt.Sprintf("没有权限删除模型 %s 的缓存文件", id),
			Retryable: false,
			Detail:    text,
		}
	default:
		detail := text
		if detail == "" {
			detail = err.Error()
		}
		return &ServiceError{
			Code:      "INTERNAL",
			Message:   fmt.Sprintf("安全删除模型 %s 失败", id),
			Retryable: false,
			Detail:    detail,
		}
	}
}

// Acquire before checking residency, otherwise a stale snapshot can
// turn the opposite action into a false success. Different IDs are independent.
func (s *ModelService) modelTransitions() *sync.Map {
	if s.runtime != nil {
		return &s.runtime.modelTransitions
	}
	return &s.transitions
}

func modelTransitionBusy() *ServiceError {
	return &ServiceError{Code: "MODEL_IN_USE", Message: "模型正在使用、加载或卸载，请稍后重试", Retryable: true}
}

func modelActionError(task string, err error) error {
	if task != "llm" {
		return err
	}
	var se *ServiceError
	if errors.As(err, &se) && (se.Code == "MODEL_NOT_READY" || se.Code == "MODEL_IN_USE" || se.Code == "BUSY") {
		return modelTransitionBusy()
	}
	return err
}

func mapLoadFailureError(id, errorCode string) *ServiceError {
	code := strings.TrimSpace(errorCode)
	if code == "" {
		code = "LOAD_FAILED"
	}
	return &ServiceError{
		Code:      code,
		Message:   fmt.Sprintf("加载模型 %s 失败（%s）", id, code),
		Retryable: true,
	}
}

func normalizeToServiceError(err error, fallbackCode, fallbackMsg string) *ServiceError {
	var se *ServiceError
	if errors.As(err, &se) && se != nil {
		return se
	}
	return &ServiceError{
		Code:      fallbackCode,
		Message:   fallbackMsg,
		Retryable: true,
		Detail:    err.Error(),
	}
}
