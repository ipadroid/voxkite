# WORKER-SERVE — macOS Worker 模型管理与预算查询

macOS Intel，Go 1.27.4。继续使用 Serve 的子进程 stdio 连接。
Worker 在自己的模型目录中解析受信任的模型 ID，加载、状态和卸载均
由其内部生命周期管理器完成。父服务通过既有 `model.load` 等命令
调用，并保持管理端点的 admin 授权。聚合 `audio_budget` 随已有
`runtime.metrics` 返回，由父服务以一秒缓存和连接/代际检查读取。
请求失败或 Worker 暂不可用时返回 503，快照不包含会话 ID。

## 真模型验收

从根目录执行：

```sh
GOPROXY=off go -C voxkite build -p 1 -tags native -o "$bin/" ./cmd/voxkite ./cmd/voxkite-worker
"$bin/voxkite" serve --runtime worker --worker-path "$bin/voxkite-worker" \
  --catalog "$PWD/voxkite/models/catalog.json" --model-cache "$store" \
  --token-file "$credentials" --host 127.0.0.1 --port 18087 --config "$config"
```

模型库使用已导入并通过校验的 SenseVoice 与 Silero，配置允许本地
同源地址。以下请求使用凭据的 admin 值（除测试 inference 权限及
WebSocket 票据外）：

- 无凭据请求 `/v1/system/resources` 或模型 load 得到 401，
  使用 inference 凭据得到 403。
- 冷启动时状态为 `ABSENT`。向
  `POST /v1/models/sensevoice-int8/load` 请求得到 202，通过
  `GET /v1/operations/<id>` 轮询，2.64 秒内达到 completed，
  模型状态变为 `READY` 并记录 loaded_at。再次 load 成功并复用。
- 活动 WebSocket 会话的模型 ref_count 大于零，卸载返回
  `409 MODEL_NOT_READY`。取消会话后卸载完成，状态回到 `ABSENT`。
  尝试预热 Worker 不支持的 Zipformer，操作返回 `UNSUPPORTED`。
- 同一真 Worker 的 WAV 接口转写中文样本为「开饭时间早上9点至下午5点。」。
- 常规配置的 worker 快照返回 `total_bytes=33554432`。另起 Serve，
  配置 `audio_budget_bytes: 4096`、`max_session_audio_bytes: 1024`，
  送入 3200 字节帧触发 WebSocket `BACKPRESSURE`。HTTP 查询返回该
  Worker 的 4096 字节总额和 `rejected=1`。强杀该测试服务专属的
  Worker 子进程，切换期间观察到 503，自动重启后快照回到
  `rejected=0`，模型为新进程的 `ABSENT`。

定向 race 回归覆盖未连接 Worker 的处理、加载必须收到对应模型 READY
回执，以及缓存快照的副本隔离。该接口报告音频缓冲预算。UDS、Named
Pipe、Worker 真流式、其他平台和长会话压力不在本次验收范围。

`GOPROXY=off GOFLAGS=-p=1 make check` 退出 0。纯 Go 和 race 阶段的
`cmd/voxkite-worker` 分别为 `ok 33.209s` 和 `ok 42.910s`；
`runtime/worker` race 为 `ok 17.927s`。
