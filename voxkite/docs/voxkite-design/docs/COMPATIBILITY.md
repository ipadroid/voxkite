# 兼容性矩阵（Provider / Model / Platform / Runtime）

## 用途

本文档是 Voxkite 的 **兼容性矩阵**：集中登记 Provider、Model、Platform、Runtime 四类对象的当前结论，用「已验证 / 未验证」把**已实测的能力**和**尚未验证的候选**区分开。

核心约束：**本文档不是产品能力承诺**。任何条目的状态在没有真实证据前都必须是「未验证」；正文、README、发布说明不得把未验证条目描述为「支持」「可用」「已优化」。

配套规则：

- 本表不写性能数字。延迟、RTF、RSS、体积等一律指向 `BENCHMARK.md` 与 `benchmarks/results/`，由对应任务填写真实测量值，本文不预填。
- 本表不写许可证结论。许可由各条目「验证任务」列的任务依据上游原文锁定：SenseVoice / Silero / Kokoro 归 G00A，LLM 候选归 G20，流式候选归 G25，GGUF 候选归 G26。
- 本表不代替 `docs/upstream-lock.md`（版本与来源锁定）、`models/catalog.json`（manifest 与 checksum）、`evidence/<task>.md`（原始证据）。

## 更新流程

1. 每条 evidence 产出后，由**产出该 evidence 的任务**更新本表中对应条目；其他角色不得代为标记状态。
2. 只有同时满足以下四项，才可标 `已验证`：
   - evidence 路径（仓库内相对路径，形如 `evidence/<task>.md`）；
   - 版本（模型版本 / native 库版本 / 依赖版本）；
   - 平台（架构与 OS）；
   - 命令（可复现的完整命令与退出码）。
3. 缺少上述任一项，状态保持 `未验证`，并在「备注」列写明缺什么。
4. 状态回退规则：后续复测推翻结论时，立即改回 `未验证` 或 `阻塞`，并在 evidence 中保留原记录。禁止覆盖或删除原 evidence。
5. 每次状态变更须同步 `TASKS.md` 中对应任务的状态，且只标记本任务。

## 状态取值定义

| 状态 | 含义 | 判定条件 | 是否可写入对外承诺 |
|---|---|---|---|
| `已验证` | 有实测证据支持 | 有 evidence 路径 + 版本 + 平台 + 命令，且结果通过 | 可 |
| `未验证` | 待验证 | 尚无证据；或证据不完整（缺版本 / 平台 / 命令） | 否 |
| `阻塞` | 已知不可行或缺少依赖 | 已确认不可行，或依赖/硬件/许可缺失导致无法推进 | 否（须写明阻塞原因与负责任务） |
| `评估中` | 有正在进行的评估任务 | 存在进行中的评估/对比任务，结论未定 | 否 |

---

## Model 矩阵

| 模型 ID | 任务 | 来源 | 版本 | 量化/格式 | 许可证 | 状态 | 验证任务 | 证据 | 备注 |
|---|---|---|---|---|---|---|---|---|---|
| `sensevoice-int8` | ASR | sherpa-onnx 官方 SenseVoice ONNX | 上游发布标识 `2024-07-17`（待 G00A 锁定为不可变版本） | ONNX INT8；`model.int8.onnx` + `tokens.txt` | 待 G00A 确认 | 未验证 | G00A → G02N → G05 | — | 首个 ASR 模型；离线解码，**不假设真流式**；文件清单与 SHA256 由 G00A/G12 落 manifest |
| `silero-vad` | VAD | sherpa-onnx 发布页官方 ONNX | 待 G00A 锁定 | ONNX | 待 G00A 确认 | 未验证 | G00A → G02N → G06 | — | window size、阈值、native API 与 `VADCapabilities` 各字段由 G00A 锁定；不得先写死数值 |
| `kokoro` | TTS | Kokoro ONNX（经 sherpa-onnx 侧分发） | 待 G00A 锁定 | ONNX（voice 清单待锁定） | 待 G00A 确认 | 未验证 | G00A → G02N → G23 | — | TTS 未过门槛时单独阻塞 G23，不阻塞 P1–P3；voice / 采样率待 G23 实测 |
| `qwen3-0.6b-q4-k-m` | LLM（文本纠错） | Qwen3-0.6B Q4_K_M（`unsloth/Qwen3-0.6B-GGUF`） | llama.cpp b13051（`darwin/amd64` 已实测） | GGUF Q4_K_M | Apache-2.0 | 未验证（Runtime 与 HTTP API 已实测，纠错质量待 G20-3） | G20-3 → G21 | `voxkite/evidence/G20-0.md` | 默认候选，非承诺；最终生产默认模型以三模型 Benchmark 为准 |
| `qwen-0.8b-q4` | LLM（文本纠错） | Qwen GGUF（llama.cpp 运行时） | 待 G20 锁定 | GGUF Q4 | 待 G20 确认 | 未验证 | G20 → G21 | — | 同上；与 0.5B 的取舍由 G20 实测数据决定 |
| `whisper-tiny` | ASR（对照） | 候选，上游待 G00B 选定 | 待 G00B 锁定 | 待定 | 待 G00B 确认 | 未验证 | G00B（可选对照） | — | 低资源 ASR 对照，**可选**，不构成发布依赖；不在 G26（transcribe.cpp）范围内 |
| `zipformer-streaming` | ASR（真流式） | sherpa-onnx 官方 online/transducer 模型（候选） | 待 G25 锁定 | ONNX（online transducer） | 待 G25 确认 | 未验证 | G25 | — | 真流式候选（P5）；须实测为增量输出而非重复 offline Decode；能力显式暴露 |
| `sensevoice-gguf` | ASR（对照） | transcribe.cpp / GGUF 生态 | 待 G26 锁定 | GGUF | 待 G26 确认 | 评估中 | G26 | — | 与 ONNX **不可混用**；先 CLI / 独立子进程路线评估，不提前承诺 native binding |

## Provider 矩阵

| Provider | 类型 | 适用模型 | native 依赖 | 状态 | 验证任务 | 证据 | 备注 |
|---|---|---|---|---|---|---|---|
| `sherpa-onnx-go` | Go binding（native） | `sensevoice-int8`、`silero-vad`、`kokoro`、`zipformer-streaming` | 是（CGO + 动态库） | 未验证 | G00A → G02N → G05 / G06 / G23 / G25 | — | 仅 provider / worker 可直接依赖 native；外部类型不外泄公共接口；导入路径与 API 以官方 example / go doc 为准 |
| 麦克风采集库（`malgo` 等候选） | Go binding（native） | 麦克风采集（非模型） | 是（CGO） | 未验证 | G00A（选定）→ G11 | — | 候选未定：G00A 在 malgo 与其他候选中锁定其一；权限、设备枚举、超时行为待 G11 实测 |
| `llama.cpp` HTTP | 外部进程 + HTTP | `qwen-0.5b-q4`、`qwen-0.8b-q4` | 否（进程外） | 未验证 | G20 → G21 | — | 需区分 managed（自启进程）与 external（用户进程）ownership；不得 kill 非自有进程 |
| `mock` | 纯 Go 确定性假实现 | 全部（契约测试用） | 否 | 未验证 | G04 | — | **仅测试**，禁止生产默认启用；必须显式标识来源 |
| `transcribe.cpp` | C/C++ 库 + CLI | `sensevoice-gguf` | 是（CGO 可选，尚未决定） | 评估中 | G26 | — | 先 CLI / 独立子进程；CGO binding 需另行 ADR；崩溃隔离优于进程内 |
| 云端 / 用户 Agent adapter | HTTP 客户端 | 文本纠错（非本地模型） | 否 | 未验证 | G22 | — | 默认关闭；仅显式 opt-in + 授权；无 tool execution；无自动 fallback 到云端 |

## Platform 矩阵

| 平台 | 架构 | 状态 | 验证任务 | 证据 | 备注 |
|---|---|---|---|---|---|
| macOS amd64 | x86_64 | 未验证 | G00A → G00B → G00C → G11 → G13 → G14 → G16 → G27 | — | **目标验证机**：Intel Mac 2020 i5/16GB；原生验收的唯一基准平台 |
| macOS arm64 | arm64 | 未验证 | G27 | — | 上游称支持，但本项目未实测；不得以 amd64 结果或 Rosetta 转译替代 |
| Linux amd64 | x86_64 | 未验证 | G27 | — | 容器 / CI 目标；仅在有 runner 时验证 |
| Linux arm64 | aarch64 | 未验证 | G27 | — | 未验证；设备形态相关结论不外推 |
| Windows amd64 | x86_64 | 未验证 | G27 | — | 未验证；Named Pipe 传输（G13）与打包 / 签名策略（G27）待验证；G00C 只覆盖 macOS |

平台判定硬规则：

- **不能用 Rosetta 转译结果、不能用 ARM 平台结果、不能用 Linux 结果代替 Intel Mac 原生验收。** 目标验证机上的原生运行结果是发布 gate 的必要条件。
- **CGO 交叉编译成功不等于平台验证。** 交叉编译只能证明「可构建」，不能证明「可运行、可打包、可分发」。
- 平台的 `已验证` 需同时记录：OS 版本、架构、CPU 型号、Go 版本、native 库版本、运行命令。

## Runtime 矩阵

| Runtime | 进程模型 | IPC / 传输 | 状态 | 验证任务 | 证据 | 备注 |
|---|---|---|---|---|---|---|
| Embedded | 应用内，同进程 | 无 IPC（进程内调用） | 未验证 | G10 | — | CLI、小工具、开发测试；native provider 由组合根注入；非 native binary 必须显式说明 |
| Worker | app + 子进程 | UDS（macOS / Linux）/ Named Pipe（Windows），长度前缀帧（4B BE 长度 + kind + payload）；stdio 仅开发/测试 | 未验证 | G13 → G14 → G16 | — | 桌面生产默认形态；Worker 独占模型与 lease 状态；v1 单 Worker 单 heavy slot；连接建立后校验对端凭证 |
| Daemon | 本地 `serve` + worker | UDS / Named Pipe + HTTP + WS（默认仅监听 127.0.0.1） | 未验证 | G17 → G19 | — | 用户级后台服务，供多应用共享；不重复实现 Core |
| Server | `serve` + worker | UDS / Named Pipe + HTTP + WS（systemd / container 部署） | 未验证 | G17 → G19 → G27 | — | 对外暴露需自行配置认证与 TLS；不得默认公网监听 |
| Remote | 纯 Go client | HTTP / WS + token | 未验证 | G19 | — | 必须 `CGO_ENABLED=0` 可编译；`go list -deps` 不得引入 native package；与 Local 同一 contract |

Runtime 判定硬规则：

- Runtime 的 `已验证` 指「该形态的完整链路（采集 / 传输 / 推理 / 事件 / 取消 / 资源回收）在目标平台上跑通」，不是「单元测试通过」。
- Embedded 通过不代表 Worker 通过；两者各自有独立证据路径与验证任务。
- Remote 的纯 Go 约束是硬约束：不满足即 `阻塞`，不降级为「尽力而为」。

---

## 已知缺口

以下事项当前**无法给出结论**，不得在文档、发布说明或对外沟通中写成承诺。每项标注负责确认的任务。

| # | 缺口 | 影响 | 负责确认任务 | 阻塞对象 |
|---|---|---|---|---|
| 1 | SenseVoice 许可是否允许再分发与商用 | 模型能否随产品分发；catalog `redistribution` / `commercial_use` 无法取值 | G00A | G12 分发门禁、G27 发布 |
| 2 | `sherpa-onnx-go` 在 macOS amd64 的动态库打包与签名 | 目标验证机上能否合法分发可运行产物 | G00C（打包与进程卫生）、G27（签名与公证） | G27 发布 |
| 3 | 各平台 native 库可用性（macOS arm64 / Linux amd64 / Linux arm64 / Windows amd64） | 支持平台清单无法确定 | G00A / G00C / G27 | G27 发布、支持矩阵声明 |
| 4 | 麦克风采集库选型（malgo 或其他候选） | 采集层 API、权限模型、跨平台差异均未定 | G00A（选定）→ G11（实现与验收） | G11 麦克风 gate |
| 5 | Silero VAD 的 window size、阈值与 native API（`VADCapabilities` 各字段） | 切片策略、pre-roll、边界行为与 native/custom 分段选择无法定参数 | G00A → G02N | G06 切片参数 |
| 6 | Kokoro 的 voice 清单、真实采样率与许可 | TTS 输出格式、REST/CLI 契约无法定 | G00A → G23 | G23、G24 |
| 7 | 真流式 ASR 模型选型（`zipformer-streaming` 等）与端点行为 | 是否存在真流式路径未定；不得用离线分片冒充 | G25 | G25、P5 |
| 8 | `transcribe.cpp` / GGUF 与 ONNX 的对照结论 | 是否新增 adapter 路线未定 | G26 | G26、P5 可选特性 |
| 9 | LLM 候选的版本、许可、SHA256 与线程选择 | Smart/Rewrite 是否可用、以及其行为边界未定 | G20 → G21 | G20、G21、G22 |
| 10 | Daemon / Server 的鉴权边界与 TLS 策略 | 策略已在 `docs/API.md` 与 `docs/SECURITY.md` 定义（Host/Origin 校验、scope、ticket），但实现未验证；远程 bind 的 TLS 部署形态未定 | G17 → G19 | G17、G19 |
| 11 | Remote client 的 native 依赖边界（`go list -deps` 验证） | 纯 Go 客户端能否独立发布未定 | G19 | G19 |
| 12 | 各任务 evidence 的可复现命令与 fixture 授权来源 | 状态升级链路不完整，条目将长期停留「未验证」 | 各任务 owner（AGENTS.md 约定） | 全表状态推进 |
| 13 | `provider_copy_factor`（native 对输入音频的复制倍数） | 全局音频预算 32MiB 的最坏情况算术依赖该系数，校准前按 1.0 预留 | G00B | G07 预算校准、G08 |
| 14 | Fleetkite 桌面是否在 macOS App Sandbox 内，以及 Worker SDK 的 UDS 可达性 | 沙箱应用只能连接自身容器或 App Group 内的 socket；不可达时该接入方只能改用 Embedded 或 HTTP/WS | G13（机制验证）+ 接入方确认 | PRD 场景表中 Fleetkite 的接入形态 |

缺口 1–3 未关闭前，`docs/RELEASE.md` 与对外支持矩阵必须列出未支持 / 未验证平台与模型，不得给出「全平台支持」表述。
