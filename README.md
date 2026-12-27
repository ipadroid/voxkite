# VoxKite

[English](README.en.md) · [中文官网](https://voxkite.pages.dev/zh) · [桌面用户手册](USER_GUIDE.md) · [语音运行时手册](voxkite/docs/USER-GUIDE.md)

VoxKite 桌面端提供系统听写、实时字幕、音视频转写、语音朗读和按需模型管理。第一次用请先阅读[安装与验证](https://voxkite.pages.dev/zh/docs/getting-started)。

Voxkite 是本地优先、离线运行的语音运行时（Go）：在本机进程内或隔离的
worker 子进程里做语音转写（ASR + VAD）、语音合成（TTS）、文本改写
（Rewrite）和文本向量（Embedding），并通过 CLI、HTTP 服务和浏览器测试页
提供。它不是云服务：模型下载完成后，推理在本机完成。

- 完整操作说明：[用户手册](voxkite/docs/USER-GUIDE.md)（安装 → 模型 →
  启动 → 验证 → 排障，含每项能力的配置、调用示例与典型结果）。
- 浏览器测试页说明：[voxkite/examples/web/README.md](voxkite/examples/web/README.md)。
- 设计规范（冻结）：`voxkite/docs/voxkite-design/README.md`；
  Go 模块在 `voxkite/`（`github.com/ipadroid/voxkite`）。

## 先决条件（macOS，本指南验证范围）

- macOS Intel（x86_64）机器上已实际验证；其它架构未作为本指南的承诺范围。
- Go 1.27.4（`voxkite/go.mod` 锁定的版本；本机其它补丁版本可构建，
  但请以 `go version` 输出为准记录）。
- native 构建需要 CGO 与本机 C 编译器（Xcode Command Line Tools 的
  `cc`）。只用 mock 快速验证时不需要 native，但也得不到真实识别。
- 可选：Chrome 或 Safari（打开 `/demo/` 测试麦克风时需要浏览器同意
  麦克风权限；页面须从 loopback 地址以 http/https 打开）。
- 首次拉模型需要能访问模型下载地址的网络；模型拉好并校验后可离线运行。
  默认不会静默下载未验证模型。

## 本机模型清单

截至 2026-12-15，当前本机持久模型库安装了 16 个模型版本，清单文件合计约 **5.23 GiB**（5,351.53 MiB）。
下表大小以 `models/catalog.json` 列出的安装文件字节数为准，单位为 MiB（1 MiB = 1,048,576 字节）。
完整版本、上游下载地址、文件名和 SHA-256 见[模型清单](voxkite/models/catalog.json)。
表中的提交哈希使用短写，实际目录使用完整值。

| 功能 | 模型 · Voxkite ID | 版本或制品修订 | 格式 / 量化 | 大小 |
| --- | --- | --- | --- | ---: |
| 离线转写，支持中英日韩粤，当前默认 | SenseVoice Small · `sensevoice-int8` | `2024-07-17` | ONNX / INT8 | 229.36 MiB |
| 离线多语转写，可与 SenseVoice 对比 | Parakeet TDT 0.6B v3 · `parakeet-tdt-0.6b-v3-int8` | `asr-models-719769366` | ONNX / INT8 | 639.52 MiB |
| 离线中英带标点转写（文件、听写与分段字幕） | X-ASR Zipformer · `x-asr-zipformer-zh-en-punct-int8` | `2026-06-03` | ONNX / INT8 | 166.86 MiB |
| 中英真流式字幕（Embedded / 桌面端实时字幕） | Sherpa Zipformer Small · `zipformer-streaming-zh-en` | 2023-02-16，资产 `asr-models-157661357` | ONNX / FP32 | 109.90 MiB |
| 中英带标点真流式字幕（160ms 分块） | X-ASR Streaming Zipformer 160ms · `x-asr-160ms-streaming-zipformer-zh-en-punct-int8` | `2026-06-05` | ONNX / INT8 | 161.39 MiB |
| 中英带标点真流式字幕（480ms 分块） | X-ASR Streaming Zipformer 480ms · `x-asr-480ms-streaming-zipformer-zh-en-punct-int8` | `2026-06-05` | ONNX / INT8 | 161.39 MiB |
| 检测语音和停顿，为离线转写分段 | Silero VAD · `silero-vad` | `v4` | ONNX / FP32 | 0.62 MiB |
| 中英语音合成，24 kHz，103 个声线 | Kokoro 82M · `kokoro-int8-multi-lang-v1_1` | `v1_1` | ONNX / INT8 | 205.26 MiB |
| 中英语音合成，可选非量化版 | Kokoro 82M · `kokoro-multi-lang-v1_1` | `v1_1` | ONNX / FP32 | 406.82 MiB |
| LLM 直答、可配置用于改写 | Qwen2.5 0.5B Instruct · `qwen2.5-0.5b-instruct-q4-k-m` | `9217f5db` | GGUF / Q4_K_M | 468.64 MiB |
| LLM 直答、可配置用于改写 | Qwen3 0.6B · `qwen3-0.6b-q4-k-m` | `50968a44` | GGUF / Q4_K_M | 378.33 MiB |
| LLM 直答、可配置用于改写 | Qwen3 0.6B · `qwen3-0.6b-q8_0` | `23749fef` | GGUF / Q8_0 | 609.82 MiB |
| LLM 直答、当前 Demo 文本改写模型 | Qwen3.5 0.8B · `qwen3.5-0.8b-q4-k-m` | `6ab46149` | GGUF / Q4_K_M | 507.85 MiB |
| 语义检索，1024 维 | Qwen3 Embedding 0.6B · `qwen3-embedding-0.6b-q8_0` | `370f27d7` | GGUF / Q8_0 | 609.54 MiB |
| 语义检索，1024 维 | Qwen3 Embedding 0.6B · `qwen3-embedding-0.6b-q4_k_m` | `4e668f77` | GGUF / Q4_K_M | 378.11 MiB |
| 语义检索，768 维 | EmbeddingGemma 300M · `embeddinggemma-300m-q8_0` | `0f741b5a` | GGUF / Q8_0 | 318.14 MiB |

### Kokoro 1.1 精度对比

在「语音合成 → 合成模型」中切换 INT8 和 FP32，保持音色、语速与输入一致。FP32 的模型 ID 为 `kokoro-multi-lang-v1_1`，默认仍为 INT8。调用 API 对比时显式传入模型 ID。

接入同规格权重时，在 `voxkite/models/catalog.json` 中登记独立 ID、版本、来源、许可、归档和逐文件摘要。声明 `kokoro:v1_1`、`voices:103` 和 `sample_rate:24000`，清单根目录只放一份 ONNX 权重，音色顺序、词典和 tokens 必须兼容。用 `voxkite models import` 导入并执行 `voxkite models verify`。只复制权重不会生成安装标记。桌面普通列表另需审核准入并更新应用内置目录。添加其他架构或改变音色布局前需单独验证适配。

### 持久目录与 Demo 启动

本机模型库在 `~/Library/Application Support/Voxkite/model-library/`，可以直接备份整个目录。

| 子目录 | 内容 |
| --- | --- |
| `store/<模型 ID>/<完整版本>/` | 桌面端默认复用目录、Demo 和 CLI（指定 `--model-cache`）实际读取的已安装模型 |
| `by-task/{asr,vad,tts,llm,embedding}/` | 按用途浏览的入口，链接到 `store/`（当前涵盖早期 13 个模型，新增 X-ASR 模型位于 `store/`） |
| `archives/{asr,tts}/` | SenseVoice、Parakeet、Zipformer 和 Kokoro（INT8 / FP32）的原始下载包，可用于离线重装 |
| `experimental/asr/` | transcribe.cpp 实验用 SenseVoice Small GGUF Q8_0（240.98 MiB，转换基于 `3eb3b4e`） |
| `runtime-backup/` | llama.cpp b13051 本机运行时备份 |
| `catalog.json` | 本机模型库同步的模型清单快照（与仓库 `voxkite/models/catalog.json` 一致） |

运行命令时把 `--model-cache` 指向 `store/`。在 Finder 中按 `⌘⇧G`，输入
`~/Library/Application Support/Voxkite/model-library/by-task` 可按用途查看。

```sh
BASE="$HOME/Library/Application Support/Voxkite"
LIBRARY="$BASE/model-library"
"$BASE/demo/bin/voxkite" models list --catalog "$LIBRARY/catalog.json" --model-cache "$LIBRARY/store"
"$BASE/demo/start.sh"   # 18080 未被占用时启动，打开 http://127.0.0.1:18080/demo/
```

Demo 的启动脚本、配置和凭据都在 `$BASE/demo/`。如果默认缓存中的 llama.cpp
运行时被清理，可先用 `ditto "$LIBRARY/runtime-backup" "$HOME/Library/Caches/voxkite/runtime"`
从备份恢复，再启动 Demo。其他机器可按下方步骤新建自己的模型库。

### 模型管理、目录与更新逻辑

- **存储路径与 Catalog 解析**：
  - 桌面端（`VoxkiteDesktop`）优先读取 `VOXKITE_MODEL_CACHE` 与偏好 `general.modelCacheDir`，macOS 默认复用 `~/Library/Application Support/Voxkite/model-library/store`；可在桌面端「模型管理」页面查看、切换或恢复默认目录，修改受管服务目录时会自动优雅重启受管 Daemon 使其生效。
  - CLI（`voxkite`）默认使用 `VOXKITE_MODEL_CACHE` 或系统缓存目录（macOS 为 `~/Library/Caches/voxkite/models`）；使用本机持久模型库时通过 `--model-cache` 指向 `store/`。
  - 桌面端与打包应用（`package-macos.sh`）优先使用 `.app` 内置的 `Contents/Resources/catalog.json`（构建时从 `voxkite/models/catalog.json` 同步），开发态兜底读取工作目录的 `models/catalog.json`；CLI 可通过 `--catalog` 或 `VOXKITE_CATALOG` 指定清单。
- **桌面端离线导入**
  打开「模型管理 → 导入本地模型」，选择官方压缩包、模型文件或完整文件夹。若模型有附属文件（如 Silero 的 LICENSE），请把它们一起放在同一目录。也可打开导入目录，放入文件后重新扫描。核对识别结果并同意许可后，点击「确认导入」。应用会按清单再次校验并写入模型库，保留源文件，不自动加载或切换模型。无法匹配的文件不会安装。唤醒模型仍通过专用安装入口管理。
- **更新模型清单**
  「刷新状态」只查询当前模型。「刷新清单」才会联网获取 HTTPS 清单及其签名。更换清单地址不会更换受信任的发布公钥。只接受已验证、许可明确且不覆盖已有模型的新增条目，不会下载模型。若有新增，完成当前任务后退出并重开应用，在高级模式查看。若后台服务仍在使用旧清单，按提示重启本地服务。外部独立服务不受影响。
- **普通模式与高级模式准入**：
  - 桌面端普通模式仅展示 `verification: verified` 且列入基础准入白名单的模型（`silero-vad`、`sensevoice-int8`、`kokoro-int8-multi-lang-v1_1`、`kokoro-multi-lang-v1_1`、`qwen3-0.6b-q4-k-m`、`qwen2.5-0.5b-instruct-q4-k-m`、`qwen3-0.6b-q8_0`）；开启「高级模式」后展示 `catalog.json` 中的全部真实条目（含 `unverified` 候选）。
- **流式字幕与离线 ASR 隔离及清单自动匹配**：
  - 带有 `true_streaming` 能力的流式模型（`zipformer-streaming-zh-en`、`x-asr-160ms-streaming-zipformer-zh-en-punct-int8`、`x-asr-480ms-streaming-zipformer-zh-en-punct-int8`）在桌面端与偏好校验中单列为「实时字幕（`audio.captionModel`）」，不可用于普通离线识别或听写；离线模型 `x-asr-zipformer-zh-en-punct-int8` 可用于文件转写、普通识别、听写与分段实时字幕。
  - 在线 transducer 模型支持从 `catalog.json` 文件清单自动解析 `encoder*.onnx`、`decoder*.onnx`、`joiner*.onnx` 与 `tokens.txt` 四件套文件名，兼容不同制品命名。
- **下载、导入、校验与生命周期管理**：
  - 桌面端安装前要求用户显式确认许可协议（未确认拒绝下载并返回 `LICENSE_NOT_ACCEPTED`），通过 Daemon `/v1/models/{id}/download` 异步拉取并推送进度；本地检测优先检查 `<cacheDir>/<modelID>/<version>`（兼容 `<cacheDir>/<modelID>`），自动忽略 `.lock`、`.tmp`、`.part` 及隐藏临时文件。
  - CLI `voxkite models pull` 默认拒绝 `unverified` 与 `blocked` 模型（除非配置 `models.allow_unverified: true`）；`voxkite models import <path> --model <id>` 支持离线导入（`unverified` 模型要求在 `catalog.json` 中记录 `evidence`）。所有安装均经 staging 逐文件校验大小与 SHA-256 后原子落盘，并由跨进程 `<version>.lock` 文件锁保护；桌面端支持加载/卸载、自加载配置、一键释放空闲模型及调用 `voxkite models remove` 安全删除已卸载模型。

## 第一次跑通（照抄，真实识别）

```sh
# 在仓库根目录执行。模型放在用户的持久目录。
BASE="$HOME/Library/Application Support/Voxkite"
WORK="$BASE/quickstart"
MODEL_STORE="$BASE/model-library/store"
mkdir -p "$WORK/bin" "$MODEL_STORE"
chmod 700 "$WORK"

# 1) 构建两个二进制（带 native 标签才有真模型能力）
CGO_ENABLED=1 go -C voxkite build -p 2 -tags native -o "$WORK/bin/" ./cmd/voxkite ./cmd/voxkite-worker
"$WORK/bin/voxkite" version

# 2) 仅在本地校验失败时拉取 ASR + VAD，已有模型直接复用
CATALOG="$PWD/voxkite/models/catalog.json"
"$WORK/bin/voxkite" models verify sensevoice-int8 --catalog "$CATALOG" --model-cache "$MODEL_STORE" ||
  "$WORK/bin/voxkite" models pull sensevoice-int8 --catalog "$CATALOG" --model-cache "$MODEL_STORE"
"$WORK/bin/voxkite" models verify silero-vad --catalog "$CATALOG" --model-cache "$MODEL_STORE" ||
  "$WORK/bin/voxkite" models pull silero-vad --catalog "$CATALOG" --model-cache "$MODEL_STORE"
"$WORK/bin/voxkite" doctor --catalog "$CATALOG" --model-cache "$MODEL_STORE"

# 3) 只允许本机演示页面同源访问
cat > "$WORK/demo.yaml" <<'EOF'
server:
  allowed_origins:
    - "http://127.0.0.1:18080"
EOF

# 4) 启动 Embedded 服务并挂载 /demo/
"$WORK/bin/voxkite" serve --config "$WORK/demo.yaml" \
  --host 127.0.0.1 --port 18080 --runtime embedded \
  --asr-provider sherpa --vad-provider silero \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --token-file "$WORK/credentials.json" --web-demo
```

服务启动后，在另一个终端验证：

```sh
WORK="$HOME/Library/Application Support/Voxkite/quickstart"
MODEL_STORE="$HOME/Library/Application Support/Voxkite/model-library/store"
CATALOG="$PWD/voxkite/models/catalog.json"  # 在仓库根目录执行
curl -s -w '\nHTTP:%{http_code}\n' http://127.0.0.1:18080/healthz   # 期望 HTTP 200（空响应体）
curl -s -w '\nHTTP:%{http_code}\n' http://127.0.0.1:18080/readyz    # 期望 HTTP 200
"$WORK/bin/voxkite" status --endpoint http://127.0.0.1:18080        # 期望 Live/Ready 均为 ok
```

找到 inference 令牌（页面上要填的）——服务首次启动时会按权限 0600 创建
`credentials.json`；不想手抄整行时只打印 inference 字段：

```sh
python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["inference"])' "$WORK/credentials.json"
```

浏览器打开 <http://127.0.0.1:18080/demo/>：页面的“检查连接”应显示
`/healthz 与 /readyz 均可用`。填入上面的令牌后点“刷新模型列表”：各区模型框是
下拉，只列本机已安装并可用的模型（默认选中配置里的模型），选哪个下一次请求就用哪个，
刷新不会下载。对麦克风点“开始”说话，再点“结束”，原文区会显示转写；
页面第 7 节是独立的 LLM 生成区，可换不同生成模型用同一问题对比回答。
选一个 WAV 文件也可以直接转写（可先用刚拉好的模型档案自带的样本冒烟：
`"$MODEL_STORE/sensevoice-int8/2024-07-17/test_wavs/zh.wav"`）。

命令行直跑一次文件转写（不依赖浏览器）：

```sh
"$WORK/bin/voxkite" transcribe "$MODEL_STORE/sensevoice-int8/2024-07-17/test_wavs/zh.wav" \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --asr-provider sherpa --vad-provider silero --model sensevoice-int8 --mode raw --format json
```

TTS 在页面第 4 节合成（需拉取 `kokoro-int8-multi-lang-v1_1` 并设置
`tts.enabled: true` 后重启，详见[用户手册](voxkite/docs/USER-GUIDE.md#8-tts语音合成)）。

## mock 快速验证（不是识别）

不想下载模型、只想确认服务和页面链路时，按上文构建二进制并创建 `demo.yaml`，跳过拉取模型，再用 mock provider 启动。页面刷新模型列表后 ASR 下拉只有 `mock-asr`。

```sh
"$WORK/bin/voxkite" serve --config "$WORK/demo.yaml" \
  --host 127.0.0.1 --port 18080 --runtime embedded \
  --asr-provider mock --vad-provider mock \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --token-file "$WORK/credentials.json" --web-demo
```

mock 的转写是合成文本（形如 `seg-1-xxxxxxxx`），证明的是鉴权、同源、
WebSocket 与页面流程，**不证明识别质量**。手册中凡写“真实结果”的，
均指 native 模型输出；mock 结果会明确标注 synthetic。

## 功能与限制（摘要）

- ASR/VAD：离线转写支持 SenseVoice、Parakeet 与 X-ASR Zipformer（带中英标点），使用 Silero VAD 分段，支持 WAV 与 WebSocket 分段转写；真流式实时字幕支持 Sherpa Zipformer（`zipformer-streaming-zh-en`）及 X-ASR 160ms / 480ms 流式 Zipformer（带中英标点）。
- TTS：Kokoro（`tts.enabled: true` 才挂载），返回 WAV。
- Rewrite：`text.cleanup.enabled: true` + 本地 LLM 托管运行时；
  失败时后端回退原文并给出 warnings，不会静默改写原文。
- Embedding：`embedding.enabled: true` + 本地 embedding 模型；
  默认不挂载。已校验的 pinned 模型（Qwen3 Q8/Q4、EmbeddingGemma）可在页面下拉中切换。
- LLM 直答：仅 `--web-demo` 的页面第 7 节，按下拉选已安装的生成模型发任意问题；
  不走 Rewrite、不是公开 Chat API，同一时刻只运行一个生成模型。
- OpenAI-compatible 路径（`/openai/v1/...`）是子集：批量与流式有
  明确边界（见手册第 11 节），不要当作完整 OpenAI API 使用。
- 浏览器 `/demo/` 与麦克风端到端在 Embedded 路径已验收（Chrome 与
  Safari，见手册引用）；Worker 路径的浏览器流程与实测边界见手册第 0 节
  与第 12 节排障。

## 仓库命令

```sh
make build        # go build ./...（根目录）
make check        # gofmt + vet + CGO_ENABLED=0 构建/测试 + race 测试
make native-test  # native 标签测试，需要真实模型；无模型时应明确 SKIP
node --test voxkite/examples/web/*.test.*          # Web 示例 Node 测试
GOPROXY=off go -C voxkite test -race ./examples/web
```

更多 SDK/示例：`voxkite/examples/embedding/README.md`（向量检索示例）、
`voxkite/examples/mic/README.md`（macOS 麦克风验收）、
`voxkite/examples/web/README.md`（浏览器测试页与 mock 冒烟）。

## macOS 开发环境清理

维护者每周一 10:00（本机时间）清理一次。若有任务正在使用相关目录，顺延至当天空闲时段。每轮开发验收后同时清理该轮闲置的 worktree、分支和可重建制品。[协作规则](AGENTS.md#定期清理开发环境)

| 目录 | 内容与处理方式 |
| --- | --- |
| `~/.t3/worktrees/Voxkite/`、`<仓库>/.worktrees/`，以及 Git 列出的其他路径 | 子任务 checkout；检查任务状态及本地文件，使用 `git worktree remove` 移除闲置的干净 checkout。 |
| `${TMPDIR:-/tmp}`（macOS 通常在 `/var/folders/…/T/`） | `voxkite-worker-integration<数字>`、`voxkite-worker-e2e<数字>` 是测试生成的 Worker 二进制目录；`voxkite-regression-store-<数字>` 是回归测试导入的临时模型副本；`voxkite-serve-<数字>.yaml` 是服务生成的临时配置。只删除超过一小时、任务已结束且未被进程使用的条目。 |
| `/tmp/voxkite-*`（macOS 实际位于 `/private/tmp/`） | 手工验收的临时目录，可能包含 `bin/`、`compile-cache/`、`venv/`、日志、语音样本或模型副本，也可能是注册过的 Git worktree。按用途逐项检查。删除已确认可重建的二进制和缓存。模型副本用 SHA-256 核对持久副本后，整组清理临时安装目录。 |
| `voxkite/bin/`、`voxkite/dist/` | 仓库内自行构建的二进制和打包输出。确认没有正在运行的进程或需要保留的发布包后，删除具体的本地构建输出。 |
| `~/Library/Application Support/Voxkite/`、`~/Library/Caches/voxkite/{models,runtime}/` | 持久模型库、Demo 文件与凭据、默认模型缓存和 llama.cpp 运行时。均保留，离线推理和本机验收会复用这些文件。 |
| `voxkite/benchmarks/results/`、`voxkite/evidence/` | 原始测量和验收证据。保留本目录及证据引用的唯一日志、录音、模型或制品。 |
| 本地 Git 目录的 `cleanup-recovery/` | 批量清理时保存分支名和原 SHA，等价补丁分支另有经验证的 Git bundle。用 `git rev-parse --absolute-git-dir` 找到实际路径。 |

### 清理步骤

1. 在仓库根目录盘点。以下命令只列候选，文件年龄和名字只用于筛选。

   ```sh
   git worktree list --porcelain
   git branch --merged main
   git worktree prune --dry-run --verbose
   temp_root="${TMPDIR:-/tmp}"
   find -E "$temp_root/" -mindepth 1 -maxdepth 1 -mmin +60 \
     \( -type d -regex '.*/voxkite-(worker-(e2e|integration)|regression-store-)[0-9]+' \
        -o -type f -regex '.*/voxkite-serve-[0-9]+\.yaml' \) -print
   df -h .
   ```

2. 对每个 worktree 用 `git -C "$worktree" status --short --untracked-files=all --ignored=matching` 检查本地内容。查实任务已结束、文件均可恢复后，用 `git worktree remove -- "$worktree"` 移除。临时开发分支无 checkout 且 `git merge-base --is-ancestor "$branch" main` 成功后，用 `git branch -d -- "$branch"` 删除。独有提交已通过 cherry-pick 全部落地的分支，按 [AGENTS.md 的备份规则](AGENTS.md#定期清理开发环境) 另行核对和归档。
3. 对选定的测试目录先用 `lsof +D "$candidate"` 查占用，对单个文件用 `lsof "$candidate"`。结合任务和进程状态确认路径闲置后，只删除明确选中的文件或目录。避免对整个系统临时目录、项目模型库或共享 Go 缓存做批量删除。
4. 复查 Git 状态和磁盘空间，记录清理日期、数量、空间变化和恢复位置。

## 开源许可

项目自有源代码采用 [Apache-2.0](LICENSE)。第三方依赖和素材适用各自的许可；模型权重、品牌标识和产品截图不随源代码一并授权。详见[第三方许可说明](THIRD_PARTY_NOTICES.md)。
