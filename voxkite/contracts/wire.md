# Wire v1 契约（拟定，G02 冻结；native 相关字段由 G02N 冻结）

## JSON DTO

```json
{"v":1,"type":"session.create","request_id":"req-1","payload":{"model":"sensevoice-int8","language":"auto","mode":"raw","purpose":"general","audio":{"encoding":"pcm_s16le","sample_rate":16000,"channels":1}}}
```

```json
{"v":1,"type":"session.created","request_id":"req-1","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":1,"payload":{"streaming":"simulated_streaming","segmentation":"custom","sample_rate":16000}}
```

```json
{"v":1,"type":"transcript.final","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":5,"payload":{"segment_id":1,"revision":1,"start_sample":6400,"end_sample":38400,"text":"帮我优化 Redis。","language":"zh"}}
```

```json
{"v":1,"type":"session.completed","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","seq":6,"payload":{"raw_text":"帮我优化 Redis。","selected_text":"帮我优化 Redis。","mode":"raw","purpose":"general","segments":[{"segment_id":1,"revision":1,"start_sample":6400,"end_sample":38400,"text":"帮我优化 Redis。"}],"warnings":[]}}
```

```json
{"error":{"code":"BACKPRESSURE","message":"Audio queue is full","retryable":true,"request_id":"req-1"}}
```

```json
{"error":{"code":"ASSESSMENT_POLICY","message":"assessment sessions must use mode=raw","retryable":false,"request_id":"req-2"}}
```

Fields：`v` major integer，`type` string，`request_id` 对 command 必填并响应回显（异步事件可省），`session_id` UUID（创建前省），`seq` server event 从 1 单调递增（partial 合并允许 gap），`generation` IPC 必填（WS 可省），payload object。`purpose` 可选、默认 `general`。`streaming` 取值 `offline | simulated_streaming | true_streaming`；`segmentation` 取值 `native | custom`，在 `session.created` 中声明该 session 的唯一分段权威。客户端 command request_id 唯一；不以此承诺跨连接 exactly-once。IPC request-response 可带 `result` payload；每 command 一次 ack/error；异步事件有独立 seq。超过协商上限或未知必需字段拒绝，未知可选字段在同 major 可忽略。

| client command | server event | 规则 |
|---|---|---|
| session.create | session.created / error | 每连接 WS 一 session |
| binary audio | audio.accepted | cumulative accepted_samples（节流） |
| - | vad.speech_started/stopped | sample offset；不保证每次短候选均发 |
| - | transcript.partial | provisional replace 同 segment_id, revision 增长 |
| - | transcript.final | 每 segment 一次，不再修改，按 index 顺序 |
| session.finish | session.completed / error | flush, drain, aggregate; terminal |
| session.cancel | session.canceled | terminal, drop pending |
| - | transcript.corrected | 可选，基于 raw；不覆盖 raw；assessment 会话永不发出 |
| - | error | payload error + terminal bool；fatal 恰好一次 |

SDK/IPC/WS 都遵循相同事件语义。`session.completed` / `session.canceled` / terminal error 三者互斥。`session.finish` 若重复则返回同一状态（WS 终态已关闭时由客户端保留）；原始 segment 拼接规则按语言和标点有确定性实现，英语词间空格，中文不机械插入空格；保留原 segment text。时间区间为原始统一 16k sample timeline；非词级。音频序列不得 gap，IPC 收到错 seq/offset 拒绝并取消 session；WS 顺序由 transport 保证，断连不恢复。

## assessment 会话

`purpose=assessment` 时 mode 必须为 `raw`，否则返回 `ASSESSMENT_POLICY`（retryable=false）。服务端不得自动提升 mode；不调用 normalizer 与 rewriter；`normalized_text`/`rewritten_text` 为空，`selected_text == raw_text`。

## 传输无关性

同一 framing 与事件语义运行在可插拔 Transport 之上：生产使用 Unix Domain Socket（macOS/Linux）与 Named Pipe（Windows），stdio 仅用于开发与测试（见 WORKER.md）。WS 只使用 JSON 控制消息与二进制 PCM，不带 IPC header。传输层不改变事件语义、序号与终态规则。

## WebSocket 握手

- `POST /v1/realtime/tickets` 要求 bearer 的 `inference` scope。签发成功返回 `201` 和 JSON `{"ticket":"<ticket>","expires_in":30}`，带 `Cache-Control: no-store`。ticket 为不透明值，客户端按原样使用，在签发 30 秒后过期。
- `GET /v1/realtime` 要求客户端提供 `voxkite.v1` 子协议。客户端可携带 `Authorization: Bearer <token>`（要求 `inference` scope），或在子协议中发送 `voxkite.v1, ticket.<ticket>`。请求带有 Authorization 时验证该凭据，验证失败直接拒绝。服务端只回显 `voxkite.v1`，ticket 不进入 URL 或日志。
- 先检查 Host，再验证凭据和 Origin。升级请求格式及适用的 Origin 策略通过后，持有 ticket 的请求在升级前原子消费 ticket。已消费、过期和未知 ticket 均返回 `401 UNAUTHENTICATED`。`Origin: null` 和未列入 allowlist 的浏览器来源均拒绝。依据 ADR 0001-AA，升级路由在 handler 内处理这两种认证方式。

## WebSocket 会话消息

- 一条文本消息只包含一个 UTF-8 JSON envelope，上限 16 KiB。客户端命令为 `session.create`、`session.finish`、`session.cancel`，每条命令带有非空且同连接内唯一的 `request_id`，长度最多 128 字节。创建时省略 `session_id`。创建后可省略 `session_id`，提供时必须与当前会话一致。
- `session.create` 使用共享的 `SessionCreatePayload`。`model` 必填。省略 `audio` 时使用 16 kHz 单声道 PCM16LE。显式指定时也只支持该格式。
- 每条二进制消息装一帧 PCM16LE，通常为 320–3200 字节。最后一帧允许为 2–318 字节，必须以样本对齐，后续只允许 `session.finish` 或 `session.cancel`。服务端可暂存这一帧，收到 `session.finish` 后按原顺序送入会话，收到 `session.cancel` 时丢弃。offset 按实际准入的样本递增。
- `session.created` 回显创建命令的 `request_id`。终态事件回显对应的 finish 或 cancel 命令 ID，异步终态可以省略。会话事件沿用共享的 `seq`、`session_id` 和 payload，省略 IPC generation。终态之后关闭连接。
- 排空期间重复发送 `session.finish` 是幂等的，允许重发相同的请求 ID。会话仍只发送一个终态事件，完成事件回显首次 finish 的请求 ID。

## WebSocket 逐帧音频准入（S01-02B）

- 客户端可在 `session.create.payload` 提出 `audio_admission: "v1"`。支持该版本的服务端在对应 `session.created.payload` 回显同一字段。仅双方确认才启用。旧服务忽略扩展字段，旧客户端继续使用现有二进制格式和队列接管语义。Go SDK 通过显式客户端选项提出能力，默认保持原有行为。
- 确认模式每条二进制消息为一帧连续 PCM16LE，2–3200 字节并按样本对齐。短帧立即提交，SDK 不把一次 Feed 拆成多帧。客户端最多等待一个确认。帧序号从 1 开始，收到一条合法 PCM 帧即递增；累计样本只在会话明确接受后推进。客户端以已确认偏移发送，禁止自行重放。
- 服务端发送 `audio.admission` 文本控制消息，外层包含 `v: 1`、`type`、`session_id` 和 `payload`，省略 IPC 专用的 `generation` 及事件的 `seq`、`request_id`。payload 必含 `frame_seq`、`start_sample`、`accepted_samples`。明确拒绝额外带 `error`（`code`、`message`、`retryable`），其累计样本不推进。它不进入会话事件序列。
- 提交后确认丢失、确认不匹配或下游结果未知时，SDK 返回匹配 `speech.ErrAudioAdmissionUnknown` 的不可自动重试错误并关闭会话。传输接手前拒绝和服务端明确拒绝保持零消费。Finish 等待前一帧的结果，Cancel 可打断等待；已确定的唯一终态继续按事件协议处理。

## IPC command names

hello/hello_ack, ping/pong, shutdown, runtime.capabilities, runtime.metrics, text.rewrite, text.rewrite.cancel, embedding.encode, request.cancel, transcribe.begin（文件通过同样 PCM session/finish 传输，不传任意路径）, session.create/feed/finish/cancel, model.list/load/unload/status, response, error。音频 frame kind=2 代替 JSON feed；model pull 由受信管理层处理，传入 catalog ID。详见 WORKER.md 帧格式。协议 fuzz、最大长度、断帧、unknown major、重复 request_id、事件序号、非法状态均需测试；同一 contract suite 必须在 uds / namedpipe / stdio 三种 Transport 上通过。

## IPC 文件转写词时间戳（S13-10）

- `transcribe.begin` 的 payload 沿用共享的 `SessionCreatePayload`，可带可选布尔字段 `word_timestamps`，缺省 `false`，旧消息不变。该字段只用于 `transcribe.begin`；`session.create` 携带时返回 `INVALID_ARGUMENT`。
- `word_timestamps=true` 时仅接受离线英文 `mode=raw`、`purpose=general` 的 `parakeet-tdt-0.6b-v3-int8` 请求。成功后 `session.completed` 的 payload 按 `speech.Transcript` 原样携带可选 `words`（`[{word,start,end}]`，最多 4096 词，按段顺序聚合，绝对秒 [start,end)）。未请求时 `words` 保持省略；模型或模式不支持、缺少时间或超出结果／IPC 字节上限时按原错误返回，绝不按字数均摊或伪造时间。

## IPC 逐帧音频准入（S01-02A）

父进程在 hello 的 capabilities 中声明 `audio.admission`，支持此能力的 Worker 在 hello_ack 回显。双方均确认后启用以下规则。其余连接继续使用原二进制帧和本地队列接管语义。

```json
{"v":1,"type":"audio.admission","session_id":"3f79acbc-1d79-4d5b-9778-3f1e4f566e11","generation":2,"payload":{"frame_seq":1,"start_sample":0,"accepted_samples":160}}
```

- Worker 发出 `audio.admission` 控制消息。外层必填会话 UUID 和非零代际，省略 `request_id` 与 `seq`。使用 payload 的 `frame_seq`、`start_sample` 对应原二进制帧。周期性 `audio.accepted` 事件继续使用独立的事件序号。
- 每个会话最多一个待确认帧。Worker 的会话 Feed 成功后，确认中的 `accepted_samples` 等于 `start_sample` 加该帧 PCM 样本数。明确拒绝时，增加普通 `error` 对象（`code`、`message`、`retryable`），`accepted_samples` 等于该会话拒绝时的累计已准入进度。有效的顺序帧被拒绝时，该帧不推进进度。
- 父进程仅在对应确认成功后提交本地偏移。连接中断、取消或截止时间到达时，若传输已接管帧且结果未确定，Feed 返回满足 `errors.Is(err, speech.ErrAudioAdmissionUnknown)` 的 `WORKER_LOST`（`retryable=false`）。会话停止接收新帧，禁止自动重放；原始错误可同时用于诊断。终态与确认发生竞争时，终态归属不会被改写。
- Worker 可为相同会话、同一代际内最近一次成功的帧重发确认，同时校对帧序号、开始采样、PCM 长度和内容摘要。其余错序帧沿用终态策略。会话退出或代际变化后不保留可重试记录。
- 正常 Finish 等待已有准入结算后再进入 drain。Cancel 仍可打断等待。IPC 确认仅在 S01-02A 协商，WebSocket 的协商与兼容行为由 S01-02B 定义。

## IPC 进程级指标（runtime.metrics）

- `runtime.metrics` 是 **IPC 专用**的 client command（WS 不使用）。由父进程在需要暴露自身指标端点时**拉取**，worker 不推送。理由：事件必须带 `session_id` 与 `seq >= 1`，进程级指标无法走事件通道；推送会把指标写进 worker 的有界发送队列，与会话背压耦合。
- 请求不带 payload；每 command 一次 ack/error，沿用既有规则。它是**控制命令**：不得占用 heavy slot，不得被会话的重活阻塞。
- 应答是 `response`，回显 `request_id`；`result` 为 `RuntimeMetricsPayload`：`{"adaptive_state": <int>}`。`adaptive_state` 的数值编码与 embedded 模式的 `voxkite_adaptive_state` gauge 完全一致（`0` normal、`1` degraded、`2` overloaded）；worker 没有自适应状态机时**省略该字段**。
- `generation`：应答 envelope 的 `generation` 必须等于父进程当前连接的 generation。不等的应答属于旧 worker，一律丢弃；worker 重启后 generation 递增，重启期间不得暴露旧值。
- 快照：父进程可在当前已连接的 Ready 代际复用最后一次成功答复，TTL 固定为 1 s，从取得答复时起算。同一服务最多一个 IPC 指标拉取在途；过期时并发调用可省略镜像。连接丢失、关闭或代际变化时立即停止复用。
- 降级：拉取失败（无 worker、超时、错误应答、generation 不匹配、解码失败）或仍在等待过期快照刷新时，父进程省略 `voxkite_adaptive_state`。父进程自身的指标端点仍返回 200，且拉取有 1 s 超时。
- 范围：只有 gauge `voxkite_adaptive_state`；`voxkite_adaptive_state_changes_total` 不在范围内（它需要绝对值语义，而计数器不得回退）。**不新增任何 label**（尤其不得加 `generation` / `worker`），保持与 embedded 模式的序列一致。

## IPC 独立改写（S06-02C/D）

- `text.rewrite` 为版本 1 的 IPC 能力名及命令名。父进程在 hello 提出，配置可用且支持的 Worker 在 hello_ack 回显。启用要求非零代际和双向协商；旧 Worker 上独立改写返回 UNAVAILABLE。两个命令都使用独立 request_id 和当前代际，省略 session_id 和 seq。
- `text.rewrite` 请求的 payload 必含 `text`（UTF-8 字符串，允许空字符串）和 `mode`（`smart` 或 `rewrite`），可带 `purpose`（空值或 `general`）和现有 `style`。assessment 按既有策略拒绝。payload 的编码上限为 64 KiB。Worker 按请求提交一次共享 heavy lane 工作。正常答复的 result 使用 `raw_text`、`normalized_text`、`rewritten_text`、`selected_text` 和 `warnings`；编码上限 512 KiB，超限返回 RESOURCE_EXHAUSTED。内部审计字段不传输。
- `text.rewrite.cancel` 的 payload 必含 `target_request_id`，指向同连接同代际的尚未完成改写。收到改写时先注册取消句柄，再并发执行。取消命令只影响独立改写，目标已结束或不存在也正常确认。每个命令只发送一次与自身 request_id 关联的 response 或 error。重连后不重放。连接断开取消所有未完成请求；已运行的 provider 调用返回前继续占用重槽。日志不包含请求或结果正文。

## IPC 向量编码

Worker 回显 `embedding.encode.v1` 后，父进程才发送 `embedding.encode`。两者均使用非零代际。
请求和 `request.cancel` 各有独立 `request_id`，不带会话字段。回复以 `response.result` 返回
EmbeddingResponse。编码后的请求最多 128 KiB，结果最多 512 KiB。超限返回
`RESOURCE_EXHAUSTED`。同连接同代际的 `request.cancel` 只影响其目标向量编码请求，
目标已完成或不存在时也正常确认。重启后不重放请求。

```json
{"v":1,"type":"embedding.encode","request_id":"rpc-25","generation":4,"payload":{"model":"q8","input":["你好"],"dimensions":1024,"profile":"raw-v1"}}
```
