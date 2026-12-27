# Voxkite Desktop V2 — 基线核查与冻结契约 (`baseline-and-contract.md`)

**版本：** D00-frozen · 2026-12-13  
**基线分支：** `t3/d00-core-contract-wails-validation`  
**适用范围：** Voxkite Desktop V2 (`D01`–`D14`)

---

## 1. Voxkite Core 现状与契约对照表

### 1.1 HTTP / WebSocket 路由与鉴权范围

服务端由 `voxkite/server/httpapi/service.go` (`ServiceHandler`) 统一挂载，所有路由受 `HostAllowlist` 与 `OriginPolicy` 保护；凭证来自 `--token-file`（默认 `$UserConfigDir/voxkite/credentials.json`，权限 `0600`），包含两个独立的 32-byte `base64.RawURLEncoding` 令牌：`inference` 与 `admin`。

> **关键发现**：`cmd/voxkite/serve_auth.go` 中，`inference` 令牌仅授予 `ScopeInference`，`admin` 令牌仅授予 `ScopeAdmin`（两者互斥，互不包含）。因此 Desktop `RuntimeClient` **必须同时持有并按接口 scope 分别发送对应令牌**。

| 路由 | 方法 | 鉴权 Scope | 源码位置 | 说明与桌面端映射 |
|---|---|---|---|---|
| `/healthz`, `/readyz` | `GET` | 无（仅 Origin） | `server/httpapi/health.go` | 存活与就绪探针，用于受管 Daemon 启动握手 |
| `/metrics` | `GET` | `ScopeAdmin` | `server/httpapi/health.go` | Prometheus 文本指标（含 Worker 镜像） |
| `/v1/audio/transcriptions` | `POST` | `ScopeInference` | `server/httpapi/transcriptions.go` | 流式 multipart WAV(RIFF PCM16) 转写；**`model` 等控制字段必须位于 `file` 之前**；`response_format` 支持 `json`/`text`/`voxkite_verbose` |
| `/openai/v1/audio/transcriptions` | `POST` | `ScopeInference` | `server/httpapi/transcriptions_compat.go` | OpenAI 兼容转写端点（`stream=true` 返回 400） |
| `/v1/audio/speech` | `POST` | `ScopeInference` | `server/httpapi/speech.go` | 文本转语音，默认仅返回缓冲完整的 `wav`；长文本需按句段调用或通过 Worker `AudioStream` |
| `/openai/v1/audio/speech` | `POST` | `ScopeInference` | `server/httpapi/speech.go` | 支持 `response_format` 为 `wav` 或 `pcm` (24kHz) |
| `/v1/realtime/tickets` | `POST` | `ScopeInference` | `server/ws/ticket_http.go` | 签发一次性 WebSocket 握手 ticket |
| `/v1/realtime` | `GET` (WS) | `ScopeInference` | `server/ws/handler.go` | 实时 PCM16 16kHz mono 流式识别（`session.create` / `session.finish` / `session.cancel`） |
| `/v1/models` | `GET` | `ScopeInference` | `server/httpapi/models_read.go` | 返回 Catalog 摘要列表（`id`, `version`, `provider`, `task`, `verification`, `capabilities: []string`） |
| `/openai/v1/models`, `/openai/v1/models/{id}` | `GET` | `ScopeInference` | `server/httpapi/models_compat.go` | OpenAI 兼容可调用模型列表 |
| `/v1/models/{id}/status` | `GET` | `ScopeAdmin` | `server/httpapi/models_read.go` | 查询模型驻留状态（`state`, `ref_count`, `loaded_at`, `last_used`, `error_code`） |
| `/v1/models/{id}/download` | `POST` | `ScopeAdmin` | `server/httpapi/admin.go` | 异步下载并校验模型，返回 `operation_id` |
| `/v1/models/{id}/load`, `/unload` | `POST` | `ScopeAdmin` | `server/httpapi/admin.go` | 异步加载/卸载模型，返回 `operation_id` |
| `/v1/operations/{id}` | `GET` | `ScopeAdmin` | `server/httpapi/admin.go` | 轮询异步模型操作状态（`pending`/`running`/`completed`/`failed`） |
| `/v1/text/normalize` | `POST` | `ScopeInference` | `server/httpapi/text.go` | 确定性文本规范化（Raw/Fast，零 LLM 调用） |
| `/v1/text/rewrite` | `POST` | `ScopeInference` | `server/httpapi/rewrite.go` | 智能文本处理，仅接受 `mode=smart` 或 `rewrite` |
| `/v1/embedding/encode` | `POST` | `ScopeInference` | `server/httpapi/embedding.go` | 原生向量编码（强制校验 `profile`：`raw-v1` / `retrieval-query-v1` / `retrieval-document-v1`） |
| `/openai/v1/embeddings` | `POST` | `ScopeInference` | `server/httpapi/embedding.go` | OpenAI 兼容向量接口（固定 `raw-v1`） |
| `/v1/system/resources` | `GET` | `ScopeAdmin` | `server/httpapi/resources.go` | 返回 `audio_budget` 与指标快照 |

### 1.2 外部客户端开关与 Desktop 内部管理链路（设计文档 §3.2 确认）

- **现状核查**：`voxkite serve` 当前仅提供单一 TCP HTTP/WS 监听器（`cmd/voxkite/serve.go`），无独立 Unix domain socket / Named Pipe 管理通道，也无内置“禁用外部客户端”配置项。
- **最小兼容方案（不改 Core 协议）**：
  1. 受管 `voxkite serve` 始终仅绑定 loopback（`127.0.0.1`），非 loopback 强依赖 TLS 证书。
  2. 当用户在 UI **关闭**「允许外部客户端接入」时：Desktop 启动受管 Daemon 使用 `--port 0`（随机空闲端口，或探测空闲端口）及应用私有受保护 `--token-file`（存放于桌面私有数据目录，权限 `0600`，不写入默认 `credentials.json`），且在 UI 明确展示「仅本机桌面应用内部连接，外部开发端口未开放」。
  3. 当用户在 UI **开启**「允许外部客户端接入」时：使用配置固定端口（默认配置端口）与标准 `$UserConfigDir/voxkite/credentials.json`，在开发者中心展示地址与脱敏 Token。

### 1.3 音频采集与播放 (`internal/microphone`)

- **现状核查**：`voxkite/internal/microphone/capture_native.go` 基于 `github.com/gen2brain/malgo v0.11.28` 实现了 **Capture 端**（`ListDevices()`、`Open(deviceID)`），**尚未实现 Playback 端**。
- **采样率重采样确认**：`captureConfig()` 设置 `cfg.SampleRate = 16000`、`cfg.Capture.Format = malgo.FormatS16`、`cfg.Capture.Channels = 1`；miniaudio 在初始化阶段会自动对 44.1kHz / 48kHz 物理设备进行内部重采样与声道转换，第 114 行校验的是逻辑设备协商后的输出格式，**不要求物理麦克风硬件原生支持 16kHz**。
- **D03 / D04 方案**：
  - D03（`apps/desktop/audio`）直接复用 `internal/microphone` 进行设备枚举、44.1/48kHz 自动重采样采集及有界环形缓冲限频电平计算。
  - D04（`apps/desktop/audio/playback`）在 `apps/desktop` 内基于 `malgo.Playback` 实现有界缓冲音频播放与独立停止控制，不修改 Core `internal/microphone`。

### 1.4 转写、TTS、文本处理、词典与 Embedding 能力边界

- **文件转写**：`POST /v1/audio/transcriptions` 仅支持 **WAV (RIFF, PCM16)** 流式解析；P0 仅承诺 `.wav` 文件（MP3/M4A/MP4 解码属 D12）。
- **TTS 音色与流式**：`providers/sherpa/tts_capabilities.go` 定义了 `kokoro-int8-multi-lang-v1_1` 的 103 个 `speech.Voice`，但 HTTP `GET /v1/models` 仅返回 `"voices:103"` 字符串摘要；D04 可通过读取已安装模型目录 `voices.bin`/静态映射表或后续主控评估暴露音色元数据；HTTP `/v1/audio/speech` 为整段缓冲返回 WAV，D04 通过短句分段调用 + `malgo.Playback` 有界队列实现边合成边播。
- **文本处理**：`Raw`/`Fast` 零 LLM 调用（仅 `internal/transcript` 确定性规范化与词典替换，对应 `/v1/text/normalize`）；`Smart`/`Rewrite` 仅用户显式选择后在最终阶段调用 `/v1/text/rewrite`。
- **个人词典**：`internal/transcript/vocabulary.go` 提供纯内存引擎（上限 `MaxVocabularyEntries = 10000`，单条上限 `MaxTermLength = 64` runes），Core 无持久化 CRUD/导入端点；D09 在 `apps/desktop/preferences` 实现本地持久化与手动 CRUD，并同步生成/热更新 `Normalizer` 规则。
- **Embedding**：`internal/embedding/core.go` 通过 `SpaceID(id, dimensions, profile)` 计算不可混用的向量空间标识；D08 直接调用 `/v1/embedding/encode`，不同 `VectorSpaceID` 禁止在 Playground 中计算相似度。

### 1.5 模型目录 (`voxkite/models/catalog.json`) 12 个条目许可与准入矩阵

| 模型 ID | 任务 | 量化 | Verification | 许可证 | 商用 (`commercial_use`) | 分发策略 (`redistribution`) | Desktop V2 准入策略 |
|---|---|---|---|---|---|---|---|
| `silero-vad` | vad | fp32 | `verified` | MIT | `allowed` | `restricted` | **首启/默认推荐（必选 VAD）** |
| `sensevoice-int8` | asr | int8 | `verified` | FunASR Model Open Source License Agreement v1.1 | `unknown` | `restricted` | **本地开发/用户确认许可后下载**（商用分发前待法务审批） |
| `kokoro-int8-multi-lang-v1_1` | tts | int8 | `verified` | Apache-2.0 | `allowed` | `restricted` | **合法默认推荐（TTS）** |
| `qwen3-0.6b-q4-k-m` | llm | Q4_K_M | `verified` | Apache-2.0 | `allowed` | `restricted` | **合法默认推荐（Rewrite）** |
| `qwen2.5-0.5b-instruct-q4-k-m` | llm | Q4_K_M | `verified` | Apache-2.0 | `allowed` | `restricted` | **已批准可选（Rewrite）** |
| `qwen3-0.6b-q8_0` | llm | Q8_0 | `verified` | Apache-2.0 | `allowed` | `restricted` | **已批准高级可选（Rewrite）** |
| `qwen3.5-0.8b-q4-k-m` | llm | Q4_K_M | `unverified` | 空 | `unknown` | `unknown` | 仅高级模式展示/待审批，**禁止默认推荐** |
| `qwen3-embedding-0.6b-q8_0` | embedding | Q8_0 | `unverified` | 空 | `unknown` | `unknown` | 待审批，**禁止默认推荐** |
| `qwen3-embedding-0.6b-q4_k_m` | embedding | Q4_K_M | `unverified` | 空 | `unknown` | `unknown` | 待审批，**禁止默认推荐** |
| `embeddinggemma-300m-q8_0` | embedding | Q8_0 | `unverified` | 空 | `unknown` | `unknown` | 待审批，**禁止默认推荐** |
| `parakeet-tdt-0.6b-v3-int8` | asr | int8 | `unverified` | `unknown` | `unknown` | `unknown` | 待审批，**禁止默认推荐** |
| `zipformer-streaming-zh-en` | asr | fp32 | `unverified` | `unknown` | `unknown` | `unknown` | 待审批，**禁止默认推荐** |

### 1.6 `todo.md` 历史遗留项核查结论

- `S11-03`（Web 录音）：Desktop 使用 `malgo`，不走 WebView `getUserMedia`，**不阻塞 P0**。
- `S04-N1R`（Worker 极端高并发 REST 过载偶发超时）：主仓复跑通过，不影响桌面单机常规并发，**不阻塞 P0**。
- `E03` / `E03-05B` / `S12-01`：Darwin 进程组清退（`E03-03`）已通过；Windows 双进程锁与 Job Object 在 macOS 基线阶段**不阻塞 macOS P0**，归入 D10 跨平台矩阵。
- `E11` / `E12`：人工评测集与 A/B 基准按设计文档 §1.2 不作为桌面前置条件，**不阻塞 P0**。

---

## 2. 工具链与依赖版本锁定

### 2.1 Go 与 Wails v3 边界架构

- **Go 工具链**：`go1.27.4` (`darwin/amd64`)
- **Wails 框架**：`github.com/wailsapp/wails/v3 v3.1.0`（许可证：MIT）
- **关键构建隔离决策**：实测 `CGO_ENABLED=0` 构建 Wails v3.1.0 会触发 `buildguard` 报错（`requires_CGO_ENABLED_1_or_build_tag_purego`），而根 `Makefile` 的 `make check` 要求 `voxkite/` 模块通过 `CGO_ENABLED=0 go build ./...`。因此 **`voxkite/apps/desktop/` 必须拥有独立的 `go.mod`**（通过 `replace github.com/ipadroid/voxkite => ../..` 复用 Core 类型与 `pkg/client`），UI 主进程严禁 import `providers/sherpa` 或 `providers/llamacpp` 等含推理 CGO 的包。

### 2.2 前端依赖锁定清单 (`voxkite/apps/desktop/frontend/package.json`)

| 包名 | 锁定版本 | 许可证 | 用途 |
|---|---|---|---|
| `vue` | `3.5.47` | MIT | 前端响应式框架 |
| `typescript` | `7.0.2` | Apache-2.0 | 类型系统 |
| `vite` | `8.4.2` | MIT | 构建与开发服务器 |
| `tailwindcss` | `4.3.5` | MIT | 原子化样式与 V2 tokens |
| `shadcn-vue` | `2.9.0` | MIT | 无障碍 UI 基础组件 |
| `pinia` | `4.1.0` | MIT | 前端状态存储 |
| `vue-i18n` | `11.4.29` | MIT | 中英文国际化 |
| `lucide-vue-next` | `1.0.0` | ISC | 线性图标库 |
| `vitest` | `5.1.2` | MIT | 前端单元测试 |

---

## 3. macOS 原生能力实测与打包规范

### 3.1 原生能力 Spike 结论（实机 `darwin/amd64`）

1. **全局热键（Toggle + PTT 按下/释放）**：使用 `CGEventTapCreate(kCGHIDEventTap, kCGHeadInsertEventTap, kCGEventTapOptionListenOnly, ...)` 监听 `kCGEventKeyDown` / `kCGEventKeyUp` / `kCGEventFlagsChanged`，运行于独立 OS 锁定线程的 `CFRunLoop`。依赖 **Input Monitoring**（`CGPreflightListenEventAccess()`）与 **Accessibility**（`AXIsProcessTrusted()`）。本机实测创建与事件循环运行成功（`CGEventTap.created=1`）。
2. **非抢焦点悬浮窗（HUD）**：Wails `v3.1.0` 原生支持 `MacWindow{WindowClass: MacWindowClassPanel, PanelPreferences: MacPanelPreferences{FloatingPanel: true, NonActivating: true, BecomesKeyOnlyIfNeeded: true}, CollectionBehavior: MacWindowCollectionBehaviorCanJoinAllSpaces | MacWindowCollectionBehaviorFullScreenAuxiliary}`。实测 `NSPanel` + `NSWindowStyleMaskNonactivatingPanel` 显示前后 `NSWorkspace.frontmostApplication` 保持为 `10338 (com.t3tools.t3code)`，**零焦点抢占**。
3. **目标识别与安全投递**：通过 `NSWorkspace.frontmostApplication` 获取 PID/BundleID，通过 `AXUIElementCreateApplication(pid)` 读取 `kAXFocusedUIElementAttribute` 的 `kAXRoleAttribute` 与 `kAXSubroleAttribute` 检测 `AXSecureTextField`（密码框）。实测当目标应用（如 Electron/Chromium 未开启辅助树）返回 `kAXErrorNoValue (-25212)` 时，按安全策略判定为「焦点不可验证」，禁止自动投递，保留文本由用户复制。
4. **条件剪贴板恢复**：基于 `NSPasteboard.generalPasteboard.changeCount` 实测写入与校验恢复成功（`changeBefore=1088 -> afterWrite=1089 -> afterRestore=1090`, `restoredOK=1`）。仅在恢复前 `changeCount` 仍等于写入后版本时才恢复原剪贴板。

### 3.2 macOS `.app` 打包与 RPATH 规范

- 直接 `go build -tags native` 产出的 `voxkite` 与 `voxkite-worker` 会携带指向 Go module cache 的绝对 `LC_RPATH`（`check-native-bundle.sh` 报错 `FAIL binary.rpath`）。
- 打包脚本必须执行：
  1. 将 `libsherpa-onnx-c-api.dylib`、`libsherpa-onnx-cxx-api.dylib`、`libonnxruntime.dylib` 放入 `Voxkite.app/Contents/Frameworks/`；
  2. 对 `voxkite` 与 `voxkite-worker` 执行 `install_name_tool -delete_rpath <abs_path>` 并 `-add_rpath @executable_path/../Frameworks`；
  3. 保证 UI 二进制 `Voxkite` 仅链接系统 Framework（无任何 sherpa/llama 动态库依赖）。
- 经此处理后，最小 `.app` 通过 `check-native-bundle.sh` 全部检查，且重定位到新目录并在清空环境变量（`env -i`）下成功完成 `/healthz`、`/readyz`、`/v1/models`、`silero-vad` + `sensevoice-int8` 加载与真实转写。

---

## 4. 冻结契约：Desktop Go 应用服务与事件

### 4.1 九个应用级服务接口（`apps/desktop/services`）

所有长耗时/异步方法返回 `TaskRef{TaskID, SessionID}`，并支持显式 `Cancel`；所有错误统一映射为 `ServiceError{Code, Message, Retryable, Detail}`（不含 Token/PCM/用户文本）。

1. **`RuntimeService`**：`Connect()`, `Snapshot()`, `Capabilities()`, `StartManaged(externalAccess bool)`, `StopManaged()`, `RestartManaged()`, `ReleaseIdleModels()`
2. **`AudioService`**：`ListInputDevices()`, `ListOutputDevices()`, `SelectInputDevice(id)`, `SelectOutputDevice(id)`, `StartMicTest()`, `StopMicTest()`, `GetPermissionStatus()`
3. **`SpeechService`**：`StartRealtime(req)`, `StopRealtime(sessionID)`, `CancelRealtime(sessionID)`, `TranscribeFile(req)`, `CancelFileTask(taskID)`, `ExportText(path, content)`
4. **`SynthesisService`**：`ListVoices(modelID)`, `SynthesizeAndPlay(req)`, `StopPlayback()`, `ExportWAV(req, outPath)`
5. **`RewriteService`**：`ProcessText(req)`（`Mode`: `raw`/`fast`/`smart`/`rewrite`，默认 `fast`；返回 `RawText`, `NormalizedText`, `SelectedText`, `ActualMode`, `FallbackReason`, `Warnings`）
6. **`DictationService`**：`GetState()`, `UpdateHotkey(cfg)`, `StartManual()`, `StopManual()`, `Cancel()`, `CopyLastResult()`
7. **`ModelService`**：`ListCatalog(advanced bool)`, `GetModelDetail(id)`, `GetModelStatus(id)`, `InstallModel(id, acceptedLicense bool)`, `CancelInstall(opID)`, `LoadModel(id)`, `UnloadModel(id)`, `DeleteModel(id)`
8. **`PreferenceService`**：`GetPreferences()`, `SavePreferences(prefs)`, `ListTerms()`, `UpsertTerm(term)`, `DeleteTerm(id)`, `ToggleTerm(id, enabled)`, `GetHistoryConfig()`, `SetHistoryEnabled(bool)`, `SearchHistory(q)`, `DeleteHistoryItem(id)`, `ClearHistory()`, `OpenSystemPermissionSettings(kind)`
9. **`DeveloperService`**：`GetEndpointInfo()`, `SetExternalAccess(enabled)`, `RotateTokens()`, `CopyToken(scope)`, `EncodeEmbedding(req)`, `ComputeCosineSimilarity(a, b, spaceA, spaceB)`, `ExportRedactedDiagnostics(outPath)`

### 4.2 统一事件契约与断线重连快照策略

Wails 事件总线上统一使用以下逻辑事件名（前端通过 `composables/useRuntimeEvents.ts` 订阅）：

| 事件名 | 载荷摘要 | 限频/重连策略 |
|---|---|---|
| `runtime.status` | `epoch`, `connState`, `ownership`, `resources`, `capabilities` | 关键状态变更立即推送；重连时校验 `epoch`，不一致则全量拉取 `RuntimeService.Snapshot()` |
| `task.updated` / `task.failed` | `taskID`, `kind`, `stage`, `progress`, `terminal`, `error` | 终态不可丢弃 |
| `audio.level` | `sessionID`, `rms`, `peak`, `bars[]` (降采样) | 节流 ≤ 30fps，不传原始 PCM |
| `asr.partial` / `asr.final` / `asr.completed` | `sessionID`, `generation`, `revision`, `segmentID`, `text` | 校验 `(sessionID, generation)` 丢弃迟到回调 |
| `tts.progress` | `taskID`, `synthState`, `playState`, `chunkIndex`, `totalChunks`, `error` | 终态与错误不可丢弃 |
| `model.progress` | `operationID`, `modelID`, `stage`, `bytesDone`, `bytesTotal`, `error` | 下载未知总大小时 `bytesTotal = -1`（前端显示不定进度） |
| `dictation.state` | `sessionID`, `generation`, `state`, `target`, `deliveryResult`, `error` | 单 Coordinator 串行发出 |

### 4.3 Platform Adapter 接口契约 (`apps/desktop/platform`)

- `HotkeyProvider`：`Register(cfg) error`, `Events() <-chan HotkeyEvent`, `Unregister() error`, `Close() error`
- `FocusInspector`：`CaptureTarget() (TargetInfo, error)`, `VerifyTarget(expected TargetInfo) (TargetVerifyResult, error)`（含 `IsSecureField` 检测）
- `TextDeliverer`：`Deliver(target TargetInfo, text string, strategy DeliveryStrategy) DeliveryResult`（包含原生插入与 `changeCount` 条件剪贴板粘贴回退）
- `HudWindow`：`Show(state HudViewState)`, `Hide()`, `SetNonActivating()`
- `PermissionChecker`：`CheckMicrophone()`, `CheckAccessibility()`, `CheckInputMonitoring()`, `OpenSettings(kind)`
- `SecretStore`：`GetToken(key)`, `SetToken(key, val)`, `DeleteToken(key)`（macOS Keychain / Windows DPAPI）

### 4.4 权限与词典/历史存储边界

- 配置文件与本地词典/历史统一存放于 `os.UserConfigDir()/VoxkiteDesktop/`（权限 `0700` / 文件 `0600`）。
- 历史记录默认关闭（`history.enabled = false`），绝不保存原始音频或剪贴板备份。
- Token 不落盘至普通 JSON 配置或前端 `localStorage`，受管私有凭据文件权限 `0600` 或存系统 Keychain。

### 4.5 性能基准初始口径与 D10 验收规模

- **基线硬件**：macOS Intel x86_64 + `silero-vad` + `sensevoice-int8`（Fast 模式）。
- **初始预算**：热键响应 P95 ≤ 50ms；HUD 显示 P95 ≤ 100ms；麦克风热启动就绪 P95 ≤ 150ms；停止后 Fast 文本就绪 P95 ≤ 1000ms（短语音 ≤ 5s）；文本投递 P95 ≤ 200ms；0 孤儿进程、0 重复/错误目标投递。
- **D10 验收规模**：≥ 30 次连续真实听写样本（覆盖 PTT、Toggle、Esc 取消、目标切换、密码框拦截），30 分钟混合负载稳定性检查（ASR + TTS + Rewrite + Embedding），覆盖至少 4 类真实目标应用（编辑器、终端、浏览器、系统文本编辑器）。

### 4.6 共享文件 Owner 矩阵与并行契约

| 共享模块 | 唯一 Owner | 约束 |
|---|---|---|
| `apps/desktop/go.mod`, `main.go`, `app/`, `services/runtime*` | D01 | 骨架合并后冻结公共接口，后续变更需最小 PR/协调 |
| `apps/desktop/frontend/src/styles/`, `components/AppShell*`, `router/` | D01 | 严格遵守 V2 tokens 与 8 个一级路由 |
| `apps/desktop/audio/` | D03 (Capture) / D04 (Playback) | 互不覆盖；D02/D06 仅调用接口 |
| `apps/desktop/preferences/` | D09 | D02/D06 仅调用公共权限/偏好/词典接口 |
| `apps/desktop/dictation/`, `platform/` | D06 | 单 Coordinator 所有权 |
| `voxkite/` Core 包（`pkg/`, `internal/`, `server/`） | 主控 | Desktop Agent 严禁擅自修改 |

### macOS 桌面本地唤醒模型（D06 / D07）

- 桌面目录增加 `kws-zipformer-zh-en-int8`，版本 `2025-12-20`，`task` 与 `abilityGroup` 都为 `kws`。只在桌面汇总，独立于首次使用向导、ASR 选择和 HTTP 服务端目录。使用已配置的模型根目录，原有文件原地识别。
- `ModelViewItem` 和详情可带 `wakePhase`、`wakeReason`、`wakeEnabled` 和 `integrity`。前两项沿用语音控制的阶段和原因，启用与实际运行分开。完整性为 `valid`、`missing`、`damaged`，由已固定的发布文件清单和 SHA-256 决定。详情每次重新校验，包含清单、摘要、文件体积和归档体积。许可与分发资格独立于文件完整性。模型管理事件不传递用户短语。
- 两个页面共享安装任务。沿用 `model.progress` 和 `dictation.wake`，取消按操作 ID 匹配。处于监听中时，在桌面运行快照中以 READY、引用 1 展示，不接受通用加载、卸载和自启，暂停后移出已加载列表。已经开启唤醒或正在安装时不能删除或切换模型目录。外部服务连接下禁止对该模型进行安装、修复或删除。

#### D07 模型详情的来源和下载地址

桌面 ModelDetail 可选 downloadUrl（当前受管目录 archive.url）、downloadCompanions（relativePath、url）。sourceUrl 保留原始上游来源。相同地址只显示一次，优先标为下载地址。不从仓库主页拼装下载路径，不暴露请求重定向后的临时签名地址。外部服务的下载源不可由本机清单推断。仅展示元数据，安装仍通过原有受信任目录、许可及完整性检查。

管理员可用 `DELETE /v1/operations/{operation_id}` 取消下载。仅接受本服务签发的下载任务 ID，无请求体，沿用 GET 的权限与终态结构。请求取消后等待下载回调释放占用，若已完成则以实际结果为准，重复请求幂等。加载、卸载不可由此取消。旧版服务未确认取消时继续跟踪，不显示虚假成功。桌面受管服务保留现有下载策略，实验模型允许本地推理不代表允许自动下载。
