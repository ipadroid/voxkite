package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
)

// 向导持久化状态常量。
const (
	OnboardingStatusPending   = "pending"
	OnboardingStatusCompleted = "completed"
	OnboardingStatusSkipped   = "skipped"
)

// OnboardingState 记录首次使用向导的持久化进度与许可确认状态（权限 0600）。
type OnboardingState struct {
	Status              string          `json:"status"`
	CurrentStep         int             `json:"currentStep"`
	SelectedInputDevice string          `json:"selectedInputDevice,omitempty"`
	AcceptedLicenses    map[string]bool `json:"acceptedLicenses,omitempty"`
	CompletedAt         *time.Time      `json:"completedAt,omitempty"`
	SkippedAt           *time.Time      `json:"skippedAt,omitempty"`
	UpdatedAt           time.Time       `json:"updatedAt"`
}

// EnvironmentReport 汇总首次启动向导所需的真实硬件、磁盘、Daemon、模型与权限检测结果。
type EnvironmentReport struct {
	OS                      string                        `json:"os"`
	Arch                    string                        `json:"arch"`
	CPUCores                int                           `json:"cpuCores"`
	AvailableDiskBytes      *int64                        `json:"availableDiskBytes"`
	TotalDiskBytes          *int64                        `json:"totalDiskBytes"`
	RecommendedProfile      string                        `json:"recommendedProfile"`
	DaemonConnState         ConnState                     `json:"daemonConnState"`
	DaemonConnected         bool                          `json:"daemonConnected"`
	DaemonHealthy           bool                          `json:"daemonHealthy"`
	DaemonReady             bool                          `json:"daemonReady"`
	VerifiedInstalledModels []string                      `json:"verifiedInstalledModels"`
	RecommendedModels       []CatalogModelItem            `json:"recommendedModels"`
	CatalogError            *ServiceError                 `json:"catalogError,omitempty"`
	Permissions             preferences.PermissionSummary `json:"permissions"`
	CheckedAt               time.Time                     `json:"checkedAt"`
}

// AudioDeviceInfo 描述输入设备摘要（与 D03 AudioService 契约对齐）。
type AudioDeviceInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"isDefault"`
	Channels  int    `json:"channels,omitempty"`
}

// MicTestSession 描述一次试音会话句柄。
type MicTestSession struct {
	SessionID string `json:"sessionId"`
	DeviceID  string `json:"deviceId"`
	Active    bool   `json:"active"`
}

// QuickASRResult 描述首次体验快速语音识别的真实返回结果。
type QuickASRResult struct {
	SessionID  string `json:"sessionId"`
	Text       string `json:"text"`
	DurationMs int64  `json:"durationMs"`
	ModelID    string `json:"modelId,omitempty"`
}

// MicTestBridge 预留给 D03 AudioService 合并后由主控注入的真实麦克风枚举与试音接口。
type MicTestBridge interface {
	ListInputDevices(ctx context.Context) ([]AudioDeviceInfo, error)
	StartMicTest(ctx context.Context, deviceID string) (MicTestSession, error)
	StopMicTest(ctx context.Context) error
}

// QuickASRBridge 预留给 D03 SpeechService 合并后由主控注入的真实首次体验识别接口。
type QuickASRBridge interface {
	StartQuickTest(ctx context.Context, deviceID string) (TaskRef, error)
	StopQuickTest(ctx context.Context, sessionID string) (QuickASRResult, error)
	CancelQuickTest(ctx context.Context, sessionID string) error
}

// OnboardingConfig 配置 OnboardingService 的持久化目录与关联服务。
type OnboardingConfig struct {
	DataDir       string
	ModelCacheDir string
	Runtime       *RuntimeService
	Installer     *ModelInstaller
	Preferences   *PreferenceService
	MicBridge     MicTestBridge
	QuickASR      QuickASRBridge
}

// OnboardingService 管理首次使用向导状态、环境检测、权限引导、合规模型安装与试音桥接。
type OnboardingService struct {
	cfg OnboardingConfig

	mu          sync.RWMutex
	statePath   string
	state       OnboardingState
	micBridge   MicTestBridge
	quickASR    QuickASRBridge
	installer   *ModelInstaller
	runtime     *RuntimeService
	preferences *PreferenceService
}

// NewOnboardingService 创建 OnboardingService 并从磁盘加载既有向导状态。
func NewOnboardingService(cfg OnboardingConfig) (*OnboardingService, error) {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			base = os.TempDir()
		}
		dataDir = filepath.Join(base, "VoxkiteDesktop")
	}
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return nil, &ServiceError{
			Code:    "STORAGE_ERROR",
			Message: "创建向导配置目录失败",
			Detail:  err.Error(),
		}
	}

	svc := &OnboardingService{
		cfg:         cfg,
		statePath:   filepath.Join(dataDir, "onboarding.json"),
		micBridge:   cfg.MicBridge,
		quickASR:    cfg.QuickASR,
		installer:   cfg.Installer,
		runtime:     cfg.Runtime,
		preferences: cfg.Preferences,
		state: OnboardingState{
			Status:           OnboardingStatusPending,
			CurrentStep:      0,
			AcceptedLicenses: make(map[string]bool),
			UpdatedAt:        time.Now(),
		},
	}

	if err := svc.loadState(); err != nil {
		return nil, err
	}
	return svc, nil
}

// SetMicTestBridge 在 D03 合并后注入真实麦克风试音桥接。
func (s *OnboardingService) SetMicTestBridge(bridge MicTestBridge) {
	s.mu.Lock()
	s.micBridge = bridge
	s.mu.Unlock()
}

// SetQuickASRBridge 在 D03 合并后注入真实首次体验 ASR 桥接。
func (s *OnboardingService) SetQuickASRBridge(bridge QuickASRBridge) {
	s.mu.Lock()
	s.quickASR = bridge
	s.mu.Unlock()
}

// GetState 返回当前首次使用向导持久化状态。
func (s *OnboardingService) GetState() OnboardingState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneOnboardingState(s.state)
}

// ShouldShowWizard 判断应用启动时是否应展示首次使用向导。
func (s *OnboardingService) ShouldShowWizard() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state.Status == OnboardingStatusPending
}

// SetStep 更新当前所在步骤（0–3）并持久化。
func (s *OnboardingService) SetStep(step int) (OnboardingState, error) {
	if step < 0 || step > 3 {
		return OnboardingState{}, &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("向导步骤必须在 0 到 3 之间，收到 %d", step),
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.CurrentStep = step
	s.state.UpdatedAt = time.Now()
	if err := s.saveStateLocked(); err != nil {
		return OnboardingState{}, err
	}
	return cloneOnboardingState(s.state), nil
}

// SelectInputDevice 记录用户在向导中选择的输入设备。
func (s *OnboardingService) SelectInputDevice(deviceID string) (OnboardingState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.SelectedInputDevice = strings.TrimSpace(deviceID)
	s.state.UpdatedAt = time.Now()
	if err := s.saveStateLocked(); err != nil {
		return OnboardingState{}, err
	}
	return cloneOnboardingState(s.state), nil
}

// Skip 跳过向导并持久化状态，用户仍可通过设置或首页重新进入。
func (s *OnboardingService) Skip() (OnboardingState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.state.Status = OnboardingStatusSkipped
	s.state.SkippedAt = &now
	s.state.UpdatedAt = now
	if err := s.saveStateLocked(); err != nil {
		return OnboardingState{}, err
	}
	return cloneOnboardingState(s.state), nil
}

// Complete 标记向导已完成并持久化状态。
func (s *OnboardingService) Complete() (OnboardingState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.state.Status = OnboardingStatusCompleted
	s.state.CurrentStep = 3
	s.state.CompletedAt = &now
	s.state.UpdatedAt = now
	if err := s.saveStateLocked(); err != nil {
		return OnboardingState{}, err
	}
	return cloneOnboardingState(s.state), nil
}

// Reset 重置向导状态为 pending（用于重新进入向导）。
func (s *OnboardingService) Reset() (OnboardingState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.Status = OnboardingStatusPending
	s.state.CurrentStep = 0
	s.state.CompletedAt = nil
	s.state.SkippedAt = nil
	s.state.UpdatedAt = time.Now()
	if err := s.saveStateLocked(); err != nil {
		return OnboardingState{}, err
	}
	return cloneOnboardingState(s.state), nil
}

// DetectEnvironment 采集真实硬件、磁盘空间、Daemon 连接状态、已验证模型列表与系统权限。
func (s *OnboardingService) DetectEnvironment() (EnvironmentReport, error) {
	cores := runtime.NumCPU()
	profile := "eco"
	if cores >= 8 {
		profile = "balanced"
	}

	diskPath := s.cfg.ModelCacheDir
	if diskPath == "" {
		diskPath = filepath.Dir(s.statePath)
	}
	availDisk, totalDisk := probeDiskSpace(diskPath)

	report := EnvironmentReport{
		OS:                      runtime.GOOS,
		Arch:                    runtime.GOARCH,
		CPUCores:                cores,
		AvailableDiskBytes:      availDisk,
		TotalDiskBytes:          totalDisk,
		RecommendedProfile:      profile,
		DaemonConnState:         ConnDisconnected,
		VerifiedInstalledModels: []string{},
		RecommendedModels:       []CatalogModelItem{},
		Permissions:             s.GetPermissions(),
		CheckedAt:               time.Now(),
	}

	if s.runtime != nil {
		snap := s.runtime.Snapshot()
		report.DaemonConnState = snap.ConnState
		report.DaemonConnected = snap.ConnState == ConnConnected
		report.DaemonHealthy = snap.Healthy
		report.DaemonReady = snap.Ready
	}

	if s.installer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		catalog, err := s.installer.ListCatalog(ctx)
		if err != nil {
			report.CatalogError = asServiceError(err)
		} else {
			for _, item := range catalog {
				if item.Verification == "verified" && isModelInstalledState(item.State) {
					report.VerifiedInstalledModels = append(report.VerifiedInstalledModels, item.ID)
				}
				if item.Verification == "verified" && item.Recommended {
					report.RecommendedModels = append(report.RecommendedModels, item)
				}
			}
		}
	}

	return report, nil
}

// GetPermissions 获取真实系统 TCC 权限状态（复用 D09 PreferenceService）。
func (s *OnboardingService) GetPermissions() preferences.PermissionSummary {
	if s.preferences != nil {
		return s.preferences.GetPermissions()
	}
	return preferences.NewPermissionChecker().CheckAll()
}

// OpenSystemPermissionSettings 跳转至对应系统隐私设置面板（复用 D09 PreferenceService）。
func (s *OnboardingService) OpenSystemPermissionSettings(kind string) error {
	if s.preferences != nil {
		return s.preferences.OpenSystemPermissionSettings(kind)
	}
	return preferences.NewPermissionChecker().OpenSettings(preferences.PermissionKind(strings.TrimSpace(kind)))
}

// ListRecommendedModels 返回符合准入策略的推荐模型清单（不含 unverified）。
func (s *OnboardingService) ListRecommendedModels() ([]CatalogModelItem, error) {
	if s.installer == nil {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "模型安装器尚未初始化"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.installer.RecommendedModels(ctx)
}

// ListCatalog 返回完整模型目录与真实驻留状态（供高级查看）。
func (s *OnboardingService) ListCatalog() ([]CatalogModelItem, error) {
	if s.installer == nil {
		return nil, &ServiceError{Code: "UNAVAILABLE", Message: "模型安装器尚未初始化"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.installer.ListCatalog(ctx)
}

// InstallModel 校验许可确认后触发真实模型下载，并记录已确认许可。
func (s *OnboardingService) InstallModel(modelID string, acceptedLicense bool) (InstallOperationRef, error) {
	if s.installer == nil {
		return InstallOperationRef{}, &ServiceError{Code: "UNAVAILABLE", Message: "模型安装器尚未初始化"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ref, err := s.installer.InstallModel(ctx, modelID, acceptedLicense)
	if err != nil {
		return InstallOperationRef{}, err
	}

	if acceptedLicense {
		s.mu.Lock()
		if s.state.AcceptedLicenses == nil {
			s.state.AcceptedLicenses = make(map[string]bool)
		}
		s.state.AcceptedLicenses[modelID] = true
		s.state.UpdatedAt = time.Now()
		_ = s.saveStateLocked()
		s.mu.Unlock()
	}

	return ref, nil
}

// CancelInstall 取消正在进行的模型安装任务。
func (s *OnboardingService) CancelInstall(opID string) error {
	if s.installer == nil {
		return &ServiceError{Code: "UNAVAILABLE", Message: "模型安装器尚未初始化"}
	}
	return s.installer.CancelInstall(opID)
}

// ListInputDevices 枚举真实麦克风设备（依赖 D03 MicTestBridge）。
func (s *OnboardingService) ListInputDevices() ([]AudioDeviceInfo, error) {
	s.mu.RLock()
	bridge := s.micBridge
	s.mu.RUnlock()
	if bridge == nil {
		return nil, &ServiceError{
			Code:      "CAPABILITY_NOT_READY",
			Message:   "音频设备枚举尚未就绪（等待音频采集模块接入）",
			Retryable: true,
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return bridge.ListInputDevices(ctx)
}

// StartMicTest 启动真实麦克风试音（依赖 D03 MicTestBridge）。
func (s *OnboardingService) StartMicTest(deviceID string) (MicTestSession, error) {
	s.mu.RLock()
	bridge := s.micBridge
	s.mu.RUnlock()
	if bridge == nil {
		return MicTestSession{}, &ServiceError{
			Code:      "CAPABILITY_NOT_READY",
			Message:   "麦克风试音尚未就绪（等待音频采集模块接入）",
			Retryable: true,
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return bridge.StartMicTest(ctx, deviceID)
}

// StopMicTest 停止麦克风试音。
func (s *OnboardingService) StopMicTest() error {
	s.mu.RLock()
	bridge := s.micBridge
	s.mu.RUnlock()
	if bridge == nil {
		return &ServiceError{
			Code:      "CAPABILITY_NOT_READY",
			Message:   "麦克风试音尚未就绪（等待音频采集模块接入）",
			Retryable: true,
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return bridge.StopMicTest(ctx)
}

// StartQuickASR 启动首次体验快速语音识别（依赖 D03 QuickASRBridge）。
func (s *OnboardingService) StartQuickASR(deviceID string) (TaskRef, error) {
	s.mu.RLock()
	bridge := s.quickASR
	s.mu.RUnlock()
	if bridge == nil {
		return TaskRef{}, &ServiceError{
			Code:      "CAPABILITY_NOT_READY",
			Message:   "首次体验语音识别尚未就绪（等待音频识别模块接入）",
			Retryable: true,
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return bridge.StartQuickTest(ctx, deviceID)
}

// StopQuickASR 停止并获取首次体验语音识别结果。
func (s *OnboardingService) StopQuickASR(sessionID string) (QuickASRResult, error) {
	s.mu.RLock()
	bridge := s.quickASR
	s.mu.RUnlock()
	if bridge == nil {
		return QuickASRResult{}, &ServiceError{
			Code:      "CAPABILITY_NOT_READY",
			Message:   "首次体验语音识别尚未就绪（等待音频识别模块接入）",
			Retryable: true,
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return bridge.StopQuickTest(ctx, sessionID)
}

// CancelQuickASR 取消首次体验语音识别。
func (s *OnboardingService) CancelQuickASR(sessionID string) error {
	s.mu.RLock()
	bridge := s.quickASR
	s.mu.RUnlock()
	if bridge == nil {
		return &ServiceError{
			Code:      "CAPABILITY_NOT_READY",
			Message:   "首次体验语音识别尚未就绪（等待音频识别模块接入）",
			Retryable: true,
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return bridge.CancelQuickTest(ctx, sessionID)
}

func (s *OnboardingService) loadState() error {
	data, err := os.ReadFile(s.statePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return &ServiceError{
			Code:    "STORAGE_ERROR",
			Message: "读取向导状态文件失败",
			Detail:  err.Error(),
		}
	}
	var loaded OnboardingState
	if err := json.Unmarshal(data, &loaded); err != nil {
		return &ServiceError{
			Code:    "STORAGE_ERROR",
			Message: "解析向导状态文件失败",
			Detail:  err.Error(),
		}
	}
	if loaded.Status == "" {
		loaded.Status = OnboardingStatusPending
	}
	if loaded.CurrentStep < 0 || loaded.CurrentStep > 3 {
		loaded.CurrentStep = 0
	}
	if loaded.AcceptedLicenses == nil {
		loaded.AcceptedLicenses = make(map[string]bool)
	}
	s.state = loaded
	return nil
}

func (s *OnboardingService) saveStateLocked() error {
	data, err := json.MarshalIndent(s.state, "", "  ")
	if err != nil {
		return &ServiceError{
			Code:    "STORAGE_ERROR",
			Message: "序列化向导状态失败",
			Detail:  err.Error(),
		}
	}
	tmpPath := s.statePath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0600); err != nil {
		return &ServiceError{
			Code:    "STORAGE_ERROR",
			Message: "写入向导临时状态文件失败",
			Detail:  err.Error(),
		}
	}
	if err := os.Rename(tmpPath, s.statePath); err != nil {
		_ = os.Remove(tmpPath)
		return &ServiceError{
			Code:    "STORAGE_ERROR",
			Message: "保存向导状态文件失败",
			Detail:  err.Error(),
		}
	}
	_ = os.Chmod(s.statePath, 0600)
	return nil
}

func cloneOnboardingState(st OnboardingState) OnboardingState {
	out := st
	out.AcceptedLicenses = make(map[string]bool, len(st.AcceptedLicenses))
	for k, v := range st.AcceptedLicenses {
		out.AcceptedLicenses[k] = v
	}
	if st.CompletedAt != nil {
		t := *st.CompletedAt
		out.CompletedAt = &t
	}
	if st.SkippedAt != nil {
		t := *st.SkippedAt
		out.SkippedAt = &t
	}
	return out
}

func probeDiskSpace(path string) (avail *int64, total *int64) {
	if path == "" {
		return nil, nil
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return nil, nil
	}
	availVal := int64(st.Bavail) * int64(st.Bsize)
	totalVal := int64(st.Blocks) * int64(st.Bsize)
	return &availVal, &totalVal
}

func isModelInstalledState(state string) bool {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "ready", "loaded", "loading", "installed", "cached", "available":
		return true
	default:
		return false
	}
}

func asServiceError(err error) *ServiceError {
	if err == nil {
		return nil
	}
	var se *ServiceError
	if errors.As(err, &se) && se != nil {
		return se
	}
	return &ServiceError{
		Code:      "INTERNAL",
		Message:   err.Error(),
		Retryable: true,
	}
}
