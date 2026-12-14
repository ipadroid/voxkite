# native-contract.md — Native 相关契约冻结（G02N）

设计任务 G02N：把 G00A 实测到的 native 行为冻结为契约取值。证据见
`evidence/G00A-1.md` ~ `evidence/G00A-3.md` 与 `docs/upstream-lock.md`。
本文件是 `providers/sherpa` 适配器与 `internal/segmenter` 的唯一依据；
与实测不符时以实测为准，并在此文件与 ADR 记录中同步修改。

## 1. 依赖版本

| 项 | 冻结值 |
|---|---|
| Go binding | `github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.3` |
| import path | `github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx` |
| 平台模块（动态库） | `github.com/k2-fsa/sherpa-onnx-go-macos/v2 v2.0.3`（另有 linux / windows 模块，未实测） |
| 链接方式 | 模块内 `build_darwin_amd64.go` 的 cgo 指令；rpath 指向 module cache 绝对路径 |
| Go toolchain | `go1.27.4`（G00A 确认） |

## 2. SenseVoice（`sensevoice-int8`）模型能力

`speech.ModelCapabilities` 取值：

| 字段 | 值 | 依据 |
|---|---|---|
| `Task` | `asr` | — |
| `Streaming` | `offline` | 只有 `OfflineRecognizer`；实测为整段解码 |
| `Languages` | `auto`, `zh`, `en`, `ja`, `ko`, `yue` | 实测 5 个上游样例的 `Lang` 标签 |
| `ITN` | `true` | `SenseVoice.UseInverseTextNormalization` |
| `ContextPrompt` | `false` | 配置结构无对应字段 |
| `Timestamps` | `none` | `Tokens` / `Timestamps` 未观察到非空 |
| `Translation` | `false` | — |
| `SampleRates` | `[16000]` | 模型输入采样率；其他采样率需先重采样 |
| `Devices` | `[cpu]` | `Provider = "cpu"` |

结果字段映射（`asr.SegmentResult`）：

- `Text` ← `OfflineRecognizerResult.Text`。v2.0.3 实测该字段不含 `<|...|>` 标签前缀；
  适配器仍必须防御性剥离 `<|...|>` 片段，并有测试覆盖。
- `Language` ← `Lang` 字段去掉 `<|` `|>` 后的值（如 `<|zh|>` → `zh`）；为空则省略。
- `Emotion` / `Event` / `Tokens` / `Timestamps` **不外露**：设计要求无可靠输出必须省略。
- `StartSample` / `EndSample` 由 pipeline 按输入 buffer 填写，模型不提供。

解码调用序列：`NewOfflineRecognizer` → `NewOfflineStream` → `AcceptWaveform(rate, samples)`
→ `Decode(stream)` → `GetResult()`；对象由创建者用 `DeleteOfflineRecognizer` /
`DeleteOfflineStream` 释放。

## 3. Silero VAD（`silero-vad`）能力

`speech.VADCapabilities` 冻结取值：

| 字段 | 值 | 依据 |
|---|---|---|
| `FrameProbability` | `false` | 绑定只暴露 `IsSpeech() bool` |
| `SpeechDetection` | `true` | `AcceptWaveform` 后 `IsSpeech()` |
| `NativeSegmentation` | `true` | `IsEmpty()` / `Front()` / `Pop()` |
| `ConfigurableExitThreshold` | `false` | 只有一个 `Threshold` |
| `WindowSamples` | `512` | 其他值被 ONNX Runtime 拒绝（native 异常，进程 SIGABRT） |
| `SampleRate` | `16000` | 模型只保留 16 kHz 分支 |

SPI 映射：

| `vad.VADSession` | sherpa-onnx |
|---|---|
| `Feed` | `AcceptWaveform(samples)`（每次一个 window，512 样本） |
| `Process` | `AcceptWaveform` + `IsSpeech()`，每个 window 产生一个 `VADFrame`（`Probability` 为 nil） |
| `Flush` | `Flush()` |
| `NextSegment` | `IsEmpty()` 为真 → `vad.ErrNoSegment`；否则 `Front()` + `Pop()` |
| `Reset` | `Reset()` / `Clear()` |

`VADSegment`：`StartSample` ← `SpeechSegment.Start`（绝对样本偏移，不是窗口整数倍）；
`EndSample` = `Start + len(Samples)`；native 段都是语音段（`Speech = true`），没有静音段。

配置映射（`vad.VADConfig` → `SileroVadModelConfig`）：

| Voxkite | sherpa-onnx | 说明 |
|---|---|---|
| `EnterThreshold` | `Threshold` | 单一阈值 |
| `ExitThreshold` | — | **忽略**；native 与 custom 模式都没有迟滞 |
| `MinSpeech` | `MinSpeechDuration`（秒） | |
| `SilenceEnd` | `MinSilenceDuration`（秒） | |
| `MaxSegment` | `MaxSpeechDuration`（秒） | 超过时上游临时提高阈值促成切分；segmenter 仍做强制切分 |
| `WindowSamples` | `WindowSize` | 必须为 512 |

`NewVoiceActivityDetector(&config, bufferSizeInSeconds)`：内部环形缓冲为
`bufferSizeInSeconds × 16000` 样本，必须 ≥ 最长语音段，否则持续告警 overflow。
**冻结取值：`bufferSizeInSeconds = 2 × max_segment + 5`**（max_segment 30s → 65s）。

## 4. 分段解析规则（`vad.segmentation`）

按 `Voxkite-design/docs/ASR-VAD.md` 的优先级，Silero VAD 下：

| 配置 | 结果 |
|---|---|
| `auto` | `native`（`NativeSegmentation` 命中） |
| `native` | `native` |
| `custom` | `custom`：用 `Process` 的逐帧 bool，单阈值，无 enter/exit 迟滞 |

native 模式下 segmenter 只做两件事：样本区间记账与 `max_segment` 强制切分；
不做 pre-roll、不重跑 endpoint 判定。

## 5. 未冻结 / 未实测

- Kokoro TTS：voice 清单、采样率、许可、API（G00A-6）。
- 麦克风采集库（G00A-5）。
- `provider_copy_factor`（G00B）。
- macOS arm64 / Linux / Windows 上的运行行为（G00C / G27）。
- Silero VAD 在非 16 kHz 输入下的行为。
- SenseVoice 许可的商用结论（法务确认，见 `docs/COMPATIBILITY.md` 缺口 1）。

## macOS 本地 Parakeet

可从指定的本地归档调用 `voxkite models import <archive> --model parakeet-tdt-0.6b-v3-int8`。
命令和运行服务须使用同一 catalog 与模型缓存。以 `models.local_parakeet: true` 开启本地推理，
用 `asr.itn: false` 关闭不支持的 ITN，然后在转写请求中设置 `model=parakeet-tdt-0.6b-v3-int8`
和 `language=en`。默认请求仍使用 SenseVoice；本地开关也适用于 macOS Embedded 和 Worker 的
音频 HTTP 路由。Parakeet 当前只声明英文离线识别，不支持在线真流式、ITN 和时间戳。模型必须已
通过本地导入与校验，Catalog 的下载和分发状态不变。完整复验见 [S14-07](../evidence/S14-07.md)。

## macOS Worker 托管改写

配置 `text.cleanup.enabled: true`、`provider: llamacpp` 并省略 `endpoint` 时，
macOS Worker 通过独立本地 owner 管理 llama-server。Smart 转写和独立 Rewrite 共用 Worker
重任务槽。首次请求加载模型，空闲期限到达或 Worker 退出时关闭 owner 的 lifeline。
外部 endpoint 仍由调用者管理。详见 [S06-02P](../evidence/S06-02P.md)。
