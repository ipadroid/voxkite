# Worker / Supervisor / IPC

## 进程模型

`voxkite-worker` 由 supervisor 使用绝对路径启动，不走 shell，不从 PATH 任意查找；native binary 与库由安装包固定。stdin/stdout 为 IPC，stderr 结构化日志（持续 drain、有界、不含文本），不允许第三方 stdout 污染帧协议，G13 实测并重定向 native 日志。父进程退出时关闭管道；worker 监测 EOF 并退出；必要时 OS 级进程组/Job Object 生命周期适配（按平台测试）。

握手 `hello{protocol_major, minor, nonce, capabilities}` / `hello_ack`；不匹配 major 拒绝，minor 按能力协商；启动超时 10s（不含懒加载），模型加载有独立 deadline。子进程不监听公网，不持有用户云端密钥。

## 二进制 framing

固定 4 bytes uint32 BE frame length（不含长度字段），接 1 byte kind：1=JSON envelope；2=audio binary。总长度 1..1MiB；先验证再分配。JSON envelope 含 v/type/request_id/session_id/generation/seq/payload；音频 kind=2 后为 session UUID 16 bytes、seq uint64 BE、start_sample uint64 BE、PCM16 LE payload。一个 writer goroutine + bounded send queue，控制消息不能插入半帧；readFull，短读/超长/未知 kind 终止连接。详细事件见 contracts/wire.md。P2 可不传 TTS binary，P5 以反向音频帧扩展 capability。

## 任务与故障

- Parent runtime 为每请求分配 ID，建立 pending map，响应必定 resolve/reject；最大 pending 64。Session ID + generation 防止重启后的旧事件混入。
- heartbeat 每 5s，连续 3 次超时认定不健康；heartbeat 由控制 loop 处理，不阻塞在 Decode；单任务 deadline 另行监视，不能只靠 heartbeat 检测 native hang。
- Cancel 通知 worker；未执行任务移除，执行中尝试协作取消；native 不响应且超出 grace（默认 2s），标记任务失败、终止 worker；该 Worker 上其他任务均 WORKER_LOST，不自动重放已接收的实时音频。
- 重启指数退避 0.5s→1→2→4→8s 上限 30s（加入 jitter）；60s 内 3 次失败打开 circuit breaker 30s，显式恢复/下一次探测后关闭；记录 crash 原因，不循环耗尽 CPU。
- Shutdown：停止 admission，发送 shutdown，等待 5s，超时 kill + Wait 回收；结束 pending，关闭 pipes/goroutines。worker 崩溃时 supervisor 保持 app 存活。
- Worker 是模型/lease 真实状态 owner；重启后模型状态 UNLOADED，按下一请求懒加载，父进程不可用旧 ready 缓存。

验收：fake child 支持 short read、非法 frame、hang、panic/exit、stderr flood、handshake mismatch；验证超时、重启、所有请求终结、无 zombie/FD/goroutine 泄漏。native crash/hang 测试用专用测试进程，不破坏主机。
