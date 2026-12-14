# HTTP / WebSocket / CLI

## 服务策略

`voxkite serve --host 127.0.0.1 --port 18080 --runtime worker` 为默认；daemon 是同一 serve 的用户级后台运行（前台优先，launchd/systemd 管理作为可选）；不得开第二套实现。远程地址启用 token 和 TLS 或可信反代配置。默认生成随机本地 bearer token（仅 owner 读的文件）；浏览器 WS 不能任意设置 Authorization header，使用认证 HTTP 获取 30s 一次性 session ticket，放在 WS 子协议（避免 URL 查询日志）；校验 Origin allowlist。CLI/非浏览器可用 Authorization header。控制面 admin token 区分 inference scope；所有 token 不出日志。

REST API 只承诺 OpenAI Audio 的子集，Voxkite 自定义字段/端点不宣称 OpenAI 全兼容。`contracts/openapi.yaml` 提供基础机器可读草案；此文与 wire.md 补充约束。OpenAI-compatible `response_format=json` 返回 {text}，`text` 返回 plain text；扩展字段 `voxkite_verbose` 只在自有响应格式返回。未知模型/format 明确 4xx，不静默忽略。`/v1/audio/translations` 暂不实现，除非模型验证支持。

| Method | Path | Scope / stage |
|---|---|---|
| POST | /v1/audio/transcriptions | inference P3; multipart file/model/language/response_format/mode |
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

Upload 32MiB max, 10min audio max 初值（任一超限拒绝）；使用 MaxBytesReader、流式 multipart 与 WAV header 检查，避免任意文件访问。会话超时/limits 见配置；拒绝未定义字段或无效 MIME，统一 request ID。健康仅进程可响应；ready 代表 runtime/admission 可用，不强制预载所有模型。

错误映射：INVALID_ARGUMENT→400, UNAUTHENTICATED→401, FORBIDDEN→403, MODEL_NOT_FOUND→404, UNSUPPORTED→422, MODEL_NOT_READY/active lease conflict→409, RESOURCE_EXHAUSTED/BACKPRESSURE→429 (Retry-After 如可确定), DEADLINE_EXCEEDED→504, WORKER_LOST/UNAVAILABLE→503, INTERNAL→500, CANCELED→连接断开时不尝试写响应。413 用于 body 超限。错误体见 wire.md。

## WS

客户端 connect 后发送 session.create，再等待 session.created，发送 16k PCM16 二进制帧；控制消息 JSON，音频 WS message 本身只有 PCM bytes（单 connection 单 session，因此无 IPC header）。依照 WebSocket 顺序计算 offset/seq，禁止音频先于握手；每帧 10–100ms（Finish 前最后一帧可更短但需 sample 对齐）；server 逐帧 admission，`audio.accepted` 累计样本数可节流发送，不能声称最终已经识别。Finish flush；Cancel 结束；断连取消；重连创建新 session，不隐式续传或去重。ping/pong、读写 deadline、有界 write queue；终态之后关闭 WS。事件参见 wire.md。

## CLI

`voxkite doctor`, `models list`, `pull <id>`, `models verify/load/unload`, `transcribe <wav> --model ... --mode raw`, `listen --model ...`, `serve`, `status`, `benchmark`, `speak`（P5）。非交互 CLI 支持 JSON stdout、stderr 日志；exit 0 success, 2 invalid, 3 model/config, 4 resource, 5 runtime/network, 130 cancel。命令支持 --config 和 --runtime；CLI 可以调用本地 SDK 或 --endpoint remote。默认不暴露系统全局麦克风/快捷键操作。

## Go Remote Client

纯 Go HTTP/WS client，context/timeouts、token callback、TLS verify、统一 Runtime 语义。不得默认重试有副作用或音频请求；只对 GET/握手失败按显式策略重试。测试 Embedded/Worker/Remote 用同一组 contract tests；WS 不要求严格逐事件时序相同，但终态和文本一致。
