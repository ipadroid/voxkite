# 音频处理与实时分段

## 输入契约

REST 第一版仅接受 RIFF/WAVE PCM16（单声道或双声道，8–48kHz）；WS/IPC 音频固定 16kHz mono PCM16 little-endian；SDK 可接受 PCM16 或 finite float32 [-1,1]，按会话 format 固定。拒绝 NaN/Inf、非对齐、异常 WAV chunk、超限长度、格式中途变化；无权访问服务器文件路径。两个相互独立的上限：HTTP body 32MiB、解码后音频时长 10min（有效时长表见 API.md）。REST 文件路径流式解析进会话 ring，不整体物化文件，内存峰值由全局音频预算决定，与上传大小无关。浏览器用 AudioWorklet，采集端按协议重采样；CLI 麦克风库在 G00A 验证（优先简单原生 backend，如 malgo 候选），无权限给可读错误，不阻塞文件识别。

内部 float32 mono 16kHz；PCM16 除以 32768；立体声用 float32 平均避免整数溢出；有状态抗混叠重采样，跨 frame 保存滤波状态/相位，flush 末尾。20ms 建议帧 = 320 samples = 640 bytes；允许 10–100ms，VAD 自己按模型要求的 window size 重组，不能将传输帧当模型窗口。所有 offset 用 int64 sample index；区间 [start,end)。

## Buffer Ownership 与 Lease

- 调用方拥有输入 buffer，直到 Feed/写入返回；返回即表示已复制，之后调用者可复用。
- 复制后的 buffer 归 session 所有，immutable after handoff。
- 段闭合后转为 `BufferLease` 交给 scheduler（记录 bytes、sample 区间、owner）；decode 完成且结果提交后释放；cancel、失败、worker 丢失时释放。
- 预算预留先于复制，原子预留（见 SCHEDULER.md）；预留失败返回 BACKPRESSURE 或 RESOURCE_EXHAUSTED，不消费音频，不部分预留。
- 测试断言：活跃 lease 的 bytes 之和等于已预留预算；sample 守恒（accepted = 静音丢弃 + 有效段 + 剩余缓冲）。

## 参考默认参数（待 G00B 验证）

| 参数 | Eco 初值 | 解释 |
|---|---:|---|
| VAD enter/exit | 0.5 / 0.35 | 仅 custom 分段且 provider 支持相应能力时有效；不支持时采用其可用参数，不伪造概率 |
| min_speech | 250ms | 过短片段默认丢弃；显式 Finish 可保留有声短词 |
| silence_end | 600ms | 语句停顿切片 |
| pre_roll | 400ms | 保存句首之前音频 |
| max_segment | 30s | 非流式最大解码长度；计入 pre-roll（段样本包含前置音频），因此 ring 上限 = max_segment |
| max_session | 10min | 本地初值，可配置，长文件另走有界流式解析 |
| 单会话 ring | 30s | 未提交音频上限 |
| pending 段 | 8 segments（每会话最多 2） | 任务数量上限；字节上限由全局预算与每会话上限决定 |
| 每会话音频上限 | 4.8MB | ring + 入口副本 + 2 个 pending 段（`resources.max_session_audio_bytes`） |
| 全局音频预算 | 32MiB | ring + pending + in-flight + 必要副本 |

16k PCM16 每秒 32KB；float32 每秒 64KB。30s 单会话 ring float32 约 1.92MB，入口 PCM16 副本约 0.96MB。全局预算的统计类别与最坏情况算术见 SCHEDULER.md。

## Segmenter 状态机

IDLE（ring 保存最近 pre_roll）→ CANDIDATE（连续语音确认）→ SPEECH（收集）→ TAIL（静音累计）→ emit segment → IDLE。若 TAIL 中恢复语音，回 SPEECH；停顿满阈值时选择边界，按唯一 sample offset 消费。Finish flush 所有未提交有效语音，禁止只因未达到 silence_end 而漏掉末尾。纯静音不调用 ASR。

每个 session 只有一个分段权威：custom（本状态机）或 native（provider 产段，见 ASR-VAD.md）。native 模式下本状态机只负责 max_segment 强制切分与样本区间记账，不重复做 endpoint 判定。

强制切片：达到 max_segment 时在最后约 1s 已缓冲区寻找最小短窗 RMS（例如 20ms），选择合法边界；找不到低能量则硬切。消费区间不重叠，下一段从 cut 开始；pre_roll 仅用于未提交音频，避免重复文本。首版不引入跨段 overlap；之后如启用上下文重叠，必须独立标记 context_range、测试去重。

## 自适应策略（三态）

输入为 `rtf_ewma`、`pending_audio`、`queue_age`、`buffer_util`；阈值与恢复条件见 SCHEDULER.md 与 `configs/eco.yaml`（全部待 G00B 实测）。

- **NORMAL**：按 silence_end 正常切片。
- **DEGRADED**：关闭 preview；不因每次短停顿产生新任务，合并尚未入队的相邻未提交片段直到上限（仍保留 max_segment）；只合并未提交区间，不修改已 final 文本。
- **OVERLOADED**：拒绝新会话与新音频，返回 BACKPRESSURE（retryable）；WS 发错误并结束会话，REST 返回 429 + Retry-After；不静默丢样本，不无限缓存。已准入任务继续排空。

状态切换有 `min_dwell`，恢复需连续 `recover_consecutive` 段满足恢复水位，避免抖动。

## 分段与真正流式

SenseVoice：每段完成一次 Decode，输出 segment final。P2 可加 provisional preview（默认关闭），只能对应未 final 的同 segment_id，revision 递增，最终文本替换 provisional 而非追加。预览可丢、最终结果不可丢；不反复整段重解码。真正 streaming provider 使用自己的 online state/endpoint，以同一事件协议输出。

## 测试

PCM 极值、损坏 WAV、跨 chunk resample 等价、frame 不对齐、纯静音、短词、尾部 flush、30s 强制切分、候选语音恢复、跨段不重叠、慢消费者、断连、超时、队列满、随机帧分割 property test；验证 accepted samples 在静音丢弃/有效段/剩余缓冲三类中的守恒，禁止丢失 speech 区间。测 1h synthetic stream 的常驻内存趋势（不要求单会话超过配置限额）。

v0.2 新增：lease 与预算守恒（无泄漏、无重复释放）、原子预留失败不消费音频、自适应三态迁移与 min_dwell/recover 行为、动态超时按音频长度计算、native 与 custom 分段唯一性（只有一条路径产生 segment）。
