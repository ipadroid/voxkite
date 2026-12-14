# TASKS — Agent 可执行开发任务

所有任务初始 TODO。状态：TODO / IN_PROGRESS / DONE / DONE (mock-only) / BLOCKED。

依赖分两类：

- **硬依赖（Hard Dependency）**：前序任务未 DONE 时不得开始本任务。
- **验证门槛（Verification Gate）**：本任务可以在门槛未通过时开发并以 mock/contract 方式验证；但只有门槛通过后才能标 DONE。门槛未通过时最多标 `DONE (mock-only)`，不得声称 native 或真实平台验收通过，也不得计入阶段 gate。

每个任务的共同 DoD 见 AGENTS.md；下面的专属验收必须一并满足。每次只领取一个可执行任务，`evidence/<task-id>.md` 记录真实命令、退出码、输出及阻塞。每条 evidence 产出后同步更新 `docs/COMPATIBILITY.md`。

## 任务索引

| ID | Phase | 目标 | 硬依赖 | 验证门槛 | 状态 |
|---|---|---|---|---|---|
| G00A | P0 | Native API、模型与工具链锁定 | 无 | 无 | TODO |
| G00B | P0 | 性能与资源基线（Intel Mac） | G00A | 无 | TODO |
| G00C | P0 | macOS 原生库打包与进程卫生 | G00A | 无 | TODO |
| G01 | P0 | 仓库、构建、CI | 无 | 无 | TODO |
| G02 | P1 | 公共契约与 schema（纯 Go） | G01 | 无 | TODO |
| G02N | P1 | Native 相关契约冻结 | G02 | G00A | TODO |
| G03 | P1 | PCM/WAV/重采样 | G02 | 无 | TODO |
| G04 | P1 | Mock provider/contract suite | G02 | 无 | TODO |
| G05 | P1 | SenseVoice native adapter | G03,G04,G02N | G00A,G00B | TODO |
| G06 | P1 | Silero VAD 与 segmenter | G03,G04,G02N | G00A | TODO |
| G07 | P1 | 配置、调度、预算、指标 | G02,G04 | G00B | TODO |
| G08 | P1 | Session / Pipeline | G05,G06,G07 | G00B | TODO |
| G09 | P1 | 原文、词典、normalize、assessment | G02,G04 | 无 | TODO |
| G10 | P1 | Embedded runtime / WAV CLI | G08,G09 | 无 | TODO |
| G11 | P1 | 麦克风 CLI 与 P1 gate | G10 | G00A | TODO |
| G12 | P2 | Model Store / lifecycle | G07,G10 | 无 | TODO |
| G13 | P2 | IPC framing、Transport 与 worker host | G10,G12 | G00C | TODO |
| G14 | P2 | Supervisor / Worker Runtime | G13 | G00C | TODO |
| G15 | P2 | 自适应切片 / preview | G06,G08 | G00B,G16 | TODO |
| G16 | P2 | Worker 资源与故障 gate | G12,G14,G15 | G00B,G00C | TODO |
| G17 | P3 | REST / Auth / admin | G02,G04,G07,G09 | G16 | TODO |
| G18 | P3 | WS / browser tickets | G17 | G16 | TODO |
| G19 | P3 | Remote / daemon / deployment gate | G18 | G16,G00C | TODO |
| G20 | P4 | Local LLM 选型和基准 | G01,G09 | G00B | TODO |
| G21 | P4 | Rewriter / fallback / scheduler | G20,G09,G07 | G00B | TODO |
| G22 | P4 | Agent/Cloud cleanup、REST 与 P4 gate | G21,G17 | G00B | TODO |
| G23 | P5 | Kokoro native TTS | G07,G12,G02N | G00A | TODO |
| G24 | P5 | TTS 长文、REST、Wordy 回归 | G23,G17 | G00A | TODO |
| G25 | P5 | 真流式 ASR provider | G08,G07,G02N | G00A | TODO |
| G26 | P5 | transcribe.cpp 评估（可选） | G01 | G00B | TODO |
| G28 | 持续 | 真实语音体验回归与兼容矩阵维护 | G11,G16 | G00B | TODO |
| G27 | Release | 跨平台、发布与验收 | G19 | G00B,G00C；可选特性按各自 gate | TODO |

DAG 无循环。P4/P5 不再依赖整个 Service 阶段；P3 可在 mock/embedded runtime 上开发，真实 Worker 是验证门槛而不是硬依赖。

## P0：技术验证

### G00A — Native API、模型与工具链锁定（P0）
- 文件：`experiments/native-smoke/`, `evidence/G00A.md`, `docs/upstream-lock.md`, `docs/COMPATIBILITY.md`。
- 实现：记录 `uname -m`, `sw_vers`, `sysctl -n machdep.cpu.brand_string`, `go version`, Xcode CLT；选受支持的稳定 sherpa-onnx-go 版本，核实 import 路径、API、动态库加载与 amd64 架构。下载官方 SenseVoice INT8、Silero 模型，记录来源、SHA256、许可（license / redistribution / commercial_use，未知写 unknown，不猜测）。运行官方 Go 示例。**锁定 VAD API 能力**：是否提供逐帧概率、逐帧 speech bool、native 段输出、独立 enter/exit 阈值、window size；据此填写 `VADCapabilities` 并决定 native 或 custom 分段。验证麦克风候选库及 Kokoro 最小 API（TTS 可独立 BLOCKED）。固定 Orca 参考 commit/文件并标注实际可访问性。**正式锁定 Go toolchain 版本**（确认或修正 G01 的暂定值）。
- 测试：真实中英文 WAV、静音、1 分钟录音；VAD 各能力开关的最小验证；断网复测已下载模型。
- 验收/DoD：产出 API/版本/模型文件锁与可重复命令；`VADCapabilities` 每项有实测依据；Go 版本锁定；COMPATIBILITY.md 相关条目更新。未达门槛写明确瓶颈及下一方案，不填假数据。若 Agent 无该硬件，标 BLOCKED，用户执行脚本后补证据。TTS/麦克风未过分别阻塞 G23/G11。

### G00B — 性能与资源基线（P0）
- 文件：`benchmarks/`, `benchmarks/results/`, `evidence/G00B.md`, `docs/BENCHMARK.md`（阈值评审）。
- 实现：按 BENCHMARK.md 矩阵在 Intel Mac 采集 `rtf_decode`、`rtf_session`、冷/热延迟、`first_final_latency`、`finish_to_completed`、RSS/CPU、idle CPU、10min 重复会话。**实测 `provider_copy_factor`**（native 对输入音频的复制倍数）。测 UDS 与 stdio 的传输开销差异。分别评审容量门槛与体验目标，决定是否给冷启动与 `first_final_latency` 设门槛。
- 测试：1/2/4 线程、ITN、语言、VAD frame size、初始化/释放；两种负载（系统空闲、日常 IDE+浏览器）。
- 验收/DoD：产出 JSON+CSV 与 evidence；容量门槛与体验目标分别给结论，不互相推导；copy factor 形成配置建议；阈值变更写 ADR。未达标写明瓶颈与下一方案。

### G00C — macOS 原生库打包与进程卫生（P0）
- 文件：`experiments/packaging/`, `scripts/check-native-bundle.sh`, `evidence/G00C.md`。
- 实现：验证动态库架构（`lipo -archs`）、rpath/加载路径不依赖开发机绝对路径（`otool -L`）、干净环境安装后首次运行；codesign / notarization / Gatekeeper 流程可行性调查（只调查与记录，不声称已通过）。**进程卫生**：native 库是否写 stdout/stderr、能否在加载前重定向、日志是否有界。UDS 对端凭证校验（`LOCAL_PEERCRED` / `getpeereid`）最小验证。
- 测试：可重复检查脚本；native 日志全量开启时 IPC 不受影响（IPC 不走 stdout）。
- 验收/DoD：产出打包检查脚本与结论；stdout/stderr 重定向方案确定；未通过项写明阻塞对象（G13/G14/G19/G27）。

### G01 — 工程脚手架（可与 G00A 并行）
- 文件：`go.mod`, `Makefile`, `.gitignore`, `.github/workflows/ci.yml`, `evidence/README.md`。
- 实现：module path `github.com/ipadroid/voxkite`；**Go toolchain 使用暂定版本**（G00A 确认后正式锁定，变更记入 CHANGELOG）；建立纯 Go build/test/race/vet/fmt/native tags；CI 禁止自动下载大模型；目录按架构（含 `deployments/`、`models/`、`experiments/`），暂不生成空泛实现。
- 测试：CI Linux amd64 mock build、race、vet；native test 无 fixture 时显示 skip/block；检查 `.gitignore` 覆盖模型、临时音频、密钥。
- 验收/DoD：Make targets 正常执行，README 命令可复制，CI 可重现；未提供真实 runner 不声称 macOS 已通过。

## P1：Core SDK

### G02 — 公共契约与 schema（纯 Go）
- 文件：`pkg/speech/{runtime,session,types,errors}.go`, `pkg/{asr,vad,tts,rewrite}/`, `pkg/protocol/`, `contracts/`。
- 实现：按 CORE-SDK/wire 定义 Runtime、Session、DTO、AudioFormat、Provider capabilities、typed errors；model leases 作为内部接口；冻结 JSON 字段、状态、事件序号及 limits。统一 streaming 枚举（`offline | simulated_streaming | true_streaming`）、错误码集合（含 SLOW_CONSUMER、ASSESSMENT_POLICY）、`purpose` 字段、`segmentation` 字段。补齐 OpenAPI 管理接口响应 schema、415/413/429 + Retry-After、`x-voxkite-scopes`、WS JSON schema，生成 contract fixtures。unsupported TTS/streaming 返回明确错误。
- 测试：JSON round-trip/golden、error Is/As、unknown major、unknown optional fields、状态表、枚举值 golden；`CGO_ENABLED=0 go test ./pkg/...`。
- 验收/DoD：所有公开接口 GoDoc、编译、协议样例与 schema 一致；变更需 ADR，不依赖 native 或网络。**涉及 native 能力的契约（VADCapabilities 取值、模型 streaming 能力、TTS）只定义形状，不冻结取值，由 G02N 完成。**

### G02N — Native 相关契约冻结（P1，验证门槛 G00A）
- 文件：`pkg/vad/`, `pkg/asr/`, `pkg/tts/`, `contracts/`, `evidence/G02N.md`。
- 实现：依据 G00A 实测冻结 `VADCapabilities` 各字段取值与 `segmentation` 解析规则；冻结模型 capabilities 中依赖 native 的项（语言列表、ITN、timestamps、sample rates、voices）；确认 `provider_copy_factor` 的计量口径；修正 G02 中与实测不符的假设。
- 测试：capabilities golden 与 G00A 证据一致；native/custom 分段唯一性；不支持项返回 ErrUnsupported。
- 验收/DoD：契约与 G00A 证据逐项对应；COMPATIBILITY.md 更新。G00A 未通过时标 BLOCKED，G02 的纯 Go 部分不受影响。

### G03 — Audio 基础
- 文件：`pkg/audio/{pcm,wav,resample,ring}.go`。
- 实现：PCM16 LE/float32 互转、stereo downmix、streaming 16k resample、bounded ring、WAV streaming parser/writer；对齐、finite、overflow、RIFF chunks/format 检查；限制输入和内存分配；解析时校验时长上限（不整体物化文件）。
- 测试：极值、奇数 bytes、坏 header、未知 chunk、8/16/44.1/48kHz、随机帧拆分、flush、fuzz；同一输入跨分块输出在定义容差内一致。
- 验收/DoD：无错误 PCM 数据进入 pipeline，时间轴 sample 精确；测试覆盖不合法格式与超限，内存有界。

### G04 — Mock 与 Contract suite
- 文件：`providers/mock/`, `tests/contract/`。
- 实现：确定性 ASR/VAD/TTS fake、可配置延迟/错误、fake clock；mock VAD 分别实现 FrameProbability、SpeechDetection、NativeSegmentation 三种能力形态；构建可对任意 Runtime 跑的 contract suite；mock 显式标识，不允许生产默认启用。
- 测试：final 与 raw、取消、错误、unsupported capability、session 幂等、resource release、错误码全集、assessment 策略、SLOW_CONSUMER；验证 fake 延迟/故障可重复。
- 验收/DoD：pure Go tests 可执行且不下载模型，未来各 runtime（含三种 Transport）复用同一 suite。

### G05 — SenseVoice adapter（验证门槛 G00A、G00B）
- 文件：`providers/sherpa/asr_native.go`, `asr_stub.go`, `asr_test.go`。
- 实现：按 G00A 锁定的官方 API 映射 provider config、加载、offline stream decode/release、结果 language/ITN、warmup；build tag 隔离；native context 的真实取消限制；模型实例复用；暴露 copy factor 测量钩子。
- 测试：无模型/坏模型、真实 fixture、空音频、长段拒绝、反复 decode/close、线程 1/2、CPU-only；stub unsupported。
- 验收/DoD：G00A 真机 smoke 再现，原生对象无明显泄漏；无伪造 confidence 或 streaming；CGO=0 默认编译。G00B 未过时标 `DONE (mock-only)`。

### G06 — VAD / Segmenter（验证门槛 G00A）
- 文件：`providers/sherpa/vad_native.go`, `internal/segmenter/{state,buffer,cut}.go`。
- 实现：按 `VADCapabilities` 选择 native 或 custom 分段，session 内唯一权威；custom：每 session VAD 状态、按 window 聚合、enter/exit（能力允许时）、pre-roll、min speech、silence 600ms、max 30s、低能量切分、flush；native：只做 max_segment 强制切分与样本区间记账；记录样本区间；不重叠、不掉尾音。
- 测试：fake VAD 三种能力形态的表驱动状态迁移、400ms 前置、纯静音、短词、600ms 边界、连续 65s、随机 frame 分块、真实 Silero fixture；sample conservation；只有一条路径产生 segment。
- 验收/DoD：Finish 最后一段准确消费、重复切片无重叠，所有缓存有界，native VAD 独立会话不串音；阈值在 native/custom 下的映射写入 evidence。

### G07 — 配置、调度、预算、指标（验证门槛 G00B）
- 文件：`internal/{config,scheduler,resource,observability}/`, `configs/eco.yaml`。
- 实现：配置默认/覆盖/校验（`heavy_slots` 只接受 1）；三条执行通道（heavy / light / control）；动态超时（queue、decode、finish_drain 按音频长度）；音频预算：BufferLease、原子预留、全局字节预算与分类记账、`provider_copy_factor`；单 heavy slot、有界 global/per-session bytes、queue、session limits（每会话最多 2 个 pending）；优先级 + 公平/aging；context 排队取消；lease 与 slot 直到真实完成；自适应三态状态机；基础 metrics/benchmark sampler。load/warmup 计入 heavy slot；unload/cancel 走 control 通道。
- 测试：fake clock deadline、动态超时按音频长度计算、队列满、并发公平、取消释放、老化、原子预留失败不消费音频、lease 与预算守恒、adaptive 状态迁移与 min_dwell、配置无效、metrics label 基数。
- 验收/DoD：无任务泄漏、绝不在 native 尚执行时释放 slot；超限明确可重试错误；线程数不是硬 CPU quota 的说明入 docs。copy factor 由 G00B 校准，未校准前按 1.0 预留。

### G08 — Session 与 ASR Pipeline（验证门槛 G00B）
- 文件：`internal/session/`, `internal/pipeline/`。
- 实现：actor 状态机、Feed copy/atomic admission（先预留预算再复制）、VAD 分段、scheduler 解码、segment 顺序提交、raw assemble、Finish drain、Cancel、终态事件、slow consumer、lease 生命周期、assessment 策略、adaptive 状态事件；VAD work 不阻塞 native decode；避免同一会话 final 乱序。
- 测试：复用 contract suite；并发 Feed/Finish/Cancel、queue saturation、empty silence、slow consumer、terminal exactly once、assessment 拒绝非 raw；race、1000 次 fake sessions。
- 验收/DoD：事件和 raw 一致、accepted samples 无静默丢失；取消不承诺 native 即时停止；测试无 goroutine 持续增长。

### G09 — 原文、确定性文本处理与 assessment 策略
- 文件：`internal/transcript/{assemble,normalize,vocabulary,diff}.go`。
- 实现：稳定语言拼接、immutable raw、Raw/Fast、词典作用域/最长匹配/冲突、UTF-8 diff、低风险空白、可选口头禅规则；`purpose=assessment` 强制 raw、拒绝非 raw mode（ASSESSMENT_POLICY）、不调用 normalizer/rewriter、不发 corrected 事件。
- 测试：中英混合、代码路径、数字/否定、重复术语、规则级联、Raw 未调用、空文本、assessment 零调用断言。
- 验收/DoD：每次规则修改可审计，Fast 完全离线，无 LLM 依赖；assessment 策略不可配置。

### G10 — Embedded SDK / 文件 CLI
- 文件：`runtime/embedded/`, `cmd/voxkite/`, `examples/transcribe/`。
- 实现：composition、runtime lifecycle、WAV transcribe（streaming bounded parse）、doctor、JSON/plain 输出、CLI error exit；Fast/Raw 聚合；`--purpose assessment`；真实 provider 由 native build 注入。
- 测试：mock 与 native contract、WAV end-to-end、取消/close、多次运行、无模型报错、断网。
- 验收/DoD：`voxkite transcribe demo.wav --mode raw` 真机输出；非 native binary 明确说明，不假装识别。

### G11 — 麦克风采集与 P1 gate（验证门槛 G00A）
- 文件：`cmd/voxkite/listen*`, `examples/mic/`, `evidence/P1.md`。
- 实现：按 G00A 选定采集库，权限处理、非阻塞采集 callback、有限 ring、按住/终端开始结束，Ctrl-C 取消，打印分段及最终文本；采集溢出显式报错。
- 测试：假麦克风、权限拒绝、设备断开、60s 说话、最后一段 flush、日常负载 benchmark。
- 验收/DoD：Intel Mac 真机 `listen` 通过 U1/U2；若不可用，文件功能可标完成，P1 麦克风 gate 仍 BLOCKED。

## P2：Worker 与生产级基础设施

### G12 — Model Store / lifecycle
- 文件：`internal/model/{catalog,store,download,archive,lifecycle,lease}.go`, `models/catalog.json`。
- 实现：manifest 含 license / license_url / redistribution / commercial_use / source_url / source_commit / version / files[].sha256 / verification（见 MODEL-MANAGER.md）；许可未确认不得默认分发，`verification != verified` 默认拒绝自动下载；受信下载、原子 staging、跨进程锁、安全解包、状态机、singleflight load、refcount、idle unload、加载失败回退；CLI `models pull/verify/import/load/unload/remove`；不默认联网。
- 测试：checksum mismatch、path traversal、symlink、超限、并发下载、取消清理、active lease unload、fake clock idle、重复 load、singleflight、lease/unload 竞争、加载失败回滚、idle unload 竞态、许可与 verification 门禁。
- 验收/DoD：真实模型可校验导入、所有 catalog entries 可信或标 unverified；活动模型不可删除/卸载；测试无真实网络依赖。

### G13 — IPC framing、Transport 与 worker host（验证门槛 G00C）
- 文件：`pkg/protocol/ipc/`, `internal/workerhost/`, `cmd/voxkite-worker/`。
- 实现：可插拔 Transport（uds / namedpipe / stdio）与对端凭证校验；长度前缀帧、JSON envelope、PCM header、读写 goroutine、handshake、request map、session route、heartbeat；control 通道（cancel/unload/status/shutdown 不排队）；native 日志重定向到 stderr 有界日志；no shell/no arbitrary paths。限制 1MiB/64 pending。
- 测试：fuzz、short read/write、恶意长度、错版本/seq、stdout contamination、EOF/半关闭、stderr flood、非本用户连接被拒、socket/pipe 权限、socket 路径长度超限回退、macOS App Sandbox 下的可达性；fake worker fixture；三种 Transport 跑同一 contract suite。
- 验收/DoD：同一 contract 可经三种 Transport 运行；无超限分配、无未终结 request。

### G14 — Supervisor / Worker Runtime（验证门槛 G00C）
- 文件：`runtime/worker/{supervisor,runtime,client}.go`。
- 实现：spawn/Wait、startup/heartbeat/task watchdog、cancel grace、restart/backoff/circuit、pending error resolve、generation fence、shutdown；cancel/unload 经 control 通道直达；Worker 真实 model 状态，重启失效；父进程不重放录音；v1 单 Worker 单 heavy slot。
- 测试：fake child hang/exit/crash、启动失败、stale event、cancel kill、parent close、10 次重启、所有请求 error once、饱和队列下 cancel/unload 仍即时响应。
- 验收/DoD：杀 Worker 不杀主应用，重启后新 session 成功，旧任务 WORKER_LOST/DEADLINE；无 zombie/FD/goroutine 泄漏。

### G15 — 自适应切片与可选预览（验证门槛 G00B、G16）
- 文件：`internal/segmenter/adaptive.go`, `internal/pipeline/preview.go`。
- 实现：输入 rtf_ewma / pending_audio / queue_age / buffer_util；NORMAL、DEGRADED、OVERLOADED 三态与恢复条件、min_dwell；未提交区间合并、有界长段、preview revision/取消；默认关闭 preview，不修改 final。指标记录策略变化。
- 测试：模拟慢 ASR、连续 2 次 RTF>1、恢复阈值、队列饱和、长段、preview 替换与取消、状态抖动（min_dwell）、随机样本守恒。
- 验收/DoD：慢机器不产生无限积压，背压明确；无重复/丢失语音；用 benchmark 对比基础切片与 adaptive，不虚报改善。阈值由 G00B 校准。可先在 Embedded runtime 上开发与验证；真实 Worker 下的积压行为由 G16 验证。

### G16 — Worker P2 gate（验证门槛 G00B、G00C）
- 文件：`tests/integration/worker/`, `benchmarks/`, `evidence/P2.md`。
- 实现：真实 worker binary、资源 profile、空闲 unload、native fault test harness、doctor 检查依赖；测基线。
- 测试：Intel Mac 1/2 threads、30/60s、idle 180s、反复 10min sessions、worker kill/restart、并发两个 client、RSS/CPU；G00A fixture 复用。
- 验收/DoD：U3/U4、BENCHMARK 容量门槛报告；体验目标单独记录实测值；如果未达标，写 ADR 调整/降级并重新测，不跳过 gate。

## P3：Service 与共享 Daemon

### G17 — REST、Auth、Admin（验证门槛 G16）
- 文件：`server/httpapi/`, `server/middleware/`, `contracts/openapi.yaml`。
- 实现：REST transcription、model/admin/operation/normalize/resource/health；Host 校验（421）、Origin 语义、bearer scope（inference/admin）、multipart 限制（32MiB 与 10min 独立）、415/413/429 + Retry-After、OpenAI 子集 json/text/voxkite_verbose、assessment 策略；非本地 bind 检查 TLS/可信反代；有限 operation registry，完成记录 TTL、最大数量；日志脱敏。可先对 mock/embedded runtime 开发。
- 测试：httptest、401/403/421、大小限制、bad WAV、415、模型冲突、429 + Retry-After、error mapping、json/text、远程 bind 拒绝、operation 清理、无文件泄露、assessment 拒绝非 raw。
- 验收/DoD：curl 本地真实 WAV 可识别，API schema 与实现一致；未授权无权访问，不能任意下载 URL/path。真实 Worker 未过 G16 时标 `DONE (mock-only)`。

### G18 — WS 实时协议（验证门槛 G16）
- 文件：`server/ws/{handler,session,ticket}.go`, `examples/web/`。
- 实现：JSON create/finish/cancel 与二进制 PCM，one connection/session；ticket 30s 一次性（SHA-256 摘要、升级时原子消费、子协议 `voxkite.v1, ticket.<ticket>`、只回显 `voxkite.v1`）、Origin allowlist（空 = 拒绝全部、Origin null 拒绝）、header auth，ping/pong、limits、slow client、disconnect cancel；Web AudioWorklet minimal sample。
- 测试：非法顺序/格式/超限、ticket 重放与过期、跨 Origin、Origin null、断连、背压、终态、frame offset、finish flush；web client 无 Base64 传输。
- 验收/DoD：浏览器录音可显示 segment final，未授权 WS 拒绝，无静默丢音，完整原文返回。

### G19 — Remote Client / Daemon / Server gate（验证门槛 G16、G00C）
- 文件：`pkg/client/`, `runtime/remote/`, `cmd/voxkite/serve.go`, `deployments/`, `examples/remote/`, `evidence/P3.md`。
- 实现：纯 Go HTTP/WS client、Runtime adapter、token callback、deadline、same contract；serve 前台、status、用户级 launchd/systemd 样例、Docker 非 root（仅已验证 Linux arch）；文档说明 daemon 不重复 Core。
- 测试：`CGO_ENABLED=0 go test ./pkg/client/... ./runtime/remote/...`、`go list -deps` 无 native；两客户端共享模型；关闭服务、重启、TLS 验证、container smoke；本地 Wordy/Fleetkite 接入示例（不修改真实项目）。
- 验收/DoD：P3 U1–U7 中适用项、真实 REST/WS/Remote 一致，安装与停服务可重现；基础版可独立发布，不需要 LLM/TTS。

## P4：智能后处理（独立增量，不依赖 P3 完成）

### G20 — 本地小模型 Runtime 与选型（验证门槛 G00B）
- 文件：`internal/llmruntime/`, `experiments/llm/`, `models/catalog.json`, `evidence/G20*.md`。
- 子任务：
  - `G20-0`（主控已完成）：预取三个候选 GGUF 并校验 SHA-256；获取并实测官方 llama.cpp 预编译 Runtime。
  - `G20-1`：llama.cpp Runtime 管理器——按 `GOOS/GOARCH` 选择官方 Release 资产、校验大小与 SHA-256、安装到 Voxkite 管理目录、保留动态库与目录结构、写 `RUNTIME.json`、managed supervisor 启停、懒加载与空闲卸载。不得要求 Homebrew / sudo / 编译工具链。
  - `G20-2`：模型注册表新增三个 LLM 条目（`qwen3-0.6b-q4-k-m` 默认候选、`qwen2.5-0.5b-instruct-q4-k-m` 与 `qwen3-0.6b-q8_0` 对照），含真实 size/sha256/license/source_commit；随条目数变化的既有断言一并更新。
  - `G20-3`：三模型 Benchmark——相同 ASR 样本、相同 Prompt、相同运行环境；参数 `context_size` 2048、`threads` 2（另测 4）、`parallel` 1、`gpu_layers` 0、thinking 关闭、`temperature` 0.1（按测试调整）、`lazy_load` true、`idle_unload_seconds` 300。
- 测试：
  - 质量维度：中文语义纠错、中英文混合、专业术语保留、用户原意保留、数字及关键约束保留、去除口头禅及重复表达、幻觉及额外内容。
  - 性能维度：TTFT、tokens/s、完整响应耗时、峰值 RSS、冷启动耗时。
  - **所有 Qwen3 测试必须确认 Thinking 实际禁用**（响应 `reasoning_content` 为空且正文不含 `<think>`）。
  - 与 Fast baseline（G09）对比、空闲/IDE 负载、错误修改率、超时。
- 验收/DoD：给出基于实际数据的模型/线程选择；最终生产默认模型以 Benchmark 结果为准，不得仅凭代际或量化精度锁死；不达标则 Smart 默认不可用或仅外部可选，不阻塞 P3。

### G21 — Rewriter / Local Adapter（验证门槛 G00B）
- 文件：`pkg/rewrite/`, `providers/llamacpp/`, `internal/transcript/cleanup.go`。
- 实现：Smart/Rewrite 显式选项、system prompt 与 data 分离、输出限制、数字/关键 token 检查；推理失败、超时或输出不合规时**回退到原始 ASR 文本（raw）**并给出 warning，不静默降级为 fast；Raw/Fast 不调用 LLM；纳入 heavy slot；managed 与 external process ownership，禁止杀非拥有进程；idle unload；assessment 用途直接拒绝。
- 测试：mock HTTP、超时、空/超长、数字/否定/路径变化、prompt injection、raw immutable、Fast 不发请求、assessment 拒绝、CPU contention；失败/超时/不合规输出时断言 `selected_text == raw_text` 且 warning 标明原因；Thinking 未禁用时拒绝并回退 raw。
- 验收/DoD：U6，失败保留原文与 warning；G20 性能门槛报告真实结果。

### G22 — Agent/Cloud adapter、REST 与 P4 gate（验证门槛 G00B）
- 文件：`providers/agent/`, `providers/openai/`, `server/httpapi/rewrite.go`, `evidence/P4.md`。
- 实现：仅可信配置端点/用户选定 Agent adapter；云端显式 opt-in 与授权、密钥安全、no tool execution、无自动 fallback to cloud；API `/v1/text/rewrite`，模式 capabilities。
- 测试：未授权绝不联网、SSRF、密钥脱敏、远程失败回退、超时、教学 raw。
- 验收/DoD：raw/Fast/Smart/Rewrite 的端到端 tests；隐私与语义限制明确，不声称小 LLM 可完美纠错。

## P5：TTS 与多模型扩展（不依赖 P3 完成）

### G23 — Kokoro native TTS（验证门槛 G00A）
- 文件：`providers/sherpa/tts_native.go`, `pkg/tts/`, `evidence/G23.md`。
- 实现：锁定 Kokoro ONNX/voices/许可证、实际 Go API，voice/speed capability、真实输出采样率、model lease、cancel；scheduler 纳入 TTS。
- 测试：真机英文单词、句子、非法 voice、空文本、重复生成/释放，PCM/WAV 可播放；资源竞争。
- 验收/DoD：真实音频可播放，sample rate/header 正确，许可确认；G00A TTS 未通过先补证据。

### G24 — 长文本、TTS API、Wordy 回归
- 文件：`internal/pipeline/tts.go`, `server/httpapi/speech.go`, `examples/wordy/`。
- 实现：按段/句切分、保留缩写/数字、限长、顺序合成、WAV REST/CLI、可选 time-stretch，normal speed 与 slow playback 分离；缓存默认无。
- 测试：长文、取消、背压、句序、音频 header、Kokoro 单词附加音节回归、人工试听。
- 验收/DoD：有声阅读闭环；慢速问题有实测记录与已知限制，不能用自动 ASR 当作准确发音保证。

### G25 — 真流式 ASR（验证门槛 G00A）
- 文件：`providers/sherpa/online_native.go`, `internal/pipeline/online.go`。
- 实现：选择官方支持的 streaming model，验证语言/许可/API；stream state/endpoint、partial revision、final semantics，禁用重复 offline segmenter；兼容现有 WS。
- 测试：讲话中 partial、revision replace、endpoint/finish、取消、断连、长时间资源、不同语言。
- 验收/DoD：实测真的增量输出，而非重复 offline Decode；capabilities 清楚，旧 SenseVoice contract 无回归。

### G26 — transcribe.cpp/GGUF 可行性（可选，非发布硬依赖；验证门槛 G00B）
- 文件：`experiments/transcribecpp/`, `docs/adr/`, `evidence/G26.md`。
- 实现：检查真实上游 commit、C API/ABI、CPU amd64 编译、SenseVoice GGUF 兼容、许可；对相同语料/线程/量化水平进行对照；先 CLI/独立子进程，再评估 CGO；不提前承诺 native binding。
- 测试：RTF/RSS/准确率/冷启动、稳定性、native crash；比较 sherpa baseline。
- 验收/DoD：输出采用/暂缓 ADR；若采用需新增 adapter 实现任务与 contract suite，不在本评估任务中假装交付完整 provider。

## 持续：体验回归

### G28 — 真实语音体验回归与兼容矩阵维护（验证门槛 G00B）
- 文件：`tests/regression/`, `tests/fixtures/real/`, `docs/COMPATIBILITY.md`, `evidence/G28.md`。
- 实现：真实录音 fixture（来源与许可记录）；端到端回归套件；兼容矩阵维护流程（每条 evidence → 更新矩阵；复测推翻结论时回退状态并保留原 evidence）。
- 测试：raw 逐字不变、分段不重叠不丢尾音、Finish flush 末段、seq 单调与终态 exactly once、finish_to_completed 记录（只记录，不作为 mock 门槛）；每阶段 gate 后跑一次。
- 验收/DoD：回归套件可重复执行；矩阵中"已验证"条目全部有 evidence 路径。

## Release

### G27 — 发布和最终验收（验证门槛 G00B、G00C）
- 文件：`docs/RELEASE.md`, `deployments/`, `evidence/RELEASE.md`, release CI。
- 实现：核对依赖/模型许可、SBOM、固定版本、checksum、可重现安装、macOS 动态库路径/签名策略（发布者提供证书后处理）、Linux Docker、卸载、升级/回退；平台支持矩阵只写已验证项。只发布实际完成的特性。
- 测试：fresh install、offline model use、真实 Intel Mac、Linux amd64；其他平台在有 runner 时验证；安全负向测试、长期 soak、完整 contract suite。
- 验收/DoD：P0–P3 gate 真实通过、所有阻塞/未支持平台列出；可选 P4/P5 仅在对应 gate 通过后发布。维护者确认许可/签名，Agent 不擅自上传发布。
