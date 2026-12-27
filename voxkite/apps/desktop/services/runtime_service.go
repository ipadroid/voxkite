package services

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/internal/wake"
)

// DiscoveryCandidate 允许配置或测试指定额外的服务发现端点。
type DiscoveryCandidate struct {
	Endpoint  string
	TokenFile string
}

// RuntimeConfig 配置 RuntimeService 的路径、进程参数与事件回调。
type RuntimeConfig struct {
	DataDir            string
	VoxkiteConfigDir   string
	VoxkiteBinary      string
	WorkerBinary       string
	RuntimeMode        string
	ModelCacheDir      string
	CatalogPath        string
	ExternalPort       int
	HealthInterval     time.Duration
	StartupTimeout     time.Duration
	DiscoveryEndpoints []DiscoveryCandidate
	OnStatusChange     func(RuntimeSnapshot)
	KeepModelsResident bool
	Preferences        *PreferenceService
	// PerformanceProfile 为已保存的性能档位名（eco/balanced）；Core 仅接受该标签而不据此调整，
	// 因此它只保存、不宣称生效（见 ApplyPerformancePreferences）。
	PerformanceProfile string
	// IdleUnloadEnabled 指针区分未设置（nil，默认启用）与显式关闭。
	IdleUnloadEnabled *bool
	// IdleUnloadSeconds 为已生效的空闲卸载秒数（0 表示未设置，默认 300）。
	IdleUnloadSeconds int
}

func idleUnloadEnabledValue(p *bool) bool {
	if p == nil {
		return true
	}
	return *p
}

func (c *RuntimeConfig) withDefaults() RuntimeConfig {
	out := *c
	if out.DataDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			base = os.TempDir()
		}
		out.DataDir = filepath.Join(base, "VoxkiteDesktop")
	}
	if out.VoxkiteConfigDir == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			base = os.TempDir()
		}
		out.VoxkiteConfigDir = filepath.Join(base, "voxkite")
	}
	if out.ExternalPort <= 0 {
		out.ExternalPort = DefaultExternalPort
	}
	if out.HealthInterval <= 0 {
		out.HealthInterval = 3 * time.Second
	}
	if out.StartupTimeout <= 0 {
		out.StartupTimeout = 15 * time.Second
	}
	if out.VoxkiteBinary == "" {
		out.VoxkiteBinary = resolveVoxkiteBinary()
	}
	if out.WorkerBinary == "" {
		out.WorkerBinary = resolveWorkerBinary(out.VoxkiteBinary)
	}
	if out.CatalogPath == "" {
		out.CatalogPath = resolveCatalogPath(out.VoxkiteBinary)
	}
	if out.ModelCacheDir == "" {
		out.ModelCacheDir = resolveModelCacheDir()
	}
	if out.PerformanceProfile == "" {
		out.PerformanceProfile = "balanced"
	}
	if out.IdleUnloadSeconds == 0 {
		out.IdleUnloadSeconds = 300
	}
	if out.IdleUnloadEnabled == nil {
		enabled := true
		out.IdleUnloadEnabled = &enabled
	}
	if out.RuntimeMode == "" {
		if envMode := strings.TrimSpace(os.Getenv("VOXKITE_RUNTIME_MODE")); envMode != "" {
			out.RuntimeMode = envMode
		} else {
			// 桌面端托管服务（独立于 UI 的后台 voxkite serve 进程）默认采用 embedded 运行时，
			// 以完整支持 TTS 语音合成、Zipformer 真流式 ASR、Embedding 与 LLM 推理。
			out.RuntimeMode = "embedded"
		}
	}
	return out
}

func resolveVoxkiteBinary() string {
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "voxkite")
		if info, statErr := os.Stat(sibling); statErr == nil && !info.IsDir() {
			return sibling
		}
	}
	if p, err := exec.LookPath("voxkite"); err == nil {
		return p
	}
	return "voxkite"
}

func resolveWorkerBinary(voxkiteBin string) string {
	if voxkiteBin != "" {
		sibling := filepath.Join(filepath.Dir(voxkiteBin), "voxkite-worker")
		if info, statErr := os.Stat(sibling); statErr == nil && !info.IsDir() {
			return sibling
		}
	}
	if p, err := exec.LookPath("voxkite-worker"); err == nil {
		return p
	}
	return ""
}

func resolveCatalogPath(voxkiteBin string) string {
	var candidates []string
	if voxkiteBin != "" {
		binDir := filepath.Dir(voxkiteBin)
		// 1. macOS .app Bundle: Contents/MacOS/voxkite -> Contents/Resources/catalog.json
		candidates = append(candidates,
			filepath.Clean(filepath.Join(binDir, "..", "Resources", "catalog.json")),
			filepath.Join(binDir, "catalog.json"),
		)
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		candidates = append(candidates,
			filepath.Clean(filepath.Join(exeDir, "..", "Resources", "catalog.json")),
			filepath.Join(exeDir, "catalog.json"),
		)
	}
	// 2. 开发态工作目录兜底
	candidates = append(candidates,
		filepath.Join("models", "catalog.json"),
		filepath.Join("voxkite", "models", "catalog.json"),
		filepath.Join("..", "..", "models", "catalog.json"),
	)
	for _, p := range candidates {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			if abs, absErr := filepath.Abs(p); absErr == nil {
				return abs
			}
			return p
		}
	}
	return ""
}

func resolveModelCacheDir() string {
	if env := strings.TrimSpace(os.Getenv("VOXKITE_MODEL_CACHE")); env != "" {
		return env
	}
	if base, err := os.UserConfigDir(); err == nil {
		// 优先复用本机已有的持久模型库（如 macOS ~/Library/Application Support/Voxkite/model-library/store）
		store := filepath.Join(base, "Voxkite", "model-library", "store")
		if info, statErr := os.Stat(store); statErr == nil && info.IsDir() {
			return store
		}
	}
	return ""
}

func defaultModelCacheDir() string {
	if env := strings.TrimSpace(os.Getenv("VOXKITE_MODEL_CACHE")); env != "" {
		return env
	}
	if base, err := os.UserConfigDir(); err == nil {
		return filepath.Join(base, "Voxkite", "model-library", "store")
	}
	return ""
}

// metricNotifyInterval 是纯资源指标（内存/CPU/已用字节）变化触发状态推送的最小间隔。
const metricNotifyInterval = time.Second

type managedPerformance struct {
	profile           string
	enabled           bool
	seconds           int
	keep              bool
	restricted        bool
	cleanupModel      string
	rewriteProtection string
}

// RuntimeService 管理桌面端与 Voxkite Daemon 的连接、单飞启动、生命周期与健康快照。
type RuntimeService struct {
	modelTransitions sync.Map
	// 外部连接期间保存的值只在真正创建新受管进程时消费，由 opMu 保护。
	pendingPerformance *managedPerformance
	// localParakeetActive 仅当本次受管进程以显式授权配置启动成功时为真（受 mu 保护）；
	// 不得由标记文件存在推导，重连仅采用通过身份校验的受管进程启动记录。
	restrictModelStartup bool
	cleanupModel         string
	rewriteProtection    string
	allowLocalUnverified bool
	localParakeetActive  bool
	cfg                  RuntimeConfig
	catalog              *catalogUpdater
	managedCatalogPath   string // Launch metadata only. Never use it to load a file.

	opMu sync.Mutex // 串行化启停/连接/重启等生命周期变更事务

	mu          sync.RWMutex
	client      *RuntimeClient
	cmd         *exec.Cmd
	cmdDone     chan struct{}
	tokenFile   string
	snapshot    RuntimeSnapshot
	wake        *wakeController
	monitorStop context.CancelFunc

	// 状态推送限频基线（受 mu 保护）：与上次已通知值比较，避免仅 CollectedAt 变化反复推送，
	// 也避免回调内同步回拉快照形成通知循环。
	lastNotifyAt       time.Time
	lastNotifyValid    bool
	notifyInFlight     bool
	lastNotifiedConn   ConnState
	lastNotifiedLoaded int
	lastNotifiedTasks  int64
	lastNotifiedLeases int64
	lastNotifiedUsed   int64
	lastNotifiedMemory *int64
	lastNotifiedCPU    *float64
}

// NewRuntimeService 构造 RuntimeService 实例。
func NewRuntimeService(cfg RuntimeConfig) *RuntimeService {
	return newRuntimeService(cfg, catalogPublisherKey)
}

func newRuntimeService(cfg RuntimeConfig, publisher string) *RuntimeService {
	norm := cfg.withDefaults()
	catalog := newCatalogUpdater(norm.CatalogPath, norm.DataDir, publisher)
	norm.CatalogPath = catalog.launchPath()
	return &RuntimeService{
		cfg: norm, catalog: catalog,
		snapshot: RuntimeSnapshot{
			Epoch:              1,
			ConnState:          ConnDisconnected,
			Ownership:          OwnershipNone,
			PreferredPort:      norm.ExternalPort,
			KeepModelsResident: norm.KeepModelsResident,
			Capabilities:       defaultUnknownCapabilities(),
			Resources: ResourceSnapshot{
				PerformanceMode: "balanced",
			},
			UpdatedAt: time.Now(),
		},
	}
}

func defaultUnknownCapabilities() CapabilitySet {
	return CapabilitySet{
		ASR:       CapabilityItem{Task: "asr", Status: CapabilityUnknown},
		TTS:       CapabilityItem{Task: "tts", Status: CapabilityUnknown},
		Text:      CapabilityItem{Task: "text", Status: CapabilityUnknown},
		Embedding: CapabilityItem{Task: "embedding", Status: CapabilityUnknown},
		VAD:       CapabilityItem{Task: "vad", Status: CapabilityUnknown},
	}
}

// SetStatusCallback 设置状态变更回调（供 Wails 事件总线绑定）。
func (s *RuntimeService) SetStatusCallback(cb func(RuntimeSnapshot)) {
	s.mu.Lock()
	s.cfg.OnStatusChange = cb
	s.mu.Unlock()
}

// SetPreferenceService 注入偏好设置服务，用于在运行时切换常驻策略时同步持久化。
func (s *RuntimeService) SetPreferenceService(p *PreferenceService) {
	s.mu.Lock()
	s.cfg.Preferences = p
	if p != nil {
		p.runtime = s
	}
	if p != nil && p.mgr != nil {
		prefs := p.mgr.GetPreferences()
		s.restrictModelStartup = prefs.Performance.RestrictModelStartup
		s.cleanupModel = prefs.Audio.LLMModel
		s.rewriteProtection = normalizeRewriteProtection(prefs.TextProcessing.RewriteProtection)
	}
	s.mu.Unlock()
}

// ApplyInitialKeepModelsResident 在服务启动前应用持久化配置中的模型常驻策略。
func (s *RuntimeService) ApplyInitialKeepModelsResident(keep bool) {
	s.mu.Lock()
	s.cfg.KeepModelsResident = keep
	s.snapshot.KeepModelsResident = keep
	s.mu.Unlock()
}

// ApplyInitialPerformancePreferences 在服务启动前应用持久化配置中的性能偏好（档位/空闲开关/秒数）。
func (s *RuntimeService) ApplyInitialPerformancePreferences(profile string, idleEnabled bool, idleSeconds int) {
	profile = strings.TrimSpace(profile)
	if profile != "eco" && profile != "balanced" {
		profile = "balanced"
	}
	if idleSeconds < 0 {
		idleSeconds = 300
	}
	if idleEnabled && idleSeconds == 0 {
		idleSeconds = 300
	}
	enabled := idleEnabled
	s.mu.Lock()
	s.cfg.PerformanceProfile = profile
	s.cfg.IdleUnloadEnabled = &enabled
	s.cfg.IdleUnloadSeconds = idleSeconds
	s.mu.Unlock()
}

// Ownership 返回当前快照所有权（不触发网络刷新），供退出决策使用。
func (s *RuntimeService) Ownership() Ownership {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snapshot.Ownership
}

// ApplyPerformancePreferences 将性能偏好真实应用到运行时：
// 实际生效的是空闲卸载秒数/开关与常驻优先级（常驻 > 空闲秒数），
// 写为 Core 的 resources.model_idle_timeout 与 text.cleanup.idle_unload；
// profile（eco/balanced）Core 仅存标签而不据此调整，只保留已保存值、绝不宣称生效。
// 受管模式复用普通停机保护（有租约/未知负载拒绝）并事务重启，失败回滚生效值并尝试恢复原服务；
// 外部服务不修改、不杀进程，生效值保持不变（待下次托管启动时随偏好应用）；无服务时直接更新生效值供下次启动使用。
func (s *RuntimeService) ApplyPerformancePreferences(profile string, idleEnabled bool, idleSeconds int, keepResident bool) (RuntimeSnapshot, error) {
	profile = strings.TrimSpace(profile)
	if profile == "" {
		profile = "balanced"
	}
	if profile != "eco" && profile != "balanced" {
		return s.Snapshot(), &ServiceError{Code: "INVALID_ARGUMENT", Message: "不支持的性能模式，仅支持 eco 或 balanced"}
	}
	if idleSeconds < 0 || (idleEnabled && idleSeconds == 0) {
		return s.Snapshot(), &ServiceError{Code: "INVALID_ARGUMENT", Message: "启用空闲卸载时秒数必须为正数"}
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.RLock()
	prevRestricted := s.restrictModelStartup
	prevCleanup := s.cleanupModel
	prevProtection := normalizeRewriteProtection(s.rewriteProtection)
	cleanup := prevCleanup
	restricted := prevRestricted
	protection := prevProtection
	if p := s.cfg.Preferences; p != nil && p.mgr != nil {
		prefs := p.mgr.GetPreferences()
		restricted = prefs.Performance.RestrictModelStartup
		cleanup = prefs.Audio.LLMModel
		protection = normalizeRewriteProtection(prefs.TextProcessing.RewriteProtection)
	}
	prevProfile := s.cfg.PerformanceProfile
	prevEnabled := idleUnloadEnabledValue(s.cfg.IdleUnloadEnabled)
	prevSeconds := s.cfg.IdleUnloadSeconds
	prevKeep := s.cfg.KeepModelsResident
	ownership := s.snapshot.Ownership
	extAccess := s.snapshot.ExternalAccess
	s.mu.RUnlock()

	s.pendingPerformance = nil
	if prevProfile == profile && prevEnabled == idleEnabled && prevSeconds == idleSeconds && prevKeep == keepResident && prevRestricted == restricted && prevCleanup == cleanup && prevProtection == protection {
		return s.Snapshot(), nil
	}

	apply := func(p string, enabled bool, seconds int, keep, restrict bool, llm, prot string) {

		enabledCopy := enabled
		s.mu.Lock()
		s.restrictModelStartup = restrict
		s.cleanupModel = llm
		s.rewriteProtection = normalizeRewriteProtection(prot)
		s.cfg.PerformanceProfile = p
		s.cfg.IdleUnloadEnabled = &enabledCopy
		s.cfg.IdleUnloadSeconds = seconds
		s.cfg.KeepModelsResident = keep
		s.snapshot.KeepModelsResident = keep
		s.snapshot.UpdatedAt = time.Now()
		s.mu.Unlock()
	}

	if ownership == OwnershipExternal {
		s.pendingPerformance = &managedPerformance{profile, idleEnabled, idleSeconds, keepResident, restricted, cleanup, protection}
		return s.Snapshot(), nil
	}

	if ownership == OwnershipManaged {
		// 仅档位名变化（Core 不据此调整）或等价映射时只更新已保存值，不无谓重启。
		prevModelIdle, prevLLMIdle := managedIdleTimeouts(prevEnabled, prevSeconds, prevKeep)
		nextModelIdle, nextLLMIdle := managedIdleTimeouts(idleEnabled, idleSeconds, keepResident)
		if prevModelIdle == nextModelIdle && prevLLMIdle == nextLLMIdle && prevKeep == keepResident && prevRestricted == restricted && prevCleanup == cleanup && prevProtection == protection {
			apply(profile, idleEnabled, idleSeconds, keepResident, restricted, cleanup, protection)
			return s.Snapshot(), nil
		}
		toReload := s.collectModelsToReloadLocked()
		if _, err := s.stopManagedLocked(false); err != nil {
			return s.Snapshot(), err
		}
		apply(profile, idleEnabled, idleSeconds, keepResident, restricted, cleanup, protection)
		ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StartupTimeout)
		defer cancel()
		snap, err := s.startManagedLocked(ctx, extAccess)
		if err != nil {
			apply(prevProfile, prevEnabled, prevSeconds, prevKeep, prevRestricted, prevCleanup, prevProtection)
			err = s.restoreManagedLocked(extAccess, err)
			return s.Snapshot(), err
		}
		if len(toReload) > 0 {
			go s.reloadModelsAfterRestart(toReload)
		}
		return snap, nil
	}

	apply(profile, idleEnabled, idleSeconds, keepResident, restricted, cleanup, protection)
	return s.Snapshot(), nil
}

// GetKeepModelsResident 返回当前是否启用模型常驻内存策略（不自动卸载空闲模型）。
func (s *RuntimeService) GetKeepModelsResident() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cfg.KeepModelsResident
}

// persistKeepModelsResident 持久化模型常驻偏好；prefSvc 为 nil 时无操作。
func (s *RuntimeService) persistKeepModelsResident(prefSvc *PreferenceService, keep bool) error {
	if prefSvc == nil {
		return nil
	}
	prefs, err := prefSvc.GetPreferences()
	if err != nil {
		return err
	}
	prefs.General.KeepModelsResident = keep
	// 内部持久化不触发性能应用回调，避免与 ApplyPerformancePreferences 递归。
	_, err = prefSvc.savePreferencesInternal(prefs)
	return err
}

// Preserve the primary service code when restoring a failed configuration change also fails.
func withRollbackFailure(primary, rollback error) error {
	if rollback == nil {
		return primary
	}
	var se *ServiceError
	if errors.As(primary, &se) {
		combined := *se
		combined.Message += "；恢复原配置失败，请检查服务与偏好设置"
		return &combined
	}
	return errors.Join(primary, fmt.Errorf("恢复原配置失败: %w", rollback))
}

func (s *RuntimeService) restoreManagedLocked(externalAccess bool, primary error) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StartupTimeout)
	defer cancel()
	_, err := s.startManagedLocked(ctx, externalAccess)
	return withRollbackFailure(primary, err)
}

// SetKeepModelsResident 切换模型空闲卸载策略并持久化；受管模式下将优雅重启服务使策略立即生效。
// 事务语义：先持久化目标偏好再做普通停机检查（有租约/探测失败/BUSY 均拒绝），
// 成功重启后才把生效快照改到目标值；任一失败都回滚生效值与已保存偏好，
// 因此失败不谎报生效，以同值重试会再次真正尝试重启。
func (s *RuntimeService) SetKeepModelsResident(keep bool) (RuntimeSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.Lock()
	prevKeep := s.cfg.KeepModelsResident
	ownership := s.snapshot.Ownership
	extAccess := s.snapshot.ExternalAccess
	prefSvc := s.cfg.Preferences
	s.mu.Unlock()

	if prevKeep == keep && (s.pendingPerformance == nil || s.pendingPerformance.keep == keep) {
		return s.Snapshot(), nil
	}

	applyKeep := func(v bool) {
		s.mu.Lock()
		s.cfg.KeepModelsResident = v
		s.snapshot.KeepModelsResident = v
		s.snapshot.UpdatedAt = time.Now()
		s.mu.Unlock()
	}

	if ownership == OwnershipManaged {
		if err := s.persistKeepModelsResident(prefSvc, keep); err != nil {
			return s.Snapshot(), err
		}
		toReload := s.collectModelsToReloadLocked()
		if _, err := s.stopManagedLocked(false); err != nil {
			err = withRollbackFailure(err, s.persistKeepModelsResident(prefSvc, prevKeep))
			return s.Snapshot(), err
		}
		applyKeep(keep)
		ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StartupTimeout)
		defer cancel()
		snap, err := s.startManagedLocked(ctx, extAccess)
		if err != nil {
			applyKeep(prevKeep)
			err = withRollbackFailure(err, s.persistKeepModelsResident(prefSvc, prevKeep))
			err = s.restoreManagedLocked(extAccess, err)
			return s.Snapshot(), err
		}
		if len(toReload) > 0 {
			go s.reloadModelsAfterRestart(toReload)
		}
		return snap, nil
	}

	applyKeep(keep)
	if err := s.persistKeepModelsResident(prefSvc, keep); err != nil {
		applyKeep(prevKeep)
		return s.Snapshot(), err
	}
	if s.pendingPerformance != nil {
		s.pendingPerformance.keep = keep
	}
	return s.Snapshot(), nil
}

// GetModelCacheDir 返回当前生效的模型缓存目录（显式配置 > 环境变量/默认目录）。
func (s *RuntimeService) GetModelCacheDir() string {
	s.mu.RLock()
	dir := strings.TrimSpace(s.cfg.ModelCacheDir)
	s.mu.RUnlock()
	if dir != "" {
		return dir
	}
	return resolveModelCacheDir()
}

// ApplyInitialModelCacheDir 在服务启动前应用持久化配置中的模型目录。
func (s *RuntimeService) ApplyInitialModelCacheDir(dir string) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return
	}
	cleaned := filepath.Clean(dir)
	s.mu.Lock()
	s.cfg.ModelCacheDir = cleaned
	s.mu.Unlock()
}

// ApplyInitialServicePort 在服务启动前应用持久化配置中的首选服务端口（0 表示默认 9981）。
func (s *RuntimeService) ApplyInitialServicePort(port int) {
	effective := port
	if effective == 0 {
		effective = DefaultExternalPort
	}
	if effective < 1024 || effective > 65535 {
		return
	}
	s.mu.Lock()
	s.cfg.ExternalPort = effective
	s.snapshot.PreferredPort = effective
	s.mu.Unlock()
}

// SetServicePort 更新首选本地服务端口（0 表示恢复默认 9981，其余须在 1024–65535）；
// 若当前为受管服务则优雅重启使其生效。
func (s *RuntimeService) SetServicePort(port int) (RuntimeSnapshot, error) {
	if port != 0 && (port < 1024 || port > 65535) {
		return s.Snapshot(), &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: "服务端口须为 0（默认 9981）或 1024–65535 之间的整数",
		}
	}
	effective := port
	if effective == 0 {
		effective = DefaultExternalPort
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.RLock()
	ownership := s.snapshot.Ownership
	extAccess := s.snapshot.ExternalAccess
	prevPort := s.cfg.ExternalPort
	s.mu.RUnlock()

	if ownership == OwnershipExternal {
		return s.Snapshot(), &ServiceError{
			Code:    "FORBIDDEN",
			Message: "当前连接的是外部独立服务，桌面端无权修改服务端口",
		}
	}

	applyPort := func(v int) {
		s.mu.Lock()
		s.cfg.ExternalPort = v
		s.snapshot.PreferredPort = v
		s.snapshot.UpdatedAt = time.Now()
		s.mu.Unlock()
	}

	if ownership == OwnershipManaged {
		s.mu.RLock()
		needsRestart := prevPort != effective || s.snapshot.ActualPort != effective
		s.mu.RUnlock()
		if !needsRestart {
			return s.Snapshot(), nil
		}
		// 先做普通停机检查（有租约/探测失败均拒绝），失败不改变首选端口。
		if _, err := s.stopManagedLocked(false); err != nil {
			return s.Snapshot(), err
		}
		applyPort(effective)
		ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StartupTimeout)
		defer cancel()
		snap, err := s.startManagedLocked(ctx, extAccess)
		if err != nil {
			applyPort(prevPort)
			err = s.restoreManagedLocked(extAccess, err)
			return s.Snapshot(), err
		}
		return snap, nil
	}

	applyPort(effective)
	return s.Snapshot(), nil
}

// SetModelCacheDir 更新模型缓存目录；传空串表示恢复默认目录。
// 若当前为受管连接（OwnershipManaged），则优雅重启受管 voxkite serve 使新的 --model-cache 立即生效；
// 若为外部独立服务（OwnershipExternal），不强杀外部进程，正常返回最新快照。
func (s *RuntimeService) SetModelCacheDir(dir string) (RuntimeSnapshot, error) {
	dir = strings.TrimSpace(dir)
	effectiveDir := ""
	if dir != "" {
		effectiveDir = filepath.Clean(dir)
		if info, err := os.Stat(effectiveDir); err == nil {
			if !info.IsDir() {
				return s.Snapshot(), &ServiceError{
					Code:    "INVALID_ARGUMENT",
					Message: "模型存储路径必须是文件夹，不能是文件",
				}
			}
		} else if os.IsNotExist(err) {
			if mkErr := os.MkdirAll(effectiveDir, 0o755); mkErr != nil {
				return s.Snapshot(), &ServiceError{
					Code:    "INVALID_ARGUMENT",
					Message: fmt.Sprintf("创建模型目录失败：%v", mkErr),
				}
			}
		} else {
			return s.Snapshot(), &ServiceError{
				Code:    "INVALID_ARGUMENT",
				Message: fmt.Sprintf("无法访问模型目录：%v", err),
			}
		}
	} else {
		effectiveDir = resolveModelCacheDir()
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.Lock()
	prevDir := s.cfg.ModelCacheDir
	ownership := s.snapshot.Ownership
	extAccess := s.snapshot.ExternalAccess
	s.mu.Unlock()

	applyDir := func(v string) {
		s.mu.Lock()
		s.cfg.ModelCacheDir = v
		s.mu.Unlock()
	}

	if ownership == OwnershipManaged {
		// 先做普通停机检查，失败不改变模型目录、不杀进程。
		if _, err := s.stopManagedLocked(false); err != nil {
			return s.Snapshot(), err
		}
		applyDir(effectiveDir)
		ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StartupTimeout)
		defer cancel()
		snap, err := s.startManagedLocked(ctx, extAccess)
		if err != nil {
			applyDir(prevDir)
			err = s.restoreManagedLocked(extAccess, err)
			return s.Snapshot(), err
		}
		return snap, nil
	}

	applyDir(effectiveDir)
	return s.Snapshot(), nil
}

// Connect 发现并连接已有合法 Voxkite Daemon；若不存在则返回错误并将状态置为 disconnected。
func (s *RuntimeService) Connect() (RuntimeSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	return s.connectLocked(ctx)
}

// ConnectOrStart 先尝试发现已有合法 Daemon，若不存在则在单飞锁保护下启动受管 Daemon。
func (s *RuntimeService) ConnectOrStart(externalAccess bool) (RuntimeSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StartupTimeout)
	defer cancel()

	if snap, err := s.connectLocked(ctx); err == nil {
		return snap, nil
	}
	return s.startManagedLocked(ctx, externalAccess)
}

func (s *RuntimeService) connectLocked(ctx context.Context) (RuntimeSnapshot, error) {
	s.setConnState(ConnConnecting, nil)

	found, ok := discoverExistingDaemon(ctx, s.cfg)
	if !ok {
		err := &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "未检测到运行中的本地 AI 服务",
			Retryable: true,
		}
		s.mu.Lock()
		s.client = nil
		s.allowLocalUnverified = false
		s.localParakeetActive = false
		s.snapshot.Ownership = OwnershipNone
		s.snapshot.Endpoint = ""
		s.snapshot.PID = 0
		s.snapshot.Healthy = false
		s.snapshot.Ready = false
		s.snapshot.ConnState = ConnDisconnected
		s.snapshot.Capabilities = defaultUnknownCapabilities()
		s.snapshot.Models = nil
		s.snapshot.LastError = err
		s.snapshot.UpdatedAt = time.Now()
		snap := s.cloneSnapshotLocked()
		cb := s.cfg.OnStatusChange
		s.mu.Unlock()
		if cb != nil {
			cb(snap)
		}
		return snap, err
	}

	s.mu.Lock()
	s.client = found.client
	s.tokenFile = found.tokenFile
	s.managedCatalogPath = found.catalogPath
	s.allowLocalUnverified = found.allowLocalUnverified
	s.localParakeetActive = found.localParakeetActive
	if found.ownership == OwnershipManaged {
		s.rewriteProtection = normalizeRewriteProtection(found.rewriteProtection)
	}
	s.snapshot.Ownership = found.ownership
	s.snapshot.Endpoint = found.client.Endpoint()
	s.snapshot.ExternalAccess = found.externalAccess
	s.snapshot.PreferredPort = s.cfg.ExternalPort
	s.snapshot.ActualPort = parsePortFromEndpoint(found.client.Endpoint())
	s.snapshot.PortFallbackNotice = ""
	s.snapshot.PID = found.pid
	s.snapshot.Epoch++
	s.snapshot.LastError = nil
	s.mu.Unlock()

	return s.refreshSnapshot(ctx)
}

// StartManaged 在跨进程文件锁保护下启动受管 Daemon；若已发现合法服务则直接连接。
func (s *RuntimeService) StartManaged(externalAccess bool) (RuntimeSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StartupTimeout)
	defer cancel()

	return s.startManagedLocked(ctx, externalAccess)
}

func (s *RuntimeService) startManagedLocked(ctx context.Context, externalAccess bool) (RuntimeSnapshot, error) {
	lock, err := acquireDaemonLock(s.cfg.DataDir)
	if err != nil {
		se := &ServiceError{Code: "INTERNAL", Message: "无法获取服务单飞锁", Detail: err.Error()}
		s.setConnState(ConnError, se)
		return s.Snapshot(), se
	}
	defer lock.release()

	// 加锁后再次检查是否已有合法 Daemon（防止并发双启动）
	if found, ok := discoverExistingDaemon(ctx, s.cfg); ok {
		s.mu.Lock()
		s.client = found.client
		s.tokenFile = found.tokenFile
		s.managedCatalogPath = found.catalogPath
		// 仅恢复通过身份检查的受管进程的启动记录。
		s.allowLocalUnverified = found.allowLocalUnverified
		s.localParakeetActive = found.localParakeetActive
		if found.ownership == OwnershipManaged {
			s.rewriteProtection = normalizeRewriteProtection(found.rewriteProtection)
		}
		s.snapshot.Ownership = found.ownership
		s.snapshot.Endpoint = found.client.Endpoint()
		s.snapshot.ExternalAccess = found.externalAccess
		s.snapshot.PreferredPort = s.cfg.ExternalPort
		s.snapshot.ActualPort = parsePortFromEndpoint(found.client.Endpoint())
		s.snapshot.PortFallbackNotice = ""
		s.snapshot.PID = found.pid
		s.snapshot.Epoch++
		s.snapshot.LastError = nil
		s.mu.Unlock()
		return s.refreshSnapshot(ctx)
	}

	s.setConnState(ConnConnecting, nil)

	preferredPort := s.cfg.ExternalPort
	if preferredPort <= 0 {
		preferredPort = DefaultExternalPort
	}
	port, err := allocatePreferredLoopbackPort(preferredPort)
	if err != nil {
		se := &ServiceError{Code: "INTERNAL", Message: "分配本地空闲端口失败", Detail: err.Error()}
		s.setConnState(ConnError, se)
		return s.Snapshot(), se
	}
	var fallbackNotice string
	if port != preferredPort {
		if preferredPort == DefaultExternalPort {
			fallbackNotice = fmt.Sprintf("默认端口 %d 已被其他程序占用，已自动切换至 %d", preferredPort, port)
		} else {
			fallbackNotice = fmt.Sprintf("首选端口 %d 已被其他程序占用，已自动切换至 %d", preferredPort, port)
		}
	}

	var tokenFile string
	if externalAccess {
		tokenFile = filepath.Join(s.cfg.VoxkiteConfigDir, "credentials.json")
		if err := os.MkdirAll(filepath.Dir(tokenFile), 0700); err != nil {
			se := &ServiceError{Code: "INTERNAL", Message: "创建凭证目录失败", Detail: err.Error()}
			s.setConnState(ConnError, se)
			return s.Snapshot(), se
		}
	} else {
		if err := os.MkdirAll(s.cfg.DataDir, 0700); err != nil {
			se := &ServiceError{Code: "INTERNAL", Message: "创建桌面数据目录失败", Detail: err.Error()}
			s.setConnState(ConnError, se)
			return s.Snapshot(), se
		}
		tokenFile = filepath.Join(s.cfg.DataDir, "managed-credentials.json")
	}

	s.mu.RLock()
	cleanup := s.cleanupModel
	protection := normalizeRewriteProtection(s.rewriteProtection)
	restricted := s.restrictModelStartup
	keepResident := s.cfg.KeepModelsResident
	idleEnabled := idleUnloadEnabledValue(s.cfg.IdleUnloadEnabled)
	idleSeconds := s.cfg.IdleUnloadSeconds
	s.mu.RUnlock()

	if pending := s.pendingPerformance; pending != nil {
		restricted = pending.restricted
		cleanup = pending.cleanupModel
		protection = normalizeRewriteProtection(pending.rewriteProtection)
		idleEnabled, idleSeconds, keepResident = pending.enabled, pending.seconds, pending.keep
	}
	args := []string{
		"serve",
		"--host", "127.0.0.1",
		"--port", strconv.Itoa(port),
		"--token-file", tokenFile,
	}
	localParakeet := readLocalParakeetAuthorization(s.cfg.DataDir)
	modelIdle, llmIdle := managedIdleTimeouts(idleEnabled, idleSeconds, keepResident)
	cfgPath, cfgErr := writeManagedServeConfigWithProtection(s.cfg.DataDir, modelIdle, llmIdle, s.GetModelCacheDir(), localParakeet, restricted, cleanup, protection)
	if cfgErr != nil {
		se := &ServiceError{Code: "INTERNAL", Message: "生成受管服务配置失败", Detail: cfgErr.Error()}
		s.setConnState(ConnError, se)
		return s.Snapshot(), se
	}
	args = append(args, "--config", cfgPath)
	if s.cfg.RuntimeMode != "" {
		args = append(args, "--runtime", s.cfg.RuntimeMode)
	}
	if s.cfg.WorkerBinary != "" && s.cfg.RuntimeMode != "embedded" {
		args = append(args, "--worker-path", s.cfg.WorkerBinary)
	}
	if s.cfg.ModelCacheDir != "" {
		args = append(args, "--model-cache", s.cfg.ModelCacheDir)
	}
	if s.cfg.CatalogPath != "" {
		args = append(args, "--catalog", s.cfg.CatalogPath)
	}

	cmd := exec.Command(s.cfg.VoxkiteBinary, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var stderrBuf limitedBuffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		se := &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "启动本地 AI 服务失败",
			Retryable: true,
			Detail:    err.Error(),
		}
		s.setConnState(ConnError, se)
		return s.Snapshot(), se
	}

	cmdDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(cmdDone)
	}()

	endpoint := fmt.Sprintf("http://127.0.0.1:%d", port)
	client, err := s.waitForDaemonReady(ctx, endpoint, tokenFile, cmdDone)
	if err != nil {
		_ = terminateProcessGroup(cmd.Process.Pid, cmdDone, 2*time.Second)
		detail := err.Error()
		if stderrMsg := strings.TrimSpace(stderrBuf.String()); stderrMsg != "" {
			detail = fmt.Sprintf("%s: %s", detail, stderrMsg)
		}
		se := &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "本地 AI 服务启动超时或握手失败",
			Retryable: true,
			Detail:    detail,
		}
		s.setConnState(ConnError, se)
		return s.Snapshot(), se
	}

	client.cleanupModel = cleanup
	if cleanup == "" {
		client.cleanupModel = defaultCleanupModel(s.GetModelCacheDir())
	}
	state := ManagedRuntimeState{
		CatalogPath:          s.cfg.CatalogPath,
		CleanupModel:         client.cleanupModel,
		RewriteProtection:    protection,
		AllowLocalUnverified: !restricted, LocalParakeetActive: localParakeet,
		PID:            cmd.Process.Pid,
		Endpoint:       endpoint,
		TokenFile:      tokenFile,
		ExternalAccess: externalAccess,
		StartedAt:      time.Now(),
	}
	if err := writeManagedState(s.cfg.DataDir, state); err != nil {
		_ = terminateProcessGroup(cmd.Process.Pid, cmdDone, 2*time.Second)
		se := &ServiceError{Code: "INTERNAL", Message: "保存服务状态失败", Detail: err.Error()}
		s.setConnState(ConnError, se)
		return s.Snapshot(), se
	}

	s.mu.Lock()
	s.client = client
	s.cmd = cmd
	s.cmdDone = cmdDone
	s.tokenFile = tokenFile
	s.managedCatalogPath = state.CatalogPath
	if pending := s.pendingPerformance; pending != nil {
		s.restrictModelStartup = pending.restricted
		s.cleanupModel = pending.cleanupModel
		s.rewriteProtection = normalizeRewriteProtection(pending.rewriteProtection)
		s.cfg.PerformanceProfile = pending.profile
		s.cfg.IdleUnloadEnabled = &pending.enabled
		s.cfg.IdleUnloadSeconds = pending.seconds
		s.cfg.KeepModelsResident = pending.keep
		s.pendingPerformance = nil
	}
	s.snapshot.ManagedIdleTimeout, _ = managedIdleTimeouts(idleEnabled, idleSeconds, keepResident)
	s.allowLocalUnverified = !restricted
	s.localParakeetActive = localParakeet
	s.snapshot.Ownership = OwnershipManaged
	s.snapshot.Endpoint = endpoint
	s.snapshot.ExternalAccess = externalAccess
	s.snapshot.PreferredPort = preferredPort
	s.snapshot.ActualPort = port
	s.snapshot.PortFallbackNotice = fallbackNotice
	s.snapshot.PID = cmd.Process.Pid
	s.snapshot.Epoch++
	s.snapshot.LastError = nil
	s.mu.Unlock()

	return s.refreshSnapshot(ctx)
}

func (s *RuntimeService) waitForDaemonReady(ctx context.Context, endpoint, tokenFile string, cmdDone <-chan struct{}) (*RuntimeClient, error) {
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-cmdDone:
			return nil, errors.New("daemon process exited before becoming ready")
		case <-ticker.C:
			client, err := verifyVoxkiteIdentity(ctx, endpoint, tokenFile)
			if err == nil {
				if readyErr := client.ProbeReady(ctx); readyErr == nil {
					return client, nil
				}
			}
		}
	}
}

// StopManaged 停止受管 Daemon；外部服务禁止停止；存在活动任务时拒绝停止。
func (s *RuntimeService) StopManaged() (RuntimeSnapshot, error) {
	return s.stopManaged(false)
}

// ForceStopManaged 在用户明确确认后强制停止受管 Daemon（仍禁止停止外部服务）。
func (s *RuntimeService) ForceStopManaged() (RuntimeSnapshot, error) {
	return s.stopManaged(true)
}

func (s *RuntimeService) stopManaged(force bool) (RuntimeSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	return s.stopManagedLocked(force)
}

func (s *RuntimeService) stopManagedLocked(force bool) (RuntimeSnapshot, error) {
	s.mu.RLock()
	ownership := s.snapshot.Ownership
	pid := s.snapshot.PID
	cmdDone := s.cmdDone
	client := s.client
	s.mu.RUnlock()

	if ownership == OwnershipExternal {
		return s.Snapshot(), &ServiceError{
			Code:    "FORBIDDEN",
			Message: "当前连接的是外部独立服务，桌面端无权停止",
		}
	}
	if ownership == OwnershipNone || pid <= 0 {
		return s.Snapshot(), nil
	}

	if !force {
		// 普通停机（含重启与配置重启）必须先确认负载：未知/超时/坏响应/缺预算一律拒绝，
		// 不得把查询失败当作零占用继续杀进程；错误对调用方可见。
		if client == nil {
			return s.Snapshot(), &ServiceError{
				Code:      "UNAVAILABLE",
				Message:   "无法确认本地 AI 服务当前负载，已拒绝停止",
				Retryable: true,
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		res, err := client.SystemResources(ctx)
		if err == nil && res.ActiveTasks == 0 && res.AudioBudget.ActiveLeases == 0 {
			err = client.checkASRIdle(ctx)
		}
		cancel()
		if err != nil {
			var busy *ServiceError
			if errors.As(err, &busy) && busy.Code == "BUSY" {
				return s.Snapshot(), busy
			}
			code := "UNAVAILABLE"
			var se *ServiceError
			if errors.As(err, &se) && se.Code != "" {
				code = se.Code
			}
			return s.Snapshot(), &ServiceError{
				Code:      code,
				Message:   "无法确认本地 AI 服务当前负载，已拒绝停止",
				Retryable: true,
				Detail:    err.Error(),
			}
		}
		if res.ActiveTasks > 0 || res.AudioBudget.ActiveLeases > 0 {
			return s.Snapshot(), &ServiceError{
				Code:      "BUSY",
				Message:   fmt.Sprintf("当前有 %d 个活动任务或资源租约，请先等待完成或确认强制停止", max(res.ActiveTasks, res.AudioBudget.ActiveLeases)),
				Retryable: true,
			}
		}
	}

	if err := terminateProcessGroup(pid, cmdDone, 5*time.Second); err != nil {
		return s.Snapshot(), &ServiceError{
			Code:    "INTERNAL",
			Message: "停止受管 AI 服务失败",
			Detail:  err.Error(),
		}
	}
	clearManagedState(s.cfg.DataDir)

	s.mu.Lock()
	s.client = nil
	s.cmd = nil
	s.cmdDone = nil
	s.allowLocalUnverified = false
	s.localParakeetActive = false
	s.snapshot.Ownership = OwnershipNone
	s.snapshot.Endpoint = ""
	s.snapshot.ActualPort = 0
	s.snapshot.PortFallbackNotice = ""
	s.snapshot.PID = 0
	s.snapshot.Healthy = false
	s.snapshot.Ready = false
	s.snapshot.ConnState = ConnDisconnected
	s.snapshot.Capabilities = defaultUnknownCapabilities()
	s.snapshot.Models = nil
	s.snapshot.Epoch++
	s.snapshot.LastError = nil
	s.snapshot.UpdatedAt = time.Now()
	snap := s.cloneSnapshotLocked()
	cb := s.cfg.OnStatusChange
	s.mu.Unlock()

	if cb != nil {
		cb(snap)
	}
	return snap, nil
}

// RestartManaged 以单一事务重启受管 Daemon，外部服务禁止重启。
func (s *RuntimeService) RestartManaged() (RuntimeSnapshot, error) {
	s.opMu.Lock()
	defer s.opMu.Unlock()

	s.mu.RLock()
	ownership := s.snapshot.Ownership
	extAccess := s.snapshot.ExternalAccess
	s.mu.RUnlock()

	if ownership == OwnershipExternal {
		return s.Snapshot(), &ServiceError{
			Code:    "FORBIDDEN",
			Message: "当前连接的是外部独立服务，桌面端无权重启",
		}
	}

	if ownership == OwnershipManaged {
		if _, err := s.stopManagedLocked(false); err != nil {
			return s.Snapshot(), err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.StartupTimeout)
	defer cancel()
	return s.startManagedLocked(ctx, extAccess)
}

// ReleaseIdleModels 遍历模型状态，仅卸载 ref_count == 0 的空闲已加载模型，活动模型不强杀。
func (s *RuntimeService) ReleaseIdleModels() (ReleaseIdleResult, error) {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()

	if client == nil {
		return ReleaseIdleResult{}, &ServiceError{
			Code:      "UNAVAILABLE",
			Message:   "当前未连接 AI 服务",
			Retryable: true,
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	models, err := client.ListModels(ctx)
	if err != nil {
		return ReleaseIdleResult{}, err
	}

	res := ReleaseIdleResult{
		Released: make([]string, 0),
		Skipped:  make(map[string]string),
		Errors:   make(map[string]string),
	}

	for _, m := range models {
		st, err := client.ModelStatus(ctx, m.ID)
		if err != nil {
			res.Errors[m.ID] = err.Error()
			continue
		}
		if isBusyState(st.State) {
			res.Skipped[m.ID] = fmt.Sprintf("模型处于 %s 状态，暂不卸载", st.State)
			continue
		}
		if !isLoadedState(st.State) {
			continue
		}
		if st.RefCount > 0 {
			res.Skipped[m.ID] = fmt.Sprintf("正在被 %d 个任务占用", st.RefCount)
			continue
		}
		// Admin unload 在返回 202 前已同步完成，失败直接返回 HTTP 错误；
		// 仍校验 operation_id，避免把不完整响应误报为成功。
		if _, busy := s.modelTransitions.LoadOrStore(m.ID, struct{}{}); busy {
			res.Skipped[m.ID] = modelTransitionBusy().Message
			continue
		}
		opID, err := client.UnloadModel(ctx, m.ID)
		s.modelTransitions.Delete(m.ID)
		if err != nil {
			res.Errors[m.ID] = modelActionError(m.Task, err).Error()
			continue
		}
		if strings.TrimSpace(opID) == "" {
			res.Errors[m.ID] = "服务端未返回有效的卸载操作 ID"
			continue
		}
		res.Released = append(res.Released, m.ID)
	}

	// 卸载已完成，使用独立有限超时刷新快照，避免被前序请求耗尽时限。
	refreshCtx, cancelRefresh := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelRefresh()
	_, _ = s.refreshSnapshot(refreshCtx)
	return res, nil
}

// Snapshot 返回最新权威快照；若已连接则尝试同步刷新一次。
func (s *RuntimeService) Snapshot() RuntimeSnapshot {
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()

	if client != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		snap, err := s.refreshSnapshot(ctx)
		cancel()
		if err == nil {
			return snap
		}
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cloneSnapshotLocked()
}

// Capabilities 返回当前能力集合。
func (s *RuntimeService) Capabilities() CapabilitySet {
	return s.Snapshot().Capabilities
}

// StartMonitor 启动后台健康探测与断线重连循环。
func (s *RuntimeService) StartMonitor(ctx context.Context) {
	s.mu.Lock()
	if s.monitorStop != nil {
		s.monitorStop()
	}
	monCtx, cancel := context.WithCancel(ctx)
	s.monitorStop = cancel
	interval := s.cfg.HealthInterval
	s.mu.Unlock()

	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-monCtx.Done():
				return
			case <-ticker.C:
				s.monitorTick(monCtx)
			}
		}
	}()
}

// ShutdownUI 停止后台监控；退出 UI 与停止服务分离，绝不误杀外部服务。
func (s *RuntimeService) ShutdownUI(stopManaged bool) {
	s.mu.Lock()
	if s.monitorStop != nil {
		s.monitorStop()
		s.monitorStop = nil
	}
	ownership := s.snapshot.Ownership
	s.mu.Unlock()

	if stopManaged && ownership == OwnershipManaged {
		_, _ = s.StopManaged()
	}
}

func (s *RuntimeService) monitorTick(ctx context.Context) {
	s.mu.RLock()
	client := s.client
	startEpoch := s.snapshot.Epoch
	prevConn := s.snapshot.ConnState
	ownership := s.snapshot.Ownership
	s.mu.RUnlock()

	if client == nil {
		return
	}

	probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	if _, err := s.refreshSnapshot(probeCtx); err != nil {
		if errors.Is(err, errStaleSnapshot) {
			return
		}
		// 断开或异常退出：立即标记为 reconnecting（或 disconnected），推送状态，绝不崩溃
		nextState := ConnReconnecting
		if ownership == OwnershipNone {
			nextState = ConnDisconnected
		}
		if prevConn != nextState {
			var se *ServiceError
			if !errors.As(err, &se) {
				se = &ServiceError{Code: "UNAVAILABLE", Message: "与本地 AI 服务的连接已断开", Retryable: true, Detail: err.Error()}
			}
			s.mu.Lock()
			if ctx.Err() != nil || s.client != client || s.snapshot.Epoch != startEpoch || s.snapshot.ConnState == nextState {
				s.mu.Unlock()
				return
			}
			s.snapshot.Healthy = false
			s.snapshot.Ready = false
			s.snapshot.ConnState = nextState
			s.snapshot.LastError = se
			s.snapshot.UpdatedAt = time.Now()
			snap := s.cloneSnapshotLocked()
			cb := s.cfg.OnStatusChange
			s.mu.Unlock()
			if cb != nil {
				cb(snap)
			}
		} else {
			// 尝试重连恢复（如外部服务重启或同端点恢复）
			s.mu.RLock()
			stale := ctx.Err() != nil || s.client != client || s.snapshot.Epoch != startEpoch
			s.mu.RUnlock()
			if stale {
				return
			}
			if found, ok := discoverExistingDaemon(probeCtx, s.cfg); ok {
				s.mu.Lock()
				if ctx.Err() != nil || s.client != client || s.snapshot.Epoch != startEpoch {
					s.mu.Unlock()
					return
				}
				s.client = found.client
				s.managedCatalogPath = found.catalogPath
				s.allowLocalUnverified = found.allowLocalUnverified
				s.localParakeetActive = found.localParakeetActive
				if found.ownership == OwnershipManaged {
					s.rewriteProtection = normalizeRewriteProtection(found.rewriteProtection)
				}
				s.snapshot.Ownership = found.ownership
				s.snapshot.Endpoint = found.client.Endpoint()
				s.snapshot.PID = found.pid
				s.snapshot.Epoch++
				s.mu.Unlock()
				_, _ = s.refreshSnapshot(probeCtx)
			}
		}
		return
	}

	// 若之前处于断开/重连状态，恢复连接时递增 epoch 通知前端重拉全量快照
	if prevConn != ConnConnected {
		s.mu.Lock()
		if ctx.Err() != nil || s.client != client || s.snapshot.Epoch != startEpoch || s.snapshot.ConnState != ConnConnected {
			s.mu.Unlock()
			return
		}
		s.snapshot.Epoch++
		snap := s.cloneSnapshotLocked()
		cb := s.cfg.OnStatusChange
		s.mu.Unlock()
		if cb != nil {
			cb(snap)
		}
	}
}

var errStaleSnapshot = errors.New("stale snapshot refresh")

func (s *RuntimeService) currentSnapshot() RuntimeSnapshot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cloneSnapshotLocked()
}

func (s *RuntimeService) refreshSnapshot(ctx context.Context) (RuntimeSnapshot, error) {
	s.mu.RLock()
	client := s.client
	startEpoch := s.snapshot.Epoch
	s.mu.RUnlock()

	if client == nil {
		return s.currentSnapshot(), &ServiceError{Code: "UNAVAILABLE", Message: "未连接 AI 服务", Retryable: true}
	}

	if err := client.ProbeHealth(ctx); err != nil {
		s.mu.RLock()
		stale := s.client != client || s.snapshot.Epoch != startEpoch
		snap := s.cloneSnapshotLocked()
		s.mu.RUnlock()
		if stale {
			return snap, errStaleSnapshot
		}
		return snap, err
	}
	ready := client.ProbeReady(ctx) == nil

	models, err := client.ListModels(ctx)
	if err != nil {
		s.mu.RLock()
		stale := s.client != client || s.snapshot.Epoch != startEpoch
		snap := s.cloneSnapshotLocked()
		s.mu.RUnlock()
		if stale {
			return snap, errStaleSnapshot
		}
		return snap, err
	}

	loadedCount := 0
	for i := range models {
		st, stErr := client.ModelStatus(ctx, models[i].ID)
		if stErr == nil {
			models[i].State = st.State
			models[i].RefCount = st.RefCount
			models[i].LoadedAt = st.LoadedAt
			models[i].LastUsed = st.LastUsed
			models[i].ErrorCode = st.ErrorCode
			models[i].Retryable = st.Retryable
			if isLoadedState(st.State) {
				loadedCount++
			}
		}
	}

	res, resErr := client.SystemResources(ctx)
	if resErr != nil {
		res = ResourceSnapshot{
			PerformanceMode: "balanced",
			CollectedAt:     time.Now(),
		}
	}
	res.LoadedModels = loadedCount
	// Include quiet ASR sessions, without double counting their audio buffers.
	for _, m := range models {
		if m.Task == "asr" || m.Task == "asr_online" {
			res.ActiveTasks = max(res.ActiveTasks, int64(m.RefCount))
		}
	}
	if res.MemoryBytes == nil {
		s.mu.RLock()
		var pid int
		if s.client == client && s.snapshot.Epoch == startEpoch {
			pid = s.snapshot.PID
		}
		s.mu.RUnlock()
		if pid > 0 {
			if rss := measureProcessTreeRSS(pid); rss != nil {
				res.MemoryBytes = rss
			}
		}
	}

	caps := deriveCapabilities(models)
	if client.cleanupModel != "" {
		caps.Text.ModelID = client.cleanupModel
	}

	s.mu.Lock()
	if s.client != client || s.snapshot.Epoch != startEpoch {
		snap := s.cloneSnapshotLocked()
		s.mu.Unlock()
		return snap, errStaleSnapshot
	}
	prevState := s.snapshot.ConnState
	prevReady := s.snapshot.Ready
	now := time.Now()
	s.snapshot.Healthy = true
	s.snapshot.Ready = ready
	s.snapshot.ConnState = ConnConnected
	s.snapshot.KeepModelsResident = s.cfg.KeepModelsResident
	s.snapshot.Models = models
	s.snapshot.Resources = res
	s.snapshot.Capabilities = caps
	s.snapshot.LastError = nil
	s.snapshot.UpdatedAt = now
	snap := s.cloneSnapshotLocked()
	cb := s.cfg.OnStatusChange
	// 结构性变化立即推送；纯资源指标（内存/CPU/已用字节）变化与上次已通知基线比较，
	// 超出限频窗口才推送。快照本身已更新，限频不影响主动拉取的时效性。
	metricChanged := !equalInt64Ptr(res.MemoryBytes, s.lastNotifiedMemory) ||
		!equalFloat64Ptr(res.CPUPercent, s.lastNotifiedCPU) ||
		res.AudioBudget.UsedBytes != s.lastNotifiedUsed
	structuralChanged := !s.lastNotifyValid ||
		prevState != ConnConnected ||
		s.lastNotifiedConn != ConnConnected ||
		prevReady != ready ||
		s.lastNotifiedLoaded != snap.Resources.LoadedModels ||
		s.lastNotifiedTasks != res.ActiveTasks ||
		s.lastNotifiedLeases != res.AudioBudget.ActiveLeases
	shouldNotify := structuralChanged ||
		(metricChanged && (s.lastNotifyAt.IsZero() || now.Sub(s.lastNotifyAt) >= metricNotifyInterval))
	if shouldNotify && s.notifyInFlight {
		// 回调同步回拉触发的嵌套刷新不再二次通知，防止回调循环。
		shouldNotify = false
	}
	if shouldNotify {
		s.lastNotifyAt = now
		s.lastNotifyValid = true
		s.lastNotifiedConn = ConnConnected
		s.lastNotifiedLoaded = snap.Resources.LoadedModels
		s.lastNotifiedTasks = res.ActiveTasks
		s.lastNotifiedLeases = res.AudioBudget.ActiveLeases
		s.lastNotifiedUsed = res.AudioBudget.UsedBytes
		s.lastNotifiedMemory = cloneInt64Ptr(res.MemoryBytes)
		s.lastNotifiedCPU = cloneFloat64Ptr(res.CPUPercent)
		if cb != nil {
			s.notifyInFlight = true
		}
	}
	s.mu.Unlock()

	if shouldNotify && cb != nil {
		cb(snap)
		s.mu.Lock()
		s.notifyInFlight = false
		s.mu.Unlock()
	}
	return snap, nil
}

func equalInt64Ptr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func equalFloat64Ptr(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func cloneFloat64Ptr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func deriveCapabilities(models []ModelResidencyInfo) CapabilitySet {
	caps := defaultUnknownCapabilities()
	byTask := map[string][]ModelResidencyInfo{}
	for _, m := range models {
		if m.Task == "asr" && isStreamingOnlyModelInfo(m) {
			continue
		}
		byTask[m.Task] = append(byTask[m.Task], m)
	}

	resolve := func(task string) CapabilityItem {
		list := byTask[task]
		if len(list) == 0 {
			return CapabilityItem{Task: task, Status: CapabilityMissing, Reason: "未检测到可用模型"}
		}
		// 优先寻找已加载或验证通过的模型
		for _, m := range list {
			if isLoadedState(m.State) {
				return CapabilityItem{Task: task, Status: CapabilityAvailable, ModelID: m.ID}
			}
		}
		for _, m := range list {
			if isBusyState(m.State) {
				return CapabilityItem{Task: task, Status: CapabilityLoading, ModelID: m.ID}
			}
		}
		for _, m := range list {
			if m.Verification == "verified" {
				return CapabilityItem{Task: task, Status: CapabilityAvailable, ModelID: m.ID}
			}
		}
		return CapabilityItem{Task: task, Status: CapabilityMissing, ModelID: list[0].ID, Reason: "需要下载并校验模型"}
	}

	caps.ASR = resolve("asr")
	caps.TTS = resolve("tts")
	caps.VAD = resolve("vad")
	caps.Embedding = resolve("embedding")
	// 文本处理：Raw/Fast 始终可用（零 LLM 依赖），Smart/Rewrite 依赖 llm 模型
	llmItem := resolve("llm")
	caps.Text = CapabilityItem{
		Task:    "text",
		Status:  CapabilityAvailable,
		ModelID: llmItem.ModelID,
		Reason:  "快速纠错就绪",
	}
	if llmItem.Status != CapabilityAvailable {
		caps.Text.Reason = "快速纠错可用；智能润色需安装本地模型"
	}
	return caps
}

func (s *RuntimeService) setConnState(state ConnState, lastErr *ServiceError) {
	s.mu.Lock()
	s.snapshot.ConnState = state
	s.snapshot.LastError = lastErr
	s.snapshot.UpdatedAt = time.Now()
	snap := s.cloneSnapshotLocked()
	cb := s.cfg.OnStatusChange
	s.mu.Unlock()
	if cb != nil {
		cb(snap)
	}
}

func (s *RuntimeService) cloneSnapshotLocked() RuntimeSnapshot {
	cp := s.snapshot
	if cp.Ownership != OwnershipManaged || cp.ConnState != ConnConnected || s.cmd == nil || s.cmd.Process == nil || cp.PID != s.cmd.Process.Pid {
		cp.ManagedIdleTimeout = ""
	}
	if s.snapshot.Models != nil {
		cp.Models = append([]ModelResidencyInfo(nil), s.snapshot.Models...)
	}
	// Project a running desktop listener only into the UI copy. The daemon's
	// restart list, model selection and idle release must never own this process.
	if s.wake != nil && cp.Ownership == OwnershipManaged && cp.ConnState == ConnConnected {
		s.wake.mu.RLock()
		listening := s.wake.status.Phase == "listening"
		s.wake.mu.RUnlock()
		if listening {
			cp.Models = append(cp.Models, ModelResidencyInfo{
				ID: wake.ModelID, Version: wake.Version, Provider: "sherpa-onnx", Task: AbilityKWS,
				State: "READY", RefCount: 1, Capabilities: []string{"zh", "en"},
			})
			cp.Resources.LoadedModels++
		}
	}
	if s.snapshot.Resources.AudioBudget.ByCategory != nil {
		m := make(map[string]int64, len(s.snapshot.Resources.AudioBudget.ByCategory))
		for k, v := range s.snapshot.Resources.AudioBudget.ByCategory {
			m[k] = v
		}
		cp.Resources.AudioBudget.ByCategory = m
	}
	return cp
}

func terminateProcessGroup(pid int, done <-chan struct{}, timeout time.Duration) error {
	if pid <= 0 {
		return nil
	}
	// 先向进程组发送 SIGTERM，若进程组不存在则向单进程发送
	if err := syscall.Kill(-pid, syscall.SIGTERM); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return nil
		}
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}

	deadline := time.Now().Add(timeout)
	if done != nil {
		select {
		case <-done:
			return nil
		case <-time.After(timeout):
		}
	} else {
		for time.Now().Before(deadline) {
			if !isProcessAlive(pid) {
				return nil
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	// 超时未退出则强杀进程组，避免残留孤儿进程
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = syscall.Kill(pid, syscall.SIGKILL)
	if done != nil {
		select {
		case <-done:
		case <-time.After(time.Second):
		}
	}
	return nil
}

type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	const limit = 4096
	if b.buf.Len() < limit {
		remain := limit - b.buf.Len()
		if len(p) > remain {
			_, _ = b.buf.Write(p[:remain])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func parsePortFromEndpoint(endpoint string) int {
	if strings.TrimSpace(endpoint) == "" {
		return 0
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(u.Port())
	if err != nil || p <= 0 {
		return 0
	}
	return p
}

// collectModelsToReloadLocked 收集当前已加载的模型及用户配置的自启模型（去重），供受管服务重启后自动恢复。
func (s *RuntimeService) collectModelsToReloadLocked() []string {
	s.mu.RLock()
	seen := make(map[string]struct{})
	var ids []string
	for _, m := range s.snapshot.Models {
		if isLoadedState(m.State) && m.ID != "" {
			if _, ok := seen[m.ID]; !ok {
				seen[m.ID] = struct{}{}
				ids = append(ids, m.ID)
			}
		}
	}
	prefSvc := s.cfg.Preferences
	s.mu.RUnlock()

	if prefSvc != nil {
		if prefs, err := prefSvc.GetPreferences(); err == nil {
			for _, id := range prefs.General.AutoLoadModels {
				id = strings.TrimSpace(id)
				if id == "" || id == wake.ModelID {
					continue
				}
				if _, ok := seen[id]; !ok {
					seen[id] = struct{}{}
					ids = append(ids, id)
				}
			}
		}
	}
	return ids
}

// reloadModelsAfterRestart 在受管服务重启并就绪后，后台重新加载之前驻留的模型并刷新快照。
func (s *RuntimeService) reloadModelsAfterRestart(modelIDs []string) {
	if len(modelIDs) == 0 {
		return
	}
	s.mu.RLock()
	client := s.client
	s.mu.RUnlock()
	if client == nil {
		return
	}
	for _, id := range modelIDs {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		_, _ = client.LoadModel(ctx, id)
		cancel()
	}
	refreshCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.refreshSnapshot(refreshCtx)
}

// measureProcessTreeRSS 读取指定进程及其子进程（如 llama-server）的总常驻内存（字节）。
func measureProcessTreeRSS(rootPID int) *int64 {
	if rootPID <= 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-eo", "pid=,ppid=,rss=").Output()
	if err != nil {
		return nil
	}
	type procInfo struct {
		ppid  int
		rssKB int64
	}
	procs := make(map[int]procInfo)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		rssKB, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 == nil && err2 == nil && err3 == nil {
			procs[pid] = procInfo{ppid: ppid, rssKB: rssKB}
		}
	}
	if _, ok := procs[rootPID]; !ok {
		return nil
	}
	// BFS 汇总 rootPID 及其全部子孙进程的 RSS
	visited := map[int]bool{rootPID: true}
	queue := []int{rootPID}
	var totalKB int64
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		totalKB += procs[cur].rssKB
		for pid, info := range procs {
			if info.ppid == cur && !visited[pid] {
				visited[pid] = true
				queue = append(queue, pid)
			}
		}
	}
	if totalKB <= 0 {
		return nil
	}
	bytes := totalKB * 1024
	return &bytes
}

// managedIdleTimeouts 将桌面性能偏好映射为 Core 的两个真实时长参数：
// resources.model_idle_timeout 与 text.cleanup.idle_unload。
// 常驻（keepResident）优先级最高；关闭空闲卸载时以 8760h 等效“不卸载”（Core 要求时长 > 0）。
func managedIdleTimeouts(idleEnabled bool, idleSeconds int, keepResident bool) (string, string) {
	if keepResident || !idleEnabled {
		return "8760h", "8760h"
	}
	d := fmt.Sprintf("%ds", idleSeconds)
	return d, d
}

// writeManagedServeConfig 在数据目录生成受管服务配置：默认启用本地 LLM 文本润色，并按需设置常驻超时。
// 保留该旧签名供既有调用方使用：未启用常驻时沿用历史默认 30m/300s 映射。
func writeManagedServeConfig(dataDir string, keepResident bool, modelCacheDir string) (string, error) {
	idleTimeout := "30m"
	llmIdleUnload := "300s"
	if keepResident {
		idleTimeout = "8760h"
		llmIdleUnload = "8760h"
	}
	return writeManagedServeConfigWithTimeouts(dataDir, idleTimeout, llmIdleUnload, modelCacheDir)
}

// writeManagedServeConfigWithPerformance 按已生效的空闲开关/秒数与常驻优先级生成受管服务配置。
func writeManagedServeConfigWithPerformance(dataDir string, idleEnabled bool, idleSeconds int, keepResident bool, modelCacheDir string) (string, error) {
	return writeManagedServeConfigWithPerformanceParakeet(dataDir, idleEnabled, idleSeconds, keepResident, modelCacheDir, false)
}

// writeManagedServeConfigWithPerformanceParakeet 在性能配置基础上，仅当用户已显式授权时
// 才写入 models.local_parakeet 与仅作用于该模型的 parakeet_disable_itn；
// 绝不设置全局 asr.itn 或 allow_unverified。
func writeManagedServeConfigWithPerformanceParakeet(dataDir string, idleEnabled bool, idleSeconds int, keepResident bool, modelCacheDir string, localParakeet bool) (string, error) {
	modelIdle, llmIdle := managedIdleTimeouts(idleEnabled, idleSeconds, keepResident)
	return writeManagedServeConfigWithTimeoutsParakeet(dataDir, modelIdle, llmIdle, modelCacheDir, localParakeet, false)
}

func writeManagedServeConfigWithTimeouts(dataDir string, idleTimeout string, llmIdleUnload string, modelCacheDir string) (string, error) {
	return writeManagedServeConfigWithTimeoutsParakeet(dataDir, idleTimeout, llmIdleUnload, modelCacheDir, false, false)
}

func normalizeRewriteProtection(v string) string {
	switch strings.TrimSpace(v) {
	case preferences.RewriteProtectionBalanced:
		return preferences.RewriteProtectionBalanced
	case preferences.RewriteProtectionOff:
		return preferences.RewriteProtectionOff
	default:
		return preferences.RewriteProtectionStrict
	}
}

// managedRewriteProtection reads the rewrite protection policy actually applied
// to the currently connected managed service. It only acquires the runtime read
// lock and never probes or mutates state. External, stopped, disconnected or
// unrecognized states report ok=false so callers keep conservative behavior.
func (s *RuntimeService) managedRewriteProtection() (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.snapshot.Ownership != OwnershipManaged || s.snapshot.ConnState != ConnConnected {
		return "", false
	}
	switch strings.TrimSpace(s.rewriteProtection) {
	case preferences.RewriteProtectionStrict, preferences.RewriteProtectionBalanced, preferences.RewriteProtectionOff:
		return normalizeRewriteProtection(s.rewriteProtection), true
	default:
		return "", false
	}
}

func writeManagedServeConfigWithTimeoutsParakeet(dataDir string, idleTimeout string, llmIdleUnload string, modelCacheDir string, localParakeet, restricted bool, selected ...string) (string, error) {
	selectedModel := ""
	if len(selected) > 0 {
		selectedModel = selected[0]
	}
	return writeManagedServeConfigWithProtection(dataDir, idleTimeout, llmIdleUnload, modelCacheDir, localParakeet, restricted, selectedModel, preferences.RewriteProtectionStrict)
}

func writeManagedServeConfigWithProtection(dataDir string, idleTimeout string, llmIdleUnload string, modelCacheDir string, localParakeet, restricted bool, selectedModel, rewriteProtection string) (string, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", fmt.Errorf("create managed config dir: %w", err)
	}
	cleanupModel := defaultCleanupModel(modelCacheDir)
	if selectedModel != "" {
		switch selectedModel {
		case "qwen3-0.6b-q4-k-m", "qwen3.5-0.8b-q4-k-m", "qwen2.5-0.5b-instruct-q4-k-m", "qwen3-0.6b-q8_0":
			cleanupModel = selectedModel
		default:
			return "", fmt.Errorf("unsupported cleanup model")
		}
	}
	cfgPath := filepath.Join(dataDir, "managed-serve.yaml")
	content := fmt.Sprintf(
		"# 由 Voxkite Desktop 自动生成的受管服务配置\nresources:\n  model_idle_timeout: %s\ntts:\n  enabled: true\ntext:\n  cleanup:\n    enabled: true\n    provider: llamacpp\n    model: %s\n    timeout: 15s\n    idle_unload: %s\n",
		idleTimeout,
		cleanupModel,
		llmIdleUnload,
	)
	switch strings.TrimSpace(rewriteProtection) {
	case "", preferences.RewriteProtectionStrict:
		// strict 可省略以兼容尚未升级的 Core 配置校验
	case preferences.RewriteProtectionBalanced:
		content += "    protection: balanced\n"
	case preferences.RewriteProtectionOff:
		content += "    protection: \"off\"\n"
	default:
		return "", fmt.Errorf("unsupported rewrite protection")
	}
	if localParakeet || !restricted {
		content += "models:\n"
	}
	if localParakeet {
		content += "  local_parakeet: true\n  parakeet_disable_itn: true\n"
	}
	if !restricted {
		content += "  allow_local_unverified: true\n"
	}
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		return "", fmt.Errorf("write managed-serve.yaml: %w", err)
	}
	return cfgPath, nil
}

func defaultCleanupModel(modelCacheDir string) string {
	cleanupModel := "qwen3-0.6b-q4-k-m"
	if modelCacheDir != "" {
		if _, err := os.Stat(filepath.Join(modelCacheDir, "qwen3-0.6b-q4-k-m")); err != nil {
			if _, err2 := os.Stat(filepath.Join(modelCacheDir, "qwen3.5-0.8b-q4-k-m")); err2 == nil {
				cleanupModel = "qwen3.5-0.8b-q4-k-m"
			}
		}
	}
	return cleanupModel
}
