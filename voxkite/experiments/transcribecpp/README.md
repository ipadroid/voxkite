# experiments/transcribecpp — transcribe.cpp / GGUF 可行性评估夹具

本目录是任务 **G26-1** 的评估夹具，**不属于 Voxkite 产品代码**，也**不会被 `make check` 构建或测试**
（根 module 的 `go build ./...` / `go test ./...` 会跳过嵌套 module）。

评估结论、全部实测数据与「采用 / 暂缓」的裁决见
[`voxkite/evidence/G26-1.md`](../../evidence/G26-1.md)。

## 目录内容

| 路径 | 内容 |
|---|---|
| `go.mod` | 本目录自带的独立 module（`github.com/ipadroid/voxkite/experiments/transcribecpp`），**无任何外部依赖**，只用 Go 标准库 |
| `harness.go` | 以**独立子进程**方式驱动上游 `transcribe-cli`，并解析它的输出（transcript / 语言 / 解码耗时 / 加载耗时 / 退出码） |
| `harness_test.go` | harness 的单元测试：输出解析、RTF 计算、错误路径、非零退出码 |
| `cmd/tcbench/main.go` | 批量跑工具并把结果输出成 JSON 的命令行 |

**设计取舍：** 本夹具**只走 CLI / 独立子进程**，不链接上游原生库、不使用 cgo。
上游公共头文件明确写明其 0.x ABI **可能在次版本之间破坏**，因此在 ABI 冻结之前，
子进程边界是唯一不会把发布稳定性绑定到上游破坏性变更上的方式。
harness 用的 `os/exec` + `CommandContext` 保证 context 取消时会终止子进程。

## 前置条件

- macOS 或 Linux，x86-64（本机为 darwin/amd64）；
- CMake ≥ 3.16、clang 或 gcc、C++17；
- 上游 transcribe.cpp 的源码与（可选）一个 SenseVoice GGUF 模型。

**上游仓库与版本**（评估时使用的真实 commit）：

```
仓库：https://github.com/handy-computer/transcribe.cpp
commit：fcdf11ce393741db1bf7a84c9d3b6d74c6684866
版本：0.6.0
```

## 复现步骤

### 1. 把上游克隆到仓库之外

**不要**克隆进本仓库。上游源码、构建产物与模型都不入库。

```sh
mkdir -p /tmp/g26-tc
cd /tmp/g26-tc
git clone --depth 50 https://github.com/handy-computer/transcribe.cpp.git canonical
cd canonical
git log -1 --format='%H %cI'   # 应为 fcdf11ce393741db1bf7a84c9d3b6d74c6684866
```

### 2. 编译（CPU amd64）

```sh
cd /tmp/g26-tc/canonical
cmake -B build -DCMAKE_BUILD_TYPE=Release \
      -DTRANSCRIBE_BUILD_TESTS=OFF \
      -DTRANSCRIBE_BUILD_EXAMPLES=ON \
      -DTRANSCRIBE_METAL=OFF \
      -DTRANSCRIBE_VULKAN=OFF \
      -DTRANSCRIBE_CUDA=OFF
cmake --build build -j 8
```

产物在 `build/bin/`，其中 `transcribe-cli` 是本夹具要驱动的可执行文件。

需要观察 C ABI 时，另外构建共享库：

```sh
cmake -B build-shared -DCMAKE_BUILD_TYPE=Release \
      -DTRANSCRIBE_BUILD_TESTS=OFF \
      -DTRANSCRIBE_BUILD_EXAMPLES=OFF \
      -DTRANSCRIBE_BUILD_SHARED=ON \
      -DTRANSCRIBE_METAL=OFF -DTRANSCRIBE_VULKAN=OFF -DTRANSCRIBE_CUDA=OFF
cmake --build build-shared -j 8
```

### 3. 准备模型（仓库之外）

SenseVoice 的 GGUF 权重是**第三方转换产物**，不是官方发布；上游官方发布的是 ONNX 权重。
评估时使用的是：

```
URL：https://huggingface.co/handy-computer/SenseVoiceSmall-gguf/resolve/main/SenseVoiceSmall-Q8_0.gguf
大小：252,684,608 字节
SHA-256：6c759ee4c9748c9b3f7a5a60ca74f0f7e685fb9d45d1378fce7cfd62f59adf29
许可：HF 仓库随附的 LICENSE（FunASR Model Open Source License Agreement 1.1）
```

```sh
mkdir -p /tmp/g26-tc/models
curl -L -o /tmp/g26-tc/models/SenseVoiceSmall-Q8_0.gguf \
  https://huggingface.co/handy-computer/SenseVoiceSmall-gguf/resolve/main/SenseVoiceSmall-Q8_0.gguf
shasum -a 256 /tmp/g26-tc/models/SenseVoiceSmall-Q8_0.gguf
```

### 4. 准备语料

使用仓库既有的 G28-1 回归 fixture（**只读使用，不修改**）：

```
/tmp/voxkite-g28-1-fixtures/{en,zh,ja,ko,yue}.wav
```

它们与本机 sherpa 模型自带的 `test_wavs` 逐字节相同（SHA-256 一致），
因此可与 sherpa 基线直接对照。

### 5. 运行

```sh
cd voxkite/experiments/transcribecpp
go build -o /tmp/g26-tc/tcbench ./cmd/tcbench

/tmp/g26-tc/tcbench \
  -binary /tmp/g26-tc/canonical/build/bin/transcribe-cli \
  -model  /tmp/g26-tc/models/SenseVoiceSmall-Q8_0.gguf \
  -wav    /tmp/voxkite-g28-1-fixtures/en.wav \
  -threads 1 \
  -runs 5
```

输出是 JSON，字段含义：

| 字段 | 含义 |
|---|---|
| `Text` | 转写文本 |
| `DetectedLanguage` | 检测到的语言 |
| `AudioDurationMS` | 输入音频时长 |
| `DecodeMS` | 解码总耗时（mel+encode+decode） |
| `LoadMS` | 模型加载耗时 |
| `WallMS` | 整个子进程的墙钟时间 |
| `ExitCode` | 子进程退出码 |

RTF = `DecodeMS / AudioDurationMS`。

### 6. 本目录自身的校验

```sh
cd voxkite/experiments/transcribecpp
gofmt -l ./...       # 应无输出
go vet ./...         # 应无输出
go test -count=1 ./...
```

## 注意

- 本目录不下载任何模型，也不访问网络；模型与上游产物都必须由使用者在仓库之外准备好。
- 不要把 GGUF、dylib、构建产物或上游源码提交进本仓库。
- 上游的 `--stream-chunk-ms` 对 SenseVoice 会直接报错（该模型不是流式模型），
  长于 30 s 的音频只会给出 WARN 并产出退化文本——分段由调用方（VAD）负责。