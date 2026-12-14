# PRD：范围、用户故事、非目标

## 产品定位

Voxkite 为已有业务提供语音能力，不负责完整语音助手业务逻辑、系统全局快捷键、剪贴板注入、业务知识库或英语评分。提供 Go SDK、CLI、隔离 Worker、本地共享 daemon 与远程 Server。

它不是简单封装 sherpa-onnx，也不是另一个普通的 ASR Server，而是一个能够管理多种语音模型、协调计算资源、隔离原生推理风险，并向各种应用提供统一语音能力的运行时。

| 场景 | 接入 | 最小体验 |
|---|---|---|
| Fleetkite 桌面 | Worker SDK（若应用在 macOS App Sandbox 内，需 G13 验证 UDS 可达性；不可达时改用 Embedded 或 HTTP/WS） | 按住说话、松开提交；中英技术术语；禁止自动执行语音运维命令 |
| Wordy Web/H5/平板 | HTTP/WS | 上传音频/实时识别；保留原始学生回答；TTS 有声阅读 |
| AI 桌面助手 | Daemon/Remote | 多应用共享模型；纠错可选；本机隐私 |
| ESP32-S3 | WS Server | 16k 单声道 PCM；设备断开可重建会话；设备端不跑模型 |

## 核心竞争力（设计北极星）

| 支柱 | 含义 | 主要设计支撑 |
|---|---|---|
| 低资源推理 | CPU 友好的运行时，Intel Mac 日常开发可用 | 单 heavy slot、32MiB 音频预算、自适应三态、动态超时、BENCHMARK 门槛 |
| 原生故障隔离 | native 崩溃只影响 Worker 与关联任务 | Worker 进程隔离、watchdog、重启退避、UDS / Named Pipe 传输 |
| 统一任务调度 | ASR / TTS / LLM / 模型加载共用一套资源协调 | 三条执行通道、lease、原子预留、公平与 aging |
| 多模型与引擎 | 可插拔 Provider，模型生命周期可管 | Provider SPI、Model Catalog 与许可门禁、兼容矩阵 |
| 本地隐私优先 | 默认离线、不落盘、不上云 | loopback + token、Host/Origin 校验、assessment 强制 raw |
| 统一接入方式 | SDK / CLI / Service 同一套语义 | 同一 contract suite、同一 wire 事件语义、纯 Go Remote Client |

设计修订与取舍不得削弱以上任何一项；新增能力若与某项冲突，需 ADR 说明。

## Must / Should / Later

Must（P0–P3）：WAV PCM16 与实时 PCM；SenseVoice 多语；Silero VAD；按停顿/最大长度切分；统一 session/events；Raw/Fast 文本；低资源默认；安全模型缓存与许可门禁；Worker 超时/崩溃恢复；REST/WS；纯 Go Remote；可重复测试；assessment 用途强制 raw；兼容性矩阵区分已验证与未验证。

Should（P4）：词典与项目词汇、可选轻量 LLM、用户 Agent adapter、失败原文回退、显式云端授权。小模型不是默认组件。

Later（P5）：Kokoro 合成与长文切分、真流式 ASR（按验证选择 Zipformer 等）、transcribe.cpp/Whisper provider、gRPC/MCP、更多音频格式。无性能证据前不选 GPU/分布式。

## 用户验收故事

- U1：安装模型后断网，识别中英文 WAV，输出 raw，能区分空音频与真实错误。
- U2：连续说 1 分钟，有停顿时显示分段结果，松开后 flush 最后一段，不重复/漏掉样本；不宣称 SenseVoice 有逐帧增量能力。
- U3：两个客户端共享 daemon；超出队列容量收到可重试错误，应用不会卡死；原生崩溃仅影响 Worker 及关联任务。
- U4：关闭功能/空闲后可以卸载模型；本地 LLM 关闭时不加载、不下载、不发请求。
- U5：学生朗读只能依据 raw ASR 及另行设计的评价模块；ASR 不能直接替代发音评分。
- U6：Fast 模式纠错可审计；Smart/Rewrite 失败回退到 Fast 或 Raw；从不替换 raw。
- U7：远程服务器未经授权无法访问音频接口/模型管理；默认不保存音频或文本。
- U8：assessment 用途的请求只得到 raw：任何后处理都不发生，请求非 raw mode 被明确拒绝（ASSESSMENT_POLICY），服务端从不自动提升 mode。
- U9：音频预算被原子预留：超限时返回可重试错误且不消费音频；已准入音频不因排队超时被静默丢弃。
- U10：文档与兼容矩阵中"已验证"的每一项都有 evidence 路径；未验证的平台、模型、Provider 不被声明为支持。

## 非目标及发布门槛

不承诺 100% 识别准确、零延迟、所有机器不卡顿、所有 OpenAI 音频 API 完全兼容。Intel Mac 2020 i5/16GB 为本地性能验证机；真实基准不达标应降低线程、改模型/策略或关闭可选功能，而不是隐藏失败。发布平台矩阵按实测分级；其他平台未测试不可声明正式支持。
