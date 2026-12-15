package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 模型安装进度阶段常量（与前端及 D00 §4.2 model.progress 契约一致）。
const (
	ModelStageQueued      = "queued"
	ModelStageDownloading = "downloading"
	ModelStageVerifying   = "verifying"
	ModelStageCompleted   = "completed"
	ModelStageFailed      = "failed"
	ModelStageCancelled   = "cancelled"
)

// CatalogModelItem 聚合了 Daemon 模型目录摘要、驻留状态与 catalog.json 许可准入策略。
type CatalogModelItem struct {
	ID                     string              `json:"id"`
	InstallBytes           int64               `json:"installBytes,omitempty"`
	CanDownload            bool                `json:"canDownload"`
	SupportsKit            bool                `json:"supportsKit"`
	KitProgress            *ModelProgressEvent `json:"kitProgress,omitempty"`
	diskInstalled          bool
	Version                string     `json:"version"`
	Provider               string     `json:"provider"`
	Task                   string     `json:"task"`
	Format                 string     `json:"format,omitempty"`
	Quantization           string     `json:"quantization,omitempty"`
	Verification           string     `json:"verification"`
	Capabilities           []string   `json:"capabilities"`
	License                string     `json:"license"`
	LicenseURL             string     `json:"licenseUrl,omitempty"`
	CommercialUse          string     `json:"commercialUse"`
	Redistribution         string     `json:"redistribution"`
	SourceURL              string     `json:"sourceUrl,omitempty"`
	ArchiveSizeBytes       int64      `json:"archiveSizeBytes"`
	SHA256                 string     `json:"sha256,omitempty"`
	State                  string     `json:"state"`
	RefCount               int        `json:"refCount"`
	LoadedAt               *time.Time `json:"loadedAt,omitempty"`
	LastUsed               *time.Time `json:"lastUsed,omitempty"`
	ErrorCode              string     `json:"errorCode,omitempty"`
	Retryable              *bool      `json:"retryable,omitempty"`
	Recommended            bool       `json:"recommended"`
	RequiredForOnboarding  bool       `json:"requiredForOnboarding"`
	RequiresLicenseConfirm bool       `json:"requiresLicenseConfirm"`
	CommercialWarning      bool       `json:"commercialWarning"`
	BlockedReason          string     `json:"blockedReason,omitempty"`
}

// ModelProgressEvent 对应 Wails 事件 `model.progress` 的载荷。
// 当后端无法提供精确字节数时，BytesTotal 固定为 -1，前端据此显示不定进度。
type ModelProgressEvent struct {
	OperationID string        `json:"operationId"`
	ModelID     string        `json:"modelId"`
	Stage       string        `json:"stage"`
	Cancelable  bool          `json:"cancelable"`
	BytesDone   int64         `json:"bytesDone"`
	BytesTotal  int64         `json:"bytesTotal"`
	Error       *ServiceError `json:"error,omitempty"`
	UpdatedAt   time.Time     `json:"updatedAt"`
}

// InstallOperationRef 是触发异步模型安装后返回的句柄。
type InstallOperationRef struct {
	OperationID string `json:"operationId"`
	ModelID     string `json:"modelId"`
	Stage       string `json:"stage"`
}

// ModelInstallerOptions 配置公共模型安装器。
type ModelInstallerOptions struct {
	Runtime        *RuntimeService
	ClientProvider func() (*RuntimeClient, error)
	CatalogPath    string
	PollInterval   time.Duration
	OnProgress     func(ModelProgressEvent)
}

type activeModelOp struct {
	opID      string
	modelID   string
	client    *RuntimeClient
	cancel    context.CancelFunc
	lastEvent ModelProgressEvent
}

// ModelInstaller 为 D02 首次使用向导与 D07 模型管理提供公共目录查询、许可门禁、
// 真实异步下载/轮询及进度事件推送能力。
type ModelInstaller struct {
	runtime        *RuntimeService
	clientProvider func() (*RuntimeClient, error)
	catalogPath    string
	pollInterval   time.Duration

	startMu    sync.Mutex
	mu         sync.RWMutex
	onProgress func(ModelProgressEvent)
	opsByID    map[string]*activeModelOp
	opsByModel map[string]string
	wg         sync.WaitGroup
}

// NewModelInstaller 创建公共模型安装器实例。
func NewModelInstaller(opts ModelInstallerOptions) *ModelInstaller {
	interval := opts.PollInterval
	if interval <= 0 {
		interval = 350 * time.Millisecond
	}
	return &ModelInstaller{
		runtime:        opts.Runtime,
		clientProvider: opts.ClientProvider,
		catalogPath:    opts.CatalogPath,
		pollInterval:   interval,
		onProgress:     opts.OnProgress,
		opsByID:        make(map[string]*activeModelOp),
		opsByModel:     make(map[string]string),
	}
}

// SetProgressCallback 设置 model.progress 事件回调。
func (m *ModelInstaller) SetProgressCallback(cb func(ModelProgressEvent)) {
	m.mu.Lock()
	m.onProgress = cb
	m.mu.Unlock()
}

// Wait 等待所有后台轮询协程退出（主要用于测试清理）。
func (m *ModelInstaller) Wait() {
	m.wg.Wait()
}

// ListCatalog 聚合 Daemon 的 /v1/models、/v1/models/{id}/status 与本地 catalog.json 许可策略。
func (m *ModelInstaller) ListCatalog(ctx context.Context) ([]CatalogModelItem, error) {
	client, err := m.resolveClient()
	if err != nil {
		return nil, err
	}

	models, err := client.ListModels(ctx)
	if err != nil {
		return nil, err
	}

	inv := client.inventory(ctx)
	for modelID, opID := range inv.Active {
		if opID != "" && (modelID == dictationKitID || inv.Items[modelID].Version != "") {
			m.track(client, modelID, opID)
		}
	}
	catalogMeta := m.loadCatalogMeta()
	out := make([]CatalogModelItem, 0, len(models))

	for _, summary := range models {
		item := CatalogModelItem{
			ID:           summary.ID,
			Version:      summary.Version,
			Provider:     summary.Provider,
			Task:         summary.Task,
			Verification: summary.Verification,
			Capabilities: append([]string{}, summary.Capabilities...),
			State:        summary.State,
		}

		// 查询真实驻留/安装状态（Admin Scope）。
		if status, stErr := client.ModelStatus(ctx, summary.ID); stErr == nil {
			item.State = status.State
			item.RefCount = status.RefCount
			item.LoadedAt = status.LoadedAt
			item.LastUsed = status.LastUsed
			item.ErrorCode = status.ErrorCode
			item.Retryable = status.Retryable
		}

		if meta, ok := catalogMeta[summary.ID]; ok {
			applyCatalogMetadata(&item, meta)
		} else {
			applyFallbackMetadata(&item)
		}

		// 严格遵循 D00 §1.5 准入矩阵计算推荐与许可确认策略。
		applyAdmissionPolicy(&item)
		item.CanDownload = item.Verification == "verified" && item.ArchiveSizeBytes > 0
		if fact, ok := inv.Items[item.ID]; ok && fact.Version == item.Version {
			item.CanDownload = fact.Downloadable && item.Verification != "blocked"
			item.diskInstalled = fact.Installed
			item.InstallBytes = fact.Size
			item.ArchiveSizeBytes = fact.Transfer
			item.State = inv.state(item.ID, item.Version, item.State)
			item.SupportsKit = item.Recommended
			if item.SupportsKit {
				if progress, found := m.GetOperation(inv.Active[dictationKitID]); found {
					item.KitProgress = &progress
				}
			}
		}
		out = append(out, item)
	}

	return out, nil
}

// RecommendedModels 仅返回适合首次启动语音识别的已验证（verified）推荐模型清单。
// 严禁包含任何 unverified 模型，也不强制下载 TTS/LLM/Embedding 模型。
func (m *ModelInstaller) RecommendedModels(ctx context.Context) ([]CatalogModelItem, error) {
	all, err := m.ListCatalog(ctx)
	if err != nil {
		return nil, err
	}
	recommended := make([]CatalogModelItem, 0, 2)
	for _, item := range all {
		if item.Verification != "verified" {
			continue
		}
		if !item.Recommended {
			continue
		}
		recommended = append(recommended, item)
	}
	return recommended, nil
}

// GetModelStatus 查询单个模型的真实驻留状态。
func (m *ModelInstaller) GetModelStatus(ctx context.Context, id string) (ModelResidencyInfo, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return ModelResidencyInfo{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "模型 ID 不能为空"}
	}
	client, err := m.resolveClient()
	if err != nil {
		return ModelResidencyInfo{}, err
	}
	models, err := client.ListModels(ctx)
	if err != nil {
		return ModelResidencyInfo{}, err
	}
	var base *ModelResidencyInfo
	for i := range models {
		if models[i].ID == id {
			base = &models[i]
			break
		}
	}
	if base == nil {
		return ModelResidencyInfo{}, &ServiceError{Code: "NOT_FOUND", Message: fmt.Sprintf("未在目录中找到模型 %s", id)}
	}
	status, err := client.ModelStatus(ctx, id)
	if err != nil {
		return ModelResidencyInfo{}, err
	}
	base.State = client.inventory(ctx).state(base.ID, base.Version, status.State)
	base.RefCount = status.RefCount
	base.LoadedAt = status.LoadedAt
	base.LastUsed = status.LastUsed
	base.ErrorCode = status.ErrorCode
	base.Retryable = status.Retryable
	return *base, nil
}

// InstallModel 执行许可门禁校验并向 Daemon 发起真实异步下载，随后轮询进度并推送 model.progress。
func (m *ModelInstaller) InstallModel(ctx context.Context, id string, acceptedLicense bool) (InstallOperationRef, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return InstallOperationRef{}, &ServiceError{Code: "INVALID_ARGUMENT", Message: "模型 ID 不能为空"}
	}

	catalog, err := m.ListCatalog(ctx)
	if err != nil {
		return InstallOperationRef{}, err
	}
	var target *CatalogModelItem
	for i := range catalog {
		if catalog[i].ID == id {
			target = &catalog[i]
			break
		}
	}
	if id == dictationKitID {
		needed := map[string]bool{"silero-vad": true, "sensevoice-int8": true}
		for i := range catalog {
			item := &catalog[i]
			if needed[item.ID] && item.SupportsKit && item.Recommended && item.CanDownload {
				delete(needed, item.ID)
			}
		}
		if len(needed) != 0 {
			return InstallOperationRef{}, &ServiceError{Code: "FORBIDDEN", Message: "请检查本地服务版本与模型下载许可"}
		}
		target = &CatalogModelItem{ID: id, License: "Silero VAD / SenseVoice", CanDownload: true}
	}
	if target == nil {
		return InstallOperationRef{}, &ServiceError{Code: "NOT_FOUND", Message: fmt.Sprintf("模型 %s 不在受信任目录中", id)}
	}

	// 准入与许可确认门禁：
	// 1) 若模型为 unverified 且未勾选确认，或本身需确认许可而用户未勾选，一律拒绝返回 LICENSE_NOT_ACCEPTED。
	// 2) 为防止静默下载，要求安装前显式确认许可（acceptedLicense == true）。
	if !acceptedLicense {
		return InstallOperationRef{}, &ServiceError{
			Code:      "LICENSE_NOT_ACCEPTED",
			Message:   fmt.Sprintf("安装模型 %s 前必须先确认许可协议（%s）", target.ID, target.License),
			Retryable: false,
		}
	}

	if !target.CanDownload {
		return InstallOperationRef{}, &ServiceError{Code: "FORBIDDEN", Message: "当前目录策略不允许下载此模型"}
	}
	m.startMu.Lock()
	defer m.startMu.Unlock()
	// 若当前模型已有活跃下载，直接返回现有句柄避免重复触发。
	m.mu.Lock()
	if existingID, ok := m.opsByModel[id]; ok {
		if op, exists := m.opsByID[existingID]; exists && !isTerminalStage(op.lastEvent.Stage) {
			ref := InstallOperationRef{
				OperationID: op.opID,
				ModelID:     id,
				Stage:       op.lastEvent.Stage,
			}
			m.mu.Unlock()
			return ref, nil
		}
	}
	m.mu.Unlock()

	client, err := m.resolveClient()
	if err != nil {
		return InstallOperationRef{}, err
	}

	if m.runtime != nil && m.runtime.Snapshot().Ownership == OwnershipManaged {
		if available, _ := probeDiskSpace(m.runtime.GetModelCacheDir()); available != nil {
			var required int64
			for _, it := range catalog {
				if it.diskInstalled || !(it.ID == id || id == dictationKitID && it.SupportsKit) {
					continue
				}
				// With a serial installer this is deliberately conservative: archive,
				// staging payload, plus free room for metadata and filesystem overhead.
				for _, size := range []int64{it.ArchiveSizeBytes, it.InstallBytes} {
					if size > 0 {
						if size > *available-required {
							return InstallOperationRef{}, &ServiceError{Code: "DISK_FULL", Message: "可用空间不足，请清理磁盘或更改模型目录"}
						}
						required += size
					}
				}
			}
			if required > 0 && *available-required < 128<<20 {
				return InstallOperationRef{}, &ServiceError{Code: "DISK_FULL", Message: "可用空间不足，请清理磁盘或更改模型目录"}
			}
		}
	}
	opID, err := clientDownloadModel(ctx, client, id)
	if err != nil {
		return InstallOperationRef{}, err
	}

	return m.track(client, id, opID), nil
}

func (m *ModelInstaller) track(client *RuntimeClient, id, opID string) InstallOperationRef {
	m.mu.Lock()
	if old, ok := m.opsByID[opID]; ok && !(old.lastEvent.Stage == ModelStageFailed && old.lastEvent.Error != nil && old.lastEvent.Error.Retryable) {
		ref := InstallOperationRef{OperationID: opID, ModelID: id, Stage: old.lastEvent.Stage}
		m.mu.Unlock()
		return ref
	}
	if prev := m.opsByID[m.opsByModel[id]]; prev != nil {
		prev.cancel()
	}
	for key, old := range m.opsByID {
		if isTerminalStage(old.lastEvent.Stage) && time.Since(old.lastEvent.UpdatedAt) > 10*time.Minute {
			delete(m.opsByID, key)
		}
	}
	pollCtx, cancel := context.WithCancel(context.Background())
	initial := ModelProgressEvent{
		OperationID: opID,
		ModelID:     id,
		Stage:       ModelStageQueued,
		BytesDone:   0,
		BytesTotal:  -1,
		UpdatedAt:   time.Now(),
	}

	op := &activeModelOp{
		opID:    opID,
		modelID: id,
		cancel:  cancel, client: client,
		lastEvent: initial,
	}

	m.opsByID[opID] = op
	m.opsByModel[id] = opID
	m.wg.Add(1)
	m.mu.Unlock()

	m.emitProgress(initial)

	go m.pollOperation(pollCtx, client, op)

	return InstallOperationRef{
		OperationID: opID,
		ModelID:     id,
		Stage:       ModelStageQueued,
	}
}

// CancelInstall only requests cancellation. Poll until the daemon has stopped
// writing, released locks and confirmed the real terminal state.
func (m *ModelInstaller) CancelInstall(opID string) error {
	opID = strings.TrimSpace(opID)
	if opID == "" {
		return &ServiceError{Code: "INVALID_ARGUMENT", Message: "操作 ID 不能为空"}
	}
	m.mu.RLock()
	op, ok := m.opsByID[opID]
	if !ok {
		m.mu.RUnlock()
		return &ServiceError{Code: "NOT_FOUND", Message: "未找到安装操作"}
	}
	if isTerminalStage(op.lastEvent.Stage) {
		m.mu.RUnlock()
		return nil
	}
	client := op.client
	m.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return client.doJSON(ctx, http.MethodPost, "/v1/operations/"+url.PathEscape(opID)+"/cancel", client.tokens.Admin, nil)
}

// GetOperation 查询本地记录的操作最新进度事件。
func (m *ModelInstaller) GetOperation(opID string) (ModelProgressEvent, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	op, ok := m.opsByID[opID]
	if !ok {
		return ModelProgressEvent{}, false
	}
	return op.lastEvent, true
}

// LoadModel 触发 Daemon 异步加载模型（供 D07 与首次体验复用）。
func (m *ModelInstaller) LoadModel(ctx context.Context, id string) (string, error) {
	client, err := m.resolveClient()
	if err != nil {
		return "", err
	}
	return clientLoadModel(ctx, client, id)
}

// UnloadModel 触发 Daemon 卸载模型（供 D07 复用）。
func (m *ModelInstaller) UnloadModel(ctx context.Context, id string) (string, error) {
	client, err := m.resolveClient()
	if err != nil {
		return "", err
	}
	return client.UnloadModel(ctx, id)
}

func (m *ModelInstaller) pollOperation(ctx context.Context, client *RuntimeClient, op *activeModelOp) {
	defer m.wg.Done()
	defer op.cancel()
	failures := 0
	ticker := time.NewTicker(m.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			reqCtx, reqCancel := context.WithTimeout(ctx, 5*time.Second)
			status, err := clientGetOperation(reqCtx, client, op.opID)
			reqCancel()

			if ctx.Err() != nil {
				return
			}

			if err != nil {
				// 瞬时错误不立即终止，除非明确为不可重试错误。
				var se *ServiceError
				failures++
				if failures >= 8 || (errors.As(err, &se) && se != nil && !se.Retryable) {
					if se == nil {
						se = &ServiceError{Code: "UNAVAILABLE", Message: "暂时无法获取下载状态，请刷新模型管理", Retryable: true}
					}
					m.finishOperation(op, ModelProgressEvent{
						OperationID: op.opID,
						ModelID:     op.modelID,
						Stage:       ModelStageFailed,
						BytesDone:   op.lastEvent.BytesDone,
						BytesTotal:  -1,
						Error:       se,
						UpdatedAt:   time.Now(),
					})
					return
				}
				continue
			}

			failures = 0
			ev := mapOperationToProgress(op.opID, op.modelID, status)
			if isTerminalStage(ev.Stage) {
				m.finishOperation(op, ev)
				return
			}

			m.mu.Lock()
			if m.opsByModel[op.modelID] != op.opID || isTerminalStage(op.lastEvent.Stage) {
				m.mu.Unlock()
				return
			}
			changed := op.lastEvent.Stage != ev.Stage || op.lastEvent.BytesDone != ev.BytesDone || op.lastEvent.BytesTotal != ev.BytesTotal || op.lastEvent.Cancelable != ev.Cancelable
			op.lastEvent = ev
			m.mu.Unlock()

			if changed {
				m.emitProgress(ev)
			}
		}
	}
}

func (m *ModelInstaller) finishOperation(op *activeModelOp, ev ModelProgressEvent) {
	m.mu.Lock()
	if m.opsByModel[op.modelID] != op.opID || isTerminalStage(op.lastEvent.Stage) {
		m.mu.Unlock()
		return
	}
	op.lastEvent = ev
	if m.opsByModel[op.modelID] == op.opID {
		delete(m.opsByModel, op.modelID)
	}
	m.mu.Unlock()
	m.emitProgress(ev)
}

func (m *ModelInstaller) emitProgress(ev ModelProgressEvent) {
	m.mu.RLock()
	cb := m.onProgress
	m.mu.RUnlock()
	if cb != nil {
		cb(ev)
	}
}

func (m *ModelInstaller) resolveClient() (*RuntimeClient, error) {
	if m.clientProvider != nil {
		c, err := m.clientProvider()
		if err != nil {
			return nil, err
		}
		if c == nil {
			return nil, &ServiceError{Code: "UNAVAILABLE", Message: "本地 AI 服务客户端未就绪", Retryable: true}
		}
		return c, nil
	}
	if m.runtime != nil {
		m.runtime.mu.RLock()
		c := m.runtime.client
		m.runtime.mu.RUnlock()
		if c != nil {
			return c, nil
		}
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "本地 AI 服务尚未连接，请先启动或连接服务", Retryable: true}
	}
	return nil, &ServiceError{Code: "UNAVAILABLE", Message: "未配置运行时服务", Retryable: false}
}

type catalogJSONEntry struct {
	ID             string `json:"id"`
	Format         string `json:"format"`
	Quantization   string `json:"quantization"`
	License        string `json:"license"`
	LicenseURL     string `json:"license_url"`
	Redistribution string `json:"redistribution"`
	CommercialUse  string `json:"commercial_use"`
	SourceURL      string `json:"source_url"`
	BlockedReason  string `json:"blocked_reason,omitempty"`
	Archive        *struct {
		Size   int64  `json:"size"`
		SHA256 string `json:"sha256"`
	} `json:"archive,omitempty"`
	Files []struct {
		Size int64 `json:"size"`
	} `json:"files"`
}

func (m *ModelInstaller) loadCatalogMeta() map[string]catalogJSONEntry {
	result := make(map[string]catalogJSONEntry)
	path := m.catalogPath
	if path == "" && m.runtime != nil {
		path = m.runtime.cfg.CatalogPath
	}
	candidates := make([]string, 0, 5)
	if path != "" {
		candidates = append(candidates, path)
	}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates,
			filepath.Join(filepath.Dir(exe), "catalog.json"),
			filepath.Join(filepath.Dir(exe), "..", "Resources", "catalog.json"),
		)
	}
	candidates = append(candidates,
		filepath.Join("models", "catalog.json"),
		filepath.Join("..", "..", "models", "catalog.json"),
		filepath.Join("voxkite", "models", "catalog.json"),
	)

	for _, c := range candidates {
		if c == "" {
			continue
		}
		data, err := os.ReadFile(c)
		if err != nil {
			continue
		}
		var parsed struct {
			Entries []catalogJSONEntry `json:"entries"`
		}
		if err := json.Unmarshal(data, &parsed); err == nil && len(parsed.Entries) > 0 {
			for _, e := range parsed.Entries {
				result[e.ID] = e
			}
			return result
		}
	}
	return result
}

func applyCatalogMetadata(item *CatalogModelItem, e catalogJSONEntry) {
	item.Format = e.Format
	item.Quantization = e.Quantization
	item.License = e.License
	item.LicenseURL = e.LicenseURL
	item.CommercialUse = e.CommercialUse
	item.Redistribution = e.Redistribution
	item.SourceURL = e.SourceURL
	item.BlockedReason = e.BlockedReason
	if e.Archive != nil {
		item.ArchiveSizeBytes = e.Archive.Size
		item.SHA256 = e.Archive.SHA256
	}
	if item.ArchiveSizeBytes == 0 {
		var total int64
		for _, f := range e.Files {
			total += f.Size
		}
		item.ArchiveSizeBytes = total
	}
}

func applyFallbackMetadata(item *CatalogModelItem) {
	switch item.ID {
	case "silero-vad":
		item.Format = "onnx"
		item.Quantization = "fp32"
		item.License = "MIT"
		item.CommercialUse = "allowed"
		item.Redistribution = "restricted"
		item.ArchiveSizeBytes = 643854
	case "sensevoice-int8":
		item.Format = "onnx"
		item.Quantization = "int8"
		item.License = "FunASR Model Open Source License Agreement v1.1"
		item.CommercialUse = "unknown"
		item.Redistribution = "restricted"
		item.ArchiveSizeBytes = 163002883
	case "kokoro-multi-lang-v1_1", "kokoro-int8-multi-lang-v1_1", "qwen3-0.6b-q4-k-m", "qwen2.5-0.5b-instruct-q4-k-m", "qwen3-0.6b-q8_0":
		item.License = "Apache-2.0"
		item.CommercialUse = "allowed"
		item.Redistribution = "restricted"
	default:
		if item.License == "" {
			item.License = "unknown"
		}
		if item.CommercialUse == "" {
			item.CommercialUse = "unknown"
		}
		if item.Redistribution == "" {
			item.Redistribution = "unknown"
		}
	}
}

func applyAdmissionPolicy(item *CatalogModelItem) {
	isVerified := item.Verification == "verified"
	item.RequiresLicenseConfirm = true

	// D00 §1.5：仅允许推荐 verified 的首次 ASR 闭环最小模型（silero-vad + sensevoice-int8）。
	// 严禁推荐任何 unverified 模型，也不强迫在首启阶段下载 TTS/LLM/Embedding。
	if isVerified && (item.ID == "silero-vad" || item.ID == "sensevoice-int8") {
		item.Recommended = true
		item.RequiredForOnboarding = item.ID == "silero-vad" || item.ID == "sensevoice-int8"
	} else {
		item.Recommended = false
		item.RequiredForOnboarding = false
	}

	if item.CommercialUse != "allowed" {
		item.CommercialWarning = true
	}
}

type apiOperationStatus struct {
	OperationID string `json:"operation_id"`
	Stage       string `json:"stage"`
	Done        int64  `json:"bytes_done"`
	Total       int64  `json:"bytes_total"`
	State       string `json:"state"`
	ErrorCode   string `json:"error_code,omitempty"`
}

func clientDownloadModel(ctx context.Context, c *RuntimeClient, id string) (string, error) {
	var out struct {
		OperationID string `json:"operation_id"`
	}
	path := "/v1/models/" + url.PathEscape(id) + "/download"
	if id == dictationKitID {
		path = "/v1/model-downloads/dictation-basic"
	}
	if err := c.doJSON(ctx, http.MethodPost, path, c.tokens.Admin, &out); err != nil {
		return "", err
	}
	if out.OperationID == "" {
		return "", &ServiceError{Code: "INTERNAL", Message: "服务端未返回有效的下载操作 ID", Retryable: true}
	}
	return out.OperationID, nil
}

func clientLoadModel(ctx context.Context, c *RuntimeClient, id string) (string, error) {
	var out struct {
		OperationID string `json:"operation_id"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/v1/models/"+url.PathEscape(id)+"/load", c.tokens.Admin, &out); err != nil {
		return "", err
	}
	return out.OperationID, nil
}

func clientGetOperation(ctx context.Context, c *RuntimeClient, opID string) (apiOperationStatus, error) {
	var out apiOperationStatus
	if err := c.doJSON(ctx, http.MethodGet, "/v1/operations/"+url.PathEscape(opID), c.tokens.Admin, &out); err != nil {
		return apiOperationStatus{}, err
	}
	return out, nil
}

func mapOperationToProgress(opID, modelID string, status apiOperationStatus) ModelProgressEvent {
	ev := ModelProgressEvent{
		OperationID: opID,
		ModelID:     modelID,
		BytesDone:   0,
		BytesTotal:  -1,
		UpdatedAt:   time.Now(),
	}
	if status.Total > 0 {
		ev.BytesTotal = status.Total
		ev.BytesDone = max(0, min(status.Done, status.Total))
	}
	ev.Cancelable = status.Stage != "" && status.Stage != "publishing" && status.Stage != "canceling"
	switch strings.ToLower(status.State) {
	case "pending", "queued":
		ev.Stage = ModelStageQueued
	case "running", "downloading":
		ev.Stage = ModelStageDownloading
		if status.Stage == "verifying" || status.Stage == "publishing" {
			ev.Stage = ModelStageVerifying
		}
	case "verifying":
		ev.Stage = ModelStageVerifying
	case "completed":
		ev.Stage = ModelStageCompleted
	case "canceled", "cancelled":
		ev.Stage = ModelStageCancelled
	case "failed":
		ev.Stage = ModelStageFailed
		ev.Error = mapDownloadFailureError(status.ErrorCode)
	default:
		ev.Stage = ModelStageDownloading
	}
	return ev
}

func mapDownloadFailureError(errorCode string) *ServiceError {
	code := strings.TrimSpace(errorCode)
	if code == "" {
		code = "DOWNLOAD_FAILED"
	}
	msg := "模型下载或校验失败，请重试"
	upper := strings.ToUpper(code)
	switch {
	case strings.Contains(upper, "CHECKSUM") || strings.Contains(upper, "HASH") || strings.Contains(upper, "INTEGRITY"):
		msg = "模型文件哈希校验未通过，已阻止激活"
	case strings.Contains(upper, "DISK") || strings.Contains(upper, "SPACE") || strings.Contains(upper, "ENOSPC"):
		msg = "可用磁盘空间不足，无法完成模型下载"
	case strings.Contains(upper, "FORBIDDEN") || strings.Contains(upper, "LICENSE"):
		msg = "模型未通过准入或下载策略限制"
	case strings.Contains(upper, "NETWORK") || strings.Contains(upper, "TIMEOUT") || strings.Contains(upper, "UNAVAILABLE"):
		msg = "网络请求失败或超时，请检查网络连接后重试"
	}
	return &ServiceError{
		Code:      code,
		Message:   msg,
		Retryable: upper != "FORBIDDEN" && upper != "LICENSE_NOT_ACCEPTED",
		Detail:    errorCode,
	}
}

func isTerminalStage(stage string) bool {
	return stage == ModelStageCompleted || stage == ModelStageFailed || stage == ModelStageCancelled
}
