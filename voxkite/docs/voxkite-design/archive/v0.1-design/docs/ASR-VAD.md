# ASR / VAD Provider 实现规范

首个模型：`sensevoice-int8` → sherpa-onnx 官方 ONNX INT8 2024-07-17，model.int8.onnx + tokens.txt（实际文件清单由 G00 检查）。Silero VAD 官方 ONNX；VAD model 版本、window size、支持阈值及 native API 由 G00 锁定。官方 Go package 支持 macOS x86_64/arm64，但本设备运行和具体版本链接必须真实验证。

- 在 provider/sherpa 维护所有外部类型映射，不向公共接口泄漏 sherpa 对象。通过官方 Go example 及 go doc 验证 import path、config 字段、构造/Decode/GetResult/释放 API，不能按聊天示例硬编码未知符号。
- CPU provider，ASR 1 thread 默认、VAD 1 thread；provider 初始化时验证配置，ITN 只有支持时启用；语言 `auto` 或显式 zh/en/ja/ko/yue（能力以模型为准）。
- Offline model shared under scheduler；每次 Decode 创建 offline stream，defer release；避免每段重新创建 model。VAD 状态每 session 独立，不共享隐状态；VAD model/native resources 是否能共享按 API 实测决定，不能假定。
- 预热使用短的无隐私 fixture，不向外发布 transcript；warmup 失败标 MODEL_NOT_READY，释放句柄；测冷启动与预热后延迟。
- `context_prompt`、hotwords、emotion、language metadata、token timestamps 仅在该 provider 明确支持才填；不支持则 ErrUnsupported 或明确警告，不给伪造 confidence。
- 无声音返回成功空结果；provider crash 由 Worker 处理；unexpected native nil / invalid result 转 INTERNAL。

## 未来 Provider

Whisper/Parakeet、在线 Zipformer 和 transcribe.cpp 作为独立 adapter。ONNX 与 GGUF 不能混用。对比相同语料、线程、量化精度和 RTF；不假定 GGML 必然比 ONNX 快。真流式模型复用 Session 契约但拥有 native stream state，online endpoint 可代替外部 VAD（显式 capability），不得两套切分同时生效。

## 上游参考

- https://github.com/k2-fsa/sherpa-onnx-go
- https://github.com/k2-fsa/sherpa-onnx-go-macos
- https://github.com/k2-fsa/sherpa-onnx/tree/master/go-api-examples
- https://k2-fsa.github.io/sherpa/onnx/sense-voice/pretrained.html
- https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx

链接是版本调查入口；下载源、checksum、许可证与 native ABI 在 G00/G12 锁定。不得跳过模型完整性或许可审核。
