# done.md — 已完成任务

任务在 `todo.md` 中开发并验收通过后移除，并在此追加一行。规则见 `AGENTS.md`。

| ID | 日期 | 做了什么 | 证据 | Commit |
|---|---|---|---|---|
| 框架 | 2026-12-05 | 主控初始化仓库与 Go module；实现公共契约包 `pkg/speech`、`pkg/{asr,vad,tts,rewrite}`、`internal/clock`（含单元测试）；Makefile、CI、配置与契约文件就位 | `voxkite/pkg/speech/speech_test.go`（`go test ./...` 通过） | 初始提交 |
| G02-3 | 2026-12-05 | wire Envelope、命令/事件常量、Event↔Envelope 映射；wire.md golden 与 OpenAPI 一致性测试 | `voxkite/evidence/G02-3.md` | dd0b737（主控合并后修正了 session.created 校验与 payload 编码） |
| G07-1 | 2026-12-05 | 配置 schema（完整 eco.yaml）、默认值、校验、加载、点号键覆盖 | `voxkite/evidence/G07-1.md` | 43c0a70（主控合并后修正了字段名拼写与零时长） |
| G04-1 ~ G04-3 | 2026-12-05 | 确定性 mock ASR / VAD（三形态）/ TTS / Rewriter 与 FakeClock；编译期接口断言 | `voxkite/evidence/G04-1.md`、`G04-2.md`、`G04-3.md` | 8c54faa（主控合并后修正了 VAD 阈值优先级与 native 缓冲上限） |
| G03-1 ~ G03-5 | 2026-12-05 | PCM16↔float32 与 downmix、WAV 流式读写、流式重采样、有界 ring | `voxkite/evidence/G03-1.md` ~ `G03-5.md` | 5674398（主控合并后修正了重采样核与 DecodeFrame 声道数） |
| G00A-1 ~ G00A-4 | 2026-12-05 | 锁定 sherpa-onnx-go/v2 v2.0.3 与 Go 1.27.4；下载并校验 SenseVoice INT8、Silero VAD；实测识别与 VAD 能力 | `voxkite/evidence/G00A-1.md` ~ `G00A-4.md`、`voxkite/docs/upstream-lock.md` | fb8d5a7（主控独立复核了版本、URL、SHA256、许可文本并重跑 smoke） |
| G02N | 2026-12-05 | 主控依据 G00A 实测冻结 native 契约：SenseVoice 模型能力、Silero `VADCapabilities` 取值、配置映射、`auto` → `native` | `voxkite/docs/native-contract.md`、ADR 0001-D | 主控直接编写 |
| G07-2 | 2026-12-05 | 音频预算：原子预留、每会话上限、分类记账、BufferLease | `voxkite/evidence/G07-2.md` | 2cdf7de（主控合并后按 ADR 0001-E 修正了 in-flight 记账） |
| G07-4 | 2026-12-05 | 动态超时计算（queue_wait / decode / finish_drain / model_load / warmup） | `voxkite/evidence/G07-4.md` | d6b5878 |
| G07-5 | 2026-12-05 | 自适应三态状态机（NORMAL / DEGRADED / OVERLOADED、min_dwell、recover_consecutive） | `voxkite/evidence/G07-5.md` | d6b5878 |
| G07-6 | 2026-12-05 | 指标注册表（低基数 label、series 上限）、Prometheus 文本导出、进程 RSS/CPU 采样器 | `voxkite/evidence/G07-6.md` | d1a119f |
| G07-3 | 2026-12-05 | 三通道调度器：heavy 单 slot、light、control 不排队；跨会话轮转、优先级与老化、排队取消、排队超时 | `voxkite/evidence/G07-3.md` | 1e83d0b（主控合并后修正了会话状态泄漏） |
| G09-1 ~ G09-5 | 2026-12-05 | raw 确定性拼接（raw 不可变）、确定性 normalize（空白/可选口头禅/词典，不动数字与否定）、作用域词典与冲突检测、UTF-8 diff、assessment 策略（强制 raw、normalizer/rewriter 零调用） | `voxkite/evidence/G09-1.md` ~ `G09-5.md` | ac1f4b2（主控验收 `make check` 通过；口径确认见 ADR 0001-F） |
| G13-1 | 2026-12-06 | IPC framing：4 字节 BE 长度 + kind、JSON envelope、音频头（16B UUID + seq + start_sample + PCM16 LE）、1 MiB 上限先校验再分配、短读/半帧/未知 kind 处理、单 writer goroutine + 有界发送队列（满则 BACKPRESSURE）；含 `FuzzReadFrame` | `voxkite/evidence/G13-1.md` | 225db9b（主控复跑 `make check` 与 20s fuzz 通过；口径见 ADR 0001-G） |
| G06-1 | 2026-12-06 | custom segmenter 状态机：IDLE/CANDIDATE/SPEECH/TAIL/FINISHED、pre-roll、min_speech、silence_end、max_segment 低能量强制切分、Flush/Reset、样本守恒记账与有界缓冲 | `voxkite/evidence/G06-1.md` | b88f75d（主控复跑 `make check` 与 `go test -race` 通过；口径见 ADR 0001-H） |
| G12-3 | 2026-12-06 | 模型生命周期：状态机、singleflight 加载、refcount lease、idle unload、加载失败回退 VERIFIED/ABSENT、Loader 抽象（不依赖 native） | `voxkite/evidence/G12-3.md` | 23096c7（主控合并后修正：卸载时 `Close` 错误不再丢弃，改为随 `UNLOADING→VERIFIED` 事件上报，并补 `TestLifecycleUnloadReportsCloseError`；口径见 ADR 0001-I） |
| G12-1 | 2026-12-06 | catalog 与 manifest：字段 schema、许可与 verification 门禁（`unknown` 不视为许可、缺 evidence 自动降级为 unverified）、JSON 校验；`models/catalog.json` 两条已锁定条目（SHA256 与许可口径与 G00A-2 一致） | `voxkite/evidence/G12-1.md` | 63e889d（主控复跑 `make check` 通过；口径见 ADR 0001-J） |
| G12-2 | 2026-12-06 | store：import / verify / remove、原子 staging + fsync + rename、路径穿越与 symlink 防护、解包上限（条目数/总字节/单文件/膨胀比）、跨进程锁（unix `Flock`，非 unix 返回 `ErrUnsupported`） | `voxkite/evidence/G12-2.md` | 63e889d（主控复跑 `make check` 通过；口径见 ADR 0001-J） |
| G00A-5 | 2026-12-06 | 麦克风采集库选型与实测：锁定 `github.com/gen2brain/malgo v0.11.28`（Unlicense）；真机采集 2 秒落盘，设备枚举、16 kHz 单声道兑现；发现默认设备可能是虚拟静音设备、malgo 无溢出计数且不暴露设备通知 | `voxkite/evidence/G00A-5.md`、`voxkite/docs/upstream-lock.md` §9 | 64529ee（主控复跑 `make check` 通过；口径见 ADR 0001-K） |
| G00A-6 | 2026-12-06 | Kokoro TTS 最小验证：锁定 `kokoro-int8-multi-lang-v1_1`（归档 SHA-256 `259c9c8b…af3e9c`，主控独立复算一致）、103 voices、24000 Hz、Apache-2.0；发现词典外词被静默丢弃、取消只在句子边界生效 | `voxkite/evidence/G00A-6.md`、`voxkite/docs/upstream-lock.md` §10 | 64529ee（主控复跑 `make check` 通过；口径见 ADR 0001-K） |
| G12-4 | 2026-12-06 | 受信下载：仅 HTTP(S)（明文 http 限 loopback、拒绝 https→http 降级）、边写边算 SHA-256 + 限长、安装复用 `Store.Import`、取消清理、进程内 singleflight + 跨进程下载锁；非归档产物按 `files[].relative_path` 落盘 | `voxkite/evidence/G12-4.md` | 2e5042a（主控复跑 `make check` 与 `-race` 通过；口径见 ADR 0001-L） |
| G13-2 | 2026-12-06 | IPC Transport：uds / namedpipe / stdio；对端凭证校验（macOS `LOCAL_PEERCRED`、Linux `SO_PEERCRED`、Windows SDDL + 进程令牌 SID）、socket 目录 0700 / 文件 0600、`sun_path` 超长回退；三种连接均实现 `io.ReadWriteCloser` | `voxkite/evidence/G13-2.md` | 7d77e1a（主控复跑 `make check`、`-race` 与 `GOOS=windows/linux` 交叉编译通过；口径见 ADR 0001-L） |
| G05-1 | 2026-12-06 | SenseVoice native adapter（build tag `native`）：加载、offline decode、warmup、`CopyFactorObserver` 钩子、非 16 kHz 重采样与下混、ctx 前后检查；真实模型与真实 fixture 通过 | `voxkite/evidence/G05-1.md` | 17bd8f5（主控在 main 仓库内复跑 `go test -tags native ./providers/sherpa/...`：32 PASS / 0 FAIL / 0 SKIP；口径见 ADR 0001-M） |
| G05-2 | 2026-12-06 | 非 native stub：导出面与 native 变体一致，`Load` 一律返回 `speech.ErrUnsupported`，不访问文件系统、不联网 | `voxkite/evidence/G05-2.md` | f0757a8（主控复跑 `CGO_ENABLED=0 go build ./...` 与 `make check` 通过；主控合并后更新了 `providers/sherpa/doc.go`；口径见 ADR 0001-M） |
| G08-1 | 2026-12-06 | session actor：单写入者 actor、事件序号、Feed 原子准入（先预留预算再复制，拒绝时不消费音频）、Finish/Cancel/Close、终态事件 exactly once、slow consumer 处理 | `voxkite/evidence/G08-1.md` | fabefbe + f30637c（主控复跑 `make check`、`-race` 与 38 个用例全 PASS；口径见 ADR 0001-N） |
| G08-2 | 2026-12-06 | pipeline 编排：分段权威解析、VAD 分段 → 调度解码 → 按段序提交 → raw 组装 → Finish drain；assessment 强制 raw、不调 normalizer/rewriter、不发 `transcript.corrected`；空转写段丢弃 | `voxkite/evidence/G08-2.md` | bba1a3e + 6de6150（主控合并后修正 `TestNoGoroutineLeak` 在并行负载下的 flake：收敛窗口 2s→10s，失败时 dump goroutine 栈；口径见 ADR 0001-N） |
| G10-1 | 2026-12-06 | embedded runtime：组合 provider、模型生命周期、scheduler、session，实现 `speech.Runtime`；`go test -race ./runtime/embedded/...` 43 用例全过；非 native 构建诚实返回 `UNSUPPORTED` | `voxkite/evidence/G10-1.md` | 5aa6d27（主控验收后修复三处既有缺陷：lease 释放顺序、已终态会话的幂等 Cancel/Close、任意块长帧；见 72bb1cb 与 ADR 0001-P） |
| G10-2 | 2026-12-06 | CLI：transcribe（WAV 流式）、doctor、JSON/plain 输出、exit code `0/1/2/3`、`--purpose assessment`；**DONE (mock-only)**：真实 provider 的 CLI 路径需 G06-3 / G12-5，非 native 构建下如实返回 `UNSUPPORTED`（exit 3、stdout 空），未伪造识别结果 | `voxkite/evidence/G10-2.md` | 5aa6d27（主控验收 `make check` 通过；口径见 ADR 0001-P） |
| G10-3 | 2026-12-06 | `examples/transcribe` 最小转写示例；`go build ./examples/...` 与 `go test ./examples/...` 通过 | `voxkite/evidence/G10-3.md` | 5aa6d27（主控验收 `make check` 通过；口径见 ADR 0001-P） |
| G00C-1 | 2026-12-06 | 打包检查脚本 `scripts/check-native-bundle.sh`：`lipo -archs`（逐文件）、`otool -L` / `otool -l`、rpath、干净环境首次运行；连跑 3 次输出字节完全一致；发现链接后二进制带指向 module cache 的绝对 `LC_RPATH`，打包必须删除并改为 `@executable_path/../lib` | `voxkite/evidence/G00C-1.md`、`voxkite/docs/COMPATIBILITY.md` | ff93313（主控更新兼容矩阵 2f9fd24；签名与公证未做，本机无 codesigning 身份） |
| G00C-2 | 2026-12-06 | 进程卫生：native 日志只写 fd 2、**stdout 保持 0 字节**、IPC 帧流完整、stderr 有界（5/10/30 s = 999/1221/1446 B）、转写文本未泄漏；主控独立复跑 5 s 负载与报告逐项一致；**发现 native 日志含模型文件本机绝对路径（含用户名）→ 脱敏要求已写入 G14-1 / G13-3 任务书** | `voxkite/evidence/G00C-2.md`、`voxkite/docs/COMPATIBILITY.md` | 59a2703（口径见 ADR 0001-Q；仅 macOS amd64，Kokoro 与流式 ASR 未测） |
| G00C-3 | 2026-12-06 | UDS 对端凭证最小验证：`LOCAL_PEERCRED` + `getpeereid` + 产品 transport 校验路径，12 项检查全过，主控独立复跑一致；实测 `LOCAL_PEERPID` 在 socket pair 上返回建 pair 的进程 → `PeerInfo.PID` 仅在真实连接 socket 上可信、访问判定以 UID 为准（已写入 `pkg/protocol/ipc` 文档注释） | `voxkite/evidence/G00C-3.md`、`voxkite/docs/COMPATIBILITY.md` | 59a2703（主控修正探针在不支持平台零检查却退出 0 的问题，见 de77ad2 与 ADR 0001-Q；仅 macOS amd64，跨用户场景为模拟） |
| G14-1 | 2026-12-06 | supervisor：绝对路径 spawn（不走 shell）、hello/hello_ack 握手 + 10 s 启动超时、heartbeat 5 s / 连续 3 次未答判不健康、task watchdog、cancel grace 2 s、退避 0.5→30 s + jitter、熔断 60 s 内 3 次失败打开 30 s、pending ≤ 64 且每请求恰好终结一次、generation fence、shutdown（停 admission → 5 s → kill + Wait）、supervisor 侧 stdio 传输；**日志脱敏**（主目录 → `$HOME`、用户名 → `$USER`，跨写边界 256 B 重叠窗口；错误日志只记错误码）；36 用例 `-race` 全过，主控临时禁用脱敏后 3 个用例如期 FAIL | `voxkite/evidence/G14-1.md` | baaa591（**DONE (mock-only)**：用进程内 fake child，无真实 worker 二进制，真实 spawn/kill/reap 属 G16-1；未接入 uds/namedpipe；主控合并后更新 `runtime/worker/doc.go` 并修正 5 处指向不存在文件的 `docs/WORKER.md` 引用；口径见 ADR 0001-R） |
| G15-1 | 2026-12-06 | 自适应切片接入：三态映射（NORMAL 原样 + preview 开 / DEGRADED 关 preview + 推迟切点合并相邻未提交片段 / OVERLOADED 拒新音频且**不消费该帧**）、积压以时长计且处理新帧前检查上界、`MinSpeech`/`MaxSegment` 三态不变、未知状态按 OVERLOADED；17 个新用例 + 17 个 G06-1 既有用例 `-race` 全过 | `voxkite/evidence/G15-1.md` | baaa591（**DONE (mock-only)**：控制器尚未接入 pipeline（已新增后续任务 G15-3）；未与 `scheduler.Adaptive.Observe` 端到端联动；DEGRADED 的 silence_end 倍数 2× 是可配置初值，待 G00B 校准；口径见 ADR 0001-R） |
| G13-3 | 2026-12-06 | workerhost：hello/hello_ack 握手（major 不匹配 `UNSUPPORTED` 断开、minor 取 min、capability 取交集、10 s 只覆盖握手）、request map（上限 64、连接结束 `failAll` 终结全部 pending）、session route（自生成 UUID、generation fence 丢弃旧 generation、音频 seq/offset 不连续则取消会话）、control 通道（读循环不阻塞，长解码期间 heartbeat/cancel 仍 < 500 ms 应答）、**fd 层 native 日志重定向**（dup2 fd 1/2，可在加载 native 库前调用，sink 总量有界并计数丢弃）、对端凭证以 UID 为准；31 用例 `-race` 全过，`GOOS=windows/linux/plan9` 均可编译 | `voxkite/evidence/G13-3.md` | ea2c6b1（主控验收 `make check` 通过；主控补齐脱敏缺口：主目录外的用户名路径元素也替换，见 a7747d0 与 ADR 0001-S；model.* 因 `speech.Runtime` 未实现可选接口而回 `UNSUPPORTED`；未跑 native，Windows RID 仅编译验证） |
| G04-4 | 2026-12-06 | 通用 contract suite（对任意 `speech.Runtime`）：`Factory`/`Options`/`Run`/`RunWith` + 9 个行为用例（生命周期、Transcribe、Session、ChunkLengths、FeedAtomicity、Finish、IdempotentCancelClose、ErrorCodes、SlowConsumer）与 4 个块长变体；用 `runtime/embedded` + `providers/mock` 实跑；主控把 `internal/pipeline` 换回修复前版本后 `ChunkLengths` 三个变体如期 FAIL，确认套件真的接线 | `voxkite/evidence/G04-4.md` | cced6d0（主控验收 `make check` 通过；`transcript.partial` 未观测（等 G15-2）；`RESOURCE_EXHAUSTED` 真实路径未复现（等 G16-1）；口径见 ADR 0001-T） |
| G13-4 | 2026-12-06 | `cmd/voxkite-worker` 进程入口：stdio 传输（先 `dup` 保存 fd 1/2，再调 `RedirectNativeLogs`，保存的 fd 1 走帧、fd 2 走日志，stdout 除帧外零字节）、组合根沿用 `cmd/voxkite` 口径（mock 必须显式开关 + `hello_ack` 广告 synthetic）、VAD native adapter 缺失时点名 G06-3 清晰失败、flag/配置/环境变量的路径穿越校验、EOF 后有序退出；26 用例 `-race` 全过，端到端用真实二进制跑通 hello→create→音频→finish 并逐帧重放证明 stdout 全是合法帧；主控独立冒烟：默认 exit 3 + stdout 0 字节、`--mock` 下 stdin EOF 后 exit 0 | `voxkite/evidence/G13-4.md` | e191c83（**DONE (mock-only)**：真实识别路径被 G06-3 阻塞；非 unix 平台启动即 `UNSUPPORTED`；native 构建与真实 supervisor 对接未实测（属 G16-1）；主控修复了 workerhost 一次 `session.create` 发两个 `session.created` 的缺陷，见 15ba993 与 ADR 0001-U） |
| G14-2 | 2026-12-06 | worker runtime adapter：`speech.Runtime`/`speech.Session` over IPC（`runtime/worker/client.go`、`runtime.go`，59 用例 `-race` 全过；pending 超限统一为 `RESOURCE_EXHAUSTED`；与真实 worker 的集成属 G16-1） | `voxkite/evidence/G14-2.md` | `0719e2d`（合并 `f0ac158`；口径见 ADR 0001-V） |
| G17-1 | 2026-12-06 | HTTP 中间件层：Host 允许列表（421）、Origin 策略（空 = 全拒、`null` 永不接受、预检 204）、bearer scope（401/403，scope 不隐含）、body 限制（413）、request ID、日志脱敏；纯 Go `httptest` 53 用例通过，无第三方依赖 | `voxkite/evidence/G17-1.md` | `e71ae4b`（合并 `20f09a5`；主控修正端口比较见 ADR 0001-W） |
| G06-3 | 2026-12-06 | Silero VAD native adapter 与 stub：`Feed`/`Process`/`Flush`/`NextSegment`/`Reset` 映射到 sherpa-onnx，窗口必须 512（否则 `INVALID_ARGUMENT`，防 ONNX Runtime SIGABRT）；真实模型复现 G00A-3 实测（1875 窗口、1594 语音、281 静音、末段 817760..960000）；native 59 用例通过，无 SKIP | `voxkite/evidence/G06-3.md` | `67debc2`（合并 `92059a8`；主控修正见 ADR 0001-X） |
| G06-4 | 2026-12-06 | Silero VAD 接入三个组合根：`silero`/`sherpa`/`sherpa-onnx` 构建 `sherpa.NewVADProvider`，mock 与未知名字行为不变，无 build tag 分支（非 native 由 stub 的 `Load` 报 `UNSUPPORTED`）；`vad.threads`→`NumThreads`、`vad.max_segment`→`MaxSegmentSeconds`（向上取整）；解除 `G13-4`/`G10-2` 的 mock-only 阻塞 | `voxkite/evidence/G06-4.md` | `304dba7`（合并 `9ef530c`；口径见 ADR 0001-Y） |
| G14-3 | 2026-12-06 | `Supervisor.Conn()` 交接已握手的连接与 generation，`RuntimeOptions.Conn`+`Generation` 跳过二次握手与二次 `ipc.NewConn`（worker 侧 hello 计数恰为 1）；单一读者边界由唤醒 ping 保证；`Runtime` 不关借来的连接，worker 死亡后报 `WORKER_LOST` 且不再写死连接；64 用例 `-race` 全过 | `voxkite/evidence/G14-3.md` | `df1124b`（合并见 ADR 0001-Z） |
| G18-1 | 2026-12-06 | WS 一次性 ticket 核心：32 字节 `crypto/rand` → 43 字符 base64url，服务端只存 SHA-256 摘要；30s 有效期（时钟注入）；查找+删除在同一把锁内，64 并发重放恰好 1 个成功；子协议 `voxkite.v1, ticket.<value>` 解析，回显恒为常量、绝不回显 ticket；存储上限 4096、签发前清扫；无日志、无 URL、明文不落任何字段；28 用例 `-race` 全过 | `voxkite/evidence/G18-1.md` | `634bb5c`（合并 `98d89f4`；裁决见 ADR 0001-AA） |
| G17-2 | 2026-12-06 | REST `POST /v1/audio/transcriptions`：multipart 流式（`io.Pipe` 边到边交 runtime，不物化、不落盘）、WAV header 检查（坏 400 / 格式不支持 415 / 时长超限 413）、`json`/`text`/`voxkite_verbose`、assessment 边界强制（422 `ASSESSMENT_POLICY`，不提升 mode，剥掉 normalized/rewritten）、错误体统一走 `middleware.WriteError`；40 用例 `-race` 全过（mock-only 运行时） | `voxkite/evidence/G17-2.md` | `a008c5c`（合并 `4de0867`；裁决见 ADR 0001-AB） |
| G16-1 | 2026-12-06 | Worker P2 gate 集成测试：真实 `go build` 的 worker 二进制 + 真实进程 + 真实 `os.Pipe`；覆盖会话链路、kill/restart/reap（无僵尸）、两个并发 client、RSS/CPU 实测、连接交接（hello 恰 1 条、单一读者、worker 死亡后 `WORKER_LOST` 且不写死连接）、脱敏；15 用例全过，`--count=5 -race` 稳定；**发现 4 项缺陷**（见 ADR 0001-AC） | `voxkite/evidence/G16-1.md` | `480d5a1`（合并 `782e5cc`；发现见 ADR 0001-AC） |
| G13-5 | 2026-12-06 | 修复 `session.finish` 越过排队音频的静默丢音：finish 在 wire 顺序上封口（`sealAudio`）+ 等音频泵排空（`waitAudio`）后才 `sess.Finish`；另修「终态应答早于已缓冲的 admission/transcript 事件」（`waitEvents`）并让终态事件按 outcome 判定（`terminalSequence(state)`）；`defect_test.go` 由「断言缺陷复现」反转为「全部样本准入 + 恰好 1 个 completed + 0 个 error/canceled」；真实进程实测 16000 → 96000 全部准入 | `voxkite/evidence/G13-5.md` | `f952a18`（合并见 ADR 0001-AD） |
| G14-4 | 2026-12-06 | 修复 Worker 交接失败后的进程回收和自动重启，补齐交接后 stderr 的一次性脱敏上报。真实 stdio 进程通过竞态测试，ASR/VAD 使用 mock | `voxkite/evidence/G14-4.md` | `214e1f1`（合并 `3f6f607`，裁决见 ADR 0001-AE） |
| G17-4A | 2026-12-06 | 健康探针与指标 HTTP handler，覆盖独立探针状态、admin scope 与 Prometheus 实际样本。主控复跑定向 race 测试和 `make check` 通过，服务挂载由 G19-3 验收 | `voxkite/evidence/G17-4A.md` | `a6e88e7`（合并 `cea2343`） |
| G17-3A | 2026-12-06 | 有界进程内 operation registry，覆盖容量、并发、状态转换和终态 TTL。主控修正随机源读失败及碰撞处理，定向竞态测试和 `make check` 通过 | `voxkite/evidence/G17-3A.md` | `9cb8ae6`（合并 `509c281`，主控补丁见本条提交） |
| G18-2A | 2026-12-06 | WebSocket ticket 签发 HTTP handler，覆盖权限、一次性消费、过期、容量和禁止缓存。定向竞态测试及 `make check` 通过 | `voxkite/evidence/G18-2A.md` | `f449c61`（合并 `6f13f16`） |
| G18-2B | 2026-12-06 | WebSocket 命令、PCM 帧、事件转换及边界测试。定向竞态测试及 `make check` 通过，真实连接由 G18-2D/C 验收 | `voxkite/evidence/G18-2B.md` | `2accbd1`（合并 `943f02b`） |
| G13-6 | 2026-12-06 | 修复真实 UDS 帧测试在异步发送前关闭连接导致的偶发 EOF。仅改测试顺序，保留双向断言。单核竞态测试 100 次和 `make check` 通过 | `voxkite/evidence/G13-6.md` | `c38795f`（合并 `227a187`） |
| G17-4B | 2026-12-06 | 文本规范化 HTTP handler，覆盖 inference scope、64 KiB 体上限、assessment 拒绝、词表选择、原文与字节级规则差异。定向竞态测试及 `make check` 通过 | `voxkite/evidence/G17-4B.md` | `0701c7d`（合并 `9cf5520`） |
| G18-2D | 2026-12-06 | 已升级 WebSocket 会话及验收修正，覆盖断连撤销、在途 Feed 事件、Finish 幂等、短帧取消与背压。真实 loopback 和 fake runtime 的竞态测试五轮及 `make check` 通过，识别链路为 mock-only | `voxkite/evidence/G18-2D.md` | `7b9b812`、`aaac6f7`（合并 `7d6b65c`、`278acaa`，主控补丁见本条提交） |
| G17-3C | 2026-12-06 | 管理端资源快照，验证 admin scope、预算与指标 JSON、空集合和错误路径。定向竞态测试及 `make check` 通过 | `voxkite/evidence/G17-3C.md` | `700984d`（合并 `8473d46`） |
| G18-2C | 2026-12-06 | Realtime WebSocket 升级鉴权。真实 loopback 验证 bearer、一次性 ticket、Origin、严格子协议与会话 UUID，runtime 使用 mock。定向竞态测试及 `make check` 通过 | `voxkite/evidence/G18-2C.md` | `bf1b9c5`（合并 `040d009`，主控补丁见本条提交） |
| G17-3B1 | 2026-12-06 | 只读模型目录与状态 HTTP 查询。验收权限分离、目录最小字段、未知 ID 不调用后端及状态脱敏。定向竞态测试及 `make check` 通过，状态后端为 mock-only | `voxkite/evidence/G17-3B1.md` | `59baf3b`（合并 `de1e852`） |
| G19-1A | 2026-12-06 | 纯 Go HTTP 客户端核心和模型列表，覆盖 bearer、TLS、期限、显式 GET 重试及拒绝重定向。定向测试、依赖检查和 `make check` 通过 | `voxkite/evidence/G19-1A.md` | `82c07f7`（合并 `cb4d39d`，主控修正 `98929bd`） |
| G17-3B2 | 2026-12-06 | 模型下载、加载、卸载及 operation 查询 handler，覆盖有界执行、权限、活动 lease 冲突和生命周期回收。竞态测试与 `make check` 通过，后端回调为 mock-only | `voxkite/evidence/G17-3B2.md` | `608e6d7`（合并 `c0426fe`，主控补丁见本条提交） |
| G19-1C1 | 2026-12-06 | WebSocket 客户端握手和单次会话创建，覆盖 bearer、仅握手失败的显式重试和错误关闭。主控补 transport 超时及 create 上限回归。无 CGO、竞态测试与 `make check` 通过，loopback 为 mock-only | `voxkite/evidence/G19-1C1.md` | `e533784`（合并 `df4bbdb`，主控补丁见本条提交） |
| G19-1B | 2026-12-06 | 远程文件流式转写，文本字段先于 WAV，禁止 POST 重试，校验响应 mode/purpose。真实 HTTP handler 与 fake runtime 跑通 WAV loopback，`make check` 通过 | `voxkite/evidence/G19-1B.md` | `3142f91`（合并 `4c17eec`，主控修正见本条提交） |
| G19-3A | 2026-12-06 | 本地凭据原子创建、owner 权限和 admin/inference scope 分离，补随机读取失败回归，`make check` 通过 | `voxkite/evidence/G19-3A.md` | `949f460`（合并 `7903afb`，主控修正见本条提交） |
| G19-1C2 | 2026-12-06 | 远程 WebSocket 会话通过真实 handler + fake runtime 回环，验收覆盖短帧、容量、取消、关闭、慢消费者和 raw 策略（mock-only） | `voxkite/evidence/G19-1C2.md` | `accc346`（合并 `98ad769`，主控修正见本条提交） |
| G19-3B | 2026-12-06 | P3 HTTP/WS 路由、鉴权顺序、上传边界及共享票据回环通过，补重复与空 Origin 拒绝（mock-only） | `voxkite/evidence/G19-3B.md` | `08a48a5`（合并 `582e898`，主控修正见本条提交） |
| G19-2A | 2026-12-06 | WebSocket 创建与活跃会话可随 owner 生命周期取消，已完成结果保留，回环和 `make check` 通过（mock-only） | `voxkite/evidence/G19-2A.md` | `acdc8b4`（合并 `56e8455`） |
| G19-3C1A | 2026-12-06 | Embedded 就绪、真实预算和模型管理接线，验证活动 lease 禁止卸载及缓存模型任务校验（mock-only） | `voxkite/evidence/G19-3C1A.md` | `a1ba3f3`（合并 `1b6a314`，主控修正见本条提交） |
| G19-2B | 2026-12-06 | 纯 Go Remote Runtime，覆盖共享启动探测、HTTP 文件流、WebSocket 会话与生命周期取消，补启动鉴权上下文回归（mock-only） | `voxkite/evidence/G19-2B.md` | `04404e3`（合并 `d367eb2`，主控修正见本条提交） |
| G06-2 | 2026-12-06 | Native VAD 闭合段按 max_segment 切分，校验绝对样本区间和 PCM 连续性，保留短尾及 Feed 错误（mock-only） | `voxkite/evidence/G06-2.md` | `4dbb44d`（合并 `b45ee49`，主控修正见本条提交） |
| G12-5A | 2026-12-06 | 本地 models list/verify，支持 JSON、多版本和文件完整性校验，并回归文本输出失败 | `voxkite/evidence/G12-5A.md` | `18b06b5`（合并 `5032172`，主控修正见本条提交） |
| G19-3C1B | 2026-12-06 | Worker 服务后端按 generation 复用唯一连接，重启保留旧会话终态，真实子进程验证 PCM 隔离和超时回收（mock-only） | `voxkite/evidence/G19-3C1B.md` | `5376876` + `4a0b1c5` + `e835950`（合并 `3d864be`，主控修正见本条提交） |
| G12-5B | 2026-12-06 | models pull 受信下载与原子安装，回环 TLS 验证门禁、校验、幂等和取消清理 | `voxkite/evidence/G12-5B.md` | `5a1fc15`（合并 `a8aad1f`，主控修正见本条提交） |
| G19-3C1C | 2026-12-06 | Serve 后端连接同一 Runtime 的 REST/WS、就绪与模型管理，补 Worker 超时和配置路径验证（mock-only） | `voxkite/evidence/G19-3C1C.md` | `ea1666c`（合并 `98e86b3`，主控修正见本条提交） |
| G12-5C | 2026-12-06 | models import 按显式清单校验本地目录或归档，保留来源证据、验证状态及已安装版本 | `voxkite/evidence/G12-5C.md` | `9ac1298`（合并 `b1d0d38`，主控结果写入复用见本条提交） |
| G19-3C2A | 2026-12-06 | 前台 serve、TLS、凭据与关停，实际 Worker 进程通过本地 mock 转写与 SIGTERM 冒烟（mock-only） | `voxkite/evidence/G19-3C2A.md` | `5f9cb42`（合并 `068461a`） |
| G00B-1A | 2026-12-06 | 单段同步 Decode wall 计时和 rtf_decode 计算，失败与取消不产出有效样本（mock-only） | `voxkite/evidence/G00B-1A.md` | `870461c`（合并 `9730929`，主控修正见本条提交） |
| G19-3C2B | 2026-12-06 | status CLI 只读探测 liveness/readiness，支持 JSON、证书校验与明确的超时诊断 | `voxkite/evidence/G19-3C2B.md` | `8da69d3`（合并 `1bb8bf3`，主控修正见本条提交） |
| G00B-1B | 2026-12-06 | 客户端 Finish 至收到 session.completed 的单次计时，覆盖事件先到、失败、取消和会话清理（mock-only） | `voxkite/evidence/G00B-1B.md` | `4de292d`（合并 `b714887`，主控修正见本条提交） |
| G19-3D1 | 2026-12-06 | macOS 用户级 LaunchAgent，实际 CLI 与 Worker 通过临时 bootstrap、status、bootout 及清理验证（mock-only） | `voxkite/evidence/G19-3D1.md` | `fa619d1`（合并 `93a0904`，主控复测见本条提交） |
| G00B-1C | 2026-12-06 | SenseVoice 单段 native Decode 基准，真实模型烟测及空缓存 SKIP，修复不完整缓存遮蔽备选目录 | `voxkite/evidence/G00B-1C.md` | `a9fb2af`（合并 `2c56845`，主控修正见本条提交） |
| G19-3D2 | 2026-12-06 | 非 root Docker 样例，Linux amd64 只读根文件系统下的可信 TLS、真实 Worker 与启停复验（mock-only） | `voxkite/evidence/G19-3D2.md` | `c6f9e5b`（合并 `8def3c3`，主控复测见本条提交） |
| G00B-1D | 2026-12-06 | Embedded SenseVoice + Silero 原生会话 Finish 计时，真实模型 smoke 和缺 Silero 时明确跳过 | `voxkite/evidence/G00B-1D.md` | `1596598`（合并 `48466d8`） |
| G19-3D | 2026-12-06 | Linux 用户级 systemd 样例经 Debian 12 OrbStack 验证，非 root 真 Worker、双探针 HTTP 200、私有状态目录和停止回收（mock-only） | `voxkite/evidence/G19-3D.md` | `936f462`（合并 `1af9333`，主控验收见本条提交） |
| G00B-1E | 2026-12-06 | Embedded 会话按段汇总真实 native Decode 耗时，排除预热并报告 rtf_session，Intel Mac 两次 smoke 与确定性累加测试通过 | `voxkite/evidence/G00B-1E.md` | `b740ee7`（合并 `331001e`，主控复验见本条提交） |
| G12-5D | 2026-12-06 | models load/unload 复用管理员凭据提交操作并输出 202 operation ID，验证拒绝重定向、取消及可信 TLS 路径前缀（mock-only） | `voxkite/evidence/G12-5D.md` | `bac1bdc`（合并 `9a1db0d`，主控补丁见本条提交） |
| G00B-1F | 2026-12-06 | 进程资源采样按轮汇总 RSS、各进程独立计算 CPU%，确定性覆盖多进程且本机 ps 单进程冒烟通过 | `voxkite/evidence/G00B-1F.md` | `4b852f6`（合并 `dbeabe8`，主控修正与复验见本条提交） |
| G00B-1G | 2026-12-06 | 真实 SenseVoice 单段冷／热首结果 benchmark，进程冷启动和空缓存 SKIP 复验通过 | `voxkite/evidence/G00B-1G.md` | `2941eb0`（合并 `bd824fe`，主控修正与复验见本条提交） |
| G00B-1H | 2026-12-06 | 真实 SenseVoice 与 Silero VAD 预热驻留后的 Embedded 空闲 RSS／CPU 采集，可用性与空缓存 SKIP 已复验 | `voxkite/evidence/G00B-1H.md` | `40a7d26`（合并 `280d9c6`，主控复验见本条提交） |
| G18-3A | 2026-12-06 | Web AudioWorklet 的 16 kHz PCM16LE 分帧、短尾刷新、取消和背压通过 Node 五项模拟测试（mock-only） | `voxkite/evidence/G18-3A.md` | `23c2c0f`（合并 `78cbb3f`，主控复验见本条提交） |
| G18-3B | 2026-12-06 | 浏览器同源票据与 WebSocket 会话握手，Node 模拟验证 UUID、断连、超时和取消（mock-only） | `voxkite/evidence/G18-3B.md` | `d78c4cd`（合并 `f15b1c6`，主控修正与复验见本条提交） |
| G18-3C | 2026-12-07 | 浏览器 PCM 会话控制，Node 模拟验证短尾、Finish、取消、背压及终态原文（mock-only） | `voxkite/evidence/G18-3C.md` | `4f9a7d6`（合并 `1113871`，主控修正与复验见本条提交） |
| G00B-1I | 2026-12-07 | 基准样本最近秩 P50/P95 汇总，覆盖非有限值、输入不变和排名溢出（mock-only） | `voxkite/evidence/G00B-1I.md` | `0c03957`（合并 `6c5803d`，主控修正与复验见本条提交） |
| G18-3D | 2026-12-07 | 16 kHz 单声道麦克风音频图，Node 模拟验证静音、取消及资源回收（mock-only） | `voxkite/evidence/G18-3D.md` | `c0a30dc`（合并 `5bb4e5c`，主控修正与复验见本条提交） |
| G15-2A | 2026-12-07 | 单路预览版本状态，覆盖默认关闭、片段替换、结束、取消及版本溢出（mock-only） | `voxkite/evidence/G15-2A.md` | `2dd9188`（合并 `54cabfa`，主控修正与复验见本条提交） |
| G00B-1J | 2026-12-07 | 按指标名和冷暖状态确定性汇总分位数，覆盖无效样本无部分结果（mock-only） | `voxkite/evidence/G00B-1J.md` | `f9a36c5`（合并 `d21ad54`，主控补测与复验见本条提交） |
| G18-3E | 2026-12-07 | 单次浏览器录音串联麦克风、握手和会话，验证短尾、原文与资源回收（mock-only） | `voxkite/evidence/G18-3E.md` | `060f9f6`（合并 `f2665de`，主控修正与复验见本条提交） |
| G00B-1K | 2026-12-07 | 真实预热 Embedded 会话逐次采集 Finish 延时与 RTF 分位，三次冒烟及空缓存 SKIP 通过 | `voxkite/evidence/G00B-1K.md` | `56bf6ea`（合并 `4171fc7`，主控复验见本条提交） |
| G18-3F | 2026-12-07 | Web 示例页，Node 模拟验证凭据、录音操作、迟到会话、页面退出及原文渲染（mock-only） | `voxkite/evidence/G18-3F.md` | `a118408`（合并 `ac2ac47`，主控修正与复验见本条提交） |
| G18-3G | 2026-12-07 | 显式开启回环 Web 示例同源托管，验证 Host、资源白名单、MIME 与 HTTP/HTTPS（mock-only） | `voxkite/evidence/G18-3G.md` | `31ff540`（合并 `5ba8c66`，主控复验见本条提交） |
| G00B-1L | 2026-12-07 | 单次基准运行 JSON 输出，保留元数据、原始样本和分组摘要，验证无效输入及写入错误（mock-only） | `voxkite/evidence/G00B-1L.md` | `71dca2b`（合并 `b85283c`，主控复验见本条提交） |
| G18-3H | 2026-12-07 | 真实 Chrome 合成录音冒烟，独立核对 mock 校验和、服务端终态与页面原文（mock-only） | `voxkite/evidence/G18-3H.md` | `70f89cd`（合并 `b23d91b`，主控复验补齐原文核对） |
| G00B-1M | 2026-12-07 | 真实 warm Embedded 会话可选 JSON 输出，复核六条样本、分位数、平台与模型元数据 | `voxkite/evidence/G00B-1M.md` | `11dd472`（合并 `9d385e8`，主控复验见本条提交） |
| G00B-1N | 2026-12-07 | 真实 SenseVoice 预热后逐次采集单段 Decode 延时与 RTF，JSON 分位数与原始样本重算一致 | `voxkite/evidence/G00B-1N.md` | `c51ba01`（合并 `5444ca2`，主控复验见本条提交） |
| G15-3A | 2026-12-07 | 重任务积压音频量与最老有效排队年龄快照，覆盖取消、超时及累加上界（mock-only） | `voxkite/evidence/G15-3A.md` | `eb401a6`（合并 `122e9e4`） |
| G00B-1O | 2026-12-07 | 真实 SenseVoice 冷热首结果逐次采集，重算 JSON 分位数并复验原基准 | `voxkite/evidence/G00B-1O.md` | `73f6ada`（合并 `50fc69a`，主控修正热模型加载时机） |
| G15-3B | 2026-12-07 | 调度器实例共享的 Decode RTF 平滑值，验证实例隔离、非法输入与并发（mock-only） | `voxkite/evidence/G15-3B.md` | `2d029e8`（合并 `7ddea90`） |
| G15-3C | 2026-12-07 | 资源压力超过水位时立即升档，完成段仍负责 RTF 和恢复（mock-only） | `voxkite/evidence/G15-3C.md` | `4a86200`（合并 `e2c7444`） |
| G00B-1P | 2026-12-07 | 真实模型三次 Embedded 推理会话的定时 RSS 与 CPU 采集，复核 JSON 和两种跳过路径 | `voxkite/evidence/G00B-1P.md` | `b3fa7fe`（合并 `05af545`） |
| G15-3D | 2026-12-07 | pipeline 将成功且未取消的同步 Decode 计时写入共享 RTF 平滑值（mock-only） | `voxkite/evidence/G15-3D.md` | `daf8e4c`（合并 `4a33a8b`，主控补齐测试资源关闭） |
| G00B-1Q | 2026-12-07 | 真实 Embedded 空闲采集的独立文本和 JSON 入口，复跑原 benchmark 与跳过路径 | `voxkite/evidence/G00B-1Q.md` | `b891238`（合并 `811b8a0`） |
| G15-3E | 2026-12-07 | 会话侧无分配读取全局音频预算利用率，覆盖跨会话和并发预留（mock-only） | `voxkite/evidence/G15-3E.md` | `09f2ff2`（合并 `ff1cc57`） |
| G15-3F | 2026-12-07 | Pipeline 显式注入的自适应状态机接收资源压力与成功 Decode 观测（mock-only） | `voxkite/evidence/G15-3F.md` | `3abaf50`（合并 `be9eca2`） |
| G00B-1 | 2026-12-07 | 串行执行五个真实模型采集入口并汇集 JSON，复核分位数及空缓存无部分输出 | `voxkite/evidence/G00B-1.md` | `07b3e75`（合并 `c3aaa40`，主控补齐非有限数字校验） |
| G15-3G | 2026-12-07 | 显式启用自适应时过载整块拒绝、恢复后按原样重试、已准入音频可排空（mock-only） | `voxkite/evidence/G15-3G.md` | `6d7c01a`（合并 `6241796`，主控复核逐样本 PCM） |
| G00B-2A | 2026-12-07 | Intel Mac 固定 7152 ms 素材单线程基线子集，复算 12 组、逐值核对 126 行及本地报告散列 | `voxkite/evidence/G00B-2A.md` | `75509c8`（合并 `b95c624`） |
| G15-3H | 2026-12-07 | Custom Segmenter 单帧跨多段时完成所有必要强制切分，复核 PCM 和尾段（mock-only） | `voxkite/evidence/G15-3H.md` | `4fac5bb`（合并 `4252b4a`） |
| G00B-2B | 2026-12-07 | 同进程真实 UDS 与 stdio OS pipe 的固定 PCM 帧往返微基准，复跑两个子基准和 race | `voxkite/evidence/G00B-2B.md` | `3494263`（合并 `2657c7b`，transport-only） |
| G15-3I | 2026-12-07 | 显式自适应的 custom 切片按已准入整块固定状态，核对样本边界和 native 权威（mock-only） | `voxkite/evidence/G15-3I.md` | `d354e96`（合并 `9745d9e`，主控修复段长短于静音窗口的配置） |
| G00B-2C | 2026-12-07 | UDS 与 stdio 真实子进程往返微基准，核对异常退出和 Wait | `voxkite/evidence/G00B-2C.md` | `62dfb7b`（合并 `8568a7d`，主控复用 echo 循环，transport-only） |
| G15-3J | 2026-12-07 | 自适应三态切换指标与固定原因标签，复验 Prometheus 和并发转换（mock-only） | `voxkite/evidence/G15-3J.md` | `87d8ad1`（合并 `629d085`，主控补充 Prometheus 文本断言） |
| G00B-2D | 2026-12-07 | 独立五秒 warm Decode 入口，真实模型复验 1/2/4 线程和旧入口 | `voxkite/evidence/G00B-2D.md` | `5ae1be5`（合并 `6a7e40d`） |
| G15-3K | 2026-12-07 | Pipeline 记录自适应真实状态切换，复验过载拒绝和恢复（mock-only） | `voxkite/evidence/G15-3K.md` | `27e6fc3`（合并 `f0bcc46`，主控加强失败 Decode 回归） |
| G00B-2E | 2026-12-07 | Intel Mac 固定五秒英文 warm Decode，三档各 21 次，核对低负载单线程 RTF | `voxkite/evidence/G00B-2E.md` | `49bbe15`（合并 `19a9f66`，主控独立核对 JSON 和 CSV） |
| G15-2B | 2026-12-07 | Session partial 修订、默认关闭和拥塞丢弃，复验 final 原文及终态顺序（mock-only） | `voxkite/evidence/G15-2B.md` | `d7877ab`（合并 `3615501`，主控加强 final 与终态断言） |
| G12-5E | 2026-12-07 | Store 持有同版本锁完成活动检查与删除，复验锁竞争和取消 | `voxkite/evidence/G12-5E.md` | `a637bb2`（合并 `2da97a3`，主控补齐活动回调内取消） |
| G15-2C | 2026-12-07 | 自定义分段器读取有界预览前缀，复验强制切片与自适应门控（mock-only） | `voxkite/evidence/G15-2C.md` | `9cf9a60`（合并 `83d3685`） |
| G12-5F | 2026-12-07 | Store 共享版本锁与导入、删除互斥，Darwin 实际 flock 验收 | `voxkite/evidence/G12-5F.md` | `d6144f8`（合并 `cdf49d8`，主控补测 caller deadline） |
| G15-2D | 2026-12-07 | 空闲 heavy 任务忙时可重试拒绝，常规任务仍可排队执行，mock-only | `voxkite/evidence/G15-2D.md` | `eb334f2`（合并 `3865463`，主控补测普通任务队列执行） |
| G12-5G | 2026-12-07 | 模型保护跨加载、驻留和关闭，复验取消与迟到关停，mock-only | `voxkite/evidence/G12-5G.md` | `7a818fb`（合并 `0282060`，主控修正取消和卸载等待） |
| G15-2E | 2026-12-07 | 一秒预览解码与独立预算，复验排队取消和迟到结果丢弃，mock-only | `voxkite/evidence/G15-2E.md` | `26d7fe2`（合并 `a997398`，主控补齐取消回归） |
| G12-5H | 2026-12-07 | Embedded 缓存模型锁内复验并持锁至关闭，macOS 和 Ubuntu 实际 flock，mock-only | `voxkite/evidence/G12-5H.md` | `b92b6a9`（合并 `94f7c41`，主控加固测试清理） |
| G15-2F | 2026-12-07 | 自定义分段接入 raw partial，复验取消、关停及跳过预览后的 Finish，mock-only | `voxkite/evidence/G15-2F.md` | `eac0cd6`（合并 `2b5013f`，主控补齐会话 Finish 验收） |
| G12-5 | 2026-12-07 | 本地 models remove，真实 CLI 跨进程持锁时拒绝，释放后删除，mock-only | `voxkite/evidence/G12-5.md` | `6ae8ac7`（合并 `e4e5006`，主控跨进程验收） |
| G15-2G | 2026-12-07 | Embedded 自定义分段显式开启预览，复验 native 拒绝与资源清理，mock-only | `voxkite/evidence/G15-2G.md` | `51b35a4`（合并 `b454650`，主控补齐 final 边界和关闭断言） |
| G11-1A | 2026-12-07 | PCM16 有界回调缓冲，复验零分配、并发环绕与溢出，mock-only | `voxkite/evidence/G11-1A.md` | `2e74661`（合并 `7d979c4`，主控补齐并发环绕） |
| G15-2 | 2026-12-07 | Intel Mac 用真实 SenseVoice INT8、Silero v4 验证自定义分段的一秒 raw partial、对应 final 与预览开关的结果一致性 | `voxkite/evidence/G15-2.md` | 4c19255（合并 8dec089；主控补强断言后 native 两轮和 make check 通过） |
| G11-1B | 2026-12-07 | 有界 PCM 流支持阻塞读取、正常停止排空、设备丢失和溢出唤醒以及单次读取取消 | `voxkite/evidence/G11-1B.md` | 244e95d（合并 0cce602；主控同步等待路径后 30 轮 race 和 make check 通过） |
| G15-3L | 2026-12-07 | 同一锁内读取重任务积压、队列年龄和空闲状态，覆盖零时长和取消未退场任务 | `voxkite/evidence/G15-3L.md` | f2e9684（合并 b93fc70；主控定向 race、pipeline 回归及 make check 通过） |
| G11-1C | 2026-12-07 | 单次采集封装同步回调、停止排空、设备丢失及并发停止一次释放 | `voxkite/evidence/G11-1C.md` | 41db1ec（合并 736713f；主控补强等待回归，25 轮 race 与 make check 通过） |
| G15-3M | 2026-12-07 | 过载排空并满足水位后只降至 DEGRADED，保留已完成段恢复并记录 idle_recovery | `voxkite/evidence/G15-3M.md` | 6eb7c14（合并 39b286f；主控 30 轮定向 race、pipeline 回归和 make check 通过） |
| G11-1D | 2026-12-07 | malgo 设备枚举、默认及指定设备 PCM16 采集、停止排空和无 CGO stub | `voxkite/evidence/G11-1D.md` | 0ccf8fa（合并 2c1f2f9；主控 Null 12 轮 race、OrbStack Linux stub 三轮、Windows 交叉编译及 make check 通过） |
| G15-3N | 2026-12-07 | Pipeline 音频准入接入排空恢复，验证整帧重试、样本与偏移及唯一恢复日志 | `voxkite/evidence/G15-3N.md` | 66f65dc（合并 ff40879；主控 25 轮定向 race 和 make check 通过，mock-only） |
| G11-1E | 2026-12-07 | 麦克风音频泵验证连续 PCM16 偏移、停止排空、取消及终止错误传播 | `voxkite/evidence/G11-1E.md` | 18ae792（合并 3f03ddb；主控修复并通过 25 轮定向 race 与 make check，mock-only） |
| G11-1F | 2026-12-07 | listen CLI 接入设备枚举与选择、正常结束排空、取消和文本/JSON 输出 | `voxkite/evidence/G11-1F.md` | 5a760ee（合并 d07ecaa；主控修复并通过 25 轮定向 race、PTY 和 make check；录音与推理仍待 G11-1） |
| G15-3O | 2026-12-07 | 根预算零分配读取全局利用率，会话沿用同一读数；覆盖预留、释放和并发 | `voxkite/evidence/G15-3O.md` | `0cb58bc`（合并 `0f5a609`，主控定向测试和 `make check` 通过） |
| G11-1G | 2026-12-07 | Intel Mac 录音与文件转写的真机验收指南，通过 native 构建、设备枚举及命令核对 | `voxkite/evidence/G11-1G.md` | `4c20c5c`（合并 `a105013`，主控修正临时文件与 zsh 退出码；`make check` 通过） |
| G11-1 | 2026-12-07 | Intel Mac 真机验证离线中英文 WAV、物理麦克风分段、尾段、取消与再次打开 | `voxkite/evidence/P1.md` | `a105013`（CLI 现场验收基线，真实 SenseVoice 与 Silero） |
| G15-3P | 2026-12-07 | Embedded 共享自适应状态，模型加载前执行会话准入并复用排空恢复 | `voxkite/evidence/G15-3P.md` | `04ab331`（合并 `6e2908c`，25 轮定向 race、全仓检查及 native WAV 回归通过） |
| G00B-2F | 2026-12-07 | Intel Mac 上 UDS 与 stdio 子进程 PCM 帧往返各 10 轮，复算分位和回读原始数据（transport-only） | `voxkite/evidence/G00B-2F.md` | `32910f2`（合并 `9b79d6b`，主控复制并校验本地原始数据，`make check` 通过） |
| G15-3Q | 2026-12-07 | Embedded 准入与 Feed 共用自适应指标和切换日志，验证重复启动及关闭配置（mock-only） | `voxkite/evidence/G15-3Q.md` | `28e248a`（合并 `ece28da`，主控补齐测试清理，25 轮定向 race 和 `make check` 通过） |
| G23-1A | 2026-12-07 | Kokoro 103 个语音的顺序与本地 ONNX 一致，纯 Go stub 返回 UNSUPPORTED（mock-only） | `voxkite/evidence/G23-1A.md` | `e9b33df`（合并 `07fe7ad`，纯 Go、race、native 标签能力测试及 `make check` 通过） |
| G15-3R | 2026-12-07 | Serve Embedded 接入自适应 stderr 日志和管理员指标（mock-only） | `voxkite/evidence/G15-3R.md` | `47639f8`（合并 `7380c34`，定向验证和 `make check` 通过） |
| G23-1B | 2026-12-07 | Intel macOS 上加载真实 Kokoro 模型，验证 24 kHz、103 个语音及并发关闭 | `voxkite/evidence/G23-1B.md` | `7ceb343`（合并 `7f7941d`，主控补逗号路径校验，native race 和 `make check` 通过） |
| G15-3S | 2026-12-07 | Embedded 回环验证 REST/WS 过载拒绝及恢复，主控修复已关闭会话的登记累积（mock-only） | `voxkite/evidence/G15-3S.md` | `aa379af`（合并 `7b0c857`，主控加三次取消回归，25 轮定向 race 与 `make check` 通过） |
| G23-1C | 2026-12-07 | 读取 Kokoro 发音及 token 表，锁定模型词典验证中英查找和未知 token 拒绝 | `voxkite/evidence/G23-1C.md` | `d750b3f`（合并 `8e02f52`，主控补非法 ID 检查，真实词典三轮 race 与 `make check` 通过） |
| G00B-2G | 2026-12-07 | 会话基准按累计样本截止时间投递，覆盖短尾、迟到和取消（mock-only） | `voxkite/evidence/G00B-2G.md` | `c6a7cb6`（合并 `5c10f6d`，主控补测试，十轮 race、native 标签定向测试和 `make check` 通过） |

| G23-1D | 2026-12-07 | Kokoro 中英文本转成经词表验证的发音 token，生词和取消返回零 token | `voxkite/evidence/G23-1D.md` | `784dfae`（合并 `be7ce77`，真实词典与 `make check` 通过） |

| G00B-2H | 2026-12-07 | 30／60 秒 Embedded 实时节奏采集，真实模型冒烟通过，复核素材 PCM 校验 | `voxkite/evidence/G00B-2H.md` | `5457a12`（合并 `dafa915`，主控补校验，native 复跑和 `make check` 通过） |

| G23-1E | 2026-12-07 | Kokoro 用真实中英模型生成 24 kHz PCM16，语速对照、分帧与 EOF 验收通过 | `voxkite/evidence/G23-1E.md` | `40f5375`（合并 `9065048`，主控补取消检查，native race 和 `make check` 通过） |
| G23-1F | 2026-12-07 | Embedded 合成共用 heavy 槽，保持运行中模型租约，关停回收输出流（mock-only） | `voxkite/evidence/G23-1F.md` | `446ffd4`，主分支合并 `75cf6aa` |
| G25-1A | 2026-12-07 | Zipformer 私有 native recognizer、独立增量流和释放顺序（mock-only） | `voxkite/evidence/G25-1A.md` | `26acc75`，主分支合并 `31829b1` |
| G23-1 | 2026-12-07 | 真实 Kokoro 经 Embedded SDK 合成中英文 PCM16，通过租约、卸载与关停验收 | `voxkite/evidence/G23-1.md` | `2186299` |
| G24-1A | 2026-12-07 | 完成长文本中英文分段、边界保护及字节上限校验 | `voxkite/evidence/G24-1A.md` | `8deee37` |
| G24-1 | 2026-12-07 | 长文本按分段顺序惰性合成（单 provider 流、StartSample 连续、可配置段间静音），provider 字节/token 上限由调用方注入并超限重切；fake provider 验证 | `voxkite/evidence/G24-1.md` | `99765a5`（合并 `f58b3c5`；裁决见 ADR 0001-AH） |
| G25-1B | 2026-12-08 | 把在线 transducer 句柄接成 pkg/asr 的 ASRProvider/ASRModel/ASRStream 与可选 PartialStream，含路径解析、endpoint 闭合与 reset、Finish 幂等；主控补 !native 桩。fake native 验证，真实 Zipformer 仍 BLOCKED | `voxkite/evidence/G25-1B.md` | `4824fea`（合并 `7def722`；裁决见 ADR 0001-AJ） |
| G24-2 | 2026-12-08 | 新增 REST `POST /v1/audio/speech`：经分段合成缓冲成完整 WAV（长度字段回填）后一次写出，输出格式由 runtime 能力推导；主控修正响应缓冲的 O(n²) 增长。fake runtime 验证，未接 TTS provider | `voxkite/evidence/G24-2.md` | `45a0d67`（合并 `b5816ec`；裁决见 ADR 0001-AK） |
| G14-5 | 2026-12-08 | 修复缺模型时 `NewSession` 返回带类型 nil：worker 显式返回 nil 接口，embedded 的 `acquire*` 拒绝未加载（MODEL_NOT_FOUND）与带类型 nil（MODEL_NOT_READY）的模型；假 provider 验证 | `voxkite/evidence/G14-5.md` | `c30ba05`（合并 `57825ae`；裁决见 ADR 0001-AM） |
| G24-3A | 2026-12-08 | 为 `kokoro-int8-multi-lang-v1_1` 新增 catalog 条目（377 文件清单 + 归档 URL/大小/sha256 + 许可与能力），`CatalogResolver` 可解析 | `voxkite/evidence/G24-3A.md` | `c501fb6`（合并 `4063031`；裁决见 ADR 0001-AO） |
| G25-1 | 2026-12-08 | 新增 online pipeline（raw 模式）：`NewOnline` 工厂与基于 `asr.ASRStream`/`asr.PartialStream` 的 `session.Engine`，顺序定稿、partial 不替换 final、Finish 排空、取消丢弃、预算记账；非 raw 模式在工厂期返回 UNSUPPORTED（mock-only，真实在线模型未验证） | `voxkite/evidence/G25-1.md` | `c182f82`（合并 `634963b`；Close 竞态修正 `d5d5684`；裁决见 ADR 0001-AQ） |
| G24-3B | 2026-12-08 | TTS provider 接入 CLI 组合根、新增 `voxkite speak`、`/v1/audio/speech` 遵守 `tts.enabled`；真实 Kokoro 手工验收通过 | `voxkite/evidence/G24-3B.md` | `2cf3e2b`（合并 `0a34dbe`；裁决见 ADR 0001-AS） |
| G25-2 | 2026-12-08 | online pipeline 支持非 raw 模式（fast/smart/rewrite 的文本处理、Corrected 与 Warnings）、`StreamingTrue` 走增量管线与独立 online 模型管理器、WS 冻结 streaming 选择子；真实在线模型未验证 | `voxkite/evidence/G25-2.md` | `e2c4c3e`（合并 `d84d01a`；裁决见 ADR 0001-AT） |
| G24-3C | 2026-12-08 | `voxkite speak` 改走 `pipeline.SynthesizeChunked`，遵守 `tts.max_input_bytes` / `tts.max_chunk_bytes` / `tts.gap_ms`；真实 Kokoro 下 CLI 与 REST 的块序与 7200 样本间隙一致 | `voxkite/evidence/G24-3C.md` | `b32e52f`（合并 `f74863f`；裁决见 ADR 0001-AU） |
| G15-3 | 2026-12-08 | 自适应过载接到产品面：REST 429 带 `Retry-After`（取自适应 `min_dwell`，仅 BACKPRESSURE 且自适应开启）、WS 终态错误后发 close 帧（1000，慢消费者 1011）；真实 SenseVoice 负载下 NORMAL→DEGRADED→OVERLOADED→恢复全链路实测；worker 模式缺子进程状态日志与验收证据（见 ADR 0001-AW） | `voxkite/evidence/G15-3.md` | `fd1e3f1`（合并 `3782bea`；裁决见 ADR 0001-AW） |
| G00B-2 | 2026-12-08 | Intel Mac 基线：5s warm `rtf_decode` P95 0.0997（<0.8）、ASR+VAD 峰值 RSS 339.4 MiB、finish_to_completed P95 526 ms、cold_first_result P50 2451 ms、30/60s 会话 0 silent drop；`provider_copy_factor`=1.0（leaks/heap，5/5）；空闲 CPU P50 5.54%（净约 4.3%）未达 3% 门槛，采集口径待修正（G00B-2J） | `voxkite/evidence/G00B-2.md` | `b9c2c81`（合并 `cf7b057`；裁决见 ADR 0001-AV） |
| G27-1 | 2026-12-08 | 发布文档、SBOM、checksum、平台矩阵；零 Go 改动；平台矩阵只写已验证项；修正 launchd/systemd README 两处缺口（`catalog.json` 放置、用户级 `%S` 展开） | `voxkite/evidence/G27-1.md` | `ae7efd4`（合并 `827c66e`；裁决见 ADR 0001-AX） |
| G20-0 | 2026-12-08 | 预取三个 Qwen GGUF 并校验 SHA-256；按方案 C 获取官方 llama.cpp b13051 预编译 Runtime 并实测（架构/依赖/版本/模型加载/HTTP API/Thinking 禁用/冷启动 2.17 s/RSS 883 MiB） | `voxkite/evidence/G20-0.md` | 主控直做（裁决见 ADR 0001-AY） |
| G15-4 | 2026-12-08 | worker 子进程用自己的脱敏 logger 记录自适应状态迁移（只含 from/to/reason，不含转写文本）；worker 模式真实模型验收：REST 429 + `Retry-After: 5`、WS 错误帧 + close 1000、恢复后真实识别；父进程 `/metrics` 无 `voxkite_adaptive_state`（IPC 契约变更，未做）；主控订正 G15-3 evidence 的错误结论 | `voxkite/evidence/G15-4.md` | `131d426`（合并 `bc2fe30`；裁决见 ADR 0001-AZ） |
| G28-1 | 2026-12-08 | 真实语音回归套件（离线识别、会话 Finish、WS 事件顺序、取消释放、60 s 长会话）与 fixture manifest；仓库内零音频字节，fixture 经 `VOXKITE_REGRESSION_FIXTURES` 定位并逐个校验 SHA-256；许可一律记 `unknown`（本机无条款正文） | `voxkite/evidence/G28-1.md` | `f750781`（合并 `02aada9`；裁决见 ADR 0001-BA） |
| G20-3 | 2026-12-09 | 三模型 Benchmark（16 样本 / 8 维度 × t2/t4）：质量 Qwen3-Q4 0.438 > Qwen2.5-0.5B 0.375 > Qwen3-Q8 0.312；Q8_0 更慢更大更差故排除；t4 提速且输出逐字节不变故初始 threads 改 4；96 次请求 Thinking 全部实际禁用；主控独立复跑 96 个样本输出与判定逐字一致 | `voxkite/evidence/G20-3.md` | `6e52b6b`（合并 `55e92f7`；裁决见 ADR 0001-BB） |
| G20-1 | 2026-12-09 | `internal/llmruntime`：pin b13051 资产清单、大小+SHA-256 双校验、原子安装（保留目录结构与相对符号链接）、`RUNTIME.json` + `current` 指针、managed supervisor（loopback + 强制 API key + CORS 限制、懒加载、空闲卸载、锁内仲裁、只终止自己的进程）；主控删除死选项 `LazyLoad` | `voxkite/evidence/G20-1.md` | `024c66e` + `3fc1524`（合并 `4775312`；裁决见 ADR 0001-BC） |
| G20-2 | 2026-12-09 | catalog 新增三个 `task=llm` 条目（Qwen3-0.6B Q4_K_M / Qwen2.5-0.5B Q4_K_M / Qwen3-0.6B Q8_0），真实 size+sha256+不可变下载地址+source_commit；随条目数变化的断言同步更新；主控独立复核三个 GGUF 摘要一致并注入错误摘要验证测试有效 | `voxkite/evidence/G20-2.md` | `2e186e5`（合并 `29bad2c`；裁决见 ADR 0001-BD） |
| G20 | 2026-12-09 | 本地小模型选型裁决：默认 `qwen3-0.6b-q4-k-m`、低内存备选 `qwen2.5-0.5b-instruct-q4-k-m`、排除 `qwen3-0.6b-q8_0`、threads=4；smart 不得默认开启且必须做确定性输出校验并回退 raw | `voxkite/evidence/G20.md` | 主控直做（裁决见 ADR 0001-BD） |
| G28-2 | 2026-12-09 | 兼容矩阵维护流程落地 + 全量 evidence 索引：矩阵自检（状态取值/已验证行必须带 evidence 与日期/被引用路径必须存在/无孤儿 evidence）；旧三值收敛为三值且方向只收紧；主控修正责任人条款并补 G20-1/G20-2/G20 三行，自检重新通过 | `voxkite/evidence/G28-2.md` | `9553a7e`（合并 `f9e66bd`；裁决见 ADR 0001-BF） |
| G21-1 | 2026-12-09 | `providers/llamacpp` rewriter（managed/external）+ `internal/transcript/cleanup.go` 确定性输出校验 + **`Processor` 失败回退由 fast 改为 raw**（落地冻结契约）+ 四个配置键；主控独立复跑 native（真实模型正常纠错、改数字被拒并回退 raw、超长拒绝、无残留进程）并注入两处缺陷验证测试有效 | `voxkite/evidence/G21-1.md` | `d98bfe8` + `2ef6960`（合并 `f875664`；裁决见 ADR 0001-BG） |
| G21-3 | 2026-12-09 | managed API key 改用环境变量 `LLAMA_API_KEY`（命令行不再出现 key，`Args()` 移除 `--api-key`，环境保留继承并只追加一次）+ `Default()` 的 `text.cleanup.endpoint` 置空（默认 managed）+ `configs/eco.yaml` 补齐四个 cleanup 键；主控独立复核 401/200 与 native 复跑、注入两处缺陷验证测试有效，并修正 `threads=4` / `ctx_size=2048` 对齐 G20 裁决 | `voxkite/evidence/G21-3.md` | `85a41fd`（合并 `5f86a9b`；见 ADR 0001-BH） |
| G21-4 | 2026-12-09 | rewrite 模式 style（闭合集 concise/formal/casual，provider 私有映射表、原始 style 绝不拼入 system prompt）与 MaxOutput（runes，取与 provider 硬上限较小者，超限拒绝不截断）在 `providers/llamacpp` 与 `internal/transcript` 落地；主控独立复跑 native（三种风格、未知 style 零请求、超限回退 raw、Thinking 断言、无残留）并注入三处缺陷验证测试有效 | `voxkite/evidence/G21-4.md` | `0a7cb8b`（合并 `a4c373c`；见 ADR 0001-BJ） |
| G21-5 | 2026-12-09 | 服务端 `POST /v1/text/rewrite` 端点（传输层严格性照抄 normalize、校验顺序 mode→purpose→style 且全在 processor 之前、assessment 422 零调用、未知 style 400 零 LLM 请求、rewriter 失败 200 + 回退 raw、未启用 503）+ `cmd/voxkite` 装配与 rewriter 关闭；主控独立复跑 native 并注入两处缺陷验证测试有效 | `voxkite/evidence/G21-5.md` | `dce474c`（合并 `aa85568`；见 ADR 0001-BK） |
| G21-2 | 2026-12-09 | smart/rewrite 的整次 `Processor.Process` 纳入 `LaneHeavy`（优先级 = decode − 1、`IdleOnly=false`、排队等待 2 s 只约束排队；同步提交 + lane 外异步等待以避免单 heavy slot 自死锁）；提交被拒/排队超时/ctx 取消一律回退 raw + warning 且 ASR 不失败；raw/fast/assessment 零提交；任务完成后 `HeavyRunning == 0`；空闲期后 Runtime 已卸载。首轮因 `-race` 抖动与缺终态互斥回归被退回原子线程修正，修正版主控复验通过（`-race` 10/10、注入三处缺陷均抓到 FAIL、独立复跑 native 一致） | `voxkite/evidence/G21-2.md` | `fc0291f` → `93aec0d` → `08ad750`（合并 `0abc967`；见 ADR 0001-BL） |
| G20-6 | 2026-12-09 | `llmruntime.ReadManifest` 兼容旧 / 手工清单：数字 `build`（`13051` → `"13051"`）与相对 `install_dir`（按清单目录解析为绝对路径）；`Build` 对外类型、字段集合与写出格式不变，其余字段仍严格解码。主控独立复跑 native（真实安装→读回→supervisor→真实 chat，68 PASS / 0 FAIL）、注入三处缺陷均抓到 FAIL，并确认本机缓存清单未被修改 | `voxkite/evidence/G20-6.md` | `ff212d0`（合并 `959d7a6`；见 ADR 0001-BM） |
| G22-1 | 2026-12-09 | `providers/openai` 与 `providers/agent` 两个 `rewrite.Rewriter`（默认不联网、SSRF 防护、密钥脱敏、no tool execution、无重试无 fallback、style/MaxOutput 对齐 G21-4，未接线）；主控独立复跑 native（80 PASS / 0 FAIL、无残留）并注入五处缺陷——前四处抓到 FAIL，第五处（内容守卫）暴露覆盖缺口并由主控补 4 个子用例后复验可证伪；云端真实服务仍 `unknown` | `voxkite/evidence/G22-1.md` | `18eef66` + `4d7990f`（合并 `814cd7a`；见 ADR 0001-BN） |
| G22-2 | 2026-12-09 | 远程 cleanup 通路接线（`provider ∈ {llamacpp,openai,agent}`、`allow_local_endpoint` / `allowed_hosts` / `allowed_ports` 新增键、密钥只读环境变量、无自动 fallback）与 P4 显式授权门（公网目的必须 `allow_cloud`，否则 `FORBIDDEN` 且零请求；只开本地授权时端点必须可证明为本地目的，否则不构造 provider → 503）；allowlist IPv6 口径统一。首轮因 P4 门缺口（公网探针 `calls=1`）与接线层开关无测试钉住被退回同一子线程修正（未重派），修正轮主控复验通过（探针 `FORBIDDEN` + `calls=0`、独立复跑 native、注入五处均抓到 FAIL）；云端与真实用户 Agent 端点仍 `unknown` | `voxkite/evidence/G22-2.md` | `9c19b3e` → `ff47e8a`（合并 `2cc6709`；见 ADR 0001-BO） |
| G28-3 | 2026-12-09 | 同一素材两条路径转写不一致的根因调查：根因为送入模型的音频窗口不同（回归路径整段 `[0,89472)` → 「开饭…」；产品路径 VAD 切出 `[9984,89088)` → 「开放…」），两者都是各自配置下的正确输出、不是缺陷；模型字节 / ITN / 语言 / 导入路径 / 文本后处理均已排除；未改任何产品代码。主控独立复跑真实模型 9 PASS / 0 FAIL / 0 SKIP 且数据逐字一致；上游 ITN 开时整段解码差一个同音字记为 `unknown` | `voxkite/evidence/G28-3.md` | `4dfd0fc`（合并 `d3782f7`；见 ADR 0001-BP） |
| G20-4 | 2026-12-09 | 回填 `darwin/arm64`、`linux/amd64`、`linux/arm64`、`windows/amd64` 四个平台 runtime 资产的官方 size + SHA-256（唯一来源 `gh release view b13051 --json assets` 的 `size`/`digest`，主控独立复核 5/5 逐条一致）；新增 `Asset.Observed` 门使未在真实机器安装并跑通 `/health` 的平台继续拒绝安装（理由与「摘要缺失」可区分）；新增 `extractZip` 与按后缀分派的 `extractAsset`，tar 分支零改动。主控注入五处缺陷验证测试有效，并判定 zip 越界守卫的单处冗余为纵深防御（两处同时去掉即 FAIL）；四个平台仍为「未验证 / 拒绝安装」 | `voxkite/evidence/G20-4.md` | `e828378`（合并 `c586dae`；见 ADR 0001-BQ） |
| G20-5 | 2026-12-09 | 统一 catalog 许可取值口径：冻结 `allowed` / `restricted` / `unknown` 三值规则，逐条目逐字段读许可正文复核 6 个条目 12 个字段，把 `sensevoice-int8`、`silero-vad`、`kokoro-int8-multi-lang-v1_1` 的 `redistribution` 由 `allowed` 改为 `restricted`（FunASR §2.2 署名与模型名、MIT 版权与许可声明、Apache-2.0 §4 随附条件），其余 9 个字段未动；`sensevoice-int8.commercial_use` 因 §2.1 与 §3 自相矛盾保持 `unknown`。主控独立核对 MIT / Apache-2.0 / FunASR 正文并注入三处缺陷验证测试有效；同步 `docs/upstream-lock.md` 三处措辞。技术面解读，非法律意见 | `voxkite/evidence/G20-5.md` | `f67b233`（合并 `a017199`；见 ADR 0001-BR） |
| G26-1 | 2026-12-09 | transcribe.cpp / GGUF 路线可行性评估，**结论暂缓（defer）、不纳入发布路径、不新增 adapter 任务**：canonical 上游 `handy-computer/transcribe.cpp@fcdf11ce…`（0.6.0，MIT）的 0.x C ABI 声明可能在次版本间破坏（实测结构体 16 → 32 字节）；同语料同线程 8-bit 对 8-bit 下解码耗时约为 sherpa INT8 的 1.65–2.04×，1 线程 RTF ≈ 0.157 高于已冻结基线 P95 0.0998；SenseVoice GGUF 为第三方转换产物（非官方发布）；`--stream-chunk-ms` 直接 exit 1，无能力增量。主控独立核对上游头文件 / MIT LICENSE / HF NOTICE 与 FunASR 1.1 LICENSE / sherpa 官方参考文本，本机 GGUF 大小与 SHA-256 一致，独立复跑 tcbench 结论不变；验收中主控修正 harness 三处缺陷（子匹配未判空致 panic、`scanner.Err()` 被丢弃、出错后未排空管道致死锁）并注入验证。准确率无可比 WER/CER、sherpa 跨进程冷启动与 RSS 同口径对比均 `unknown`；维护者授权仅下载 Q8_0 一个 GGUF 到仓库之外 | `voxkite/evidence/G26-1.md` | `2884e3b` + 主控修正 `42875c3`（合并 `89bcccc`；见 ADR 0001-BS） |
| G15-5 | 2026-12-09 | worker 子进程的自适应迁移日志在父进程默认可见：supervisor 在 worker 退出时把 `adaptive state changed` 提升为 Info（只带 `from` / `to` / `reason`），其余行仍以一条 Debug 记录中继；解析基于子进程实际写出的 slog 文本格式，缺键 / 重复键 / 空值 / 截断行 / 非记录行一律不提升、不用整行原文兜底；父进程把默认 Info logger 交给 supervisor；IPC 协议零改动，中继仍是退出时一次性。主控注入四处均抓到 FAIL，探测发现「重复键不提升」无测试钉住并补 3 个子用例（复验可证伪）。**真实 worker 子进程端到端可见性未跑（native 未跑），矩阵记为未验证**；运行期不流式 | `voxkite/evidence/G15-5.md` | `e70463e` + 主控补测试 `f6bfe14`（合并 `948d8dd`；见 ADR 0001-BT） |
| G18-3 | 2026-12-10 | Web 示例真实麦克风与 native 识别验收：真实 Google Chrome 158（有界面）+ 内置麦克风 + `sherpa` / `silero`（`--runtime embedded`，`-tags native`）跑通握手、Finish、取消与离开页面清理；Finish 会话 491 帧 / 314,112 字节，`transcript.final`、`session.completed.raw_text` 与页面显示逐字一致；取消会话收到 `session.canceled`，轨道 `ended`、AudioContext `closed`、WebSocket 关闭；离开页面改用导航离开复测（Playwright `page.close()` 不触发 `pagehide`，该次不构成证据），确认卸载时发出 `session.cancel`；两次冷启动握手 2885 / 3073 ms，均在 demo 的 5000 ms 预算内。**主控直接执行（未派发 Agent）**。权限口径：Chrome 命令行无 fake-ui / fake-device 标志，站点权限在自动化 Chrome 中自行由 `prompt` 变为 `granted`，未观察到人工点击；空气耦合使转写与源文本不逐字一致，不给准确率结论；首轮一次卡死在 `Connecting…`（服务端无 ticket POST，当时 Chrome 选中连续性 iPhone 麦克风），未复现、未定位。worker 模式、WS 增量路径、TCC 拒绝路径、10 分钟长会话未验证 | `voxkite/evidence/G18-3.md` | 8257380（见 ADR 0001-BU） |
| G15-6 | 2026-12-10 | worker 模式父进程 /metrics 暴露 voxkite_adaptive_state：父进程用冻结的 runtime.metrics 控制命令拉取（worker 不推送），应答校验 generation，失败 / 超时 / 错误应答 / 解码失败一律省略且 /metrics 仍 200，拉取与端点各 1 s 上界，无新增 label，镜像写入独立 registry；翻转 cmd/voxkite-worker 的 native 断言。主控独立复跑 worktree gofmt / vet / test / -race、合并后根 make check（76 ok）、make native-test（真实模型）与 cmd/voxkite-worker native 包，并注入两处均抓到 FAIL。范围偏差：新增同包文件 3 个（ADR 0001-BX）；worker 无状态机场景仅单元测试，worker 模式回归整体仍未验证 | `voxkite/evidence/G15-6.md` | c45468b（快进合并；见 ADR 0001-BX） |
| G00B-2J | 2026-12-10 | 空闲 CPU 采集口径修正与长窗口复测：新增无 fork 的 `getrusage(RUSAGE_SELF)` 采集路径与 7 × 30 s 长窗口测量（逐窗口断言模型驻留；模型空闲超时只在 benchmark 侧固定为 1 h，产品默认 180 s 未改）；本机真实 sensevoice-int8 + silero-vad 下原始 p50 0.167 %、p95 0.183 %、净值 p95 0.157 %，主控独立复跑 p50 0.163 %、p95 0.180 %；同进程旧 `ps` 口径 p50 5.93–6.18 %，相差 5.77–6.01 个百分点，故 **G00B-2 的「空闲 CPU 5.54 % 未达标」结论回退**，3 % 门槛数值未改、新口径达标。主控独立复跑 gofmt / vet / test / -race、合并后根 make check（76 ok）、原始 JSON 逐值复算、注入 4 处（其中 2 处由主控补回归测试钉住）并独立复跑长窗口采集（PASS 535.57 s）。未验证：重复实验、TTS / LLM 驻留组合、跨进程采集；模型空闲超时 180 s 与长窗口基准的冲突待维护者裁决 | `voxkite/evidence/G00B-2J.md` | 983e668（合并 0ce8299；主控补测试 02a9a9c；见 ADR 0001-BZ） |
| G07-1A | 2026-12-10 | 模型空闲超时出厂默认值 180 s → 30 min：`Default()` 与随附 `configs/eco.yaml` 同步修改（`TestDefaultMatchesEcoYAML` 要求两者逐字段相等），新测试 `TestDefaultModelIdleTimeout` 用 `time.Duration` 精确钉住两处均为 30 min；配置键、yaml tag、校验规则（> 0）与其它默认值未改，基准里显式的 1 h 固定值未改。主控独立复跑 gofmt / vet / test / -race，注入两处（代码默认回退 180 s、eco.yaml 回退 180 s）均抓到 FAIL，合并后根 make check（76 ok、0 FAIL）。与冻结设计稿的偏差：`Voxkite-design/configs/eco.yaml` 与 `Voxkite-design/docs/SCHEDULER.md` 仍写 180 s（ADR 0001-CA）；`benchmarks/session_resources_native_test.go` 第 142–148 行注释已过时；未跑 native 与端到端驻留复测 | `voxkite/evidence/G07-1A.md` | 564647e（合并 e474004；见 ADR 0001-CA） |
| G28-4 | 2026-12-10 | 真实语音回归套件 native 整套复跑 **16 PASS / 0 FAIL / 0 SKIP**（真实 SenseVoice INT8 + Silero v4 + 6 个真实 fixture，fixture 目录在仓库之外）；全量 native 面 `go test -tags native ./...` 40 个包中 38 个 `ok`，`cmd/voxkite-worker` 与 `internal/pipeline` 各 1 个用例在并行负载下超时 FAIL、单独复跑均 PASS（2.21 s / 20.91 s），故**全量并行 native 跑不得作为验收门**，未做串行全量复跑；副作用：`experiments/llm` 覆写仓库内已跟踪的 `results/` 13 个文件，已备份到 `/tmp` 并还原、未提交。**主控直接执行，未派发 Agent，未改产品代码** | `voxkite/evidence/G28-4.md` | 25c2ee6 + 补充 e260ab2（见 ADR 0001-CC） |
| G20-7 | 2026-12-10 | `experiments/llm` 的 live benchmark 改为双开关 opt-in：`VOXKITE_LLM_BENCH=1` 才运行（否则 SKIP 并写明跳过的测试不算 native 验收）、未设 `VOXKITE_LLM_RESULTS_DIR` 时输出写入仓库之外的新建临时目录（落在仓库内则报错拒绝）；门与目录解析抽成无 native 标签的纯函数并有纯 Go 单测钉住；`cmd/llmbench --out`、`RunBenchmark` 签名与 `results/**` 入库基线不变。主控独立复跑 gofmt / vet / vet-native / test / `-race`、不设 opt-in 必 SKIP 且工作树干净、独立注入两处均抓到 FAIL，并**补做显式 opt-in 真实跑批**（`--- PASS: TestBenchmarkMatrix (300.61s)`、跑前跑后工作树均干净、`summary.json` SHA-256 不变、临时目录已清理、无残留进程）；合并后根 `make check` exit 0（76 ok）。覆盖缺口：无测试钉住 native 文件里 `OutDir` 的接线；显式指向仓库内 `results/` 的重新入库流程未跑 | `voxkite/evidence/G20-7.md` | eced1c6（合并 ede3ad7；见 ADR 0001-CD） |
| G00B-2K | 2026-12-10 | 长会话采集 harness 参数化到 30–600 s（纯十进制、闭区间 30–600；`longSessionFrames` 区间化且 30 s / 60 s 输出逐字节不变；非首个样本 finish 超时 = 秒数 + 2 min；产品代码零改动）。主控独立复跑、独立重算四个 SHA-256 与钉入常量一致、独立注入三处均抓到 FAIL，第四处注入暴露「调用点无测试钉住」的覆盖缺口；**主控实测 600 s paced 长会话** `--- PASS (603.76s)`、`ok 604.641s`、exit 0、`audio_ms` 600000、`rtf_session` 0.0621（1 样本）、跑前跑后工作树干净；合并 `9203aa2` 后根 `make check` exit 0（76 ok）。矩阵「10 分钟长会话」项保持未验证（单样本仅为采集冒烟、harness 不校验帧准入与分段数）；首次尝试因后台 30 分钟时限被杀（原因未证实）；`benchmarks/README.md` 第 35 行已过时未改 | `voxkite/evidence/G00B-2K.md` | e21aa88（合并 9203aa2；见 ADR 0001-CE） |
| G00B-2L | 2026-12-10 | 长会话基准核对成功准入与完整素材块分段。主控实测单线程 Embedded 串行三轮 600 s，每轮 6,000 帧、9,600,000 样本、60 条 final 覆盖 60 块，进程采样峰值 345.0 MiB。make check 通过 | `voxkite/evidence/G00B-2L.md` | c563bf44（合并 08366b9，验收修正 a04327f） |
| G00B-2I | 2026-12-10 | SenseVoice 真实模型的 2 秒、5 秒波形缓冲峰值与释放路径已核对；含尾部样本的峰值分别为输入的 2.0100、2.0040 倍。make check 通过 | `voxkite/evidence/G00B-2I.md` | 6984042（合并 64c61d9，主控复核见本条提交） |
| S00 | 2026-12-11 | 复核 v3.1 首批根因、当前基线和执行契约 | `voxkite/evidence/S00.md` | 0aad906 |
| S01-01 | 2026-12-11 | Feed queued/claimed 取消及缓冲权属，主控回归与 make check 通过 | `voxkite/evidence/S01-01.md` | 3c46444（合并 d1bcc54，验收修正 2c9dd7c） |
| S04-01 | 2026-12-11 | Worker 交接后持续心跳与代际回收，mock-only | `voxkite/evidence/S04-01.md` | 3945a34（合并 0d5a73a，验收修正 c3bbe3e） |
| S07-01 | 2026-12-11 | 归档前缀与辅助文件排除，经合成归档和整仓验收 | `voxkite/evidence/S07-01.md` | a4a2251（合并 0f414af） |
| S04-02A | 2026-12-11 | IPC 出站帧数、字节预算和独立心跳容量，mock-only | `voxkite/evidence/S04-02A.md` | 0387072（合并 d69ea88） |
| S02-01 | 2026-12-11 | 同步效果无自投递及已准入失败终态，mock-only | `voxkite/evidence/S02-01.md` | 94efc68（合并 bb29a2e） |
| S07-02 | 2026-12-11 | Store 校验、单文件句柄与持续取消，经仓库验收 | `voxkite/evidence/S07-02.md` | 8ce1a4b（合并 c75370b） |
| E00 | 2026-12-11 | 真实 Qwen 生成和 Embedding 的本机运行时验证 | `voxkite/evidence/E00.md` | 82b7b70 |
| S04-02B | 2026-12-11 | Worker 请求身份去冲突、代际验证和晚到终态，mock-only | `voxkite/evidence/S04-02B.md` | 985a459（合并 047e4a9，验收修正 e1b388f） |
| E01 | 2026-12-11 | 冻结 Embedding SPI、向量空间身份及兼容协议 | `voxkite/evidence/E01.md` | e71c2be |
| S02-02 | 2026-12-11 | 有界异步结果槽、终态唤醒及音频租约安全释放，mock-only | [S02-02](voxkite/evidence/S02-02.md) | `3c41c87` |
| S07-03 | 2026-12-11 | 默认 catalog 两份真实归档导入、校验、加载、推理和 Kokoro 官方下载，SenseVoice 官方下载由 S07-03-R 跟踪 | [S07-03](voxkite/evidence/S07-03.md) | `5396eed` |
| S07-03-R | 2026-12-11 | SenseVoice 默认 catalog 官方 HTTPS 下载至空 store 并通过 CLI 校验 | [S07-03-R](voxkite/evidence/S07-03-R.md) | `8857b68` |
| S03-01 | 2026-12-11 | opening 和活动会话名额及实际租约清退，mock-only | [S03-01](voxkite/evidence/S03-01.md) | `a974051` |
| S04-02C | 2026-12-11 | Worker 入站 PCM 字节额度、无缓冲 reader 交接和退出清退，mock-only | [S04-02C](voxkite/evidence/S04-02C.md) | `34e9f0f` |
| S03-02 | 2026-12-11 | 会话墙钟与空闲期限，mock-only | [S03-02](voxkite/evidence/S03-02.md) | `4310851` |
| S07-04 | 2026-12-11 | Silero 官方 ONNX 和许可下载、校验及原生转写 | [S07-04](voxkite/evidence/S07-04.md) | `a5fc304` |
| S01-02A | 2026-12-11 | Worker 逐帧准入、确认丢失后的会话释放及旧握手兼容，mock-only | [S01-02A](voxkite/evidence/S01-02A.md) | `f8e614c` |
| S05-01 | 2026-12-11 | Serve 模式覆盖优先级、Worker 默认 stdio 与未接入传输拒绝，mock-only | [S05-01](voxkite/evidence/S05-01.md) | `1d08e30` |
| E06 | 2026-12-11 | Embedding Core 输入与输出校验、批次原子性和向量空间身份，mock-only | [E06](voxkite/evidence/E06.md) | `f815f40` |
| S04-03A | 2026-12-11 | Worker 控制帧写入截止和当前代际回收，mock-only | [S04-03A](voxkite/evidence/S04-03A.md) | `1955157` |
| S06-01 | 2026-12-11 | Embedded Serve/CLI Smart 改写接入、Raw/assessment 隔离和关闭回滚，mock-only | [S06-01](voxkite/evidence/S06-01.md) | `3200293` |
| S09-01 | 2026-12-11 | llama-server 启动期限、单一 Wait、有界终止和清退期间的进程所有权，mock-only | [S09-01](voxkite/evidence/S09-01.md) | `2b8070e` |
| S04-03 | 2026-12-11 | Worker 重任务硬截止与代际回收，真实 stdio 子进程和模拟解码器 | [S04-03](voxkite/evidence/S04-03.md) | `b3ab944` |
| E03A | 2026-12-11 | 共用 llama-server supervisor 支持固定生成和 Qwen 向量实例参数，mock-only | [E03A](voxkite/evidence/E03A.md) | `d7062d0` |
| S05-02 | 2026-12-11 | Worker 能力与显式 mock 选择，混合 provider 保留模型共享锁，mock-only | [S05-02](voxkite/evidence/S05-02.md) | `b1eee74` |
| S04-N1 | 2026-12-11 | macOS amd64 真实 SenseVoice/Silero 的 Worker 背压和恢复通过，Windows native 待平台验证 | [S04-N1](voxkite/evidence/S04-N1.md) | `ba49f42`（`20eba54` 集成及 `main` 验收） |
| S08-01A | 2026-12-11 | Serve 限制 64 个连接并设置 header 和空闲期限，TLS 和升级连接共用计数 | [S08-01A](voxkite/evidence/S08-01A.md) | `e11061c`（`7a751fb` 集成及 `main` 验收） |
| S01-02B | 2026-12-11 | WebSocket opt-in 逐帧准入与旧客户端兼容，mock 和回环验收通过 | [S01-02B](voxkite/evidence/S01-02B.md) | `aa0e608`、`2d6c856` |
| S06-02A | 2026-12-11 | 提取共享改写构造和授权策略，CLI 离线验收通过 | [S06-02A](voxkite/evidence/S06-02A.md) | `abb9cc2`（`417e0fc` 集成，`2d6c856` 验收） |
| S08-02A | 2026-12-11 | HTTP 指标镜像单一在途、截止时间和请求取消，通过全仓验收 | [S08-02A](voxkite/evidence/S08-02A.md) | `7cdf2d7`（`2863f82` 集成及 `main` 验收） |
| S06-02B | 2026-12-11 | Embedded 独立改写复用 heavy 调度，取消不提前释放槽位，mock 验收 | [S06-02B](voxkite/evidence/S06-02B.md) | `65ed5c4`（`0588e9d` 集成及 `main` 验收） |
| S08-02 | 2026-12-11 | Worker 指标快照按连接和代际缓存 1 秒，mock 断线和重启验证通过 | [S08-02](voxkite/evidence/S08-02.md) | `aa5733d`（`55e6918` 集成及 `main` 验收） |
| S11-01 | 2026-12-11 | 等采样率重采样与其他速率共用 Flush/Reset 契约，分块回归与全仓检查通过 | [S11-01](voxkite/evidence/S11-01.md) | `9f0b3c9`（`6b43bb6` 集成及 `main` 验收） |
| S06-02C | 2026-12-11 | Worker host 独立改写 IPC 协商、代际校验和定向取消通过 mock 与全仓验收 | [S06-02C](voxkite/evidence/S06-02C.md) | `7f1cc61`（`58fc0a5` 集成及 `main` 验收） |
| S09-02A | 2026-12-11 | 离线 ASR 软截止与真实调用返回后的租约结算通过 mock 与全仓验收 | [S09-02A](voxkite/evidence/S09-02A.md) | `04472ec`（`be859c7` 集成及 `main` 验收） |
| S06-02D | 2026-12-11 | Worker 改写客户端与有界取消通过 mock 和竞态验收，覆盖旧握手、原文保护与退役代际 | [S06-02D](voxkite/evidence/S06-02D.md) | `23f873d`、`8a5db1b` |
| S09-02B | 2026-12-11 | 在线 ASR stream 在任务实际退出后关闭，清退前保留模型和会话名额，mock 与全仓检查通过 | [S09-02B](voxkite/evidence/S09-02B.md) | `7ba8339`、`1fc2c42` |
| E03-01 | 2026-12-11 | 固定 b13051 的托管启动验证凭据和模型身份，两种真实模式与全仓检查通过 | [E03-01](voxkite/evidence/E03-01.md) | `ed66849`、`b21bb4f` |
| S09-02C | 2026-12-11 | 在线 ASR 单任务软截止与迟到结果抑制通过 mock 和全仓验收 | [S09-02C](voxkite/evidence/S09-02C.md) | `be412bd`（`22083f5` 集成及 `main` 验收） |
| E03-02 | 2026-12-11 | 自动端口冲突只在前一进程退出后有界重试，保留共用期限和错误链，全仓检查通过 | [E03-02](voxkite/evidence/E03-02.md) | `887ce98`、`f38b643` |
| S09-02D | 2026-12-11 | Embedded TTS 合成取消及时返回并正确清退迟到 stream，mock 与全仓检查通过 | [S09-02D](voxkite/evidence/S09-02D.md) | `9700942`（`18ddf11` 集成及 `main` 验收） |
| S09-02E | 2026-12-11 | Embedded TTS 活动读取结束后才关闭流并释放租约，模拟回归和全仓检查通过 | [S09-02E](voxkite/evidence/S09-02E.md) | `7929bf1`、`57a9253`（集成验收） |
| E03-03 | 2026-12-11 | Darwin amd64 托管进程组在回收前完成清退，真实后代夹具、b13051 两种模式和全仓检查通过 | [E03-03](voxkite/evidence/E03-03.md) | `1eabfbf`（主控工作树修正及集成验收） |
| S09-02 | 2026-12-11 | Finish 的软取消不打断 actor 接管的 VAD 排空，阻塞回归、真实 Silero/Worker/Kokoro 和全仓检查通过 | [S09-02](voxkite/evidence/S09-02.md) | `0814815`（`450963f` 集成） |
| E11A | 2026-12-11 | 合成样本验证离线检索、向量范数及文本错误率；补齐极小向量 cosine 回归并通过全仓检查 | [E11A](voxkite/evidence/E11A.md) | `744ef5b`、`99b8d33`（集成验收） |
| S10-01A | 2026-12-11 | 拒绝同 ID 的不同驻留或加载规格，隔离配置快照；Embedded 契约断言与全仓检查通过 | [S10-01A](voxkite/evidence/S10-01A.md) | `6d32df4`、`81c2c29` |
| E11B | 2026-12-11 | 合成开发集与保留集通过离线 SHA-256、许可字段和 qrels 校验；全仓检查通过 | [E11B](voxkite/evidence/E11B.md) | `fdd85f7` |
| E11C | 2026-12-11 | 合成数据验证离线多语言 BM25 关键词基线、确定性与 qrels 评分，全仓检查通过 | [E11C](voxkite/evidence/E11C.md) | `8dfcbfa` |
| S10-01B | 2026-12-11 | 模拟测试验证 Manager 可按复合身份隔离租约、汇总状态并清退各变体，全仓检查通过 | [S10-01B](voxkite/evidence/S10-01B.md) | `1c0c6eb`、`88940cf` |
| E11D | 2026-12-11 | 合成数据验证分区独立、领域和语言宏平均及严格缺件失败，全仓检查通过 | [E11D](voxkite/evidence/E11D.md) | `7fd6f45` |
| S10-01 | 2026-12-11 | Embedded 接入统一驻留身份，保留模型别名和 provider 参数；全仓与真实合成、Worker 回归通过 | [S10-01](voxkite/evidence/S10-01.md) | `86b7832`、`7fbdb71` |
| E02A | 2026-12-11 | 两份 Qwen 实验制品的本地大小与摘要匹配固定 LFS 元数据，证据锁与全仓检查通过 | [E02A](voxkite/evidence/E02A.md) | `01c132d` |
| S10-02A | 2026-12-11 | 驻留、工作区和 KV 逻辑配额通过并发、溢出、关闭后归还与全仓检查 | [S10-02A](voxkite/evidence/S10-02A.md) | `98ffac3` |
| E02B | 2026-12-11 | Catalog 识别 Embedding task，登记两份受限 Qwen 制品并验证默认及宽松策略均拒绝准入，全仓检查通过 | [E02B](voxkite/evidence/E02B.md) | `90f67c0` |
| S10-02B | 2026-12-11 | Embedded 可选驻留额度覆盖单次计费、超限、锁与租约清退；主控补关闭回归并通过全仓检查 | [S10-02B](voxkite/evidence/S10-02B.md) | `c90bcb4`、`08db3a1` |
| S10-02C | 2026-12-11 | Manager 按驻留身份清退最久未使用的空闲模型，定向竞态和全仓检查通过 | [S10-02C](voxkite/evidence/S10-02C.md) | `3e4fd47` |
| S14-03A | 2026-12-11 | Parakeet V3 官方归档实测摘要与发布资产一致，记录文件布局和许可缺证；全仓检查通过 | [S14-03A](voxkite/evidence/S14-03A.md) | `98a280d` |
| S10-02D | 2026-12-11 | Embedded 配额不足时有界清退空闲模型并重试，保护活动模型；定向竞态和全仓检查通过 | [S10-02D](voxkite/evidence/S10-02D.md) | `3e61872` |
| S14-03B | 2026-12-11 | Parakeet 受限条目通过实物本地归档导入、校验与排除 WAV 检查，全仓检查通过 | [S14-03B](voxkite/evidence/S14-03B.md) | `4add553` |
| S10-02E | 2026-12-11 | Embedded TTS 可选工作区预算覆盖合成准入和流清退，定向竞态与全仓检查通过 | [S10-02E](voxkite/evidence/S10-02E.md) | `80fe602` |
| S14-01 | 2026-12-11 | Sherpa 支持精确 ID 的可选能力查询与家族分派，真实 SenseVoice 与全仓检查通过 | [S14-01](voxkite/evidence/S14-01.md) | `976e15a`、`8f5c3f0` |
| S10-02F | 2026-12-11 | Embedded 离线 ASR 可选工作区预算通过准入、软取消后保留租约与全仓检查 | [S10-02F](voxkite/evidence/S10-02F.md) | `a1d85ab` |
| S10-02G | 2026-12-11 | Embedded 在线 ASR 工作区预算通过准入、流关闭归还和 partial 能力回归，全仓检查通过 | [S10-02G](voxkite/evidence/S10-02G.md) | `b6fce16` |
| S14-02 | 2026-12-11 | Parakeet 本地实验通过真实英文转写、warmup 与清退；补显式 ITN 回归，全仓检查通过 | [S14-02](voxkite/evidence/S14-02.md) | `4e4a9fb`、`8129437` |
| S10-02H | 2026-12-11 | macOS amd64 的真实离线 ASR/TTS 共存、工作区预算归还及 RSS 测量通过，全仓检查通过 | [S10-02H](voxkite/evidence/S10-02H.md) | `02d9f58` |
| S12-02A1 | 2026-12-11 | Worker 原生日志完整丢弃超长行，保留合法行脱敏并通过竞态与全仓检查 | [S12-02A1](voxkite/evidence/S12-02A1.md) | `96a4ba5` |
| S10-03A | 2026-12-11 | Session 最终段累计文本超限时整段拒绝，定向竞态和全仓检查通过 | [S10-03A](voxkite/evidence/S10-03A.md) | `6364be4` |
| S12-02A2 | 2026-12-11 | 监督器 stderr 按完整行脱敏并限制行长及总输出，Worker 子进程竞态与全仓检查通过 | [S12-02A2](voxkite/evidence/S12-02A2.md) | `cbb55ef` |
| S10-03B | 2026-12-11 | 离线、在线及自定义预览的 ASR 结果缓存前限额通过定向竞态和全仓检查 | [S10-03B](voxkite/evidence/S10-03B.md) | `a1a8fb5`、`8b3f06c` |
| S10-03C | 2026-12-11 | 会话后处理超限回退原文；模拟与全仓检查通过 | `voxkite/evidence/S10-03C.md` | b742bb6 |
| S12-02A3 | 2026-12-11 | 父进程日志仅转发受限 adaptive 字段；真实子进程与全仓检查通过 | `voxkite/evidence/S12-02A3.md` | 24e6423、15daf54 |
| S10-03D | 2026-12-11 | 完成转写逻辑载荷上限与唯一失败终态；全仓检查通过 | `voxkite/evidence/S10-03D.md` | 8500181 |
| S12-02A4 | 2026-12-11 | 合成 stderr 负载下真实子进程 IPC 与清退；全仓检查通过 | `voxkite/evidence/S12-02A4.md` | 9374781、ff73fc0 |
| S12-02A5 | 2026-12-11 | Worker 原生日志仅记录计数；全仓检查及 Darwin 真实模型 Worker 回归通过 | `voxkite/evidence/S12-02A5.md` | c780f6c |
| S10-03E | 2026-12-11 | Session 结果槽支持字节预留与幂等归还；全仓检查通过 | `voxkite/evidence/S10-03E.md` | a0c50e0 |
| S12-02A6 | 2026-12-11 | 代际清退诊断异步且积压有界；全仓检查通过 | `voxkite/evidence/S12-02A6.md` | 14a269d |
| S10-03F | 2026-12-11 | ASR 和改写任务接入结果预留；真实 Session 低限额回归和全仓检查通过 | `voxkite/evidence/S10-03F.md` | 1994a15、44eb2b1 |
| S12-02A7 | 2026-12-11 | Worker 父子进程共用路径脱敏；合法诊断免受用户名子串误改 | `voxkite/evidence/S12-02A7.md` | 68cdd6b |
| S10-03G | 2026-12-11 | Session 直接入队结果按逻辑载荷计费；全仓检查通过 | `voxkite/evidence/S10-03G.md` | 3e96d77 |
| S10-03 | 2026-12-11 | 结果批次及累计文本预算完成；全仓检查与 Darwin 真实 Worker 回归通过 | `voxkite/evidence/S10-03.md` | 3e96d77 |
| S12-02B1 | 2026-12-11 | 非法完成结果的 WebSocket 测试明确交接；全仓检查通过 | `voxkite/evidence/S12-02B1.md` | af377c2、a986f11 |
| S12-02B2 | 2026-12-11 | 心跳假时钟等待帧写完再推进；全仓检查通过 | `voxkite/evidence/S12-02B2.md` | ad1f689 |
| S12-02B3 | 2026-12-11 | Native idle benchmark 默认隔离输出；定向测试和全仓检查通过 | `voxkite/evidence/S12-02B3.md` | e246699 |
| S12-02B4 | 2026-12-11 | 真实 Worker 并发测试新增分阶段启动诊断；历史超时未复现 | `voxkite/evidence/S12-02B4.md` | d7aca3c |
| S12-02B5 | 2026-12-11 | UDS 夹具有界交接和清退；定向 race 30 次及全仓检查通过 | `voxkite/evidence/S12-02B5.md` | 5c07c1a、3087b46 |
| S12-02B | 2026-12-11 | 五项测试稳定性和产物隔离工作通过验收；历史超时未复现 | `voxkite/evidence/S12-02B.md` | 3087b46 |
| S12-01A | 2026-12-11 | Windows 文件锁实现与双进程夹具已合入；amd64/arm64 交叉编译通过，实跑待验收 | `voxkite/evidence/S12-01A.md` | 5f66d67、8e1f223 |
| S10-02I | 2026-12-11 | Darwin 当前 RSS 与历史峰值实测通过，含真实 ASR/TTS；全仓检查通过 | `voxkite/evidence/S10-02I.md` | b14a05a |
| S12-02A8 | 2026-12-11 | Worker 实时输出有界结构化状态，阻塞 logger 下重启和清退通过 | `voxkite/evidence/S12-02A8.md` | 9c63efa |
| S12-02A | 2026-12-11 | Worker 日志限额、脱敏和非阻塞控制面验收通过 | `voxkite/evidence/S12-02A.md` | 9c63efa |
| E07A | 2026-12-11 | Qwen 回环 HTTP 适配器和 mock 协议验收通过，真实 token 与批次留 E07B | `voxkite/evidence/E07A.md` | 8014ed6、ca56963 |
| E07B | 2026-12-11 | 固定 b13051 与真实 Qwen Q8 的 token usage 和 1024 维批次顺序通过，含全仓检查 | `voxkite/evidence/E07B.md` | 1ce2378 |
| E04A | 2026-12-11 | llama.cpp 拒绝无效改写结果，旧 Qwen3 真模型、竞态及全仓检查通过 | `voxkite/evidence/E04A.md` | 3b8a12d |
| E04B | 2026-12-11 | 固定 b13051 实测 Qwen3、Qwen3.5、Qwen3 串行托管改写与清退；全仓检查通过 | `voxkite/evidence/E04B.md` | b9a7202 |
| E05A | 2026-12-11 | HTTP(S) URL 保真及保护字段告警脱敏，原文回退与全仓检查通过 | `voxkite/evidence/E05A.md` | 329f94d、0664e8b |
| E07C | 2026-12-11 | 真实 Qwen Q8 的三种 Core profile、用量、空间标识、归一化、顺序及清退通过全仓复验 | `voxkite/evidence/E07C.md` | f8d9411、09d289f |
| E05B | 2026-12-11 | ISO 数字日期改写防串换、原文回退与告警隐私通过定向和全仓检查 | `voxkite/evidence/E05B.md` | 764283c |
| E08-01A | 2026-12-11 | Embedded 注入式 embedding 复用 heavy lane，有界快照及取消、关闭通过竞态与全仓复验 | `voxkite/evidence/E08-01A.md` | 15c5e48、9c93d6b |
| E05C | 2026-12-11 | 具名占位符的整值、大小写和重复数量受保护，原文回退及全仓检查通过 | `voxkite/evidence/E05C.md` | 99fa51b |
| E09-01A | 2026-12-11 | 原生 embedding HTTP handler 支持单条和批量输入、鉴权限额、固定错误；全仓检查通过 | `voxkite/evidence/E09-01A.md` | daa67a9、5cb3a68 |
| E09-01B | 2026-12-11 | 原生 embedding 路由显式注入启用，复用既有安全中间件；全仓检查通过 | `voxkite/evidence/E09-01B.md` | 747338d |
| E08-01B | 2026-12-11 | Embedding 工作区复用 ResidentBudget，运行中取消保留额度至退出；全仓检查通过 | `voxkite/evidence/E08-01B.md` | 000391d |
| E09-02A | 2026-12-11 | Go SDK 支持原生 embedding 请求、完整响应校验和取消；全仓检查通过 | `voxkite/evidence/E09-02A.md` | 2d4fc9f |
| E08-01C | 2026-12-11 | Qwen Q8 受管 provider 通过本机真实加载、编码及清退，整仓检查通过 | `voxkite/evidence/E08-01C.md` | aebd2e7 |
| E09-02B | 2026-12-11 | Remote Runtime 原生 embedding 复用启动关闭、取消和 typed 错误；全仓检查通过 | `voxkite/evidence/E09-02B.md` | f45873b |
| E08-01D | 2026-12-11 | Embedding provider 复用 Embedded ModelManager 和身份租约；全仓检查通过 | `voxkite/evidence/E08-01D.md` | 7b8d179 |
| E09-03A | 2026-12-11 | 远程 embed CLI 支持单条和批量、JSON、取消和脱敏错误；全仓检查通过 | `voxkite/evidence/E09-03A.md` | 36f5de4、56eea9f、b0bfcd4 |
| E08-01E | 2026-12-11 | 受管加载 opt-in 取消等待实际清退并拒绝交付租约；mock 和全仓检查通过 | `voxkite/evidence/E08-01E.md` | e44cd81 |
| E10A | 2026-12-11 | 本机 b13051/Q8 经 Go SDK、HTTP 和共享调度通过三种 profile、鉴权及直接子进程清退；全仓检查通过 | `voxkite/evidence/E10A.md` | b2d0a9c |
| E08-01F | 2026-12-11 | Embedded Embedding 共用重任务槽与受管模型租约；mock 和全仓检查通过 | `voxkite/evidence/E08-01F.md` | 9aaf4d5 |
| E10B | 2026-12-11 | 20 条合成工具描述的 Go 内存检索示例；跨空间拒绝、纯 Go 构建和全仓检查通过 | `voxkite/evidence/E10B.md` | b75683f |
| E08-01G | 2026-12-11 | 本机 Q8 验证受管模型按需加载、复用、卸载重载和关闭清退；全仓检查通过 | `voxkite/evidence/E08-01G.md` | 23efd2b |
| E10C | 2026-12-11 | 真实 Q8 验证 Go 检索示例的鉴权、排序输出与进程清退；全仓检查通过 | `voxkite/evidence/E10C.md` | b7c8f8d |
| S10-02J | 2026-12-11 | ASR/TTS 共用预算争用回归通过，公开转写保留超限错误且额度归还后可重试 | `voxkite/evidence/S10-02J.md` | 8a36915 |
| S10-02K | 2026-12-11 | Darwin amd64 真实 ASR/TTS 低额度拒绝、释放后重试及清退验证通过 | `voxkite/evidence/S10-02K.md` | 425494e |
| S10-02L | 2026-12-11 | 离线 VAD 会话工作区准入及关闭后归还通过模拟与整仓测试 | `voxkite/evidence/S10-02L.md` | ad926ff |
| S10-02M | 2026-12-11 | macOS amd64 真实 Silero 争用、识别、归还与重试通过 | `voxkite/evidence/S10-02M.md` | 4b2523a |
| E03-04 | 2026-12-11 | Linux amd64 合成子进程验证进程组清退；Linux race 和真实模型待验证 | `voxkite/evidence/E03-04.md` | 085c14a |
| S10-02N | 2026-12-11 | macOS amd64 真实离线 VAD 关闭与在途解码资源结算通过 | `voxkite/evidence/S10-02N.md` | f8fb21b、b72ee3c |
| S14-05A | 2026-12-11 | 合成文本分组 WER/CER 与短词错误评分通过 | `voxkite/evidence/S14-05A.md` | 78c2ba7 |
| S14-05B | 2026-12-11 | 离线样本清单和 WAV 摘要校验通过合成验证；Windows 交叉编译通过 | `voxkite/evidence/S14-05B.md` | a15c98a、2a6314d、3e9cd46 |
| E03-05A | 2026-12-11 | Windows Job Object 原语合入，amd64 与 arm64 交叉编译通过，真实 Windows 待验收 | `voxkite/evidence/E03-05A.md` | 7220046 |
| S10-02 | 2026-12-11 | Embedded 可选驻留预算与 Darwin 实测验收通过；产品配置另见 S10-02P | `voxkite/evidence/S10-02.md` | 425494e、ad926ff、4b2523a、b72ee3c |
| S14-04A | 2026-12-11 | 双 ASR 默认选型、活动保护、空闲切换和复用经模拟与全仓检查通过 | `voxkite/evidence/S14-04A.md` | 6cb2ded |
| S14-05C | 2026-12-11 | 真实双模型合成语音离线评分入口与显式不支持语言计数验收通过 | `voxkite/evidence/S14-05C.md` | cb89079、4cd19f9 |
| S10-02P1 | 2026-12-11 | 模型版本估算快照与查找通过模拟及全仓测试 | `voxkite/evidence/S10-02P1.md` | ed1d409 |
| S14-04B | 2026-12-11 | macOS amd64 真实双模型低预算切换和转写通过 | `voxkite/evidence/S14-04B.md` | 8227b22 |
| S14-04 | 2026-12-11 | 显式双模型选择、活动保护、驱逐、切回及资源归还验收通过 | `voxkite/evidence/S14-04.md` | 6cb2ded、8227b22 |
| S10-02P2 | 2026-12-11 | 命令与服务显式驻留配置接线通过目标和全仓测试；真实 Worker 另验收 | `voxkite/evidence/S10-02P2.md` | 1a9f573 |
| S08-01B1 | 2026-12-11 | HTTP 上传期限与未读请求体清理经过真实 loopback 和全仓验收 | `voxkite/evidence/S08-01B1.md` | 139488d、09257f5 |
| S10-02P3 | 2026-12-11 | macOS amd64 真实双 Serve 模式低预算拒绝及足额识别通过 | `voxkite/evidence/S10-02P3.md` | 2553b3e、d1b333b |
| S10-02P | 2026-12-11 | CLI/Serve 显式预算配置及两种 Serve 模式真实接线验收通过 | `voxkite/evidence/S10-02P.md` | ed1d409、1a9f573、2553b3e |
| S08-01B2 | 2026-12-11 | standalone Speech 与 Service 一致限制请求体大小并通过全仓验收 | `voxkite/evidence/S08-01B2.md` | 05c2fb6 |
| S08-01B3 | 2026-12-11 | 转写 handler 与 Service 体积上限、流式裁决和结构化 413 通过目标与全仓检查 | `voxkite/evidence/S08-01B3.md` | ec84d4f、371d3ef |
| E07D | 2026-12-11 | 真 Q8 验证 Core 的测试专用降维和真实 token 准入边界 | `voxkite/evidence/E07D.md` | 27a9dd3 |
| S08-01B4 | 2026-12-11 | 真实慢上传获结构化 408，保留已提交响应与 413 | `voxkite/evidence/S08-01B4.md` | 5b5d98d、a7339da |
| E05D | 2026-12-11 | 改写术语的漏词与替换仍回退，告警隐藏具体值 | `voxkite/evidence/E05D.md` | 9cdcaca |
| S11-03A | 2026-12-11 | Web 麦克风权限等待 15 秒并清退晚到流，Node 测试和全仓检查通过 | `voxkite/evidence/S11-03A.md` | 6beee12 |
| S08-01B5 | 2026-12-11 | Audio REST POST 两路由接入可选上传时限，通过 loopback 与全仓检查 | `voxkite/evidence/S08-01B5.md` | c993331 |
| S11-03B | 2026-12-11 | 44.1/48 kHz 流式抗混叠重采样通过合成信号、分块和 Flush 验收 | `voxkite/evidence/S11-03B.md` | 619f0fb |
| S11-03C | 2026-12-11 | AudioWorklet 接入 44.1/48 kHz 重采样，尾帧、取消与内嵌资产通过检查 | `voxkite/evidence/S11-03C.md` | f3c2381 |
| S08-01B6 | 2026-12-11 | Serve 默认启用 5 分钟 Audio REST 上传读时限，支持覆盖与显式禁用 | `voxkite/evidence/S08-01B6.md` | c9b3f1d |
| S08-01B7 | 2026-12-11 | 真实 TLS HTTP/2 慢上传返回结构化 408，同连接健康流保持可用 | `voxkite/evidence/S08-01B7.md` | 99b0c54 |
| S11-03D | 2026-12-11 | 真实 Chrome 通过双采样率合成音源、尾帧顺序和模拟授权取消清退 | `voxkite/evidence/S11-03D.md` | cb949dd |
| S08-01B8 | 2026-12-11 | 显式响应写出期限原语通过真实慢读取及连接复用验证 | `voxkite/evidence/S08-01B8.md` | b9fe2ba |
| S11-03E | 2026-12-11 | 真实 Chrome 验证模拟授权超时及降采样回退整链 | `voxkite/evidence/S11-03E.md` | 34874cd |
| S08-01B9 | 2026-12-11 | HTTP 响应包装链透传 flush 错误，首次提交沿用状态裁决 | `voxkite/evidence/S08-01B9.md` | 91bb0e2 |
| S11-02A | 2026-12-11 | HTTP WAV 输出默认限时 10 分钟，按 PCM 样本帧累计并计入块间静音 | [S11-02A](voxkite/evidence/S11-02A.md) | `a87b2a0` |
| S08-01B10 | 2026-12-11 | 转写三种成功响应支持可选写入及 flush 时限 | [S08-01B10](voxkite/evidence/S08-01B10.md) | `c00b88e` |
| S08-01B11 | 2026-12-11 | TTS WAV 成功响应支持可选写入及 flush 时限 | [S08-01B11](voxkite/evidence/S08-01B11.md) | `cd14b20` |
| S08-01B12 | 2026-12-11 | Serve 为转写及 TTS 启用可配置的响应写出时限 | [S08-01B12](voxkite/evidence/S08-01B12.md) | `7c06a50` |
| S08-01B13 | 2026-12-11 | 真连接复验转写及 TTS 写超时、关闭及健康连接复用 | [S08-01B13](voxkite/evidence/S08-01B13.md) | `c76fc60` |
| S08-01B14 | 2026-12-11 | TLS HTTP/2 同连接复验转写和 TTS 写超时与健康流隔离 | [S08-01B14](voxkite/evidence/S08-01B14.md) | `fb10ec8` |
| E03-04R | 2026-12-11 | Linux amd64 真实托管进程组 race 验收通过 | [E03-04R](voxkite/evidence/E03-04R.md) | `3d8801a` |
| S11-02B | 2026-12-11 | 真实 Kokoro HTTP 验证 413 时长拒绝、完整 WAV 和模型清退 | [S11-02B](voxkite/evidence/S11-02B.md) | `b9c9092` |
| S11-02C | 2026-12-11 | HTTP/1.1 TCP 断开取消在途 TTS 并回收流（mock-only） | `voxkite/evidence/S11-02C.md` | `e49c792` |
| E03-04P | 2026-12-11 | Linux race 夹具验证真实组信号 EPERM 十次 | `voxkite/evidence/E03-04P.md` | `e8562d9` |
| S04-N1R2 | 2026-12-11 | 增加真实 Worker 过载诊断，间歇超时仍待复现 | `voxkite/evidence/S04-N1R2.md` | `07e96bb` |
| S06-02PA | 2026-12-11 | Darwin 合成夹具复现 owner 硬杀后托管进程存活（mock-only） | `voxkite/evidence/S06-02PA.md` | `a2447d0` |
| S06-02PB | 2026-12-11 | 真实 Worker stdio 夹具复现 Darwin 崩溃清退缺口（mock-only） | `voxkite/evidence/S06-02PB.md` | `f4c752c` |
| S11-02D | 2026-12-11 | HTTP/2 TTS 单流取消与同连接健康流隔离（mock-only） | `voxkite/evidence/S11-02D.md` | `d163910` |
| S04-N1R3 | 2026-12-11 | 受控负载复现间歇全局超时，根因待定位 | `voxkite/evidence/S04-N1R3.md` | `01dbfca` |
| S06-02PC | 2026-12-11 | Darwin 独立 owner 与真实 stdio 合成清退回归（mock-only） | `voxkite/evidence/S06-02PC.md` | `64f038a` |
| S06-02PD | 2026-12-11 | Darwin 私有启动与就绪帧编解码；主仓检查通过 | voxkite/evidence/S06-02PD.md | cdf11c7 |
| S14-06A | 2026-12-11 | 双 ASR 性能聚合逻辑；合成样本和主仓检查通过 | voxkite/evidence/S14-06A.md | ee171fd |
| S04-N1R4 | 2026-12-11 | Worker 负载会话诊断；主仓真实回归通过一次，原间歇故障仍阻塞 | voxkite/evidence/S04-N1R4.md | b894fcd |
| S06-02PE | 2026-12-11 | Darwin 私有 owner 入口；真实继承管道及合成清退、主仓检查通过 | voxkite/evidence/S06-02PE.md | 4125ef2 |
| S14-06B | 2026-12-11 | 双 ASR 本机原生资源采集与主仓检查通过 | voxkite/evidence/S14-06B.md | 217fb3e |
| S04-N1R5 | 2026-12-11 | Worker 会话创建失败诊断，真实过载回归与主仓检查通过 | voxkite/evidence/S04-N1R5.md | a453bad |
| S06-02PF | 2026-12-11 | Darwin 私有 owner 调用端；就绪、退出、重试和主仓检查通过 | voxkite/evidence/S06-02PF.md | ec64e11 |
| S06-02PG | 2026-12-11 | Darwin 真实私有入口合成跨进程清退及主仓检查通过 | voxkite/evidence/S06-02PG.md | c6580d3 |

| S14-06C | 2026-12-11 | 双 ASR 切换真实 native 验收通过，记录四次转写耗时与当前 RSS | voxkite/evidence/S14-06C.md | 9f63563 |
| S06-02PH | 2026-12-11 | Darwin owner 固定清退回执编解码通过全仓检查 | voxkite/evidence/S06-02PH.md | 9454c53 |
| S06-02PI | 2026-12-11 | Darwin 私有入口完整清退后发回执，全仓检查通过 | voxkite/evidence/S06-02PI.md | a75fa7e |
| S06-02PJ | 2026-12-11 | Darwin 私有回执写端转交与外部观察通过合成跨进程验收 | voxkite/evidence/S06-02PJ.md | a3f2ea0 |
| S06-02 | 2026-12-11 | Embedded 和 Worker Smart 转写、独立改写接通，本机 Qwen 与全仓检查通过 | voxkite/evidence/S06-02.md | 578261e |
| S08-01B | 2026-12-11 | Mac 音频 REST 上传和写出限额复验通过，真实 Embedded 与 Worker 转写通过 | `voxkite/evidence/S08-01B.md` | 9f971f1 |
| S11-02 | 2026-12-11 | Mac Embedded 真 Kokoro WAV、413 与引用归还通过，分块和取消通过 race 回归 | `voxkite/evidence/S11-02.md` | 9f971f1 |
| S13-01 | 2026-12-11 | 官方 Python SDK WAV 转写在 macOS Embedded 和 Worker 实机验收通过 | `voxkite/evidence/S13-01.md` | b4e6959 |
| S13-02 | 2026-12-11 | OpenAI SDK 查模型后在 macOS Embedded 和 Worker 完成真实转写，标准错误验证通过 | `voxkite/evidence/S13-02.md` | ea62939 |
| S13-04 | 2026-12-11 | 官方 Python SDK 在 macOS Embedded 完成真实 Kokoro WAV 和 PCM 合成，验证 Worker 能力拒绝 | `voxkite/evidence/S13-04.md` | b2e1ffe |
| S13-07 | 2026-12-11 | Python、Node.js、Go 官方 SDK 完成 macOS 真实查模型、转写和 Embedded Kokoro 合成验收 | `voxkite/evidence/S13-07.md` | 6a71138 |
| E08-01 | 2026-12-11 | macOS Embedded Serve 和正式 CLI 跑通本地 Qwen Q8 编码、卸载重载及正常清退 | `voxkite/evidence/E08-01.md` | 52c8a6a |
| S13-05 | 2026-12-11 | macOS Embedded 的 OpenAI Embedding float/base64 与可信 usage 实测通过 | `voxkite/evidence/S13-05.md` | dd631fc |
| S13-07E | 2026-12-11 | 官方 Python 与 Node SDK 的真实双编码、usage 和异常路径通过 | `voxkite/evidence/S13-07E.md` | 48af18b |
| E09-02 | 2026-12-11 | 修复 Go SDK 目录类型校验并跑通真实 Remote Runtime 编码 | `voxkite/evidence/E09-02.md` | 35f78fb |
| E09-03 | 2026-12-11 | 本地 CLI 和远程 CLI 真实 Qwen 批次结果一致 | `voxkite/evidence/E09-03.md` | 93454f2 |
| E10 | 2026-12-11 | 纯 Go 示例通过产品 Serve 完成真实查询和工具排序 | `voxkite/evidence/E10.md` | cf6de24 |
| E08-02 | 2026-12-11 | 向量编码 IPC 握手、请求和取消贯通，实际 Worker 路径验收 | `voxkite/evidence/E08-02.md` | b2145de |
| E08-03 | 2026-12-11 | 真实 Qwen Q8 走 macOS Worker，强杀及正常退出均清退并验证重启 | `voxkite/evidence/E08-03.md` | 64eced3 |
| E09-01 | 2026-12-11 | 原生和 OpenAI Embedding HTTP 通过 macOS Worker，实际向量与用量一致 | `voxkite/evidence/E09-01.md` | 11ba919 |
| E04 | 2026-12-11 | 本地已校验 Qwen3.5 跑通 Embedded Smart 和 Rewrite | `voxkite/evidence/E04.md` | 22af6e2 |
| E05 | 2026-12-11 | 英文否定保真、托管超时回退与真实 assessment 隔离验收 | `voxkite/evidence/E05.md` | 1da19ee |
| E07 | 2026-12-11 | 三款本地 Embedding 模型通过 macOS Embedded、Worker 和真实 tokenizer 对照 | `voxkite/evidence/E07.md` | decc94c |
| S14-05 | 2026-12-11 | 20 条合成音频完成双模型分组评分和语言拒绝验收，人工质量后置 | `voxkite/evidence/S14-05.md` | 1b2c0c3 |
| S14-06 | 2026-12-11 | 本机真实双 ASR 冷暖、线程、RSS、切换和混合请求采集 | `voxkite/evidence/S14-06.md` | decc94c |
| S14-07 | 2026-12-11 | 本地 Parakeet 跑通 macOS CLI、两种 Serve、SDK REST/WS 与 OpenAI HTTP | `voxkite/evidence/S14-07.md` | decc94c |
| S06-02P | 2026-12-12 | macOS Worker 等待托管模型清退回执后再重启，真实 Qwen 强杀恢复通过 | `voxkite/evidence/S06-02P.md` | 55a8527 |
| S14-03 | 2026-12-12 | 固定 Parakeet 归档显式下载、校验，Embedded 和 Worker 真实转写通过 | `voxkite/evidence/S14-03.md` | 2207d86 |
| E02 | 2026-12-12 | 四款固定 GGUF 显式下载、校验，真实改写和双模式向量调用通过 | `voxkite/evidence/E02.md` | 2207d86 |
| DOC-DEMO | 2026-12-12 | 中文用户文档与本机测试页合入，Chrome 真实模型验收通过 | `voxkite/evidence/DOC-DEMO.md` | bd45aed |
| DOC-DEMO-MODELS | 2026-12-12 | 本机模型下拉可切换，独立 LLM 直答与多种真实模型通过验收 | `voxkite/evidence/DOC-DEMO-MODELS.md` | b6e2d8d、fcf11c9 |
| G25-NATIVE | 2026-12-12 | macOS Embedded Chrome 真实 Zipformer 在结束前收到增量和端点 final | `voxkite/evidence/G25-NATIVE.md` | 96f82eb |
| WORKER-SERVE | 2026-12-12 | 真 Worker 显式加载、状态、卸载与音频预算查询，代际隔离通过 | `voxkite/evidence/WORKER-SERVE.md` | 6535956 |
| R31-02 | 2026-12-12 | Embedded 私有事件消费及回收，主仓 make check 通过，双模式 90s 兼容及 600s 原生转写 200，兼容超限 413 | voxkite/evidence/R31-02.md | 8510bc44ec132689c34b5336b5d6825e840ade00 |
| R31-01 | 2026-12-12 | WAV 短读保帧与截断拒绝，主仓串行 make check 通过，真实 CLI 退出 2、双模式原生和兼容 HTTP 400，随后正常请求成功 | voxkite/evidence/R31-01.md | 17b8f3338b29c027865ab2b11c6f4ba4d569ec44 |
| R31-04 | 2026-12-13 | JSON 读期限及连接复用，主仓定向 race、WebSocket 和 make check 通过 | voxkite/evidence/R31-04.md | 43fd24937e578ff96d6089ad6998a9abbd6573d4 |
| R31-03 | 2026-12-13 | 冷加载共享重任务槽，原生混跑和占槽探针通过，定向 race 十轮通过，make check 首轮 D1 失败、复跑通过 | voxkite/evidence/R31-03.md | b74525d4dd1cf9adcdbcbbb521b941251099ed22 |
| R31-05 | 2026-12-13 | CLI 分段覆盖，真实 Silero 省略沿用 YAML、auto 与 native 一致、custom 不同，定向 race 和 make check 通过 | voxkite/evidence/R31-05.md | 6f939401ea76333ae95a8e8ffa5dd589fb2b5345 |
| R31-D1 | 2026-12-13 | Darwin 测试子进程跳过嵌套构建，保留全部时限与清退断言，主仓定向 race 三轮及 make check 通过 | voxkite/evidence/R31-D1.md | 205fa414d69cd4697ba31a1b5b51bd383d420b10 |
| R31-06 | 2026-12-13 | SenseVoice 按语言加载并计入驻留预算，主仓原生中英、auto、冲突拒绝及恢复、十轮定向 race 和 make check 通过 | voxkite/evidence/R31-06.md | 5eb5950b5ba84a89093e0007ef742a386646ac99 |
| R31-08 | 2026-12-13 | SDK 真流式协商与降级拒绝，主控复验 Embedded Zipformer 首条 714 ms、尾段与取消，Worker 明确拒绝，make check 通过 | voxkite/evidence/R31-08.md | bb107da |
| R31-07 | 2026-12-13 | 统一 ASR 模型发现，主控复验 Embedded 与 Worker 的 SenseVoice 和 Parakeet 列表、详情和转写成功，make check 通过 | voxkite/evidence/R31-07.md | 698df3d |
| R31-09 | 2026-12-13 | Embedded Demo 共用 Heavy，Worker 明示限制，主控 Qwen 200/404/200、双模式转写、10 轮 race 与 make check 通过，退出告警另跟踪 R31-D2 | voxkite/evidence/R31-09.md | 71ca050 |
| R31-10 | 2026-12-13 | 主控实测 SenseVoice 热请求 SHA 240500530 B，保留逐次校验和持锁复验，篡改、恢复、重载、make check 及 Web 79 项通过 | voxkite/evidence/R31-10.md | 9fe76fa |
| R31-D2 | 2026-12-13 | Worker 区分已回收与真实失败，主控三轮转写后 SIGTERM 无告警无残留，make check、原生七包及 Web 79 项通过 | voxkite/evidence/R31-D2.md | b5560fe |
| D00 | 2026-12-13 | Core 契约核查、Wails v3.1.0 与前端版本锁定、macOS 原生能力（CGEventTap/NSPanel/AXUIElement/NSPasteboard）实测、最小 `.app` 打包重定位及真实 Daemon/Worker SenseVoice 推理 smoke 通过，冻结 `baseline-and-contract.md` | voxkite/evidence/D00.md | 53508f1（合并 ad7c54e） |
| D01 | 2026-12-13 | Wails v3.1.0 + Vue 3 独立桌面模块、8 路由共享组件与 UI01/UI10/UI14、双 Scope Daemon 连接与单飞锁/所有权保护/epoch 重连，真实 `voxkite serve` 集成与 Vitest 及 `make check` 全通过 | voxkite/evidence/D01.md | af7d7e0（合并见本轮提交） |
| D05 | 2026-12-13 | 文本处理工作台（UI04）与 `RewriteService`，默认 Fast 且 Raw/Fast 零 LLM 调用，Smart/Rewrite 显式选择与保护词/超时/503 安全回退，真实 `voxkite serve`、Vitest 8/8 及 `make check` 全通过 | voxkite/evidence/D05.md | a6cba94（合并见本轮提交） |
| D09 | 2026-12-13 | 设置、个人词典、可选本地历史与 macOS TCC 权限探针（UI07/UI12/UI13），`0700/0600` 原子持久化、历史默认关闭不存音频、白名单设置跳转，Go `-race`、Vitest 11/11 及 `make check` 全通过 | voxkite/evidence/D09.md | 4934eb8（合并见本轮提交） |
| D03 | 2026-12-13 | `malgo` 16kHz 采集/有界溢出计数/30fps 限频电平、`AudioService`/`SpeechService`、UI02/UI02b 实时识别与 WAV 转写；真实 CoreAudio 与 `sensevoice-int8`+`silero-vad` 文件/WS 转写、Vitest 13/13 及 `make check` 全通过 | voxkite/evidence/D03.md | d66ac47（合并见本轮提交） |
| D08 | 2026-12-13 | 开发者中心（UI08/UI08b）与 `DeveloperService`，真实 loopback 外部入口切换、Token 掩码/轮换/0600 隔离、Embedding 编码与跨空间相似度拒绝、脱敏诊断导出，真实 `voxkite serve`、Vitest 15/15 及 `make check` 全通过 | voxkite/evidence/D08.md | 2326c5a（合并见本轮提交） |
| D02 | 2026-12-13 | 首次使用四步向导（UI09/a–d）、`OnboardingService` 与公共 `ModelInstaller`，合规许可门禁、不定进度下载/取消/重试、0600 持久化、真实 `voxkite serve`、Vitest 18/18 及 `make check` 全通过 | voxkite/evidence/D02.md | ba90811（合并见本轮提交） |
| D04 | 2026-12-13 | TTS 工作台（UI03）、`malgo` 有界缓冲播放与 `SynthesisService`，实测真实 `kokoro-int8-multi-lang-v1_1` 103 音色 6 句段 24kHz WAV 原子导出与取消清理，Vitest 21/21 及 `make check` 全通过 | voxkite/evidence/D04.md | b0c52d2（合并见本轮提交） |
| D07 | 2026-12-13 | 模型管理与资源概览（UI06/UI15）与 `ModelService`，复用 `ModelInstaller`、lease 占用保护（`MODEL_IN_USE`）、安全文件锁删除与空闲释放，真实 `voxkite serve`、Vitest 24/24 及 `make check` 全通过 | voxkite/evidence/D07.md | b4ccd99（合并见本轮提交） |
| D06 | 2026-12-13 | 系统级语音输入（UI05/UI11）、单 Coordinator 状态机与 macOS CGO 原生适配（`CGEventTap`/`NSPanel` 非抢焦点/`AXUIElement` 密码框拦截/`NSPasteboard` 条件恢复），Go `-race`、Vitest 27/27 及 `make check` 全通过 | voxkite/evidence/D06.md | 46e9da0（合并见本轮提交） |
| D10 | 2026-12-13 | 全 10 项 Wails 服务/事件总线/AppShell 接线、macOS `.app` 打包与 `env -i` 重定位实测、32 次连续听写与共享 Daemon 混合 E2E、Vitest 27/27 及 `make check` 全通过；Apple 签名与跨平台实机如实标 `BLOCKED` | voxkite/evidence/D10.md | 9ab747b（合并见本轮提交） |
| D11 | 2026-12-13 | `malgo` 上下文与设备句柄预热复用（实测冷热加速 1.62x、60s 空闲回收、停止后零后台录音）、`CGEventTap` 自动重连/去抖、`Coordinator` 休眠与权限自愈、剪贴板并发互斥与 55ms 条件恢复，主仓 `-race` 全通过 | voxkite/evidence/D11.md | f45642d（合并见本轮提交） |
| D12 | 2026-12-13 | 音视频批量转写与受控解码（`ffmpeg`/`afconvert`、0 临时残留）、真实段级时间戳 `TXT/MD/SRT/VTT` 导出、安全划词朗读、应用 Profile（异常/未知/密码框强回退 `fast`）及 `lifecycle.go` 全量接线，真实 `voxkite serve`、Vitest 30/30 及 `make check` 全通过 | voxkite/evidence/D12.md | 5a2682c（合并与主控接线见本轮提交） |
| D14 | 2026-12-13 | 自动词汇学习（默认关闭、15s 安全目标跟踪、词边界纠错提取正例 11/11 召回 100% / 负例 0/12 误学率 0%、TTL/上限/一键撤销与黑名单）与受控上下文感知（数据/指令边界隔离、Raw/Fast 零 LLM）、`LearningService` 接线，Go `-race`、Vitest 31/31 及 `make check` 全通过 | voxkite/evidence/D14.md | 935dc57（合并见本轮提交） |

- D02 · 2026-12-13 · DONE · 桌面回修 06，状态不明禁止删除，卸载后复查租约，Silero 隔离副本复验通过。voxkite/evidence/D02.md · e6fd2eb，合入 9190847。回收 t3/d02-model-deletion-safety 及对应工作区各 1，保留 main、原模型及证据，恢复点 e6fd2eb。可用空间 89579312 → 89599220 KiB（含并发变化）。

- D07 · 2026-12-13 · DONE · 回修 03/17 驻留事务/19，音频预算与静音 ASR 占用双重停机保护。voxkite/evidence/D07.md · 6653dd1，合入 4b74aeb，补修 9ea3597。回收 t3/d07-resource-shutdown-fixes 与工作区各 1，恢复点 6653dd1，保留 main、模型库和证据，可用空间 88276628 → 88301800 KiB（含并发变化）。

- D05 · 2026-12-13 · DONE · 回修 15/B10，输入与参数变更阻断过期结果，剪贴板失败提示和 Qwen 四模式验证。voxkite/evidence/D05.md · f974679，合入 869618c，补修 e9417a2。回收 t3/d05-fix-stale-rewrite-results 和对应工作区各 1，恢复点 f974679，保留 main/模型/证据，可用空间 90361012 → 90386052 KiB（含并发变化）。

- D04 · 2026-12-13 · DONE · A5/B7 单一生成入口、试听隔离、跨页进度与过期导出保护。voxkite/evidence/D04.md · e5f90b7，合入 89b6ac7，补修 cf1a31f。已回收 t3/d04-tts-ux-fixes 及对应工作区各 1，恢复点 e5f90b7，保留 main、模型和证据。可用空间 90543860 → 90568524 KiB（含并发变化）。

- D06 · 2026-12-13 · DONE · 回修 01/02/07/08/11，绑定隔离、条件恢复、原文、取消、独立原生 HUD。voxkite/evidence/D06.md · 0de342c、d95846b，合入 03a759a、acabfe7，补修 110bad2。已回收 t3/d06-macos-dictation-fixes 和工作区各 1，恢复点 d95846b，保留 main/模型/证据。可用空间 89784880 → 89778276 KiB（含并发测试变化）。

- D09 · 2026-12-13 · DONE · 回修 04/16/17/18、B8，过期清理重试、关窗与退出策略、设备偏好、已生效超时和词典历史直达。voxkite/evidence/D09.md · 58830a7，合入 be070e9，补修 272568a、110bad2。已回收 t3/d09-desktop-settings-fixes 和工作区各 1，恢复点 58830a7，保留 main、模型和证据，可用空间 89802948 → 89829388 KiB（含并发变化）。

- D01 · 2026-12-13 · DONE · 20/A1–4/C12–13，首页分流、页内试用、热键录入、共享焦点及设置接入。voxkite/evidence/D01.md · c960377，合入 183e565，补修 7fe7dc8。已回收 t3/d01-dictation-onboarding-shortcut-capture 及工作区各 1，恢复点 c960377。可用空间 88552048 → 88579564 KiB，保留 main、证据、模型库及旧应用备份。

- D08 · 2026-12-13 · DONE · B11/C 接入示例、管理分区、页脚去重及共享标题缩放。voxkite/evidence/D08.md · ef75c41，合入 9f2571d，补修 8d0234b。已回收 t3/d08-developer-service-ux 与工作区各 1，恢复点 ef75c41。可用空间 89458608 → 89453660 KiB（并行构建期间全盘净变化），保留主线证据、安装包及模型库。整包目视待联调。

- D03 · 2026-12-13 · DONE · 文件参数、编辑副本、原文回退、拖放监听和复制隔离，证据 voxkite/evidence/D03.md。45a9ca9、8779d4b，合入 e323846、c44fee2，主控补修 1108b97。回收分支 t3/d03-file-transcription-ux 和工作区各 1，恢复点 8779d4b。并行构建期间可用空间 87485780 → 87438216 KiB，保留原库、凭据及主线证据。实机鼠标拖放待联调。

- 2026-12-13 D02 DONE · B9 紧凑模型行与本地 Parakeet 显式启用、撤销和独立 ITN。证据 voxkite/evidence/D02.md。00661d8、6e4804b、1ebce02、591323e、02206b2、6f462ec、4144361。
- 2026-12-13 D09 第一版分组已验收，后续四页签仍在 todo.md 跟进。6c18e14、2a8a6a9。证据 voxkite/evidence/D09.md。
- 2026-12-13 回收 3 个已合并工作树及同名本地分支 t3/d02-model-management-ui (d77a5d1)、t3/d09-settings-visual-refresh (3f15477)、t3/d02-local-parakeet-opt-in (05ddf8a)，可从 main 历史恢复。仅忽略可重建前端产物，无占用。可用空间 84,982,448 → 85,026,120 KiB（同期测试中净增 43,672 KiB）。保留其他任务、模型和安装备份。
- 2026-12-13 D09 DONE · 四页签与顶部操作，真机跨页预览和取消通过。证据 voxkite/evidence/D09.md。5c6006e、0959358、dffc7cc。已回收 t3/d09-settings-four-tabs 及对应干净工作树，恢复点 main 历史 5c6006e。可用空间 83,610,916 → 84,683,232 KiB（包含同期变化）。保留安装备份 /tmp/voxkite-tabs-backup.i1XqXc、模型及其他任务。
- 2026-12-13 D12 DONE（外部 AX 与扬声器仍待真机授权）· 批量导出、重试、可信选区与会话策略，voxkite/evidence/D12.md。1c11112、a125e1f、69d4261、7874455、8e869cd、3940a39、3ac40f9。已回收 t3/d12-desktop-review-fixes 和干净 worktree，无打开文件，main 历史可恢复 a125e1f。可用空间 82,544,352 → 82,142,884 KiB，同期其他磁盘写入，未单独计释放量。
- 2026-12-13 D14 DONE (mock-only) · 纠错学习、取消与撤销逻辑 e3d39b1、f9f538e、b7c2f51、05c2312，证据 voxkite/evidence/D14.md。已安装并核对状态，外部控件真机闭环仍在 todo.md 标 BLOCKED。已回收 t3/d14-dictation-correction-learning 及 1 个工作树，main 历史 f9f538e 可恢复。忽略项仅可再生成的 dist 与 node_modules，清理时 lsof 曾列出临时 Node 共享依赖，复核进程已结束。可用空间 83,196,484 → 83,222,616 KiB（同期净变化）。保留旧版本 /tmp/voxkite-d14-backup.vQ4jXi/Voxkite.app、模型库及无关任务。

- D09 / D01 2026-12-13 DONE 全局相对字号、设置样式和品牌菜单栏模板。voxkite/evidence/D09.md，a424e1c、6e8fc08。

- 2026-12-13 D06 DONE 原生听写胶囊与复制保护，真实录音跨应用验证待权限。voxkite/evidence/D06.md 33579ed
- 2026-12-13 D04 / D01 DONE 英文版本号和弯撇号合成、进度纠错、删除侧栏说明。voxkite/evidence/D04.md、voxkite/evidence/D01.md 41c3b30

D04 DONE · 2026-12-13 · Kokoro 1.1 FP32 与 INT8 并存，桌面真机加载切换及真实双模型合成通过。voxkite/evidence/D04.md · ab7d9b2、044b5eb、4bb9243。

- D06 DONE · 2026-12-13 · 听写悬浮窗四款样式，默认极简胶囊，去白边。 [验收](voxkite/evidence/D06.md) `3084f94`

- D03 DONE · 2026-12-13 · 语音识别新增中英麦克风悬浮字幕，启用 Zipformer 真流式。 [验收](voxkite/evidence/D03.md) `6bfe738`

- D09 DONE · 2026-12-13 · 模型启动限制默认关闭，下载限制和文件校验独立。 [验收](voxkite/evidence/D09.md) `6bfe738`

- D03 DONE · 2026-12-13 · 离线识别模型选择与独立字幕参数，Zipformer 实时及 SenseVoice、Parakeet 分段字幕。[证据](voxkite/evidence/D03.md) `d15ac7a, ab59df5`。真机界面复核见 todo.md。

- D04 DONE (mock-only) · 2026-12-13 · 默认合成模型、划词朗读选择、生成结果模型回显。[证据](voxkite/evidence/D04.md) `2f5af71, 3063b87`。真机界面复核见 todo.md。

- D05 DONE (mock-only) · 2026-12-13 · 受管润色模型选择与结果标识。[证据](voxkite/evidence/D05.md) `2f5af71`。真机界面复核见 todo.md。

- D06 DONE · 2026-12-13 · 原生字幕样式和低延迟听写，收音先于识别连接，松键排空。[证据](voxkite/evidence/D06.md) `e892024, 3063b87, ab59df5`。真机界面复核见 todo.md。

- D09 DONE · 2026-12-13 · 音频四项默认模型与已加载列表、使用状态。[证据](voxkite/evidence/D09.md) `d9eef34, 2f5af71, 3063b87`。真机界面复核见 todo.md。

- D01 DONE · 2026-12-13 · 快捷键中英文键名及测试临时目录回收。[证据](voxkite/evidence/D01.md) `92292d9, 6f89519`。
- D06 DONE（平台回归）· 2026-12-13 · macOS 输入确认、复杂剪贴板兼容与波形增强，逐应用验收待复核。[证据](voxkite/evidence/D06.md) `a3f6850`。
- D06 DONE（组件及原生 WebView）· 2026-12-13 · 应用内正文听写与字节计数同步。[证据](voxkite/evidence/D06.md) `e6401f3`。
