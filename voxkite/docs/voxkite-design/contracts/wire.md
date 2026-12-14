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

## IPC command names

hello/hello_ack, ping/pong, shutdown, runtime.capabilities, transcribe.begin（文件通过同样 PCM session/finish 传输，不传任意路径）, session.create/feed/finish/cancel, model.list/load/unload/status, response, error。音频 frame kind=2 代替 JSON feed；model pull 由受信管理层处理，传入 catalog ID。详见 WORKER.md 帧格式。协议 fuzz、最大长度、断帧、unknown major、重复 request_id、事件序号、非法状态均需测试；同一 contract suite 必须在 uds / namedpipe / stdio 三种 Transport 上通过。
