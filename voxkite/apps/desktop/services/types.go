package services

import (
	"fmt"
	"time"
)

// Wails 事件总线统一逻辑事件名（D00 冻结契约 §4.2）。
const (
	EventRuntimeStatus  = "runtime.status"
	EventTaskUpdated    = "task.updated"
	EventTaskFailed     = "task.failed"
	EventAudioLevel     = "audio.level"
	EventASRPartial     = "asr.partial"
	EventASRFinal       = "asr.final"
	EventASRCompleted   = "asr.completed"
	EventTTSProgress    = "tts.progress"
	EventModelProgress  = "model.progress"
	EventDictationState = "dictation.state"
)

// DefaultExternalPort 是 Voxkite Daemon 本地服务的默认首选端口。
const DefaultExternalPort = 9981

// ConnState 表示桌面端与本地 Voxkite Daemon 的连接状态。
type ConnState string

const (
	ConnDisconnected ConnState = "disconnected"
	ConnConnecting   ConnState = "connecting"
	ConnConnected    ConnState = "connected"
	ConnReconnecting ConnState = "reconnecting"
	ConnError        ConnState = "error"
)

// Ownership 表示当前连接的 Daemon 进程所有权。
type Ownership string

const (
	OwnershipNone     Ownership = "none"
	OwnershipManaged  Ownership = "managed"
	OwnershipExternal Ownership = "external"
)

// CapabilityStatus 表示单项 AI 能力的当前可用性状态。
type CapabilityStatus string

const (
	CapabilityAvailable    CapabilityStatus = "available"
	CapabilityMissing      CapabilityStatus = "missing"
	CapabilityLoading      CapabilityStatus = "loading"
	CapabilityIncompatible CapabilityStatus = "incompatible"
	CapabilityBusy         CapabilityStatus = "busy"
	CapabilityError        CapabilityStatus = "error"
	CapabilityUnknown      CapabilityStatus = "unknown"
)

// ServiceError 是所有桌面端应用服务向前端返回的统一结构化错误（不含 Token/PCM/用户文本）。
type ServiceError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable"`
	Detail    string `json:"detail,omitempty"`
}

func (e *ServiceError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail != "" {
		return fmt.Sprintf("%s: %s (%s)", e.Code, e.Message, e.Detail)
	}
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

// TaskRef 表示异步长耗时任务或流式会话的身份引用。
type TaskRef struct {
	Model     string `json:"model,omitempty"`
	TaskID    string `json:"taskId"`
	SessionID string `json:"sessionId,omitempty"`
}

// CapabilityItem 描述单类任务能力的当前状态与代表模型。
type CapabilityItem struct {
	Task    string           `json:"task"`
	Status  CapabilityStatus `json:"status"`
	ModelID string           `json:"modelId,omitempty"`
	Reason  string           `json:"reason,omitempty"`
}

// CapabilitySet 汇总四大桌面核心能力与底层 VAD 状态。
type CapabilitySet struct {
	ASR       CapabilityItem `json:"asr"`
	TTS       CapabilityItem `json:"tts"`
	Text      CapabilityItem `json:"text"`
	Embedding CapabilityItem `json:"embedding"`
	VAD       CapabilityItem `json:"vad"`
}

// ModelResidencyInfo 描述模型目录摘要与真实驻留状态。
type ModelResidencyInfo struct {
	ID           string     `json:"id"`
	Version      string     `json:"version"`
	Provider     string     `json:"provider"`
	Task         string     `json:"task"`
	Verification string     `json:"verification"`
	Capabilities []string   `json:"capabilities"`
	State        string     `json:"state"`
	RefCount     int        `json:"refCount"`
	LoadedAt     *time.Time `json:"loadedAt,omitempty"`
	LastUsed     *time.Time `json:"lastUsed,omitempty"`
	ErrorCode    string     `json:"errorCode,omitempty"`
	Retryable    *bool      `json:"retryable,omitempty"`
}

// AudioBudgetInfo 对应 /v1/system/resources 返回的 audio_budget 快照。
type AudioBudgetInfo struct {
	TotalBytes    int64            `json:"totalBytes"`
	UsedBytes     int64            `json:"usedBytes"`
	FreeBytes     int64            `json:"freeBytes"`
	ByCategory    map[string]int64 `json:"byCategory,omitempty"`
	UncappedBytes int64            `json:"uncappedBytes"`
	GlobalBytes   int64            `json:"globalBytes"`
	ActiveLeases  int64            `json:"activeLeases"`
	Rejected      int64            `json:"rejected"`
}

// ResourceSnapshot 汇总后端真实采集到的资源与任务指标；不可采集字段保持 nil（前端显示「未知」）。
type ResourceSnapshot struct {
	CPUPercent      *float64        `json:"cpuPercent"`
	MemoryBytes     *int64          `json:"memoryBytes"`
	ActiveTasks     int64           `json:"activeTasks"`
	LoadedModels    int             `json:"loadedModels"`
	AudioBudget     AudioBudgetInfo `json:"audioBudget"`
	PerformanceMode string          `json:"performanceMode"`
	CollectedAt     time.Time       `json:"collectedAt"`
}

// RuntimeSnapshot 是桌面端权威运行时快照，随 runtime.status 推送及 Snapshot() 返回。
type RuntimeSnapshot struct {
	ManagedIdleTimeout string               `json:"managedIdleTimeout,omitempty"` // 仅当前 UI 确认启动的受管进程，未知时省略。
	Epoch              uint64               `json:"epoch"`
	ConnState          ConnState            `json:"connState"`
	Ownership          Ownership            `json:"ownership"`
	Endpoint           string               `json:"endpoint"`
	ExternalAccess     bool                 `json:"externalAccess"`
	PreferredPort      int                  `json:"preferredPort,omitempty"`
	ActualPort         int                  `json:"actualPort,omitempty"`
	PortFallbackNotice string               `json:"portFallbackNotice,omitempty"`
	PID                int                  `json:"pid,omitempty"`
	Version            string               `json:"version,omitempty"`
	Healthy            bool                 `json:"healthy"`
	Ready              bool                 `json:"ready"`
	KeepModelsResident bool                 `json:"keepModelsResident"`
	Resources          ResourceSnapshot     `json:"resources"`
	Capabilities       CapabilitySet        `json:"capabilities"`
	Models             []ModelResidencyInfo `json:"models"`
	LastError          *ServiceError        `json:"lastError,omitempty"`
	UpdatedAt          time.Time            `json:"updatedAt"`
}

// ReleaseIdleResult 描述释放空闲模型内存的实际执行结果。
type ReleaseIdleResult struct {
	Released []string          `json:"released"`
	Skipped  map[string]string `json:"skipped,omitempty"`
	Errors   map[string]string `json:"errors,omitempty"`
}
