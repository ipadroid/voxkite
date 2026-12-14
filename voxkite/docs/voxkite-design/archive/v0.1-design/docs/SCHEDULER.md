# Scheduler / Resource Manager

重推理任务：ASR decode、TTS synthesis、LLM rewrite（外部进程也纳入同一逻辑 slot）；VAD 为轻量任务独立受限；模型 load/warmup 与重推理互斥（默认）。采用一个 worker slot，队列 bounded，按 session 内顺序处理，跨 session 公平轮转；交互 final/ASR 优先，批处理次之，preview 最低；设 aging 防止批处理无限饥饿。取消未执行任务并归还预算；执行中 native 可能不可中断，保持 lease 直到实际结束/进程死亡，不能提前释放 slot。

Admission：按任务数、总音频 bytes、每会话 bytes、最大会话数、deadline；原子预留，拒绝不消费音频。默认 4 active sessions、8 pending segments、全局 16MiB 音频预算（包括队列/副本，需按真实 accounting 校准）、60s/session buffer。达到上限先关闭 preview，触发 adaptive chunking，然后 BACKPRESSURE；不得靠无界 goroutine 排队。Deadline 分 queue wait、decode、session；排队超时不调用 native。交互默认 decode deadline 15s，long chunks 允许按音频长度配置上限，G00 验证。

资源 profile：eco ASR=1/VAD=1/TTS=1/LLM=1，parallel=1，idle=180s；balanced 2/1/2/2, parallel=1, idle=300s；performance 4/1/4/4, parallel 默认仍 1，验证后可选 2。LLM 全部 profile 默认关闭。CPU 线程数不是硬 CPU quota，GOMAXPROCS 不限制 native threads；nice 为可选软调度。监测进程 RSS/CPU、RTF、queue depth、native model residency；macOS memory pressure 可作为未来能力，不能伪装精确内存预算。优先卸载 LLM，再 TTS，再 ASR；永不卸载 active lease。

Metrics（低基数 labels）：`voxkite_sessions_active`, `voxkite_queue_depth`, `voxkite_audio_buffer_bytes`, `voxkite_inference_seconds`, `voxkite_rtf`, `voxkite_model_load_seconds`, `voxkite_worker_restarts_total`, `voxkite_errors_total`, `voxkite_cleanup_fallback_total`, process RSS/CPU（平台支持时）。不用 session/user/transcript 作 label。指标默认本地或管理员访问。
