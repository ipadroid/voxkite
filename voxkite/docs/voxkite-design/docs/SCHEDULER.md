# Scheduler / Resource Manager

## 三条执行通道

| 通道 | 任务 | 约束 |
|---|---|---|
| heavy | ASR decode、TTS synthesis、LLM rewrite、模型 load/warmup | 单一 heavy slot（v1 固定 1），有界队列 |
| light | VAD 逐帧处理、segmenter、重采样 | 每会话独立预算，不占 heavy slot，受全局音频预算约束 |
| control | cancel、unload、status、lease release、heartbeat、shutdown、model verify | 永不等待 heavy 队列，直接送达 worker control loop |

- 模型 load/warmup 与 ASR/TTS/LLM 推理统一纳入 heavy slot，互相排斥（默认）。
- VAD 不阻塞 native decode，decode 不阻塞 VAD。
- control 通道保证卸载与取消不被饱和的推理队列阻塞：active lease 的 unload 立即返回 conflict，不排队；cancel 信号绕过队列直达执行方；lease 释放在 control 通道完成，不依赖 heavy 任务结束。

## v1 容量边界

第一版固定一个 Worker、一个 heavy slot。`resources.heavy_slots` 只接受 1；多 Worker 进程池或单进程多 slot 都需要单独验证（native 线程、内存、IPC 公平性）并新增 ADR 后才能启用。

优先级：交互 final/ASR > 批处理 > preview；同一 session 内按顺序处理，跨 session 公平轮转；aging 防止批处理无限饥饿。取消未执行任务并归还预算；执行中 native 可能不可中断，保持 lease 直到实际结束或进程死亡，不能提前释放 slot。

## 超时

动态超时：`deadline = base + per_* × 音频秒数`，上限 `max`。全部为待验证初值。

| 超时 | 公式 | Eco 初值 | 理由 |
|---|---|---|---|
| queue_wait | base + per_ahead_audio_second × 排在前面任务的音频秒数 | 5s + 1.0s/s，max 300s | 系数 1.0 对应 RTF 1.0；max 覆盖 admission 上界（8 段 × 30s），保证已准入音频不会仅因排队超时被丢弃 |
| model_load | 固定 | 10s（max 60s） | 不含懒加载触发前的等待 |
| warmup | 固定 | 10s | 失败标 MODEL_NOT_READY |
| decode | base + per_audio_second × 段音频秒数 | 2s + 1.5s/s，max 60s | 1.5s/s 约为容量门槛 RTF 0.8 的两倍：正常慢解码不误杀，真实卡死仍能被发现；max 60s 是安全网上限（max_segment=30s 时实际最大 47s） |
| finish_drain | base + per_audio_second × Finish 时剩余已准入音频秒数 | 2s + 1.5s/s，max 15m | max 15m ≈ max_session_duration × 1.5 + base（10min 会话实际 902s） |
| session_idle | 固定 | 30s | 无新音频 |
| session_max | 固定 | 10m | |
| cancel_grace | 固定 | 2s | 超时后标记任务失败并终止 worker |

规则：排队超时的任务尚未进入 native，直接取消并归还预算；执行中超时按 cancel_grace 处理；调用方 context 到期只停止等待，不等于取消。长时间会话的 Finish 等待可能达到分钟级（10min 音频在 RTF 0.8 下解码约 8min，硬上限 15m），客户端应使用自己的 context deadline 并把"停止等待"与"取消"区分开。

另有三个固定时限定义在别处：`runtime.handshake_timeout` 10s、`runtime.shutdown_grace` 5s（WORKER.md）、`resources.slow_consumer_timeout` 2s（CORE-SDK.md）。

## 音频预算：Ownership、Lease、Global Byte Budget

- **Ownership**：调用方拥有输入 buffer，直到 Feed/写入返回；返回即表示已复制。之后 buffer 归 session 所有且 immutable。段闭合后转为 `BufferLease` 交给 scheduler；decode 完成且结果提交后释放；cancel、失败、worker 丢失时释放。
- **Lease**：每个 lease 记录 bytes、sample 区间、owner；预算释放与 lease 释放一一对应。测试断言"活跃 lease 数 × bytes == 已预留预算"，无泄漏、无重复释放。
- **原子预留**：准入时先按最坏表示预留（ring + 必要副本），成功后才复制输入；预留失败返回 BACKPRESSURE 或 RESOURCE_EXHAUSTED，不消费音频，不部分预留。

统计类别与 Eco 最坏情况（Worker 拓扑，每段都是满 30s 的极端情形；Embedded 无 IPC 副本）：

| 类别 | 位置 | 计量 | 最坏值 |
|---|---|---|---|
| 会话 ring（pre-roll + 未提交语音） | 父进程 | 16k float32，64KB/s | 4 × 30s = 7.68MB |
| 入口 PCM16 副本（待转发） | 父进程 | 32KB/s | 4 × 30s = 3.84MB |
| pending 段（已入队未解码） | worker 队列 | PCM16，32KB/s | 8 × 30s = 7.68MB |
| in-flight 解码输入 | worker | PCM16 + float32，96KB/s | 1 × 30s = 2.88MB |
| provider 内部副本 | native | `provider_copy_factor` × in-flight | 2.88MB（系数 1.0，待 G00B 实测） |
| 合计 | | | ≈ 24.96MB ≤ 33.55MB（32MiB，余量约 26%） |

`max_segment` 计入 pre-roll（段样本包含前置音频），因此单会话 ring 上限等于 `max_segment` = 30s，不存在"30s 段 + 400ms 前置超出 ring"的情况。每会话音频上限 `resources.max_session_audio_bytes` = 4,800,000 bytes = ring 1.92MB + 入口 PCM16 副本 0.96MB + 2 个 pending 段 1.92MB；4 会话合计 19.2MB，加 in-flight 与 provider 副本 5.76MB 正好等于上表合计 24.96MB。REST/Embedded 路径没有 IPC 副本，"入口 PCM16 副本"与 worker 侧 pending 不适用，占用低于上表。`provider_copy_factor` 是唯一未知的量：sherpa-onnx 内部是否复制输入、复制几份，由 G00B 实测后校准；校准前预算按 1.0 预留。

Admission 按任务数、总音频 bytes、每会话 bytes、最大会话数、deadline 原子预留。默认 4 active sessions、8 pending segments（每会话最多 2 个 pending）、全局 32MiB 音频预算、单会话 ring 30s。达到上限时依次：关闭 preview → 触发 adaptive chunking → BACKPRESSURE；不得靠无界 goroutine 排队。

## 自适应切片状态机

输入：`rtf_ewma`（最近 2–5 段 EWMA）、`pending_audio`（已入队 + in-flight 音频秒数）、`queue_age`（最老 pending 任务年龄）、`buffer_util`（全局音频预算使用率）。全部阈值待 G00B 实测。

| 状态 | 进入条件（任一满足） | 行为 | 退出条件（全部满足且连续 3 段） |
|---|---|---|---|
| NORMAL | 默认 | 按 silence_end 正常切片；preview 按配置 | — |
| DEGRADED | rtf_ewma > 0.8 连续 2 段；pending_audio > 15s；queue_age > 3s；buffer_util > 0.6 | 关闭 preview；合并尚未入队的相邻未提交片段（仍受 max_segment 约束）；不修改已 final 文本 | rtf < `rtf_recover`、pending < `pending_audio_recover_normal`、queue_age < `queue_age_recover_normal`、buffer < `buffer_util_recover_normal` → NORMAL |
| OVERLOADED | rtf_ewma > 1.0 连续 2 段；pending_audio > 30s；queue_age > 8s；buffer_util > 0.85 | 拒绝新会话与新音频（BACKPRESSURE，retryable）；WS 发错误并结束会话；REST 返回 429 + Retry-After；不静默丢样本；已准入任务继续排空 | rtf < `rtf_recover`、pending < `pending_audio_recover_degraded`、queue_age < `queue_age_recover_degraded`、buffer < `buffer_util_recover_degraded` → DEGRADED |

进入阈值与恢复阈值都在 `configs/eco.yaml` 的 `adaptive` 下配置。状态切换后至少保持 `min_dwell`（5s），恢复需要连续 `recover_consecutive`（3 段）满足，避免抖动。状态变化写入指标与日志（只记录状态与触发条件，不含文本）。

## 资源 profile

| profile | ASR / VAD / TTS / LLM threads | heavy_slots | model idle |
|---|---|---|---|
| eco | 1 / 1 / 1 / 1 | 1 | 180s |
| balanced | 2 / 1 / 2 / 2 | 1 | 300s |
| performance | 4 / 1 / 4 / 4 | 1 | 300s |

LLM 在所有 profile 默认关闭。CPU 线程数不是硬 CPU quota，GOMAXPROCS 不限制 native threads；nice 为可选软调度。监测进程 RSS/CPU、RTF、queue depth、native model residency；macOS memory pressure 可作为未来能力，不能伪装精确内存预算。卸载顺序：LLM → TTS → ASR；永不卸载 active lease。

## Metrics（低基数 labels）

`voxkite_sessions_active`, `voxkite_queue_depth`, `voxkite_audio_buffer_bytes`, `voxkite_audio_budget_reserved_bytes`, `voxkite_inference_seconds`, `voxkite_rtf`, `voxkite_model_load_seconds`, `voxkite_worker_restarts_total`, `voxkite_errors_total`, `voxkite_cleanup_fallback_total`, `voxkite_adaptive_state`, `voxkite_timeouts_total`（按类型）, process RSS/CPU（平台支持时）。不用 session/user/transcript 作 label。指标默认本地或管理员访问。
