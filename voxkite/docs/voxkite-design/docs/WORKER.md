# Worker / Supervisor / IPC

## 进程模型与传输

`voxkite-worker` 由 supervisor 使用绝对路径启动，不走 shell，不从 PATH 任意查找；native binary 与库由安装包固定。

传输是可插拔的 `Transport`：

| Transport | 平台 | 用途 |
|---|---|---|
| `uds`（Unix Domain Socket） | macOS、Linux | 生产默认 |
| `namedpipe`（Named Pipe） | Windows | 生产默认 |
| `stdio`（继承 stdin/stdout） | 任意 | 仅开发与测试 |

```go
type Transport interface {
    Listen(ctx context.Context) (Listener, error) // worker 侧
    Dial(ctx context.Context) (Conn, error)       // supervisor 侧
}
type Conn interface {
    io.ReadWriteCloser
    Peer() (PeerInfo, error) // uid / pid；用于校验对端身份
}
```

- **UDS**：socket 放在用户级运行目录（目录 0700，socket 0600，随机文件名）；`runtime.transport_path` 为空时自动选择该目录。连接建立后校验对端凭证（macOS `LOCAL_PEERCRED` / `getpeereid`，Linux `SO_PEERCRED`）；非本用户连接立即关闭。socket 路径受 `sun_path` 长度限制（缓冲区 macOS 104 / Linux 108 字节，含结尾 NUL，可用路径约 103 / 107 字节），超限时回退到短路径目录（如 `$TMPDIR` 下的 0700 子目录），不得截断文件名。macOS App Sandbox 下的应用只能连接自身容器或 App Group 内的 socket，受沙箱约束的接入方需在 G13 验证可达性，否则只能使用 Embedded 或 HTTP/WS。
- **Named Pipe**：ACL 只允许当前用户；用客户端进程 ID 校验对端。
- **stdio**：只用于开发与测试，不作为生产默认；同一 framing 与事件语义不变。

stdout/stderr 专用于日志：worker 启动后在加载任何 native 库之前，把 native 库的 stdout/stderr 重定向到结构化日志流（stderr），日志有界、不含文本与音频。因为 IPC 不再走 stdout，第三方库污染 stdout 不可能破坏帧协议，但仍需验证日志有界与不泄漏（G00C、G13）。

父进程退出时关闭连接；worker 监测 EOF/连接断开并退出；必要时配合 OS 级进程组/Job Object 生命周期适配（按平台测试）。子进程不监听公网，不持有用户云端密钥。

握手 `hello{protocol_major, minor, nonce, capabilities, transport, peer}` / `hello_ack`；不匹配 major 拒绝，minor 按能力协商；启动超时 10s（不含懒加载），模型加载有独立 deadline。

## 二进制 framing

固定 4 bytes uint32 BE frame length（不含长度字段），接 1 byte kind：1=JSON envelope；2=audio binary。总长度 1..1MiB；先验证再分配。JSON envelope 含 v/type/request_id/session_id/generation/seq/payload；音频 kind=2 后为 session UUID 16 bytes、seq uint64 BE、start_sample uint64 BE、PCM16 LE payload。一个 writer goroutine + bounded send queue，控制消息不能插入半帧；readFull，短读/超长/未知 kind 终止连接。详细事件见 contracts/wire.md。P2 可不传 TTS binary，P5 以反向音频帧扩展 capability。framing 与传输无关：uds / namedpipe / stdio 三种 Transport 跑同一套 contract suite。

## 任务与故障

- Parent runtime 为每请求分配 ID，建立 pending map，响应必定 resolve/reject；最大 pending 64。Session ID + generation 防止重启后的旧事件混入。
- **control 通道**：cancel、unload、status、heartbeat、shutdown 走独立通道，不排在 heavy 推理队列后面。heartbeat 由 control loop 处理，不阻塞在 Decode；单任务 deadline 另行监视，不能只靠 heartbeat 检测 native hang。
- heartbeat 每 5s，连续 3 次超时认定不健康。
- Cancel 通知 worker；未执行任务移除，执行中尝试协作取消；native 不响应且超出 cancel grace（默认 2s），标记任务失败、终止 worker；该 Worker 上其他任务均 WORKER_LOST，不自动重放已接收的实时音频。
- 重启指数退避 0.5s→1→2→4→8s 上限 30s（加入 jitter）；60s 内 3 次失败打开 circuit breaker 30s，显式恢复/下一次探测后关闭；记录 crash 原因，不循环耗尽 CPU。
- Shutdown：停止 admission，发送 shutdown，等待 5s，超时 kill + Wait 回收；结束 pending，关闭连接/goroutine。worker 崩溃时 supervisor 保持 app 存活。
- Worker 是模型/lease 真实状态 owner；重启后模型状态 UNLOADED，按下一请求懒加载，父进程不可用旧 ready 缓存。
- v1 固定一个 Worker、一个 heavy slot；多 Worker 或多 slot 需单独验证与 ADR。

验收：fake child 支持 short read、非法 frame、hang、panic/exit、stderr flood、handshake mismatch；验证超时、重启、所有请求终结、无 zombie/FD/goroutine 泄漏。传输专项：非本用户连接被拒绝、socket/pipe 权限、EOF 与半关闭语义、三种 Transport 行为一致、native 日志重定向后日志有界。native crash/hang 测试用专用测试进程，不破坏主机。
