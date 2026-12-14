# PRD：范围、用户故事、非目标

## 产品定位

Voxkite 为已有业务提供语音能力，不负责完整语音助手业务逻辑、系统全局快捷键、剪贴板注入、业务知识库或英语评分。提供 Go SDK、CLI、隔离 Worker、本地共享 daemon 与远程 Server。

| 场景 | 接入 | 最小体验 |
|---|---|---|
| Fleetkite 桌面 | Worker SDK | 按住说话、松开提交；中英技术术语；禁止自动执行语音运维命令 |
| Wordy Web/H5/平板 | HTTP/WS | 上传音频/实时识别；保留原始学生回答；TTS 有声阅读 |
| AI 桌面助手 | Daemon/Remote | 多应用共享模型；纠错可选；本机隐私 |
| ESP32-S3 | WS Server | 16k 单声道 PCM；设备断开可重建会话；设备端不跑模型 |

## Must / Should / Later

Must（P0–P3）：WAV PCM16 与实时 PCM；SenseVoice 多语；Silero VAD；按停顿/最大长度切分；统一 session/events；Raw/Fast 文本；低资源默认；安全模型缓存；Worker 超时/崩溃恢复；REST/WS；纯 Go Remote；可重复测试。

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

## 非目标及发布门槛

不承诺 100% 识别准确、零延迟、所有机器不卡顿、所有 OpenAI 音频 API 完全兼容。Intel Mac 2020 i5/16GB 为本地性能验证机；真实基准不达标应降低线程、改模型/策略或关闭可选功能，而不是隐藏失败。发布平台矩阵按实测分级；其他平台未测试不可声明正式支持。
