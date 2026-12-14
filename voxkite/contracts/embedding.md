# Embedding v1

## Runtime 与 provider

调用方通过 speech.EmbeddingRuntime 检测扩展能力。Embed 使用显式的本地模型 ID。已配置 alias 必须解析到固定 catalog 版本，并在响应中返回解析后的 ID 和版本。产品通过现有 scheduler、模型租约和驻留预算执行编码。服务只在相应实现和实测已就绪时公布该能力。

EmbeddingModel 在同一运行时工作内先对已经套用 profile 的文本执行 CountTokens，再调用 Encode。计数必须包括推理实际使用的特殊 token。provider 若同时获得后端报告的计数，应校验它与计数步骤一致。CountTokens 无法提供可信结果时拒绝提交整批任务。取消结束调用方的等待。运行中的 native 工作仍由原 owner 持有资源，直到计算实际结束或 Worker 完成回收。

成功结果严格按输入顺序返回，每条输入一个有限数值的向量。任一输入、维度、结果或运行状态出错时拒绝整批。输入按值读取，结果切片由调用者持有。已有 speech.Runtime 接口采用独立扩展机制。

## 输入与向量格式

| 限制 | 默认上界 |
|---|---|
| 批次条数 | 8 |
| 单条文本 UTF-8 字节数 | 16 KiB |
| 批次文本 UTF-8 字节数 | 64 KiB |
| 单条文本 token 数（含模板与特殊 token） | 1024 |
| 批次 token 数 | 4096 |
| HTTP body | 128 KiB |
| IPC 帧 | 复用当前 1 MiB 上限 |

拒绝空白输入、非法 UTF-8、NUL、token ID 和超限数据。保留有效文本的原始空白和 Unicode。服务可以调低配额。后端上下文或批大小小于请求限制时，使用有界 microbatch，任一子批失败都使整批失败。

profile 必须为 raw-v1、retrieval-query-v1 或 retrieval-document-v1。Qwen 的 raw 和 document 原样编码。Qwen query 模板固定为以下两行，其中第二行紧接正文，无额外空格。

```text
Instruct: Given a search query, retrieve relevant passages that answer the query
Query:{text}
```

首批 Qwen Q8 验证原生 1024 维，dimensions 省略或传 0 选择原生维度。后续降维必须经质量测试，例如对受支持的 Matryoshka 维度先截取再用 float64 累积 L2 范数，最后输出归一化 float32。拒绝非法维度、长度不符、NaN、Inf、零向量和不连续的批次索引。E07 验证 provider 输出和实际归一化结果，E12 验证批次等价性和检索质量。

## 向量空间身份

先按 UTF-8 路径字节升序排列制品文件。对字段顺序为 path、sha256 的 JSON 对象数组使用 Go encoding/json 的紧凑 UTF-8 编码，计算 SHA-256 得到 artifact_digest。文件路径使用清单的斜杠形式，摘要使用小写十六进制。然后对固定顺序的 JSON identity 计算 SHA-256。vector_space_id 由 vxs1: 和小写十六进制摘要组成。retrieval-query-v1 和 retrieval-document-v1 共享 retrieval-v1 family，raw-v1 使用独立的 raw-v1 family。版本、引擎、制品、模板、归一化或维度变更产生不同 ID。

测试夹具的制品路径为 model.gguf 和 tokenizer.json，SHA-256 分别为 63 个 0 后接 1 和 2。制品摘要为 4d130652a67ca2e33e7d732a0c2552817fad89fbe5e2f4cf6d34ff099f212e07。按以下字段顺序编码 identity。期望结果为 vxs1:a7fe85eb4ceeee327fb04bbad8aef8471be0e0da1ecb0f08e9576145b80ed810。

```json
{"schema":"vxs1","model":"example-embedding","version":"v1","artifact_digest":"4d130652a67ca2e33e7d732a0c2552817fad89fbe5e2f4cf6d34ff099f212e07","engine_build":"b13051-fd214da4e","tokenizer":"gguf-tokenizer-v1","templates":"qwen3-embedding-v1","pooling":"last","projection":"identity","normalization":"l2-f32-v1","dimensions":1024,"profile_family":"retrieval-v1"}
```

## HTTP 与 IPC

Embedded Serve 和 macOS Worker 通过 `embedding.enabled: true` 显式启用原生编码。默认使用
`qwen3-embedding-0.6b-q8_0`。设置 `embedding.model` 可选择 `qwen3-embedding-0.6b-q4_k_m`
或 `embeddinggemma-300m-q8_0`。每个实例使用一个固定型号和本机 llama.cpp b13051。
Qwen 使用 last pooling 和 1024 维。EmbeddingGemma 使用 mean pooling、GGUF 投影和 768 维，
检索查询使用 `task: search result | query: `，文档使用 `title: none | text: `，原始 profile 无前缀。
不同型号或量化的向量空间 ID 不同，查询和索引须使用同一空间。管理员先将与清单匹配的本地制品
通过 `voxkite models import` 导入，Serve 首次编码时加载并持有模型租约。该选项仅开启本机推理，
目录的自动下载和分发策略保持原样。macOS Worker 通过私有 owner 管理 llama-server，
Worker 退出或崩溃时 lifeline 关闭以清退模型进程。其它平台使用 Embedded。

一次性本地调用可使用 `voxkite embed --config <yaml> --catalog <catalog> --model-cache <store>`。
本地模式使用同一 Embedded runtime，通常由该命令加载模型并在退出前关闭。
对已有 Serve 则使用 `voxkite embed --endpoint <url>`。两种模式均要求显式的 `--model`、
`--profile` 以及 `--text` 或 `--input-file`，返回同一原生 JSON 形状。


原生 POST /v1/embedding/encode 接受 model、input、dimensions、profile。HTTP 接受一个字符串或字符串数组并规范化为 []string。输出采用 speech.EmbeddingResponse。JSON usage 包含实际 prompt_tokens 和等值的 total_tokens。

兼容 POST /openai/v1/embeddings 默认 raw-v1，支持 encoding_format=float 或 base64，拒绝外部 profile。base64 表示连续 little-endian IEEE 754 float32。输出包含 object=list，以及按原输入顺序索引的 data。响应头包含 X-Voxkite-Vector-Space-ID 和 X-Voxkite-Model-Version。兼容端必须提供可信 usage，由同一个 backend 和工作流程计算。缺少可信 token usage 时返回 503。当前接线仅支持所选模型的原生维度。错误沿用 S13 的兼容 envelope，原生端使用现有 speech.Error。本文定义 Voxkite 支持的请求子集。[OpenAI Embeddings API](https://developers.openai.com/api/reference/resources/embeddings/methods/create)

Worker 使用现有 wire major 1。端到端协商成功后才使用 embedding.encode.v1 能力。请求类型 embedding.encode 携带 EmbeddingRequest，以既有 response.result 携带 EmbeddingResponse。请求 ID 与 generation 共同关联结果和回收。请求取消使用另一个有独立 ID 的 request.cancel，其 payload 指明 target_request_id。该控制命令只影响同一连接内同一 generation 持有的请求。请求的 JSON 上限 128 KiB，结果上限 512 KiB。详见 [IPC wire](wire.md#ipc-向量编码)。
