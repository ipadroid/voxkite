package app

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ipadroid/voxkite/apps/desktop/audio"
	"github.com/ipadroid/voxkite/apps/desktop/platform"
	"github.com/ipadroid/voxkite/apps/desktop/preferences"
	"github.com/ipadroid/voxkite/apps/desktop/services"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
)

const (
	// DefaultWindowWidth 主窗口默认宽度。
	DefaultWindowWidth = 1200
	// DefaultWindowHeight 主窗口默认高度。
	DefaultWindowHeight = 820
	// MinWindowWidth 主窗口最小宽度。
	MinWindowWidth = 1024
	// MinWindowHeight 主窗口最小高度。
	MinWindowHeight = 720
)

// DesktopApp 封装 Wails v3 应用实例、主窗口、原生托盘与后台服务生命周期。
type DesktopApp struct {
	wailsApp *application.App
	window   *application.WebviewWindow
	tray     *application.SystemTray

	runtime     *services.RuntimeService
	audio       *services.AudioService
	speech      *services.SpeechService
	synthesis   *services.SynthesisService
	rewrite     *services.RewriteService
	dictation   *services.DictationService
	model       *services.ModelService
	preferences *services.PreferenceService
	developer   *services.DeveloperService
	onboarding  *services.OnboardingService
	batch       *services.BatchTranscriptionService
	selection   *services.SelectionTTSService
	profiles    *services.ProfileService
	learning    *services.LearningService

	quitting atomic.Bool

	// prefMgr 供关闭 OnShutdown 时停止历史定期清理定时器（首次由快照所有权决定后置空也安全）。
	prefMgr *preferences.Manager

	wakeItem       *application.MenuItem
	trayStatusItem *application.MenuItem
	trayMenu       *application.Menu
}

// batchFilesDroppedEvent 是 Go 侧过滤后转发给前端文件区的拖放入队事件（真实文件路径）。
const batchFilesDroppedEvent = "batch.files-dropped"

// fileDropTargetAttr / batchDropTargetValue 与前端 data-file-drop-target="batch-asr" 对应，
// 确保拖放到其他页面不会误投到批量队列。
const (
	fileDropTargetAttr   = "data-file-drop-target"
	batchDropTargetValue = "batch-asr"
)

// batchFileDropEvent 纯过滤：仅当投放目标为文件转写区且路径非空时返回可投递的真实路径。
func batchFileDropEvent(files []string, details *application.DropTargetDetails) ([]string, bool) {
	if details == nil || details.Attributes[fileDropTargetAttr] != batchDropTargetValue {
		return nil, false
	}
	out := make([]string, 0, len(files))
	for _, f := range files {
		if p := strings.TrimSpace(f); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// windowCloseAction 纯决策：已在退出时放行关闭；HideToTrayOnClose 时取消并隐藏到托盘；
// 否则关闭即退出 UI（不停止外部服务，托管服务去留由 shutdownStopManaged 定）。
func windowCloseAction(hideToTray bool, quitting bool) (cancelEvent bool, hideWindow bool, quitApp bool) {
	if quitting {
		return false, false, false
	}
	if hideToTray {
		return true, true, false
	}
	return false, false, true
}

// shutdownStopManaged 纯决策：仅“退出时不保留托管服务”且当前为受管服务时才请求普通停止；
// 外部服务在任意组合下绝不停止，无服务时亦不停止。
func shutdownStopManaged(keepDaemon bool, ownership services.Ownership) bool {
	if keepDaemon {
		return false
	}
	return ownership == services.OwnershipManaged
}

// resolveInitialDeviceID 在启动时解析已保存设备：不存在（拔出）时回到系统默认并标记 missing。
func resolveInitialDeviceID(saved string, devices []audio.Device) (string, bool) {
	if saved == "" {
		return "", false
	}
	for _, d := range devices {
		if d.ID == saved {
			return saved, false
		}
	}
	return "", true
}

type micTestBridgeAdapter struct {
	audio *services.AudioService
}

func (a *micTestBridgeAdapter) ListInputDevices(_ context.Context) ([]services.AudioDeviceInfo, error) {
	devices, err := a.audio.ListInputDevices()
	if err != nil {
		return nil, err
	}
	out := make([]services.AudioDeviceInfo, 0, len(devices))
	for _, d := range devices {
		out = append(out, services.AudioDeviceInfo{
			ID:        d.ID,
			Name:      d.Name,
			IsDefault: d.IsDefault,
		})
	}
	return out, nil
}

func (a *micTestBridgeAdapter) StartMicTest(_ context.Context, deviceID string) (services.MicTestSession, error) {
	if deviceID != "" {
		if err := a.audio.SelectInputDevice(deviceID); err != nil {
			return services.MicTestSession{}, err
		}
	}
	ref, err := a.audio.StartMicTest()
	if err != nil {
		return services.MicTestSession{}, err
	}
	return services.MicTestSession{
		SessionID: ref.SessionID,
		DeviceID:  deviceID,
		Active:    true,
	}, nil
}

func (a *micTestBridgeAdapter) StopMicTest(_ context.Context) error {
	return a.audio.StopMicTest()
}

type quickASRBridgeAdapter struct {
	speech *services.SpeechService
	mu     sync.Mutex
	starts map[string]time.Time
}

func newQuickASRBridgeAdapter(speech *services.SpeechService) *quickASRBridgeAdapter {
	return &quickASRBridgeAdapter{
		speech: speech,
		starts: make(map[string]time.Time),
	}
}

func (a *quickASRBridgeAdapter) StartQuickTest(_ context.Context, deviceID string) (services.TaskRef, error) {
	ref, err := a.speech.StartRealtime(services.RealtimeStartRequest{
		DeviceID: deviceID,
		Mode:     "fast",
		Purpose:  "general",
	})
	if err != nil {
		return services.TaskRef{}, err
	}
	a.mu.Lock()
	a.starts[ref.SessionID] = time.Now()
	a.mu.Unlock()
	return ref, nil
}

func (a *quickASRBridgeAdapter) StopQuickTest(_ context.Context, sessionID string) (services.QuickASRResult, error) {
	ev, err := a.speech.StopRealtime(sessionID)
	a.mu.Lock()
	startedAt, ok := a.starts[sessionID]
	delete(a.starts, sessionID)
	a.mu.Unlock()
	if err != nil {
		return services.QuickASRResult{}, err
	}
	var durMs int64
	if ok {
		durMs = time.Since(startedAt).Milliseconds()
	}
	return services.QuickASRResult{
		SessionID:  sessionID,
		Text:       ev.Text,
		DurationMs: durMs,
	}, nil
}

func (a *quickASRBridgeAdapter) CancelQuickTest(_ context.Context, sessionID string) error {
	a.mu.Lock()
	delete(a.starts, sessionID)
	a.mu.Unlock()
	return a.speech.CancelRealtime(sessionID)
}

// NewDesktopApp 构建并配置 Wails v3 桌面应用（含全量服务注册、事件总线接线、主窗口与原生托盘）。
func NewDesktopApp(assetsFS embed.FS, rt *services.RuntimeService) (*DesktopApp, error) {
	distFS, err := fs.Sub(assetsFS, "frontend/dist")
	if err != nil {
		return nil, fmt.Errorf("load embedded frontend assets: %w", err)
	}

	prefMgr, err := preferences.NewManager("")
	if err != nil {
		return nil, fmt.Errorf("init preferences manager: %w", err)
	}
	initialPrefs := prefMgr.GetPreferences()
	initialModelDir := initialPrefs.General.ModelCacheDir
	initialServicePort := initialPrefs.General.ServicePort
	initialKeepResident := initialPrefs.General.KeepModelsResident
	if rt == nil {
		rt = services.NewRuntimeService(services.RuntimeConfig{
			ModelCacheDir:      initialModelDir,
			ExternalPort:       initialServicePort,
			KeepModelsResident: initialKeepResident,
		})
	} else {
		if initialModelDir != "" {
			rt.ApplyInitialModelCacheDir(initialModelDir)
		}
		rt.ApplyInitialServicePort(initialServicePort)
		rt.ApplyInitialKeepModelsResident(initialKeepResident)
	}
	rt.ApplyInitialPerformancePreferences(
		initialPrefs.Performance.Profile,
		initialPrefs.Performance.IdleUnloadEnabled,
		initialPrefs.Performance.IdleUnloadSeconds,
	)

	prefSvc := services.NewPreferenceService(prefMgr, nil)
	rt.SetPreferenceService(prefSvc)
	// 保存性能偏好时经运行时事务真实应用（忙时回滚、常驻优先），失败可同值重试。
	prefSvc.SetPerformanceApplier(func(profile string, idleEnabled bool, idleSeconds int, keepResident bool) error {
		_, err := rt.ApplyPerformancePreferences(profile, idleEnabled, idleSeconds, keepResident)
		return err
	})
	// 运行中定期按当前期限清理过期本地历史并原子落盘（退出时在 OnShutdown 停止）。
	prefMgr.StartHistoryPruner(preferences.DefaultHistoryPruneInterval)

	audioSvc := services.NewAudioService(nil)
	speechSvc := services.NewSpeechService(rt, audioSvc)
	synthesisSvc := services.NewSynthesisService(rt, nil)
	// 启动时应用已保存的真实设备选择；已拔出设备自动回到系统默认（不报错阻断启动）。
	if devices, err := audioSvc.ListInputDevices(); err == nil {
		if id, missing := resolveInitialDeviceID(initialPrefs.Audio.InputDeviceID, devices); !missing && id != "" {
			_ = audioSvc.SelectInputDevice(id)
		}
	}
	if devices, err := synthesisSvc.ListOutputDevices(); err == nil {
		if id, missing := resolveInitialDeviceID(initialPrefs.Audio.OutputDeviceID, devices); !missing && id != "" {
			_ = synthesisSvc.SelectOutputDevice(id)
		}
	}
	rewriteSvc := services.NewRewriteService(rt)
	installer := services.NewModelInstaller(services.ModelInstallerOptions{Runtime: rt})

	d := &DesktopApp{
		runtime:     rt,
		audio:       audioSvc,
		speech:      speechSvc,
		synthesis:   synthesisSvc,
		rewrite:     rewriteSvc,
		preferences: prefSvc,
		prefMgr:     prefMgr,
	}

	platformAdapter := platform.NewPlatformAdapter()
	dictationSvc := services.NewDictationService(speechSvc, rewriteSvc, prefSvc, platformAdapter)
	modelSvc := services.NewModelService(services.ModelServiceOptions{
		Wake:          dictationSvc,
		Runtime:       rt,
		Installer:     installer,
		Preferences:   prefSvc,
		ModelCacheDir: rt.GetModelCacheDir(),
		ImportPicker: func() (string, error) {
			if d.wailsApp == nil || d.wailsApp.Dialog == nil {
				return "", fmt.Errorf("dialog unavailable")
			}
			return d.wailsApp.Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(true).
				SetTitle("选择本地模型文件、压缩包或文件夹").PromptForSingleSelection()
		},
		OpenInbox: func(path string) error {
			if d.wailsApp == nil || d.wailsApp.Browser == nil {
				return fmt.Errorf("file browser unavailable")
			}
			return d.wailsApp.Browser.OpenFile(path)
		},
		DirPicker: func() (string, error) {
			if d.wailsApp == nil || d.wailsApp.Dialog == nil {
				return "", fmt.Errorf("dialog unavailable")
			}
			return d.wailsApp.Dialog.OpenFile().
				CanChooseDirectories(true).
				CanChooseFiles(false).
				CanCreateDirectories(true).
				SetTitle("选择模型存储目录").
				PromptForSingleSelection()
		},
	})
	devSvc := services.NewDeveloperService(rt)
	devSvc.SetPreferenceService(prefSvc)
	onboardingSvc, err := services.NewOnboardingService(services.OnboardingConfig{
		Runtime:     rt,
		Installer:   installer,
		Preferences: prefSvc,
		MicBridge:   &micTestBridgeAdapter{audio: audioSvc},
		QuickASR:    newQuickASRBridgeAdapter(speechSvc),
	})
	if err != nil {
		return nil, fmt.Errorf("init onboarding service: %w", err)
	}
	profileMgr, err := preferences.NewProfileManager("")
	if err != nil {
		return nil, fmt.Errorf("init profile manager: %w", err)
	}
	profileSvc := services.NewProfileService(profileMgr, platformAdapter.Focus)
	// 语音输入会话在捕获可信目标后冻结本次应用 Profile，预览与执行共用同一逻辑。
	dictationSvc.SetProfileService(profileSvc)
	learningMgr, err := preferences.NewLearningManager("")
	if err != nil {
		return nil, fmt.Errorf("init learning manager: %w", err)
	}
	learningSvc := services.NewLearningService(learningMgr, prefMgr, platformAdapter.Focus)
	// 真实投递路径触发学习观察的唯一接线点：Coordinator 投递成功后内部交接，
	// 退出时经既有 dictation.Close → Coordinator.Close 取消观察并释放引用。
	services.ConnectDictationLearning(dictationSvc, learningSvc)
	batchSvc := services.NewBatchTranscriptionService(speechSvc, services.BatchServiceOptions{})
	selectionSvc := services.NewSelectionTTSService(synthesisSvc, services.SelectionTTSOptions{})

	d.dictation = dictationSvc
	d.model = modelSvc
	d.developer = devSvc
	d.onboarding = onboardingSvc
	d.batch = batchSvc
	d.selection = selectionSvc
	d.profiles = profileSvc
	d.learning = learningSvc

	d.wailsApp = application.New(application.Options{
		Name:        "Voxkite Desktop",
		Description: "本地 AI 语音工作台与共享推理服务",
		Services: []application.Service{
			application.NewService(rt),
			application.NewService(audioSvc),
			application.NewService(speechSvc),
			application.NewService(synthesisSvc),
			application.NewService(rewriteSvc),
			application.NewService(dictationSvc),
			application.NewService(modelSvc),
			application.NewService(prefSvc),
			application.NewService(devSvc),
			application.NewService(onboardingSvc),
			application.NewService(batchSvc),
			application.NewService(selectionSvc),
			application.NewService(profileSvc),
			application.NewService(learningSvc),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(distFS),
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		ShouldQuit: func() bool {
			d.quitting.Store(true)
			return true
		},
		OnShutdown: func() {
			// 停止全局热键监听、取消活跃录音/播放/批量转写会话；退出 UI 与停止服务分离，绝不误杀外部服务。
			// 托管服务仅在 KeepDaemonOnExit=false 且当前为受管时普通停止（遵守 D07 拒忙保护）。
			_ = d.dictation.Close()
			_ = d.batch.CancelAll()
			_ = d.selection.StopSpeaking()
			_ = d.speech.CancelRealtime("")
			_ = d.audio.StopMicTest()
			_ = d.synthesis.StopPlayback()
			if d.prefMgr != nil {
				d.prefMgr.StopHistoryPruner()
			}
			keepDaemon := true
			if d.prefMgr != nil {
				keepDaemon = d.prefMgr.GetPreferences().General.KeepDaemonOnExit
			}
			d.runtime.ShutdownUI(shutdownStopManaged(keepDaemon, d.runtime.Ownership()))
		},
	})

	d.window = d.wailsApp.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:           "main",
		Title:          "Voxkite Desktop",
		Width:          DefaultWindowWidth,
		Height:         DefaultWindowHeight,
		MinWidth:       MinWindowWidth,
		MinHeight:      MinWindowHeight,
		URL:            "/",
		EnableFileDrop: true,
		Mac: application.MacWindow{
			TitleBar: application.MacTitleBarHiddenInset,
		},
	})

	// Wails v3 本地文件拖放：仅文件转写区（data-file-drop-target=batch-asr）转发真实路径，
	// 前端与「添加音视频」共用同一冻结设置入队入口；其他页面投放不转发。
	// Wails 3.1 的 handleDragAndDropMessage 只通知 eventListeners，不能用 RegisterHook。
	d.window.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		ctx := e.Context()
		if paths, ok := batchFileDropEvent(ctx.DroppedFiles(), ctx.DropTargetDetails()); ok {
			d.wailsApp.Event.Emit(batchFilesDroppedEvent, paths)
		}
	})

	// 关闭主窗口按 HideToTrayOnClose：开启时隐藏到系统托盘（任务与后台服务不丢失），
	// 关闭时直接退出 UI（退出策略 KeepDaemonOnExit 在 OnShutdown 按所有权决定托管服务去留）。
	d.window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		hideToTray := true
		if d.prefMgr != nil {
			hideToTray = d.prefMgr.GetPreferences().General.HideToTrayOnClose
		}
		cancelEvent, hideWindow, quitApp := windowCloseAction(hideToTray, d.quitting.Load())
		if cancelEvent {
			e.Cancel()
		}
		if hideWindow {
			d.window.Hide()
			return
		}
		if quitApp {
			d.quitting.Store(true)
			d.wailsApp.Quit()
		}
	})

	d.setupTray()

	// 将全部后台状态与流式事件推送至 Wails 事件总线并同步更新托盘状态标签；
	// 首次连接成功时在后台自动加载用户配置的默认模型（仅触发一次）。
	var autoLoadOnce sync.Once
	rt.SetStatusCallback(func(snap services.RuntimeSnapshot) {
		d.wailsApp.Event.Emit(services.EventRuntimeStatus, snap)
		d.updateTrayStatus(snap)
		if snap.ConnState == services.ConnConnected {
			autoLoadOnce.Do(func() {
				go modelSvc.AutoLoadConfiguredModels(context.Background())
			})
		}
	})
	audioSvc.SetLevelCallback(func(ev services.AudioLevelEvent) {
		d.wailsApp.Event.Emit(services.EventAudioLevel, ev)
	})
	speechSvc.SetCallbacks(
		func(ev services.AudioLevelEvent) {
			dictationSvc.HandleAudioLevel(ev)
			d.wailsApp.Event.Emit(services.EventAudioLevel, ev)
		},
		func(eventName string, payload services.ASRTextEvent) {
			dictationSvc.HandleASREvent(payload)
			d.wailsApp.Event.Emit(eventName, payload)
		},
		func(eventName string, payload services.TaskProgressEvent) {
			d.wailsApp.Event.Emit(eventName, payload)
		},
	)
	synthesisSvc.SetProgressCallback(func(ev services.TTSProgressEvent) {
		d.wailsApp.Event.Emit(services.EventTTSProgress, ev)
	})
	modelSvc.SetProgressCallback(func(ev services.ModelProgressEvent) {
		d.wailsApp.Event.Emit(services.EventModelProgress, ev)
	})
	dictationSvc.SetEmitFunc(func(eventName string, payload any) {
		if status, ok := payload.(services.WakeStatus); ok && !d.quitting.Load() {
			application.InvokeAsync(func() {
				if d.quitting.Load() {
					return
				}
				label := "唤醒词：已关闭"
				if status.Enabled {
					label = "关闭唤醒词（准备中）"
					switch status.Phase {
					case "listening":
						label = "关闭唤醒词（正在监听）"
					case "paused":
						label = "关闭唤醒词（暂停中）"
					case "error":
						label = "关闭唤醒词（异常）"
					}
				}
				d.wakeItem.SetLabel(label).SetEnabled(status.Enabled)
				d.trayMenu.Update()
			})
		}
		d.wailsApp.Event.Emit(eventName, payload)
	})
	batchSvc.SetEmitFunc(func(eventName string, payload any) {
		d.wailsApp.Event.Emit(eventName, payload)
	})
	selectionSvc.SetEmitFunc(func(eventName string, payload any) {
		d.wailsApp.Event.Emit(eventName, payload)
	})
	learningSvc.SetEmitFunc(func(eventName string, payload any) {
		d.wailsApp.Event.Emit(eventName, payload)
	})

	return d, nil
}

// Rendered from brand/voxkite_monochrome.svg without its background.
//
//go:embed tray.png
var trayIcon []byte

func (d *DesktopApp) setupTray() {
	d.tray = d.wailsApp.SystemTray.New()
	d.tray.SetTemplateIcon(trayIcon)
	d.tray.SetTooltip("Voxkite Desktop")

	menu := d.wailsApp.NewMenu()
	d.trayStatusItem = menu.Add("AI 服务：检测中...")
	d.trayStatusItem.SetEnabled(false)
	d.wakeItem = menu.Add("唤醒词：已关闭").SetEnabled(false).OnClick(func(_ *application.Context) {
		go d.dictation.SetWakeEnabled(false)
	})
	menu.AddSeparator()

	menu.Add("打开主窗口").OnClick(func(ctx *application.Context) {
		d.ShowMainWindow()
	})
	menu.Add("快速语音输入").OnClick(func(ctx *application.Context) {
		d.ShowMainWindow()
		d.wailsApp.Event.Emit("desktop.navigate", "/dictation")
	})
	// 非激活划词入口：刻意不调用 ShowMainWindow，避免主窗口抢前台后选区归属 Voxkite 自身被安全拒绝。
	// 菜单回调只启动 goroutine 不阻塞事件线程；服务先捕获选区、后在本回调闭包内解析默认音色，
	// 解析失败经服务错误快照可见呈现（不再吞错后捕获到错误应用的选区）。
	menu.Add("朗读选中文本").OnClick(func(ctx *application.Context) {
		go func() {
			_, _ = services.SpeakSelectionWithVoiceResolver(d.selection, services.SelectionTTSRequest{}, func() (string, string, error) {
				prefs, err := d.preferences.GetPreferences()
				if err != nil {
					return "", "", err
				}
				voicesRes, err := d.synthesis.ListVoices(prefs.Audio.TTSModel)
				if err != nil {
					return "", "", &services.ServiceError{Code: "MODEL_NOT_FOUND", Message: "无法确定默认朗读音色：" + err.Error(), Retryable: true}
				}
				req := traySelectionTTSRequest(voicesRes)
				if req.Voice == "" {
					return "", "", &services.ServiceError{Code: "MODEL_NOT_FOUND", Message: "未安装本地语音合成模型，无法朗读选中文本"}
				}
				return req.Model, req.Voice, nil
			})
		}()
	})
	menu.Add("设置").OnClick(func(ctx *application.Context) {
		d.ShowMainWindow()
		d.wailsApp.Event.Emit("desktop.navigate", "/settings")
	})
	menu.Add("服务管理").OnClick(func(ctx *application.Context) {
		d.ShowMainWindow()
		d.wailsApp.Event.Emit("desktop.open-service-dialog", true)
	})
	menu.AddSeparator()
	menu.Add("退出 Voxkite Desktop").OnClick(func(ctx *application.Context) {
		d.QuitUI()
	})

	d.trayMenu = menu
	d.tray.SetMenu(menu)
	d.tray.OnClick(func() {
		d.ShowMainWindow()
	})
}

func (d *DesktopApp) updateTrayStatus(snap services.RuntimeSnapshot) {
	if d.trayStatusItem == nil || d.trayMenu == nil {
		return
	}
	label := "AI 服务：未连接"
	switch snap.ConnState {
	case services.ConnConnected:
		if snap.Ownership == services.OwnershipExternal {
			label = "AI 服务：运行中（外部独立服务）"
		} else {
			label = "AI 服务：运行中（Desktop 托管）"
		}
	case services.ConnConnecting, services.ConnReconnecting:
		label = "AI 服务：连接中..."
	case services.ConnError:
		label = "AI 服务：异常"
	}
	d.trayStatusItem.SetLabel(label)
	d.trayMenu.Update()
}

// traySelectionTTSRequest 为托盘非激活朗读入口组装默认请求：优先中文音色（镜像前端默认策略），
// 无可用音色时返回空请求，由合成服务以明确错误拒绝（不伪造默认音色）。
func traySelectionTTSRequest(res services.TTSVoicesResult) services.SelectionTTSRequest {
	if !res.Installed || len(res.Voices) == 0 {
		return services.SelectionTTSRequest{}
	}
	picked := res.Voices[0]
	for _, v := range res.Voices {
		if v.Language == "zh" {
			picked = v
			break
		}
	}
	return services.SelectionTTSRequest{Model: picked.ModelID, Voice: picked.ID}
}

// ShowMainWindow 显示并聚焦主窗口。
func (d *DesktopApp) ShowMainWindow() {
	if d.window != nil {
		d.window.Show()
		d.window.Focus()
	}
}

// QuitUI 退出桌面 UI（不停止外部独立 Daemon）。
func (d *DesktopApp) QuitUI() {
	d.quitting.Store(true)
	d.wailsApp.Quit()
}

// Run 启动后台服务发现/受管连接、健康监测与全局热键监听，并运行 Wails 事件循环。
func (d *DesktopApp) Run(ctx context.Context) error {
	services.RestoreLocalWake(d.dictation, d.synthesis)
	go func() {
		_, _ = d.runtime.ConnectOrStart(false)
		d.runtime.StartMonitor(ctx)
	}()
	go func() {
		_ = d.dictation.StartHotkeyListener()
	}()
	return d.wailsApp.Run()
}
