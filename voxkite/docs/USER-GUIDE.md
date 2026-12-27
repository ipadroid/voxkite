# Voxkite 用户手册（macOS 本地版）

本手册按“安装 → 模型 → 启动 → 验证 → 排障”组织，所有命令与 JSON 都已
对照当前源码、CLI 帮助与已验收 evidence 核实。示例中的令牌、路径一律用
占位符；不要把你本机的 `credentials.json` 或令牌贴进问题单、聊天记录或仓库。
本手册范围是本机 macOS 的构建与使用，不涉及发布打包、许可证结论或其它平台。

## 0. 先决条件与能力边界

- 操作系统：macOS Intel（x86_64）为已验证环境（Darwin amd64、go1.27.4）。
  其它架构/系统没有在本指南的验证范围内，命令本身仍是同一套，但结果不要
  当作已验收结论。
- 工具：Go（版本见 `voxkite/go.mod`，`go version` 确认）；native 构建需要
  CGO 与 C 编译器（`cc`，Xcode Command Line Tools）。浏览器功能需要
  Chrome 或 Safari，并允许页面使用麦克风。
- 网络：首次构建时 Go 可能需要下载依赖。初次拉取模型和托管 llama.cpp
  运行时也需要网络，准备并校验完成后可离线推理。

两种运行时（`serve --runtime`）：

| 能力 | Embedded（进程内） | Worker（独立子进程） |
|---|---|---|
| ASR/VAD（WAV、麦克风） | 已验收（含浏览器 `/demo/` 端到端，evidence G18-3、S11-03） | 已验收（WAV/CLI/服务路径；浏览器端到端未单独验收） |
| TTS | 已验收（native Kokoro，evidence S10-01、G23-1 系列） | 本手册验证时请求返回 `404 MODEL_NOT_FOUND`：TTS 请用 Embedded，或先看服务日志再判断 |
| Rewrite（托管 LLM） | 已验收 | 已验收（evidence E02、S06-02P 系列；Darwin 托管模式） |
| Embedding | 已验收（evidence E08-01、E02） | 运行时矩阵已验证（E02）；HTTP 挂载以 Embedded 的验收口径为准 |
| mock | 仅链路验证（合成输出） | 仅链路验证 |

“已验收”指有对应 evidence 的真实模型运行记录，不是对所有机器的保证。
任何路径一旦返回错误，请先按第 12 节用错误码定位，不要把 mock 输出或
空结果当成识别结论。

## 1. 安装与构建

在仓库根目录执行。把两个二进制放到同一个目录，Worker 模式会通过
`--worker-path` 找到子进程：

```sh
BASE="$HOME/Library/Application Support/Voxkite"
WORK="$BASE/quickstart"
MODEL_STORE="$BASE/model-library/store"
mkdir -p "$WORK/bin" "$MODEL_STORE"
chmod 700 "$WORK"
CGO_ENABLED=1 go -C voxkite build -p 2 -tags native -o "$WORK/bin/" ./cmd/voxkite ./cmd/voxkite-worker
"$WORK/bin/voxkite" version        # 期望输出 voxkite dev（版本字面量可由 -ldflags 覆写）
"$WORK/bin/voxkite" doctor --help   # 查看 doctor 的 flag；exit 0
```

要点：

- `-tags native` 与 CGO 是真模型能力的开关。普通（无 `native` 标签）
  构建能跑通 mock/契约路径，但 sherpa 类 provider 会返回
  `UNSUPPORTED: ... rebuild with the native build tag`，不要把它的空
  结果当成识别失败或成功。
- `doctor` 只检查默认 ASR/VAD 模型在当前构建里是否可用（见第 2 节的
  模型表），TTS/LLM/Embedding 是否安装请用 `models list` 与各能力的
  首次调用结果确认。

## 2. 模型准备

目录文件是 `voxkite/models/catalog.json`（用 `--catalog` 显式指向仓库内
的绝对路径最稳妥；相对路径取决于你启动命令时所在目录）。常用模型：

| id | 任务 | 验证状态 | 说明 |
|---|---|---|---|
| `sensevoice-int8`（2024-07-17） | ASR | verified | SenseVoice int8，离线 |
| `silero-vad`（v4） | VAD | verified | Silero VAD |
| `kokoro-int8-multi-lang-v1_1`（v1_1） | TTS | verified | Kokoro int8 多语，24 kHz |
| `qwen3-0.6b-q4-k-m` | LLM（Rewrite 默认） | verified | 托管 llama.cpp 改写模型 |
| `qwen3.5-0.8b-q4-k-m` | LLM | unverified | macOS 可显式选用已导入的版本，见下 |
| `qwen3-embedding-0.6b-q8_0` | Embedding | unverified | 1024 维（E02/E08-01 已本地实测） |
| `qwen3-embedding-0.6b-q4_k_m` / `embeddinggemma-300m-q8_0` | Embedding | unverified | 本地矩阵实测过（E02） |
| `parakeet-tdt-0.6b-v3-int8` | ASR（可选） | unverified | 可通过 `models.allow_unverified: true` 显式拉取并用于本地推理；已有校验通过的本地安装也可使用 `models.local_parakeet: true` 单独启用，见 [S14-03](../evidence/S14-03.md) |

已校验条目（verified）直接拉取，不需要改配置：

```sh
CATALOG="$PWD/voxkite/models/catalog.json"
for id in sensevoice-int8 silero-vad kokoro-int8-multi-lang-v1_1 qwen3-0.6b-q4-k-m; do
  if ! "$WORK/bin/voxkite" models verify "$id" --catalog "$CATALOG" --model-cache "$MODEL_STORE"; then
    "$WORK/bin/voxkite" models pull "$id" --catalog "$CATALOG" --model-cache "$MODEL_STORE" || break
    "$WORK/bin/voxkite" models verify "$id" --catalog "$CATALOG" --model-cache "$MODEL_STORE" || break
  fi
done
```

未验证条目默认被拒绝自动下载（返回 `FORBIDDEN`），这是故意的安全开关，
不是故障。只有在你明确接受该制品时，才用一次性本地配置放开
`models.allow_unverified: true` 后拉取（拉取时仍校验大小与 SHA-256）：

```sh
printf 'models:\n  allow_unverified: true\n' > "$WORK/unverified.yaml"
"$WORK/bin/voxkite" models verify qwen3-embedding-0.6b-q8_0 --catalog "$CATALOG" --model-cache "$MODEL_STORE" ||
  "$WORK/bin/voxkite" models pull qwen3-embedding-0.6b-q8_0 \
    --config "$WORK/unverified.yaml" --catalog "$CATALOG" --model-cache "$MODEL_STORE"
```

本手册用 `--model-cache "$MODEL_STORE"` 将模型保存在持久目录。当前机器已整理的
12 个模型、分类入口和下载包见 [README 的本机模型清单](../../README.md#本机模型清单)。
省略此参数时，macOS 默认模型缓存是 `~/Library/Caches/voxkite/models`（可用
`--model-cache` 或环境变量 `VOXKITE_MODEL_CACHE` 改）。已有旧布局缓存
（例如早期的平铺目录）不会被当前 store 当作已安装版本；用
`models list` 看当前 store 的判定（`installed: true/false`），不要靠
目录名猜。`models import <本地目录> --model <模型ID>` 可把你已准备好且与 catalog 清单
完全一致的本地目录导入 store（evidence G18-3 的做法）。

托管 LLM（Rewrite/Embedding 的 llama.cpp）运行时保存在
`~/Library/Caches/voxkite/runtime/llama.cpp/b13051/`；首次使用托管模式
时按锁定的版本下载并校验（evidence G20-1、E08-01）。断网前请先在有网
环境成功跑过一次对应能力。

## 3. 配置与凭据

最小可用的演示配置（只放行页面同源，并开启 TTS）：

```yaml
# $WORK/demo.yaml
server:
  allowed_origins:
    - "http://127.0.0.1:18080"
tts:
  enabled: true
```

可选能力开关（按需逐项开启，改完重启服务；缺省见 `voxkite/configs/eco.yaml`）：

```yaml
tts:
  enabled: true            # 缺省 false；开启后才挂载 /v1/audio/speech
  provider: sherpa
  model: kokoro-int8-multi-lang-v1_1
text:
  cleanup:
    enabled: true          # 缺省 false；开启后才挂载 /v1/text/rewrite
    provider: llamacpp     # 托管本地 llama.cpp；endpoint 留空 = managed
    timeout: 15s           # 留出首次加载时间；按机器速度调整
    model: qwen3-0.6b-q4-k-m   # 或 macOS 上显式选已安装的 qwen3.5-0.8b-q4-k-m
embedding:
  enabled: true            # 缺省 false；开启后才挂载 /v1/embedding/encode
  model: qwen3-embedding-0.6b-q8_0
models:
  allow_unverified: false  # 缺省 false；见第 2 节一次性放开的用法
  # local_parakeet: true   # 仅当你按 S14 口径本地导入 Parakeet 并明确启用时
```

凭据：启动时用 `--token-file` 指定一个**仓库外的**文件（例如
`$WORK/credentials.json`）。文件不存在时服务以 0600 权限自动创建，
内容是两个角色的令牌：

```json
{"inference": "<32 字节随机值的 base64url>", "admin": "<另一个随机值>"}
```

- 推理类接口（转写、TTS、Rewrite、Embedding、实时票据、模型列表）用
  `inference` 令牌做 `Authorization: Bearer <token>`。
- `admin` 令牌只用于管理类接口（`/metrics`、`/v1/system/resources`、
  单个模型 status/download/load/unload）。
- 浏览器测试页里填 `inference`；页面只把令牌放在内存里，填入后输入框
  会清空，刷新页面需要重填，它不会写进本地存储或地址栏。
- 不填 `--token-file` 时默认写到操作系统用户配置目录下的
  `voxkite/credentials.json`。演示与排障时建议显式指定路径，方便找。

Origin 白名单是浏览器功能的前置条件：`server.allowed_origins` 必须与
浏览器里打开的地址**完全一致**（scheme + host + port 都对上）。例如
你从 `http://127.0.0.1:18080/demo/` 打开页面，配置里写
`http://127.0.0.1:18080`；改用 `localhost:18080` 打开时，两边的 host
（以及配置里的 `allowed_hosts`，若你显式设置了它）都要一致。空数组
表示拒绝所有浏览器来源。

## 4. 启动服务

Embedded（推荐先用它把全部能力跑通）：

```sh
"$WORK/bin/voxkite" serve --config "$WORK/demo.yaml" \
  --host 127.0.0.1 --port 18080 --runtime embedded \
  --asr-provider sherpa --vad-provider silero \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --token-file "$WORK/credentials.json" --web-demo
```

Worker（子进程隔离；两个二进制必须都在场，路径用绝对路径）：

```sh
"$WORK/bin/voxkite" serve --config "$WORK/demo.yaml" \
  --host 127.0.0.1 --port 18080 --runtime worker \
  --worker-path "$WORK/bin/voxkite-worker" \
  --asr-provider sherpa --vad-provider silero \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --token-file "$WORK/credentials.json" --web-demo
```

`--web-demo` 只允许 loopback 监听，并把测试页挂到同源的 `/demo/`。未加
这个开关时 `/demo/` 不可用（404），API 仍在。非 loopback 地址必须配
`--tls-cert/--tls-key`；本手册的浏览器示例全部走 loopback。

测试页的模型框都是下拉：填好令牌点“刷新模型列表”后，按 ASR、TTS、
Embedding、生成 LLM 分组列出**本机已安装且当前服务可用**的模型，
默认选中配置里的模型（如 `asr.model`、`embedding.model`、
`text.cleanup.model`）。下拉以模型 id 为准，切换后下一次上传/录音/合成/
编码即用所选模型，不自动下载、也不回退默认。比如本机同时装了
SenseVoice 与 Parakeet 时，两个 ASR 下拉里都有；注意 Parakeet 不支持
ITN，要在同一服务对比两者时把配置设为 `asr.itn: false` 并开
`models.local_parakeet: true`（Parakeet 为 unverified 条目，也可以按第 2 节
用 `models.allow_unverified: true` 同时检查）。TTS 下拉只有当前合成
提供方实际支持的模型，声线下拉随模型给出可用声线（Kokoro 默认
`af_maple`）；Worker 模式没有挂载 TTS 提供方时该下拉为空，这是既有限制。
Embedding 在 `embedding.enabled: true` 时列出已校验的 pinned 模型
（Qwen3 Embedding Q8/Q4、EmbeddingGemma），切换后返回的模型 id、
维度与向量空间都会随之变化。

页面第 7 节是独立的 LLM 生成区：任选已安装的生成模型、输入任意问题，
后端直接调用该模型生成原生回答并标注实际模型与耗时。它不复用 Rewrite
的提示词或管线，也不是公共 Chat API——仅在 `--web-demo` 下经同源、
inference 鉴权的受限路由调用本机托管的 llama-server（复用进程、一次只
运行一个生成模型，切换自动关停上一个；输入、输出与超时都有界）。
未加 `--web-demo` 时此路由不存在（404）。

mock 快速启动（只验证链路，不下载模型）：把两个 provider 换成
`--asr-provider mock --vad-provider mock`，ASR 模型名用 `mock-asr`；
输出是合成文本（`seg-1-xxxxxxxx` 形态），不得当作识别结果引用。

## 5. 验证：health 与状态

```sh
curl -s -w '\nHTTP:%{http_code}\n' http://127.0.0.1:18080/healthz
# HTTP 200，空响应体：进程存活
curl -s -w '\nHTTP:%{http_code}\n' http://127.0.0.1:18080/readyz
# HTTP 200 才表示 runtime 就绪；503 表示还没就绪或模型不可用
"$WORK/bin/voxkite" status --endpoint http://127.0.0.1:18080
# 期望：Live: ok (200) / Ready: ok (200)，退出码 0
```

`/healthz` 与 `/readyz` 不需要鉴权；其余接口都需要上面的 Bearer 规则。
`status` 只探测这两个端点（loopback 的 http 或任意 https），不带令牌。

### Worker 模型管理

Worker 模式使用 admin 令牌访问 `POST /v1/models/<id>/load` 和
`POST /v1/models/<id>/unload`。返回 202 后，用
`GET /v1/operations/<operation_id>` 查询任务结果，用
`GET /v1/models/<id>/status` 查看实际驻留状态。活动会话持有模型时，
卸载返回 `409 MODEL_NOT_READY`。

`GET /v1/system/resources` 返回当前 Worker 的聚合音频缓冲预算
（`audio_budget`），快照最多缓存一秒，重启后从新进程读取。
这个预算独立于模型驻留内存和进程 RSS。

## 6. WAV 转写

CLI：

```sh
"$WORK/bin/voxkite" transcribe path/to/sample.wav \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --asr-provider sherpa --vad-provider silero --model sensevoice-int8 \
  --mode raw --language auto --format json
```

HTTP（`POST /v1/audio/transcriptions`，`multipart/form-data`）。
**所有文本字段必须排在 `file` 之前，`file` 必须是最后一个部分**，
否则后端返回 `400 INVALID_ARGUMENT`：

```sh
TOKEN='<粘贴 credentials.json 里 inference 的值>'
curl -s -H "Authorization: Bearer $TOKEN" \
  -F model=sensevoice-int8 -F language=auto -F response_format=voxkite_verbose \
  -F mode=raw -F purpose=general \
  -F file=@path/to/sample.wav \
  http://127.0.0.1:18080/v1/audio/transcriptions
```

字段与结果：`model` 必填；`language` 缺省 `auto`；`mode` 为
`raw|fast|smart|rewrite`（缺省 `fast`）；`purpose` 为 `general|assessment`
（assessment 强制 `raw`，带其它 mode 返回 422 `ASSESSMENT_POLICY`，且
不会被改写）；`response_format` 为 `json`（默认，只回 `{"text": ...}`）、
`text` 或 `voxkite_verbose`（回 `raw_text`、`selected_text`、`mode`、
`purpose`、`segments`、`warnings`）。WAV 须是 RIFF/PCM16；太长、格式不对
或请求体超限分别返回 413/415/400，错误体里只有固定文案与错误码，不回显
你的文件内容。真实样例（native zh 样本，mode=raw）：

```json
{"raw_text": "开饭时间早上9点至下午5点。", "selected_text": "开饭时间早上9点至下午5点。",
 "mode": "raw", "purpose": "general", "warnings": []}
```

全程结果会随模型/样本变化；这里的文本是单个样本的实测输出，不是质量指标。

### 可选时间轴（verbose_json 与 voxkite_verbose word）

本节英文时间戳、对齐与 OpenAI SDK 示例由仓库根目录的 `make article-api`
启动本机服务，监听 `127.0.0.1:18081`；模型库需已有 Parakeet
（`parakeet-tdt-0.6b-v3-int8`）与 Silero VAD。令牌取默认凭据文件
`"$HOME/Library/Application Support/Voxkite/quickstart/article-credentials.json"`
中的 `inference` 字段，下面的命令只把它读入 `$TOKEN` 变量，**不要打印或提交真实令牌**：

```sh
CREDENTIALS="$HOME/Library/Application Support/Voxkite/quickstart/article-credentials.json"
TOKEN=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["inference"])' "$CREDENTIALS")
```

使用离线英文模型 `parakeet-tdt-0.6b-v3-int8` 时可请求词级时间；`verbose_json` 同时支持段级与词级时间：

```sh
curl -s -H "Authorization: Bearer $TOKEN" \
  -F model=parakeet-tdt-0.6b-v3-int8 -F language=en \
  -F response_format=verbose_json \
  -F 'timestamp_granularities[]=word' \
  -F 'timestamp_granularities[]=segment' \
  -F file=@path/to/sample.wav \
  http://127.0.0.1:18081/v1/audio/transcriptions
```

- `timestamp_granularities[]` 也接受无方括号的 `timestamp_granularities`；只能配合 `verbose_json`，或原生的 `voxkite_verbose` 显式请求 `word`。`word`、`segment` 各最多一次，`verbose_json` 缺省 `segment`；未知值、重复值或与 `json`/`text` 混用返回 400。
- `verbose_json` 默认 `raw`/`general` 且只接受这两个值；`voxkite_verbose` 请求 `word` 时同样限制。普通 `voxkite_verbose` 缺省行为和旧响应不变。
- `verbose_json` 返回 `text`（原文）、`duration`（实际音频秒数；原生流式 WAV 长度未知时省略）、`language`（仅识别结果已知时返回，否则省略）、按需的 `segments [{id,start,end,text}]` 与 `words [{word,start,end}]`。时间以音频起点为 0、单位秒、右开区间；无语音时所选数组为 `[]`。
- 词级时间仅 `parakeet-tdt-0.6b-v3-int8` 提供。模型不支持、时间缺失或错位时返回 422 `UNSUPPORTED`，不会按字数均摊。`voxkite_verbose` 显式请求 `word` 时在原响应追加 `words`，旧 `segments` 保留采样位置。

### 英文文章对齐（POST /v1/audio/alignments）

把固定英文原文对齐到一次原始识别的词时间轴（顺序匹配，不是音素级强制对齐）：

```sh
curl -s -H "Authorization: Bearer $TOKEN" \
  -F model=parakeet-tdt-0.6b-v3-int8 \
  -F language=en \
  -F 'text=Hello, world! Missing.' \
  -F file=@path/to/sample.wav \
  http://127.0.0.1:18081/v1/audio/alignments
```

- 表单字段严格限定为 `model`、`text`（英语原文，字段名是 `text`）、可选 `language`（仅 `en` 或 `auto`，缺省 `auto`），`file` 必须是最后一个部分；其他字段、重复字段或 `file` 后还有字段返回 400。
- 原文在音频解码前校验，不传给模型也不写入日志；上限 65536 字节、4096 词，至少包含拉丁字母。请求沿用原生转写的推理权限、请求体限制与音频时长限制。
- 返回 JSON：`text`（原文）、`raw_text`、`words`、`sentences`、`matched_words`、`coverage`。`words`/`sentences` 的 `start_char`/`end_char` 是原文 Unicode 码点范围，未匹配时 `start`/`end` 为 `null`；部分匹配的句子只覆盖已有锚点。
- 没有可靠匹配时不制造时间，全程本地完成，不调用云端、LLM 或自动下载模型。

### OpenAI SDK 示例

兼容端点 `/openai/v1/audio/transcriptions` 同样支持非流式 `verbose_json` 与 `timestamp_granularities`，Python `openai` SDK 会把列表编码为 `timestamp_granularities[]`；无方括号形式也兼容：

```python
import json
from pathlib import Path
from openai import OpenAI

credentials = Path.home() / "Library/Application Support/Voxkite/quickstart/article-credentials.json"
token = json.loads(credentials.read_text(encoding="utf-8"))["inference"]
client = OpenAI(base_url="http://127.0.0.1:18081/openai/v1", api_key=token)
with open("path/to/sample.wav", "rb") as audio:
    result = client.audio.transcriptions.create(
        model="parakeet-tdt-0.6b-v3-int8",
        file=audio,
        response_format="verbose_json",
        timestamp_granularities=["word", "segment"],
    )
data = result.model_dump()
print(data["text"], data.get("duration"), data.get("language"))
for word in data.get("words") or []:
    print(word["word"], word["start"], word["end"])
```

### 范围限制与降级建议

- 词级时间需要离线英文模型 `parakeet-tdt-0.6b-v3-int8` 与单次非流式识别；`verbose_json` 与词级时间不支持 `stream=true`。兼容端 `stream=true` 只支持 `response_format=json` 的 SSE 转写，且需要流式模型/runtime；`voxkite_verbose` 仅原生端点使用。兼容端点固定 `raw/general`。
- 旧服务缺少 `verbose_json`、`timestamp_granularities` 或 `/v1/audio/alignments` 时，不要猜测字段或伪造时间：省略新选项并退回 `json`/`text`，或使用原生 `voxkite_verbose` 的段级 `segments`（按 `start_sample`/`end_sample` 换算秒）。
- 词级时间返回 422 `UNSUPPORTED` 或对齐端点不可用时，降级为段级时间、整段文本或前端的按段高亮；不要按字符数均摊词时间。对齐结果 `coverage` 低时保留原文与未匹配的 `null` 时间。恢复旧行为只需省略新字段。

## 7. 实时麦克风

浏览器：打开 `http://127.0.0.1:18080/demo/`，在页面第 2 区填模型与令牌，
点“开始”，允许浏览器麦克风权限，说完点“结束”（或“取消”）。页面走的是
同源 WebSocket 实时会话（先用 inference 令牌换一次性 ticket，再建连），
需要第 3 节的 Origin 白名单。Chrome 的真实麦克风 + native 识别与
Safari 的权限/采集流程均有 evidence（G18-3、S11-03）；Firefox 未作为
本手册的验收口径。macOS 的系统隐私（TCC）若拒绝了浏览器访问麦克风，
请在系统设置里给该浏览器授权后重试，页面错误不会显示系统弹窗本身。

CLI：

```sh
"$WORK/bin/voxkite" listen --list-devices --format json
"$WORK/bin/voxkite" listen --device '<枚举出的设备完整 ID>' \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --asr-provider sherpa --vad-provider silero --model sensevoice-int8 --mode raw
# 或限时录音（无交互终端时）：
"$WORK/bin/voxkite" listen --device '<设备 ID>' --duration 10s --format json \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --asr-provider sherpa --vad-provider silero --model sensevoice-int8 --mode raw
```

注意：枚举设备不等于已获授权；录音时中途拔设备会让当前会话失败，重新
枚举设备后再试。SenseVoice 与 Parakeet 的实时路径由服务端分段
（`simulated_streaming`）。需要在录音尚未结束时看到增量，可在 macOS
Embedded 的麦克风下拉选择 `zipformer-streaming-zh-en`。先按第 2 节的
显式 opt-in 配置安装该模型，重启服务并刷新模型列表。页面会显示临时识别
结果，语音停顿后显示已确认片段。Zipformer 使用在线端点检测，不出现在
WAV 批量转写下拉。Worker 仍使用现有 stdio 会话协议。

## 8. TTS（语音合成）

前提：配置 `tts.enabled: true` 且 Kokoro 已拉取校验（第 2、3 节）。
未启用时接口存在但每个请求返回 422 `UNSUPPORTED`。

CLI：

speak 同样读取配置里的 `tts.enabled`；不带 `--config`（或配置里未开启）时
会明确返回 `UNSUPPORTED` 且退出码为 3，不会静默生成空音频：

```sh
"$WORK/bin/voxkite" speak '你好，这是本地合成测试。' --config "$WORK/demo.yaml" \
  --catalog "$CATALOG" --model-cache "$MODEL_STORE" \
  --model kokoro-int8-multi-lang-v1_1 --voice af_maple --output /tmp/tts-out.wav
```

HTTP（`POST /v1/audio/speech`，原生 JSON 接口）：

```sh
curl -s -o /tmp/tts-out.wav -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"input":"你好，这是本地合成测试。","model":"kokoro-int8-multi-lang-v1_1","voice":"af_maple","response_format":"wav"}' \
  http://127.0.0.1:18080/v1/audio/speech
```

`input` 与 `voice` 必填（voice 具体取值以所选模型的能力为准，
`af_maple` 是 CLI 的默认值）；`model` 可省略的前提是 runtime 里只有一个
TTS 模型，多个时必须指明；`speed` 缺省 1；原生接口的
`response_format` 只接受缺省或 `wav`，返回 `audio/wav`。初次验证可用上面的全中文示例；本机实测该声线会拒绝
部分中英混合输入。测试页的音频地址只在页面内存里，替换或离开时释放。

## 9. Rewrite（独立文本改写）

前提：配置 `text.cleanup.enabled: true` 且所选 LLM 已拉取校验、托管
运行时可用。未挂载时返回 503 `UNAVAILABLE`（不是“改写成功”）。

```sh
curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"今天 天气 很 好","mode":"rewrite","style":"concise","purpose":"general"}' \
  http://127.0.0.1:18080/v1/text/rewrite
```

```json
{"raw_text": "今天 天气 很 好", "normalized_text": "今天 天气 很 好",
 "rewritten_text": "今天天气很好", "selected_text": "今天天气很好", "warnings": []}
```

- `mode` 只接受 `smart` 或 `rewrite`；`style` 是闭集
  （缺省、`concise`、`formal`、`casual`），且只在 `rewrite` 模式有意义；
  `purpose` 缺省 `general`，`assessment` 在调用模型前就返回
  422 `ASSESSMENT_POLICY`，原文不会被规范化或改写。
- 失败回退：provider 失败时接口仍可返回 200，但 `selected_text` 是原文，
  `warnings` 里会写明原因（实测示例：provider 超时时
  `rewritten_text` 为原文并带 `rewriter failed: UNAVAILABLE`）。
  判断“是否真改写”要同时看 warnings 与 selected 是否等于 raw，不要只看
  状态码。
- 转写接口的 `mode=smart|rewrite` 在 cleanup 可用时走同一条改写管线；
  cleanup 不可用时会失去改写结果并在 transcript 里给出 warnings。

## 10. Embedding（文本向量）

前提：配置 `embedding.enabled: true` 并选定已安装的 embedding 模型；
未开启时该路径不挂载，返回 404 `MODEL_NOT_FOUND`。原生接口
`POST /v1/embedding/encode`：

```sh
curl -s -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"model":"qwen3-embedding-0.6b-q8_0","input":["你好，世界。","A small synthetic sentence."],"profile":"raw-v1"}' \
  http://127.0.0.1:18080/v1/embedding/encode
```

响应包含 `model`、`version`、`vector_space_id`、`profile`、`dimensions`、
`embeddings`（与输入同序的二维数组），能力支持时还有 `usage`。实测
片段：该模型为 1024 维，`vector_space_id` 以 `vxs1:` 开头；向量的具体
数值随模型版本与输入变化，不要把示例数值写死在你的代码里。

CLI 与示例程序：

```sh
VOXKITE_TOKEN="$TOKEN" "$WORK/bin/voxkite" embed --endpoint http://127.0.0.1:18080 \
  --model qwen3-embedding-0.6b-q8_0 --profile raw-v1 --text '你好，世界。'
VOXKITE_TOKEN="$TOKEN" CGO_ENABLED=0 go -C voxkite run ./examples/embedding \
  -endpoint http://127.0.0.1:18080 -model qwen3-embedding-0.6b-q8_0 -query 'check the weather forecast'
```

约束（原生接口）：`profile` 必填，闭集为 `raw-v1`、
`retrieval-query-v1`、`retrieval-document-v1`；`input` 接受单个字符串或
数组，1–8 条、每条与总量都有上限，空串和 NUL 会被拒绝；
`dimensions` 可省略（模型原生维度）或填非负整数，越界维度由模型能力
拒绝（不要假设任意截断都合法）。不同向量空间（模型/版本/profile 组合
不同）的向量不能混用，换模型后要重建你的索引。

向量空间提醒：同一模型与 profile 下 query/document 必须落在同一个
空间；检索类 profile（`retrieval-query-v1` / `retrieval-document-v1`）
要成对使用，混用 `raw-v1` 建的索引与 query 向量没有可比性。

## 11. OpenAI-compatible 路径的边界

`/openai/v1/...` 是兼容子集，不是完整 OpenAI API；超出下列边界的请求
会被明确拒绝（多为 400/422），请按错误码改请求，不要猜测服务端行为：

| 路径 | 支持 | 明确拒绝/边界 |
|---|---|---|
| `POST /openai/v1/audio/transcriptions` | `file`+`model`（必填）、`language`、`response_format=json\|text\|verbose_json`、`timestamp_granularities[]`（`word`/`segment`，也接受无方括号写法）、`stream` | `stream=true` 仅允许 `json` 并返回 SSE（`transcript.text.delta`/`transcript.text.done`），需要流式模型/runtime，不支持时返回 400 并提示用 `stream=false`；`verbose_json` 与词级请求固定 `raw/general` 且非流式；不支持 `voxkite_verbose` 与多余字段（上限 8 个表单部分；粒度字段可重复但同值只能一次）；文件上限 8 MiB；只接受单声道 16 kHz WAV；并发只有一个槽位，其余返回繁忙类错误；`duration` 按实际 PCM 计算，`language` 未知时省略 |
| `POST /openai/v1/audio/speech` | `input`、`model`、`voice`（必填）、`speed`、`response_format=wav\|pcm` | `speed` 限 0.5–2；`pcm` 要求 24 kHz 单声道模型；`stream_format` 只能是 `audio`（实际仍是整段缓冲返回）；`instructions` 不支持；未知 JSON 字段被拒绝；mp3 等格式返回 422 并提示 wav/pcm |
| `POST /openai/v1/embeddings` | `model`、`input`（字符串或数组）、`dimensions`、`encoding_format=float\|base64` | 不接受原生接口的 `profile` 字段；条数/长度上限与原生接口相同；响应带 `X-Voxkite-Vector-Space-Id`、`X-Voxkite-Model-Version` 头，空间身份要以这两个头为准；未验证的维度/空间一致性会返回 503 |
| `GET /openai/v1/models[/<id>]` | 列出 runtime 当前可调用的 ASR 模型 | 不罗列 catalog 全表；不可调用的 id 返回 404 |
| 其它 `/openai/v1/*` | — | 未挂载的路径返回 404（`model_not_found` 形态） |

批量与流式总结：Embedding 的批量是“一次调用多条、整批成功或失败”；
TTS 兼容路径不是流式返回（服务端缓冲整段 WAV 后一次返回）。转写兼容端在
`response_format=json` 且 `stream=true` 时返回 SSE（`transcript.text.delta`
与 `transcript.text.done`），但需要底层模型/runtime 支持真流式，否则返回
400 并提示 `stream=false`；`verbose_json` 与 `timestamp_granularities` 仅
支持非流式。`voxkite_verbose` 一次返回带分段的完整结果，`verbose_json` 一次
返回按需的词级/段级时间轴。`/v1/audio/alignments` 是原生端点，不在
`/openai/v1/` 下。需要接收原生会话逐段事件时，使用原生实时 WebSocket。

## 12. 排障

先看四样东西：服务启动日志、`curl` 的 HTTP 状态与
`error.code`、`models list/verify` 的判定、浏览器页面的状态行。
错误体只含固定文案与错误码，不含你的文本、令牌或本机路径。

| 现象 | 先查什么 | 处理 |
|---|---|---|
| `401 UNAUTHENTICATED` | 用的是哪个文件里的哪个字段 | 改用 `credentials.json` 的 `inference` 值；页面里重填（刷新即清空）。确认没有把引号/空格粘进去 |
| `403 FORBIDDEN`（浏览器） | 页面地址与 `allowed_origins` 是否逐字一致 | 同一 scheme/host/port；不要混用 `localhost` 与 `127.0.0.1` 两套写法。若你显式设了 `allowed_hosts`，把当前 Host:port 也加进去 |
| `404 MODEL_NOT_FOUND` 且为转写 | 模型 id 拼写、是否已 pull/verify、是否误把 mock 名用于 native | `models pull <id>` 后 `models verify`；native 用 `sensevoice-int8`，mock 才用 `mock-asr` |
| `404` 且为 Embedding | `embedding.enabled` 是否为 true、是否重启 | 开启开关并选已安装模型后重启；404 表示接口未挂载，不是模型名错 |
| `422 UNSUPPORTED` 且为 TTS | `tts.enabled`、Kokoro 是否 installed | 开启开关、pull+verify Kokoro 后重启 |
| `422 ASSESSMENT_POLICY` | 请求带了 assessment + 非 raw 模式（或独立改写带 assessment） | assessment 只能用 raw；这是策略拒绝，改配置也绕不过 |
| `503 UNAVAILABLE` 且为 Rewrite | `text.cleanup.enabled`、LLM 是否 installed、托管运行时是否可用 | 按第 2/3 节补开关与模型后重启；若返回 200 但带 `rewriter failed` warning，那是回退结果，仍需修 provider |
| `503` 且为 `/readyz` | runtime 还没起来或模型不可用 | 看启动日志；用 `doctor`（ASR/VAD）与 `models list` 逐项核对，不要先改配置到处试 |
| `UNSUPPORTED: ... native ...` | 构建没带 `-tags native`（或 CGO 被关掉） | 用第 1 节的命令重新构建两个二进制 |
| catalog 不存在 | `--catalog` 相对路径错位 | 从仓库根运行并传绝对路径 `$PWD/voxkite/models/catalog.json` |
| pull 未验证模型报 `FORBIDDEN` | `models.allow_unverified` 默认 false | 确认要这个制品后，用一次性本地配置放开（第 2 节）；不要全局长期打开 |
| 麦克风无声/无权限弹窗 | 浏览器站点权限、系统 TCC、默认输入设备 | 在浏览器与系统设置里允许该站点/浏览器用麦克风，确认默认输入是你要的物理设备；用 `listen --list-devices` 交叉核对 CLI 路径 |
| 页面能开但连接检查失败 | 页面不是从配置的 origin 打开的，或服务绑错端口 | 用 `--host 127.0.0.1 --port` 与浏览器地址逐项对齐；先用 `curl /healthz` 排除服务未启动 |
| 端口占用 | 本机已有进程占用 18080 | 换端口时同步改 `allowed_origins` 与浏览器地址；不要杀不属于你的进程 |
| Rewrite/Embedding 首次调用慢或失败 | 托管 llama.cpp runtime 未下载完整 | 在有网环境让其完成一次下载与校验；看服务日志里的运行时错误码，离线后不要删 runtime 缓存 |

仍未解决时，记录：平台与构建方式（是否 native）、模型 id 与
`models verify` 结果、请求路径、HTTP 状态与 `error.code`、服务日志中
对应 request_id 的行（不要附令牌、音频或完整转写）。

## 附录：命令速查

```sh
voxkite version
voxkite doctor [--catalog <path>] [--model-cache <path>] [--format json]
voxkite models list [--catalog <path>] [--model-cache <path>] [--format json]
voxkite models pull <id> [--version <v>] [--catalog <path>] [--model-cache <path>] [--config <yaml>]
voxkite models verify <id> [--version <v>] [--catalog <path>] [--model-cache <path>]
voxkite serve [--config <yaml>] [--runtime embedded|worker] [--worker-path <path>]
              [--host 127.0.0.1] [--port 18080] [--catalog <path>] [--model-cache <path>]
              [--token-file <path>] [--asr-provider sherpa|mock] [--vad-provider silero|mock] [--web-demo]
voxkite status [--endpoint <url>] [--format text|json] [--timeout 3s]
voxkite transcribe <file.wav> [--model <id>] [--mode raw|fast|smart|rewrite]
                   [--language <lang>] [--format text|json] [catalog/cache/provider flags]
voxkite listen [--list-devices] [--device <id>] [--duration 10s] [--format text|json] [...]
voxkite speak [text] [--output <file.wav|->] [--voice af_maple] [--speed 1] [--model <id>] [...]
voxkite embed (--endpoint <url> | --config <yaml>) --model <id> --profile <profile>
              [--dimensions n] (--text <text> | --input-file <string[].json>) [--json]
```

带 `[...]` 的省略部分与同组命令共享 `--catalog/--model-cache/--config`
与各 provider flag，以各命令 `-h` 输出为准。仓库级检查：
`make check`、`make native-test` 与
`node --test voxkite/examples/web/*.test.*` 的适用范围见根 README。
