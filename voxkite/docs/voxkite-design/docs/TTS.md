# TTS（P5）

首选 Kokoro ONNX（具体语言/voice/模型文件由 G00A/G23 验证）；通过 sherpa-onnx Go TTS API 或经过验证的独立 provider 封装。模型许可证、语音许可及样本格式必须锁定。TTS 输入：text、model、voice、speed、format；输出 AudioStream、实际 sample rate/channels、可选 chunk index。不要假定模型输出为 16kHz（ASR 输入与 TTS 输出分开）；WAV 输出需要正确长度，HTTP 可先合成有界 buffer 或生成临时文件后传输，不伪造 streaming WAV header。

TTS 合成属于 heavy slot，与 ASR decode、LLM rewrite、模型 load/warmup 互斥；取消与卸载走 control 通道（见 SCHEDULER.md）。

长文策略：按段落/句子及 provider token 上限切分，保护小数、缩写、URL；按顺序合成，限制每 chunk 和总字符数，拼接时可配置短静音；缓存可选、默认无（如启用以 model version/voice/speed/text hash 为 key，隐私隔离）。支持取消、背压、并发 slot，禁止每句加载模型。实时播放 frame 可通过 WS capability 扩展，先交付 REST WAV 文件生成。

Wordy 特别处理：单词、句子、长文使用不同 profile；针对 Kokoro 慢速发音出现附加音节的已知实际现象建立回归集（thing/use/bread/buy/each/water/need/sell/share/shopping list/win），先 normal speed 合成，再用不改变音高的 time-stretch 做慢速播放（算法/库 G23 评估）；不要自动给孤立单词添加冠词。人工试听和频谱/时长检查，不承诺 ASR 自动验收可替代人工发音判断。

验收：正确 voice/speed/format，空文本报错，非法 voice 拒绝，多句顺序，取消/长文上限，WAV header 可读，输出 rate 正确，线程/资源共享，人工回归试听。
