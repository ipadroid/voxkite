# HTTP / WebSocket / CLI

## 服务策略

`voxkite serve --host 127.0.0.1 --port 18080 --runtime worker` 为默认；daemon 是同一 serve 的用户级后台运行（前台优先，launchd/systemd 管理作为可选）；不得开第二套实现。

请求处理顺序：Host 校验 → 认证与 scope → Origin 校验（浏览器请求）→ 业务。

- **Host 校验**：`server.allowed_hosts` 默认只含 `127.0.0.1:18080`、`localhost:18080`、`[::1]:18080`（端口随配置）；不匹配返回 421 Misdirected Request；默认不信任任意 `X-Forwarded-*`。这是防 DNS rebinding 的必要条件。
- **认证**：默认生成随机本地 bearer token（仅 owner 读的文件）；控制面 admin token 与 inference scope 分离；所有 token 不出日志。远程 bind 需 TLS 或可信反代。
- **Origin**：`server.allowed_origins` 为空表示拒绝所有浏览器来源（WS 升级与 CORS 都拒绝）；非空时精确匹配 scheme+host+port；不支持通配符；`Origin: null` 永不接受。
- **WebSocket Ticket**：浏览器 WS 不能任意设置 Authorization header，因此先以 inference scope 的 bearer 调用 `POST /v1/realtime/tickets` 获取 30s 一次性 ticket；客户端在子协议中发送 `voxkite.v1, ticket.<ticket>`，服务端只回显 `voxkite.v1`，绝不回显 ticket；ticket 在升级时原子消费，重放失败；服务端只保存 SHA-256 摘要；ticket 不放 URL、不写日志。

REST API 只承诺 OpenAI Audio 的子集，Voxkite 自定义字段/端点不宣称 OpenAI 全兼容。`contracts/openapi.yaml` 提供基础机器可读草案；此文与 wire.md 补充约束。OpenAI-compatible `response_format=json` 返回 {text}，`text` 返回 plain text；扩展字段 `voxkite_verbose` 只在自有响应格式返回。未知模型/format 明确 4xx，不静默忽略。`/v1/audio/translations` 暂不实现，除非模型验证支持。

| Method | Path | Scope / stage |
|---|---|---|
| POST | /v1/audio/transcriptions | inference P3; multipart file/model/language/response_format/mode/purpose |
| POST | /v1/realtime/tickets | inference P3; one-time WS ticket |
| GET | /v1/realtime | WS upgrade, inference P3 |
| GET | /v1/models | inference (public capability view) P3 |
| GET | /v1/models/{id}/status | admin P3 |
| POST | /v1/models/{id}/download | admin P3; catalog only; 202 + operation_id |
| GET | /v1/operations/{id} | admin P3 |
| POST | /v1/models/{id}/load /unload | admin P3; 202 + operation_id |
| POST | /v1/text/normalize | inference P3 |
| POST | /v1/text/rewrite | inference P4 |
| POST | /v1/audio/speech | inference P5; input/model/voice/speed/response_format=wav |
| GET | /v1/system/resources | admin P3 |
| GET | /healthz /readyz | no sensitive detail, P3 |
| GET | /metrics | admin P3 |

## 上传与时长：两个独立限制

- `server.max_upload_bytes` = 32MiB：HTTP body 上限，用 MaxBytesReader 强制。
- `server.max_audio_duration` = 10min：解码后音频时长上限，来自 WAV header（解析时校验）与会话累计时长。
- 任一超限即拒绝；两者不互相推导。有效时长 = min(10min, 32MiB ÷ 每秒字节数)，每秒字节数 = 采样率 × 声道数 × 2。

| 格式 | 每秒字节 | 32MiB 可承载 | 生效的限制 |
|---|---:|---:|---|
| 8kHz mono | 16,000 | 约 34.9min | 10min 时长 |
| 16kHz mono | 32,000 | 约 17.5min | 10min 时长 |
| 16kHz stereo | 64,000 | 约 8.7min | 32MiB 上传 |
| 44.1kHz stereo | 176,400 | 约 3.2min | 32MiB 上传 |
| 48kHz mono | 96,000 | 约 5.8min | 32MiB 上传 |
| 48kHz stereo | 192,000 | 约 2.9min | 32MiB 上传 |

解码后内存：REST 文件路径流式解析进会话 ring，不整体物化文件；内存占用由全局音频预算（32MiB，含 ring、pending、in-flight 与必要副本）与每会话上限（4.8MB）约束，与上传大小无关。REST/Embedded 路径没有 IPC 副本，实际占用低于 SCHEDULER.md 中 Worker 拓扑的最坏值。PCM16 → float32 膨胀 2 倍已计入预算（见 SCHEDULER.md）。使用流式 multipart 与 WAV header 检查，避免任意文件访问。会话超时/limits 见配置；拒绝未定义字段或无效 MIME，统一 request ID。健康仅进程可响应；ready 代表 runtime/admission 可用，不强制预载所有模型。

## 错误映射

| 错误码 | HTTP | 说明 |
|---|---|---|
| INVALID_ARGUMENT | 400 | 参数、WAV 结构、未知字段 |
| UNAUTHENTICATED | 401 | |
| FORBIDDEN | 403 | scope 不足 |
| MODEL_NOT_FOUND | 404 | |
| UNSUPPORTED | 422 / 415 | 能力不支持 → 422；Content-Type 或 WAV 格式不支持 → 415 |
| ASSESSMENT_POLICY | 422 | assessment 用途请求了非 raw mode |
| MODEL_NOT_READY / active lease conflict | 409 | |
| RESOURCE_EXHAUSTED / BACKPRESSURE | 429 | 可确定时带 `Retry-After`（秒）；不可确定时省略 |
| body 超限 | 413 | 错误码 RESOURCE_EXHAUSTED |
| DEADLINE_EXCEEDED | 504 | |
| WORKER_LOST / UNAVAILABLE | 503 | |
| INTERNAL | 500 | |
| CANCELED | — | 连接断开时不尝试写响应 |
| SLOW_CONSUMER | — | 仅会话/WS：error 事件（retryable=false）+ 关闭码 1011 |
| Host 不匹配 | 421 | 在认证之前返回 |

错误体见 wire.md。429 的 `Retry-After` 在 OpenAPI 中以 `components/headers/RetryAfter` 声明。

## assessment 用途

`purpose=assessment`（默认 `general`）：mode 必须为 `raw`，否则 422 `ASSESSMENT_POLICY`；服务端不得自动提升 mode；不调用 normalizer 与 rewriter；不返回 `normalized_text`/`rewritten_text`；`response_format=json` 返回的 {text} 即 raw；需要完整结构时用 `voxkite_verbose`。`/v1/text/normalize` 与 `/v1/text/rewrite` 在 `purpose=assessment` 时同样返回 422。策略细节见 TEXT-CLEANUP.md。

## WS

客户端 connect 后发送 session.create，再等待 session.created，发送 16k PCM16 二进制帧；控制消息 JSON，音频 WS message 本身只有 PCM bytes（单 connection 单 session，因此无 IPC header）。依照 WebSocket 顺序计算 offset/seq，禁止音频先于握手；每帧 10–100ms（Finish 前最后一帧可更短但需 sample 对齐）；server 逐帧 admission，`audio.accepted` 累计样本数可节流发送，不能声称最终已经识别。Finish flush；Cancel 结束；断连取消；重连创建新 session，不隐式续传或去重。ping/pong、读写 deadline、有界 write queue；终态之后关闭 WS。OVERLOADED 时发 BACKPRESSURE 错误并结束会话，不静默丢音。事件参见 wire.md。

## CLI

`voxkite doctor`, `models list`, `models pull <id>`, `models import <path>`, `models verify/load/unload/remove`, `transcribe <wav> --model ... --mode raw [--purpose assessment]`, `listen --model ...`, `serve`, `status`, `benchmark`, `speak`（P5）。非交互 CLI 支持 JSON stdout、stderr 日志；exit 0 success, 2 invalid, 3 model/config, 4 resource, 5 runtime/network, 130 cancel。命令支持 --config 和 --runtime；CLI 可以调用本地 SDK 或 --endpoint remote。默认不暴露系统全局麦克风/快捷键操作。

## Go Remote Client

纯 Go HTTP/WS client，context/timeouts、token callback、TLS verify、统一 Runtime 语义。不得默认重试有副作用或音频请求；只对 GET/握手失败按显式策略重试。测试 Embedded/Worker/Remote 用同一组 contract tests；WS 不要求严格逐事件时序相同，但终态和文本一致。Remote Client 必须 `CGO_ENABLED=0` 可编译，`go list -deps` 不含 native package。
