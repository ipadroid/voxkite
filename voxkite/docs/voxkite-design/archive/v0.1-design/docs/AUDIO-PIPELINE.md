# 音频处理与实时分段

## 输入契约

REST 第一版仅接受 RIFF/WAVE PCM16（单声道或双声道，8–48kHz）；WS/IPC 音频固定 16kHz mono PCM16 little-endian；SDK 可接受 PCM16 或 finite float32 [-1,1]，按会话 format 固定。拒绝 NaN/Inf、非对齐、异常 WAV chunk、超限长度、格式中途变化；无权访问服务器文件路径。浏览器用 AudioWorklet，采集端按协议重采样；CLI 麦克风库在 G00 验证（优先简单原生 backend，如 malgo 候选），无权限给可读错误，不阻塞文件识别。

内部 float32 mono 16kHz；PCM16 除以 32768；立体声用 float32 平均避免整数溢出；有状态抗混叠重采样，跨 frame 保存滤波状态/相位，flush 末尾。20ms 建议帧 = 320 samples = 640 bytes；允许 10–100ms，VAD 自己按模型要求的 window size 重组，不能将传输帧当模型窗口。所有 offset 用 int64 sample index；区间 [start,end)。

## 参考默认参数（待 G00 验证）

| 参数 | Eco 初值 | 解释 |
|---|---:|---|
| VAD enter/exit | 0.5 / 0.35 | 若第三方仅暴露 speech bool，不伪造概率，采用其可用参数 |
| speech_min | 250ms | 过短片段默认丢弃；显式 Finish 可保留有声短词 |
| silence_end | 600ms | 语句停顿切片 |
| pre_roll | 400ms | 保存句首之前音频 |
| max_segment | 30s | 非流式最大解码长度 |
| max_session | 10min | 本地初值，可配置，长文件另走有界流式解析 |
| buffer / queue | 60s 音频 / 8 segments | 分别设置 sample/bytes/任务数量上限 |

16k PCM16 每秒 32KB；float32 每秒 64KB。60s 单会话 float32 约 3.84MB，不包含模型、重采样和其他副本。总资源还要限制所有会话的字节数。

## Segmenter 状态机

IDLE（ring 保存最近 pre_roll）→ CANDIDATE（连续语音确认）→ SPEECH（收集）→ TAIL（静音累计）→ emit segment → IDLE。若 TAIL 中恢复语音，回 SPEECH；停顿满阈值时选择边界，按唯一 sample offset 消费。Finish flush 所有未提交有效语音，禁止只因未达到 silence_end 而漏掉末尾。纯静音不调用 ASR。

强制切片：达到 max_segment 时在最后约 1s 已缓冲区寻找最小短窗 RMS（例如 20ms），选择合法边界；找不到低能量则硬切。消费区间不重叠，下一段从 cut 开始；pre_roll 仅用于未提交音频，避免重复文本。首版不引入跨段 overlap；之后如启用上下文重叠，必须独立标记 context_range、测试去重。

## 自适应策略（P2）

RTF = decode_wall_ms / segment_audio_ms；记录最近 2–5 段 EWMA。连续 2 次 RTF > 1 或队列接近满时进入 backlog mode：不因每次短停顿产生新任务，合并尚未入队的相邻片段直到上限（仍保留 max_segment），减少重复推理。只允许合并未提交区间，不修改已 final 文本。若 RTF 连续 3 次 < 0.7 且队列低水位则恢复；参数待实测。若持续跟不上，返回 BACKPRESSURE；WS 发错误并关闭/结束，不静默丢样本，不无限缓存。可选 preview 任务在高负载时最先取消。

## 分段与真正流式

SenseVoice：每段完成一次 Decode，输出 segment final。P2 可加 provisional preview（默认关闭），只能对应未 final 的同 segment_id，revision 递增，最终文本替换 provisional 而非追加。预览可丢、最终结果不可丢；不反复整段重解码。真正 streaming provider 使用自己的 online state/endpoint，以同一事件协议输出。

## 测试

PCM 极值、损坏 WAV、跨 chunk resample 等价、frame 不对齐、纯静音、短词、尾部 flush、30s 强制切分、候选语音恢复、跨段不重叠、慢消费者、断连、超时、队列满、随机帧分割 property test；验证 accepted samples 在静音丢弃/有效段/剩余缓冲三类中的守恒，禁止丢失 speech 区间。测 1h synthetic stream 的常驻内存趋势（不要求单会话超过配置限额）。
