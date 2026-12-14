# ASR / VAD Provider 实现规范

首个模型：`sensevoice-int8` → sherpa-onnx 官方 ONNX INT8 2024-07-17，model.int8.onnx + tokens.txt（实际文件清单由 G00A 检查）。Silero VAD 官方 ONNX；VAD model 版本、window size、支持阈值及 native API 由 G00A 锁定。官方 Go package 声称支持 macOS x86_64/arm64，但本设备运行、具体版本链接与动态库打包必须真实验证（G00A/G00C）。各项兼容状态见 `docs/COMPATIBILITY.md`。

- 在 providers/sherpa 维护所有外部类型映射，不向公共接口泄漏 sherpa 对象。通过官方 Go example 及 go doc 验证 import path、config 字段、构造/Decode/GetResult/释放 API，不能按聊天示例硬编码未知符号。
- CPU provider，ASR 1 thread 默认、VAD 1 thread；provider 初始化时验证配置，ITN 只有支持时启用；语言 `auto` 或显式 zh/en/ja/ko/yue（能力以模型为准）。
- Offline model shared under scheduler；每次 Decode 创建 offline stream，defer release；避免每段重新创建 model。VAD 状态每 session 独立，不共享隐状态；VAD model/native resources 是否能共享按 API 实测决定，不能假定。
- 预热使用短的无隐私 fixture，不向外发布 transcript；warmup 失败标 MODEL_NOT_READY，释放句柄；测冷启动与预热后延迟。
- `context_prompt`、hotwords、emotion、language metadata、token timestamps 仅在该 provider 明确支持才填；不支持则 ErrUnsupported 或明确警告，不给伪造 confidence。
- 无声音返回成功空结果；provider crash 由 Worker 处理；unexpected native nil / invalid result 转 INTERNAL。
- native 对输入音频的内部复制倍数（`provider_copy_factor`）由 G00B 实测，用于校准全局音频预算。

## VAD SPI 能力与分段权威

`VADCapabilities`（定义见 CORE-SDK.md）决定分段方式。`vad.segmentation` 显式设为 `native` 或 `custom` 时直接采用（provider 不具备相应能力则返回 ErrUnsupported）；设为 `auto` 时按下列顺序取第一个满足的条件，解析结果写入 `session.created`，运行期不可切换：

| 顺序 | 能力 | segmentation | 行为 |
|---|---|---|---|
| 1 | FrameProbability=true | custom | 逐帧概率 + enter/exit 迟滞；ConfigurableExitThreshold=false 时 enter=exit=单一阈值，TAIL 静音计数实现 silence_end |
| 2 | NativeSegmentation=true | native | 使用 provider 产出的闭合段；min_speech / silence_end / pre_roll 交给 provider 的对应参数；内部 segmenter 只做 max_segment 强制切分与样本区间记账 |
| 3 | SpeechDetection=true | custom | 逐帧 bool；单阈值；TAIL 静音计数实现 silence_end 与 min_speech |
| — | 以上都不满足 | — | ErrUnsupported；不允许静默降级为"无 VAD"或固定时长切分 |

`auto` 优先 custom（FrameProbability）：自研状态机对 pre-roll、强制切分与样本记账有完全控制；只有拿不到逐帧信息时才退回 native。

规则：

- 每个 session 只有一个分段权威。native 模式下禁止再跑 custom endpoint 判定；custom 模式下禁止调用 `NextSegment`。测试断言只有一条路径产生 segment。
- 能力以 G00A 锁定的 API 为准。调查时常见的候选字段（threshold、min_silence、min_speech、window size 等）只是线索，不得写进契约，也不得在未验证前假定存在。
- 概率不可得时不得伪造概率：只有 SpeechDetection 时就用 bool。
- 阈值语义（enter/exit、min_speech、silence_end、pre_roll，配置键见 `configs/eco.yaml` 的 `vad`）在 native 与 custom 两种模式下的映射必须在 G06 的 evidence 中写清。

## 未来 Provider

Whisper/Parakeet、在线 Zipformer 和 transcribe.cpp 作为独立 adapter。ONNX 与 GGUF 不能混用。对比相同语料、线程、量化精度和 RTF；不假定 GGML 必然比 ONNX 快。真流式模型复用 Session 契约但拥有 native stream state，online endpoint 可代替外部 VAD（显式 capability），不得两套切分同时生效。

## 上游参考

- https://github.com/k2-fsa/sherpa-onnx-go
- https://github.com/k2-fsa/sherpa-onnx-go-macos
- https://github.com/k2-fsa/sherpa-onnx/tree/master/go-api-examples
- https://k2-fsa.github.io/sherpa/onnx/sense-voice/pretrained.html
- https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx

链接是版本调查入口；下载源、checksum、许可证与 native ABI 在 G00A/G12 锁定。不得跳过模型完整性或许可审核。
