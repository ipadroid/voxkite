# 系统架构

## 核心原则与依赖方向

```mermaid
flowchart TD
    A[Go App / CLI] --> SDK[Public SDK]
    B[Web / Mobile / Desktop / ESP32] --> S[HTTP / WebSocket Server]
    C[Go Remote Client] --> S
    S --> SDK
    SDK --> R{Runtime interface}
    R --> E[Embedded]
    R --> W[Worker Client / Supervisor]
    W -->|IPC| WP[voxkite-worker]
    WP --> E2[Embedded Core in Worker]
    E --> P[Session / Audio / Pipeline / Scheduler]
    E2 --> P
    P --> V[VAD + ASR + TTS Provider SPI]
    P --> N[Normalizer / optional Cleanup]
    P --> M[Model Store / Lifecycle]
    V --> SH[sherpa-onnx Go / native runtime]
    V -. future .-> TC[transcribe.cpp]
    N -. optional .-> L[llama.cpp / Agent / Cloud]
```

Core 指同一套实现，不表示两个进程共享内存。Embedded Runtime 实现由上层组合 Provider；Worker 模式中 native scheduler/model lifecycle 在 Worker 内，父进程只做 admission、进程管理及转发，不重复维护模型状态或二次分段。Remote Runtime 通过公开 API 访问 Server；Daemon/Server 为同一 `serve` 程序的配置/启动方式，不单独实现 Core。

## 模块边界（初期单仓库单 go.mod）

```text
voxkite/
  cmd/voxkite/          # CLI, serve, doctor, benchmark
  cmd/voxkite-worker/   # 内部 worker 入口
  pkg/speech/            # 公共 facade、DTO、错误、runtime/session
  pkg/audio/             # PCM、WAV、stream resampler、ring buffer
  pkg/asr/ pkg/vad/ pkg/tts/ pkg/rewrite/ # 最小 provider SPI
  pkg/protocol/          # 共享 wire DTO 和事件映射，纯 Go
  pkg/client/            # HTTP/WS remote client，纯 Go
  providers/sherpa/      # build tag native; ASR/VAD/TTS adapters
  providers/mock/        # deterministic tests only
  providers/llamacpp/    # optional HTTP client
  runtime/embedded/      # Core 组合，不 import native provider
  runtime/worker/        # supervisor, IPC client, runtime adapter
  runtime/remote/        # wraps pkg/client
  internal/session/ internal/pipeline/ internal/segmenter/
  internal/model/ internal/scheduler/ internal/resource/
  internal/transcript/ internal/config/ internal/observability/
  internal/workerhost/  # worker IPC router -> embedded runtime
  server/httpapi/ server/ws/ server/middleware/
  configs/ contracts/ docs/ examples/ benchmarks/ tests/ evidence/
```

Core 不依赖 server、provider 实现、Worker 或 Remote；`cmd` 是 composition root。避免循环 import。native build tag + 平台文件 + stub 明确 ErrUnsupported；Go module graph 可以有 native 依赖，但 `go list -deps ./pkg/client` 不应引入 native packages；客户端可独立纯 Go 编译。未来有真实发版诉求再拆 module。

## 运行拓扑

| 形态 | 进程 | 生命周期 | 默认用途 |
|---|---|---|---|
| Embedded | 应用内 | app owns runtime | CLI、小工具、开发测试 |
| Worker | app + child | app owns supervisor | 桌面生产环境 |
| Daemon | 本地 serve + worker | 用户级后台服务 | 多应用共享 |
| Server | serve + worker | systemd/container | Web/平板/设备 |

第一版一个 Worker、一个重推理 slot、VAD 轻量单独资源预算；多个 worker/pool 以后按 benchmark 决定。Worker 不拥有麦克风（客户端采集），无公网监听。Worker IPC 使用继承 stdin/stdout pipes；Daemon 默认 127.0.0.1:18080，HTTP+WS。UDS/Named Pipe 对外 IPC 是后续优化。服务模式不需要开启嵌入式麦克风。

## 数据流

```mermaid
sequenceDiagram
 participant C as Client
 participant R as Session
 participant V as VAD/Segmenter
 participant S as Scheduler
 participant A as ASR Provider
 participant T as Transcript
 C->>R: Feed PCM frames
 R->>V: normalized frames + sample offset
 V-->>R: closed segment
 R->>S: enqueue bounded task
 S->>A: decode immutable segment
 A-->>T: raw segment result
 T-->>C: transcript.final (segment)
 C->>R: Finish
 R->>V: Flush remaining speech
 R->>S: drain accepted tasks
 T-->>C: session.completed (full raw + optional cleaned)
```

文本后处理基于最终 raw，不改变已提交事件。TTS 输入/输出采用独立接口，不把双向语音对话写死到 ASR session。统一错误、事件及资源调度。

## 参考 Orca 的设计取舍

借鉴进程隔离、预热、VAD 前置缓冲、静音切片、积压时切片策略变化、模型按需加载/卸载、词汇表与可选 AI cleanup；不复制 Electron/TS 业务代码，不直接使用 Orca GGUF 作为 ONNX 模型，不直接照搬其线程数。当前方案的具体参数、IPC、事件协议是 Voxkite 自己的设计。源码参考入口 https://github.com/stablyai/orca 与 https://github.com/stablyai/orca/tree/main/src/main/speech ；G00 记录实际 commit 和相关文件是否仍存在。之前调研所得的架构演进不等于对当前所有文件的重新审核。
