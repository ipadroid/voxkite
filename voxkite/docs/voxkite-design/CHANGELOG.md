# CHANGELOG

## v0.2-design — 2026-12-05

设计修订版本：依据第一次架构审查（18 项问题，见 `REVIEW-RESOLUTION.md`）与第二次复核意见（20 项修订要求）。历史版本冻结在 `archive/v0.1-design/`。决策记录见 `docs/adr/0002-v0.2-revisions.md`（ADR 0009–0022）。

v0.2 复审（9 项）与一次独立全文一致性复核（21 项）发现的问题也在本次修订内处理，见 `REVIEW-RESOLUTION.md` 的「v0.2 复审发现」与「独立一致性复核」。

### 新增文件

| 文件 | 内容 |
|---|---|
| `docs/COMPATIBILITY.md` | Provider / Model / Platform / Runtime 兼容矩阵；全部条目初始为"未验证" |
| `docs/adr/0002-v0.2-revisions.md` | ADR 0009–0022 |
| `CHANGELOG.md` | 本文件 |
| `REVIEW-RESOLUTION.md` | 第一次审查 18 项问题的处理追踪 |
| `archive/v0.1-design/` | 冻结的 v0.1-design 全文（只读，不参与实现） |

### 20 项修订要求的位置

| # | 要求 | 主要位置 |
|---|---|---|
| 1 | 重定义 RTF、冷/热延迟、Finish-to-completed；2s 作为独立体验目标 | `docs/BENCHMARK.md`；ADR 0010 |
| 2 | 动态超时（queue / load / decode / session / cancel grace） | `docs/SCHEDULER.md`、`configs/eco.yaml`；ADR 0011 |
| 3 | Audio Buffer Ownership、Lease、Global Byte Budget，32MiB / 30s | `docs/SCHEDULER.md`、`docs/AUDIO-PIPELINE.md`、`docs/CORE-SDK.md`、`configs/eco.yaml`；ADR 0012 |
| 4 | 拆分 G00；硬依赖与验证门槛分离 | `TASKS.md`（G00A/G00B/G00C、G02N、状态）、`AGENTS.md`；ADR 0013 |
| 5 | LLM / TTS / 流式 ASR / transcribe.cpp 与 Service 解耦 | `TASKS.md`、`docs/ROADMAP.md`；ADR 0014 |
| 6 | Go toolchain 在 G01 暂定、G00A 锁定 | `TASKS.md`、`AGENTS.md` |
| 7 | 统一枚举、错误码、映射、目录树、配置项、API 响应格式 | `docs/CORE-SDK.md`、`contracts/wire.md`、`contracts/openapi.yaml`、`docs/API.md`、`docs/ARCHITECTURE.md`、`configs/eco.yaml` |
| 8 | allowed_origins、Host 校验、Origin null、WS Ticket、一次性认证、日志脱敏 | `docs/SECURITY.md`、`docs/API.md`、`configs/eco.yaml`；ADR 0022 |
| 9 | OpenAPI scope 扩展；415 / 413 / 429 + Retry-After | `contracts/openapi.yaml`、`docs/API.md` |
| 10 | VAD SPI 能力声明；native / custom 分段；禁止重复 endpoint 判定 | `docs/CORE-SDK.md`、`docs/ASR-VAD.md`、`contracts/wire.md`；ADR 0016 |
| 11 | Worker IPC 改 UDS / Named Pipe；stdout/stderr 仅日志；可插拔 Transport | `docs/WORKER.md`、`docs/ARCHITECTURE.md`、`contracts/wire.md`、`docs/COMPATIBILITY.md`；ADR 0015 |
| 12 | v1 单 Worker、单 heavy slot | `docs/SCHEDULER.md`、`docs/WORKER.md`、`configs/eco.yaml`、`docs/ROADMAP.md`；ADR 0019 |
| 13 | Model Catalog 许可、分发权限、商用状态、来源、版本、SHA256、验证状态 | `docs/MODEL-MANAGER.md`、`docs/SECURITY.md`、`docs/COMPATIBILITY.md`；ADR 0018 |
| 14 | assessment 用途策略 | `docs/TEXT-CLEANUP.md`、`docs/CORE-SDK.md`、`contracts/wire.md`、`contracts/openapi.yaml`、`docs/API.md`、`docs/PRD.md`、`AGENTS.md`；ADR 0017 |
| 15 | 32MiB 与 10min 为独立限制；有效时长与解码后内存预算 | `docs/API.md`、`contracts/openapi.yaml`、`configs/eco.yaml`、`docs/SECURITY.md` |
| 16 | Singleflight Load、Lease 并发安全、加载失败回退、空闲卸载竞态 | `docs/MODEL-MANAGER.md`、`docs/TESTING.md`、`TASKS.md` G12 |
| 17 | load/warmup 纳入调度；卸载与取消不被饱和队列阻塞 | `docs/SCHEDULER.md`、`docs/MODEL-MANAGER.md`、`docs/WORKER.md`；ADR 0021 |
| 18 | 自适应三态（NORMAL / DEGRADED / OVERLOADED） | `docs/SCHEDULER.md`、`docs/AUDIO-PIPELINE.md`、`configs/eco.yaml`；ADR 0020 |
| 19 | 兼容矩阵（已验证 / 未验证） | `docs/COMPATIBILITY.md`、`docs/TESTING.md`、`AGENTS.md`、`TASKS.md` G28 |
| 20 | 真实语音体验回归、CGO_ENABLED=0 Remote 验收、macOS 原生库打包验证 | `docs/TESTING.md`、`TASKS.md` G00C / G19 / G28 |

### 命名变更

- 品牌 GoSpeech → Voxkite；标识符 gospeech → voxkite（33 处，在 v0.2 修订之前完成）。
- Go module path 定为 `github.com/ipadroid/voxkite`（`TASKS.md` G01、`README.md`、`AGENTS.md`）。
- 扩展响应格式 `voxkite_verbose`、指标前缀 `voxkite_`、二进制 `voxkite` / `voxkite-worker` 保留小写。

### 数值与机制变更

| 项 | v0.1 | v0.2 | 原因 |
|---|---|---|---|
| 全局音频预算 | 16MiB | 32MiB | 4 会话 × 30s 的最坏情况约 24.96MB |
| 单会话缓冲 | 60s | 30s | 与 max_segment 对齐 |
| decode 超时 | 固定 15s | 2s + 1.5s/音频秒，max 60s | 固定值会误杀 30s 段 |
| queue / finish_drain 超时 | 未定义 | 动态 | 见 `docs/SCHEDULER.md` |
| finish_to_completed ≤ 2s | 与 RTF 0.8 并列为门槛 | 独立体验目标 | 两者在边界上不能同时成立 |
| Worker 传输 | 继承 stdin/stdout | UDS / Named Pipe（stdio 仅开发/测试） | 消除 native 日志污染帧协议的风险 |
| 性能 profile 并发 | 可选 2 | 固定 1 | 多 slot 未验证 |
| G00 | 单一任务 | G00A / G00B / G00C | API 锁定、性能基线、打包卫生性质不同 |

### 未变更

`docs/adr/0001-decisions.md`（ADR 0001–0008 仍有效）、`docs/AUDIO-PIPELINE.md` 的状态机与强制切片规则、`docs/TEXT-CLEANUP.md` 的规则与 AI Provider SPI、`docs/ASR-VAD.md` 的上游参考、`docs/TTS.md` 的策略（仅更新任务引用）。

## v0.1-design — 2026-12-05

初始设计包（22 个文件）。品牌重命名后的内容冻结在 `archive/v0.1-design/`。
