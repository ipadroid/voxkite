# REVIEW-RESOLUTION — 第一次架构审查问题追踪

第一次审查提出 18 项问题，本表逐条给出处理结论、修复位置与剩余风险。"已解决"指设计层面已消除该矛盾或缺口，不代表已实现或已实测；所有数值仍是待验证初值。

| # | 第一次审查问题 | 处理结论 | 修复位置 | 剩余风险 |
|---|---|---|---|---|
| 1 | RTF 0.8 与"松手后 2s 完成"不能同时成立 | 已解决：容量门槛与体验目标分开评估，并给出推导关系（仅用于解释） | `docs/BENCHMARK.md`「门槛」；ADR 0010 | 两个数字都未经实测，由 G00B 评审 |
| 2 | `decode_timeout` 15s 与 `max_segment` 30s 冲突 | 已解决：decode 改为按音频长度动态超时 | `docs/SCHEDULER.md`「超时」；`configs/eco.yaml`；ADR 0011 | 系数 1.5s/s 为初值，G00B 按触发率校准 |
| 3 | 16MiB 全局预算装不下 4 个会话 | 已解决：预算 32MiB、单会话 ring 30s、分类记账与最坏情况算术 | `docs/SCHEDULER.md`、`docs/AUDIO-PIPELINE.md`、`configs/eco.yaml`；ADR 0012 | `provider_copy_factor` 未实测，校准前按 1.0 预留 |
| 4 | G02 硬依赖 G00，与"允许 mock-only"矛盾 | 已解决：硬依赖与验证门槛分离；G02 只硬依赖 G01；native 相关契约由 G02N 在 G00A 后冻结 | `TASKS.md`、`AGENTS.md`；ADR 0013 | G00A 未通过时 G02N 阻塞 |
| 5 | G20（及 G23）依赖 G19，与"P4/P5 可并行"矛盾 | 已解决：G20/G23/G25/G26 解除对 P3 的依赖 | `TASKS.md`、`docs/ROADMAP.md`；ADR 0014 | 接入 REST 的 G22/G24 仍依赖 G17 |
| 6 | Go 版本"G00 锁定"，但并行的 G01 就要固定 | 已解决：G01 暂定、G00A 正式锁定 | `TASKS.md` G01/G00A、`AGENTS.md` | 暂定版本与锁定版本可能不同，需记入 CHANGELOG |
| 7 | `simulated` 与 `simulated_streaming` 两种写法 | 已解决：统一为 `offline \| simulated_streaming \| true_streaming` | `docs/CORE-SDK.md`、`contracts/wire.md` | 无 |
| 8 | SLOW_CONSUMER 无映射；无 415 | 已解决：补全 WS 关闭码 1011、415、413、421、ASSESSMENT_POLICY | `docs/API.md`、`contracts/openapi.yaml` | 无 |
| 9 | 目录树缺 `deployments/`、`models/`、`experiments/` | 已解决 | `docs/ARCHITECTURE.md` | 无 |
| 10 | `allowed_origins: []` 语义未定义 | 已解决：空 = 拒绝所有浏览器来源；不支持通配符；`Origin: null` 永不接受 | `docs/SECURITY.md`、`docs/API.md`、`configs/eco.yaml`；ADR 0022 | 无 |
| 11 | OpenAPI 缺 Retry-After 与 scope 区分 | 已解决：429 带 `Retry-After`；scope 用 `x-voxkite-scopes` 扩展声明 | `contracts/openapi.yaml`、`docs/API.md` | OpenAPI 3.0 的 http bearer 无原生 scope，扩展字段依赖工具支持 |
| 12 | VAD enter/exit 双阈值可能不被锁定版 API 支持 | 设计已适配：`VADCapabilities` + native/custom 唯一分段权威 | `docs/CORE-SDK.md`、`docs/ASR-VAD.md`、`contracts/wire.md`；ADR 0016 | **实际能力未知**，由 G00A 决定；若三种能力都不满足则返回 ErrUnsupported |
| 13 | native 日志可能污染 stdout 帧协议 | 设计已消除：IPC 改走 UDS / Named Pipe，stdout/stderr 仅用于日志 | `docs/WORKER.md`、`docs/ARCHITECTURE.md`；ADR 0015 | 日志重定向方案需 G00C 验证 |
| 14 | SenseVoice 许可不是宽松开源许可 | 已纳入流程：catalog 许可字段 + 门禁 + 兼容矩阵缺口 | `docs/MODEL-MANAGER.md`、`docs/SECURITY.md`、`docs/COMPATIBILITY.md`；ADR 0018 | **许可结论未知**，可能改变分发方式 |
| 15 | 默认 fast + json 只返回 selected text，与 Wordy 保留 raw 冲突 | 已解决：`purpose=assessment` 强制 raw，禁止任何后处理 | `docs/TEXT-CLEANUP.md`、`docs/API.md`、`contracts/openapi.yaml`、`docs/PRD.md` U8；ADR 0017 | 调用方必须显式声明 purpose；未声明时仍按 general 处理 |
| 16 | 32MiB 与 10min 的关系未说明 | 已解决：两个独立限制 + 有效时长表 + 解码后内存预算说明 | `docs/API.md`、`contracts/openapi.yaml`、`configs/eco.yaml` | 无 |
| 17 | WS ticket 子协议回显风险 | 已解决：只回显 `voxkite.v1`；ticket 只存摘要 | `docs/SECURITY.md`、`docs/API.md`、`contracts/openapi.yaml` | 无 |
| 18 | 性能 profile 的 parallel 可选 2 与单 Worker 冲突 | 已解决：v1 固定单 Worker、单 heavy slot | `docs/SCHEDULER.md`、`configs/eco.yaml`、`docs/ROADMAP.md`；ADR 0019 | 多 slot / 多 Worker 需未来单独验证 |

## 命名决策

| 项 | 结论 | 位置 |
|---|---|---|
| Go module path | `github.com/ipadroid/voxkite` | `TASKS.md` G01、`README.md`、`AGENTS.md` |
| 扩展响应格式 | `voxkite_verbose`（契约冻结前改名） | `contracts/openapi.yaml`、`docs/API.md` |
| 指标前缀 | `voxkite_*` | `docs/SCHEDULER.md` |
| 二进制名 | `voxkite`、`voxkite-worker`（小写） | `TASKS.md`、`docs/WORKER.md`、`configs/eco.yaml` |
| 目录树根 | `voxkite/`（小写 module 目录） | `docs/ARCHITECTURE.md` |

## v0.2 复审发现

v0.2 修订完成后重新审查，新发现 9 项，均已在本次修订内处理。

| # | 发现 | 处理 | 位置 |
|---|---|---|---|
| R1 | UDS 路径受 `sun_path` 长度限制（macOS 104 字节、Linux 108 字节），长用户名或深层目录会失败 | 已补：超限时回退到短路径目录，目录仍须 0700 | `docs/WORKER.md`；`TASKS.md` G13 |
| R2 | macOS App Sandbox 下的应用无法连接容器外的 socket，影响 Fleetkite 桌面形态 | 已补：G13 验证可达性；不可达时该接入方改用 Embedded 或 HTTP/WS；PRD 场景表加保留，兼容矩阵加缺口第 14 项 | `docs/WORKER.md`；`TASKS.md` G13；`docs/PRD.md`；`docs/COMPATIBILITY.md` |
| R3 | 单会话 ring 30s 与"30s 段 + 400ms pre-roll"相差 0.4s | 已补：`max_segment` 计入 pre-roll，ring 上限 = `max_segment` | `docs/SCHEDULER.md`、`docs/AUDIO-PIPELINE.md`、`configs/eco.yaml` |
| R4 | "每会话 bytes"是准入条件但没有具体值，每会话 pending 段数无上限 | 已补：`max_session_pending_segments: 2`、`max_session_audio_bytes: 4800000`（推导见 SCHEDULER.md） | `configs/eco.yaml`、`docs/SCHEDULER.md`、`docs/AUDIO-PIPELINE.md`、`docs/API.md`、`TASKS.md` G07 |
| R5 | `vad.segmentation: auto` 在多种能力同时为 true 时，解析表有两行同时命中 | 已补：改为按优先级的解析顺序（FrameProbability → NativeSegmentation → SpeechDetection） | `docs/ASR-VAD.md` |
| R6 | 模型加载失败回退的描述与状态机（错误进入 FAILED）不一致 | 已修：先进入 FAILED 并保留错误，再按文件校验结果恢复到 VERIFIED/ABSENT | `docs/MODEL-MANAGER.md` |
| R7 | singleflight load 后 lease 的归属在两份文档中矛盾（同一 lease vs 独立 lease） | 已修：每个等待方获得独立 lease，refcount 各计一次 | `docs/TESTING.md`、`docs/MODEL-MANAGER.md` |
| R8 | 兼容矩阵残留旧任务 ID（G00）与"UDS 为后续优化"的旧表述 | 已修 | `docs/COMPATIBILITY.md` |
| R9 | `docs/TTS.md` 引用已不存在的 G00 | 已修：G00A/G23，并补充 TTS 与 heavy slot、control 通道的关系 | `docs/TTS.md` |

## 独立一致性复核

由 M3.1 Flash 对 v0.2 全文做只读复核。结论：与 v0.2 决策无矛盾；未发现虚构的第三方 API、许可结论或性能数字；任务 DAG 无循环；音频预算与有效时长的算术复算通过。发现 21 项不一致，其中 20 项已修正，L5（任务索引顺序）保留现状。

| # | 发现 | 处理 | 位置 |
|---|---|---|---|
| H1 | manifest 字段清单在四处不一致，`source` 与顶层 `sha256` 并不存在 | 统一以 MODEL-MANAGER 的字段表为准（`source_url` / `source_commit`、`files[].sha256`） | `docs/MODEL-MANAGER.md`、`docs/SECURITY.md`、`TASKS.md` G12 |
| H2 | 兼容矩阵把 G00A 范围外的模型版本/许可锁定挂在 G00A 名下 | 按模型归属到 G20 / G25 / G26 / G00B | `docs/COMPATIBILITY.md` |
| H3 | 加载失败状态机在两份文档中不一致（R6 只改了一处） | 统一为进入 FAILED，再恢复到 VERIFIED / ABSENT | `docs/TESTING.md` |
| H4 | OpenAPI 只在 2 个路径声明 421，全文没有 500 | 说明 421 / 500 由各操作的 `default` 响应覆盖；`/healthz`、`/readyz` 补 `default` | `contracts/openapi.yaml` |
| M1 | 同一阈值有两个名字 `speech_min` / `min_speech` | 统一为配置键 `min_speech` | `docs/AUDIO-PIPELINE.md`、`docs/ASR-VAD.md` |
| M2 | 自适应恢复阈值只写在正文，无法配置 | 补 6 个恢复阈值键 | `configs/eco.yaml`、`docs/SCHEDULER.md` |
| M3 | "每会话 bytes"是准入条件却没有具体值 | 补 `max_session_audio_bytes: 4800000` 并给出推导 | `configs/eco.yaml`、`docs/SCHEDULER.md`、`docs/AUDIO-PIPELINE.md`、`docs/API.md` |
| M4 | AUDIO-PIPELINE 参数表缺每会话 pending 上限 | 补 | `docs/AUDIO-PIPELINE.md` |
| M5 | App Sandbox 限制未传导到 PRD 场景表与已知缺口 | PRD 加保留，缺口表加第 14 项 | `docs/PRD.md`、`docs/COMPATIBILITY.md` |
| M6 | G15 硬依赖 G14，把 pipeline 工作串到整条 Worker 链之后 | 硬依赖改为 G06 + G08，G16 降为验证门槛 | `TASKS.md` |
| M7 | Windows 行引用了只覆盖 macOS 的 G00C | 改为 G27 | `docs/COMPATIBILITY.md` |
| L1 | decode 的 max 60s 永不生效；finish_drain 推导漏掉 base | 注明安全网与正确推导 | `docs/SCHEDULER.md` |
| L2 | 超时表漏掉 handshake / shutdown / slow_consumer 三个时限 | 表后补注 | `docs/SCHEDULER.md` |
| L3 | `transport_path` 缺命名空间前缀 | 改为 `runtime.transport_path` | `docs/WORKER.md` |
| L4 | CLI 子命令归属不一致，缺 `import` | 统一为 `models pull / import / verify / load / unload / remove` | `docs/API.md`、`docs/MODEL-MANAGER.md`、`TASKS.md` G12 |
| L6 | whisper-tiny 的验证任务映射到 G26 | 改为仅 G00B | `docs/COMPATIBILITY.md` |
| L7 | macOS 平台验证链缺 G13 / G14 | 补入 | `docs/COMPATIBILITY.md` |
| L8 | `sun_path` 长度含结尾 NUL | 改为可用长度 103 / 107 字节 | `docs/WORKER.md` |
| L9 | CHANGELOG 未提复审发现 | 补说明 | `CHANGELOG.md` |
| L10 | 预算表的 Worker 拓扑假设未对 REST / Embedded 说明 | 两处补注 | `docs/SCHEDULER.md`、`docs/API.md` |

### 仍然开放的风险

- 所有数值（预算、超时、门槛、阈值）都是待验证初值，由 G00B 校准。
- VAD 的实际 API 能力未知（`VADCapabilities` 各字段），由 G00A 决定 native 或 custom 分段。
- SenseVoice 许可是否允许再分发与商用未知，可能改变分发方式。
- `provider_copy_factor` 未实测，音频预算最坏情况算术依赖它。
- `queue_wait` 上限 300s 是为了保证已准入音频不因排队超时被丢弃，代价是最坏情况下 Finish 可能等待数分钟；实际等待分布由 G16 记录。
- OVERLOADED 时终止 WS 会话意味着客户端需整句重试，示例客户端与文档需在 G18 体现。

