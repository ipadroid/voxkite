# upstream-lock.md — Native API、模型与工具链锁定（G00A）

本文件锁定 Voxkite 的 native 依赖版本、上游模型来源与校验值、以及实测到的
VAD API 能力。**所有结论都来自本机真实执行的命令**，原始输出见
`evidence/G00A-1.md` ~ `evidence/G00A-6.md`。没有实测到的项写 `unknown`。

- 锁定日期：2026-12-05（§9 麦克风采集库、§10 Kokoro TTS 于 2026-12-06 追加）
- 证据任务：G00A-1、G00A-2、G00A-3、G00A-4、G00A-5、G00A-6
- 目标平台：macOS amd64（Intel）

---

## 1. 环境

| 项 | 值 | 来源命令 |
|---|---|---|
| 内核 | `Darwin example-host.local 25.6.0 Darwin Kernel Version 25.6.0: Tue Aug 18 17:46:40 PDT 2026; root:xnu-12377.161.15.700.19~2/RELEASE_X86_64 x86_64` | `uname -a` |
| OS | `ProductName: macOS` / `ProductVersion: 26.7.1` / `BuildVersion: 25G241` | `sw_vers` |
| CPU | `Intel(R) Core(TM) i5-1038NG7 CPU @ 2.00GHz` | `sysctl -n machdep.cpu.brand_string` |
| 内存 | `17179869184`（16 GiB） | `sysctl -n hw.memsize` |
| Go | `go version go1.27.4 darwin/amd64` | `go version` |
| Xcode CLT | `/Library/Developer/CommandLineTools` | `xcode-select -p` |
| clang | `Apple clang version 21.0.0 (clang-2100.1.1.101)`，`Target: x86_64-apple-darwin25.6.0` | `clang --version` |
| 架构 | `x86_64` | `uname -m` |

---

## 2. sherpa-onnx-go 版本与 native 库获取方式

### 2.1 锁定版本

**锁定：`github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.3`**
（对应平台模块 `github.com/k2-fsa/sherpa-onnx-go-macos/v2 v2.0.3`）

选取过程（全部为实际执行结果）：

```
$ go list -m -versions github.com/k2-fsa/sherpa-onnx-go | tr ' ' '\n' | tail -6
v1.13.3
v1.13.4
v1.13.5
v1.13.6
v1.13.7
v1.13.8

$ go list -m -versions github.com/k2-fsa/sherpa-onnx-go/v2
github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.0 v2.0.1 v2.0.2 v2.0.3

$ go list -m -versions github.com/k2-fsa/sherpa-onnx-go-macos/v2
github.com/k2-fsa/sherpa-onnx-go-macos/v2 v2.0.0 v2.0.1 v2.0.2 v2.0.3
```

`github.com/k2-fsa/sherpa-onnx-go` 的 **GitHub Releases 页最新正式 Release 是
`v1.13.5`（published 2026-08-18）**：

```
$ curl -sS "https://api.github.com/repos/k2-fsa/sherpa-onnx-go/releases/latest" | ...
v1.13.5 2026-08-18T06:10:09Z
```

但 v1.x 线已被上游停止推进：`master` 分支 HEAD 就是 `v2.0.3` tag，
且 v2.0.3 与上游 C++ 项目同版本号并**已发布为 GitHub Release**：

```
$ git ls-remote --heads https://github.com/k2-fsa/sherpa-onnx-go master
e0bf3d65a2a0689acf35531621119703fb8ddcbd	refs/heads/master
$ git ls-remote --tags --refs https://github.com/k2-fsa/sherpa-onnx-go "refs/tags/v2.0.*"
e0bf3d65a2a0689acf35531621119703fb8ddcbd	refs/tags/v2.0.3
$ curl -sS "https://api.github.com/repos/k2-fsa/sherpa-onnx/releases/latest" | ...
v2.0.3 2026-11-22T10:53:37Z
```

上游 `go-api-examples` 当前也使用 v2 导入路径
`github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx`。

**结论**：锁定 v2.0.3。它是不可变 tag（非 `main` / `latest`）、与上游已发布的
C++ Release v2.0.3 同步、且是当前 master HEAD。
**注意**：`sherpa-onnx-go` 自身的 GitHub Releases 页仍停留在 v1.13.5，v2.0.3 只有
tag + Go proxy 版本；上游发布节奏由 C++ 仓库的 Release 承载。

### 2.2 native 库获取方式（**无需任何额外下载脚本**）

上游把预编译的动态库**直接放在平台模块内**，常规 `go mod download` 即得到：

```
$(go env GOMODCACHE)/github.com/k2-fsa/sherpa-onnx-go-macos/v2@v2.0.3/
├── build_darwin_amd64.go
├── c-api.h
├── lib/
│   ├── aarch64-apple-darwin/{libonnxruntime.dylib,libsherpa-onnx-c-api.dylib,libsherpa-onnx-cxx-api.dylib}
│   └── x86_64-apple-darwin/{libonnxruntime.dylib,libsherpa-onnx-c-api.dylib,libsherpa-onnx-cxx-api.dylib}
├── sherpa_onnx.go
└── go.mod
```

链接方式由 `build_darwin_amd64.go` 指定：

```go
//go:build darwin && amd64 && !ios
// #cgo LDFLAGS: -L ${SRCDIR}/lib/x86_64-apple-darwin -lsherpa-onnx-c-api -lonnxruntime -Wl,-rpath,${SRCDIR}/lib/x86_64-apple-darwin
```

`rpath` 指向 module cache 内的绝对路径，因此**开发期可直接运行**；
打包与签名另由 G00C 处理。

架构校验（`lipo -archs`）：

```
libonnxruntime.dylib        x86_64
libsherpa-onnx-c-api.dylib   x86_64
libsherpa-onnx-cxx-api.dylib x86_64
```

动态依赖（`otool -L libsherpa-onnx-c-api.dylib`）：

```
@rpath/libsherpa-onnx-c-api.dylib
/usr/lib/libSystem.B.dylib
@rpath/libonnxruntime.dylib
/usr/lib/libc++.1.dylib
```

### 2.3 import 路径与公开 API（以 module cache 源码为准）

- 导入路径：`github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx`
- ASR：`sherpa.OfflineRecognizerConfig` → `ModelConfig.SenseVoice{Model, Language, UseInverseTextNormalization}`、
  `ModelConfig.Tokens`、`FeatConfig{SampleRate, FeatureDim}`；`NewOfflineRecognizer` → `NewOfflineStream`
  → `stream.AcceptWaveform(rate, samples)` → `recognizer.Decode(stream)` → `stream.GetResult()`
- VAD：`sherpa.VadModelConfig{SileroVad, TenVad, SampleRate, NumThreads, Provider, Debug}`；
  `sherpa.SileroVadModelConfig{Model, Threshold, MinSilenceDuration, MinSpeechDuration, WindowSize, MaxSpeechDuration}`；
  `NewVoiceActivityDetector(&config, bufferSizeInSeconds)`；`AcceptWaveform` / `IsSpeech` / `IsEmpty` /
  `Front` / `Pop` / `Clear` / `Reset` / `Flush`
- WAV 读取：`sherpa.ReadWave(path) *Wave`（`Wave = GeneratedAudio`，字段 `Samples []float32`、`SampleRate int`）

### 2.4 许可

| 组件 | 许可 | 来源 |
|---|---|---|
| `sherpa-onnx-go/v2` | Apache License 2.0 | module cache 内 `LICENSE` |
| `sherpa-onnx-go-macos/v2`（含动态库） | Apache License 2.0 | module cache 内 `LICENSE` |
| `sherpa-onnx`（C++ 源码，动态库来源） | Apache License 2.0 | `https://raw.githubusercontent.com/k2-fsa/sherpa-onnx/master/LICENSE` |

---

## 3. 模型清单

模型全部位于**仓库外**的缓存目录，默认
`${VOXKITE_MODEL_CACHE:-$HOME/Library/Caches/voxkite/models}`，
由 `scripts/fetch-models.sh` 下载并校验。

### 3.1 SenseVoice INT8（`sensevoice-int8-2024-07-17`）

| 项 | 值 |
|---|---|
| 上游发布标识 | `2024-07-17`（与 `docs/COMPATIBILITY.md` 中已登记的标识一致） |
| 归档 URL | `https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17.tar.bz2` |
| 归档大小 | 163002883 字节 |
| 归档 SHA-256 | `7d1efa2138a65b0b488df37f8b89e3d91a60676e416f515b952358d83dfd347e` |
| 归档内文件 | `model.int8.onnx`、`tokens.txt`、`LICENSE`、`README.md`、`export-onnx.py`、`test_wavs/{en,zh,ja,ko,yue}.wav` |
| 量化 | 该归档**只含 INT8 模型**，无 fp32 模型；`export-onnx.py` 非运行时必需，已在脚本中剔除 |

保留文件的 SHA-256（`scripts/fetch-models.sh` 生成的 `CHECKSUMS.txt`，本次实测）：

```
c71f0ce00bec95b07744e116345e33d8cbbe08cef896382cf907bf4b51a2cd51  sensevoice-int8-2024-07-17/model.int8.onnx
f449eb28dc567533d7fa59be34e2abca8784f771850c78a47fb731a31429a1dc  sensevoice-int8-2024-07-17/tokens.txt
221c6df10b0931a5629adad671ea48fb7747e034c414b6d2bfa275bc3dd4ea17  sensevoice-int8-2024-07-17/LICENSE
763991a00edaea534ab36bf1b7cf89e61e911666dcfabbba71f91f9f7c593a63  sensevoice-int8-2024-07-17/README.md
eb1eb008904465b74c304aad8342e8c7d3c6e61ffe9f66adcaca9cf0f76a93f4  sensevoice-int8-2024-07-17/test_wavs/en.wav
b77f1794fe374a0ba1ee1dc458bfaf9349496cbbfc32780c50ba3c5a7ad8e373  sensevoice-int8-2024-07-17/test_wavs/zh.wav
460bd8dccb0d2a5f4e29c628f837be4082d13defc64c3fc21dd1b6bb0e119095  sensevoice-int8-2024-07-17/test_wavs/ja.wav
0dc797a5c81ed30fc339d91f3da718ab02854e17ffa37cb93c4c039ac5c6bb9c  sensevoice-int8-2024-07-17/test_wavs/ko.wav
0960b2db54ae202071d250e6462fbf74a3c863f0e3e7f01273e4939c996875a0  sensevoice-int8-2024-07-17/test_wavs/yue.wav
```

| 文件 | 字节 |
|---|---|
| `model.int8.onnx` | 239233841 |
| `tokens.txt` | 315894 |
| `LICENSE` | 71 |
| `README.md` | 104 |
| `test_wavs/en.wav` | 228908 |
| `test_wavs/zh.wav` | 178988 |
| `test_wavs/ja.wav` | 230444 |
| `test_wavs/ko.wav` | 147500 |
| `test_wavs/yue.wav` | 164780 |

**许可**（来源：归档内 `LICENSE` 指向 FunASR 模型协议；HuggingFace 模型卡 `FunAudioLLM/SenseVoiceSmall`）

- 归档内 `LICENSE` 全文：`Ref to https://github.com/modelscope/FunASR?tab=readme-ov-file#license`
- HuggingFace 模型卡 `cardData`：`{"license": "other", "license_name": "model-license", "license_link": "https://github.com/modelscope/FunASR/blob/main/MODEL_LICENSE"}`
- 该 MODEL_LICENSE 全文为 **FunASR Model Open Source License Agreement v1.1（Alibaba Group）**，其中：
  - 2.1「You are free to use, copy, modify, and share [FunASR Software] under the terms of this agreement.」
  - 2.2「you must attribute the source and author information and retain relevant model names in [FunASR Software].」
  - 全文**没有禁止商用的条款**
- 结论：`license` = FunASR Model Open Source License Agreement v1.1；
  `redistribution` = **`restricted`**（G20-5 统一口径：2.2 允许再分发，但附带必须随分发提供的条件——保留来源/作者署名与模型名）；
  `commercial_use` = **`unknown`**（G20-5 统一口径：2.1 的无条件授权与 3 的「provided for reference and learning purposes only」自相矛盾，正文不足以判断，**不得写「允许」**）。
  **注意**：协议另有 4.2（被认定诋毁即自动放弃全部许可）与 6（修订自动生效），且 `license_url` 指向可变分支 `main`；
  商用与分发前仍需法务确认（`docs/COMPATIBILITY.md` 缺口 1）。

### 3.2 Silero VAD（`silero-vad`）

| 项 | 值 |
|---|---|
| 上游模型 | silero-vad **v4**（模型内 `metadata_props.comment` 原文：「This is silero-vad v4 exported to onnx by k2-fsa. Only the 16kHz branch is kept」） |
| 模型 URL | `https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/silero_vad.onnx` |
| 大小 | 643854 字节 |
| SHA-256 | `9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6` |
| LICENSE URL | `https://raw.githubusercontent.com/snakers4/silero-vad/master/LICENSE` |
| LICENSE SHA-256 | `2e63e9a38b6e8fc0c7bc37ce174caca1862870856c6daf5697cfb785e925520b`（1075 字节） |

模型文件内嵌的 `metadata_props`（从 ONNX 二进制中读出）：

```
model_type = silero-vad
version    = 1
url        = https://github.com/snakers4/silero-vad
license    = https://github.com/snakers4/silero-vad/blob/master/LICENSE
comment    = This is silero-vad v4 exported to onnx by k2-fsa. Only the 16kHz branch is kept
```

**许可**：上游 `snakers4/silero-vad` 的 `LICENSE` 为 **MIT License**（Copyright (c)
2020-present Silero Team）。MIT 允许再分发（须保留版权与许可声明）与商用。
结论：`license` = MIT；`redistribution` = **`restricted`**（G20-5 统一口径：MIT 允许再分发，但要求副本包含版权声明与许可声明，属必须随分发提供的条件）；
`commercial_use` = `allowed`。

### 3.3 上游样例音频（`fixtures`）

| 文件 | URL | 大小 | SHA-256 |
|---|---|---|---|
| `test_silero_vad.wav` | `https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/test_silero_vad.wav` | 1920044 | `89f17d9c94c4b31eb320f424628bcbc920abaddbee6e2760fd868bfb1d9a2e47` |

`file` 输出：`RIFF (little-endian) data, WAVE audio, Microsoft PCM, 16 bit, mono 16000 Hz`。

---

## 4. SenseVoice 识别 smoke 结果

命令：

```sh
cd voxkite/experiments/native-smoke
VOXKITE_MODEL_CACHE="$HOME/Library/Caches/voxkite/models" go run ./cmd/smoke
```

实测输出（5 个上游样例，中英日韩粤）：

```
en.wav  text: "The tribal chieftain called for the boy and presented him with 50 pieces of code."  lang: <|en|>   emotion: <|NEUTRAL|>  event: <|Speech|>
zh.wav  text: "开饭时间早上9点至下午5点。"                                              lang: <|zh|>   emotion: <|NEUTRAL|>  event: <|Speech|>
ja.wav  text: "うちの中学は弁当制で持っていきない場合は50円の学校販売のパンを買う。"   lang: <|ja|>   emotion: <|NEUTRAL|>  event: <|Speech|>
ko.wav  text: "조금만 생각을 하면서 살면 훨씬 편할 거야."                          lang: <|ko|>   emotion: <|NEUTRAL|>  event: <|Speech|>
yue.wav text: "呢几个字都表达唔到我想讲嘅意思。"                                      lang: <|yue|>  emotion: <|NEUTRAL|>  event: <|Speech|>
```

结论：

- 离线（非流式）识别可用；模型自带 `<|lang|>` / `<|emotion|>` / `<|event|>` 标签，
  `OfflineRecognizerResult.Lang / Emotion / Event` 能取到这些标签。
- `Text` 字段本身不含 `<|...|>` 标签前缀（上面引用的就是 `result.Text` 原文）；
  `Lang` / `Emotion` / `Event` 是独立字段。适配器仍需防御性剥离标签（见 `docs/native-contract.md`）。
- `Timestamps` / `Tokens` 在本次调用中未观察到非空值（SenseVoice 不产出词级时间戳），
  与设计文档「不假设词级时间戳」一致。

---

## 5. VAD 能力实测表

命令：

```sh
cd voxkite/experiments/native-smoke
VOXKITE_MODEL_CACHE="$HOME/Library/Caches/voxkite/models" go run ./cmd/vadprobe
```

| 能力 | 实测结论 | 依据（API 调用 + 观察到的输出） |
|---|---|---|
| **逐帧 speech bool** | **true** | `vad.AcceptWaveform(chunk)` 之后调用 `vad.IsSpeech()`；对 `test_silero_vad.wav` 逐 512 样本喂入，得到 `windows fed: 1875`、`speech windows: 1594`，并记录到逐窗布尔序列 |
| **逐帧语音概率（float）** | **false** | 运行期枚举 `*sherpa.VoiceActivityDetector` 的导出方法，只有 `AcceptWaveform, Clear, Flush, Front, IsEmpty, IsSpeech, Pop, Reset` —— **没有任何返回 float 的取值方法**。注：ONNX 模型本身有 `prob` 输出节点（从 `silero_vad.onnx` 的 graph outputs 读到 `prob` / `new_h` / `new_c`），但 **v2.0.3 的 Go binding 不暴露它** |
| **native 自身产出闭合语音段** | **true** | `vad.IsEmpty()` / `vad.Front()` / `vad.Pop()`；对 `test_silero_vad.wav` 实测 `segments (pre): 10`，段对象含 `Start`（绝对样本偏移）与 `Samples`（段内 float 采样） |
| **取段方法** | `IsEmpty()` → `Front()` → `Pop()` | `Front()` 返回 `*SpeechSegment{Start int64, Samples []float32}`；`Pop()` 从队列弹出 |
| **输入结束方法** | **`vad.Flush()`** | 流式结束时调用 `Flush()` 强制收尾；对 `zh.wav` 实测：Flush 前 `segments (pre): 0`，Flush 后 `segments (flush): 1`（`start=11872 samples=77600 duration=4.850s`）。即**最后一段只能通过 Flush 后取回** |
| **独立 enter / exit 阈值** | **false（只有一个 threshold）** | 运行期枚举 `sherpa.VadModelConfig` / `SileroVadModelConfig` / `TenVadModelConfig` 的导出字段，threshold 相关字段只有 `Threshold`（Silero 一份、Ten 一份），**没有 enter/exit 两套阈值**；`c-api.h` 中 `SherpaOnnxSileroVadModelConfig.threshold` 的注释亦为「Speech probability threshold. Frames above this value are speech.」 |
| **window 大小（样本数）** | **512** | ① 上游 c-api.h 注释：「Input window size in samples. A common value is 512.」② **实测**：把 window 改成 256 / 1024 / 2048 后 ONNX Runtime 直接抛 `Ort::Exception: Got invalid dimensions for input: x ... index: 1 Got: 256 Expected: 512`（512 正常）。注意：该异常是 C++ 未捕获异常，进程 SIGABRT，**不能在 Go 测试进程内跑** |
| **采样率** | **16000 Hz** | ① 模型内嵌 comment 原文「Only the 16kHz branch is kept」；② c-api.h：`sample_rate` 注释「usually 16000」；③ 上游 Go 示例用 `config.SampleRate = 16000`；④ 实测样例 `test_silero_vad.wav` 为 16 kHz mono PCM，检测正常。**未实测**「把采样率改成别的值是否被模型拒绝」——模型未对该维度报错，故采样率结论依据是上游文档与元数据，非运行时拒绝行为 |
| **段起点对齐窗口** | **false** | 实测 `test_silero_vad.wav` 的末段 `Start=817760`，`817760 % 512 = 96`，**不是**窗口整数倍。段起点是语音起点的绝对采样偏移，不是窗口边界 |

### 5.1 对 `VADCapabilities` 取值的影响（供 G02N 冻结，本任务不定义契约）

按 `Voxkite-design/docs/ASR-VAD.md` 的 `auto` 顺序：

| 顺序 | 能力 | 实测 | auto segmentation |
|---|---|---|---|
| 1 | `FrameProbability` | **false** | — |
| 2 | `NativeSegmentation` | **true** | `native` |
| 3 | `SpeechDetection` | **true** | （第 2 条已命中） |

因此 native Silero VAD 下 `auto` 解析结果为 **`native`**（走第 2 条）。
custom 模式若被显式指定，可用逐帧 bool 做单阈值 + TAIL 静音计数（对应第 3 条的
`custom` 行为），但**没有逐帧概率**，因此拿不到 enter/exit 迟滞，只能单阈值。

### 5.2 其他实测观察

- 内部 circular buffer 容量 = `buffer_size_in_seconds × sample_rate`
  （实测 5 s × 16000 = 80000），长段会触发上游的 `circular-buffer.cc:Push:121 Overflow!`
  告警；上游消息称「Original data is copied. No data loss!」。**`buffer_size_in_seconds`
  必须 ≥ 最长语音段长度**，否则会持续告警（实测末段 8.89 s > 5 s）。
- `SileroVadModelConfig` 还提供 `MinSilenceDuration` / `MinSpeechDuration` /
  `MaxSpeechDuration`（单位：秒）。c-api.h 注释说明 `max_speech_duration` 超限时
  「the detector temporarily uses a higher threshold to encourage a split」。
- 纯静音输入（测试内生成的 10 s 全零 PCM16 WAV）：`windows fed: 313`、`speech windows: 0`、
  段数 `0 + 0` —— 静音不会误报。

---

## 6. Go toolchain

| 项 | 值 |
|---|---|
| 实测 Go 版本 | `go version go1.27.4 darwin/amd64` |
| 主模块 `voxkite/go.mod` 指令 | `go 1.27.4`（G01 暂定值） |
| smoke 模块 `voxkite/experiments/native-smoke/go.mod` 指令 | `go 1.27.4` |
| 结论 | **兼容，确认锁定 Go 1.27.4** |

依据：sherpa-onnx-go/v2 v2.0.3 的 `go.mod` 声明 `go 1.17`（低于本项目），
smoke 模块以 `go 1.27.4` 成功 `go build ./...` / `go test ./...`；
主模块 `go 1.27.4` 与同一 toolchain 构建通过（`make check`）。

---

## 7. Orca 参考

| 项 | 值 |
|---|---|
| 仓库 | `https://github.com/stablyai/orca`（公开，`private: false`，`archived: false`） |
| 默认分支 | `main` |
| `main` 当前 commit SHA | `2be17e5b8f599639bd442a6b317c9f42430fb17e` |
| 该 commit 日期 | `2026-12-05T09:39:35Z` |
| commit 标题 | `fix(browser): let an extension request or check an origin pattern that names a port (#57630)` |
| `src/main/speech` 目录 | **存在**，GitHub contents API 返回 **48** 个条目 |
| 仓库许可 | MIT（GitHub API `license.spdx_id = MIT`） |

与 Voxkite 相关的参考文件（节选，均在该目录下）：
`stt-vad-pause-segmenter.ts`、`speech-vad-model.ts`、`stt-offline-audio-chunker.ts`、
`stt-recognizer.ts`、`stt-service.ts`、`model-catalog.ts`、`speech-model-download-*.ts`。

**未克隆整个仓库**（`git ls-remote` + GitHub contents API 足够）。

主控复核（2026-12-05 晚）：`git ls-remote` 显示 `main` 已前进到
`6b1feccfbbeec09750fa6cfd612c0846c1c8db30`。上表是记录当时的快照，不是永久值；
引用 Orca 时必须写明 commit SHA。

---

## 8. 已知阻塞 / 未验证项

| # | 项 | 状态 | 说明 |
|---|---|---|---|
| 1 | 麦克风采集库选型 | **BLOCKED（本任务范围外）** | G00A 设计任务还要求「验证麦克风候选库」；本次派发的 G00A-1~4 子任务范围未包含麦克风库，G11 的选型因此仍悬空。见 `docs/COMPATIBILITY.md` 缺口 4 |
| 2 | Kokoro TTS 最小 API | **BLOCKED（本任务范围外）** | 同上，G00A 设计任务要求验证 Kokoro；本子任务未包含。G23 的 voice 清单与采样率仍未锁 |
| 3 | SenseVoice 商用条款的法务确认 | **未验证** | 协议文本无禁止商用条款，但含「仅供参考与学习」免责表述；需法务确认（缺口 1） |
| 4 | Silero VAD 非 16 kHz 输入 | **未验证** | 模型只保留 16 kHz 分支，未实测其它采样率下的行为 |
| 5 | 静音 / 1 分钟录音的 VAD 回归 | **已覆盖** | 纯静音：测试内生成 10 s 全零 PCM16 WAV，实测 `windows fed: 313`、`speech windows: 0`、段数 0+0；1 分钟录音：上游 `test_silero_vad.wav` 实测 **60.000 s / 960000 采样点 @16 kHz** |
| 6 | 断网复测 | **未执行** | 模型已在本地缓存，但未在断网条件下重跑 smoke（本次未做网络隔离） |
| 7 | `provider_copy_factor` | **未测量** | 属 G00B 范围 |
| 8 | 动态库打包 / 签名 / rpath 可移植性 | **未验证** | `rpath` 指向 module cache 绝对路径；属 G00C 范围 |

---

## 9. G00A-5 麦克风采集库

证据任务：`evidence/G00A-5.md`。所有数据来自本机真实执行的命令，
候选库信息来自 Go module proxy 与 GitHub API 实查。

### 9.1 选型

**锁定：`github.com/gen2brain/malgo v0.11.28`**（2026-11-14 发布）

| 项 | 值 | 来源命令 |
|---|---|---|
| module path | `github.com/gen2brain/malgo` | `https://proxy.golang.org/github.com/gen2brain/malgo/@latest` |
| 锁定版本 | `v0.11.28`（2026-11-14T00:41:41Z） | 同上 |
| 许可证 | **Unlicense**（公有领域） | module cache 内 `LICENSE`；GitHub API `license.spdx_id = Unlicense` |
| 需要 CGO | **是**（内含 miniaudio C 源码） | module cache 内 `miniaudio.c` / `miniaudio.go` |
| 系统依赖 | macOS / Linux **无需预装音频库**（Linux 只链 `-ldl -lpthread -lm`） | `miniaudio.go` 的 `#cgo linux LDFLAGS` |
| 平台 | Windows (WASAPI/DirectSound/WinMM)、Linux (PulseAudio/ALSA/JACK)、FreeBSD/NetBSD/OpenBSD、macOS/iOS (CoreAudio)、Android (OpenSL\|ES/AAudio) | 上游 README |
| API 形态 | **设备数据回调** `DeviceCallbacks.Data(pOutput, pInput []byte, frameCount uint32)`，在 miniaudio 的设备线程上触发；另有 `DeviceCallbacks.Stop` | `device.go` / `miniaudio.h` |
| 设备枚举 | `Context.Devices(Capture)`、`Context.DeviceInfo(kind, id, mode)` | `context.go` / `device_info.go` |
| 权限处理 | **库内不实现**。macOS 走 CoreAudio，权限由 TCC 控制，malgo 无弹窗 API | `device_config.go`（无权限相关字段） |
| API 形态补充 | `Device.SampleRate()`、`CaptureChannels()`、`CaptureInternalSampleRate()`、`CaptureInternalChannels()`、`CaptureInternalFormat()` 暴露协商结果 | `device.go` |

被排除的候选（同样实查）：

| 候选 | 排除原因 |
|---|---|
| `github.com/gordonklaus/portaudio` | 需要系统预装 PortAudio 开发包；**无语义化版本 tag**（`@v/list` 为空，只有 pseudo-version）；MIT |
| `github.com/xlab/portaudio-go` | 需要系统 PortAudio；GitHub API **未识别到 license**（`spdx_id = None`）；v1.0.0 |
| `github.com/bnema/purego-pipewire` | 只覆盖 Linux（PipeWire）；v0.6.0；MIT |
| `github.com/ebitengine/oto` | **只播放，不采集**；v1.0.2；Apache-2.0 |
| `github.com/go-audio/audio` | **只解码/处理，不采集**；v1.0.0（2018，已 archived）；Apache-2.0 |

以下 module path **不存在**（Go proxy 返回 404，故不列入候选）：
`github.com/matousc89/malgo`、`github.com/gotranspile/portaudio`、
`github.com/hraban/portaudio`、`github.com/xemilk/go-pipewire`。

### 9.2 实测（macOS amd64，CoreAudio 后端）

```
$ go run ./cmd/micprobe -duration 3s -device 0 -name mic-smoke-builtin.wav
capture devices: 2
  [0] MacBook Pro麦克风 (default=false)
  [1] EShareAudio (default=true)
capture: device="MacBook Pro麦克风" sample_rate=16000 channels=1 internal_sample_rate=48000 internal_channels=1 internal_format=5
capture: frames=48320 samples=48320 peak=0.036804 dropped_frames=0 device_stopped=false stop_callback=true
```

- 本机有 **2 个**采集设备；**后端默认设备 `EShareAudio` 是虚拟设备，输出恒为静音
  （peak = 0.000000）**；真正的麦克风是 `MacBook Pro麦克风`（`default=false`）。
  → **G11 不能假设「默认设备 = 麦克风」，必须提供设备选择。**
- **可以强制 16 kHz 单声道**：请求 `16000 / 1` 被完整兑现；后端原生为 48 kHz
  （`internal_sample_rate=48000`），由 miniaudio 软件重采样；默认设备的原生通道数是 6，
  被下混为 1。`internal_format=5` 即 `ma_format_s16`。
- 录音写成标准 mono / 16 kHz / 16 bit PCM WAV，由 `afinfo` 与 Python `wave` 独立校验通过。

### 9.3 行为结论（全部引自 `miniaudio.h` / `miniaudio.c` / `device.go`）

| 主题 | 结论 |
|---|---|
| 回调是否可能阻塞 | 回调在 miniaudio 的**设备音频线程**上触发。miniaudio 文档禁止在回调里 `ma_device_start/stop/uninit`（会死锁），要求从另一个线程停止设备。**回调里阻塞会拖住音频线程** → G11 的回调必须只做内存拷贝/入队 |
| 缓冲区溢出如何报告 | **malgo 没有暴露溢出计数器**（`goSetDeviceConfigCallbacks` 只挂 `dataCallback` 与 `stopCallback`）。miniaudio 里带 `xrun` 计数的 `ma_sio_par` 属于 ALSA legacy simple IO API，**不是** device API；device 后端只在 ALSA 后端以 `MA_LOG_LEVEL_ERROR` 打印 underrun。→ 唯一可用信号是 **`malgo.InitContext(nil, cfg, logProc)` 暴露的 miniaudio 日志回调**；CoreAudio 无对应日志。溢出必须靠「期望帧数 vs 实际帧数」自行检测（本实验记为 `Result.DroppedFrames`） |
| 设备断开的行为 | malgo 暴露的是 miniaudio 的 `stopCallback`，它在**显式 `ma_device_stop()`** 与**外部因素（拔出设备、内部错误）**时都会触发。但 miniaudio 文档同时警告：**某些后端无法检测拔出导致的停止，stop 回调可能不触发**。→ G11 必须同时监测「帧数停止增长」，不能只依赖回调。malgo **未暴露** `ma_device_notification_proc`（rerouted / interruption），故 macOS 设备切换与音频中断事件拿不到 |
| 采样率 / 通道数协商 | malgo 同时暴露协商值（`SampleRate()` / `CaptureChannels()`）与后端原生值（`CaptureInternalSampleRate()` / `CaptureInternalChannels()` / `CaptureInternalFormat()`）。**可强制 16 kHz 单声道**，转换由 miniaudio 在软件层完成 |
| 帧数不是常量 | miniaudio 文档：`frameCount` 不保证等于请求的 period size，`periodSizeInFrames` / `periodSizeInMilliseconds` 只是 hint |
| 设备枚举格式列表 | CoreAudio 后端下 `DeviceInfo.Formats` 为**空数组**（`formats=[]`），枚举只能用于展示设备名与默认标记 |
| 指定设备的内存陷阱 | `malgo.DeviceID.Pointer()` 用 `C.CBytes` 分配标识符，而 `DeviceConfig.toC()` 只**复制**内容、**不释放**原分配 → **每次指定设备都会泄漏** `sizeof(ma_device_id)` 字节。本实验在 `InitDevice` 返回后显式 `C.free` 该分配（`mic-smoke/calloc.go`）→ G11 必须照此处理 |

### 9.4 未验证项

- macOS **TCC 权限拒绝**路径未复现（本机终端已有麦克风授权，采集直接成功），
  故没有确切错误文本可记录。解除条件：用户为运行该程序的 App / 终端授权后重跑
  `VOXKITE_MIC_SMOKE=1 go test -v -run TestCapture ./...`。
- 设备拔出、Linux / Windows 后端行为未实测（跨平台属 G27）。


---

## 10. G00A-6 Kokoro TTS

证据任务：`evidence/G00A-6.md`。所有 URL、校验值与许可结论均来自本机实际抓取与下载。

### 10.1 native 依赖

**锁定：`github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.3`**（与 `experiments/native-smoke/go.mod` 同版本）
导入路径 `github.com/k2-fsa/sherpa-onnx-go/v2/sherpa_onnx`。

### 10.2 模型来源与校验值

| 项 | 值 |
|---|---|
| 发布页 | sherpa-onnx GitHub Release，tag `tts-models`（published 2023-11-21T07:43:51Z，共 649 个 asset） |
| 选定归档 | `kokoro-int8-multi-lang-v1_1.tar.bz2` |
| 归档 URL | `https://github.com/k2-fsa/sherpa-onnx/releases/download/tts-models/kokoro-int8-multi-lang-v1_1.tar.bz2` |
| 归档大小 | **147052523 字节**（140 MiB） |
| 归档 SHA-256 | **`259c9c8bc906d6078e4e0570421885dabb68b539c2f970fcbb890a58eeaf3e9c`** |
| 缓存目录 | `${VOXKITE_MODEL_CACHE:-$HOME/Library/Caches/voxkite/models}/kokoro-int8-multi-lang-v1_1` |
| 下载脚本 | `voxkite/scripts/fetch-tts-models.sh`（SHA-256 校验 + 幂等；实测三次运行退出码 0） |
| 保留文件数 | 377（归档全部内容） |

**为什么选 int8 而不是 fp32**：同发布页的 `kokoro-multi-lang-v1_1.tar.bz2`（fp32）是 364855331 字节
（348 MiB），int8 版是 140 MiB，**体积减少 60%**；两者都是中英双语 103 speaker。
纯英文的 `kokoro-en-v0_19` / `kokoro-int8-en-v0_19` **不支持中文**，不满足需求；
`v1_0` 系列只有 54 个 speaker。
**代价**：int8 量化与 fp32 的音质差异**未评测**（无参考音频与听测条件），因此不声称二者等价；
若 G23 听测不达标，fp32 归档是备选（其 SHA-256 因未下载而**未计算**，不填）。

### 10.3 模型内容与元数据（从 `model.int8.onnx` 二进制读出）

```
model_type  = kokoro
language    = multi-lang, e.g., English, Chinese
has_espeak  = 1
sample_rate = 24000
version     = 1
voice       = en-us
style_dim   = 510,1,256
n_speakers  = 103
maintainer  = k2-fsa
comment     = This is Kokoro v1.1-zh, a multilingual TTS model, supporting English, C...
```

`voices.bin` 是**无头部的 float32 数组**，上游 `offline-tts-kokoro-model.cc` 的校验规则是
`style_dim[0] * style_dim[2] * n_speakers`；实测 `53790720 / 4 = 13447680 = 256 × 510 × 103` ✓。

归档内容：`model.int8.onnx`、`voices.bin`、`tokens.txt`、`lexicon-us-en.txt`、
`lexicon-zh.txt`、`lexicon-gb-en.txt`、`date-zh.fst`、`number-zh.fst`、`phone-zh.fst`、
`dict/`（CppJieba）、`espeak-ng-data/`、`LICENSE`、`README.md`。
**运行时必需**：`model.int8.onnx`、`voices.bin`、`tokens.txt`、`lexicon-us-en.txt`、`lexicon-zh.txt`。
实测把 `dict/` 移走且不传 `espeak-ng-data`，中文合成仍然成功 → 二者在 v2.0.3 下不是必需的，
但脚本仍保留归档全部内容以与上游发布保持一致。

### 10.4 voice 清单（103 个，ID → 名称 → 语言）

清单来自 **ONNX 的 `id2speaker` metadata_props**（不是抄文档），与上游文档一致；
已固化在 `experiments/tts-smoke/voices.go`，测试断言其长度等于 `tts.NumSpeakers()`。

| ID 区间 | 前缀 | 语言 | 数量 | 名称 |
|---|---|---|---|---|
| 0–1 | `af` | en-us（American female） | 2 | af_maple, af_sol |
| 2 | `bf` | en-gb（British female） | 1 | bf_vale |
| 3–102 | `zf` / `zm` | zh（Chinese female / male） | 100 | zf_001…zm_100 |

前缀含义（上游文档原文）：`af` American female、`bf` British female、`zf` Chinese female、
`zm` Chinese male。

完整列表（模型原文）：

```
0->af_maple,1->af_sol,2->bf_vale,3->zf_001,4->zf_002,5->zf_003,6->zf_004,7->zf_005,
8->zf_006,9->zf_007,10->zf_008,11->zf_017,12->zf_018,13->zf_019,14->zf_021,15->zf_022,
16->zf_023,17->zf_024,18->zf_026,19->zf_027,20->zf_028,21->zf_032,22->zf_036,23->zf_038,
24->zf_039,25->zf_040,26->zf_042,27->zf_043,28->zf_044,29->zf_046,30->zf_047,31->zf_048,
32->zf_049,33->zf_051,34->zf_059,35->zf_060,36->zf_067,37->zf_070,38->zf_071,39->zf_072,
40->zf_073,41->zf_074,42->zf_075,43->zf_076,44->zf_077,45->zf_078,46->zf_079,47->zf_083,
48->zf_084,49->zf_085,50->zf_086,51->zf_087,52->zf_088,53->zf_090,54->zf_092,55->zf_093,
56->zf_094,57->zf_099,58->zm_009,59->zm_010,60->zm_011,61->zm_012,62->zm_013,63->zm_014,
64->zm_015,65->zm_016,66->zm_020,67->zm_025,68->zm_029,69->zm_030,70->zm_031,71->zm_033,
72->zm_034,73->zm_035,74->zm_037,75->zm_041,76->zm_045,77->zm_050,78->zm_052,79->zm_053,
80->zm_054,81->zm_055,82->zm_056,83->zm_057,84->zm_058,85->zm_061,86->zm_062,87->zm_063,
88->zm_064,89->zm_065,90->zm_066,91->zm_068,92->zm_069,93->zm_080,94->zm_081,95->zm_082,
96->zm_089,97->zm_091,98->zm_095,99->zm_096,100->zm_097,101->zm_098,102->zm_100
```

### 10.5 实测输出

```
$ go run ./cmd/ttsprobe
model: sample_rate=24000 speakers=103
en: sample_rate=24000 samples=85991 duration=3.583s peak=0.252133 elapsed=5.962s file=.../tts-smoke/kokoro-en.wav
zh: sample_rate=24000 samples=102831 duration=4.285s peak=0.225377 elapsed=7.99s file=.../tts-smoke/kokoro-zh.wav
```

- **实际输出采样率 = 24000 Hz**（mono）。
- 生成耗时（Intel i5-1038NG7，1 线程）：英文 3.58 s 音频用 5.96 s，中文 4.28 s 音频用 7.99 s。
  **这只是本次实测值，不是性能基线**（基线属 G00B）。
- WAV 写成标准 mono / 24000 Hz / 16 bit PCM，由 `afinfo` 与 Python `wave` 独立校验通过。
- ASR 回环（SenseVoice INT8 转写合成结果）：中文转写为
  「小米的核心价值观是什么？答案是真诚热爱。」与输入完全一致；英文转写恰好缺少
  `Voxkite` 与 `listens` 两个词——正是被报告为 OOV 的两个词。→ 音频是真实可懂语音。

### 10.6 API 调用序列（以 module cache 源码为准）

```go
config := &sherpa.OfflineTtsConfig{
    Model: sherpa.OfflineTtsModelConfig{
        Kokoro: sherpa.OfflineTtsKokoroModelConfig{
            Model:   "<model.int8.onnx>",
            Voices:  "<voices.bin>",
            Tokens:  "<tokens.txt>",
            Lexicon: "<lexicon-us-en.txt>,<lexicon-zh.txt>",
        },
        NumThreads: 1,
    },
    MaxNumSentences: 1,
}
tts := sherpa.NewOfflineTts(config)   // nil 表示加载失败
defer sherpa.DeleteOfflineTts(tts)

tts.NumSpeakers()   // 103
tts.SampleRate()    // 24000
audio := tts.GenerateWithConfig(text, &sherpa.GenerationConfig{Sid: sid, Speed: speed}, progressCb)
// audio: sherpa.GeneratedAudio{Samples []float32, SampleRate int}，Samples 归一化到 [-1, 1]
```

`sherpa.OfflineTtsKokoroModelConfig` 字段（源码注释）：`Model`、`Voices`、`Tokens`、
`DataDir`（**Deprecated. Ignored. Use Lexicon or phoneme_codepoints instead.**）、`DictDir`（unused）、
`Lexicon`、`Lang`、`LengthScale`。
`GenerationConfig` 另提供 `PhonemeCodepoints [][]int32`（预音素化输入）与
`Tokens [][]string`（预分词输入，如中文拼音），二者互斥。

### 10.7 行为结论（实测）

| 主题 | 结论 |
|---|---|
| speed 是否生效 | **生效**。speed 1.0 → 50546 样本（2.106 s），speed 1.5 → 35904 样本（1.496 s） |
| 取消是否真的停止 | **只在句子边界可取消**。进度回调**每句触发一次**（progress = 已完成句数 / 总句数，实测八句文本得到 `[0.125 0.25 … 1]` 共 8 次）。在第一次回调返回 false 会真正停止：完整生成 394561 样本 → 停止后 61795 样本。**但单句文本无法取消**：唯一一次回调发生在 progress = 1.0，音频已生成完毕（实测取消后仍得到完整的 50546 样本） |
| 重复生成与释放 | 同一实例连续生成 3 次 + 释放后重建实例再生成 1 次：**无崩溃、无内存错误**。但**生成不是逐位确定的**：相同文本的样本数在 50546–50548 之间波动（约 0.004%），另一轮观测到 50511–50546 的更大抖动 |
| 词典外的词 | **被静默丢弃**。native 日志：`offline-tts-kokoro-impl.h:TokenizeFromLexiconStr:753 OOV word skipped: 'Voxkite'`。同时 native 警告：`offline-tts-kokoro-model-config.cc:Validate:93 WARNING: --kokoro-data-dir is deprecated and ignored in sherpa-onnx >= v2.0.0. Please use --kokoro-lexicon or GenerationConfig.phoneme_codepoints with an external phonemizer (e.g. piper_phonemize) instead.` → **G23 必须自备发音方案**（扩充 lexicon / 外部 phonemizer / `GenerationConfig.Tokens`） |

### 10.8 许可

| 组件 | 许可 | 再分发 | 商用 | 来源 |
|---|---|---|---|---|
| Kokoro 模型权重（`model.int8.onnx`、`voices.bin`、`tokens.txt`、lexicon、FST） | **Apache License 2.0** | 允许（须保留版权与许可声明） | 允许 | 归档内 `LICENSE`（Apache-2.0 全文）；HuggingFace API `hexgrad/Kokoro-82M` → `cardData.license = "apache-2.0"`（sha `f3ff3571791e39611d31c381e3a41a3af07b4987`）；`hexgrad/Kokoro-82M-v1.1-zh` → `apache-2.0`（sha `01e7505bd6a7a2ac4975463114c3a7650a9f7218`） |
| 各 voice | **无单独许可** | 同上 | 同上 | 归档内只有一个 `LICENSE`；ONNX metadata 无 per-voice 许可字段 |
| `espeak-ng-data/`（归档内） | **unknown** | unknown | unknown | 归档内无任何许可声明文件（`find -iname "*LICENSE*" -o -iname "*COPYING*" -o -iname "*NOTICE*"` 只命中顶层 `LICENSE`）；上游 espeak-ng 本身是 GPL-3.0 |
| `dict/`（CppJieba 词典，归档内） | **unknown** | unknown | unknown | `dict/README.md` 只说明用法，未声明许可 |

**模型权重 = Apache-2.0，允许再分发与商用**，这一条已确认。
按 G20-5 统一口径，catalog 取值为 `redistribution` = **`restricted`**（Apache-2.0 §4 (a)–(d) 附带必须随分发提供的条件：随附许可副本、标注改动、保留署名与 NOTICE）、`commercial_use` = `allowed`。
`espeak-ng-data` 与 `dict` 的许可为 unknown；由于实测 v2.0.3 不需要它们，
G12 的分发清单可以只分发 Apache-2.0 的文件，但该决定需主控与法务确认。

### 10.9 未验证项

- int8 与 fp32 的音质差异未评测；fp32 归档的 SHA-256 未计算。
- `date-zh.fst` / `number-zh.fst` / `phone-zh.fst` 的文本规范化作用未验证。
- 中文分词路径未从源码确认（只确认「没有 `dict/` 也能合成出正确的中文」）。
- `bf_vale`（en-gb）与 `lexicon-gb-en.txt` 未单独合成验证；语言标注来自上游文档与
  voice 名前缀，不是逐个听测的结果。
- 未做数百次生成的压力测试，也未测 RSS 增长 → **不能声称无内存泄漏**。
- 只在本机 macOS amd64、1 线程实测；其它线程数与平台未测。


## 11. S07-03 本机归档布局核验

2026-12-11 使用本机缓存中已锁定 SHA-256 和大小的原始 tar.bz2 逐项读取；
没有根据制品名称推断目录。SenseVoice 归档包含 2 个目录和 10 个普通文件，
顶层目录是 `sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17`。
剥离该目录并排除 `export-onnx.py`（5905 字节，SHA-256
`c97f6a33f9d7135efd4d55b3e24e288c47d925f3b4f04b8b3418c2821c0a89ce`）后，
9 个普通文件的相对路径、大小和 SHA-256 与 catalog 全部一致。

Kokoro 归档包含 40 个目录和 377 个普通文件，顶层目录是
`kokoro-int8-multi-lang-v1_1`；剥离后全部 377 个文件的路径、大小和
SHA-256 与 catalog 一致，无排除文件。两份归档均未发现其他条目类型或
前缀外条目。许可状态仍按本文件既有记录；操作过程及安装验证见
`evidence/S07-03.md`。

本地原始归档的 CLI 导入、重复校验和 native ASR/TTS 已通过；官方 HTTPS
下载的独立验收结果及任何阻塞单列在 S07-03 evidence，不能用本机缓存
或本机回环下载替代官方网络门禁。

## 12. E02A Qwen 实验制品锁（2026-12-11）

本节只锁定 E00 已实测的两个实验资产，不构成默认 catalog、默认策略或许可准入决定；这些由 E02 后续完成。下表的本地文件实测大小与 SHA-256 均与对应固定 revision 的公开 LFS 元数据一致；不推断转换时采用的基础模型 commit。

| 制品与固定发布 | 大小（字节） | SHA-256 |
|---|---:|---|
| [Unsloth Qwen3.5-0.8B Q4_K_M](https://huggingface.co/unsloth/Qwen3.5-0.8B-GGUF/blob/6ab461498e2023f6e3c1baea90a8f0fe38ab64d0/Qwen3.5-0.8B-Q4_K_M.gguf)，revision `6ab461498e2023f6e3c1baea90a8f0fe38ab64d0` | 532517120 | `bd258782e35f7f458f8aced1adc053e6e92e89bc735ba3be89d38a06121dc517` |
| [Qwen Qwen3-Embedding-0.6B Q8_0](https://huggingface.co/Qwen/Qwen3-Embedding-0.6B-GGUF/blob/370f27d7550e0def9b39c1f16d3fbaa13aa67728/Qwen3-Embedding-0.6B-Q8_0.gguf)，revision `370f27d7550e0def9b39c1f16d3fbaa13aa67728` | 639150592 | `06507c7b42688469c4e7298b0a1e16deff06caf291cf0a5b278c308249c3e439` |

- **Qwen3.5 release / license**：固定[制品模型卡](https://huggingface.co/unsloth/Qwen3.5-0.8B-GGUF/blob/6ab461498e2023f6e3c1baea90a8f0fe38ab64d0/README.md)标注 `apache-2.0`，基础模型为 `Qwen/Qwen3.5-0.8B`，许可链接指向可变的 main。该基础模型在本次查询固定快照 `2fc06364715b967f1860aea9cf38778875588b17` 中有 [Apache 2.0 许可原文](https://huggingface.co/Qwen/Qwen3.5-0.8B/blob/2fc06364715b967f1860aea9cf38778875588b17/LICENSE)；此快照不是已证实的转换输入 revision。
- **Qwen3.5 notice / conversion**：固定[制品文件树](https://huggingface.co/api/models/unsloth/Qwen3.5-0.8B-GGUF/revision/6ab461498e2023f6e3c1baea90a8f0fe38ab64d0?blobs=true)无独立 LICENSE 或 NOTICE；实际转换输入 commit、工具版本、命令及适用 NOTICE 为 **unknown**。模型卡提供基础模型名称，不能证明具体转换链。
- **Embedding release / license**：固定[制品模型卡](https://huggingface.co/Qwen/Qwen3-Embedding-0.6B-GGUF/blob/370f27d7550e0def9b39c1f16d3fbaa13aa67728/README.md)标注 `apache-2.0`，列出 Q8_0 / f16，表中链接 `Qwen/Qwen3-Embedding-0.6B`；卡片元数据的 `base_model` 则是 `Qwen/Qwen3-0.6B-Base`。对应 [Embedding 模型卡快照](https://huggingface.co/Qwen/Qwen3-Embedding-0.6B/blob/97b0c614be4d77ee51c0cef4e5f07c00f9eb65b3/README.md)亦标注 Apache-2.0 和后者基础模型；其[文件树](https://huggingface.co/api/models/Qwen/Qwen3-Embedding-0.6B/revision/97b0c614be4d77ee51c0cef4e5f07c00f9eb65b3?blobs=true)无独立 LICENSE 或 NOTICE。适用于该权重的许可原文及其来源链仍为 **unknown**。
- **Embedding notice / conversion**：固定[制品文件树](https://huggingface.co/api/models/Qwen/Qwen3-Embedding-0.6B-GGUF/revision/370f27d7550e0def9b39c1f16d3fbaa13aa67728?blobs=true)无独立 LICENSE 或 NOTICE；模型卡列出量化类型，但具体输入 commit、工具版本、命令与适用 NOTICE 均为 **unknown**。卡片中两种模型名称之间的转换关系和 revision 未独立证明。

两项官方分发及商用准入均为 **blocked / 未决定**：模型卡 SPDX 标记本身不足以批准分发；须由 E02 补齐适用许可原文、NOTICE、转换溯源及分发条件并完成准入判断。操作与限制见 [E02A evidence](../evidence/E02A.md)。

## 13. S14-03A Parakeet V3 候选归档（2026-12-11）

仅锁定本次观察到的候选制品；不构成 catalog 准入、分发许可判断或 native 验收。Sherpa 官方[模型文档](https://k2-fsa.github.io/sherpa/onnx/pretrained_models/offline-transducer/nemo-transducer-models.html)列出此[下载地址](https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8.tar.bz2)。[release API](https://api.github.com/repos/k2-fsa/sherpa-onnx/releases/tags/asr-models) 返回 release ID `130628817`、tag `asr-models`；[asset API](https://api.github.com/repos/k2-fsa/sherpa-onnx/releases/assets/719769366) 的资产 ID `719769366`，创建 `2026-11-07T05:50:47Z`，大小 487211443，远端 digest `sha256:1495e91b59d7fc53ddca91f3431758ec99f8fa253fdb0e1e851be0f72b14b0f9`。官方 HTTPS 下载实测大小与 SHA-256 均一致。tag 和下载 URL 可变，后续须按上述 digest 校验，不能只信名称。

归档完整列举为 2 个目录、9 个普通文件，唯一顶层前缀 `sherpa-onnx-nemo-parakeet-tdt-0.6b-v3-int8`；未发现链接、重复或越界条目。以下均为剥离前缀后的路径，字节数和 SHA-256 来自本次流式读取：

| 文件 | 字节 | SHA-256 |
|---|---:|---|
| encoder.int8.onnx | 652282294 | `1afbe69c1ffdabee94755f42e4daf1d93549131a3da11356bda84fcef0f2c479` |
| decoder.int8.onnx | 11845274 | `0222a86147299d4dee90edf95b6d13827edb42ad8b7c9cf0b2582f030937c0b5` |
| joiner.int8.onnx | 6355277 | `cbd02f3696e9944970111fb439d9c3fd365a80374565f13f2b9c7007d253fc98` |
| tokens.txt | 93939 | `d58544679ea4bc6ac563d1f545eb7d474bd6cfa467f0a6e2c1dc1c7d37e3c35d` |
| README.md | 4905 | `701a3375e3fe77308d280c673d34146162d2f1602b44f97d99086e3f537a1119` |
| test_wavs/en.wav | 184608 | `148b936b43ce7c546a866e64da059f0458aee2d65e617f16e9d94f06e8d99ed6` |
| test_wavs/fr.wav | 219180 | `b59be4349b92d344fb903677165eaf4694025d1ab119c608726ecbcb3164b528` |
| test_wavs/es.wav | 235052 | `49fd2cfa4b62db7068143c582b35de9d31ec2733495ece3611105131d21de06c` |
| test_wavs/de.wav | 121388 | `36d3c4845b9808a1656a2a2e92d884590e2db94389e6fe559643291ae0cd3710` |

随包 README 明确称三个图为 int8 量化图，指认上述 encoder、decoder、joiner 和 `tokens.txt`；这是发布者声明，非仅凭文件名推断。本机未安装 ONNX 检查工具，未解析图或 metadata，各图实际量化算子、精度及 encoder 的 TDT metadata 均为 **unknown**，不能将 README 声明当作独立图验证。

许可与来源分别记录：

- NVIDIA 原权重：NVIDIA [固定 revision 模型卡](https://huggingface.co/nvidia/parakeet-tdt-0.6b-v3/blob/541d1f99c6b0c3cd0b11a95167540bb8edefd82b/README.md)元数据及正文标记 CC-BY-4.0，正文指向 [CC BY 4.0 法律文本](https://creativecommons.org/licenses/by/4.0/legalcode.en)。该 revision 为本次查询快照，**未证明**是此归档转换时的输入 revision。
- 三个 ONNX 图：随包 README 将权重归属 NVIDIA、导出归属 sherpa-onnx，声明原权重 CC BY 4.0，另称 sherpa-onnx 代码 Apache-2.0；代码许可不自动证明转换图的完整适用许可。实际转换输入 revision、转换版本和制品独立许可/适用 NOTICE 为 **unknown**。
- `tokens.txt`：随包 README 将其列为模型文件，但未单独标注来源、许可或 NOTICE；均为 **unknown**。
- `README.md`：内含上述归属和许可声明；README 本身的单独许可及适用 NOTICE 为 **unknown**。
- 四份 `test_wavs`：随包 README 仅列目录，素材来源、授权、许可及 NOTICE 均为 **unknown**。
- 归档没有独立 LICENSE 或 NOTICE 文件；这不证明不存在应随附的声明或义务。各部件的再分发及商用准入未判断，须补齐转换来源和素材许可、NOTICE 并完成审查。

下载、检查及保留归档位置见 [S14-03A evidence](../evidence/S14-03A.md)。

## 14. S14-03B Parakeet 候选目录登记（2026-12-11）

将第 13 节的 asset `719769366` 以 `parakeet-tdt-0.6b-v3-int8` / `asr-models-719769366` 登记为 offline ASR 候选，归档大小、摘要、顶层前缀和五个安装文件锁定为上节实测值。四份来源及许可未知的 `test_wavs/en.wav`、`fr.wav`、`es.wav`、`de.wav` 以完整相对路径精确排除。转换输入 commit 未获证实，目录中的 `source_commit` 留空。

该条目为 **blocked**，再分发与商用许可均为 **unknown**；默认策略和允许未验证条目的策略均拒绝下载与分发。本地导入仅验证文件完整性，不构成许可、ONNX 图、metadata 或 native 能力验收；详情见 [S14-03B evidence](../evidence/S14-03B.md)。

## 15. 本地开发下载（2026-12-12）

第 12–14 节记录当时的制品和准入状态。现在可以通过 `models.allow_unverified: true`
显式下载固定版 Parakeet、Qwen3.5 Q4、Qwen3 Embedding Q8/Q4 及 EmbeddingGemma Q8。
`models pull` 继续检查锁定的归档大小与 SHA-256，安装后可用 `models verify` 复验。
目录中的分发状态仍为 unknown。复跑命令见 [S14-03](../evidence/S14-03.md) 和 [E02](../evidence/E02.md)。

## 16. D07 同名发布包更新（2026-12-27）

以下记录取代第 10、13 节的对应下载校验值。项目主页仅用于溯源。下载按目录中固定的 HTTPS 制品地址和附属文件地址进行，不拼接主页，也不保存重定向后的临时链接。以下三份归档与 GitHub Release 资产大小和摘要一致，已在隔离目录按新清单导入并逐文件复验。

| 模型 | Release 资产 ID | 字节数 | 归档 SHA-256 |
|---|---:|---:|---|
| kokoro-int8-multi-lang-v1_1 | 946901675 | 147082503 | `6ea79a9e7384721688b715d0fd4075a057559ca98e82b17760ead993918c777c` |
| kokoro-multi-lang-v1_1 | 946899590 | 364828737 | `6875844c082121da6e448dcb1e7f22f579042589e48611907a7d4913e88bed62` |
| parakeet-tdt-0.6b-v3-int8 | 939750547 | 488140948 | `45894326b0394a80b928be7f80dad937e94275acd0ebbd8de356c95f4d539f9d` |

Kokoro 两个规格的中文词典更新，INT8 单独更新了模型文件。Parakeet 新增独立的 encoder.int8.weights、bpe.vocab 和 ort.config。旧版本目录名继续作为逻辑版本键，不代表本次下载的资产编号。保留原实验模型准入状态。详见 [D07](../evidence/D07.md)。
