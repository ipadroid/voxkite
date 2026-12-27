# ADR 0001（实现阶段）— 与 v0.2-design 的契约偏差记录

v0.2-design（`Voxkite-design/`）在实现阶段发现需要补充或修正契约时，在此追加一条。
只追加，不改写历史条目。每条写明：偏差、设计依据、影响范围。

## 0001-A — VADSession 增加 Feed / Flush，NextSegment 改为非阻塞

- **偏差**：`Voxkite-design/docs/CORE-SDK.md` 的 `VADSession` 只有 `Process`、`NextSegment`、
  `Reset`、`Close`。实现时发现 native 分段模式下没有"送入音频"和"输入结束"的方法，
  `NextSegment` 的 `io.EOF = 输入结束且无剩余段` 也无法表达"暂时没有新段"。
- **决定**：
  - `VADSession` 增加 `Feed(ctx, samples []float32) error`（native 模式送入音频）与
    `Flush(ctx) error`（输入结束，幂等）。
  - `NextSegment` 不阻塞：没有闭合段且输入未结束时返回 `vad.ErrNoSegment`；
    `Flush` 之后且没有剩余段时返回 `io.EOF`。
  - custom 模式只用 `Process`；native 模式只用 `Feed`/`Flush`/`NextSegment`；
    调用另一路径返回 `speech.ErrUnsupported`。"唯一分段权威"原则不变。
- **理由**：native VAD（例如 sherpa-onnx 的 VoiceActivityDetector）本身就是
  "AcceptWaveform / Flush / Pop" 三段式；没有 `Feed`/`Flush` 时接口无法实现。
  阻塞式 `NextSegment` 会与单写入者 session actor 死锁（等待新段时无法再送音频）。
- **影响**：`voxkite/pkg/vad`、`providers/mock`、`providers/sherpa`、`internal/segmenter`。
  `Voxkite-design/docs/CORE-SDK.md` 与 `docs/ASR-VAD.md` 冻结不改，以本条为准。

## 0001-B — `type=error` 既是事件也是命令响应

- **偏差**：wire.md 把 `error` 同时列为 server event 和 IPC command 名称，但没有说明如何区分。
- **决定**：带 `session_id` 的 `error` 信封按会话事件校验（要求 `seq >= 1` 与 UUID）；
  不带 `session_id` 的按命令错误响应校验（要求 `request_id`）；两者都没有则拒绝。
- **理由**：异步会话错误一定属于某个会话；命令的错误响应一定对应某个 request_id。
- **影响**：`voxkite/pkg/protocol`（`Envelope.Validate`）。

## 0001-C — `ErrorBody.RequestID` 在 HTTP 响应中必填

- **偏差**：`speech.ErrorBody.RequestID` 带 `omitempty`，但 `contracts/openapi.yaml` 把
  `request_id` 列为错误体必填字段。
- **决定**：HTTP 错误响应必须填 `request_id`（服务端为每个请求分配）；异步会话事件里的错误可以省略。
  两处都不改代码，由 HTTP 层保证。
- **影响**：`server/httpapi`（G17）实现时必须填充 `request_id`。

## 0001-D — 冻结 Silero VAD 的 `VADCapabilities` 取值（设计任务 G02N）

- **依据**：G00A 在 macOS amd64 上对 `sherpa-onnx-go/v2 v2.0.3` 与官方 Silero VAD 模型实测
  （`evidence/G00A-3.md`）。
- **决定**：`FrameProbability = false`、`SpeechDetection = true`、`NativeSegmentation = true`、
  `ConfigurableExitThreshold = false`、`WindowSamples = 512`、`SampleRate = 16000`；
  `vad.segmentation: auto` 解析为 `native`。`ExitThreshold` 在 native 与 custom 两种模式下都不生效。
  完整映射见 `voxkite/docs/native-contract.md`。
- **影响**：`providers/sherpa`（G05-1、G06-3）、`internal/segmenter`（G06-1、G06-2）。
  设计文档中"custom 模式可用 enter/exit 双阈值"的前提在 Silero 上不成立，
  custom 模式只有单阈值。

## 0001-E — in-flight 与 provider 副本不计入每会话上限；provider 副本 = factor × in-flight

- **依据**：`Voxkite-design/docs/SCHEDULER.md` 的预算表：每会话 4.8MB = ring 1.92MB + 入口副本
  0.96MB + 2 个 pending 段 1.92MB；全局最坏值 = 4 会话 19.2MB + in-flight 2.88MB + provider 副本
  2.88MB（系数 1.0）= 24.96MB。
- **决定**：
  - `SessionBudget.ReserveInFlight(bytes)` 只检查全局预算，不计入也不受每会话上限约束。
    否则一个用满 4.8MB 的会话无法解码自己已准入的段。单 heavy slot 下同一时刻只有一段在解码，
    全局预算足以约束这部分字节。
  - provider 副本 = `ceil(bytes × provider_copy_factor)`：系数是 provider 对输入保留的副本份数，
    1.0 表示一份。派发说明里写的 `factor - 1` 与设计表格（系数 1.0 时副本 2.88MB）不符，已改。
  - `Snapshot` 增加 `UncappedBytes`（in-flight + provider 副本）与 `GlobalBytes`（无会话预留）；
    不变量为 `UsedBytes == Σ BySession + UncappedBytes + GlobalBytes`。
  - `Budget.AudioBudget()` 返回满足 `speech.AudioBudget` 的视图（预留记入 `CategoryPending`、无会话）。
- **影响**：`internal/resource`、`internal/session`（G08-1）、`internal/pipeline`（G08-2）。


## 0001-F — G09 文本处理的三处口径确认（拼接边界、口头禅判定、词典错误槽位）

- **依据**：`evidence/G09-1.md`、`G09-2.md`、`G09-3.md` 在验收时提出"需主控确认"的三处口径；
  设计侧依据为 `Voxkite-design/docs/TEXT-CLEANUP.md`（"Unicode/空格规范化（不改变代码/URL/数字）、
  可配置口头禅删除…无条件删除'嗯'等可能损失语义，默认只做低风险空白处理…禁止多次循环替换导致级联修改"）。
- **决定**：
  - **拼接边界**：相邻两段只要其中之一是 CJK 就不插空格（`"打开"+"Redis"` → `"打开Redis"`）。
    设计文档没有规定跨 CJK/ASCII 边界的空格规则，按任务书字面实现并冻结；
    若日后要改为 `"打开 Redis"`，属契约变更，需同步 `assemble.go` 测试与本条。
  - **口头禅判定**：口头禅删除默认关闭（`NormalizeOptions.RemoveFillers`），与设计"默认只做低风险空白处理"一致；
    开启时"前后不是 CJK 文字"按 **CJK 字母**（汉字/假名/谚文，不含 CJK 标点与全角符号）判定，
    且不删英文单词内部（`umbrella` 不受影响）。按 `IsCJK`（含标点）判定会让中文口头禅实际失效，故不采用。
  - **错误槽位**：任务书给定的 `NewVocabulary(terms) (*Vocabulary, []Conflict)` 与
    `Normalizer.Normalize(text) (string, []Change)` 签名逐字保留，非法输入返回零值；
    需要 `*speech.Error` 的调用方使用新增的 `NewVocabularyChecked` / `NormalizeChecked`。
- **影响**：`internal/pipeline`（G08-2 raw 组装与 assessment 策略）、`server/httpapi/text.go`（G17-4）、
  `providers/llamacpp` 与 `internal/transcript/cleanup.go`（G21-1）。这些任务不得重新定义上述签名与口径。

## 0001-G — G13-1 IPC framing 的四处实现口径（读侧 JSON 校验、写侧超限拒绝、Close 语义、终止连接归属）

- **依据**：`evidence/G13-1.md` 列出四处与任务书字面不同的实现；设计侧依据为
  `Voxkite-design/docs/WORKER.md`（"总长度 1..1MiB；先验证再分配…一个 writer goroutine + bounded send queue，
  控制消息不能插入半帧；readFull，短读/超长/未知 kind 终止连接"）。
- **决定**：
  - **读侧校验 JSON body**：`ReadFrame` 对 kind=1 的 body 调用 `protocol.Decode`，不合法即返回错误。
    后果是当前 `protocol` 不认识的 envelope（含未知 type）在读帧阶段就被拒绝，不做前向兼容。
    v1 协议冻结，接受该行为；新增命令/事件必须由主控先改 `pkg/protocol`。
  - **写侧同样拒绝超限帧**：`WriteJSONFrame`/`WriteAudioFrame`/`SendJSON`/`SendAudio` 在帧长 > `MaxFrameBytes`
    时返回 `INVALID_ARGUMENT`，避免写出读侧必然拒收的帧。
  - **`Conn.Close` 等待 writer goroutine 退出**，并在其 `io.ReadWriter` 实现 `io.Closer` 时关闭底层。
    因此 **G13-2 的三种 Transport 必须实现 `io.Closer`**；否则底层 `Write` 永久阻塞时 `Close` 会挂住。
  - **"终止连接"不属 framing**：`ReadFrame` 只返回错误（`io.ErrUnexpectedEOF` / `INVALID_ARGUMENT` /
    `UNSUPPORTED`），不主动断连；由 G13-3 workerhost router 在收到读错误后终止连接。
- **影响**：`pkg/protocol/ipc/transport*.go`（G13-2）、`internal/workerhost`（G13-3）、
  `cmd/voxkite-worker`（G13-4）、`runtime/worker`（G14-1、G14-2）。

## 0001-H — G06-1 custom segmenter 的五处实现口径（Flush 与 MinSpeech、pre-roll、TAIL 强制切分、切点平局、ID 复位）

- **依据**：`evidence/G06-1.md` 列出五处任务书未明确或签名受限的实现选择；设计侧依据为
  `Voxkite-design/docs/ASR-VAD.md`（custom 模式"TAIL 静音计数实现 silence_end 与 min_speech"、
  "自研状态机对 pre-roll、强制切分与样本记账有完全控制"）与 `TASKS.md` G06 DoD
  （"Finish 最后一段准确消费、重复切片无重叠，所有缓存有界…不掉尾音"）。
- **决定**：
  - **`ConfigFromVAD` 保持无返回值签名**：`windowSamples <= 0` 时把返回 Config 的 `SampleRate` 置 0，
    使其被 `Validate`/`New` 以 `CodeInvalidArgument` 拒绝。不改签名；调用方（G08-2）必须先 `Validate`。
  - **Flush 落在 CANDIDATE 时保留不足 `MinSpeech` 的语音**：输入显式结束时保留可闻的短词（默认 `min_speech: 250ms`），
    避免"掉尾音"；流中间的短语音仍然按 `MinSpeech` 丢弃。代价是结尾的噪声脉冲会产出一个段，
    由 G08-2 在解码结果为空时丢弃该段，不得再改 segmenter。
  - **Flush 输出的区间含 pre-roll 静音**：起点沿用 `max(0, 候选起点 − PreRoll)`，终点为最后语音终点。
  - **TAIL 中达到 `MaxSegment` 也强制切分**：切出的段可能带尾部静音，换取 `Buffered ≤ MaxSegment` 的有界性。
  - **切点能量平局取最靠后的窗口**（均匀语音会切到接近 `MaxSegment`）；`Reset()` 后 `Segment.ID` 从 1 重新开始。
- **影响**：`internal/segmenter/native.go`（G06-2）、`internal/segmenter/adaptive.go`（G15-1）、
  `internal/pipeline`（G08-2）。这些任务不得重新定义上述行为。

## 0001-I — G12-3 模型生命周期的三处口径（Loader 注入、显式卸载后的 Status、卸载 Close 错误）

- **依据**：`evidence/G12-3.md` 提出两点需主控裁决；设计侧依据为 `Voxkite-design/docs/MODEL-MANAGER.md`
  与 `TASKS.md` G12（"状态机、singleflight load、refcount、idle unload、加载失败回退"）。
- **决定**：
  - **`ManagerOptions` 增加 `Loader Loader` 字段**：任务书字段列表没有加载入口，但 `Acquire` 必须能加载模型。
    其余字段名/类型/语义逐字不变；`Loader` 为 nil 时每次 `Acquire` 返回 `INVALID_ARGUMENT`。
  - **显式 `Unload` 后条目被回收，`Status()` 返回 `ABSENT`**：任务书规则 5（卸载后回到 `VERIFIED`）与
    规则 9（内部条目有界）冲突时以有界为准；`UNLOADING → VERIFIED` 迁移仍由 `OnEvent` 逐次上报，
    事件流契约不变。空闲卸载路径保留 `VERIFIED` 直到下一空闲周期。
    **G12-5 / doctor 输出必须把 store 的校验状态与 lifecycle 状态分开呈现**，`ABSENT` 只表示"未被 lifecycle 跟踪/未加载"。
  - **卸载时 `Close` 的错误不丢弃**（主控合并后修正）：unload 仍然成功，但错误随 `UNLOADING → VERIFIED`
    事件的 `err` 字段上报（`lifecycleWrapUnloadError`）。manager 已 `Close` 且加载仍在途的那条路径
    在进程收尾阶段关闭模型，没有消费者，该处错误仍被忽略，属已知局限。
- **影响**：`runtime/embedded`（G10-1）、`cmd/voxkite/models.go`（G12-5）、`internal/workerhost`（G13-3）、
  `providers/sherpa`（G05-1 的 loader 实现）。这些任务不得重新定义 `Loader` 注入方式与 `Status` 语义。

## 0001-J — G12-1/G12-2 catalog 与 store 的四处口径（source_commit、锁文件拆分、单文件 artifact、清理错误）

- **依据**：`evidence/G12-1.md`、`G12-2.md`；设计侧依据为 `Voxkite-design/docs/MODEL-MANAGER.md`
  （manifest 含 license / license_url / redistribution / commercial_use / source_url / source_commit /
  version / files[].sha256 / verification；"许可未确认不得默认分发，`verification != verified` 默认拒绝自动下载"）。
- **决定**：
  - **`source_commit` 接受上游不可变发布标识**（`2024-07-17`、`v4`），不要求 40 位 SHA：
    `upstream-lock.md` 没有记录上游仓库 commit，编造 SHA 违反禁止事项。若日后需要 SHA，由 G00A 补测后回填。
  - **跨进程锁按 build tag 拆成 `lock_unix.go` / `lock_other.go`**：`syscall.Flock` 只存在于 unix，
    而任务书同时要求非 unix 返回 `ErrUnsupported`，单文件无法共存。两文件同属 `internal/model`，不越界。
  - **`silero-vad` 的 `archive` 是单个 `.onnx` 而非 tar 包**（上游无 tar）：G12-4 下载后必须把它按
    `files[].relative_path` 落盘，不能一律走 `ExtractArchive`。
  - **失败清理的错误属次要错误**：解包/导入失败时删除已产生文件的 `os.Remove`/`os.RemoveAll` 错误被忽略，
    返回的仍是首个真实错误；staging 目录由 `Import` 的 defer 兜底删除。
- **影响**：`internal/model/download.go`（G12-4）、`cmd/voxkite/models.go`（G12-5）、
  `runtime/embedded`（G10-1）。这些任务不得放宽许可/verification 门禁，也不得假定 artifact 一定是 tar。

## 0001-K — G00A-5/G00A-6 的锁定结论与两处越界文件（麦克风采集库、Kokoro TTS）

- **依据**：`evidence/G00A-5.md`、`G00A-6.md`；主控独立复算了 Kokoro 归档 SHA-256
  （`259c9c8bc906d6078e4e0570421885dabb68b539c2f970fcbb890a58eeaf3e9c`，与脚本和 evidence 一致）
  并核对了 `mic-smoke/go.mod` 的 `malgo v0.11.28`。
- **决定（锁定结论）**：
  - **麦克风采集库 = `github.com/gen2brain/malgo v0.11.28`**（Unlicense，CGO + miniaudio）。
    G11 必须提供**设备选择**（本机默认采集设备是虚拟设备、输出恒为静音），必须**同时监测帧数增长**
    （malgo 无溢出计数器，且未暴露设备通知回调），指定设备时必须自行 `C.free` `DeviceID.Pointer()`。
  - **TTS 模型 = `kokoro-int8-multi-lang-v1_1`**：103 voices、24000 Hz mono、Apache-2.0（可再分发、可商用）。
    G23 必须自备 lexicon / 外部 phonemizer / `GenerationConfig.Tokens`（词典外的词会被静默丢弃，
    `data_dir` 在 sherpa-onnx ≥ v2.0.0 已被忽略）；**取消只在句子边界生效**，单句不可中断，
    因此长文本切分与取消语义必须写进 G23/G24 契约。
  - 归档内 `espeak-ng-data/`、`dict/` 的许可为 **unknown**（v2.0.3 实测不需要）：分发清单需法务确认，
    不得默认随包分发。
- **越界文件（接受）**：本任务范围只列了 `experiments/{mic,tts}-smoke/` 与 `docs/upstream-lock.md`，
  Agent 另外改了 `voxkite/docs/COMPATIBILITY.md`（麦克风行、kokoro 行、缺口 4、缺口 6）
  并新增 `voxkite/scripts/fetch-tts-models.sh`。两者内容与 evidence 一致、无密钥、下载到仓库外缓存且按 SHA-256 校验，
  予以接受；今后同类任务的派发范围需显式包含这两个路径。
- **影响**：`cmd/voxkite/listen.go`（G11-1）、`providers/sherpa/tts_native.go`（G23-1）、
  `internal/pipeline/tts.go`（G24-1）、`docs/RELEASE.md`（G27-1）。

## 0001-L — G12-4/G13-2 的六处契约裁决（PeerConn、Listener、PeerInfo.UID、stdio、下载状态、下载与加载的组合）

- **依据**：`evidence/G12-4.md`、`G13-2.md` 提出六处需主控裁决；设计侧依据为 `Voxkite-design/docs/WORKER.md`
  与 `MODEL-MANAGER.md`，以及 ADR 0001-G（Transport 必须实现 `io.Closer`）与 0001-J（非归档产物落盘方式）。
- **决定**：
  - **传输侧连接类型定名 `PeerConn`**：`WORKER.md` 把传输侧接口叫 `Conn`，但 `ipc.Conn` 已被 G13-1 的 framing 占用。
    `PeerConn` 内嵌 `io.ReadWriteCloser` 并提供 `Peer() (PeerInfo, error)`，可交给 `NewConn`。
  - **`Listener` 接口冻结为** `Accept(ctx) (PeerConn, error)` + `Addr()` + `Close()`；取消经 ctx 贯穿 accept 循环。
  - **`PeerInfo.UID` 在 Windows 上是进程令牌 SID 的 RID**，不是 POSIX uid：调用方只能用它判断"是否与当前进程同一用户"，
    不得假定跨平台数值语义。
  - **stdio 的 `Dial` 返回 `UNSUPPORTED`**：stdio 只有"被服务"一侧（继承的标准输入输出）；父进程持有子进程管道的
    supervisor 侧由 G14-1 定义并负责构造 `StdioTransport`。`stdioConn.Close` 不关闭进程的 stdin/stdout。
  - **不新增 `DOWNLOADING` 生命周期状态**：下载进度不属于 `internal/model.Manager` 的状态机，
    由 G12-5 CLI 在 `Downloader.Pull` 期间自行呈现；`ModelState` 取值保持不变。
  - **下载与加载保持两个注入点**：G10-1 / G12-5 组合 `Downloader.Pull` 与 `Manager.Acquire`，
    不新增"下载+加载"混合接口；`ManagerOptions.Loader` 只负责加载。
- **影响**：`runtime/worker`（G14-1、G14-2）、`internal/workerhost`（G13-3）、`cmd/voxkite-worker`（G13-4）、
  `runtime/embedded`（G10-1）、`cmd/voxkite/models.go`（G12-5）。

## 0001-M — G05-1/G05-2 的四处口径（测试拆分、导出面重复、stub 能力表、mock 的 ctx 语义）

- **依据**：`evidence/G05-1.md`、`G05-2.md`；主控在 main 仓库内复跑 `go test -tags native ./providers/sherpa/...`
  得到 32 PASS / 0 FAIL / 0 SKIP（依赖声明见 commit `df1255c`）。
- **决定**：
  - **测试按 build tag 拆分**：`asr_test.go`（`!native`）测 stub，`asr_native_test.go`（`native`）测 adapter；
    一个文件无法同时带两种 tag。缺模型时 native 测试必须清晰 SKIP，不计入 native 验收。
  - **`asr_stub.go` 与 `asr_native.go` 有意重复导出面**（tag 互斥，共享定义无处安放）：改一侧必须同步另一侧，
    两侧注释已标注。G06-3 / G23-1 的 VAD、TTS adapter 沿用同一模式。
  - **非 native 构建保留冻结的能力表**，`UNSUPPORTED` 只由 `Load` 表达：`speech` 的能力描述的是模型家族
    （`docs/native-contract.md` 冻结值）。因此 **G10-1 在非 native 构建中不得仅凭能力表选用 sherpa provider**，
    必须以 `Load` 的 `ErrUnsupported` 判定不可用，doctor 输出同理。
  - **`providers/mock` 的 ASRModel 只在延迟前检查 ctx**，与 `pkg/asr.ASRModel.Decode` 注释
    （"cancelled context is observed before and after the native call"）不一致：属 G04 范围，
    留待触碰 G04 或 G04-4 contract suite 时修正，本轮不改。
- **影响**：`providers/sherpa/vad_*`（G06-3）、`providers/sherpa/tts_*`（G23-1）、`runtime/embedded`（G10-1）、
  `tests/contract`（G04-4）。

## 0001-N — G08-1/G08-2 的三处口径（Engine/Sink 归属、SessionBudget 暴露、通知与清理的丢弃语义）

- **依据**：`evidence/G08-1.md`、`G08-2.md`；设计侧只冻结了 `pkg/speech` 的 `speech.Session`，
  `Voxkite-design/docs/CORE-SDK.md` 没有定义 session 与 pipeline 之间的接口。
- **决定**：
  - **`session.Engine` / `session.Sink` 留在 `internal/session`**：pipeline 实现 `session.Engine`，
    不上移到 `pkg/speech`。`runtime/remote`（G19-2）实现的是 `speech.Runtime`，不需要 engine 抽象；
    若日后要跨 runtime 共享 engine，由主控先改 `pkg/speech` 并另开 ADR。
  - **允许 `session` 的 API 暴露 `*resource.SessionBudget`**（`Options.Budget`、`Sink.Budget()`）：
    两者都是 internal 包，pipeline 需要它按 ADR 0001-E 记账 in-flight 与 pending 字节。不改 `pkg/speech`。
  - **无返回值的通知允许丢弃**：`Sink` 的 `Speech`/`Corrected`/`Complete`/`Fail` 在 actor 已结束时
    丢弃投递错误（会话已终态，再投递无意义）；`Session.Close` 忽略 `Cancel` 的错误并继续释放资源。
    这类"目标已终止"的丢弃与 ADR 0001-J 的清理错误同属次要错误，不视为忽略错误。
- **测试稳定性**：`TestNoGoroutineLeak` 在 `go test ./...` 的并行负载下偶发失败（会话异步收尾慢于
  原 2 秒收敛窗口）。主控把窗口放宽到 10 秒并在失败时输出全部 goroutine 栈：真泄漏永不收敛，
  检出能力不变。修正后连续 3 次 `make check` 与多次 `-race`/`-count` 复跑全绿。
- **影响**：`runtime/embedded`（G10-1）、`internal/workerhost`（G13-3）、`runtime/worker`（G14-2）、
  `runtime/remote`（G19-2）、`tests/contract`（G04-4）。

## 0001-O — G08-1/G08-2 交付报告中的四条运行约束（检测采样率、在飞段软上限、rewrite 未入 heavy slot、Close 与 in-flight lease）

- **依据**：G08-1/G08-2 的最终交付报告（`evidence/G08-1.md`、`G08-2.md`）；设计侧依据为
  `Voxkite-design/docs/CORE-SDK.md`（"取消不承诺 native 即时停止"）、`SCHEDULER.md`（每会话最多 2 个 pending、
  heavy 单 slot）与 ADR 0001-E（in-flight 与 provider 副本只受全局预算约束）。
- **决定（已知约束，绑定后续任务）**：
  - **检测采样率必须等于会话采样率**，否则 `New` 返回 `INVALID_ARGUMENT`：**尚未实现会话音频到检测采样率的重采样**。
    Silero 与 canonical 格式都是 16 kHz，当前不触发；G10-1 若要支持 8 kHz 会话，必须先补这一步并另开 ADR。
  - **每会话在飞段数是软上限**（处理新 chunk 前检查，单 chunk 切出多段时可短暂越界）；字节数仍受会话预算硬约束。
    不得把它当成硬配额写进契约。
  - **rewrite 在提交结果的 goroutine 内同步执行，未纳入 heavy slot**：由 G21-2 负责接入，
    在此之前不得声称 rewrite 受 heavy 单 slot 约束。
  - **取消不承诺 native 即时停止**：被取消时正在执行的解码仍持 in-flight lease，
    此时 `Session.Close()` 可能返回 `RESOURCE_EXHAUSTED`。调用方（G10-1、G13-3、G14-2）必须把它当作
    "资源尚未归还"处理并重试或等待，不得当作会话未关闭。
- **影响**：`runtime/embedded`（G10-1）、`internal/workerhost`（G13-3）、`runtime/worker`（G14-2）、
  `internal/segmenter/adaptive.go`（G15-1）、`internal/pipeline/rewrite.go`（G21-2）、
  `internal/pipeline/preview.go`（G15-2）。

## 0001-P — A 组（G10-1/G10-2/G10-3）验收中的三处既有缺陷修复与五项裁决

- **依据**：A 组交付报告（`evidence/G10-1.md` ~ `G10-3.md`）与其报告的三处既有缺陷；主控验收时抽查
  `internal/pipeline`、`internal/session`、`runtime/embedded` 的实现与测试后直接定位。
- **决定（三处缺陷，由主控直接修改，不派回 Agent）**：
  - **pending lease 的释放必须在临界区内**：`internal/pipeline` 的 `commit()` 原来在解锁之后才
    `lease.Release()`，finalize 因此可能看到 `outstanding == 0` 而 lease 尚未归还，`Session.Close()` 随即报
    `RESOURCE_EXHAUSTED`。现在 `outstanding--` 与释放同处一个临界区，`submit()` 提交失败的回滚路径同样在锁内释放。
  - **已终态会话的 `Cancel`/`Close` 必须幂等**：`internal/session` 的 `drainCommands()` 原来对邮箱里的所有命令
    一律回 `CANCELED`，导致已结束会话的 `Close()` 随机报错并**跳过 `release()`**（资源不归还）。现在
    `cmdCancel` 回 `nil`、`cmdClose` 回 `s.release()`（幂等，仍释放资源），其余命令仍回 `CANCELED`。
  - **会话接受任意块长的帧**：pipeline 原来要求检测帧完全落在当前 chunk 内，否则返回 `INTERNAL`，
    等于要求调用方的帧长必须是检测窗口的整数倍。现在 pipeline 保留"尚未被任何检测帧覆盖的早期块尾部样本"
    （`customTail` / `customTailStart` / `tailCapacity`，方法 `customWindow()` / `keepCustomTail()`），
    检测帧可跨块；块间出现空洞时丢弃尾部；尾部上限复用 ring 容量。错误信息由 `does not fit the chunk`
    改为 `is no longer buffered`。**该约束不写进 `pkg/speech` 公共契约**：`speech.Session.Feed` 保持"任意块长可用"。
- **同步 `runtime/embedded`**：包文档中"# The alignment of the frames"整段、`feedWAV` 与 `chunkSamples` 的注释
  已改为描述新行为（对齐只是避免缓冲尾部的优化，不是会话的要求）；`TestUnalignedFramesAreRefused` 改为
  `TestUnalignedFramesAreAccepted`（8 个 1600 样本的块 + `Finish` 成功）。
- **`closeSession` 不再容忍 `CANCELED`**：session 修复后 `Session.Close()` 已不可能返回 `CANCELED`，
  原先的容忍分支成为死代码，已删除；`RESOURCE_EXHAUSTED`（ADR 0001-O 的 in-flight lease 情形）仍容忍。
- **回归测试有效性（已实测）**：暂存实现改动后，`TestUnalignedChunksAreAccepted`、
  `TestCloseAfterFinishReleasesEveryLease`、`TestDrainAnswersTheIdempotentCommands`、
  `TestUnalignedFramesAreAccepted` 全部 FAIL（例如 `the detection frame 1536..2048 does not fit the chunk`、
  `the drain refused the close of a finished session: CANCELED`）；恢复后 `go vet` 与
  `go test -race -count=1 ./internal/pipeline/... ./internal/session/... ./runtime/embedded/...` 全绿。
- **诚实说明**：lease 释放顺序的竞态窗口只有几纳秒，把释放移回解锁之后并跑
  `go test -count=10 -run TestCloseAfterFinishReleasesEveryLease` 仍为 `ok`，**无法用并发测试确定性复现**。
  该修复是构造性的，测试只守护不变量；未为此加测试钩子，也未伪造可失败的证据。
- **决定（A 组五项裁决）**：
  - **CLI 与示例允许内置 mock provider**：必须显式开关，且输出带 synthetic 标记，不得让 mock 结果被当作真实识别结果。
  - **exit code 表冻结为 `0/1/2/3`**（成功 / 一般失败 / 用法错误 / 不支持），与 G12-5、G19-3 统一，不再各自定义。
  - **CLI 的 JSON 输出结构暂不冻结**进 `pkg/speech` 或 `contracts/`；先由 `cmd/voxkite` 自行稳定，G19-1/G19-2 再评估。
  - **模型 task 经 `speech.ModelSpec.Options["voxkite.task"]` 传递**；VAD 模型 id 经 `Options.VADModelID`，
    默认 `silero-vad`（因 `internal/config.VADConfig` 无 model 字段）。
- **影响**：`internal/pipeline`、`internal/session`、`runtime/embedded`；后续 `tests/contract`（G04-4：可对任意块长断言）、
  `internal/workerhost`（G13-3）、`runtime/worker`（G14-1/G14-2：不得再依赖 `Close` 返回 `CANCELED` 的旧行为）。

## 0001-Q — G00C-2/G00C-3 的五处裁决（native 日志脱敏、PeerInfo.PID、凭证语义、嵌套 module、探针退出码）

- **依据**：G00C-2/G00C-3 的交付报告与 `evidence/G00C-2.md`、`evidence/G00C-3.md`；主控独立复跑：
  peercred 探针 12/12 `ok`、退出码 0；hygiene 探针 5 s 负载 `stdout_bytes=0`、`stderr_bytes=999`（与报告一致）、
  `bound_ok=true`、`transcript_not_leaked=true`、IPC 38/38 帧完整。设计侧依据为 `Voxkite-design/docs/SECURITY.md`
  §日志脱敏 与 `Voxkite-design/AGENTS.md`（"不输出原始音频、文本、令牌、ticket 或本机敏感路径"）。
- **决定**：
  - **native 日志必须脱敏**：上游 `GetVadModelConfig` 会把模型文件的本机绝对路径（含用户名，如
    `/Users/<user>/Library/Caches/voxkite/models/silero-vad/silero_vad.onnx`）直接写到进程 fd 2，绕过 slog。
    因此 **worker 的日志在进入任何日志 sink 之前必须脱敏**（用户主目录替换为固定占位符），且不得记录识别文本、
    音频内容、令牌、ticket；错误日志只记固定错误码，不记含路径的原始错误串。该要求已写入 **G14-1**（supervisor 转发
    worker 日志处）与 **G13-3 / G13-4**（worker 自身日志）的任务书，并要求有正则断言测试（不含用户名与主目录绝对路径）。
    暂不新建 `docs/SECURITY.md`（实现侧），待 G17-1 的脱敏 middleware 一并落地。
  - **`PeerInfo.PID` 只在真实连接 socket 上可信**：实测 `LOCAL_PEERPID` 在 socket pair 上返回建 pair 的进程
    （89148）而非对端（89149）；真实连接 socket 上才返回对端 pid。已由主控在 `pkg/protocol/ipc/transport.go`
    的 `PeerInfo.PID` 文档注释中写明，并规定**访问判定必须以 UID 为准，不得依赖 PID**。
  - **凭证语义**：产品采用 `LOCAL_PEERCRED`（真实 uid），比 `getpeereid`（有效 uid）更严格，当前行为正确；
    setuid 对端当前不支持，若将来允许需另开 ADR 明确采用哪一套语义。
  - **产物形态**：`experiments/packaging/` 是独立嵌套 module（`replace github.com/ipadroid/voxkite => ../..`），
    主模块 `go.mod`/`go.sum` 未被修改，`make check` 不覆盖这两个探针；其验证由 evidence 中记录的实际运行输出承担。
  - **探针退出码修正（主控直接修改）**：peercred 探针在不支持对端凭证的平台（`!darwin`）上运行零项检查却退出 0，
    会被读成"通过"。现在该路径退出 3；macOS 行为不变（12/12、退出码 0），`GOOS=linux` 仍可编译。
- **未验证 / 解除条件**：Linux `SO_PEERCRED` 与 Windows 进程令牌 SID 未实测（`peercred_other.go` 仅为占位并如实报错）；
  "另一个用户"场景是模拟的（`ExpectedUID = os.Getuid()+1`），解除条件是用 `sudo -u <other>` 跑一次跨用户变体；
  setuid 对端未验证；日志有界性只覆盖 VAD + SenseVoice 一组调用，Kokoro（G23）与流式 ASR（G25）未测，
  逐帧一条日志的洪泛极端情况未构造；未逐字节比对音频样本是否出现在日志里；未测多会话并发时的日志总量。
- **影响**：`runtime/worker/supervisor.go`（G14-1）、`internal/workerhost`（G13-3）、`cmd/voxkite-worker`（G13-4）、
  `tests/integration/worker`（G16-1）、`docs/RELEASE.md` 与签名公证（G27）。

## 0001-R — G14-1/G15-1 的裁决（pending map 键、错误码边界、熔断到期、依赖方向、DEGRADED 参数、合并位置、OVERLOADED 边界）

- **依据**：G14-1/G15-1 的交付报告与 `evidence/G14-1.md`、`evidence/G15-1.md`；主控验收：合并后 `make check` 退出码 0，
  `runtime/worker` 36 用例、`internal/segmenter` 34 用例（17 新 + 17 既有）`-race` 全过；主控临时禁用 `redactLog` 后
  `TestSupervisorRedactsTheHomeDirectoryInTheLogOfTheWorker`、`TestRedactLogHidesTheUser`、
  `TestLogSinkRedactsAndBoundsTheLog` 如期 FAIL（测试用的是真实 native 日志格式），确认脱敏断言有效。
  设计侧依据：`Voxkite-design/docs/WORKER.md`、`docs/SCHEDULER.md`、`docs/AUDIO-PIPELINE.md`、`docs/SECURITY.md`。
- **决定（G14-1）**：
  - **pending map 按 `request_id` 建、`Cancel` 按 `session_id`**：接受。一个 session 可有多个在飞请求（分段解码），
    取消 session 必须终结该 session 的全部 pending。
  - **错误码边界**：被取消的任务 → `CANCELED`；单任务 deadline 到期 → `DEADLINE_EXCEEDED`；
    worker 崩溃 / 被杀 / 连接断开导致的其他任务 → `WORKER_LOST`；无可用 worker → `UNAVAILABLE`。
    不得自动重放已接收的实时音频。
  - **熔断到期语义**：打开 30 s 后关闭并允许下一次重启尝试，这**就是**设计文档的"下一次探测后关闭"，无需改实现。
  - **脱敏范围**：只覆盖用户主目录与用户名（主目录 → `$HOME`、用户名 → `$USER`）；主目录之外的绝对路径不替换。
    记为已知局限：若 G00C / G27 发现新的敏感路径形态，须扩展 `redactLog` 并补断言。
  - **新增公共 API**（`Supervisor`/`Options`/`Spec`/`Process`/`Spawner`/`State`）：命名接受；G14-2 在其上实现 `speech.Runtime`。
  - **未接入 uds / namedpipe**：本任务只实现 stdio（父进程持有管道）。接入 uds 需先定"谁 listen 谁 dial"的契约，
    属 G14-2 / G16-1 的前置，尚未裁决。
- **主控直接修改（G14-1 收尾）**：`runtime/worker/doc.go` 的占位包注释已更新为真实说明；`supervisor.go` 中 5 处
  `docs/WORKER.md` 指向实现仓库中**不存在**的文件，已改为 `Voxkite-design/docs/WORKER.md`。evidence 文件作为历史记录不改。
- **决定（G15-1）**：
  - **允许 `internal/segmenter` 依赖 `internal/scheduler`**（仅消费 `AdaptiveState` 枚举）。硬约束：
    **`internal/scheduler` 不得反向引用 `internal/segmenter` 的类型**；若将来必须如此，先把状态枚举移到中立包并另开 ADR。
  - **DEGRADED 的 silence_end 倍数**暂由 `segmenter.AdaptiveConfig` 提供（默认 2×）；**暂不改 `internal/config` 的配置契约**，
    待 G00B 实测校准后再决定是否加字段（加字段属主控裁决）。
  - **合并位置**：接受 segmenter 侧"推迟切点"的口径 —— 满足设计的"不因每次短停顿产生新任务""只合并未提交区间"
    "仍保留 max_segment""不修改已 final 文本"。**未实现**队列侧对"已产生但未入队的相邻片段"再合并，停顿音频会并入段内；
    若 G00B / G16 显示需要队列侧合并，另开任务。
  - **OVERLOADED**：本任务只拒新音频（`BACKPRESSURE`，retryable，**不消费该帧**、不静默丢样本），符合
    "不静默丢样本、不无限缓存、已准入任务继续排空"。**"拒绝新会话"以及 WS 结束会话 / REST 429 + Retry-After 属
    session / API 层（G17 / G18）**，不在本任务范围。
  - **未接入 pipeline**：`AdaptiveController` 目前是独立组件，`internal/pipeline` 仍直接使用 `segmenter.Segmenter`。
    已新增后续任务 **G15-3** 负责接入与端到端联动。**在 G15-3 完成前，不得声称自适应切片已在产品路径上生效。**
- **未验证 / 解除条件**：`execSpawner` 的真实 spawn / kill / reap 未对真实进程跑过（属 G16-1）；
  fake child 的 hang 是"不回答"而非真卡在 native 调用里；heartbeat 的 miss 在下一个 tick 判定，最多晚一个 tick（5 s）；
  DEGRADED 的 2× 无权威数值；合并段可能带尾部静音（与 ADR 0001-H 的强制切分同源）。
- **影响**：`runtime/worker`（G14-2、G16-1）、`internal/pipeline`（G15-2、G15-3）、`internal/config`（G00B 校准后）、
  `server/*`（G17 / G18 的 OVERLOADED 语义）。

## 0001-S — G13-3 的裁决（pending 超限码、transcribe.begin、model.* 可选接口、session UUID、heartbeat 归属、teardown 排空）与脱敏补齐

- **依据**：G13-3 的交付报告与 `evidence/G13-3.md`；主控验收：范围仅 `internal/workerhost/` + evidence、0 冲突；
  合并后 `make check` 退出码 0；31 个用例 `-race` 全过（主控补 2 个脱敏用例后 33 个）；
  `GOOS=windows/linux/plan9` 均可编译；无 `TODO`/`FIXME`/`panic`；忽略错误仅在清理与回滚路径。
  设计侧依据：`Voxkite-design/docs/WORKER.md`、`docs/SECURITY.md`、`voxkite/contracts/wire.md`。
- **决定**：
  - **pending 超限用 `BACKPRESSURE`**：接受。`WORKER.md` 只规定"最大 pending 64"，未冻结错误码；
    `BACKPRESSURE` 是 retryable，与 `pkg/protocol/ipc` 有界发送队列的口径一致。
  - **`transcribe.begin` 按 `session.create` 处理**：接受。`contracts/wire.md` 只写"文件通过同样 PCM session/finish
    传输，不传任意路径"，**未冻结 payload**；当前实现与该括注一致。**待办**：payload 需在 `contracts/wire.md` 冻结
    （属契约变更，由主控执行），并同步 G19-1 / G19-2。
  - **`model.list/load/unload/status` 依赖可选接口 `ModelController` / `ModelLoader`**：`speech.Runtime` 当前不实现，
    一律回 `UNSUPPORTED`。接受：workerhost 不得绕过 runtime 自行管理模型；要支持须先扩展 `pkg/speech`（主控裁决）。
  - **session UUID 由 workerhost 生成**：接受。`pkg/protocol` 要求 `session_id` 为 UUID，embedded 的 `sess-N` 不上线。
  - **heartbeat"连续 3 次判不健康"属 G14-1**：workerhost 只计数、不杀连接。接受。
  - **音频格式限制 PCM16 / 单声道 / 16 kHz**：与 ADR 0001-O 一致（尚无会话音频到检测采样率的重采样）。
  - **teardown 排空已入队帧**：`ipc.Conn.Close()` 会丢队列帧，workerhost 在关闭前排空作为补偿。记为已知机制；
    若 G16-1 显示仍有遗漏，应回到 G13-1 评估是否让 `Close` 自身排空。
- **主控直接修改（脱敏补齐）**：workerhost 的 `Redactor` 原先只替换主目录，**主目录之外含用户名的路径**
  （如 `/tmp/<user>/run/worker.sock`）会进入日志，违反 `docs/SECURITY.md`"禁止记录含用户名的本机路径"，
  且与 supervisor 的 `redactLog`（主目录与用户名都替换）不一致。现在用户名作为**完整路径元素**时也替换为 `$USER`；
  更长的元素（`/tester2`）与消息中的普通词保持不变。新增两个用例；主控临时禁用该替换后
  `TestTheRedactorReplacesTheNameOfTheUserOutsideTheHome` 如期 FAIL，确认断言有效。
- **未验证 / 解除条件**：未跑 native（fd 层重定向只用普通写入验证）；Windows RID 比对仅编译验证；
  "另一个用户"是假 peer 模拟（解除条件：`sudo -u <other>` 跑一次跨用户变体）；`model.*` 全部 `UNSUPPORTED`。
- **影响**：`cmd/voxkite-worker`（G13-4）、`runtime/worker`（G14-2）、`tests/integration/worker`（G16-1）、
  `contracts/wire.md`（`transcribe.begin` payload 待冻结）。

## 0001-T — G04-4 的裁决（AudioFrame.StartSample 的归属、套件复用边界、未观测的 partial、RESOURCE_EXHAUSTED 未复现）

- **依据**：G04-4 的交付报告与 `evidence/G04-4.md`；主控验收：范围仅 `tests/contract/` + evidence（`.gitkeep` 已删除）、
  0 冲突；合并后 `make check` 退出码 0；无 `TODO`/`FIXME`/`panic`、无忽略错误；可复用套件在 `contract.go`，
  embedded 接线只在 `embedded_test.go`。**主控独立验证套件有效性**：把 `internal/pipeline` 换回修复前的版本后，
  套件的 `ChunkLengths` 三个变体（100 / 1543 / 1600 样本）如期 FAIL
  （`the detection frame 1536..2048 does not fit the chunk`），确认套件真的接线而非空跑。
- **决定**：
  - **`AudioFrame.StartSample` 对 `Session.Feed` 无效**：会话拥有自己的时间线，按**已准入样本**编号；
    权威值是 `audio.accepted` 事件的 `AcceptedSamples`，需要检测空洞的调用方拿自己的计数与它比对。
    已在 `pkg/speech` 的 `AudioFrame` 注释中写明（主控直接修改），并说明 `audio.DecodeFrame` 与合成流按原值使用、
    承载多会话的传输层在调用 `Feed` 前自行校验 seq/offset。
    理由：设计要求"server 逐帧 admission，`audio.accepted` 累计样本数"；若改为严格校验，
    "始终传 0"的调用方会全部失败，属破坏性契约变更。
  - **套件复用边界**：套件只断言 `speech.Runtime` 契约，不得依赖 embedded 内部符号。worker（G14-2）与
    remote（G19-2）复用时若个别断言与其口径冲突，先报告再裁决，**不得在套件里开后门或弱化断言**。
  - **`transcript.partial` 未观测**：embedded 尚无 preview（G15-2）。"慢消费者"当前只验证 final 不丢；
    G15-2 落地后必须补 partial 的丢弃/合并断言。
  - **`RESOURCE_EXHAUSTED` 的真实路径未复现**：mock 无法稳定构造"取消与解码归还 lease"的竞态，
    当前只由桩单测覆盖"套件如何处理该错误码"。**不得声称已验证真实路径**；解除条件是 G16-1 的真实 worker 集成。
- **观察到但未复现**：`make check` 中 `pkg/protocol/ipc` 出现过一次 flake（该包单独 `-race` 连跑 6 次全 ok，
  主控复跑 5 次全 ok）。记为待观察，既不当作通过也不当作失败。
- **影响**：`pkg/speech`（注释）、`tests/contract`、`runtime/worker`（G14-2）、`runtime/remote`（G19-2）、
  `internal/pipeline/preview.go`（G15-2）、`tests/integration/worker`（G16-1）。

## 0001-U — G13-4 的裁决（mock-only 口径、fd 保存顺序、跨平台缺口）与 workerhost 重复 session.created 的修复

- **依据**：G13-4 的交付报告与 `evidence/G13-4.md`；主控验收：范围仅 `cmd/voxkite-worker/` + evidence、0 冲突；
  合并后 `make check` 退出码 0；26 个用例 `-race` 全过；`GOOS=windows/linux` 可编译。
  **主控独立冒烟真实二进制**：默认（无 `--mock`）退出码 3、stdout 0 字节、stderr 明确点名 G06-3；
  `--mock` 下 stdin 立即 EOF 后退出码 0、synthetic 警告走 stderr、stdout 0 字节。
- **决定**：
  - **DONE (mock-only)**：真实识别路径被 **G06-3**（sherpa Silero VAD native adapter）阻塞。
    默认配置必须清晰失败（`UNSUPPORTED` + 非 0 退出码），**只有显式 `--mock` 才能起服务**，
    且 mock 结果必须带 synthetic 标记；**不得用 mock 冒充 native**。
  - **fd 保存顺序**：`workerhost.RedirectNativeLogs` 的语义是替换**进程级** fd 1/2，因此调用方必须先
    `dup` 保存自己需要的 fd。worker 先保存 fd 1/2，再用保存的 fd 1 承载帧、保存的 fd 2 承载日志。
    接受该做法，并把它记为 `RedirectNativeLogs` 的调用约定。
  - **mock 开关**：`hello_ack.capabilities` 广告 `synthetic`；配置文件写 mock 而命令行未显式开启时回 `INVALID_ARGUMENT`。
  - **路径穿越校验**覆盖 flag、配置与环境变量（catalog / cache / 模型标识符）。
- **主控直接修改（修复 G13-3 的缺陷）**：G13-4 验收时发现 `internal/workerhost` 对一次 `session.create`
  会发出**两个** `session.created`——命令处理器显式应答一个带 `request_id` 的信封，`forwardEvents` 又把
  runtime 事件流里的 `session.created`（非终态事件）转发了一次。`contracts/wire.md` 规定"每 command 一次 ack/error"。
  现在转发器丢弃 runtime 的 `session.created` 且**不消耗序号**，命令的应答保留会话的第一个序号。
  新增 `TestTheHostAnswersOneCreatedEventPerCreate`；主控临时去掉该丢弃后该用例如期 FAIL
  （`the host delivered 2 created events for one session.create, want 1`）。原有测试用 `nextEnvelopeOfType`
  只取第一个匹配，因此没有断言数量，缺陷因此漏过。
- **未验证 / 解除条件**：native 构建、真实 native 库的 fd 级效果、FD 计数、与真实 supervisor（G14-1）的对接
  均未实测（属 G16-1）；**非 unix 平台 worker 启动即 `UNSUPPORTED`**（G13-3 的 fd 重定向只在 unix 实现），
  Windows 需先补 fd 重定向或改用其它机制。
- **影响**：`cmd/voxkite-worker`、`internal/workerhost`（G14-2 / G16-1 依赖其帧序列）、
  `providers/sherpa/vad_native.go`（G06-3 解除 mock-only）。

## 0001-V — G14-2 裁决：worker runtime adapter
- **依据**：G14-2 交付 `runtime/worker/client.go`（IPC 客户端：pending map 按 `request_id`、请求恰好终结一次、按 `session_id` 取消、事件转 `speech.Event`、音频帧发送）与 `runtime/worker/runtime.go`（`speech.Runtime`/`speech.Session`）；主控复跑 `make check` exit 0、`go test -race ./runtime/worker/...` 59 用例全过（0 FAIL），范围仅 `runtime/worker/**` + evidence。
- **决定**：
  1. **pending 超限错误码统一为 `RESOURCE_EXHAUSTED`**（`Client.Call` 与 `Client.CancelSession`）。原实现用 `BACKPRESSURE`，与 `Supervisor.Call` 不一致；`BACKPRESSURE` 在本仓库专指 `pkg/protocol/ipc` 发送队列满（`conn.go`），是 `feedChunk` 唯一重试的码，语义不得混用。两码均 retryable，HTTP 同映射 429，调用方行为不变。
  2. **`Capabilities.Mode` 由适配器改写为 `"worker"` 是正确的**：`pkg/speech/runtime.go` 的契约注释即 `"embedded"`、`"worker"`、`"remote"` 三选一，调用方看到的是 worker 适配器而非 worker 内部的 embedded runtime。
  3. **`transcribe.begin` 仍按 `session.create` 处理**，`contracts/wire.md` 的 payload 冻结仍是主控待办（延续 ADR 0001-S）。
  4. **新增任务 `G14-3`**：`Supervisor` 未暴露连接，`Runtime` 的 `Connector` 接缝只能自建连接并自行 hello，而 `Supervisor` 已持有 `*ipc.Conn` 并已完成握手——直接叠加会二次包装 `ipc.NewConn` 且重复 hello。`G14-3` 负责新增 `Supervisor.Conn()` 与 `RuntimeOptions` 的可选 `Conn`/`Generation`，跳过二次握手；这是 `G16-1` 的前置。
- **影响**：G14-2 判 DONE（不含真实 worker 集成，那属 G16-1）；uds/namedpipe 归属仍未裁决；`runtime/worker/doc.go` 包注释仍只描述 supervisor 一侧，留给 G14-3 一并更新。回归有效性已验证：把 pending 超限码改回 `BACKPRESSURE` 后 `TestTheClientRefusesMoreRequestsThanTheLimit` FAIL（`failed with "BACKPRESSURE", want "RESOURCE_EXHAUSTED"`）。

## 0001-W — G17-1 裁决：HTTP 中间件层

- **依据**：`evidence/G17-1.md` 的「需主控裁决」5 项；`Voxkite-design/docs/SECURITY.md`、
  `Voxkite-design/docs/API.md`（请求处理顺序 Host → 认证与 scope → Origin → 业务；错误映射表）。
- **决定**：
  1. **421 的错误码**：**不新增** `speech.Code`。设计错误映射表对「Host 不匹配」只给了状态码
     421，没有给码；`speech.Code` 是封闭集合，新增码要同时改 `pkg/speech`、`contracts/wire.md`
     与 OpenAPI，收益不抵契约面扩大。421 的错误体沿用 `INVALID_ARGUMENT`（`host.go`），
     状态码由 `HostAllowlist` 显式写 421。已知不对称：`statusForCode(INVALID_ARGUMENT)` 是 400，
     `codeForStatus(421)` 是 `INVALID_ARGUMENT`——本层从不依赖这两个函数的往返。
  2. **scope 不隐含**（admin 凭证访问 inference 端点 → 403）：**保持**。`SECURITY.md` 写的是
     「admin 与 inference scope 分离」。需要同时到达两类端点的凭证，由签发方授予两个 scope。
  3. **Origin 默认端口归一**（`https://a` 与 `https://a:443` 同源）：**保持**，作为对
     `API.md`「精确匹配 scheme+host+port」的补充说明。按 RFC 6454，缺省端口就是 scheme 的默认
     端口，两者是同一个 origin；浏览器在 `Origin` 头里从不写默认端口，不归一会让写
     `https://a:443` 的运维配置永远匹配不上。归一只折叠 scheme 的默认端口，不会让两个不同的
     origin 变相等。
  4. **CORS 预检位置**：`RequireScopes` 放行预检、由 `RequireOrigin` 应答（204/403）：**保持**。
     浏览器预检不带凭证，若认证层拦截预检，CORS 整体失效；这与 `API.md` 的次序兼容，因为
     Host 校验仍在最外层。
  5. **错误文案**：`host not allowed`、`missing or invalid credentials`、
     `origin not allowed`、`insufficient scope`、`request body too large` **不冻结为契约**。
     契约是 `code` + HTTP 状态；文案是诊断文本，但必须遵守既有规则：**固定短句、绝不回显被拒
     输入、绝不携带凭证/ticket/转写/音频/本机路径**。
- **主控修正（`origin.go`）**：交付版的 `parseOrigin` 注释称端口「按数字比较」，实现
  `normalizePort` 却返回原字符串，导致两个缺陷：① `https://a:0443` 与 `https://a:443` 不等价；
  ② 形如 `http://localhost:abc` 的**非数字端口可以解析并自我匹配**（实测返回 200）。
  已改为：端口必须全是十进制数字且在 1..65535，否则该 origin 直接判为不可解析（配置项与请求值
  同此规则）；规范化后按数字比较并折叠 scheme 的默认端口；`host:`（冒号后无端口）判为畸形。
  新增 `TestThePortOfTheOriginIsComparedAsANumber` 与 `TestAMalformedPortNeverMatches`。
- **回归有效性**：把 `origin.go` 还原为交付版后，两个新用例失败
  （`the status is 403, want 200`；`the origin "http://localhost:abc" got the status 200, want 403`），
  还原修正后 `ok`。修正后 `server/middleware` 共 53 个用例通过，仓库根 `make check` 退出码 0。
- **影响**：`server/middleware` 是 G17-2/3/4 与 G18-1/2 的前置；本层不接线端点。
  已知遗留：`codeForStatus(404)` 映射为 `MODEL_NOT_FOUND`，仅用于请求日志，路由 404 的
  语义由 `server/httpapi`（G17-2）决定后再校正；`X-Forwarded-*` 一律不读，可信反代未实测；
  `pkg/protocol/ipc` 的既有 flake（ADR 0001-T）在本次 `make check` 中未复现。

## 0001-X — G06-3 裁决：Silero VAD native adapter

- **依据**：`evidence/G06-3.md`；`voxkite/docs/native-contract.md` §3/§4；`pkg/vad/spi.go`；
  ADR 0001-D；主控复跑（native 59 用例 PASS / 0 FAIL / 0 SKIP，真实模型）。
- **决定**：
  1. **SPI 注释张力**：`pkg/vad/spi.go` 原写「调用另一条路径的方法返回 `speech.ErrUnsupported`」，
     与冻结的 `native-contract.md` §3（映射了 `Process`）和 §4（Silero 的 `custom` 模式用
     `Process`）冲突——能力表 `NativeSegmentation=true`，按原注释 `Process` 必须报
     `UNSUPPORTED`，custom 模式就无法实现。已把注释改为：**会话必须实现其能力选中的路径，
     可以两条都实现；调用未实现的那条路径返回 `speech.ErrUnsupported`**。只改注释，接口不变。
  2. **`providers/sherpa/doc.go`** 的「VAD 与 TTS adapter 由后续任务添加」已过期，改为写明
     `vad_native.go` / `vad_stub.go` 的分工；TTS 仍标注为后续任务。
  3. **接线不在本任务范围**：`cmd/voxkite/environment.go`、`cmd/voxkite-worker/environment.go`、
     `examples/transcribe/main.go` 的 `sherpaDetector()` 仍返回 `CodeUnsupported`。
     **新增 `G06-4`** 承接接线；`G13-4` / `G10-2` 的 mock-only **尚未解除**，
     `G16-1` 的依赖同步加上 `G06-4` 与 `G14-3`。
- **主控修正（`vad_native.go`）**：
  1. **尾窗搬移是 O(n²)**：`dropWindow` 每消费一个窗口就 `copy` 整个尾部。实测 10 分钟音频
     （9,600,000 样本 / 18,750 窗口）单次 `Feed` **37.66s**；改为游标 + 每调用压缩一次
     （`dropConsumed`）后 **3.37s**（剩余为真实模型推理）。新增
     `TestNativeVADProcessConsumesManyWindowsInOneCall` 守住帧数、偏移与尾窗结转。
     该用例在交付版上也能通过——缺陷是性能不是正确性，证据是上面两个实测耗时。
  2. **`Process` 在 `Flush` 之后不拒绝**（`Feed` 拒绝）：已补齐同样的 `INVALID_ARGUMENT`，
     避免向已 flush 的 detector 继续喂音频。新增 `TestNativeVADProcessAfterTheFlushIsRefused`；
     回归有效性：去掉该检查后用例失败（`returned 1 frames, want an error`），还原后 `ok`。
- **影响与局限**：每 session 各自加载一次 ONNX 模型（未测耗时）；`Flush` 后不足一窗的尾巴被
  丢弃（未验证影响）；仅 macOS amd64 实测，arm64 / Linux / Windows 未验证；`custom` 路径
  未端到端跑；`Process` 与 `Feed` 混用仍由调用方保证（SPI 只要求选中一条路径）。

## 0001-Y — G06-4 裁决：Silero VAD 接入组合根

- **依据**：`evidence/G06-4.md`；主控复跑（`gofmt`/`go vet` 干净、`go test ./cmd/... ./examples/...`
  与 `-tags native` 两侧 ok、仓库根 `make check` 退出码 0）；ADR 0001-M、0001-X。
- **决定**：
  1. **配置映射**：`vad.threads` → `NumThreads`；`vad.max_segment` → `MaxSegmentSeconds`
     （向上取整，provider 的上限永不长于配置要求；0 交给 provider 默认 30）；**device 不新增配置键**
     （v1 只有 CPU，传空由 provider 归一）。阈值 / `min_speech` / `silence_end` / `pre_roll` 是**会话级**
     `vad.VADConfig`，由 `internal/pipeline` 从同一份配置构造，适配器里会话值优先——组合根不传。
  2. **三处各复制一份 `sherpaVADOptions` / `maxSegmentSeconds`**：三个是独立的 `main` 包，不为此
     新增 `internal` 共享（会越界）。重复可接受，注释已写明。
  3. **失败时点从「组合期」移到「模型加载期」**：接受。`voxkite transcribe` 默认配置下错误由
     `UNSUPPORTED`（退出码 3）变为 `MODEL_NOT_FOUND`（退出码 1）；`doctor` 的 native 构建退出码
     3 → 1；worker 现在能启动并完成握手。**没有任何路径会假装成功**——非 native 构建仍由 stub 的
     `Load` 报 `UNSUPPORTED`。
  4. **测试按 build tag 拆分**（ADR 0001-M）：主控在 `main` 上实测确认
     `TestDoctorReportsTheProviders` 在 `-tags native` 下**基线即失败**
     （`the code of the recognition model is "MODEL_NOT_FOUND", want UNSUPPORTED`），
     属既有坏测试；G06-4 拆成 `doctor_native_test.go` / `doctor_notnative_test.go` 后两侧都通过，
     是修 bug 而不是掩盖回归。
  5. **mock-only 阻塞解除**：`G13-4` / `G10-2` 的 mock-only 在接线层已解除。**残留缺口**：
     真实模型的端到端接线证据只有 `cmd/voxkite`；worker 与示例只到「构建出
     `*sherpa.VADProvider` + 选项映射正确」。
- **范围偏差（接受）**：除任务书列的 `environment.go` 外，还改了同包的 `cli_test.go`、
  `main_test.go`、`e2e_test.go`（`todo.md` 口径是「及测试」；它们断言接线前的行为，不改则
  `make check` 过不了）。未触碰 `todo.md`/`done.md`/`AGENTS.md`/`Makefile`/`go.mod`/
  `pkg/**`/`internal/**`/`providers/**`/`docs/**`。
- **影响**：`G16-1` 的前置只剩 `G14-3`。`COMPATIBILITY.md` 的 `silero-vad` 行已补 G06-3/G06-4。

## 0001-Z — G14-3 裁决：Supervisor 与 Runtime 的连接交接

- **依据**：`evidence/G14-3.md`；主控复跑（`gofmt`/`go vet` 干净、`go test -race` 64 PASS /
  0 FAIL / 0 SKIP、无 `TODO`/`FIXME`/`panic(`）；范围仅 `runtime/worker/{supervisor,runtime}.go`
  与测试 + evidence，0 冲突；ADR 0001-U、0001-V。
- **决定**：
  1. **连接所有权**：`Supervisor.Conn()` 把连接**交给**调用方——supervisor 停止读帧（唤醒
     ping 让阻塞的 reader 带着那一帧退出），之后**调用方是唯一读者**；`Runtime` 借来的连接
     由所有者关闭，`Runtime.Close()` 只结束自己的请求与事件流（`detachClient`），不关连接。
     接受。单一读者是正确性前提，两个读者会互相偷帧（evidence 记录了变异回归：两个读者时
     用例 90.7s 超时 FAIL）。
  2. **交接后 supervisor 心跳停止**：接受为**交接的固有代价**——交接后 supervisor 不再是
     该连接的权威，worker 挂起（不回 pong 但进程还在）时只有进程死亡能被发现。
     **不新增**「借用方可请求 supervisor 重启 worker」的接口；`G16-1` 在真实管道上复核后，
     若确有需要再单独立项。
  3. **交接丢一帧**：唤醒 reader 的那一帧（正常是 pong）由 supervisor 读走。接受：交接发生在
     握手刚结束、worker 空闲时，worker 主动发帧即违反协议。
  4. **`detachClient` 与 `Client.Close` 语义重复**：暂留 `runtime.go`（`client.go` 不在本任务
     范围）。记为**待办**：`client.go` 下次演进时把「不关连接、只结束请求与事件流」并入
     `Client`，删除 `detachClient`。
  5. **交接失败的中间态**（ping 失败或超时）：`handedOver` 已置位、读 goroutine 可能仍在读，
     `Conn()` 报错且不交出连接，但 supervisor 已停止服务该 worker（心跳与 `Call` 都不可用）。
     接受为**已知降级态**，无专门用例；解除条件是 `G16-1` 在真实 `os.Pipe` 上复核后决定
     是否补「交接失败则杀掉 worker，让 `run()` 重启」的恢复路径。
- **错误码**：supervisor 未就绪/已停止/连接失效 → `UNAVAILABLE`；交接唤醒超时 →
  `DEADLINE_EXCEEDED`；`Conn` 与 `Generation` 只给其一、或 `Conn` 与 `Connector` 同时给 →
  `INVALID_ARGUMENT`；pending 超限仍为 `RESOURCE_EXHAUSTED`（ADR 0001-V），未引入 `BACKPRESSURE`。
- **影响**：`G16-1`（Worker P2 gate）的前置 `G13-4`、`G14-2`、`G14-3`、`G05-1`、`G06-3`、
  `G06-4` **全部满足**。真实 worker 二进制、真实 spawn/kill/reap、真实管道上的阻塞读与取消
  语义均未实测，属 `G16-1`。

## 0001-AA — G18-1 裁决：WebSocket 一次性 ticket

- **依据**：`evidence/G18-1.md`；主控复跑（`gofmt`/`go vet` 干净、`go test -race` 28 PASS /
  0 FAIL / 0 SKIP、无 `TODO`/`FIXME`/`panic(`、`ticket.go` 内无日志与 URL 构造、依赖仅 stdlib +
  `internal/clock` + `pkg/speech`）；范围仅 `server/ws/ticket.go` + 测试 + evidence，0 冲突；
  ADR 0001-C、0001-R、0001-W。
- **主控直接修改**：`server/ws/doc.go` 原写「intentionally contains no logic yet」，G18-1 后已不成立
  （该文件不在任务范围，由主控更新）；`todo.md` 的 `G18-2` 行补上下面第 2、3 条裁决。
- **决定**：
  1. **不导出 `middleware.statusForCode`**：G18-2 需要的只有 ticket 的三种失败
     （`UNAUTHENTICATED`→401、`INVALID_ARGUMENT`→400、`RESOURCE_EXHAUSTED`→429），
     直接用 `middleware.WriteError(w, r, <显式状态>, code, msg)` 即可；为三个码导出一张映射表
     只会扩大契约面并带来漂移风险。若将来确实需要通用映射，再单独立项。
  2. **WS 升级是「bearer 或 ticket」二选一，升级路由不得挂 `RequireScopes`**：
     `RequireScopes` 对任何无 bearer 的请求一律 401，而浏览器升级只带 ticket，会被中间件挡在
     handler 之前——这是**真实的设计冲突**。裁决：**不改中间件契约**；`G18-2` 在 handler 内
     先用注入的 `Authenticator` 判 bearer（CLI / 非浏览器客户端），无 bearer 时回落
     `ws.ParseOffer` + `TicketStore.ConsumeOffer`。Host 校验仍在最外层，Origin 由
     `RequireOrigin` 负责（`Origin: null` 永不接受）。
  3. **ticket 值格式暂不冻结**：`ParseOffer` 接受 16–128 字符的 base64url（签发的恒为 43 字符），
     这是**实现细节，客户端不得依赖**。冻结推迟到 `G18-2` 接线时，由主控把子协议
     `voxkite.v1, ticket.<value>`、握手顺序与 ticket 格式一并写入 `contracts/wire.md`
     （主控核实：`wire.md` 目前**没有** WS 子协议/握手顺序段落，只有「WS 只使用 JSON 控制消息与
     二进制 PCM」一句）。必须在 `G19-1`（remote client）依赖它之前完成。
- **影响**：`G18-2` 的前置 `G18-1` 已满足。已知局限：摘要查找是 map 查找、非常量时间；
  上限 4096 是工程估算、无实测支撑；未做真实服务器或浏览器握手验证；仅 darwin/amd64 跑测试，
  linux/windows 只编译与 vet。

## 0001-AB — G17-2 裁决：REST transcriptions 端点

- **依据**：`evidence/G17-2.md`；主控复跑（`gofmt`/`go vet` 干净、`go test -race` 40 PASS /
  0 FAIL / 0 SKIP、无 `TODO`/`FIXME`/`panic(`）；范围仅 `server/httpapi/{transcriptions.go,
  transcriptions_test.go,doc.go}` + evidence，0 冲突；`Voxkite-design/docs/API.md` 第 14、48 行与
  `docs/SECURITY.md`「隐私与落盘」；ADR 0001-C、0001-R、0001-W。
- **决定**：
  1. **multipart 字段顺序（文本字段必须在 `file` 之前）**：**接受该约束**。理由：runtime 需要
     model 才能消费音频，流式 body 不可回读；`API.md` 第 48 行明确要求「不整体物化文件」且
     「内存占用**与上传大小无关**」，因此**否决「有界内存缓存」**（会随上传大小增长）；
     `SECURITY.md` 允许 multipart 临时落盘，但要求**明确开关 + owner-only 目录 + 退出/错误清理 +
     retention**，属新功能，不在本任务内顺手加。`API.md` 第 14 行只承诺「OpenAI Audio 的子集，
     不宣称全兼容」，故 file-first 客户端被 400 不构成违约。**代价如实记录**：据子 Agent 报告
     OpenAI Python SDK 把 `file` 放在前面，会被 400（该说法**主控未独立验证**）。
     **待办**：若要支持 file-first，需单独立项做「可选临时落盘」并满足上面四项要求。
  2. **`purpose=assessment` 且未显式 `mode`**：按 OpenAPI 的 `mode` 默认值判 **422
     `ASSESSMENT_POLICY`**，不视为 raw。契约要求 assessment 必须 raw 且「服务端不得自动提升
     mode」，把缺省当 raw 等于隐式提升。**保持**。
  3. **429 的 `Retry-After`**：注入点已有，生产路径无可确定时长的来源时**省略**，符合
     `API.md`「可确定时带、不可确定时省略」。**保持**。
  4. **未知路由 404 复用 `MODEL_NOT_FOUND`**：封闭码集里唯一的 404，与中间件日志映射一致
     （ADR 0001-W 已记为已知遗留）。**保持**，待 `pkg/speech` 扩码时统一处理。
  5. **405 用 `INVALID_ARGUMENT`**：**保持**（405 不在契约表内）。**主控直接修改**：
     `middleware.codeForStatus` 原本不认识 405，请求日志会把它记成 `INTERNAL`；已补
     `405 → INVALID_ARGUMENT`，使日志的 `code` 与响应体一致。
- **范围偏差（接受）**：改了同包的 `doc.go`（原写「placeholder … intentionally contains no logic
  yet」），仅注释无逻辑；与 G18-1 的同类处理一致。
- **已核实**：handler 在音频**完整**交给 runtime 后会检查 `file` 必须是最后一个 part，否则 400
  ——**没有静默忽略** file 之后的已知字段。
- **影响**：`G19-1` 的前置 `G17-2` 已满足（还差 `G18-2`）。局限：未做路由装配/`serve` 接线
  （G19-3）、无请求级 deadline（serve 侧）、运行时为 mock-only、linux/windows 只编译与 vet。

## 0001-AC — G16-1 裁决：Worker P2 gate 与它发现的缺陷

- **依据**：`evidence/G16-1.md`；主控复跑（`gofmt`/`go vet` 干净、`go test` 15 PASS / 0 FAIL /
  0 SKIP、无 `TODO`/`FIXME`/`panic(`、无构建产物入库）；范围仅 `tests/integration/worker/` +
  evidence，0 冲突；ADR 0001-T、0001-U、0001-V、0001-Z。
- **验收结论**：`G16-1` **DONE**（识别链路仍 mock-only：worker 以 `--mock` 运行；native 验收与
  uds/namedpipe 矩阵不在本任务范围）。RSS/CPU 实测（`ps -o rss=,time=,%cpu= -p <pid>`）：
  空闲 `6636 KB / 0:00.01 / 0.0%`，会话后 `10168 KB / 0:00.02 / 0.0%`——**mock worker 的数字，
  不可与 native 比**。
- **发现的缺陷（子 Agent 按规则未自行修复，主控已立项）**：
  1. **严重 — `session.finish` 越过仍在排队的音频 → 静默丢音**。主控**读代码独立确认**：
     `internal/workerhost/commands.go` 的 `handleSessionFinish` 直接 `route.sess.Finish(r.ctx)`，
     而 `go r.feedAudio(route)` 是独立协程在排空 `route.audio`，finish 不等队列排空。
     实测喂 96000 样本连跑 5 次**每次都丢**（准入 16000~48000，worker 日志
     `the audio frame was refused code=CANCELED`），而客户端 `Feed` 全部返回「已准入」。
     变异验证（让 finish 等 300 ms → 96000 全准入）锁定根因。**影响**：ADR 0001-T 要求复用的
     contract 套件在 worker runtime 上会失败；这是 P2 gate 的正确性缺口。
     → 新任务 **`G13-5`**。
  2. **交接失败后 supervisor 与 worker 双双不可用且不自愈**（不重启、worker 一直活到 Shutdown）。
     这在**真实 `os.Pipe`** 上确认了 ADR 0001-Z 记录的降级态。→ 新任务 **`G14-4`**。
  3. **交接路径不上报 worker 日志**（`reportWorkerLog` 只在 `terminateWorker` 里）。→ 并入
     **`G14-4`**。
  4. worker 拒绝同连接上的第二次握手（`workerhost: the handshake was already done`）——
     **符合预期**，是「不重复 hello」的正确表现，不算缺陷。
- **决定**：
  1. `tests/integration/worker/defect_test.go` 是**缺陷见证**用例：它断言缺陷被复现
     （`admitted < want`），一旦修好就以「the defect … is not reproduced any more」失败。
     接受，但**这意味着当前 `make check` 依赖缺陷存在**。`G13-5` 必须把它**反转**为
     「全部样本被准入」的断言，**不得删除**。
  2. 集成测试在 worker 二进制构建失败或非 unix 平台时清晰 SKIP，不计入验收。
  3. `pkg/protocol/ipc` 的 UDS flake 本次连跑 6 次**未复现**（ADR 0001-T 维持「未复现」记录）。
- **影响**：`G13-5`（严重）与 `G14-4` 已写入 `todo.md`，**未派发**（等主控指令）。
  局限：只测 macOS amd64；未测 fd / goroutine 泄漏计数；交接只覆盖「worker 不答 ping」一种失败；
  未注入畸形帧验证 fence；uds/namedpipe listen/dial 归属仍未裁决。

## 0001-AD — G13-5 裁决：finish 必须先排空已准入的音频

- **依据**：`evidence/G13-5.md`；主控复跑（`gofmt`/`go vet` 干净、`go test -race ./internal/workerhost/...`
  ok、集成 15 PASS / 0 FAIL / 0 SKIP、`go test ./tests/contract/...` ok、无 `TODO`/`FIXME`/`panic(`）；
  范围仅 `internal/workerhost/{commands,router,session}.go` + 新增 `session_test.go` +
  `tests/integration/worker/defect_test.go` + evidence，0 冲突；ADR 0001-AC（立项）、0001-S、0001-U。
- **决定（接受实现）**：
  1. **封口 + 排空**：`handleEnvelope` 在收到 `session.finish` 时**在 wire 顺序上**先
     `route.sealAudio()`（关闭音频 channel，已入队的帧仍可被泵读完），再异步
     `handleSessionFinish`；后者先 `waitAudio()`（等 `audioDone` 或 ctx 中止）才调
     `sess.Finish`。判据是「客户端 `Feed` 返回成功的样本必须全部进入会话」，**不是等固定时长**——
     实现里没有 sleep / 轮询超时。
  2. **无死锁**：`acceptAudio` 的锁范围被**故意扩大**到覆盖非阻塞发送，使封口与发送互斥
     （否则封口后仍可能入队）；发送带 `default` 分支，**持锁不阻塞**，因此不会死锁。
     序号与起始样本改为**发送成功后**才推进。
  3. **cancel 语义不变**：`close()` = 取消 ctx + 封口，**不排空**——取消是故意的丢弃。
     `handleAudio` 在拒绝码为 `CANCELED`（封口后到达的音频）时**不再**取消会话。
  4. **顺带修好的第二个顺序缺陷**：runtime 可能先返回、而缓冲的 admission / transcript 事件
     尚未转发，导致终态应答早于这些事件。已加 `waitEvents`（等 `eventsDone`）在终态应答前
     排队；并把 `terminalSequence` 改为**按 outcome 判定**
     （`forwardSequence` 记录 runtime 的终态，只有匹配的 command 才能在应答里给终态事件），
     终态事件仍然**恰好一次**。
  5. **见证用例已反转**（主控核对）：`defect_test.go` 由 `admitted >= want` 触发失败
     （断言缺陷复现）改为 `admitted != want` 触发失败，并加断言「恰好 1 个 completed、0 个
     error/canceled」。用例保留未删。这解除了 ADR 0001-AC 记录的「`make check` 依赖缺陷存在」。
- **实测**：真实 worker 进程 + stdio 管道 + mock ASR/VAD：修复前同一用例只准入 16000 样本，
  修复后 96000 全部准入，`session.completed` 恰好一次且是最后一条事件。
- **影响与局限**：`G14-4` 仍在进行。native 模型、跨平台行为、以及整套 contract 在 worker 上的
  运行仍未验证（本次只跑了 `tests/contract` 的现有用例）。小注：`waitAudio` 在中止路径返回
  原始 `ctx.Err()`，由 `sendError` 经 `speech.CodeOf` 映射，未包装成 `speech.Error`——
  可接受，若后续需要更细的码再统一。

## 0001-AE — G14-4 裁决：交接失败后回收并重启 worker

- **依据**：`evidence/G14-4.md`，交付 `214e1f1`，合并 `3f6f607`。主控在交付分支执行
  `go test -count=1 -race ./runtime/worker/... ./tests/integration/worker/...`，两个包均为 `ok`。
  合入包含 G13-5 的 `main` 后，`make check` 退出 0，worker 单测和集成测试的竞态检测分别耗时
  4.400s 和 9.446s。八个交接相关用例在 `main` 上以 `-count=3 -race` 重跑，两个包均为 `ok`。
- **交接**：每个 generation 只有一个 `Conn()` 调用能取得读权。监督循环停止心跳，发送独立 ping，
  等原读者收到匹配请求 ID 和 generation 的 pong 并退出，再交出连接。EOF 或写失败返回
  `UNAVAILABLE`，等待超时返回 `DEADLINE_EXCEEDED`。失败后回收旧进程、关闭连接并等待旧读者退出，
  再进入既有退避与熔断流程。真实 stdio 集成用例确认旧进程已回收，新进程完成一次 hello 后可服务请求。
  此项关闭 ADR 0001-Z 第 5 项和 ADR 0001-AC 的交接失败恢复缺口。
- **日志**：无论交接是否成功，监督循环都在回收 worker、排空 stderr 后汇总一次日志，沿用
  64 KiB 缓冲及 `$HOME`、`$USER` 脱敏。集成用例确认交接后的真实 worker 错误可以上报。
- **范围与局限**：接受更新 `tests/integration/worker/handover_test.go`，将原先复现无法恢复的用例
  改为断言自动恢复。真实进程在 macOS amd64 上通过 stdio 验证，ASR/VAD 使用 mock。native 模型、
  其他平台和传输，以及成功交接后的进程挂起探测均未验收。另观察到 `Runtime.NewSession` 直接将
  `createSession` 的 `*workerSession` 转为 `speech.Session`，错误路径可能得到含 nil 指针的接口值，
  该问题记录于 `evidence/G14-4.md`。

## 0001-AF — G15-3 的过载排空恢复

原状态机依靠完成段提供连续恢复样本。OVERLOADED 拒绝新音频，重任务排空后可能没有机会再完成一段，从而长期拒绝重试。

- 新的准入观察先执行现有资源升档规则。处于 OVERLOADED 且已满足 `min_dwell` 时，使用同一次调度器快照确认没有有效排队或仍在运行的重任务，积压和排队年龄均为零，并要求此时的全局缓冲占用低于 `buffer_util_recover_degraded`。满足条件时允许一次 OVERLOADED → DEGRADED，记录固定原因 `idle_recovery`。
- 此分支重置进入过载前的连续 RTF 升档计数，保留调度器 EWMA。DEGRADED 继续关闭预览，恢复至 NORMAL 依照现有规则等待满足水位的真实完成段和最短停留时间。已有的完成段恢复仍可从 OVERLOADED 降档。
- 快照描述观察时的重任务状态。实际音频准入仍须通过已有预算和调度器限制。过载期间的重试由调用方发起，无后台探测。准入接线、默认生效和真实性能分别验收。

## 0001-AG — G25-1B 前置裁决：ASRStream 的可选 partial 扩展
- **依据**：`pkg/asr.ASRStream` 只表达"已闭合段"的结果（`DecodeAvailable`）与终态（`Finish`），没有任何通道能表达"未闭合段的临时文本"；而 `Voxkite-design/docs/CORE-SDK.md` 要求真流式会话能产出增量 partial，`internal/session.Sink` 已有 `Partial`。
- **决定**：在 `pkg/asr` 增加**可选**扩展接口 `PartialStream`（内嵌 `ASRStream`，新增 `Partial(ctx) (SegmentResult, error)`）。不改动 `ASRStream` 任何方法签名，不新增必选实现；调用方必须 type-assert，缺失即"无 partial 能力"，不得当作错误。`DecodeAvailable` 语义不变：只返回已闭合段。
- **影响**：`G25-1B` 的在线 provider 适配层实现该接口；`G25-1` 的 online pipeline 依据它发 `transcript.partial`。离线模型（SenseVoice）不受影响。既有实现与测试无需修改。

## 0001-AH — G24-1 裁决：分段顺序合成与 provider 限额
- **依据**：`Voxkite-design/docs/TTS.md` 要求按段落/句子及 provider token 上限切分、按顺序合成、拼接可配置短静音、禁止每句加载模型；而 `pkg/tts` 契约没有任何限额字段，`internal/pipeline` 是纯 Go 包，不能引用 `native` 标签下的 provider 实现。
- **决定**：
  1. 限额**由调用方注入**：`pipeline.SynthesisLimits`（`MaxInputBytes`/`MaxChunkBytes`/`MaxChunkTokens`）+ `pipeline.TokenCounter`。`pkg/tts` 与 `pkg/speech` 契约不变。`G24-2` 接线时由组合根提供 sherpa 的 `maxTextBytes=2048`、`maxTokens=256` 与词典 token 计数。
  2. 超限处理：按 `len(chunk)/2` 字节预算重切，单段最多 8 次；不可再切仍超限返回 `RESOURCE_EXHAUSTED`。错误文案固定，不含输入文本。
  3. **接受 `Format()` 的副作用**：`speech.AudioStream.Format()` 没有错误返回值，且请求 `Format` 允许为空，无法在打开第一段前得知真实输出格式，因此 `Format()` 会同步发起第一段合成；失败时记为 sticky error 并在首次 `ReadFrame` 返回。约束：调用方最多调用一次 `Format()`，并把"零值 Format + 首次 `ReadFrame` 报错"视为失败。
  4. 段间静音只支持 PCM16 单声道，其他输出格式返回 `UNSUPPORTED`（浮点静音未实现）。
  5. 取消与错误是 sticky 的：一旦返回错误，该流不可复用，只能 `Close`。
- **影响**：只校验流级 `Format()`，不逐帧校验 `AudioFrame.Format`；`Close` 可与 `ReadFrame` 并发，provider 流必须自身支持并发 `Close`+`ReadFrame`。本任务只用 fake provider 验证，未接真实 Kokoro；真实 provider 的 token 口径与帧格式一致性待 `G24-2` 验收。

## 0001-AI — G24-2 前置裁决：段间静音按输出格式解析
- **依据**：REST 与 CLI 只能把静音配置成毫秒（`tts.gap_ms`），而输出采样率由 provider 决定，只有打开第一段流之后才知道；`pipeline.SynthesisOptions.GapSamples` 是样本数且在构造时就要确定。
- **决定**：给 `SynthesisOptions` 增加可选字段 `Gap func(format speech.AudioFormat) int`，在第一段结束、需要插入静音时调用一次，参数是第一段流的真实输出格式。与 `GapSamples` 互斥（同时设置返回 `INVALID_ARGUMENT`），使用 `Gap` 时 `FrameSamples` 仍必须为正；解析器返回负数使该流以 `INVALID_ARGUMENT` 失败。
- **影响**：`G24-1` 已合入的 `GapSamples` 行为不变；`G24-2` 用 `Gap` 把 `tts.gap_ms` 换算成样本。静音帧仍只支持 PCM16 单声道。

## 0001-AJ — G25-1B 裁决：在线 ASR 适配层
- **依据**：`G25-1A` 只交付了私有的在线句柄；`pkg/asr` 需要 provider/model/stream 三层，且真流式会话需要未闭合段的临时文本。
- **决定**：
  1. 适配层实现 `asr.ASRProvider`/`ASRModel`/`ASRStream` 与可选 `asr.PartialStream`（ADR 0001-AG）。`DecodeAvailable` 只返回 endpoint 闭合的段（空文本不产出但仍 reset）；`Partial` 只读当前文本、不得触发 native decode；`Finish` 幂等并返回带时间范围的终态（空文本也返回，由上层丢弃）。
  2. 任务书写的是 `speech.StreamingTrueStreaming`，仓库中的实际常量是 `speech.StreamingTrue`（值同为 `true_streaming`），按实际常量实现，契约未改。
  3. **`!native` 构建缺桩由主控补齐**：新增 `providers/sherpa/online_asr_stub.go` 与 `online_asr_stub_test.go`，与 `asr_stub.go`/`tts_stub.go` 保持同样的导出面对称（`OnlineProvider`/`NewOnlineProvider`，`Load` 返回 `UNSUPPORTED`）。
  4. `Capabilities()` 只声明结构性能力：`Streaming=true_streaming`、`SampleRates=[16000]`、`Devices=[cpu]`；`Languages` 与 `ID` 留空，因为没有真实在线模型可验证。
  5. `pkg/asr` 未规定 `Finish` 之后 `DecodeAvailable` 的语义；本实现返回空切片且不报错，记为契约缺口，待 `G25-1` 决定是否写进 `pkg/asr` 注释。
  6. 路径解析的错误信息只出现文件名（`filepath.Base`），不出现目录；`os.Stat` 的原始错误不包装，避免路径经 cause 泄漏。
- **影响**：真实 Zipformer 的识别文本、endpoint 行为、许可证与性能**仍未验证**（本机缓存无该模型，解除条件是设置 `VOXKITE_ZIPFORMER_MODEL_DIR`）。`G25-1`（online pipeline）依赖本层。

## 0001-AK — G24-2 裁决：REST `/v1/audio/speech`
- **依据**：`Voxkite-design/docs/API.md` 要求 `POST /v1/audio/speech`（inference P5，输入 model/voice/speed/response_format=wav）；`TTS.md` 要求 WAV 长度正确、不伪造 streaming header；`G24-1` 已提供分段顺序合成。
- **决定**：
  1. 端点经 `pipeline.SynthesizeChunked` + `pipeline.RuntimeSynthesizer` 合成，整段音频缓冲在**内存**（隐私要求不落盘），用 `audio.WAVWriter` 写入实现了 `io.WriteSeeker` 的缓冲以回填 RIFF/data 长度，成功后一次写出并带 `Content-Length`；失败不写任何响应体。
  2. 输出格式**从 `Runtime.Capabilities` 推导**：筛 `Task == "tts"` 的条目，`model` 非空时按 `ID` 精确匹配（否则 `MODEL_NOT_FOUND`），为空时必须恰好一条（0 条 `UNSUPPORTED`、多条 `INVALID_ARGUMENT`），且 `SampleRates` 必须恰好一个值；请求格式固定为 PCM16 单声道。原因是 Kokoro 要求 `req.Format` 与其输出格式完全一致。
  3. `MaxChunkTokens` 固定为 0：纯 Go 层没有 provider 的 token 计数。**ADR 0001-AH 里“由 G24-2 接线时提供 token 计数”的说法作废**，改由 `G24-3` 在 provider 侧实现 `pipeline.TokenCounter`。
  4. 未知路径返回 404 + `MODEL_NOT_FOUND`，与 `service.go`/`transcriptions.go` 既有做法一致；虽然语义上“端点不存在”不是“模型不存在”，但改判会影响既有端点，留作待办。
  5. 服务端限额（`tts.max_input_bytes` / `tts.max_chunk_bytes`）非法时返回 500 `INTERNAL`：这是服务端配置问题，不是请求的错。
  6. 输出上限 `MaxOutputBytes` 默认 32 MiB，超限返回 `RESOURCE_EXHAUSTED`。
- **主控验收修正**：`wavBuffer.Write` 原实现每次写入都整块重新分配（O(n²)）；已改为几何增长，并新增 `TestWavBufferGrowsGeometrically` 断言“容量必须留有余量且不超过 4 倍长度”——注入旧的按需重分配后该测试 FAIL。
- **影响**：`/v1/audio/speech` 目前**没有接 TTS provider**，runtime 无 TTS 能力时如实返回 `UNSUPPORTED`；真实 Kokoro 验收、CLI `speak`、`tts.enabled` 门控与 token 计数都在 `G24-3`。`speed` 只透传，由 provider 校验范围。

## 0001-AL — 验收期观察：`pkg/client` 的偶发失败
- **依据**：2026-12-08 验收 `G24-2` 时，根 `make check` 的 `test-race` 阶段失败一次：`pkg/client` 的 `TestInvalidCompletedResult/{"raw_text":"a","selected_text":"a","mode":"fast","purpose":"general"}` 报 `context deadline exceeded`（`session_test.go:378`），同批日志里有 `http: TLS handshake error ... tls: bad certificate`。
- **判断**：与本次改动无关（`G24-2` 只动 `server/httpapi`、`internal/pipeline`、`cmd/voxkite`）。随后定向 `-race -count=1` 连跑 5 次全过，整包 `-race` 通过，重跑 `make check` 退出 0（62 行 `ok`）。
- **决定**：记为**偶发（flake）**，不阻塞验收；与 ADR 0001-T 记录的 `pkg/protocol/ipc` flake 是不同用例。根因未定位：该用例用 TLS WebSocket 对端且 `Finish` 未设超时，负载高时握手或读取可能超过请求超时。**待办**：定位并消除（可与 `G00B-2` 的稳定性项一并处理），在此之前每次验收若再次出现，需先复跑确认再判定。

## 0001-AM — G14-5 裁决：缺模型不得留下带类型的 nil
- **依据**：G14-4 验收时观察到缺模型时 `Runtime.NewSession` 返回 `err == nil` 但接口里装 nil 指针。复现后确认是两处调用方缺陷，`internal/model` 的 `Lease.Model()` 语义本身正确。
- **决定**：
  1. **worker**：`NewSession` 拆开 `sess, err`，出错时返回字面量 `nil` 接口（原来直接 `return r.createSession(...)`，把 `*workerSession(nil)` 装进了接口）。`createSession` 的每条 nil 返回都带错误，故 `err == nil` 蕴含非 nil 会话。
  2. **embedded**：`acquireASR`/`acquireVAD`/`acquireTTS` 先判 `lease.Model() == nil` → `MODEL_NOT_FOUND`（provider 完全没加载模型，原来被掩盖成 `INTERNAL`）；类型断言成功后再用 `isNilModel`（reflect）判"接口里装 nil 指针" → `MODEL_NOT_READY`；两种情况都释放租约，坏模型绝不进 pipeline。类型确实不匹配仍保留 `INTERNAL`（那是 provider 缺陷，不是模型缺失）。
  3. embedded 的 `NewSession` 与 `Synthesize` 同样加 nil 防护。
  4. 公共契约未改（`speech.Session`/`speech.Runtime`/`speech.Code`）。
- **影响**：`runtime/worker/service.go` 只是转发，自动获得正确的 nil 接口。带类型 nil 由测试内假 provider 构造，**真实 native provider 在该场景下的行为未验证**。已知局限：租约释放后模型管理器仍认为模型 `READY` 直到空闲卸载，这是管理器既有语义，不在本任务范围。

## 0001-AN — 更正 0001-AK 第 3 条：token 计数不由 G24-3 提供
- **依据**：0001-AK 第 3 条写「改由 `G24-3` 在 provider 侧实现 `pipeline.TokenCounter`」。2026-12-08 账本把 `G24-3` 拆成 `G24-3A`（Kokoro catalog 条目）与 `G24-3B`（provider 接线 + CLI `speak` + 真实验收）后，这两行的范围与验收条件都不再包含 token 计数，而 `MaxChunkTokens` 仍固定为 0。
- **决定**：0001-AK 第 3 条中「由 `G24-3` 在 provider 侧实现 `pipeline.TokenCounter`」的**前瞻说法作废**。当前状态：纯 Go 层与 runtime 都不暴露 provider 的 token 计数能力，`MaxChunkTokens` 固定为 0，分段按字节上限（`tts.max_chunk_bytes`）切分。是否引入 provider 侧 `pipeline.TokenCounter` 属未立项待办；若要做，需先由主控更新 `pkg/tts`/`internal/pipeline` 契约再开任务。
- **影响**：`G24-3A`/`G24-3B` 的验收不要求 token 计数；本条只更正前瞻引用，不改任何已合入代码的行为。

## 0001-AO — G24-3A 验收裁决与 G25-1 退回
- **依据**：主控于 2026-12-08 验收 `G24-3A`（分支 `t3/add-kokoro-model-catalog`，提交 `c501fb6`，合并 `4063031`）。主控独立复核：条目 377 个文件的 `relative_path`/`size`/`sha256` 与本机缓存 `kokoro-int8-multi-lang-v1_1` 逐项一致（缺失 0、多余 0、size 与摘要不符 0）；归档 `kokoro-int8-multi-lang-v1_1.tar.bz2` 实测 147052523 字节、SHA-256 `259c9c8bc906d6078e4e0570421885dabb68b539c2f970fcbb890a58eeaf3e9c`，与 `docs/upstream-lock.md` §10.2 一致。worktree 内 `gofmt`/`go vet` 干净，`go test ./internal/model/...` 通过；带 `VOXKITE_MODEL_CACHE` 时 `TestKokoroEntryMatchesTheLocalCache` 实跑通过。注入缺陷验证有效：改一个 sha256 → 载入期即 FAIL；把 `tokens.txt` 的 size 由 1111 改为 1112 → 断言 FAIL；还原后重新通过。合并后根 `make check` 退出码 0（62 个 `ok`）。
- **决定**：
  1. 接受 `G24-3A` 的越界修改 `internal/model/catalog_test.go`（`len(c.Entries) != 2` → `!= 3`）。理由：新增目录条目必然改变仓库 catalog 的条目数，不改则 `TestLoadRepositoryCatalog` 失败、`make check` 无法通过；改动为单字面量、无行为变化。任务书范围未列此文件，属任务书遗漏而非越界实现，后续同类任务应在范围中显式包含"随条目数变化的既有断言"。
  2. `verification: verified` 成立：逐文件 size+sha256、归档 sha256、许可结论三项均已核对。
  3. 条目的单一 `license: Apache-2.0` 指模型权重；`espeak-ng-data/` 与 `dict/` 子树在归档中无许可文件，`docs/upstream-lock.md` §10.8 记为 `unknown`，已由 `evidence/G24-3A.md` 记录，不在本次扩大为多许可字段。
- **影响**：`kokoro-int8-multi-lang-v1_1` 现在可被 `CatalogResolver` 解析，`G24-3B` 的前置条件满足；但真实 Kokoro 合成仍未验证（本机无 `make native-test` 覆盖的合成路径验收），仍待 `G24-3B`。`TestKokoroEntryMatchesTheLocalCache` 仅在设置 `VOXKITE_MODEL_CACHE` 时运行，否则 SKIP；且它只遍历清单内的文件，不检测缓存中未被清单覆盖的多余文件（主控已用独立脚本确认当前两者均为 377）。
- **G25-1 退回**：`G25-1`（online pipeline raw 模式）的开发 Agent 于 2026-12-08 因运行时错误中断（Anthropic 流未给出 `stop_reason`），零产出：无提交、`internal/pipeline/online.go` 与 `online_test.go` 未创建、`evidence/G25-1.md` 未创建，worktree `t3-3fc89ad0-02a72dfaf637b00a`（分支 `t3/online-raw-pipeline`）仍停在基线 `9c7dbc3` 且工作区干净。按用户 2026-12-08 指示（现有任务之后不再派发新任务），不重派、不续跑，账本状态由 `IN_PROGRESS` 退回 `TODO` 并写明原因。`G25-2` 依赖 `G25-1`，保持 `TODO`。

## 0001-AP — 已知缺口：`models pull` 对带顶层目录的归档失败（未立项）
- **依据**：`G24-3A` 的开发 Agent 在最终报告中报告（主控未复验，因默认不联网、不下载模型）：`kokoro-int8-multi-lang-v1_1` 与既有 `sensevoice-int8` 两个条目的 `models pull` 都会失败，原因是发布的归档内含一层顶层目录，而清单的 `relative_path` 相对模型目录；导入**目录**（`models import`）对两者均正常。
- **决定**：按用户 2026-12-08 指示不派发新任务，本条只作为已知缺口记录，不修改 `models pull` 的归档解包路径，也不改清单语义。
- **影响**：`G24-3B` 的真实 Kokoro 验收若走 `models pull` 会失败，应改用 `models import`（把本机缓存目录导入 store）；解除条件是立项修复归档解包时的顶层目录剥离，或为条目增加归档内前缀字段。

## 0001-AQ — G25-1 验收裁决与 online `Close` 竞态修正
- **依据**：`G25-1` 分支 `t3/online-raw-pipeline` 提交 `c182f82`（合并 `634963b`）。主控独立复核：范围恰为 `internal/pipeline/online.go`、`online_test.go`、`voxkite/evidence/G25-1.md`；worktree 内 `gofmt`/`go vet`/`go test -race ./internal/pipeline/...` 退出码 0；合并后根 `make check` 退出码 0（62 行 `ok`）。抽查禁止模式（`TODO`/`FIXME`/`panic(`）无匹配。
- **决定**：
  1. 接受 online 的 final `Revision` 规则并补为契约：partial 与 final 共用同一 `SegmentID` 时，final 的 `Revision` 取该段最后一个 partial 的 `Revision + 1`（该段无 partial 时为 1），保证 final 在 revision 上严格晚于 partial。
  2. `Engine.Audio` 在 `audio.DecodeFrame` 失败（含 `ErrOddLength`）时按「未消费、调用方可重发」处理：此时既未预留预算也未入队，与 `session.Engine.Audio` 的「整块消费或完全不消费」注释不冲突。
  3. 不在 `internal/session` 的 sink 层增加乱序 final 校验：online 引擎内部已保证 `SegmentID` 严格升序，离线 pipeline 行为不变。
  4. `SessionBudget.Used()` 不含 in-flight 与 provider copy，故 `Used() == 0` 不作为预算归还的唯一判据；测试以「全局预算可再次预留」为判据。
  5. 主控修正 `Close`：`Cancel` 会清空 handle 列表，原 `waitTasks` 因此是死代码，`stream.Close()` 可能与仍在运行的 heavy 任务并发调用解码器。现改为在 `Cancel` 之前快照 handle、等待（整体上限 1s）后再关闭解码器，并等待取消后新提交的 handle。新增回归测试 `TestOnlineCloseWaitsForTheRunningTask`；注入缺陷（去掉等待）后该测试 FAIL（`the decoder was closed during 1 calls of the decoder`），还原后 `ok`。
- **影响**：`NewOnline` 仍未接入 runtime/session 层（属其他任务范围）。真实 Zipformer/Sherpa 在线模型未验证（`make native-test` 未执行）。`Close` 的等待上限为 1s，超时后仍会关闭解码器。`runFinish` 按整段会话音频预留 in-flight 预算，预算紧张时 `Flush` 任务可能失败。同一 chunk 内 provider 乱序返回多个段时，ID 仍严格升序但文本时间顺序可能不一致。

## 0001-AR — 增量会话的组合根契约与 G24-3B / G25-2 范围重划
- **依据**：`G25-2` 与 `G24-3B` 的原范围都包含 `runtime/embedded/`，按根 `AGENTS.md` §2.6 两个任务不得修改同一文件；`speech.SessionConfig` 原本没有 streaming 选择子，CLI 也从未构造 online provider。
- **决定**：
  1. `speech.SessionConfig` 新增 `Streaming Streaming`：空值为离线管线（结果在 Finish 后交付）；`StreamingTrue` 请求增量解码器。
  2. `embedded.Options` 新增 `OnlineASR asr.ASRProvider`：为 nil 时，请求 `StreamingTrue` 的会话返回 UNSUPPORTED，离线会话不受影响。
  3. CLI `environment` 新增 `onlineASRProvider`（`sherpa`/`sherpa-onnx` → `sherpa.NewOnlineProvider()`，其他家族为 nil），`serve_runtime` 传入 `embedded.Options`。
  4. `runtime/worker` 与 `pkg/client`（`runtime/remote` 转发）对 `StreamingTrue` 返回 UNSUPPORTED，直到 realtime wire 携带 streaming 选择子。
  5. 范围重划：`runtime/embedded/` 全部归 `G25-2`（`Options.TTS` 与 `Runtime.Synthesize` 已存在，CLI 侧接线归 `G24-3B`）；`cmd/voxkite/` 与 `server/httpapi/speech*.go` 全部归 `G24-3B`，`G25-2` 不得修改。两个任务都不得修改 `pkg/speech`、`internal/config`、`configs/eco.yaml`。
- **影响**：online 模型 id 仍由会话 `cfg.Model` 提供；catalog 无 online 条目、本机无 Zipformer，故 online 端到端仍只能 mock 验证。`transcribe.begin` payload 的 streaming 选择子由 `G25-2` 在 `server/ws/` 内定义并冻结。预置后根 `make check` 退出码 0（62 行 `ok`）。

## 0001-AS — 接受 G24-3B；`voxkite speak` 不分块的缺口与 G24-3C
- **依据**：`G24-3B` 的验收（范围核对、worktree 内复跑、注入缺陷、真实 Kokoro 手工验收）。
- **决定**：
  1. 接受 `G24-3B` 为 DONE。`git diff --name-status main...t3/wire-cli-tts-speak` 恰好是任务书允许的 11 个文件，`merge-tree` 冲突 0；worktree 内 `gofmt -l` 无输出、`go vet` 退出码 0、`go test -count=1 -race ./cmd/voxkite/... ./server/httpapi/...` 全 `ok`。注入缺陷（把 `if !h.opts.Enabled` 改为 `if false`）后 `TestSpeechHandlerRefusesWhenTheSynthesisIsOff` 与 `TestSpeechHandlerKeepsTheSynthesisOffWithoutARuntime` FAIL（得到 400/415/503 而不是 422），还原后 `ok`。
  2. `httpapi.SpeechOptions.Enabled` 的零值是 `false`：不显式开启的构造不合成。仓库内只有 `cmd/voxkite/serve_runtime.go` 与该包测试构造该选项，两处都已更新。
  3. **`voxkite speak` 不分块**：`runtime/embedded.Runtime.Synthesize` 把整段文本作为一次 provider 请求；分块与块间间隙只存在于 `server/httpapi/speech.go`（`pipeline.SynthesizeChunked` + `Gap`）。因此 CLI 忽略 `tts.max_chunk_bytes` 与 `tts.gap_ms`，超过 provider 令牌上限的长文本在 CLI 上会失败，而 REST 会拆分。立 `G24-3C` 修：让 `speak` 复用 `internal/pipeline` 的既有分块导出。
  4. 真实 Kokoro 的多段顺序未在 REST 上实测（主控两次起服务的验证命令被中断）。顺序由构造保证：`SynthesizeChunked` 严格顺序、同时只有一个 provider 流、不起 goroutine，单元测试用 fake 覆盖。真实模型的多段顺序与间隙验收并入 `G24-3C`。
  5. worker 模式没有合成能力（`runtime/worker` 对合成返回 UNSUPPORTED），如实记录，不改。
  6. Kokoro 音素化只用模型词典、没有 espeak-ng 回退，词典外的词返回 INVALID_ARGUMENT。这是 `providers/sherpa` 的行为，不在本任务范围。
- **影响**：真实 Kokoro 只在 macOS amd64 手工验证（`voxkite speak` 产出 24000 Hz 单声道 PCM16、REST 返回 200 audio/wav；`tts.enabled: false` 时 422 UNSUPPORTED），音质未评估。合并 `0a34dbe` 后根 `make check` 退出码 0（62 行 `ok`）。Agent 报告首次 `make check` 在 `runtime/worker` 的 `TestTheClientEndsEveryRequestOnceWhenTheWorkerIsLost` 偶发失败；该包不在本任务范围，单独复跑 20 次与 `-race` 5 次通过，主控合并后复跑为绿，根因未定位（与 ADR 0001-AL 同类观察）。

## 0001-AT — 接受 G25-2：online 管线的非 raw 模式、增量会话接线与 WS streaming 选择子
- **依据**：`G25-2` 的验收（范围核对、worktree 内复跑、注入缺陷、合并后根 `make check`）。
- **决定**：
  1. 接受 `G25-2` 为 DONE (mock-only)。`git diff --name-status main...t3/online-pipeline-streaming` 恰好是任务书允许的 10 个文件（`internal/pipeline/online.go`、`online_test.go`、`runtime/embedded/` 的 `options.go`/`runtime.go`/`service.go` 与两个新测试、`server/ws/wire.go` 与 `streaming_test.go`、`evidence/G25-2.md`），未触碰 `cmd/voxkite/`、`server/httpapi/`、`pkg/speech`、`internal/config`；与已合入的 `G24-3B` 无文件重叠，`merge-tree` 冲突 0。worktree 内 `gofmt -l` 无输出、`go vet` 退出码 0、`go test -count=1 -race` 三个包全 `ok`；合并 `d84d01a` 后根 `make check` 退出码 0（62 行 `ok`）。
  2. 注入缺陷验证测试有效性：把 `complete()` 的 `if purpose == PurposeAssessment || mode == ModeRaw` 改成 `if true` → `TestOnlineFastModeNormalizesAndReportsTheCorrection`、`TestOnlineRewriteModeUsesTheRewriter`、`TestOnlineWithoutAProcessorKeepsTheRawTextAndWarns`、`TestOnlineReportsAFailedPostProcessingAsAWarning` FAIL；把 `realtimeStreaming` 的 `StreamingTrue` 映射改成空值 → `TestTheRealtimeStreamingSelectorIsOptional`、`TestTheRealtimeSessionAsksForTheSelectedPipeline` FAIL；`cp` 还原后全部 `ok`。G25-1 的 18 个测试（含 `TestOnlineCloseWaitsForTheRunningTask`）全部保留。
  3. `complete()` 与离线 `finalize()` 对称：raw 与 assessment 不调 Processor、不发 Corrected；无 Processor 或处理失败时保留原文并记 warning（失败只记 `speech.CodeOf(err)`）。
  4. WS 的 streaming 选择子在 `server/ws` 内冻结（`realtimeSessionPayload` 嵌入 `protocol.SessionCreatePayload`），不放进共享的 protocol 包：缺省 / `offline` / `simulated_streaming` → 离线管线，`true_streaming` → 增量，未知值 INVALID_ARGUMENT。`simulated_streaming` 映射为离线是本 ADR 的裁决——冻结契约只定义「空值=离线」与 `StreamingTrue`；若将来需要独立语义，须先在 `pkg/speech` 补契约。
  5. 接受第二个模型管理器（`onlineManager`）：`internal/model.Manager` 的条目只按 model ID 索引，无法同时驻留同名的离线与在线模型。代价是两份内存、没有统一驱逐策略；扩展键空间属 `internal/model`，留作后续任务。
  6. 新增内部任务键 `TaskASROnline = "asr_online"` 扩大了 `LoadModel`/`UnloadModel` 的接受集合：它不是配置键、也不是公开错误码，接受；API 文档的同步仍待办。
  7. `speech.Segment.Revision` 的 final 语义沿用 ADR 0001-AQ（online 的 final = 该段最后一个 partial 的 `Revision + 1`，无 partial 时为 1；离线恒为 1），不需要再改 `pkg/speech`。
  8. 增量会话强制 `Segmentation = native`、不加载 VAD；`Options.OnlineASR == nil` 时返回 UNSUPPORTED，离线会话不受影响。
- **影响**：真实在线模型（Zipformer / Sherpa online）未验证，`make native-test` 的 `TestOnlineNativeModelSmoke` 清晰 SKIP（`VOXKITE_ZIPFORMER_MODEL_DIR` 未设置）；rewrite 模式依赖真实 LLM rewriter，未验证；online 管理器的并发加载 / 驱逐 / 空闲回收只以 mock 验证，真实大模型的内存与加载耗时 `unknown`；WS 增量路径只用本地 fake runtime 验证了事件顺序，未做真实客户端端到端联调。

## 0001-AU — 接受 G24-3C：`voxkite speak` 走分块合成管线
- **依据**：`G24-3C` 的验收（范围核对、worktree 内复跑、主控独立注入缺陷、合并后根 `make check`）。
- **决定**：
  1. 接受 `G24-3C` 为 DONE。`git diff --name-status main...t3/speak-tts-chunking` 恰好是任务书允许的 3 个文件（`cmd/voxkite/speak.go`、`speak_test.go`、`evidence/G24-3C.md`），`merge-tree` 冲突 0；`internal/pipeline/`、`runtime/embedded/`、`server/httpapi/`、`pkg/speech`、`internal/config` 均未改。worktree 内 `gofmt -l` 无输出、`go vet` 退出码 0、`go test -count=1 -race ./cmd/voxkite/...` `ok`；合并 `f74863f` 后根 `make check` 退出码 0（62 行 `ok`）。
  2. 主控独立注入缺陷：把 `speakSynthesisOptions` 的 `if env.config.TTS.GapMS > 0` 改为 `if false` → `TestSpeakChunkedKeepsTheOrderOfTheChunks`、`TestSpeakSynthesisOptionsUseTheConfiguration`、`TestSpeakWritesTheChunksWithTheGap` FAIL（`the stream holds 200 samples, want 5000` 等）；`cp` 还原后 `ok`。
  3. `speak` 现在与 REST 端点同构：`pipeline.SynthesizeChunked` + `pipeline.NewRuntimeSynthesizer`，`Gap` 由首个 chunk 的输出格式解析（ADR 0001-AI），`MaxChunkTokens` 固定为 0（与 REST 一致，ADR 0001-AN）。未新增配置键、未新增公开错误码。
  4. 配置里 `max_chunk_bytes > max_input_bytes` 已被配置层拒绝；`speakSynthesisLimits` 里的 `CodeInternal` 分支是防御性的，正常路径不可达。
  5. 真实 Kokoro 的输出不是逐字节确定的（同一文本多次合成帧数 22563 / 22432 / 22439），因此「A+B = A + 间隙 + B」只能做结构等价验证：静音起点随首块长度移动（`A+B` 起点 22641 ≈ `len(A)`=22563；`B+A` 起点 27704 = `len(B)`）；只改 `gap_ms`（0→300）时块间静音增量恰为 7200 样本 = 24000×300/1000，CLI 与 REST 一致。逐字节断言用确定性 mock 完成；单块文本在新旧二进制下 `cmp` 完全相同。
- **影响**：真实 Kokoro 音质未评估；`make native-test` 未跑（只覆盖 `providers/...` 冒烟，与本改动无关）。ADR 0001-AS 第 3 条记录的「speak 不分块」缺口至此关闭。

## 0001-AV — 接受 G00B-2：Intel Mac 基线、provider_copy_factor 实测与空闲 CPU 门槛口径
- **依据**：`G00B-2` 的验收（范围核对、原始结果抽查、主控独立复算、合并后根 `make check`）。
- **决定**：
  1. 接受 `G00B-2` 为 DONE。`git diff --name-status main...t3/g00b-2-benchmark-baseline-review` 恰好是任务书允许的 2 个文件（`Voxkite-design/docs/BENCHMARK.md` +44、`voxkite/evidence/G00B-2.md` 223 行），无任何 Go 源码改动，`merge-tree` 冲突 0。主控独立核对原始结果：7 个空闲窗口的 `idle_cpu_pct` 原始值 5.539 / 6.383 / 5.499 / 3.740 / 6.369 / 5.501 / 6.356 与 evidence 逐条一致；用最近秩独立复算 5s `rtf_decode` P95 = 0.0996753634（1 线程，n=21）、0.0543832206（2 线程）、0.0389314988（4 线程），与 evidence 逐位一致。合并 `cf7b057` 后根 `make check` 退出码 0（62 行 `ok`）。
  2. 容量门槛判定：5s warm `rtf_decode` P95 0.0997 < 0.8、ASR+VAD 峰值 RSS 339.4 MiB ≤ 1.2 GiB、`finish_to_completed` P95 526 ms ≤ 2 s、`cold_first_result` P50 2451 ms（参考 ≤ 5 s）、30/60 s paced 会话 0 silent drop 且 60 s 会话末 89 s RSS +664 KB —— 全部达标。
  3. 空闲 CPU 未达 3% 门槛（P50 5.54%，扣除实测约 1.2 个百分点的采样器自开销后净约 4.3%）。裁决：门槛数值 3% 不改，该指标记为「未达标（口径待修正）」；采集口径的三个问题（`ps` 的 fork/exec 开销记到被测进程、`ps` 0.01 s 时间分辨率对约 1 s 窗口、模型与采集器同进程）立 `G00B-2J` 修正后重新判定。
  4. `provider_copy_factor` = 1.0（5 s 素材；`leaks --outputGraph` 冻结目标 + `heap --addresses=all --showSizes`，基线 0 条 / 解码中 1 条，5/5 次独立试验）接受为实测值。2 s 素材因 131072 B 档位与无关 ONNX 分配共用而不可归因；副本的分配点与释放点仍未定位，因此 `G00B-2I` 保持 BLOCKED（解除条件不变：GUI 或 native 调试器）。
  5. 14 个原始结果文件位于 `voxkite/benchmarks/results/`，该目录被 `.gitignore:19` 忽略，按仓库既有约定不入库，evidence 记录 SHA-256。裁决：接受该约定，不改 `.gitignore`；需要复现时按 evidence 的命令重新采集并比对摘要。
  6. UDS 与 stdio 的传输对照（stdio 本机 P50 快约 8.8%、CPU 少约 26%）只在同机交错、未隔离系统负载下成立，记为对照数据，不得作为「UDS 存在稳定劣势」的结论。
- **影响**：全部数据来自单机、单线程、单一英文素材、CPU 后端；`first_final_latency`、满载背压、动态超时率、自适应迁移次数与停留时长、模型生命周期、10 分钟 RSS、CER/WER、LLM 与 TTS 延迟、温度与降频均「数据不足」，不得据本节数值外推。`G20`、`G21-1`、`G26-1`、`G27-1`、`G28-1`、`G28-2` 的 `G00B-2` 依赖至此解除（`G20` 另需的 `G09-2` 由 `done.md` 的合并行 `G09-1 ~ G09-5` 覆盖）。

## 0001-AW — 接受 G15-3：自适应过载的产品面接线与 worker 模式缺口
- **依据**：`G15-3` 的验收（范围核对、worktree 内复跑、主控独立注入缺陷、主控独立复跑真实模型用例、合并后根 `make check`）。
- **决定**：
  1. 接受 `G15-3` 为 DONE（含真实模型 native 验收）。`git diff --name-status main...t3/adaptive-overload-product-wiring` 恰好是任务书允许的 7 个文件（`cmd/voxkite/serve_runtime.go`、`serve_adaptive_test.go`、`serve_adaptive_native_test.go`、`server/ws/session.go`、`server/ws/adaptive_test.go`、`server/httpapi/adaptive_test.go`、`evidence/G15-3.md`），`merge-tree` 冲突 0；worktree 内 `gofmt -l` 无输出、`go vet` 退出码 0（含 `-tags native`）、`go test -count=1 -race` 三包全 `ok`。主控独立注入两处缺陷（close 状态改 `StatusGoingAway`、自适应开关判断改 `if true`）→ `TestTheServeRuntimeAnswersAnOverloadedRequestWithARetryAfter`、`TestTheRealtimeSessionRefusesANewSessionWhenTheRuntimeIsOverloaded`、`TestTheRealtimeSessionEndsTheSessionWhenTheRuntimeRefusesTheAudio` FAIL（`the close status is 1001, want 1000` / `the Retry-After header is ""`），`cp` 还原后 `ok`。主控独立复跑 native 用例 PASS（26.65 s）：四次迁移 `NORMAL→DEGRADED(queue_age)`、`DEGRADED→OVERLOADED(queue_age)`、`OVERLOADED→DEGRADED(idle_recovery)`、`DEGRADED→NORMAL(recovery)`、429 + `Retry-After: 5`、WS 错误帧 + close 1000、恢复后真实转写「开放时间早上9点至下午5点。」全部复现。合并 `3782bea` 后根 `make check` 退出码 0（62 行 `ok`）。
  2. 裁决 `Retry-After` 的取值：REST 429 的 `Retry-After` 取自适应配置的 `min_dwell`（eco 为 5 s），且仅在错误码为 `BACKPRESSURE` 且自适应开启时给出，其余情况省略（`API.md`「可确定时带；不可确定时省略」）。不新增配置键。
  3. 裁决 WS 终态关闭：终态错误帧写完后必须发 close 帧——普通终态错误用 1000，慢消费者用 1011；不允许只 `CloseNow()` 让客户端看到 1006。
  4. 会话级背压与自适应过载在 wire 上同为 `BACKPRESSURE` + retryable，不区分（区分需要改 wire 语义），接受。
  5. worker 模式：子进程 `cmd/voxkite-worker/serve.go` 用 `embedded.New` 且传入 `Config`，自适应状态机本身在子进程内生效（`NewAdaptiveWithMetrics` 的 nil registry 只关闭指标，`AdaptiveLogger` 为 nil 时不写日志），因此 worker 模式已会拒绝过载；缺的是子进程侧状态日志、父进程 `/metrics` 里的 `voxkite_adaptive_state`（父进程没有任何子进程指标通路，属 IPC 契约变更）与 worker 模式下的验收证据。立 `G15-4` 做验收与子进程日志接线，任务书明确禁止改 IPC 协议；父进程指标通路留作需主控先定契约的后续任务。
- **影响**：native 验收依赖本机模型缓存，其他机器需先准备模型；DEGRADED 关闭 preview 的断言是短窗口（约 1 s）内不再有 `transcript.partial`；未新增 WS 事件暴露自适应状态（会改 wire 语义）；worker 模式下的自适应行为在 `G15-4` 之前未验证。首次派发因 Token Plan 用量上限（2056）失败且未产生提交，重跑后完成。

## 0001-AX — 接受 G27-1：发布文档、SBOM、checksum 与平台矩阵
- **依据**：`G27-1` 的验收（范围核对、worktree 状态、`merge-tree` 冲突检查、合并后根 `make check`）。
- **决定**：
  1. 接受 `G27-1` 为 DONE。`git diff --name-status main...t3/release-docs-sbom-checksums` 恰好 4 个文件（`docs/RELEASE.md` 新增 553 行、`evidence/G27-1.md` 新增 521 行、`deployments/launchd/README.md` +10、`deployments/systemd/README.md` +4/-1），零 Go 源码改动，越界路径 0，`merge-tree` 冲突 0，worktree 干净。合并 `827c66e` 后根 `make check` 退出码 0（62 行 `ok`）。
  2. 平台矩阵只写已验证项：macOS amd64（纯 Go、native 真实模型、LaunchAgent）与 Linux amd64 容器（mock-only）标已验证；macOS arm64、Linux arm64、Windows amd64、Linux native provider、签名/公证分发一律「未验证」并给出验证方法。
  3. 接受两处文档修正：launchd README 补 `catalog.json` 放置说明（缺 catalog 时 `serve` 以 `INVALID_ARGUMENT` 退出）；systemd README 说明用户级 `%S` 展开为 `$XDG_CONFIG_HOME`。
  4. 记录 Agent 报告的发现：Go 把 `vcs.modified` 嵌入二进制，脏工作树会改变产物摘要（仅 buildinfo 128 字节差异），发布构建必须用干净 checkout 或 `-buildvcs=false`。该结论已写入 `RELEASE.md` §2.1/§6.2；主控未独立复算。
  5. `check-native-bundle.sh` 的 `binary.rpath` FAIL（指向 module cache 的绝对 rpath）与未签名状态维持现状，属分发态未验证项，不阻塞 `G27-1`。
  6. 需维护者裁决（Agent 未自行处理）：macOS 签名/公证身份、SenseVoice 商用许可法务确认、`espeak-ng-data`/`dict` 再分发许可 `unknown`、release CI（`.github/` 属主控范围，Agent 仅在 `RELEASE.md` §2.4 提出方案）。
- **影响**：`RELEASE.md` 成为发布说明/SBOM/checksum/平台矩阵的唯一权威来源；SBOM 由仓库内信息整理，不是 OCI/SPDX 自动生成物（本机无 `syft`/`cosign`）；本任务不改 Go 代码，不影响其它任务。

## 0001-AY — G20-0、llama.cpp Runtime 方案 C 与模型候选裁决
- **依据**：主控直做（模型预取 + Runtime 获取与实测）；用户 2026-12-08 裁决。
- **决定**：
  1. Runtime 采用方案 C：官方 GitHub Release 预编译资产，pin build `b13051`，不依赖 Homebrew、不使用 sudo、不修改系统 CLT。资产 `llama-b13051-bin-macos-x64.tar.gz`，12,805,948 B，SHA-256 `23b18aa8624d21d074c97f69e8d3a4140600e479eb650b19e2bee361889f309b`（与 GitHub Release 资产 digest 一致），安装到 `~/Library/Caches/voxkite/runtime/llama.cpp/b13051/`，保留归档目录结构与全部 dylib（rpath = `@loader_path`）。
  2. 实测结果：x86_64 架构、9 个 `@rpath` dylib 全部可解析、`version: 1.1.1-dev (build 13051, commit fd214da4e)`、真实加载 `Qwen3-0.6B-Q4_K_M.gguf`、`/health` 200、`/props` `total_slots=1`、`/v1/chat/completions` 返回可用结果且 `reasoning_content` 为空（`--reasoning off`）、冷启动 2.17 s、prompt 146.97 tokens/s、生成 41.08 tokens/s、单次响应 761.58 ms、RSS 903936 KB。
  3. 本机 CLT 损坏（`/Library/Developer/CommandLineTools/usr/include/c++/v1` 只剩 `__cxx_version`，`clang++` 无法编译 `<string>`）导致 `brew install llama.cpp` 两次失败。裁决：该问题**不是** `G20` 的前置依赖，不做 CLT 修复；源码编译仅作为官方预编译不兼容时的兜底，且不得成为终端用户路径。
  4. 模型候选（用户裁决）：默认候选 Qwen3-0.6B Q4_K_M（`unsloth/Qwen3-0.6B-GGUF`，396,705,472 B，sha256 `ac2d97712095a558e31573f62f466a3f9d93990898b0ec79d7c974c1780d524a`）；保留 Qwen2.5-0.5B-Instruct Q4_K_M（491,400,032 B）与 Qwen3-0.6B Q8_0（639,446,688 B）作备用/质量对照。三者许可均为 Apache-2.0，上游不可变提交已记录在 `evidence/G20-0.md`。最终生产默认模型以 `G20-3` 三模型 Benchmark 为准，不得仅凭代际或量化精度锁死。
  5. 契约变更（用户裁决）：Smart/Rewrite 推理失败、超时或输出不合规时**回退到原始 ASR 文本（raw）**，不再回退 fast；Raw/Fast 不调用 LLM。`TEXT-CLEANUP.md` 与 `TASKS.md` 的 G21 段已同步。
  6. 新增 `Voxkite-design/docs/LLM-RUNTIME.md`：Voxkite 按 `GOOS/GOARCH` 自动下载、校验、安装与管理 llama.cpp Runtime 的产品化方案（不要求终端用户安装 Homebrew 或编译工具链）。`G20` 拆为 `G20-1`（Runtime 管理器）、`G20-2`（模型注册表 LLM 条目）、`G20-3`（三模型 Benchmark）。
  7. `G20-0` 记为 DONE（主控直做，无仓库代码改动）。
- **影响**：官方资产未签名，终端用户分发的 Gatekeeper 行为未验证；`llama-server` 默认无 API key 且 CORS 允许所有来源，managed 模式必须只监听 loopback 并显式设 API key 或限制 CORS；模型缓存当前在 `models/llm/`，与 `MODEL-MANAGER.md` 的 `models/<id>/<version>/` 布局不一致，`G20-2` 需处理；仅 `darwin/amd64` 的 Runtime 实测；纠错质量与模型间对比尚未做（`G20-3`）。

## 0001-AZ — 接受 G15-4：worker 模式自适应验收与子进程状态日志
- **依据**：`G15-4` 的验收（范围核对、worktree 内复验、主控注入缺陷、主控独立复跑 native 用例、合并后根 `make check`）。
- **决定**：
  1. 接受 `G15-4` 为 DONE（含真实模型 native 验收）。`git diff --name-status main...t3/worker-adaptive-acceptance` 恰好 5 个文件（`cmd/voxkite-worker/serve.go`、`serve_test.go`、`adaptive_test.go` 新增、`adaptive_native_test.go` 新增、`evidence/G15-4.md`），越界路径 0，`merge-tree` 冲突 0，worktree 干净；worktree 内 `gofmt -l` 无输出、`go vet`（含 `-tags native`）退出码 0、`go test -count=1 -race` 两包 `ok`。
  2. 主控注入缺陷（`AdaptiveLogger: logger` → `nil`）→ `TestTheRuntimeOfTheWorkerCarriesTheLoggerOfTheWorker`、`TestTheAdaptiveTransitionsOfTheWorkerTravelTheRedactedPath`、`TestTheRedactingHandlerOfTheWorkerKeepsThePathsOutOfTheLog` 全部 FAIL（`the runtime of the worker has no adaptive logger`），`cp` 还原后 `ok`。
  3. 主控独立复跑 native 用例：两个用例 PASS（19.82 s / 20.22 s，包 `ok 41.500s`）。实测 REST 429 + `Retry-After: 5` + `BACKPRESSURE`/retryable、WS `BACKPRESSURE` 错误帧、负载停止后真实识别「开放时间早上9点至下午5点。」、父进程 `/metrics` 无 `voxkite_adaptive_state`；`waitForBackpressure` 断言错误码为 `speech.CodeBackpressure`，迁移日志断言含 `from=NORMAL to=DEGRADED` 与 `from=DEGRADED to=OVERLOADED` 且不含 `text=` / `transcript` / `seg-`。
  4. 订正 `G15-3` evidence 的错误结论：worker 模式并非「没有自适应状态机」——状态机在子进程的 embedded runtime 内已生效（`NewAdaptiveWithMetrics(..., nil)` 只关指标）。主控已在 `evidence/G15-3.md` 两处标注订正，保留原文并注明依据，未改写历史记录。
  5. 剩余缺口立后续任务：`G15-5`（子进程迁移日志在父进程默认可见级别：supervisor 以 Debug 中继，父 logger 默认 Info）与 `G15-6`（父进程 `/metrics` 暴露 `voxkite_adaptive_state`；属 IPC 契约变更，需主控先冻结传输方向、协议、`generation` 语义与降级行为后才派发）。
  6. 本任务未新增配置键与错误码，未改 IPC 协议与 wire 语义。
- **影响**：worker 模式的自适应拒绝与恢复已实测；DEGRADED 的 preview 关闭行为、supervisor 重启、多 worker 实例、Windows/Linux native 仍未验证；native 阈值沿用 `G15-3` 的降阈值理由，依赖本机解码速度；无性能结论（`unknown`）。

## 0001-BA — 接受 G28-1：真实语音回归套件与 fixture 许可记录
- **依据**：`G28-1` 的验收（范围核对、worktree 内复验、主控核对 fixture 摘要、主控独立复跑 native 套件、主控两处注入缺陷、合并后根 `make check`）。
- **决定**：
  1. 接受 `G28-1` 为 DONE（含真实模型 native 验收）。`git diff --name-status main...t3/real-voice-regression` 恰好 7 个新增文件（`tests/regression/` 5 个、`tests/fixtures/real/manifest.json`、`evidence/G28-1.md`），无修改文件、无音频字节入库、越界路径 0、`merge-tree` 冲突 0、worktree 干净；worktree 内 `gofmt -l` 无输出、`go vet`（含 `-tags native`）退出码 0、`go test -count=1 -race` `ok`。
  2. 主控独立核对 fixture：6 个 fixture 的 SHA-256 与大小同 manifest 逐条一致；其中 5 个 SenseVoice `test_wavs/*.wav` 的摘要与 `voxkite/models/catalog.json` 的 `files[]` 条目一致（zh `b77f1794…`、en `eb1eb008…`、ja `460bd8dc…`、ko `0dc797a5…`、yue `0960b2db…`），60 s 素材为 `fixtures/test_silero_vad.wav`（`89f17d9c…`，1920044 B）。
  3. 主控独立复跑 native 套件（自建 fixture 目录，符号链接到模型缓存）：5 个用例全部 PASS（`ok 22.499s`）。实测 zh「开饭时间早上9点至下午5点。」CER 0.0769 / RTF 0.1066；en「The tribal chieftain called for the boy and presented him with 50 pieces of code.」CER 0 / WER 0 / RTF 0.1024；ja/ko/yue 无上游参考故不出误差率；会话 Finish 523.66 ms / 1 段；WS 实时 9 事件；取消后 0 租约 0 字节；60 s 会话 7 段、915.42 ms、admitted 945600 / given 960000（差 14400 < 报告间隔 16000，符合用例自身口径）。
  4. 主控注入两处缺陷验证有效性：①把 manifest 中 zh 的 sha256 首字符改为 `0` → `TestRealVoiceOfflineDecode`、`TestRealVoiceSessionFinish`、`TestRealVoiceRealtimeEventOrder`、`TestRealVoiceCancelReleasesResources` 全部 FAIL（`the fixture "zh.wav" has the digest …, the manifest records …`），还原后 `ok`；②在 `tests/fixtures/real/` 植入 1 个 4 字节 `.wav` → `TestNoAudioBytesAreCommitted` FAIL（`the repository holds an audio file`），删除后 `ok`。worktree 最终干净。
  5. 许可结论维持 `unknown`：SenseVoice 归档内 `LICENSE` 本机全文只有一行 URL 指针（`local_file_contains_terms: false`），60 s fixture 无任何许可文件覆盖；未猜测，主控不据此改写 `docs/COMPATIBILITY.md`。
  6. 记录跨路径转写差异并立 `G28-3`：同一素材在回归套件得「开饭时间早上9点至下午5点。」，而 `G15-3`/`G15-4` 的 native 用例得「开放时间早上9点至下午5点。」；主控独立复跑同样得到「开饭」。根因未知（模型文件、ITN、语言、切片或导入路径均未排除），套件因此不写死逐字转写。
  7. 未新增依赖、未改任何产品代码、错误码、wire 语义或配置键。
- **影响**：ja/ko/yue 无上游参考，只有结构断言；Windows/Linux native、worker（IPC）模式、10 分钟长会话、60 s fixture 的语音内容仍未验证；快速灌 60 s 会触发既有 `BACKPRESSURE`（管线 `MaxPendingSegments`），套件按契约语义重发同一帧，未改管线。

## 0001-BB — G20-3 三模型 Benchmark 验收与选型输入

- **日期**：2026-12-09。**任务**：`G20-3`。**分支**：`t3/llm-model-benchmark`，提交 `6e52b6b`，合并 `55e92f7`。
- **范围核对**：32 个新增文件，全部落在 `voxkite/experiments/llm/` 与 `voxkite/evidence/G20-3.md`；零修改既有文件、零越界、`merge-tree` 零冲突、worktree 干净。
- **主控验收**：
  1. worktree 内 `gofmt -l ./experiments/llm`（无输出）、`go vet ./experiments/llm/...`（exit 0）、`go test -count=1 ./experiments/llm/...`（`ok 1.184s`）。
  2. 入库结果审计：6 份运行结果各 16 样本，`reasoning_content` 出现 0 次、正文含 `<think>` 0 次、`cache_n=0`（prompt 缓存确已关闭），通过数 7/6/5 与 evidence 一致；`results/logs/` 未扫出密钥类字符串。
  3. 注入两处缺陷验证测试有效性：①`quality.go` 的幻觉判定改为恒真 → `TestEvaluateFailsOnHallucinatedNumber`、`TestEvaluateFailsOnHallucinatedChineseCharacter` FAIL；②`must_keep` 判定改为恒真 → `TestEvaluateFailsWhenMustKeepIsMissing` FAIL；两次均用 `cp` 还原，worktree 最终干净。
  4. 主控独立复跑 `go test -tags native -count=1 ./experiments/llm/...`（`ok 223.173s`，exit 0，结束后 `pgrep -fl llama-server` 无残留）：**96 个样本的输出与判定与入库结果逐字一致**；性能数字随机器负载浮动（与 evidence §2.1 的噪声说明一致）。复跑后用备份还原 `results/`，保持入库数据为 Agent 那一次运行。
  5. 合并后仓库根 `make check` exit 0（66 个 `ok`）。
- **实测结论**：质量 Qwen3-0.6B-Q4_K_M 0.438 > Qwen2.5-0.5B-Instruct-Q4_K_M 0.375 > Qwen3-0.6B-Q8_0 0.312（16 样本，1 样本 = 0.0625，统计意义有限）；Q8_0 在纯 CPU 上更慢（t2 生成 29.15 vs 46.14 tok/s）、常驻内存更大（958 vs 928 MiB）、质量更低；t4 相对 t2 生成速度提升（Qwen3-Q4 +26%），质量输出逐字节不变；性能绝对值被并发负载污染（load average 5.28，验收前一次快照 14.60），不可用于容量规划。
- **裁决（主控）**：
  1. 不锁死生产默认模型，最终裁决仍在 `G20`（依赖 `G20-1`/`G20-2`）；但 **Qwen3-0.6B-Q8_0 从默认候选中排除**，仅保留为对照。
  2. smart/rewrite 必须做**确定性输出校验**，不通过即回退原始 ASR 文本（raw）并带 warning：数字/端口/IP/路径/代码 token 被改动、否定被改动、术语被替换、空输出、超长、格式异常、Thinking 未实际禁用。llama.cpp 无置信度信号，「低置信度」以确定性校验实现；已同步写入 `Voxkite-design/docs/TEXT-CLEANUP.md` 与 `G21-1` 验收。
  3. 默认模式保持 fast，**smart 不得默认开启**。
  4. 初始 `threads` 由 2 改为 4（`Voxkite-design/docs/LLM-RUNTIME.md` 已同步），目标机器仍需复测。
- **接受的偏差**：`seed=42` 与 `cache_prompt=false` 为本任务新增请求参数（三模型一致，已在 evidence 写明）；样本 schema 增加 `allowed_new`（仅放行合法纠错引入的新字）与 `reference_output`（仅用于样本可满足性自检，不参与评分）；幻觉规则会把「等义改写」判为失败，故另给「剔除幻觉项后通过率」一列。
- **影响与未验证**：16 样本统计意义有限、样本为人工模拟 ASR 文本；`lazy_load` / `idle_unload_seconds` 未验证（`G20-1` 范围）；未测长文本截断、并发多请求、其它 temperature/量化、>4 线程、GPU、其它平台；`go test -tags native` 每次执行会重写 `experiments/llm/results/`。

## 0001-BC — G20-1 Runtime 管理器验收与修正

- **日期**：2026-12-09。**任务**：`G20-1`。**分支**：`t3/g20-1-llama-runtime-manager`，提交 `024c66e` + 主控修正 `3fc1524`，合并 `4775312`。
- **范围核对**：17 个新增文件，全部落在 `voxkite/internal/llmruntime/` 与 `voxkite/evidence/G20-1.md`；零越界、零冲突、worktree 干净；未新增依赖、未新增配置键、未改 `internal/config`、未接 CLI（符合 `LLM-RUNTIME.md` 的包边界）。
- **主控验收**：
  1. worktree 内 `gofmt`/`vet`/`go test`/`go test -race` 全部 exit 0。
  2. 注入两处缺陷验证测试有效性：`Verified()` 恒真 → 2 个用例 FAIL；`isLoopbackHost` 恒真 → 2 个用例 FAIL；均 `cp` 还原。
  3. 主控独立复跑 `go test -tags native -count=1 -v`（exit 0，无残留 `llama-server`）：冷启动 1.756 s、`/health` ok、`lsof` 确认只监听 127.0.0.1、空闲卸载 15.118 s、再次懒加载 1.134 s、真实下载→校验→安装 2.271 s 且相对符号链接保留。
  4. 合并后仓库根 `make check` exit 0（68 个 `ok`）。
- **主控修正（缺陷）**：`SupervisorOptions.LazyLoad` 声明后从未被读取，且注释自相矛盾（零值为 false 却写「Zero means the server starts on the first request」），属于用空实现冒充完成的选项；已删除该字段，并在 `Supervisor` 文档注释中写明「始终懒启动，eager start 未实现，需要时必须显式新增」。删除后全部测试仍 exit 0。
- **裁决与风险（不阻塞）**：
  1. managed 模式强制 API key 且只监听 loopback（`NewSupervisor` 拒绝非 loopback host），符合 `LLM-RUNTIME.md`；但 `--api-key` 走命令行参数，同机其它用户可用 `ps` 看到该 key——**G21-1 接线时必须裁决传递方式**（环境变量或文件），已写入 `G21-1` 验收。
  2. `freePort()` 存在端口抢占竞态，后果是启动失败返回 `UNAVAILABLE`，不会静默错误；记录为已知局限。
  3. `execStarter.waitHealthy` 未使用注入的 `clock.Clock`，启动等待无法在单测中虚拟化；记录为已知局限。
  4. 只有 `darwin/amd64` 有官方 size+digest，其余四个平台保留资产名映射但**一律拒绝安装**（不编造摘要、不降级）；新增 `G20-4` 负责补齐摘要并做真实安装验证，windows 另需补 zip 解压。
- **未验证**：签名与 Gatekeeper（资产未签名，清单记 `codesign: unsigned`）；`terminate_windows.go` 只过编译期检查；多进程并发安装同一 build 只保证不损坏、不保证单一下载者；`RUNTIME.json` 的 `version`/`commit`/`rpath`/`codesign` 来自 pin 常量，安装时不重新探测。

## 0001-BD — G20-2 验收与 G20 选型裁决

- **日期**：2026-12-09。**任务**：`G20-2`（分支 `t3/g20-2-add-llm-catalog-entries`，提交 `2e186e5`，合并 `29bad2c`）与 `G20`（主控直做，`voxkite/evidence/G20.md`）。
- **G20-2 范围核对**：5 个文件（`models/catalog.json` 纯增量、两个既有测试随条目数更新、新增 `internal/model/catalog_llm_test.go`、`evidence/G20-2.md`）；零越界、零冲突、worktree 干净；未触碰 `docs/COMPATIBILITY.md`（本波另一 Agent 拥有）。
- **主控验收**：
  1. worktree 内 `gofmt`/`vet`/`go test`（`internal/model` + `cmd/voxkite`）全部 exit 0。
  2. **主控独立复核三个 GGUF 的真实大小与 SHA-256**，与 catalog 条目逐条一致；`verification` 均为 `verified` 且未被 `catalogNormalizeEntry` 降级。
  3. 注入缺陷：把 `qwen3-0.6b-q4-k-m` 的 `files[0].sha256` 首字符改错 → `TestShippedCatalogHoldsTheFrozenLLMEntries` FAIL 并指出期望值；`cp` 还原后通过。
  4. 合并后仓库根 `make check` exit 0（68 个 `ok`）。
- **G20 裁决**（详见 `voxkite/evidence/G20.md`）：
  1. 生产默认模型 `qwen3-0.6b-q4-k-m`；低内存备选 `qwen2.5-0.5b-instruct-q4-k-m`；**排除 `qwen3-0.6b-q8_0`**（保留为对照条目）。
  2. `threads` 初始 4（目标机器仍需复测）。
  3. **smart 不得默认开启**；默认保持 `fast`，`raw`/`fast` 绝不调用 LLM。
  4. smart/rewrite 必须做确定性输出校验并回退 raw（数字/端口/IP/路径/代码 token 被改动、否定被改动、术语被替换、空输出、超长、格式异常、Thinking 未禁用）。
- **许可裁决**：三个 LLM 条目 `license=Apache-2.0`、`redistribution=restricted`、`commercial_use=allowed`。`restricted` 符合 `catalog.go` 对 `PermissionRestricted` 的定义（「附条件且条件必须随分发附带」），Apache-2.0 §4 正是这种条件。**这是技术面解读，不是法务意见**；单文件下载无法随模型落盘 LICENSE，分发时必须另行附带条件说明。
- **发现的既有不一致（未在本波修改）**：`kokoro-int8-multi-lang-v1_1` 同为 Apache-2.0 却写 `redistribution=allowed`；`silero-vad`（MIT）与 `sensevoice-int8`（FunASR）也需按同一口径复核。主控不凭推断改动已验证条目，新增 `G20-5` 要求逐条读条款正文后统一口径；`docs/COMPATIBILITY.md` 的同步由主控另行处理（本波该文件由 G28-2 拥有）。
- **未验证**：真实 `models pull` 端到端（三个 GGUF 约 1.5 GB，下载地址已用 HEAD 核验大小）；非 `darwin/amd64` 平台；签名与 Gatekeeper；`version` 取 40 位上游提交 sha（非浮动，但目录名可读性差）。

## 0001-BE — G21-1 派发前冻结：配置键命名空间与「回退 raw」落地范围

- **日期**：2026-12-09。**背景**：`G21-1` 派发前主控核对冻结契约，发现两件事必须先裁决。
- **发现 1（契约与代码冲突）**：`internal/transcript/assessment.go` 的 `Processor.Process` 在 rewriter 报错或返回空文本时把 `Selected` 设为 `normalized`（即**静默降级为 fast**），而 `Voxkite-design/docs/TEXT-CLEANUP.md` 与 ADR 0001-BB 要求 smart/rewrite 失败时**回退原始 ASR 文本（raw）**。因此 `G21-1` 的范围从原定的「新建 `internal/transcript/cleanup.go`」扩展为「同时修改 `assessment.go` 并更新其测试」，把该契约真正落地。
- **发现 2（配置键已存在）**：`internal/config` 已有 `text.cleanup.{enabled,provider,endpoint,timeout,threads,ctx_size,allow_cloud}`。因此**不新增 `llm.runtime.*` 命名空间**（`LLM-RUNTIME.md` 中的「暂定 `llm.runtime.*`」作废），改为复用 `text.cleanup.*` 并只新增四个键：
  - `text.cleanup.model`（string，默认 `qwen3-0.6b-q4-k-m`）
  - `text.cleanup.idle_unload`（Duration，默认 `300s`）
  - `text.cleanup.temperature`（float64，默认 `0.1`）
  - `text.cleanup.api_key_env`（string，默认空；只存**环境变量名**，不存 key）
  - 模式判定冻结：`endpoint` 为空 → managed；非空 → external；`provider` 必须是 `llamacpp`；非 loopback endpoint 必须 `allow_cloud=true`。
  - 不做成配置项的常量：`parallel=1`、`gpu_layers=0`、`lazy_load=true`、输出长度上限。
- **影响**：`Voxkite-design/docs/LLM-RUNTIME.md` 中「配置键暂定 `llm.runtime.*`」的表述需在后续设计同步中改为 `text.cleanup.*`（本波未改设计文档，避免与进行中的任务冲突）。`G21-1` 验收时确认四个键的默认值与校验与本条一致。

## 0001-BF — G28-2 兼容矩阵流程验收与两处主控修正

- **日期**：2026-12-09。**任务**：`G28-2`。**分支**：`t3/g28-2-compatibility-matrix-process`，提交 `9553a7e`，合并 `f9e66bd`。
- **范围核对**：仅 `voxkite/docs/COMPATIBILITY.md`（+438/−56）与 `voxkite/evidence/G28-2.md`（新增）；零越界、零冲突、worktree 干净；未触碰设计侧冻结文档与任何 Go 代码。
- **主控验收**：
  1. 从文档中原样抽取自检脚本并在 `main` 上实跑：合并后**失败**（`FAIL R5: evidence 未被矩阵引用 evidence/G20-1.md / G20-2.md / G20.md`，共 3 项）——原因是这三条 evidence 在 G28-2 派发之后才落地。主控补行后自检**通过**（`已引用 evidence 路径数：367（去重 194）`，exit 0）。
  2. 抽查 Platform 矩阵：`macOS amd64`、`macOS arm64`、`Linux amd64`、`Linux arm64`、`Windows amd64` 全部仍为「未验证」，无越权升级；「必须保持未验证」清单 11 项与许可 `unknown` 清单均保留。
  3. 文档为纯 Markdown 改动，无 Go 变更；仓库根 `make check` 在合并后仍 exit 0。
- **主控修正 1（流程责任人）**：原文写「由产出该 evidence 的任务（开发 Agent）更新本表对应行；其他角色不得代为标记状态」。这与派发策略冲突——任务书一律禁止 Agent 修改 `docs/COMPATIBILITY.md`（同一波多任务并行，避免文件 owner 冲突）。已改为：**由主控在验收合并的那一次提交内更新矩阵**；开发 Agent 只需在 evidence 中写明应对应/新增哪一行，不得自行改矩阵；主控每次合并后必须跑自检，R5 失败即当场补行或降级，不得把失败状态留在 `main`。
- **主控修正 2（补三行索引）**：为 `G20-1`（Runtime 管理器，macOS amd64，已验证，真实进程，主控独立复跑）、`G20-2`（catalog 三个 LLM 条目的真实 size/SHA-256/不可变下载地址，已验证，主控独立复核摘要）、`G20`（选型裁决记录，**未验证**——本行是裁决而非能力实测）补入「已实测能力明细（证据索引）」，并在审计结论中补注。
- **影响**：矩阵自检从此是 `main` 上的硬门禁；后续每条新 evidence（例如下一步的 `G21-1`）在主控验收时都必须补行，否则 R5 失败。
- **未验证/缺口**：状态判定部分依赖 evidence 自身声明与关键词规则，措辞不统一处由人工复核兜底；少数行的日期取自提交日而非实测日；矩阵已增至 573 行，可维护性缺口（是否拆分索引）留待主控决定。

## 0001-BG — G21-1 验收与三项裁决

- **日期**：2026-12-09。**任务**：`G21-1`。**分支**：`t3/g21-1-llamacpp-rewriter-raw-fallback`，提交 `d98bfe8` + `2ef6960`，合并 `f875664`。
- **范围核对**：14 个文件，全部落在 `providers/llamacpp/`、`internal/transcript/`、`internal/config/`、`evidence/G21-1.md`；零越界、零冲突、worktree 干净；未改 `pkg/rewrite` SPI、未改 `internal/llmruntime`、未改 `internal/pipeline`。
- **主控验收**：
  1. worktree 内 `gofmt`/`vet`/`go test`/`go test -race`（三个包）全部 exit 0。
  2. 注入两处缺陷：①`checkProtectedTokens` 恒真 → `TestProcessSmartFallsBackToRawWhenTheOutputIsRejected`（改数字、丢否定子用例）与 `TestProcessSmartReportsTheReasonOfARejectedOutput` FAIL；②把 rewriter 失败分支改回 `Selected = normalized`（fast 回退）→ `TestProcessRewriterFailureIsNotFatal`、`TestProcessRewriterCanceledContext` FAIL。均 `cp` 还原。
  3. 主控独立复跑 `go test -tags native -count=1 -v ./providers/llamacpp/...`（exit 0，无残留 `llama-server`）：真实模型正常纠错（`Selected` 为改写结果）、数字被改时 `Selected == Raw` 且 warning 为 `rewriter output rejected: the rewrite changed the number "8080"`、超长文本 `INVALID_ARGUMENT` 回退 raw。
  4. 合并后补 `docs/COMPATIBILITY.md` 索引行（矩阵自检 R5 通过，去重 195 个 evidence 路径），仓库根 `make check` exit 0（70 个 `ok`）。
- **裁决 1（managed API key）**：采纳 Agent 的实测结论——llama-server b13051 支持 `LLAMA_API_KEY` 环境变量（缺 key→401、带 key→200）。**改为环境变量传递**，不再用 `--api-key` 命令行参数（同机 `ps` 可见）。因 `internal/llmruntime` 不在 G21-1 范围内，单列 `G21-3` 执行，并顺带把 `Default()` 的 `text.cleanup.endpoint` 置空（默认走 managed，原默认值 `http://127.0.0.1:8088` 会让「启用 cleanup」默认落到 external）与补齐样例配置 `configs/eco.yaml` 的四个新键。
- **裁决 2（SPI 缺字段）**：`pkg/rewrite` 缺设计要求的 `Style` / `MaxOutput`（`Deadline` 由既有 `Timeout` 承担）。SPI 属主控单点维护，**不在任务里改**；单列 `G21-4`，并写明「SPI 扩展必须由主控先落地，未扩展前不派发」。当前 rewrite 与 smart 共用同一 prompt 属**已知功能缺口**，不是阻塞项。
- **裁决 3（样例配置）**：`configs/eco.yaml` 未补四个新键（`configs/` 不在 G21-1 范围），并入 `G21-3`。
- **未验证**：模型纠错质量（G21-1 只验证契约，质量结论仍以 `G20-3` 为准）；external 模式未对真实外部服务器端到端联调；否定词表固定 12 项（保守漏检）；`G21-2` 的 heavy slot / idle unload 未做。

## 0001-BH — G21-3 验收、环境变量鉴权落地与默认值修正

- **日期**：2026-12-09。**任务**：`G21-3`。**分支**：`t3/feat/managed-api-key-env-cleanup-default`，提交 `85a41fd`，合并 `5f86a9b`。
- **范围核对**：6 个文件（`internal/llmruntime/{supervisor.go,supervisor_test.go}`、`internal/config/{config.go,cleanup_test.go}`、`configs/eco.yaml`、`evidence/G21-3.md`）；零越界、零冲突、worktree 干净；未改 `providers/**`、`docs/**`、`pkg/**`、`todo.md`、`done.md`、`go.mod`/`go.sum`。
- **主控验收**：
  1. worktree 内 `gofmt`/`go vet`/`go test`/`go test -race`（两个包）全部 exit 0。
  2. 注入两处缺陷：①把 `"--api-key", s.opts.APIKey` 放回 `Args()` → `TestTheCommandLineOfTheManagedServerHoldsNoApiKey` FAIL；②默认 endpoint 改回 `http://127.0.0.1:8088` → `TestDefaultCarriesTheFrozenCleanupKeys`、`TestTheDefaultCleanupSelectsTheManagedMode`、`TestDefaultMatchesEcoYAML` FAIL。均 `cp` 还原。
  3. 主控独立复核：在 `main` 上复跑 `go test -tags native ./internal/llmruntime/...`（`ok 21.445s`）；另手工起 `llama-server`（`LLAMA_API_KEY=envkey123`，端口 18131）复核无 key → **401**、带 `Authorization: Bearer` → **200**；复核结束后确认无残留 `llama-server` 进程、18131 端口无监听。
- **实现裁决落地（ADR 0001-BG 裁决 1）**：managed API key 改为环境变量 `LLAMA_API_KEY`（新增导出常量 `llmruntime.APIKeyEnv`），`Args()` 不再输出 `--api-key`；`startLocked()` 用 `environmentWithAPIKey()` 填充 `ProcessSpec.Env`——保留继承环境、剔除同名旧值、只追加一次。`SupervisorOptions.APIKey` 这个 Go 选项保留（调用方仍需 key 发请求）。
- **主控修正（默认值对齐）**：Agent 交付的 `Default()` 与 `configs/eco.yaml` 中 `text.cleanup.threads=1`、`ctx_size=1024` 与 **G20 裁决（`threads=4`）** 及设计初始值（`ctx_size=2048`）不一致。已改为 `Threads: 4` / `CtxSize: 2048`，同步 `internal/config/cleanup_test.go` 的冻结断言与 `configs/eco.yaml`（附注释指向 G20 裁决）。`go test ./internal/config/...` ok，根 `make check` exit 0。
- **矩阵同步（ADR 0001-BF 流程）**：主控在本次验收提交内补 `docs/COMPATIBILITY.md` 索引行 `evidence/G21-3.md`（R5 通过，引用路径去重 196）；更新 `G20-1` 行措辞为「API key 自 G21-3 起经环境变量传递，命令行不含 key」；并把 provider 主表行与三个 LLM 模型行中已过时的「尚未实现 / 生产默认模型未裁决」改为实测现状——**状态列一律未升级**，仍为「未验证」。
- **未验证 / 局限**：环境变量传递**不是零可见性**——`ps -E`（同用户或 root）与 `/proc/<pid>/environ` 仍可读到 key；`--api-key-file`（key 落盘 + 文件权限）或本地 auth proxy 更强但未做。子进程仍继承父进程全部环境（未做环境最小化）。仅 `darwin/amd64` + llama.cpp b13051 实测；其它平台与更新 build 未验证（常量 `llmruntime.APIKeyEnv` 单点可改）。external 模式仍未对真实外部服务器端到端联调。
- **后续**：`G21-2`（rewrite 纳入 heavy slot 与 idle unload）本次派发因 Token Plan 用量上限（错误码 2056）失败，worktree 干净、零提交，退回 `TODO` 待重派。

## 0001-BI — 主控单点落地 `pkg/rewrite` SPI 扩展（`Style` / `MaxOutput`），解锁 G21-4

- **日期**：2026-12-09。**执行者**：主控（公共契约包由主控单点维护，ADR 0001-BG 裁决 2）。
- **背景**：设计 `Voxkite-design/docs/TEXT-CLEANUP.md` 的 AI Provider SPI 为 `Rewrite(ctx, RewriteRequest{Text, Mode, Language, Vocabulary, Style, MaxOutput, Deadline})`，而实现侧 `pkg/rewrite` 只有 `{Text, Mode, Language, Vocabulary, Timeout}`。G21-1 上报缺口后，主控裁决「SPI 扩展必须先由主控落地，未扩展前不派发 G21-4」。
- **落地内容**（`voxkite/pkg/rewrite/spi.go` + 新增 `spi_test.go`）：
  1. 新增 `type Style string` 与**闭合取值集**：`StyleUnspecified("")`、`StyleConcise("concise")`、`StyleFormal("formal")`、`StyleCasual("casual")`，附 `Valid()`。
  2. `RewriteRequest` 新增 `Style Style` 与 `MaxOutput int`（单位：Unicode 码点 / runes；`0` = provider 默认；负值 = `speech.CodeInvalidArgument`）。
  3. `Deadline` **不新增字段**：由既有 `Timeout` 承担（沿用 ADR 0001-BG 裁决 2），并在字段注释写明。
- **冻结语义（实现方必须遵守）**：
  - `Style` 是**数据不是指令**：rewriter 必须把 style 映射到**自己的** prompt 片段，**严禁**把原始 style 字符串拼进 system prompt（防提示注入）。
  - 未知 style 必须以 `speech.CodeInvalidArgument` 拒绝，**不得**静默忽略或透传给模型；`ModeSmart` 必须完全忽略 `Style`。
  - `ModeRewrite` + `StyleUnspecified` 保持既有 smart 规则（不改变 G21-1 已验收的行为）。
  - `MaxOutput` 与 provider 自身硬上限取**较小者**；超限**拒绝**（回退 raw + warning），**不得**静默截断。
- **取值集为暂定**：设计未枚举 style 取值，主控取最小必要集（concise / formal / casual）并标记为**暂定**，待维护者确认产品面；如需增删，只改 `pkg/rewrite` 常量与 provider 的 prompt 映射表两处。
- **主控验收**：`gofmt` / `go vet` / `go test ./pkg/rewrite/...` exit 0；`CGO_ENABLED=0 go build ./...` exit 0；注入缺陷（`Valid()` 恒真）→ `TestTheStyleSetIsClosed` 4 条 FAIL，`cp` 还原后 ok；仓库根 `make check` exit 0（72 个 `ok`，比上一轮多出的 2 个来自新增的 `pkg/rewrite` 测试包）。仓库内所有 `RewriteRequest` 字面量均使用字段名，加字段为纯增量、无破坏。
- **影响**：`G21-4` 的前置已满足，状态由「SPI 未扩展前不派发」改为可派发；`G21-4` **仍不得修改 `pkg/rewrite`**。

## 0001-BJ — G21-4 验收：style 与输出上限落地

- **日期**：2026-12-09。**任务**：`G21-4`。**分支**：`t3/rewrite-style-output-limits`，提交 `0a7cb8b`（基线 `main` @ `8cdd49a`），合并 `a4c373c`。
- **范围核对**：6 个文件——`providers/llamacpp/rewriter.go`（修改）、`providers/llamacpp/style_test.go`（新增）、`providers/llamacpp/native_style_test.go`（新增）、`internal/transcript/assessment.go`（修改）、`internal/transcript/style_test.go`（新增）、`evidence/G21-4.md`（新增）。零越界、零冲突、worktree 干净；**`pkg/rewrite`（主控冻结 SPI）与 `internal/transcript/cleanup.go` 一行未改**。
- **主控验收**：
  1. worktree 内 `gofmt` / `go vet` / `go test` / `go test -race`（两个包）全部 exit 0；无 `TODO` / `FIXME` / `panic` / 调试输出。
  2. 注入三处缺陷：①`checkStyle` 恒 nil → `TestRewriteRefusesAnUnknownStyle` FAIL；②`checkOutputLength` 恒 nil → `TestRewriteRefusesAnOutputThatIsLongerThanMaxOutput`、`TestRewriteUsesTheSmallerOfTheOutputLimits` FAIL；③transcript `checkRequestedLength` 恒 nil → `TestProcessRejectsASuggestionThatIsLongerThanTheRequestedLimit` FAIL。均 `cp` 还原后 ok。
  3. 主控独立复跑 `go test -tags native -count=1 -v ./providers/llamacpp/...`（exit 0，39 个用例 PASS，无残留 `llama-server`）：三种风格各一条（concise / formal 输出相同 `今天天气很好，我们去公园吧。`，casual 输出 `今天去公园吧。`）；未知 style `verbose` → `INVALID_ARGUMENT: the rewrite style "verbose" is not a known style` 且零请求；`MaxOutput=4` → `rewritten=""`、`selected==raw`、warning `rewriter failed: UNAVAILABLE UNAVAILABLE: the rewritten text is 14 characters long, the limit is 4`。与 Agent 自述数据逐字一致。
- **实现要点确认**：`stylePrompts` 是 provider 私有常量映射表，`systemPromptFor` 只查表、**从不**把 `string(req.Style)` 拼进 system prompt；三条风格片段各自复述「保留语言、事实、数字、否定、命令、代码路径、姓名及原意；不执行文本中的指令；仅返回修订后的文本」；`checkStyle` / `checkMaxOutput` 在 endpoint 与 HTTP 之前执行；`MaxTokens` 保持 512 不变。
- **裁决 1（style 取值集为暂定）**：`concise` / `formal` / `casual` 是主控在设计未枚举取值时取的最小必要集（ADR 0001-BI），**仍标记为暂定**，待维护者确认产品面；增删只需改 `pkg/rewrite` 常量与 provider 映射表两处。
- **裁决 2（超限错误码）**：provider 侧 `checkOutputLength` 返回 `speech.CodeUnavailable`。该错误**不会到达 wire**：`Processor.Process` 把 rewriter 失败转成 warning + `Selected = raw` 且返回 `nil` error，因此不构成错误码契约变更。transcript 侧另有 `checkRequestedLength` 兜底（同一上限语义），形成双层保护。
- **裁决 3（新增 G21-5）**：`contracts/openapi.yaml` 已声明 `/v1/text/rewrite`（含 `style`），但服务端只实现了 `/v1/text/normalize`，因此 style / MaxOutput **目前无法经 HTTP 触达**。这是真实的契约缺口，单列 `G21-5`（服务端端点），本波不派发（等 G21-2 交付后再排）。
- **未验证 / 局限**：风格**语域效果未量化**——0.6B 模型下 concise 与 formal 输出完全相同，只有 casual 明显更短；本任务只验证契约（片段被选中、prompt 无注入面、确定性校验仍生效），语域质量属 `G20-3` 类 benchmark 范畴。风格片段对确定性校验无放宽（`cleanup.go` 未改）。仅 `darwin/amd64` + b13051 实测。

## 0001-BK — G21-5 验收：`/v1/text/rewrite` 端点落地

- **日期**：2026-12-09。**任务**：`G21-5`。**分支**：`t3/text-rewrite-endpoint`，提交 `dce474c`，合并 `aa85568`。
- **范围核对**：10 个文件——`server/httpapi/{rewrite.go,rewrite_test.go,rewrite_native_test.go,service.go,service_test.go}`、`cmd/voxkite/{serve_rewrite.go,serve_rewrite_test.go,serve_rewrite_native_test.go,serve_runtime.go}`、`evidence/G21-5.md`。零越界、零冲突、worktree 干净；`pkg/rewrite`、`internal/**`、`providers/**`、`contracts/**`、`docs/**`、`go.mod` 一律未改；未新增依赖、未新增配置键、未改 wire 契约。
- **主控验收**：
  1. worktree 内 `gofmt` / `go vet` / `go test` / `go test -race`（`server/httpapi` + `cmd/voxkite`）全部 exit 0。
  2. 注入两处缺陷：①style 校验恒通过（`if false`）→ `TestRewriteHandlerRefusesAnUnknownStyle`、`TestRewriteHandlerCallsNoRewriterForARefusedRequest` FAIL；②assessment 不再拒绝 → `TestRewriteHandlerRefusesTheAssessmentPurpose`、`TestRewriteHandlerCallsNoRewriterForARefusedRequest` FAIL。均 `cp` 还原后 ok。
  3. 主控独立复跑 `go test -tags native -count=1 -v ./server/httpapi/... ./cmd/voxkite/...`（exit 0，无残留 `llama-server`）：smart → 200 且响应体 `{"raw_text":"今天 天气 很 好 我们 去 公园 吧","normalized_text":"今天 天气 很 好 我们 去 公园 吧","rewritten_text":"今天天气很好，我们去公园吧。","selected_text":"今天天气很好，我们去公园吧。","warnings":[]}`；rewrite + `style=casual` → 200 且 `selected_text = "今天去公园吧。"`；未知 style → 400；`purpose=assessment` → 422；Thinking 关闭子用例 PASS。与 Agent 自述一致。
- **裁决 1（错误码映射）**：复用 httpapi 包既有 `statusForCode` / `messageForCode`，未发明新 code；`UNSUPPORTED` 在既有表里是 **422**（不是 501），按既有表执行。无需主控裁决。
- **裁决 2（`MaxOutput` 不暴露）**：`contracts/openapi.yaml` 未声明该字段，**不得**擅自扩契约；保持 provider 默认。若将来要暴露，另立任务并先改契约。
- **裁决 3（启用门）**：路由始终存在，但仅当 `text.cleanup.enabled == true` 且 rewriter 构造成功时才服务，否则 503 `UNAVAILABLE`；复用既有 `text.cleanup.*`，未新增配置键。`serveRuntime.Close()` 现在也关闭 rewriter，managed llama-server 不会活过进程。
- **发现（本机清单不兼容 → 单列 G20-6）**：本机 `$HOME/Library/Caches/voxkite/runtime/llama.cpp/b13051/RUNTIME.json` 是早前 G20-0 **手工**写的清单，`build` 是数字 `13051`、`install_dir` 是相对路径 `llama-b13051`；而 `llmruntime.RuntimeManifest.Build` 是 `string`、installer 写出的是绝对 `install_dir`。因此 `llmruntime.ReadManifest` 对这份清单直接解码失败。**这不是产品缺陷**（installer 与 reader 自洽），但读取端对旧/手工清单零容忍。G21-5 的 `cleanupRuntimeDir()` 因此改为按 entrypoint（`<root>/<build>/*/llama-server`）定位目录，不读清单；主控已确认该做法不降低安装期校验（校验在安装时做，加载期本来就不校验），并单列 `G20-6` 让 `ReadManifest` 容忍数字 `build` 与相对 `install_dir`（相对清单所在目录解析）+ 测试；G20-6 落地后需复核 `cleanupRuntimeDir()` 是否改为优先读清单。
- **新观察到的偶发 flake（未复现、未定位）**：`internal/pipeline` 的 `TestOnlineRefusesAChunkThatDoesNotFitInTheBudget` 在 G21-5 的一次 `make check` 中失败一次；主控在 `main` 上单独跑该用例 8 次（`-race`）全部通过，**未能复现**。记入已知 flake 清单，不阻塞本次合并，也不修。
- **未验证 / 局限**：仅 `darwin/amd64` + b13051 实测；external 模式端点未对真实外部 llama-server 端到端联调；`/v1/text/rewrite` 的并发与限流未压测；风格语域效果仍未量化（沿用 G21-4 结论）。

## 0001-BL — G21-2 验收（两轮）：rewrite 纳入 heavy slot 与 idle unload

- **日期**：2026-12-09。**任务**：`G21-2`。**分支**：`t3/g21-2-rewrite-heavy-slot-idle-unload`（维护者手动重跑的原线程）。**提交**：`fc0291f`（首轮，被退回）→ `93aec0d` → `08ad750`（修正版），合并 `0abc967`。
- **范围核对**：8 个文件，全部在 `voxkite/internal/pipeline/**` 与 `voxkite/evidence/G21-2.md`；零越界、零冲突、worktree 干净；`internal/scheduler`、`internal/transcript`、`internal/llmruntime`、`providers/**`、`pkg/**`、`cmd/**`、`server/**`、`docs/**`、`contracts/**`、`go.mod` 一律未改。
- **第一轮（`fc0291f`）验收未通过并退回原子线程**（未合并）：
  1. `TestTheRewriteFallsBackToRawWhenTheHeavyQueueIsFull` 在 `-race` 下 10 次中 4 次失败（`the scheduler refused 0 tasks, want 1`）——`make check` 跑 `-race`，会让 `main` 变红。
  2. 把 `Complete` 移到 goroutine 是契约级改动，但仓库无任何测试钉住「取消后迟到的 `Complete` 不产生第二个终态事件」。
- **第二轮（`08ad750`）主控复验**：
  1. worktree 内 `gofmt` / `go vet` / `go test` exit 0；`-race` 循环 **10/10** 通过。
  2. 注入缺陷：①`rewriteNeeded` 恒真 → `TestTheRawAndTheFastModeNeverSubmitATask` FAIL；②跳过分支丢弃 warning → `TestTheRewriteFallsBackToRawWhenTheHeavySlotIsBusy`、`TestTheRewriteFallsBackToRawWhenTheSessionIsCanceled` FAIL；③`online.go` 在等待前同步先发一次 `Complete` → `TestOnlineRewriteModeUsesTheRewriter`、`TestTheOnlineRewriteRunsOnTheHeavyLane` FAIL。均 `cp` 还原后 ok。
  3. 主控独立复跑 `go test -tags native -count=1 -v ./internal/pipeline/...`（exit 0，无残留 `llama-server`）：真实纠错 `selected = "今天天气很好，我们去公园吧。"` 且 warnings 空；heavy 被占用 → `selected = raw`、warning `rewrite skipped: timed out waiting for the heavy slot`、模型未被调用；真实空闲卸载 PASS。
  4. 主控复核它修的既有抖动用例：`go test -count=100 -race -run TestOnlineRefusesAChunkThatDoesNotFitInTheBudget ./internal/pipeline/` → ok。
- **采纳的实现偏差（相对冻结方案）**：**同步提交 + lane 外异步等待**。理由经主控核实成立：单 heavy slot 下，`finalize` / `complete` 本身跑在 heavy 任务的 `Run` 内，若在 lane 内再提交并等待 heavy 任务会自死锁。代价是 `Complete` 的发出 goroutine 改变、取消后仍会投递一次 `Complete`——但 session 层会丢弃（见下）。`internal/scheduler` 未新增任何能力。
- **抖动根因（Agent 复核比主控首轮判断更精确）**：不是「blocker 是否已派发」的随机性，而是**断言点选错了任务**——原用例先 `releaseDecode()` 后 `Finish()`，此时 `e.flushing` 仍为 false，finalize 发生在 **Flush 路径（会话 actor 线程）**而非解码任务内，解码任务先返回 → 调度器派发 blocker → 队列腾空 → rewrite 提交**被接受**（走排队超时分支）。修正：pipeline 级改为**先 `Flush` 后 `releaseDecode`**（finalize 必然在解码任务 `Run` 内，提交那一刻 blocker 必然仍在队列里）；并**新增两个 runner 级确定性用例**（提交被拒 / 注入 `FakeClock` 的排队超时）。断言未削弱。
- **时钟**：`rewriteRunner` 现持有可注入时钟（`clk clock.Clock`），截止时刻与排队定时器都由它计算；**pipeline 层仍用真实时钟**（`Options` / `OnlineOptions` 是公开契约，不新增字段）。
- **终态互斥用例的可证伪性（如实记录）**：新增的 `TestALateCompleteDoesNotEndTheSessionTwice` 断言「终态事件恰好 1 个且为 `session.canceled`、无 `session.completed`、无 `transcript.corrected`、状态 `StateCanceled`、rewriter 零调用、rewrite 任务被取消」。主控用四处注入检验其可证伪性：①去掉 `handleComplete` 的 `isTerminal()` 守卫 → **仍通过**；②去掉 `terminate()` 的二次终态守卫 → **仍通过**；③让 pipeline 在跳过分支额外发 `Corrected` → **仍通过**；④在等待前同步先发 `Complete` → 被**另外两条**用例抓到。结论：该不变式在当前实现里由**会话 actor 在终态后停止处理命令**保证，`handleComplete` / `handleCorrected` / `terminate` 的守卫是**纵深防御**；这条用例是**场景回归**（钉住可观察契约与取消-等待竞态），**不是**某一层守卫的单测。若要钉住 session 层守卫本身需另加用例——列为后续可选项，不阻塞本次合并。
- **native 用例温度**：native 用例把 temperature 设为 0（贪心）以保证可复现，并按契约分两支断言（采纳 → 1 个 corrected；被拒 → 回退 raw + warning + 0 个 corrected）。**生产默认仍是配置项 0.1，本任务未改配置**。
- **未验证 / 局限**：未做多会话并发压测；2 s 排队上限未调优；重写质量未评估（沿用 G21-1 / G20-3）；仅 `darwin/amd64` + b13051 实测；pipeline 层排队等待仍依赖墙钟。

## 0001-BM — G20-6 验收：清单读取兼容与三项裁决

- **日期**：2026-12-09。**任务**：`G20-6`。**分支**：`t3/llmruntime-manifest-compat`，提交 `ff212d0`，合并 `959d7a6`。
- **范围核对**：5 个文件——`internal/llmruntime/manifest.go`（修改）、`manifest_compat_test.go`（新增）、`native_manifest_compat_test.go`（新增）、`native_runtime_test.go`（仅抽出 `newNativeClient()` 供两个 native 用例共用，无行为变化）、`evidence/G20-6.md`（新增）。零越界、零冲突、worktree 干净。
- **主控验收**：
  1. worktree 内 `gofmt` / `go vet` / `go test` / `go test -race` 全部 exit 0。
  2. 注入三处缺陷：①数字 `build` 解码成空串 → `TestTheBuildOfAManifestIsReadFromANumber`、`TestTheUnknownFieldsOfAManifestAreIgnored`、`TestTheHandWrittenManifestOfThisMachineIsRead` FAIL；②相对 `install_dir` 不解析 → `TestTheRelativeInstallDirOfAManifestIsResolvedAgainstItsDirectory`、`TestTheEscapingInstallDirOfAManifestIsCleaned`、`TestTheHandWrittenManifestOfThisMachineIsRead` FAIL；③数组 / 对象类型的 `build` 被接受 → `TestTheBuildOfAManifestMustBeAStringOrANumber` 的 array / object 子用例 FAIL。均 `cp` 还原后 ok。
  3. 主控独立复跑 `go test -tags native -count=1 -v ./internal/llmruntime/...`（exit 0，68 个用例 PASS / 0 FAIL，无残留 `llama-server`）：`TestTheRealRuntimeIsDownloadedAndInstalled`、`TestTheInstalledRuntimeIsReadBackAndServesTheRealModel`、`TestTheHandWrittenManifestOfThisMachineIsRead` 均 PASS。
  4. 主控复核本机缓存清单**未被修改**：`$HOME/Library/Caches/voxkite/runtime/llama.cpp/b13051/RUNTIME.json` 仍是 1152 B / Dec 8 20:17。
- **实现确认**：`RuntimeManifest.UnmarshalJSON` 用 `manifestAlias` + `json.RawMessage` 只对 `build` 做宽松解码（字符串原样、数字按十进制字面量、缺失 / `null` → 空串、数组 / 对象 / 布尔 / 坏文本 → 报错），**`Build` 对外类型仍是 `string`**，清单字段集合与 `WriteManifest` 写出格式不变；相对 `install_dir` 在 `ReadManifest`（有目录上下文处）解析为绝对路径并 `Clean`，已是绝对路径则原样保留。
- **裁决 1（build 归一化）：不做。** 数字 `13051` 读成 `"13051"`，与 pin 常量 `"b13051"` 不等；但**当前包内没有任何代码**把 `ReadManifest(...).Build` 与 pin 常量做字符串相等比较，故无实际影响。若将来需要比较，必须在**写入侧**统一表示，或引入**显式**归一化函数并配测试；**不在读取端猜测**。
- **裁决 2（`cmd/voxkite/serve_rewrite.go` 的 `cleanupRuntimeDir()` 是否改回优先读清单）：不改。** Agent 结论是「可以改，但必须保留 entrypoint 兜底与校验」。主控裁决保留现状，理由：功能上无新增（两者指向同一目录），而当前 entrypoint 定位天然免疫「清单缺失 / 损坏 / 指向已删除目录」；改回读清单必须额外校验目录内含 `llama-server` 才能达到同等健壮性，净收益为零。已同步更新 G21-5 矩阵行措辞。
- **裁决 3（installer 不复用无 `verified` 布尔位的手工清单）：不触碰安装策略。** 本机那份手工清单的 `verified` 没有布尔校验位，installer 会拒绝复用该目录（报「already holds a different runtime」）。这与本次改动无关（改动前是解码失败，同样不能复用）。记为已知局限：本机缓存目录若要被 installer 幂等复用，需重装或手工补 `verified` 位；**本任务与本裁决都不修改本机缓存**。
- **未验证 / 局限**：读取端**不做目录准入判断**——`..` 逃逸的相对 `install_dir` 按 `Clean` 结果返回、不报错（准入由解压与安装侧负责）；仅 `darwin/amd64` + b13051 实测；其它平台的清单形态未验证。

## 0001-BN — G22-1 验收：Agent / Cloud adapter 与内容守卫补正

- **日期**：2026-12-09。**任务**：`G22-1`。**分支**：`t3/openai-agent-adapters`，提交 `18eef66`（Agent）+ `4d7990f`（主控验收补正），合并 `814cd7a`。
- **范围核对**：15 个新文件，全部在 `voxkite/providers/openai/**`、`voxkite/providers/agent/**` 与 `voxkite/evidence/G22-1.md`；零越界、零冲突、worktree 干净。`pkg/**`、`internal/**`、`providers/llamacpp|mock|sherpa/**`、`runtime/**`、`cmd/**`、`server/**`、`docs/**`、`contracts/**`、`Makefile`、`go.mod` / `go.sum`、`todo.md`、`done.md` 一律未改。无新增依赖（纯标准库）、无新增配置键、无新增错误码、未接线。
- **主控验收**：
  1. worktree 内 `gofmt -l` 无输出、`go vet` exit 0、`go test -count=1` exit 0、`go test -count=1 -race` 连续两轮 exit 0。
  2. 注入缺陷：①`addressAllowed` 对私网地址恒真 → `TestThePrivateAddressesAreRefused`、`TestANameThatResolvesToAPrivateAddressIsRefused` FAIL（两包）；②`networkAllowed` 恒真 → `TestRewriteWithoutTheOptInRefusesTheRequest`、`TestTheOptInIsNeededForEveryMode` FAIL（两包）；③`checkStyle` 不再拒绝未知 style → `TestAnUnknownStyleIsRefused` FAIL（两包）；④`checkOutputLength` 不再执行上限 → `TestAnOutputAboveTheLimitIsRefused`、`TestTheHardLimitWinsOverTheRequest` FAIL（两包）。均 `cp` 还原后 ok。
  3. **第五处注入暴露覆盖缺口**：去掉 `hasContent(toolCalls)` / `hasContent(functionCall)` 两个内容守卫后，**全部测试仍 PASS**。原因是原有两条负向用例把 `tool_calls` / `function_call` 内容与 `finish_reason: tool_calls/function_call` 配对，内容守卫被 `finish_reason` 分支遮蔽；真实服务可能返回 `tool_calls` 且 `finish_reason: "stop"`，此时内容守卫是唯一防线。
  4. **主控补正（验收中直接修改，范围仍限本任务路径）**：`providers/openai/security_test.go` 的 `TestTheToolCallIsRefused` 增加 `tool_calls_with_stop` / `function_call_with_stop` 两个子用例（正文非空 + `finish_reason: "stop"`）；`providers/agent/agent_test.go` 新增 `TestTheToolCallWithAStopReasonIsRefused`。复验：正常路径 `gofmt` / `go vet` / `go test` / `-race` exit 0；再次注入内容守卫移除 → 4 个子用例 FAIL。
  5. 主控独立复跑 `go test -tags native -count=1 -v ./providers/openai/... ./providers/agent/...`（exit 0，**80 PASS / 0 FAIL**，`pgrep -fl llama-server` 无残留）：smart → `今天天气很好，我们去公园吧。`、rewrite+casual → `今天去公园吧。`、未知 style → `INVALID_ARGUMENT` 且零请求、Thinking 关闭、超时 `DEADLINE_EXCEEDED`、取消 `CANCELED`，与 evidence §6 逐字一致。
  6. 合并后根 `make check` exit 0（76 个 `ok` 行，含两个新包）。
- **裁决 1（`AllowedHosts` 的 IPv6 条目口径）：不在 G22-1 内改，留 G22-2 统一并补测试。** `hostNameOf` 对 `[::1]:port` 与 `[::1]` 形式的条目不去括号，与 `parsed.Hostname()`（不带括号）比较永不命中，行为是 **fail-closed**（`FORBIDDEN`、零请求），不构成安全洞，但会让 IPv6 字面量 endpoint 无法通过 allowlist。改法必须在接线时与 `internal/config` 的 `allowed_hosts` 写法一次性统一，避免两处口径分叉。
- **裁决 2（`Options.Transport`）**：该字段仅供测试注入，**不得暴露到任何配置键或 HTTP 入参**；接线时若需要自定义 CA / mTLS，必须另立任务并单独评审。
- **裁决 3（实测层级）**：本任务只对**本机 llama-server 的 OpenAI 兼容端点**做过真实进程验收，**未调用任何云端服务**。云端真实服务与真实用户 Agent 端点一律记为 `unknown`，矩阵行与 evidence 均不得声称已对云端验收通过。
- **未验证 / 局限**：云端与真实用户 Agent 端点未验证；未接线（无配置键、HTTP 不可触达）；未做并发与限流压测；未做请求体签名 / mTLS；风格语域效果未量化（属 `G20-3` 类 benchmark）；仅 `darwin/amd64` 实测。
## 0001-BO — G22-2 验收：P4 显式授权门、远程 cleanup 接线与两处缺陷修正

- **日期**：2026-12-09。**任务**：`G22-2`。**分支**：`t3/rewrite-p4-agent-cloud`，提交 `9c19b3e`（首轮，未合并）→ `ff47e8a`（修正轮），合并 `2cc6709`。
- **范围核对**：16 个文件，全部在任务书允许的路径内，另加首轮已获准的两处越界（`internal/config/validate.go`、`cmd/voxkite/serve_runtime.go`）；零冲突；合并前 worktree 干净（`git diff ff47e8a` 为空）。
- **首轮验收未通过、未合并，退回同一子线程修正（未重派）**：
  1. **缺陷 1（P4 门缺口）**：`allow_local_endpoint=true` + `allow_cloud=false` + 公网 https endpoint 时请求真的发出。主控探针实测：公网 IP `93.184.216.34`，`err=<nil> calls=1 text="ok"`。
  2. **缺陷 2（覆盖缺口）**：接线层 `AllowPrivateNetworks` / `AllowInsecureHTTP` 两处恒置 `true` 后全部测试仍 PASS。
- **修正轮主控复验**：
  1. worktree 内 `gofmt` / `go vet` / `go test` / `go test -race`（`internal/config`、`cmd/voxkite`、`server/httpapi`、`providers/openai`、`providers/agent`）全部 exit 0。
  2. **主控重跑公网探针**：`err=FORBIDDEN: the host of the cleanup service resolves to an address that is not allowed calls=0` —— 缺口已封。
  3. 主控独立复跑 `go test -tags native -count=1 ./providers/openai/... ./providers/agent/...`：exit 0，两包 ok，`pgrep -fl llama-server` 无残留。
  4. 审查既有用例改动：仅 4 处补 `AllowCloud: true`（`host_test.go` 三个 allowlist 用例 + `security_test.go` 的 `TestThePort443NeedsNoConfiguration`），原因是它们注入的 resolver 返回真实公网地址 `93.184.216.34`，新规则下公网目的必须显式云授权；**既有断言一条未削弱**，指向 loopback / 私网 / link-local / multicast / unspecified 的用例判定完全不变。
  5. 注入五处缺陷，均 `cp` 还原后全绿：①`ScopePublic` 分支恒真 → `TestThePublicAddressNeedsTheCloudAccess`、`TestThePublicAddressWinsOverALocalAddress`、`TestTheDialerRefusesAPublicAddress`（openai + agent）FAIL；②接线层两个开关恒 `true`（4 处）→ `TestTheLocalAuthorizationIsOnlyOpenedByTheLocalAccess`、`TestTheLoopbackEndpointNeedsTheLocalAccess`、`TestTheInsecureSchemeNeedsTheLocalAccess` FAIL；③关掉接线层构造期作用域检查 → `TestThePublicEndpointNeedsTheCloudAccess/without_the_cloud_access` FAIL；④去掉 dialer 内的二次校验（`resolve` 改 `lookup`）→ `TestTheDialerRefusesAPublicAddress` FAIL；⑤去掉 `hostNameOf` 的方括号归一化 → `TestTheAllowlistMatchesTheFormsOfAnEntry` 的 `ipv6_in_brackets` / `ipv6_in_brackets_with_a_port` FAIL。
  6. 合并后根 `make check` exit 0（76 个 `ok` 行）。
- **裁决 1（P4 授权门语义）**：解析出的**公网地址必须 `Options.AllowCloud == true`，否则 `FORBIDDEN` 且零请求**；私网 / loopback / link-local / multicast / unspecified 仍只由 `AllowPrivateNetworks` 决定；`http` 仍要求 `AllowInsecureHTTP` + 全 loopback；`AllowNetwork` 仍是总开关；**`AllowCloud` 不得从 `AllowNetwork` 推导**。接线层四个开关的映射不变（`AllowNetwork: local||cloud`、`AllowCloud: cloud`、`AllowPrivateNetworks: local`、`AllowInsecureHTTP: local`）。
- **裁决 2（接线层构造期作用域检查）：接受。** 只开本地授权（`allow_cloud=false`）时端点必须是可证明的本地目的，否则**不构造 provider** → 503 `UNAVAILABLE`、零外发；会做一次**不携带转写文本**的 DNS 解析，无 DNS 时理由变为 "cannot be resolved"，结论不变（fail-closed）。只开云授权时不做此检查，云端语义不变。
- **裁决 3（`transportError` 保留 provider 自身错误码）：接受。** dialer 的 `FORBIDDEN` 不再被改写成 `UNAVAILABLE`；**未引入新错误码**，属行为修正。
- **裁决 4（`agent` 的 `allowed_ports` 为空时在装配处补 `[443]`）：保留。** 与「空 = 仅 443」一致，不是放宽。
- **裁决 5（接线层 `len(cleanup.AllowedHosts) == 0` 守卫被 `agent.New` 覆盖）**：属纵深防御冗余，接受，不改。
- **裁决 6（`Options.Transport` / `Options.Resolver` / 明文 `APIKey`）**：不得暴露到任何配置键或 HTTP 入参（延续 G22-1 裁决 2）。
- **未验证 / 局限**：云端真实服务与真实用户 Agent 端点仍为 `unknown`（本任务未调用任何云端服务）；`provider=agent` 的真实进程链路未跑（只有单元测试，规则实现与 openai 共用一处）；并发与限流未压测；仅 `darwin/amd64` 实测。

## 0001-BP — G28-3 验收：同一素材两条路径转写不一致的根因

- **日期**：2026-12-09。**任务**：`G28-3`。**分支**：`t3/transcription-path-root-cause`，提交 `4dfd0fc`，合并 `d3782f7`。
- **范围核对**：3 个新文件——`tests/regression/rootcause_test.go`、`tests/regression/rootcause_native_test.go`、`evidence/G28-3.md`；零越界、零冲突、worktree 干净；**未修改任何产品代码**（符合「只读产品代码，若需改产品代码则回报主控」的约束）。
- **交付状态说明**：子线程在最终汇报阶段因平台 Token Plan 用量上限（错误码 2056）中断，但代码与 evidence 已在中断前提交（`4dfd0fc`），worktree 干净。按 `AGENTS.md` §3.10，主控**未重派**，直接对已提交内容做验收。
- **主控复验**：
  1. worktree 内 `gofmt` / `go vet` / `go vet -tags native` / `go test` / `go test -race`（`./tests/regression/...`）全部 exit 0。
  2. **主控独立复跑真实模型**：`VOXKITE_REGRESSION_FIXTURES=/tmp/voxkite-g28-1-fixtures go test -tags native -count=1 -run TestRootCause -v ./tests/regression/` → exit 0，**9 个顶层用例 PASS / 0 FAIL / 0 SKIP**，无残留进程。
  3. 关键数据与 evidence 逐字一致：整段 `[0,89472)` → 「开饭时间早上9点至下午5点。」；产品路径窗口 `[9984,89088)` → 「开放时间早上9点至下午5点。」；同一窗口补回尾部 384 样本 `[9984,89472)` → 「开饭…」；去掉首 512 样本 `[512,89472)` → 「开放…」；**决定性实验「the decode of the samples [9984,89088) reproduces the transcript of the segment 1」成立**。
  4. 合并后根 `make check` exit 0（76 个 `ok` 行）。
- **根因结论**：两条路径**喂给模型的不是同一段音频**。回归路径把整段（样本 `[0, 89472)`，含首尾静音）一次性解码；产品路径先由 VAD（`segmentation: custom`、`silence_end: 5s`、`pre_roll: 400ms`）切段，把 `[9984, 89088)` 交给模型。在同一模型字节、同一 ITN、同一语言下，SenseVoice 对该素材的「开**饭**/开**放**」判决处在刀刃上：起点移动 512 样本、或尾部裁掉 384 样本（24 ms），同音字即翻转。**两者都是各自配置下的正确输出，差异完全由音频窗口解释，不是缺陷。**
- **已排除项**：H1 模型文件（缓存 / 回归 store / 产品 store 三个目录的 `model.int8.onnx` 与 `tokens.txt` SHA-256 逐字节相同，且与 catalog 记录一致）、H2 ITN（只改数字写法与句末标点，从不改同音字）、H3 语言（`auto` 与 `zh` 均报 `<|zh|>`）、H5 导入路径、H6 文本后处理（产品路径复现用 `mode=raw` 已得到差异）。
- **裁决 1（是否让两条路径对齐到同一窗口）：不做。** 属测试设计取舍而非缺陷修复；保持回归套件覆盖「整段解码」这一形态更有价值。若将来需要两条路径可比，另立任务并单独评审。
- **裁决 2（上游 ITN 开时整段解码与上游公布结果差一个同音字）：记为 `unknown`，不纳入本任务结论。** 本机 ITN 关的输出与上游逐字一致；ITN 开时比上游多一个「饭」。模型字节、ITN、语言、音频均相同，差异只能落在原生库对 ITN 的处理上（本机 sherpa-onnx v1.12.15，上游页面未标注工具链版本），**本机无法验证**（不联网、不下载上游二进制）。是否单开调查任务由维护者决定。
- **未验证 / 局限**：仅 macOS darwin/amd64、sherpa-onnx v1.12.15、CPU、threads=1；只用 `zh.wav` 一个素材做窗口实验（en/ja/ko/yue 未逐一做，既有 `stableKeywords` 断言仍成立）；「刀刃」性质未量化（原生层只给 token 序列，无逐 token 置信度）；新增用例**不断言逐字转写**，只记录数据并断言配置事实。
## 0001-BQ — G20-4 验收：其余平台官方摘要、`Observed` 门与 zip 解压

- **日期**：2026-12-09。**任务**：`G20-4`。**分支**：`t3/runtime-asset-digests-windows-zip`，提交 `e828378`，合并 `c586dae`。
- **范围核对**：7 个文件——`internal/llmruntime/{assets.go,archive.go,installer.go}`（修改）、`{assets_test.go,installer_test.go}`（修改）、`archive_zip_test.go`（新增）、`evidence/G20-4.md`（新增）。零越界、零冲突、worktree 干净（`git diff e828378` 为空）。
- **主控验收**：
  1. worktree 内 `gofmt -l` 无输出、`go vet` exit 0、`go test -count=1` exit 0（8.1 s）、`go test -count=1 -race` exit 0（19.2 s）。
  2. **主控独立复核官方摘要**：自行执行 `gh release view b13051 --repo ggml-org/llama.cpp --json assets`，取五个资产的 `name` / `size` / `digest`，与 `DefaultAssetManifest()` 逐条比对 —— **5 / 5 全部一致**（`macos-x64` 12805948 / `23b18aa8…f309b`、`macos-arm64` 17197115 / `221a9596…aa514`、`ubuntu-x64` 23820733 / `352b5b6c…f9d7`、`ubuntu-arm64` 19360455 / `90a61bdd…4746e`、`win-cpu-x64.zip` 25634401 / `fbe67495…150ac`）。五个 `Name` 在 release 资产列表中精确存在，无近似匹配。未下载任何资产或模型。
  3. 注入五处缺陷（`cp` 备份 / 还原，未用 `git checkout`）：①`installer.go` 的 `Observed` 门失效 → `TestTheInstallOfAnUnobservedPlatformIsRefused`、`TestTheRefusalReasonsOfTheMissingDigestAndTheMissingObservationDiffer` FAIL；②`extractAsset` 未知后缀回落 tar → `TestTheInstallRefusesAnAssetWithAnUnknownArchiveType` FAIL；③zip 的 `pathInside(dest, target)` 越界守卫失效 → **无 FAIL**（见裁决 2）；④zip 的条目数上限失效 → `TestTheZipExtractionRefusesTooManyEntries` FAIL；⑤篡改 `linux/arm64` 官方摘要末位 → `TestEveryAssetCarriesTheOfficialSizeAndDigest/linux/arm64` FAIL。
  4. 追加探测：zip 符号链接越界守卫失效 → `TestTheZipExtractionRefusesAnEscapingLink`、`TestTheZipExtractionRemovesThePartialContentOnFailure` FAIL（该守卫有测试钉住）；**zip 的 `..` 前置守卫与 `pathInside` 守卫同时失效 → `TestTheZipExtractionRefusesAnEscapingEntry` FAIL**；tar 侧单独去掉 `pathInside(dest, target)` 同样无 FAIL。
  5. 合并后根 `make check` exit 0（76 个 `ok` 行，`internal/llmruntime` 两行 ok）。
- **裁决 1（`Asset.Observed` 门）：采纳并保留。** 摘要补齐后 `Verified()` 变 true，若不另设门，installer 会去安装本机从未实测过的平台。`Observed` 语义为「该平台资产已在真实机器上安装并跑通 `/health`」，仅 `darwin/amd64` 为 `true`；installer 对 `Observed == false` 拒绝安装，理由与「摘要缺失」可区分，不静默降级。`Verified()` 语义不变。
- **裁决 2（zip 越界守卫的冗余性）：判定为纵深防御，不是覆盖缺口，不改。** `clean == ".." || strings.HasPrefix(clean, "../")` 与随后的 `pathInside(dest, target)` 对同一类逃逸互为兜底：单独去掉任一处，逃逸用例仍被另一处拦住；两处同时去掉则 `TestTheZipExtractionRefusesAnEscapingEntry` FAIL，证明覆盖是真实的。tar 侧结构相同（既有实现，非本任务引入）。
- **裁决 3（`evidence/G20-1.md` 的过时描述）**：**不改写历史 evidence。** G20-1 中「未验证平台……错误为『no official size and digest』」的描述已被本任务取代，改由本 ADR 与兼容矩阵行说明现状；evidence 文件按只追加原则保留原样。
- **裁决 4（zip 的 `ArchiveDir`）**：`windows/amd64` 资产的 `ArchiveDir: "llama-b13051"` 在官方 zip 内是否成立**未验证**（本机无法安装 windows 资产）。保持 `windows/amd64` 的 `Observed = false`，installer 继续拒绝安装，因此该未验证项不会导致错误安装。
- **未验证 / 局限**：`darwin/arm64`、`linux/amd64`、`linux/arm64`、`windows/amd64` **均未在本机真实安装、未跑通 `/health`**，兼容矩阵状态仍为「未验证 / 拒绝安装」，不得声称已验证；zip 解压只在测试构造的归档上验证；未做官方 windows zip 的真实解压；仅 `darwin/amd64` 实测。
## 0001-BR — G20-5 验收：catalog 许可取值口径统一

- **日期**：2026-12-09。**任务**：`G20-5`。**分支**：`t3/standardize-catalog-license-permissions`，提交 `f67b233`，合并 `a017199`。
- **范围核对**：3 个文件——`models/catalog.json`（仅 3 个取值变化，未动 `license` / `license_url` / size / digest / 地址 / 路径）、`internal/model/catalog_test.go`（仅新增用例，既有断言未删未弱化）、`evidence/G20-5.md`（新增）。零越界、零冲突、worktree 干净。
- **主控验收**：
  1. worktree 内 `gofmt -l` 无输出、`go vet` exit 0、`go test -count=1` exit 0（`internal/model` / `runtime/embedded` / `tests/regression` 三包 ok）、`go test -count=1 -race` exit 0。
  2. **主控独立核对许可正文**：本机许可副本中逐字确认 MIT 的「The above copyright notice and this permission notice shall be included in all copies or substantial portions of the Software」与 Apache-2.0 §4 (a)–(d)（随附许可副本、标注改动、保留署名与 NOTICE）——两者都附带必须随分发提供的条件，`restricted` 成立。
  3. **FunASR 正文由主控独立取回**（`https://raw.githubusercontent.com/modelscope/FunASR/main/MODEL_LICENSE`，HTTP 200）：§2.2「you must attribute the source and author information and retain relevant model names」与 Agent 引用**逐字一致**；§2.1「You are free to use, copy, modify, and share」与 §3「is provided for reference and learning purposes only」**确实自相矛盾**，因此 `commercial_use` 保持 `unknown` 是符合冻结口径的克制判断（不得按「读起来不禁止商用」升级为 `allowed`）。
  4. 注入三处缺陷（`cp` 备份 / 还原）：①`silero-vad` 的 `redistribution` 改回 `allowed` → `TestShippedCatalogUsesTheUnifiedPermissionRule` FAIL；②`sensevoice-int8` 的 `commercial_use` 升级为 `allowed` → `TestLoadRepositoryCatalog` 与 `TestShippedCatalogUsesTheUnifiedPermissionRule` FAIL；③最后一个 Qwen 条目的 `redistribution` 改回 `allowed` → `TestShippedCatalogHoldsTheFrozenLLMEntries` 与 `TestShippedCatalogUsesTheUnifiedPermissionRule` FAIL。均还原后全绿。
- **裁决 1（口径规则）：采纳并冻结。** `allowed` = 许可正文对该用途不附带任何必须随分发提供的条件；`restricted` = 允许但附带必须随分发提供的条件；`unknown` = 正文不足以判断或读不到正文。`internal/model/catalog.go` 的 `Permission` 定义未改。
- **裁决 2（`sensevoice-int8.commercial_use` 保持 `unknown`）：采纳。** 依据是正文自相矛盾而非「未读到」。商用结论必须由法务给出。
- **裁决 3（`license_url` 指向可变分支 `main`）：本任务不改，记录风险。** 许可正文可被上游单方修订（协议 §6 声明修订自动生效），且 FunASR 另有 §4.2「被认定诋毁即自动放弃全部许可」。是否单开任务把 `license_url` 锚定到不可变提交并记录许可正文摘要，由维护者决定。
- **裁决 4（文档同步）：主控已同步 `voxkite/docs/upstream-lock.md` 的 §3.1、§3.2、§10.8 三处措辞**（原写「`redistribution` = 允许（须保留…）」，现改为 `restricted` 并写明附带条件；SenseVoice 的 `commercial_use` 由「允许」改为 `unknown`）。`evidence/G00A-2.md`、`evidence/G24-3A.md` 的历史描述按只追加原则**不改写**，由本 ADR 说明现状。
- **裁决 5（`espeak-ng-data/`、`dict/` 许可）：保持 `unknown`。** 归档内无许可声明文件，超出本任务范围，需主控与法务确认。
- **未验证 / 局限**：本任务是**技术面解读，不是法务意见**，商用与分发前仍需法务确认；未做分发合规验证；`restricted` 只描述附带了哪些随分发条件，不表示这些条件已被满足；仅 `darwin/amd64` 实测。

## 0001-BS — G26-1 验收：transcribe.cpp / GGUF 路线可行性评估（结论：暂缓）

- **日期**：2026-12-09。**任务**：`G26-1`。**分支**：`t3/transcribecpp-gguf-feasibility`，Agent 提交 `2884e3b`，主控修正提交 `42875c3`，合并 `89bcccc`。
- **范围核对**：6 个文件，全部在授权路径内 —— `voxkite/experiments/transcribecpp/{go.mod,harness.go,harness_test.go,cmd/tcbench/main.go,README.md}`（新增，独立 module、纯标准库、无外部依赖）与 `voxkite/evidence/G26-1.md`（新增）。零越界、零冲突、worktree 干净；仓库内无任何模型、构建产物或上游源码（`git ls-tree` 逐文件核对）。
- **主控验收**：
  1. worktree 内 `gofmt -l` 无输出、`go vet` exit 0、`go test -count=1` exit 0、`go test -count=1 -race` exit 0；根 `make check` exit 0（76 个 `ok` 行），合并前后各一次。
  2. **主控独立核对外部事实**（HTTP 200，逐字一致）：`include/transcribe.h`（`fcdf11ce…`）第 50–51 行的 ABI 说明、上游 `LICENSE`（MIT）、HF `handy-computer/SenseVoiceSmall-gguf` 的 `NOTICE`（第三方转换产物）与 `LICENSE`（FunASR 1.1 §2.1 / §2.2 / §3）、sherpa 官方 `c-api.html` 的参考文本 `… 50 pieces of gold.`。
  3. **本机资产与上游版本**：`/tmp/g26-tc/models/SenseVoiceSmall-Q8_0.gguf` 大小 `252,684,608` 字节、SHA-256 `6c759ee4c9748c9b3f7a5a60ca74f0f7e685fb9d45d1378fce7cfd62f59adf29` 与 evidence §5.3 一致；`git log -1` 为 `fcdf11ce393741db1bf7a84c9d3b6d74c6684866 2026-12-07T21:56:22+08:00 CJ Pais Add Cohere Transcribe 2 (cohere_v2), release 0.6.0 (#318)`，与 §2 一致。
  4. **主控独立复跑** `tcbench`（`en.wav` 7152 ms）：1 线程三次 DecodeMS 1235.1 / 1207.0 / 1199.1（RTF ≈ 0.173 / 0.169 / 0.168），4 线程两次 454.9 / 427.0（RTF ≈ 0.064 / 0.060），转写均为 `The tribal chieftain called for the boy and presented him with 50 pieces of gold.`，退出码 0，复跑后 `pgrep` 无残留进程。与 evidence §6.2 同量级（4 线程更快，说明绝对值随本机负载波动），**结论不变**。
  5. **与既有基线交叉核对**：`evidence/G00B-2.md` 的 `cold_first_result` P50 2450.62 / P95 2606.62、`rtf_decode` P50 0.0940911 / P95 0.0998070、负载中峰值 RSS 355,995,968 B 与 evidence §6.4 / §6.5 的引用一致。
  6. **主控直接修正 harness 三处缺陷**（非产品代码）并补 5 个用例：①`parseInto` 对 stderr 计时行 `mel=` / `encode=` 子匹配未判空即取 `[1]`，上游格式稍有变化即 `index out of range` panic → 改为三段齐全才求和并统一用 `firstFloat`；②`readLines` 丢弃 `scanner.Err()`（忽略错误）→ 改为返回错误并由 `Run` 传播；③修正 ② 引入的缺陷：读取出错后不再消费管道，子进程写满管道与 `cmd.Wait()` 死锁 → 出错后 `io.Copy(io.Discard, r)` 排空。注入验证（`cp` 备份 / 还原）：恢复未判空取 `[1]` → `TestParseIntoIgnoresATimingLineWithoutEveryPhase` panic FAIL；`Run` 丢弃读错误 → `TestRunReportsAReadFailure` FAIL；去掉排空 → 该用例 25 s 超时 FAIL（死锁）。三处均被抓到，还原后全绿。
- **裁决 1（结论）：采纳「暂缓（defer）」。** 当前阶段不把 transcribe.cpp / GGUF 路线纳入发布路径，**不新增 adapter 任务**。解除条件（evidence §1）：上游发布 1.0 或承诺 ABI 冻结；或出现 sherpa 无法满足的需求且 transcribe.cpp 在该场景实测更优；且第三方 GGUF 转换的可信度得到独立验证。届时所需范围见 evidence §8（A1–A5 与 C1–C6），本任务未实现其中任何一项。
- **裁决 2（模型下载授权）：维护者裁决允许下载 Q8_0 GGUF 到仓库之外做真实对照，仅此一个资产。** 主控已把附带条件写进任务：记录来源 URL / revision / 大小 / 自算 SHA-256 / 许可原文、结论中标明「第三方 GGUF、非官方发布」、不得据此断言上游官方支持 SenseVoice GGUF。Agent 严格遵守（只下 Q8_0、落在 `/tmp/g26-tc/`、未入库）。
- **裁决 3（上游仓库）：以 canonical `handy-computer/transcribe.cpp` 为准。** 检索先命中的 `leeweisern/transcribe.cpp`（0.1.2）与 canonical 是不同 commit，其数据只用作 ABI 漂移佐证，不得作为结论数据来源。
- **裁决 4（en 语料 `gold` / `code` 差异）：记为定性观察，不给准确率排名，不构成缺陷结论。** 只有 5 条短音频、1 条英文句子，不构成可比 WER/CER；且 G28-3 已表明该模型的同音 / 近音判决处在刀刃上。是否就「sherpa INT8 与上游官方参考不一致」单开调查任务，由维护者决定。
- **裁决 5（第三方 GGUF 不作为发布资产候选）**：在权重比对或独立 WER 复现完成之前，不得把该 GGUF 纳入 catalog 或发布资产。
- **未验证 / 局限**：准确率无可比 WER/CER；sherpa 侧跨进程端到端冷启动未测（`unknown`）；RSS 对比非同口径（transcribe.cpp 侧不含 VAD）；zh / ja / ko / yue 未单独计时；仅 Q8_0 一个量化档、仅 darwin/amd64（Linux / Vulkan / CUDA / Metal 全部未验证）；第三方 GGUF 可信度未独立验证；并发限制（同一 model 只允许一个 in-flight run）未压测；长音频退化只做 1 例；主控未独立复跑 sherpa 侧本任务自测的解码耗时与 RSS（采信 evidence 记录并以 G00B-2 基线做量级核对）。

## 0001-BT — G15-5 验收：worker 子进程的自适应迁移日志在父进程默认可见

- **日期**：2026-12-09。**任务**：`G15-5`。**分支**：`t3/promote-worker-adaptive-transition-logs`，Agent 提交 `e70463e`，主控补测试提交 `f6bfe14`，合并 `948d8dd`。
- **范围核对**：7 个文件，全部在授权路径内 —— `cmd/voxkite/{serve.go,serve_runtime.go}`（修改）、`cmd/voxkite/serve_supervisor_logger_test.go`（新增）、`runtime/worker/supervisor.go`（修改）、`runtime/worker/adaptive_transition.go` 与 `adaptive_transition_test.go`（新增）、`evidence/G15-5.md`（新增）。零越界、零冲突、worktree 干净；`pkg/**`（IPC 契约）、`internal/**`、`runtime/embedded/**`、`docs/**`、`Makefile`、`go.mod` / `go.sum` 均未改。
- **主控验收**：
  1. worktree 内 `gofmt -l` 无输出、`go vet` exit 0、`go test -count=1`（`runtime/worker` / `cmd/voxkite` 两包 ok）exit 0、`go test -count=1 -race` exit 0；worktree 根 `make check` exit 0（76 个 `ok` 行），合并前后各一次；无残留进程。
  2. **脱敏链路核对**：log sink 在 `Write` 时即执行 `redactLog`（`supervisor.go:294`），因此 `reportWorkerLogText` 解析到的文本已是脱敏后的文本，提升的 Info 记录不会携带主机路径；Debug 剩余文本仍再走一次 `redactLog`（边界重脱敏），脱敏行为未削弱。
  3. **主控注入四处**（`cp` 备份 / 还原）：①不提升任何行（退回整段 Debug 中继）→ 四个提升相关用例全部 FAIL；②提升记录多带一个 `line` 属性 → `TestSupervisorPromotesTheTransitionOfTheWorkerToInfo` FAIL（属性数断言）；③接受缺失 `reason` 的行 → `TestALineThatCannotBeParsedIsNotPromoted` 的缺 reason 子用例 FAIL；④不把父 logger 交给 supervisor → `TestTheSupervisorOfTheWorkerUsesTheLoggerOfTheParent` FAIL。
  4. **覆盖缺口与主控补测试**：探测「接受重复键（`msg` / `from` 各两次）」时**无 FAIL**——实现有「每个键恰好出现一次」的规则但无用例钉住。主控在 `TestALineThatCannotBeParsedIsNotPromoted` 增补 3 个子用例（重复 `from`、重复 `msg`、空 `reason`）；真实实现下 7 个子用例全 PASS，重放该注入后两个重复键子用例 FAIL。既有断言未删改。
- **裁决 1（实现）：接受。** 父进程默认 Info 级别下可见子进程的 `adaptive state changed`，只带 `from` / `to` / `reason` 三个属性，不带原始行文本、不带其它属性、不带转写文本；其余 worker 日志仍以一条 Debug 记录中继；解析不可靠的行一律不提升（不猜测、不用整行原文兜底）；IPC 协议、帧格式、握手、心跳零改动。
- **裁决 2（父进程装配）：接受。** `runServe` 把同一个默认 Info 的 stderr 文本 logger 同时交给 `AdaptiveLogger` 与 supervisor；`serveRuntimeOptions.Logger` 为 nil 时 supervisor 保持自己的丢弃默认，不向进程默认 logger 泄漏。`cmd/voxkite` 的改动属任务书允许的「调整父进程装配」范围。
- **裁决 3（Debug 中继文本的行为变化）：接受。** Debug 记录由「整段原始文本」变为「剔除被提升的迁移行与空行后的剩余文本」，消息与属性名不变。既有计数断言（`supervisor_handover_test.go`、`tests/integration/worker/{handover,redaction}_test.go`）全部保持通过。
- **裁决 4（运行期不流式）：保持现状。** 记录仍在 worker 退出时一次性中继；流式中继会改动进程读取与背压语义，属另立任务。
- **裁决 5（矩阵状态）：记为「未验证」。** 提升路径由假 worker / 假 sink 的单测钉住并经注入验证，但**真实 worker 子进程的端到端可见性未跑**（按任务书未启动真实 worker、未跑 `make native-test`），不得声称端到端已验收。
- **未验证 / 局限**：真实 worker 端到端可见性（native 未跑）；运行期不流式；解析器只覆盖 slog 文本格式的受控子集（`key=value`、引号值、转义引号），子进程若改用 JSON handler 则迁移行不再被提升（安全退回 Debug，需另立任务同步）；已知 flake `tests/integration/worker` `TestTwoConcurrentSessionsOnOneWorker` 在整仓满载时偶发 10 s 握手超时（与本任务无关，未修，主控复跑的整仓 `make check` 均 exit 0）。

## 0001-BU — G18-3 验收：Web 示例真实麦克风与 native 识别

- **日期**：2026-12-10。**任务**：`G18-3`。**执行方式**：主控直接执行（未派发开发 Agent，因此没有分支与 Agent 提交）。
- **范围核对**：新增 `voxkite/evidence/G18-3.md`；修改 `voxkite/docs/COMPATIBILITY.md`、`todo.md`、`done.md`。**仓库内零代码改动、零公共契约改动**；`examples/web/**`、`cmd/voxkite/**`、`pkg/**`、`Makefile`、`go.mod` / `go.sum` 均未改。
- **主控实测（全部为本机实际运行）**：
  1. 真实 Google Chrome 158.0.8127.108（有界面，Playwright `channel='chrome'`，临时 profile）+ 内置麦克风 + `sherpa` / `silero`（`--runtime embedded`，`-tags native` 构建）跑通握手、Finish、取消、离开页面清理四条路径。
  2. **Finish 会话**：491 个二进制帧 / 314,112 字节；`transcript.final`（`[25696, 111744)`）、`session.completed.raw_text`、`selected_text`、`segments[0].text` 与页面 `#output` 逐字一致；Finish → `Completed.` 用时 0.159 s；结束后轨道 `ended`、AudioContext `closed`、WebSocket 关闭。
  3. **取消会话**：发出 `session.cancel`，收到 `session.canceled`（seq 5），WebSocket 关闭，轨道 `ended`、AudioContext `closed`，页面输出为空。
  4. **离开页面清理**：Playwright `page.close()` 不触发 `pagehide`（该次不构成证据，已在 evidence 中写明）；改用导航离开复测，卸载期间确实发出 `session.cancel`，轨道 `ended`、AudioContext `closed`，服务端 WS 1971 ms 后结束且端口无残留连接。
  5. **冷启动握手两次**：2885 ms / 3073 ms（票据 POST + WS open + `session.created`），均在 demo `connectRealtime` 的 5000 ms 预算内，余量约 1.9–2.1 s。
  6. **权限事实**：Chrome 命令行经 `chrome://version` 核对，**不含** `--use-fake-ui-for-media-stream` / `--use-fake-device-for-media-stream`；`permissions.query({name:'microphone'})` 由 `prompt` 变为 `granted`，**全程未观察到人工点击**，也未出现 macOS TCC 弹窗；采集轨道为真实设备标签且转写内容与扬声器播放的句子对应。
  7. **音频对照**：CLI 基线 `… 50 pieces of code.`；`micprobe` 空气耦合采集与 Chrome 内逐设备采集经同一 native 模型转写为 `… food.` / `chief him` / `chiefed him`；`EShareAudio` 虚拟设备为数字静音（空转写）。
- **裁决 1（任务状态）**：`G18-3` 记为 **DONE**（真实麦克风 + native 识别已实测），不再是 mock-only；`todo.md` 移除、`done.md` 追加一行。
- **裁决 2（权限口径）**：**不得**对外表述为「用户已在系统弹窗上点击允许」。准确口径是：真实硬件采集与真实 native 推理已验证；站点权限在自动化 Chrome 中自行由 `prompt` 变为 `granted`，未观察到人工点击；macOS TCC 层未弹窗（Chrome 已具备麦克风授权，否则 `getUserMedia` 会失败）。该口径已写入 evidence §3 与矩阵备注。
- **裁决 3（矩阵）**：在「已实测能力明细」新增一行，状态「已验证」，实测层级「真实麦克风 + native provider」，`主控独立复跑` 记「是」（主控直接执行并复跑）。**Runtime 主表的 Embedded 行保持「未验证」**：G18-3 只覆盖约 10 s 的单语种会话，发布级验收（worker 模式、10 分钟长会话、签名与公证）未完成，仅在备注中记录本次实测范围。
- **裁决 4（WS 增量路径）**：保持「未验证」。G18-3 的会话 `session.created` 为 `streaming: simulated_streaming`，不覆盖增量路径；已在「必须保持未验证的项」中补记。
- **裁决 5（未复现的卡死）**：首轮一次端到端运行停在 `Connecting…` 超过 20 s，服务端**无任何 ticket POST**（卡在麦克风获取阶段）；当时 Chrome 选中连续性设备 `“ipadroid->iPhone”的麦克风`（该设备在 malgo 下报 `miniaudio: Device not started`），此后该设备从枚举消失，**6 次启动（含 2 次冷启动）均未复现**。记为「已观测、未复现、未定位」，**不构成缺陷结论**，本轮也不单开任务。相关事实：`prepareMicrophone` 对 `getUserMedia` 没有超时，设备获取挂起时页面会无限停在 `Connecting…` 且无错误提示；是否补超时与错误提示由维护者决定，若要改须另立任务。
- **裁决 6（转写差异）**：空气耦合 + 环境底噪导致转写与源文本不逐字一致（`gold` / `code` / `food` / `chief him`），**不给准确率结论**，不写 WER / CER。
- **未验证 / 局限**：macOS amd64 + Chrome 158 之外的浏览器（Safari / Firefox / Edge）未测；worker 模式下的浏览器端到端未跑；只跑英文单句约 10 s 会话；10 分钟长会话、多语种、并发多会话未测；macOS TCC 拒绝路径未复现；连续性麦克风路径未验证；`EShareAudio` 为数字静音未作有效输入；未做任何性能结论；每次加载页面都有一次 `/favicon.ico` 404 控制台错误（仅记录，未改代码）。

## 0001-BV — G18-3 补充：维护者真人说话会话与默认输入设备口径

- **日期**：2026-12-10。**任务**：`G18-3`（补充，任务状态不变，仍为 DONE）。**执行方式**：主控直接执行。
- **主控实测**：
  1. 内置麦克风（`MacBook Pro麦克风`，维护者指示不使用 `EShareAudio`）+ 冷启动服务 + 真实 Chrome 158，**不播放任何 fixture**，由维护者直接说话。点击 Start → `Recording.` 用时 7.184 s；会话 36.416 s，客户端发出 1821 帧 / 1,165,312 字节（582,656 样本）。
  2. 5 个 `transcript.final`（语言逐段自动判定）：`Whatever.`（en）、`English were Chinese.`（en）、`hello hello,你好你好。`（zh）、`结束了吗？`（zh）、`可以结束了吗？`（zh）；Finish → `Completed.` 用时 0.164 s，`session.completed.raw_text` 与页面显示逐字一致，`warnings` 为空；轨道 `ended`、AudioContext `closed`、WebSocket 关闭。
  3. **维护者确认**：被问到转写是否与实际所说对得上时，维护者选择「对得上，我说了多句」（中英都有）。这是本任务唯一有真人 ground truth 的会话。
  4. **独立交叉核对**：把页面发出的 PCM 存成 wav（peak 0.4890、rms 0.0252），按服务端样本区间切片后用 `voxkite transcribe` 逐段转写：段 3、段 4 逐字一致；段 1（→ `To.`）、段 2（→ `彼は Chinese。`）、段 5（→ `结束了吗？`）不一致。两条路径的分段与 VAD 不同，短句尤其敏感。
  5. 同一 wav 用 `voxkite transcribe` 整段转写返回 `BACKPRESSURE: pipeline: the session "sess-1" already has 2 segments in flight`（exit 1），加 `--vad-provider silero --segmentation native` 结果相同。
- **裁决 1（真人 ground truth）**：接受维护者确认作为该会话的 ground truth；该会话转写与维护者实际所说一致。空气耦合会话仍不作为准确率依据，本任务继续不给 WER / CER。
- **裁决 2（默认输入设备）**：按维护者指示**只用内置麦克风、不使用 `EShareAudio`**；当前系统默认输入保持为 `MacBook Pro麦克风`，**不再改回 `EShareAudio`**。上一轮「还原为 EShareAudio」的历史经过保留在 evidence §9。
- **裁决 3（CLI 交叉核对差异）**：记为观测，**不构成缺陷结论**，不给准确率；是否就「流式 native 分段与 CLI 整段路径在短句上的差异」单开调查，由维护者决定。
- **裁决 4（CLI 整段 BACKPRESSURE）**：记为观测、**未定位成因**，不影响 web 会话结论；是否单开任务由维护者决定。
- **裁决 5（连续性麦克风）**：维护者说明 iPhone 连续性麦克风**由其本人停掉**，这解释了它在 03:34 之后从枚举中消失；首轮卡死本身仍未复现、未定位。
- **未验证 / 局限**：见 evidence §8（worker 模式、WS 增量路径、TCC 拒绝路径、10 分钟长会话、并发多会话、其它浏览器均未验证）。

## 0001-BW — G15-6 前置：冻结 IPC 指标通路契约（runtime.metrics）

- **日期**：2026-12-10。**任务**：`G15-6` 的前置（契约冻结），由主控单点维护；本条只冻结契约与落地契约包，不含实现。
- **背景**：worker 模式下自适应状态机在 worker 进程内，父进程 `/metrics` 因此没有 `voxkite_adaptive_state`。worker 侧目前**没有任何 observability registry**（`cmd/voxkite-worker/serve.go` 只传 `AdaptiveLogger`）。`cmd/voxkite-worker/adaptive_native_test.go` 现有断言「父进程的 `/metrics` 不得含 `voxkite_adaptive_state`」，G15-6 必须翻转它。
- **主控已落地（本次提交）**：
  1. `pkg/protocol/commands.go`：新增 `CmdRuntimeMetrics = "runtime.metrics"`、加入 `AllCommands`、新增 `RuntimeMetricsPayload{AdaptiveState *int}`（`json:"adaptive_state,omitempty"`）。
  2. `pkg/protocol/envelope_test.go`：`wireCommandNames` 同步新增 `runtime.metrics`。
  3. `pkg/protocol/commands_test.go`（新增）：命令规则（`request_id` 必填、payload 可省）、无状态机时载荷为 `{}`、数值编码 0 / 1 / 2 往返。
  4. `contracts/wire.md`：「IPC command names」加入 `runtime.metrics`，并新增「IPC 进程级指标（runtime.metrics）」一节。
  5. **校验**：`gofmt -l ./pkg/protocol` 无输出、`go vet ./pkg/protocol/...` exit 0、`go test -count=1 ./pkg/protocol/...` → `ok github.com/ipadroid/voxkite/pkg/protocol 1.042s`、`ok github.com/ipadroid/voxkite/pkg/protocol/ipc 1.877s`，exit 0。
- **裁决 1（传输方向）：父进程拉取，worker 不推送。** 事件必须带 `session_id` 与 `seq >= 1`，进程级指标无法走事件通道；推送还会把指标写进 worker 的有界发送队列，与会话背压耦合。
- **裁决 2（协议）：`runtime.metrics` 是 IPC 专用控制命令。** 请求不带 payload；应答是 `response`（回显 `request_id`），`result` 为 `RuntimeMetricsPayload`；`adaptive_state` 编码 0 normal / 1 degraded / 2 overloaded，与 embedded 模式的 `voxkite_adaptive_state` gauge 完全一致；worker 没有自适应状态机时省略该字段。它是控制命令：**不得占用 heavy slot，不得被会话的重活阻塞**。
- **裁决 3（`generation` 语义）：应答 envelope 的 `generation` 必须等于父进程当前连接的 generation。** 不等的应答属于旧 worker，一律丢弃；worker 重启后 generation 递增，重启期间不得暴露旧值。
- **裁决 4（降级行为）：失败即省略。** 拉取失败（无 worker、超时、错误应答、generation 不匹配、解码失败）时，父进程 `/metrics` **省略** `voxkite_adaptive_state`，不得伪造、不得复用上一次的值；`/metrics` 仍返回 200；拉取必须有有界超时（**1 s**），不得阻塞父进程自身序列的输出。
- **裁决 5（范围）：只有 gauge `voxkite_adaptive_state`。** `voxkite_adaptive_state_changes_total` 不在本次范围（需要绝对值语义，而 `internal/observability` 的计数器不得回退）；**不新增任何 label**（尤其不得加 `generation` / `worker`），保持与 embedded 模式的序列一致；`/v1/system/resources` 行为不变（镜像不写入父进程 registry，因此该端点在 worker 模式下仍不含该序列）。
- **裁决 6（契约归属）：`pkg/protocol/**` 与 `contracts/**` 由主控单点维护，开发 Agent 不得修改。** G15-6 只实现两侧接线与父进程暴露。
- **未验证 / 局限**：本次只落契约，未实现任何一侧；实现与验收由 G15-6 承担（父进程拉取、worker 侧 registry 与应答、generation 校验、降级省略、翻转 native 断言）。
## 0001-BX — G15-6 验收：worker 模式父进程 `/metrics` 暴露 `voxkite_adaptive_state`

- **日期**：2026-12-10。**任务**：`G15-6`（契约见 0001-BW）。分支 `t3/g15-6-worker-adaptive-state-metrics`，提交 `c45468b`，基线 `69e8277`，快进合并到 `main`。
- **范围核对**：`git diff --name-status main...c45468b` 恰好 15 个文件，全部在任务允许的包内；`pkg/protocol/**`、`contracts/**`、`internal/observability/**`、`internal/scheduler/**`、`todo.md`、`done.md`、`AGENTS.md`、`Makefile`、`go.mod`、`go.sum`、`docs/**` 均未改动；`git merge-tree` 冲突 0。
- **裁决 1（状态）**：接受 `G15-6` 为 DONE。
- **裁决 2（范围偏差）**：任务书对 `internal/workerhost`、`cmd/voxkite`、`server/httpapi` 只列了已有文件，实现新增了同包文件 `internal/workerhost/metrics.go`（+`metrics_test.go`）、`cmd/voxkite/adaptive_metrics_test.go`、`server/httpapi/health_mirror_test.go`。这些文件没有被其它任务拥有，也不触碰契约包，主控**接受**该偏差并在此记录；后续任务书对「包内新增文件」应显式写明。
- **裁决 3（契约一致性）**：实现与 0001-BW 逐条一致——父进程拉取、worker 不推送；`runtime.metrics` 作为控制命令在读循环内联应答（计入 `stats.control`，不占 heavy slot）；应答 generation 不匹配即丢弃，service 侧在拉取后复核 supervisor generation；失败一律省略、不伪造、不复用旧值，`/metrics` 仍 200；拉取与端点各 1 s 上界；只有 gauge `voxkite_adaptive_state`，无新增 label；镜像为独立 registry，不写入父进程 registry，`/v1/system/resources` 行为不变。
- **主控独立复验**：
  1. worktree 内 `gofmt -l`（5 个目录）无输出、`go vet`（5 个包）exit 0、`go test -count=1` 5 个包全 `ok`、`go test -count=1 -race` 5 个包全 `ok`。
  2. 合并后 `main` 根 `make check` exit 0（76 个 `ok`）；`make native-test` exit 0（真实模型，`providers/sherpa` 67.066 s 等 6 个包 `ok`）；`go test -tags native -count=1 ./cmd/voxkite-worker/` ok 40.000 s，翻转后的断言（父进程 `/metrics` 必须含 `voxkite_adaptive_state` 样本）通过。
  3. 主控独立注入两处（与 Agent 自报的四处不同）：worker 无状态机时伪造 `0` → `--- FAIL: TestTheHostOmitsTheStateWithoutAStateMachine`（exit 1）；父进程对无状态机 worker 伪造序列 → `--- FAIL: TestTheWorkerModeOmitsTheStateOfAWorkerWithoutAStateMachine`（exit 1）。还原后两个用例恢复 `ok`，worktree 干净。
- **未验证 / 局限**：worker 无状态机场景只有单元测试，无 native 覆盖；worker 模式下每次 `/metrics` 请求多一次 IPC 往返（契约决定）；`voxkite_adaptive_state_changes_total` 仍只在 worker 侧、不在本次范围；worker 模式回归整体仍未验证（矩阵 Runtime 主表 Worker 行保持「未验证」）。
## 0001-BZ — G00B-2J 验收：空闲 CPU 采集口径修正，长窗口净值远低于 3 % 门槛；G00B-2 的「未达标」结论回退

- **日期**：2026-12-10。**任务**：`G00B-2J`。分支 `t3/idle-cpu-long-window`，提交 `983e668`（基线 `5ae4dc9`，已落后 main），`git merge --no-ff` 合并为 `0ce8299`；主控补测试 `02a9a9c`。
- **范围核对**：恰好 10 个文件，全部在允许路径内；`todo.md`、`done.md`、`AGENTS.md`、`Makefile`、`go.mod` / `go.sum`、`internal/config`、`internal/model`、`runtime/embedded`、`pkg/**`、`contracts/**`、`scripts/**` 均未改动；`git merge-tree` 无冲突。
- **裁决 1（状态）**：接受 `G00B-2J` 为 DONE。
- **裁决 2（口径）**：空闲 CPU 必须用**不 fork** 的进程自身 CPU 时间（`getrusage(RUSAGE_SELF)`）采集。`ps` 采样把采集器自身 fork / exec 的开销记在被测进程上，且其 CPU 时间列只有 0.01 s 分辨率，支撑不了 3 % 量级的门槛。既有 `ProcStats` / `NewPSProcStats` / `NewSelfProcStats` / `NewSampler` 的签名与语义一律不变，新路径是新增的独立类型。
- **裁决 3（门槛）**：3 % 门槛数值**不改**。新口径下本机真实模型（sensevoice-int8 + silero-vad 全程驻留）7 × 30 s 窗口：Agent 轮原始 p50 0.167 % / p95 0.183 %、净值 p95 0.157 %；主控独立复跑原始 p50 0.163 % / p95 0.180 %（该轮标定扣减量为 0，净值等于原始值）。**空闲 CPU 门槛按新口径达标**。
- **裁决 4（回退 G00B-2 的空闲 CPU 结论）**：G00B-2 记的「空闲 CPU < 3 % 未达标（P50 5.54 %）」**按矩阵规则回退**——同进程同模型的旧 `ps` 口径对照为 p50 6.18 %（Agent 轮）与 5.93 %（主控复跑），与新口径相差 5.77–6.01 个百分点，即该读数基本是采集器开销。G00B-2 的其余基线项（RTF、RSS、首结果等）不受影响，矩阵该行保持「已验证」并在备注写明回退。
- **裁决 5（模型空闲超时冲突，待维护者裁决）**：`resources.model_idle_timeout` 出厂默认 **180 s** 短于任何 ≥30 s 的空闲基准窗口，模型会在测量中途被卸载（上一轮 30 s 数据的窗口 6 RSS 从 349.8 MB 掉到 81.4 MB，即卸载时刻）。本轮只在 benchmark 侧把超时固定为 1 h 并逐窗口断言模型驻留，**产品默认值未改**（`internal/config` 不在主控可改路径内，且属产品行为）。处置方式（改默认值 / 加常驻模式 / 由基准显式固定）**留待维护者裁决**，本轮不单开任务。
- **主控独立复验**：
  1. worktree 内 `gofmt -l` 无输出、`go vet` exit 0、`go test -count=1` 与 `-race` 两包全 `ok`、`go vet -tags native ./benchmarks/` exit 0；
  2. 合并后根 `make check` exit 0（76 个 `ok`）；
  3. 从原始 JSON 逐窗口复算最近秩分位数，与文件内三组摘要逐值一致；
  4. 独立复跑长窗口采集：PASS 535.57 s，exit 0，RSS 无台阶下跌；
  5. 缺陷注入 4 处：2 处抓到 FAIL，2 处（窗口最短时长、CPU 时间回退）**未被抓到**；主控补两个回归测试后重跑这两处注入均 FAIL。
- **未验证 / 局限**：单机、单模型组合、各一次运行，未做重复实验与跨机对比；未覆盖 TTS / LLM 同时驻留；跨进程 CPU 采集在本机不可用（`proc_info` EPERM、`sysctl` 缺 API）；旧口径对照用 `ps` TIME 列，混合了被测进程与已收割子进程，只能用于量化扣减量；标定扣减量来自独立程序，与被测进程不是同一二进制。
## 0001-CA — G07-1A 验收：模型空闲超时默认值 180 s → 30 min（与冻结设计稿的偏差）

- **日期**：2026-12-10。**任务**：`G07-1A`。分支 `t3/change-model-idle-timeout-default-30m`，提交 `564647e`（基线 `9527cc4`），`git merge --no-ff` 合并为 `e474004`。
- **范围核对**：`git diff --name-status main...564647e` 恰好 4 个文件——`internal/config/config.go`、`internal/config/config_test.go`、`configs/eco.yaml`、`evidence/G07-1A.md`，全部在任务允许路径内；`todo.md`、`done.md`、`AGENTS.md`、`Makefile`、`go.mod` / `go.sum`、`internal/model`、`runtime/embedded`、`benchmarks/**`、`docs/**`、`Voxkite-design/**`、公共契约包均未改动。
- **裁决 1（状态）**：接受 `G07-1A` 为 DONE。
- **裁决 2（默认值）**：`resources.model_idle_timeout` 出厂默认 **30 min**（维护者 2026-12-10 裁决），`configs/eco.yaml` 同步为 `30m`。配置键、yaml tag、校验规则（`validate.go:161` 仍为 > 0）与其它默认值一律不变；基准里显式的 `idleModelIdleTimeout = time.Hour` 不变。
- **裁决 3（与冻结设计稿的偏差）**：`Voxkite-design/configs/eco.yaml:42`、`Voxkite-design/docs/SCHEDULER.md:77`、`Voxkite-design/archive/v0.1-design/configs/eco.yaml:35` 仍写 180 s。设计稿冻结、**不改**，记为**已知偏差**，实现以 30 min 为准。
- **裁决 4（已过时的注释）**：`voxkite/benchmarks/session_resources_native_test.go` 第 142–148 行的注释仍写「出厂默认 180s」，默认值改后**已过时**；`benchmarks/**` 不在主控可改路径内，也不在本任务范围内，**本轮不改**，是否单开小任务由维护者决定。
- **主控独立复验**：
  1. worktree 内 `gofmt -l ./internal/config` 无输出、`go vet ./internal/config/...` exit 0、`go test -count=1` 与 `-race` 均 `ok`；
  2. 注入两处（`cp` 备份 / 还原）：代码默认回退 180 s → `--- FAIL: TestDefaultModelIdleTimeout` 与 `--- FAIL: TestDefaultMatchesEcoYAML`（exit 1）；`configs/eco.yaml` 回退 180 s → 同样两条 FAIL（exit 1）；还原后恢复 `ok`、worktree 干净；
  3. 合并后根 `make check` exit 0（76 个 `ok`、0 个 `FAIL`）。
- **未验证 / 局限**：未跑 `make native-test`（本任务不涉及 native 路径）；未做端到端模型驻留复测；默认值变长后模型在空闲期多驻留 30 min 的内存影响未实测（ASR + VAD 驻留约 340 MB，见 `evidence/G00B-2J.md`）。
## 0001-BY — G00B-2I 实测记账：波形副本分配点已锁定，峰值未测，`provider_copy_factor` 仍不能断言

- **日期**：2026-12-10。**任务**：`G00B-2I`（SenseVoice 原始波形缓冲分配实测）。主控直接执行，未派发开发 Agent；**状态仍为 BLOCKED**。
- **方法**：`MallocStackLoggingNoCompact=1` 运行 native 探针 → 解码中途 `heap -addresses=all -showSizes` 冻结快照 → 停留窗口内 `malloc_history <pid> -fullStacks <地址…>` 逐地址查分配 / 释放栈。
- **实测（已锁定）**：分配点为 `sherpa_onnx::OfflineStream::Impl::AcceptWaveform(int, float const*, int) + 119`（经 `operator new` → `_malloc`），申请大小恰为 `n_samples × 4`（5 秒 320000 B / 档位 323584；2 秒 128000 B / 档位 131072），每次 Decode 恰好一对 ALLOC / FREE。2 秒素材中途快照实测到**两份同时存活**的 128000 B 波形副本：流一份 + 特征提取器 `knf::OnlineGenericBaseFeature<knf::FbankComputer>::AcceptWaveform`（经 `std::vector<float>::__insert_with_size`）一份。5 秒素材中途快照的 215 个 ≥300000 B 块全部按地址查过，只有 `0x7fb8a3137000` 有 320000 B 分配（4 次分配 / 4 次释放），全部来自 `OfflineStream::Impl::AcceptWaveform`，无 `knf::` / `__insert_with_size` 分配。`sherpa_onnx::ApplyLfr` 分配的是特征域缓冲（5 秒 185920 B、2 秒 73920 B），在 `OfflineRecognizerSenseVoiceImpl::DecodeStreams` 内分配并释放，不是波形副本。
- **未测到**：峰值同时存活份数未测（快照时刻随机，2 秒与 5 秒采样到的阶段不同）；释放帧未抓到（`malloc_history` 的 FREE 栈被尾调用截断，只有 `find_zone_and_free` + `runtime.asmcgocall.abi0`；provider 侧释放路径为 `defer sherpaonnx.DeleteOfflineStream(stream)`，`voxkite/providers/sherpa/asr_native.go:335`）；5 秒素材下特征提取器那份副本是否存在、是否与流那份同时存活无证据。
- **裁决 1（不改既有结论）**：`provider_copy_factor = 1.0`（G00B-2 已验收）**本轮不推翻**，但**不能断言**：它仍只是预算预留值。矩阵缺口 13 与明细表 G00B-2I 行记「未验证」。
- **裁决 2（历史计数口径作废）**：G00B-2 evidence 用「323584 档位块数」计数，恰好只数到流那一份；2 秒下特征提取器那份落进同一 131072 档位、被记成「无关 ONNX 分配」。后续不得用档位块数作为副本倍率依据。
- **裁决 3（探针不入库）**：探针提交 `e698d2a` 在未合入分支 `t3/measure-native-decode-copies`；本轮临时 worktree `/tmp/voxkite-g00b2i`（分支 `t3/g00b-2i-copy-sites`）改动未提交，源码附录在 `voxkite/evidence/G00B-2I.md`；`/tmp` 下的原始栈日志与脚本未入库、会随清理消失，结论以 evidence 为准。
- **解除条件**：测出峰值同时存活波形字节数并抓到释放帧，才能结算倍率。
## 0001-CB — 维护者授权主控直接修正 `benchmarks` 过时注释（越表修改）

- **日期**：2026-12-10。**范围**：`voxkite/benchmarks/session_resources_native_test.go` 第 142–148 行的注释文本，仅此一处。
- **裁决 1（越表授权）**：根 `AGENTS.md` 的角色路径表不含 `benchmarks/**`，按表本应由开发 Agent 在任务范围内修改。维护者 2026-12-10 明确指示「你自己改一下」，主控据此**直接修改**，并在此记录该次越表授权；常量 `idleModelIdleTimeout = time.Hour` **不变**，只改注释。
- **裁决 2（注释口径）**：原注释写「出厂默认 180s，短于本次运行，模型会在空闲窗口中途被卸载」。默认值改为 30 min 后该理由不成立，改为「出厂默认 30m，已长于本次运行，但测量不得依赖出厂默认，故仍把超时固定在整轮长度之上」。
- **主控独立复验**：`gofmt -l ./benchmarks` 无输出（exit 0）；`git diff --check` exit 0；根 `make check` exit 0（76 个 `ok`、0 个 `FAIL`）。
- **未验证 / 局限**：注释改动不涉及行为，未跑 native；G07-1A 裁决 4 记录的过时注释项就此关闭。
## 0001-CC — G28-4 实测记账：真实语音回归套件全绿；全量并行 native 跑不能作为验收门

- **日期**：2026-12-10。**任务**：`G28-4`（真实语音回归套件与全量 native 面实测）。**主控直接执行**，未派发开发 Agent，**未改动任何产品代码**；证据 `voxkite/evidence/G28-4.md`。
- **方法**：从模型缓存把 6 个回归 fixture 复制到仓库之外的 `/tmp/voxkite-regression-fixtures`（套件按 manifest 校验 SHA-256）；先单独跑 `./tests/regression/`，再跑 `go test -tags native -count=1 -timeout 25m ./...`，对失败用例逐个单独复跑。
- **裁决 1（回归套件）**：真实语音回归套件在本机真实模型下 **16 PASS / 0 FAIL / 0 SKIP**（exit 0、`ok 75.437s`）。矩阵 `G28-1` 行的「是否经主控独立复跑」由「否」改为「是」，并新增 `G28-4` 行（状态「已验证」）。
- **裁决 2（全量 native 面）**：`go test -tags native ./...` 在默认并行度下 40 个包中 38 个 `ok`，`cmd/voxkite-worker` 与 `internal/pipeline` 各 1 个用例 FAIL。两者**单独复跑均 PASS**（2.21 s / 20.91 s）。**全量并行 native 跑不得作为验收门**；矩阵该行状态记「未验证」。**未做 `-p 1` 串行全量复跑**（维护者选择不跑，约 30 min），因此不得声称「全量 native 全部通过」。
- **裁决 3（根因口径）**：两条失败信息都是超时（`adaptive_native_test.go:993: the realtime endpoint created no session 0`，日志 `GET /v1/realtime status=101 duration_ms=5000`；`rewrite_native_test.go:156: timeout while waiting for the transcript`），单独复跑通过，**未观察到行为错误**。「并行抢 CPU 导致超时」是基于失败信息与单独复跑结果的**判断，不是已证实的根因**；失败只观察到一次，未做重复实验。
- **裁决 4（Runtime 主表）**：Worker 行状态**保持「未验证」**，仅在备注补记本次实测（单独复跑通过、并行全量下超时失败）。
- **裁决 5（副作用与还原）**：全量 native 跑中 `experiments/llm` 重新执行了 G20-3 基准，并**覆写仓库内已跟踪的** `voxkite/experiments/llm/results/`（13 个文件）。覆盖后的数值是在并行负载下测得的，**不得替代 G20-3 入库基线**：主控未提交，备份到 `/tmp/voxkite-llm-results-overwritten/` 后还原到 HEAD。因此 `go test -tags native ./...` **不是只读验收手段**，需要跑 `experiments/llm` 时应在隔离 worktree 中跑或先确认结果目录写行为。该写行为本身未立项处理。
- **未验证 / 局限**：10 分钟长会话未测——现有 harness 只接受 30 s / 60 s（`benchmarks/session_long_collection_native_test.go` 的 `longSessionParameters` 与 `longSessionFrames` 硬编码），要测必须先改代码；WS 增量路径未在真实浏览器 + 真实麦克风下测；G07-1A 默认 30 min 的端到端驻留未测；回归 fixture 许可仍 `unknown`；本轮只做实测、未做缺陷注入；仅 macOS amd64、单次运行。
## 0001-CD — G20-7 验收：llm live benchmark 改为双开关 opt-in，不再覆写仓库内已跟踪的 results/

- **日期**：2026-12-10。**任务**：`G20-7`。分支 `t3/protect-tracked-llm-benchmark-results`，提交 `eced1c6`（基线 `6525a4b`），`git merge --no-ff` 合并为 `ede3ad7`；证据 `voxkite/evidence/G20-7.md`。
- **背景**：`G28-4` 的全量 native 跑中，`experiments/llm` 的 `TestBenchmarkMatrix` 自动执行并覆写仓库内已跟踪的 `results/`（ADR `0001-CC` 裁决 5）。根因是 `OutDir` 写死为相对路径 `results` 且测试没有 opt-in 门。
- **范围核对**：恰好 5 个文件，全部在允许路径内；`results/**` 与 `main` 逐字节一致（`summary.json` SHA-256 `52b87d59…`）；worktree 干净；`git merge-tree` 无冲突。
- **裁决 1（状态）**：接受 `G20-7` 为 DONE。
- **裁决 2（口径）**：两个**独立**开关——`VOXKITE_LLM_BENCH` 精确等于 `1` 才运行；`VOXKITE_LLM_RESULTS_DIR` 显式设置才写指定目录，未设置时写入仓库之外的新建临时目录，落在仓库内则报错拒绝。**默认路径下任何 native 跑都不会改写入库基线**。`cmd/llmbench --out`、`BenchmarkConfig` / `RunBenchmark` 的签名与语义不变；显式把 `VOXKITE_LLM_RESULTS_DIR` 指向 `experiments/llm/results` 是「重新生成入库基线」的官方姿势，**本轮未跑**。
- **裁决 3（覆盖缺口）**：没有任何测试钉住 `bench_native_test.go` 里 `OutDir` 使用了 `resolveResultsDir` 的返回值——把它改回 `"results"`，纯 Go 单测与「不 opt-in 必 SKIP」检查都不会失败。本轮由**主控的显式 opt-in 真实跑批**实测覆盖；**日后改动该 native 测试文件后必须重跑 opt-in 跑批**。
- **主控独立复验**：
  1. worktree 内 `gofmt -l` 无输出、`go vet` exit 0、`go vet -tags native` exit 0、`go test -count=1` `ok 0.916s`、`-race` `ok 2.019s`；不设 opt-in 的 native 跑 `--- SKIP: TestBenchmarkMatrix (0.00s)` 且工作树干净；
  2. 独立注入两处（与 Agent 自报不同）：门改为「任意非空即启用」→ `--- FAIL: TestBenchEnabled/zero`、`/true_word`、`/other_number`（exit 1）；默认目录改回包内 `results` → `--- FAIL: TestResolveResultsDirDefaultStaysOutsideTheRepository`（exit 1）；还原后 `ok`、worktree 干净。主控第一次注入改坏了编译（`undefined: created`），不计入；
  3. 补做 Agent 未做的端到端验证：`VOXKITE_LLM_BENCH=1` 真实跑批 `--- PASS: TestBenchmarkMatrix (300.61s)`、exit 0、跑前跑后工作树均干净、`summary.json` SHA-256 不变、`voxkite-llm-bench-*` 临时目录创建并清理、无残留 `llama-server`；
  4. 合并后根 `make check` exit 0（76 个 `ok`、0 个 `FAIL`）。
- **未验证 / 局限**：显式指向仓库内 `results/` 的重新入库流程未跑；`make native-test` 不含本测试；仓库根按「最近的含 `.git` 的祖先目录」判定，若日后把该 package 放到仓库外的独立 module 需调整 `repoRoot`；进程被强杀会留下仓库之外的临时目录。
## 0001-CE — G00B-2K 验收：长会话 harness 参数化到 30–600 s；主控实测 600 s paced 长会话

- **日期**：2026-12-10。**任务**：`G00B-2K`。分支 `t3/parameterize-long-session-harness`，提交 `e21aa88`（基线 `eb874b6`），`git merge --no-ff` 合并为 `9203aa2`；证据 `voxkite/evidence/G00B-2K.md`。
- **背景**：矩阵「10 分钟长会话」长期未验证，harness 只接受 30 s / 60 s，且非首个样本的 finish 超时写死 2 分钟（10 分钟会话会被掐掉）。
- **范围核对**：恰好 2 个文件（harness + evidence），`git merge-tree` 无冲突，worktree 干净。
- **裁决 1（状态）**：接受 `G00B-2K` 为 DONE。
- **裁决 2（口径）**：秒数只接受纯十进制（无符号、无空白、无前导零）且落在闭区间 30–600；`VOXKITE_BENCH_LONG_SESSION_SAMPLES` 1–20 不变；非首个样本超时 = 秒数 + 2 min（600 s → 12 min）；不新增、不删除环境变量；**产品代码零改动**；30 s / 60 s 的帧输出逐字节不变（主控用 Python 按改动前算法独立重算四个 SHA-256，与钉入常量逐字一致）。
- **裁决 3（覆盖缺口）**：把调用点改回固定 `2*time.Minute` 后三个单测全绿——没有任何测试钉住 `TestCollectEmbeddedPacedLongSessions` 的接线。本轮由主控的 600 s 真实采集端到端覆盖；**日后改动该文件必须重跑 600 s 采集**。
- **裁决 4（600 s 实测结论与边界）**：`--- PASS: TestCollectEmbeddedPacedLongSessions (603.76s)`、`ok 604.641s`、exit 0、`audio_ms` 600000、`finish_ms` 0.107225、`rtf_session` 0.0621、threads 1、跑前跑后工作树干净、无残留进程。**但仅 1 样本**：按 `benchmarks/README.md`，单样本只是采集冒烟，不建立 Worker 行为、长期 RSS、丢样本容量阈值与完整基准矩阵；该 harness 不校验帧准入数与分段数，**不得断言「10 分钟不丢样本」**。因此矩阵「10 分钟长会话」项**保持「未验证」**，只新增 `G00B-2K` 明细行并更新该项依据。
- **裁决 5（首次尝试失败）**：12:06:54 启动，约 30 分钟后进程消失、日志停在 `=== RUN`、无 FAIL / panic 输出；主控**判断**为后台命令 30 分钟时限（paced 会话按单调时钟计时，休眠期间不走），**该原因未证实**。重跑改用 24 小时时限并加 `caffeinate -i`，成功。僵尸后台任务记录 `task_stop` 被拒（`Task is owned by another runtime`），核查后残留进程为零。
- **裁决 6（README 过时，未改）**：`voxkite/benchmarks/README.md` 第 35 行仍写「accepts only `30` or `60`」。`benchmarks/**` 不在主控路径表内，主控**未擅自修改**，待维护者决定是否授权（越表授权先例见 ADR `0001-CB`）。
- **未验证 / 局限**：600 s 仅 1 样本；未测 RSS 走势、帧准入与分段数；worker 模式未测；非 macOS/amd64 的 `warmReportSupported` 分支未验证；600 s 未像 30/60 s 那样钉 SHA-256。
## 0001-CF — 维护者授权主控越表修正 `benchmarks/README.md` 过时的秒数口径

- **日期**：2026-12-10。**背景**：ADR `0001-CE` 裁决 6 记录 `voxkite/benchmarks/README.md` 第 35 行仍写「accepts only `30` or `60`」，而 `G00B-2K` 已把 harness 参数化到 30–600 s。`benchmarks/**` 不在主控路径表内，主控当时未擅自修改。
- **授权**：维护者 2026-12-10 明确授权主控直接修改该行并记 ADR（越表授权先例见 ADR `0001-CB`）。
- **改动范围**：仅第 35 行中关于秒数接受范围的一句，由「accepts only `30` or `60`」改为「a plain decimal integer from 30 to 600 seconds (digits only, no sign, no whitespace and no leading zero)」，与 `session_long_collection_native_test.go` 的 `parseLongSessionSeconds`（`longSessionMinSeconds = 30`、`longSessionMaxSeconds = 600`）一致；样本数 1–20 的表述未改；未改任何代码、测试或其余文字。
- **未改的相邻表述（已知缺口）**：同段「Run 30 and 60 seconds separately without other benchmarks running.」仍只提 30 / 60；示例命令未带 `-timeout`，而 `go test` 默认超时 10 分钟小于 600 s 会话所需的 finish 超时（秒数 + 2 min = 12 min），照抄示例跑 600 s 会被测试框架超时打断。两处均未在本次授权范围内，留待维护者裁决。
- **未验证 / 局限**：本次只改文档文字，未改代码、未重跑任何测试；矩阵状态不变（「10 分钟长会话」仍为未验证）。
## 0001-CG — 维护者授权主控继续修正 `benchmarks/README.md` 的两处相邻过时表述

- **日期**：2026-12-10。**背景**：ADR `0001-CF` 记录了同段两处未改的相邻表述（「Run 30 and 60 seconds separately」、示例命令未带 `-timeout`）。
- **授权**：维护者 2026-12-10 指示「都改了」，即在 `0001-CF` 的越表授权基础上继续修改这两处。
- **改动 1（示例命令）**：长会话示例的 `go test` 命令加上 `-timeout=20m`。依据：`go help testflag` 写明 `-timeout` 默认 10 分钟；`longSessionFinishTimeout` = 秒数 + 2 分钟，600 s 会话的预算为 12 分钟，超过默认 10 分钟；`collectWarmSessions` 先跑 1 个热身会话，再跑 `n` 个被测会话。
- **改动 2（运行说明）**：「Run 30 and 60 seconds separately without other benchmarks running.」改为「Run each duration separately …」，并补一句说明默认 10 分钟超时短于最长时长下单会话的 finish 预算、需传覆盖热身加全部被测会话的 `-timeout`，`-timeout=20m` 覆盖 600 s + 1 样本。
- **口径核对**：仅文档文字改动，未改代码与测试，未重跑任何测试；`600 s + 2 min = 12 min < 20 min`，且主控此前 600 s 实测耗时 604.641 s，与该预算一致。矩阵状态不变（「10 分钟长会话」仍为未验证）。
- **未验证 / 局限**：`-timeout=20m` 未在本次重新实跑验证（本轮只改文档）；多样本（如 3 样本 × 600 s）需要更大的 `-timeout`，README 只给出单样本覆盖的数值与「覆盖热身加全部被测会话」的口径。

## 0001-CH — G00B-2I 完成 SenseVoice 波形缓冲峰值校准

- **日期**：2026-12-10。**范围**：Intel macOS amd64、锁定 SenseVoice INT8、单线程、2 秒与 5 秒 16 kHz Float32 素材。
- **实测**：完整波形各有两份同时存活，Fbank 另复制 1,280 B 尾部样本。按地址配对及 LLDB 指令断点确认两份完整波形在 `AcceptWaveform` 返回前释放，尾部在 stream 销毁时释放。原始波形请求字节峰值为 257,280 B 与 641,280 B，分别为输入的 2.0100 与 2.0040 倍；包含加窗工作区时为 2.0260 与 2.0104 倍。
- **裁决**：取代 ADR `0001-BY` 的阻塞判断和 G00B-2 的 5 秒快照结论。对这两个固定场景，预留系数 2.03 覆盖观测到的波形及加窗工作区；应用到生产默认预算前需覆盖更短分段和其他 provider。验证命令、地址事件及结果摘要见 `evidence/G00B-2I.md`。

## 0001-CI — v3.1 审查整改首批契约（S00）

- Embedded Feed 在 Actor claim 前可取消并安全复用输入，claim 后以 Actor 的回答为准。预算或预检拒绝时零消费。引擎会话终止或 HTTP/IPC 传输结果在 S02-01、S01-02 分别补齐，按相应接口和确认点定义。
- Worker 交接后持续探测当前 generation。任何时刻仅有一个 IPC 读取 owner。心跳与进程回收绑定该 generation，必须校验 pong 的关联信息。推理作业 watchdog 独立由 S04-03 验收。
- 模型 Archive 支持可选 strip_prefix，按 manifest 精确映射。目录导入仍按内部清单匹配。旧 manifest 保留其合法路径语义，实际默认 catalog 只填写经制品验证的值。
- Serve 的 Worker 实际支持 stdio。S05-01 采用 stdio 默认值，显式的未接入 transport 或 path 在启动前明确拒绝。
- v1 稳定性、OpenAI Audio/Models、可选 Parakeet 和 LLM/Embedding 逐个按证据验收。真实能力声明以 release 和兼容矩阵为准。SenseVoice 维持默认，assessment 始终 raw。

## 0001-CJ — 归档辅助文件、音频提交与兼容入口

- 本机缓存的两份归档大小和 SHA-256 与 catalog 一致。SenseVoice 的精确顶层目录为 sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17，归档比已安装清单多出 export-onnx.py。Kokoro 的精确顶层目录为 kokoro-int8-multi-lang-v1_1，普通文件集合和清单一致。S07-01 补充可选 archive.exclude_paths，按剥离后相对路径精确匹配普通文件，与必装清单互斥。仍校验类型、大小、计数和重复，目录导入与已安装清单沿用既有语义。S07-03 验收真实安装。
- S02-01 区分准入前拒绝和引擎推进后的失败。后者返回已准入并报告唯一终态。普通命令队列满时 Actor 的同步回调仍须返回，音频接收进度与 final 有序，网络断开时已确认的归属继续遵循本地队列契约。
- S03-01 由实际加载模型的 Embedded Runtime 持有统一配额，包含 opening。批量、流式、Worker 内部 Session 共用入口。资源实际关闭或活跃调用移交给仍持有租约的 owner 才释放名额。S03-02 从会话激活开始计墙钟时间，drain 不延长该上限。idle 单独从有音频的准入刷新，drain 期间由既有 drain timeout 和墙钟上限共同约束。
- S13 采用独立 /openai/v1 base URL，复用现有安全中间件和 Runtime。原生 /v1 的模型目录和 WAV 默认值保留。兼容上传首批支持按字段任意顺序解析的有界 PCM16 WAV，先完成参数和实际音频校验再进入 Runtime。压缩编码、TTS 默认 MP3、流式协议和真实 SDK 的覆盖边界按后续实现与证据登记。

## 0001-CK — LLM 与 Embedding 首批模型执行边界（E00）

保留当前 llama.cpp b13051。macOS amd64 上已经核对并运行 Qwen3.5-0.8B Q4_K_M、Qwen3-Embedding-0.6B Q8_0 及现有 Qwen3-0.6B Q4_K_M。Embedding 首期以 Qwen Q8 的原生 1024 维作为契约验证基线，其他维度与候选制品等对应实测后再声明。记录见 evidence/E00.md。

S07-04 单独处理 Silero 安装。当前 catalog 的单文件 URL 指向 ONNX，清单还要求 LICENSE，而 Downloader 的单文件分支要求清单恰好一个文件。已验证的目录导入继续可用，下载前置补齐归档或清单辅助文件的制品锁。

## 0001-CL — Serve 拓扑配置的实际作用域

现有 Serve 的 --runtime flag 默认值抢占 YAML runtime.mode，运行时构造也固定回退到 worker。S05-01 确立显式命令行、YAML、Eco 默认的优先次序。Serve 允许 embedded 和 worker。worker 的 Serve 组合根实际建立 stdio 连接，未接入的传输或非空 transport_path 在创建模型缓存、改写器或 Worker 前拒绝。低层 IPC 仍可直接使用其已实现的传输。S05-02 分别核对 mock、native 及 Worker 能力声明。

## 0001-CM — 跨进程 Feed 确认与旧版本行为

- 新 Worker 能力由握手显式协商。复用二进制音频帧的 session UUID、seq、start_sample 作为对应依据。每会话最多一个等待确定结果的帧，控制回复单独携带 seq、start_sample 和实际 accepted_samples。复用既有事件递增序号，逐帧确认不消耗会话事件编号。
- 本地发送拒绝保持零消费。对端明确拒绝也保留原偏移。主控在 S01-02A 提供新共享类型，用于已上交传输且失去确认时报告结果未知，关闭该会话并禁止自动重放。对端可以重答最近一次已接受且内容一致的帧，其他偏移或身份冲突拒绝。
- 旧 IPC 和 WebSocket 继续允许客户端队列接管输入。传输故障经终态事件反映，队列接管意味着 caller 可立即复用输入。S01-02B 为支持确认的 WebSocket 客户端增加显式协商，与旧客户端的二进制音频和事件行为保持兼容。

S07-04 预检已验证 Silero tag v4.0 对应 915dd3d639b8333a52e001af095f87c5b7f1e0ac。该 commit 的 LICENSE 字节数为 1075，SHA-256 为 2e63e9a38b6e8fc0c7bc37ce174caca1862870856c6daf5697cfb785e925520b，与本机文件及现有清单一致。[Silero 固定版本 LICENSE](https://raw.githubusercontent.com/snakers4/silero-vad/915dd3d639b8333a52e001af095f87c5b7f1e0ac/LICENSE)

## 0001-CN — 指标采集和本地 LLM 进程的独立 owner

S08-02 先以单个在途采集和请求级 context 实现 mirror 的有界返回。并发调用可直接返回父进程指标。兼容现有一秒上限和过期代际拒绝，待存在明确采集需求后再考虑按代际缓存。该任务依赖 Worker 请求关联，修改范围与 HTTP 路由超时独立。

S09-01 保持一个 llama-server 进程的启动者负责 Wait。Startup ctx 同时约束健康探测并观察进程退出。Stop 只发信号并等待同一退出结果。复用 b13051 和现有 llama.cpp adapter 测试，验证进程身份和有限退出。上述进程内部约束可独立落实，Smart/Worker 组合根分别接入同一 owner。

## 0001-CO — Silero 单制品模型与固定许可文件

S07-04 在 Archive 增加可选 companions 数组，为单文件制品逐项声明 relative_path 和固定 HTTPS URL。文件大小和 SHA-256 继续由顶层 files 清单给出。主制品以大小和 SHA-256 唯一匹配清单文件，其余文件必须由 companions 精确覆盖。下载前校验路径、重复、总字节额度和 URL，下载后复用共同 staging、哈希验证及原子发布。已安装 marker 与目录导入只依赖现有 files，旧缓存继续可用。Silero 的 LICENSE 使用 ADR 0001-CM 锁定的内容。带 tar 的归档继续采用既有布局校验。

## 0001-CP — Worker 入站音频的独立占用

S04-02C 计入已经解析且由 session route 持有的 PCM。Host 全局预算与每会话预算分别为 4 MiB 和 1 MiB。保持现有帧数限制和单 reader。首次入队之前预留，取出后持续计入，直到 Feed 返回并由 pump 放下缓冲。会话或连接退场由同一 pump 清退未处理帧并结算字节。预算拒绝沿用现有终态策略和无跳帧语义。IPC 解析期间最多保留当前单 reader 的有界帧，已交给 Embedded 引擎的音频继续由现有 AudioBudget 对账。本任务预算适用于入站排队，整进程资源由 S10-02 验收。

## 0001-CQ — Session 配额归还与底层释放结果

Session.release 当前缓存首次 SessionBudget.Release 的结果。仍有租约时，预算返回 RESOURCE_EXHAUSTED，但 workerhost 随后的 Close 只能读到同一缓存错误。S03-01 将只执行一次的引擎清理与可重试的预算结算分开。终止准入时立即封闭会话，清退中的实现仍持有名额，直到预算结算成功或活跃工作明确移交给继续持有租约的 owner。测试应让在途租约在首次 Close 之后释放，随后回收成功。运行时关闭、模型释放及 S09-02 的 native 回收继续按实际持有对象计量。

## 0001-CR — IPC 音频准入控制帧契约

S01-02A 使用 `contracts/wire.md` 定义的 `audio.admission` 作为 capability 和 JSON 控制类型。逐帧结果不进入 request ID 关联器或 session event 序列。实际会话 Feed 成功才更新 `accepted_samples`。失去确认且无法确定是否消费时，关闭会话并返回可用 `errors.Is` 识别的 `speech.ErrAudioAdmissionUnknown`，禁止自动重放。兼容旧握手。这次仅落地共享 DTO 和错误标识，运行时接入等待 S04-02C。

契约测试 `go test -run '^TestAudioAdmissionEnvelope$' ./pkg/protocol` 在实现前退出 1，报告未知消息类型。`go test -race -count=1 ./pkg/protocol/... ./pkg/speech` 和根目录 `make check` 在实现后退出 0。

## 0001-CS — 音频会话计时的起止点

S03-02 复用已校验的 `resources.max_session_duration`（Eco 默认 10 分钟）和 `resources.session_idle_timeout`（默认 30 秒）。两者都从会话引擎准备就绪时开始，独立于打开请求的 context。`server.max_audio_duration` 继续限制解码后的音频总长度。仅成功准入非空音频刷新 idle，空帧、心跳和被拒绝的帧均不刷新。Finish 转入 drain 时停止 idle，墙钟期限继续计时，也受已有 drain deadline 约束。

由 actor 检查 deadline 并发出唯一 `DEADLINE_EXCEEDED` 终态。到期信号独立于命令 mailbox，并可打断阻塞的普通事件投递。处理下一帧和提交成功终态前都检查时钟，避免同时 ready 的 select 越过期限。已经 claim 的 Feed 按 ADR 0001-CJ 完成所有权交接，遇到不能取消的同步 native 调用时等待其返回，租约继续由活动工作持有。FakeClock 必须覆盖无输入、活动刷新、满 mailbox、阻塞的事件投递以及 drain 到期。

## 0001-CT — Serve 连接与 HTTP header 上限

S08-01A 将默认并发连接数固定为 64，每个连接从 accept 到关闭占用一个名额，覆盖 TLS 握手、未认证请求、HTTP keep-alive 和升级后的 WebSocket。名额耗尽时暂停 accept，由操作系统管理待连接队列。关闭 listener 会唤醒等待名额的 accept。回环、显式非回环、HTTP 和 HTTPS 使用同一上限。

HTTP 使用 10 秒 header 超时、60 秒 keep-alive 空闲超时和 Go HTTP 的 `MaxHeaderBytes: 32 << 10`。WebSocket 在升级后使用自身的会话和 I/O 期限。请求级读取和响应期限由 S08-01B 按路由设置。

## 0001-CU — 独立改写与会话改写共用调度

S06-02B 的内部入口沿用 HTTP `TextProcessor` 形状 `Process(context.Context, transcript.Input) (transcript.Result, error)`，无需改动公共 `speech.Runtime`。入口只接受现有独立改写的 Smart/Rewrite 模式、非 assessment 用途和有效 style。未配置 rewriter 时返回 `UNAVAILABLE`。通过 Embedded Runtime 已启动的同一个 scheduler 提交一次 heavy 任务，调用原 transcript processor，下游复用现有的原文保留与 warning 规则。等待结果的代码在 heavy 槽外执行。队列拒绝、等待过期和调用方取消使用现有 scheduler/context 错误。取消后运行中的任务仍持有 heavy 槽，直至 provider 返回。

会话改写继续由现有 pipeline 提交。Worker Serve 由子进程构造和关闭 rewriter，前端只将独立改写转发给当前 Worker 代际。启用托管子进程前，S06-02P 验证 Worker 正常关闭和非正常退出两条清退路径。

## 0001-CV — 托管 llama-server 自动端口冲突

显式端口在启动失败时保持原值。自动端口只在有绑定冲突证据且前次子进程已确认退出时重选，每次启动最多三次尝试。所有尝试共用调用方和配置中更短的启动期限，启动探测或模型失败本身不触发重试。未完成清退的子进程仍由原 Supervisor 持有。单次启动失败应保留原失败原因及其错误链。

## 0001-CW — Embedded Embedding 受管模型执行

`embedded.Options.BindEmbedding` 由可信组合方显式配置。它以解析后模型的准确规格和当前租约的模型构造执行器。向量空间身份由组合方依据已验证的制品提供，模型由 ModelManager 关闭。若同时注入借用执行器 `Options.Embedding`，优先使用借用执行器。

调用由现有共享 heavy lane 统一调度。工作区预留、模型加载、执行器绑定和向量编码处于同一次调度中。调用方可取消等待；任务已参与的模型加载继续由管理器控制，调度名额和工作区保留到实际完成。已取得的模型租约在绑定或编码实际返回后归还。默认配置继续关闭 Embedding。

## S10-02P2 · 显式驻留预算配置

`resources.resident_memory` 可选，缺省时关闭。配置包含 `limit_bytes` 和 `models` 列表。每个条目以 `id` 和 `version` 精确标识一个已解析的模型版本，`model_bytes` 必须为正。选填字段为 `offline_decode_bytes`、`online_stream_bytes`、`vad_session_bytes`、`synthesis_bytes`。字段缺省或为零表示没有该项估算，启用预算时对该操作返回 `MODEL_NOT_READY`。负数、重复身份、空白身份及估算溢出返回配置错误。没有随附估算或默认额度。

Embedded Serve、stdio Worker 的 Embedded Runtime 和 CLI 的本地识别、合成入口使用同一映射层。额度用于逻辑准入。它不构成 RSS 上限，也不覆盖独立改写器与 Embedding 工作区。

## S08-01B6 · Audio REST 上传读取期限配置

`server.audio_upload_read_timeout` 采用 Go duration 字符串，默认 `5m`，显式 `0s` 关闭，负值无效。默认 32 MiB 的请求体上限对应约 109 KiB/s 的全程平均传输速率。部署方调整请求大小上限时可一并调整期限。该值只传给两个原生 Audio REST POST 路由，已认证并通过 Origin 检查后，从开始读取请求体前计时，读完或关闭时清除。HTTP 408 使用现有 `DEADLINE_EXCEEDED`，响应或连接仍可写时送达。WebSocket、推理执行时间和响应写出时限由各自的生命周期及后续门禁处理。

## S11-02A · TTS HTTP 输出时长

HTTP WAV 端点在返回头部之前验证累积 PCM 时长（包括块间静音），与现有 PCM 字节上限同时生效。`SpeechOptions.MaxOutputDuration` 默认 10 分钟，非正使用默认值。允许恰好等于允许的完整 PCM 样本帧数，超限返回现有 HTTP 413 `RESOURCE_EXHAUSTED`，并关闭底层流。请求上传、WS 和公共 Runtime 接口的契约继续由各自生命周期定义。

## S08-01B10 · 转写响应写出时限

`TranscriptionsOptions.ResponseWriteTimeout` 为可选时限，非正保持原行为。text、json、verbose_json 的成功响应在输入与推理完成且响应数据准备好后才设置写期限。期限覆盖 flush，之后清除。设置失败且尚未提交时返回固定的 500 `INTERNAL`。提交后写出失败交由传输层处理，并以固定诊断消息记载；不得追加第二个响应或记录正文。Serve 默认值与其他端点的接线另行验收。

## S08-01B11 · TTS 响应写出时限

`SpeechOptions.ResponseWriteTimeout` 为可选时限，非正值保留既有行为。成功响应在合成完成、流关闭、完整 WAV 和响应长度准备好后才设置写期限。期限覆盖写入和 flush，之后清除。设置失败且尚未提交时返回固定 500 `INTERNAL`。提交后写出失败只记录固定诊断，不追加响应或暴露音频、文本和底层错误。上传、合成、WAV 时长和字节限额继续各自生效。Serve 配置另行接入。

## S08-01B12 · Serve 音频 REST 响应写出配置

`server.audio_response_write_timeout` 使用 Go duration，默认 `5m`，`0s` 禁用，负值无效。默认 32 MiB WAV 输出上限对应约 109 KiB/s 的平均传输速率。Embedded 与 Worker 通过共享 Serve handler 将此值传给转写和 TTS 的成功响应写出选项。期限从响应数据准备好后开始，覆盖写入及 flush。上传读取期限、推理、错误响应、其他 REST 路由及 WebSocket 沿用各自的行为。

## S06-02PC · Darwin Worker 托管进程清退

S06-02PB 的真实 stdio 夹具验证了直接 Worker 回收与托管进程回收是两个独立条件。Darwin 的托管进程在独立 session 内。Worker 被强杀时，仍需由一个存活的所有者清退该进程组。

Darwin 专项先验证独立清退进程。由它直接启动并持有受管组长，沿用现有组信号与 Wait 的所有权规则。Worker 通过私有管道保有存活租约，仅 Worker 持有其写端，托管进程不能继承该端。清退进程在启动受管进程前开始监测，正常关闭、管道 EOF、启动取消和启动中 Worker 死亡都进入同一有界清退路径。只有清退进程保留发信号所需的进程身份。跨进程传递数字 PID 或 PGID 不足以移交信号权。正常关闭应等待已确认的清退结果，并返回原有失败链。启动凭据通过私有描述符传递，限额读取，不写入命令行、日志或公开协议。

先用合成进程验收正常 Stop、真实 Worker IPC 会话后的强杀、启动中强杀、组内后代与无关进程分别退出或存活。产品 Worker 继续受 S06-02P 门禁约束。启用前还须验证外层 Supervisor 在新代际启动或返回 Shutdown 成功前取得可信的清退完成信号，并逐平台完成产品接线验收。

## S06-02PD · Darwin owner 私有启动帧

启动请求与成功就绪响应分别在专用继承管道上传输，各传一帧。帧为 4 字节大端长度和 1 至 16384 字节的 UTF-8 JSON 对象。两种对象均有整数 `version: 1`。启动请求字段为 `install_dir`、`model_path`、`startup_timeout_ns`、`threads`、`context_size`，供现有 Supervisor 按生成模式及其默认值运行。前两个字段必填且非空，后三个为可选非负整数。密钥由 owner 生成，成功响应字段为 `base_url`（明文 HTTP、数字回环地址、显式有效端口，禁止路径、查询、片段与用户凭据）与非空 `api_key`。未知字段、空值、重复字段、版本不符及畸形帧均拒绝。帧内错误只返回固定类别，避免暴露原始字段、路径或凭据。编解码读完一帧即返回，连接期限和关闭由描述符所有者负责。

Darwin 私有子命令由后续任务接入，仍通过既有 lifeline 触发清退。就绪响应只确认启动成功，清退回执由后续任务处理。生产 Worker 的托管开关沿用 S06-02P 门禁。

## S06-02PE · Darwin owner 私有入口

Worker 二进制接受内部子命令 `__managed-owner`，无额外参数。Darwin 继承 fd 3（启动帧只读）、fd 4（就绪帧只写）、fd 5（lifeline 只读），均为匿名管道。入口对已接收描述符设置 close-on-exec，并在调用 Supervisor 前关闭启动读端。启动读帧期限为 5 秒，就绪写帧期限为 5 秒；就绪帧完成后关闭写端。回调失败进入现有 owner 清退路径。入口使用现有退出码，stderr 只写固定错误，stdout 保持空白。非 Darwin 返回不支持。此次只实现私有入口与夹具，生产 Worker 不发起该命令。

## S06-02PF · Darwin owner 私有调用端

调用端以绝对路径启动同一 Worker 二进制的私有入口，按 S06-02PE 传递三根匿名管道。父端在启动后关闭交给 helper 的读写端，启动配置写完和就绪帧读完后关闭各自管道。只保留 lifeline 写端以持有租约。配置与端点只通过专用管道传输，stdout 和 stderr 丢弃。等待就绪受调用方 context 和固定最长等待限制；启动以后，调用方 context 的取消不影响已转交的租约。启动失败或显式关闭时关闭 lifeline，让 helper 收尾，再等待其退出。Wait 由唯一 goroutine 执行；调用方等待超时可返回并允许重试等待。调用端不得因等待超时强杀 owner。helper 的退出结果只证明本地可观察的退出，调用者被强杀后的外层清退回执仍需单独设计。此原语与合成集成验证不打开生产托管功能。

调用端的配置写入限 5 秒。就绪读取自同一起点计时，上限为 Supervisor 默认启动时限加 10 秒；调用方 context 可更早结束等待。读取超时关闭 lifeline，供 helper 清退。调用端最多额外等待 5 秒，后台 Wait 继续回收直接子进程。

## S06-02PH 至 S06-02PJ · Darwin owner 清退回执

每个 owner 使用一根独立匿名管道。外部观察者单独持有读端，Worker 调用端将写端随启动描述符交给 owner 后关闭自己的副本。owner 对写端设置 close-on-exec。兼容当前无参数私有入口，需回执时调用 `__managed-owner --cleanup-receipt` 并继承 fd 6。只有既有 owner 完整清退成功时写一个固定版本字节 0x01，随后关闭。失败时直接关闭写端。接收方要求恰好该字节且随后 EOF。提前 EOF、额外字节、未知字节及 I/O 故障均不能作为确认。编解码不承担期限管理；发送方设置 5 秒写期限，接收方必须设置读期限或以取消关闭专用读端。回执不携带身份、密钥或退出详情；每个通道只对应一次启动。本阶段先验证私有入口、调用端转交和合成跨进程路径。生产重启与 Shutdown 是否等待回执仍由 S06-02P 验收。

## S13-02 · OpenAI SDK 模型发现与错误

`/openai/v1/models` 和 `/openai/v1/models/{id}` 使用 inference 权限，汇报兼容转写可调用的本地模型 ID。服务根据当前运行时的 ASR 能力、目录策略和 ASR/VAD 安装标记筛选。列表查询不加载模型；实际推理前仍校验安装完整性。无安装模型时返回空列表。模型对象使用 `created: 0`、`owned_by: "voxkite"`。

`runtime.capabilities.models[].unavailable` 是可选布尔字段。非 native Sherpa ASR 保留模型家族能力描述，同时设置此字段，避免把无法推理的 stub 加入兼容清单。

兼容命名空间统一返回 `error.message/type/param/code`，保留原 HTTP 状态、`X-Request-Id` 和实际提供的 `Retry-After`。`/v1` 保留原模型目录、状态和错误契约。

## S13-04 · OpenAI SDK 语音合成

`POST /openai/v1/audio/speech` 复用原生合成和资源上限。调用者明确指定本地模型、音色及
`response_format=wav` 或 `pcm`。PCM 为 24 kHz、单声道、signed 16-bit little-endian，
无文件头，媒体类型为 `application/octet-stream`。当前 Kokoro 直接输出该格式，其他输出格式
的模型请求 PCM 时返回 422。兼容端速度范围为 0.5–2，省略时为 1。使用实际音色 ID，
例如 `af_maple`，Kokoro 音色清单见 [锁定记录 §10.4](../upstream-lock.md)。显式 `stream_format=audio` 可用，
服务仍返回完整音频。instructions、SSE 和其他音频格式均拒绝。

MP3 编码尚未接入，兼容端省略格式或显式要求 MP3 时返回 422。原生 `/v1/audio/speech`
保留默认 WAV。未启用 TTS 或 runtime 未提供合成能力（含目前的 Worker）时返回 422。

### 2026-12-13 · 桌面模型与字幕

按维护者确认加入默认模型与分段字幕。现有润色服务按进程构建一个处理器，文本页切换同步更改受管默认并走受保护重启，外部服务只读。实时字幕采用 Zipformer，分段字幕复用离线会话与 VAD，均保留原文。听写在热键触发后并行准备输入与目标校验，允许在识别连接就绪前收音，松键立即停采并排空缓存。设备预热只初始化句柄，不在按键前采集。

### 2026-12-27 · 已识别应用与默认文字模式

旧策略把可信应用没有专属规则与未能识别应用合并处理，导致用户保存的模式在普通听写中被强制覆盖为 Fast。仅可信、可编辑且应用身份已知并明确无匹配规则时继承默认模式，命中规则优先。敏感字段与验证失败保留原有拦截。新转写使用同一默认值，录音及已入队任务不跟随之后的切换。Smart 与未指定风格的 Rewrite 原先通常发送相同请求，现仅后者增加自然润色任务说明，继续共用内容保护与原文回退。

### 2026-12-27 · 可选的中文改写保护策略

桌面偏好 `textProcessing.rewriteProtection` 映射到受管服务的 `text.cleanup.protection`。旧配置默认使用 `strict`，按原有规则比较否定标记。选择 `balanced` 时，仅在比较否定词的步骤对“能不能／能否”“是不是／是否”“挺好的／不错”三组对应表达作成对处理。无法确认配对时仍检查否定词，数字、格式、地址、术语等检查始终生效。此策略只覆盖有限表达，无法判定任意改写是否语义等价。

保护策略属于服务实例配置，与模型切换共用已有的受管服务重启事务。只修改默认文字模式不触发重启。运行中的任务阻止重启时保留原配置，切换失败时尝试恢复原服务。外部服务由其管理者配置。模型目录中的 verified 仅代表目录校验状态，ABSENT 可能仅代表未驻留。只有在明确获得加载证据时才展示已加载，已安装的本地模型提示首次按需加载可能需要等待。

### 2026-12-27 · S13-08 与 S13-09 可选流式转写子集

依据 v3.1 §11.13.7 和 [转写事件定义](https://developers.openai.com/api/reference/resources/audio/subresources/transcriptions/streaming-events)，以已有 Python 1.109.1、Node 5.23.2、Go v3.16.0 为兼容目标。Python 锁定版本在本机注入 HTTP 响应可解析下面两种事件，拦截 WebSocket 客户端发送得到下面的路径和三个请求。示例中的单样本只用于验证序列化。Zipformer 自动识别中英文，成功请求省略 language，显式指定 zh 会返回 unsupported_parameter。

```text
POST /openai/v1/audio/transcriptions
data: {"type":"transcript.text.delta","delta":"Hi"}

data: {"type":"transcript.text.done","text":"Hi"}

GET /openai/v1/realtime?model=zipformer-streaming-zh-en&intent=transcription
{"type":"session.update","session":{"type":"transcription","audio":{"input":{"format":{"type":"audio/pcm","rate":24000},"transcription":{"model":"zipformer-streaming-zh-en"},"turn_detection":null}}}}
{"type":"input_audio_buffer.append","audio":"AAA="}
{"type":"input_audio_buffer.commit"}
```

- 两个入口沿用 Host、Origin、Bearer inference 校验。仅真流式识别，raw/general，不推送临时假设。按 Core 的原文拼接规则发送已确认分段，所有增量拼接等于完成稿。客户端取消释放会话，不静默切换离线识别。
- WAV 维持现有上传限制与非流式契约。仅在 stream=true 且格式为默认或 json 时请求流式会话。无真流式能力返回 400 unsupported_parameter 并提示 use stream=false。成功为 text/event-stream，每条 data 后空行，唯一成功终态 transcript.text.done。开流前沿用 HTTP 错误，开流后失败只发送一次脱敏 error 对象并结束。
- 兼容 WebSocket 独立路径，只允许手动提交的 transcription 会话，每连接一轮。查询参数 model 必填，intent 省略或为 transcription。服务器依次发送 session.created、session.updated、input_audio_buffer.committed、conversation.item.input_audio_transcription.delta 与 .completed。提交前可以有多个 append。仅接受 24 kHz 单声道 PCM16，小端，严格 base64，输入格式与模型必须一致，turn_detection 显式 null。提交才建立 item，已确认的文本可暂存至此，音频分块入现有会话，时长与帧大小受限。成功事件包含 item_id、content_index、transcript 与按实际输入计算的 duration 用量。异常返回脱敏 error 并关闭。原生 /v1/realtime 的二进制、票据、确认和事件保持原样。

### 2026-12-27 · 流式转写上线后的兼容模型发现

S13-08 和 S13-09 增加真流式转写后，原来仅供离线调用的模型发现范围遗漏了实际可调用的在线模型。兼容模型列表与详情沿用原数据结构，收录当前运行时可用于离线或真流式转写的已安装模型。在线识别独立于离线 VAD，受运行模式、语言、安装策略、模型布局和能力约束。列出模型不表示支持所有请求方式，实际加载仍须通过完整性检查。Worker 继续仅提供离线模型。

E11 的 quality-preflight 只在显式调用时要求评测规模与分区隔离。沿用现有数据文件与哈希格式，普通开发夹具和 BM25 基线不提高门槛。此检查不替代人工审核或许可确认。

### 2026-12-27 · 可选字幕标点与流式尾部解码

- 新增目录 task=punctuation，id=ct-transformer-zh-en-int8，版本 2024-04-12，sherpa-onnx，model.int8.onnx。沿用现有下载、导入、校验、启用和驻留策略。未确认的许可或发布资格保留 unknown/unverified。不在桌面主进程链接推理库。
- 新增 POST /v1/text/punctuate，仅 inference，JSON 请求 text 必填，purpose 可选，默认 general，assessment 拒绝。限制请求 64 KiB、有效非空文字最多 2048 个 Unicode 码点。返回 text 为按原文对齐后只补标点的文本。沿用既有鉴权、错误与请求体限制，不允许回退到云或 LLM。仅 Embedded 本地受管服务使用。
- AudioPreferences.CaptionPunctuation string，JSON audio.captionPunctuation 与 TS 可选联合值 raw、auto、accurate，缺省 auto，保存时拒绝其他非空值。只影响悬浮字幕，新会话生效。raw 直接显示，auto 对已确认段调用本地标点服务，accurate 对流式的确认段用 sensevoice-int8 复识别。分段模式本身离线，不重复识别。不可用、超时、过载回退原文并提示。无静默下载，无音频落盘。预览和原始时间轴不改，原文照常保留，完成时显示稿用原有 SelectedText，原始 RawText 和 Segments 不变。非字幕和评测不进入该流程。
- 结束采集立即停麦，流式识别器只在正常 Finish 时一次性补有限的零样本刷新解码，不计入用户输入样本或时间轴。取消不补，端点不重复输出。

### 2026-12-27 · 文件转写可选时间戳与英文文章对齐

- 原生 POST /v1/audio/transcriptions 和兼容 POST /openai/v1/audio/transcriptions 支持非流式 response_format=verbose_json。multipart 同名 timestamp_granularities[] 可分别传 word、segment 各一次，缺省 segment。返回 text（原文）、duration（实际音频秒数，流式 WAV 长度未知时允许省略）、language（已知时）、按需 segments [{id,start,end,text}] 和 words [{word,start,end}]。均以音频起点为 0，单位秒，右开区间。无语音时所选数组为空。原生 voxkite_verbose 也可显式请求 word，在原有返回上追加 words，旧 segments 保留采样位置。普通 json、text、SSE、WS 行为不变。非法组合、重复粒度返回 400。新增格式/词级请求默认 raw，仅接受 raw、general，禁止整理后套用原始时间。
- WordTimestamps 为 TranscribeRequest、SessionConfig、DecodeOptions 中的显式内部选择，默认 false，Worker IPC transcribe.begin 可选 word_timestamps，旧消息不变。仅 parakeet-tdt-0.6b-v3-int8 英文离线可选 word。单次原生识别，按词元空白边界合词，使用首词元起点、最后词元起点加时长，剥离外围标点、保留词内撇号等。加输入缓冲实际起点，限制在原段内。缺失、错位或不可用时间不得按字数均摊，返回 UNSUPPORTED（422，兼容端点按原错误映射）。speech.Transcript.Words 仅在显式选择时设置，最多 4096 词，受现有结果及 IPC 字节上限约束。离线分段仍由现有 VAD 管理。
- POST /v1/audio/alignments 与原生文件转写共享 inference、限流、WAV 校验及 file-last。multipart 依次传 model、text（英语原文）、可选 language（en 或 auto）、file，强制 raw/general。仅在本地将原文与一次识别的词序对齐，原文不传给模型，不记入日志；返回 speech.Alignment。words 和 sentences 保持原文与 Unicode 码点范围 [start_char,end_char)，未匹配的起止时间均为 null，部分匹配的句子只覆盖已有锚点，记录 matched_words 和 word_count，包含 coverage 与原始识别稿。限制原文 65536 字节、4096 词。使用顺序匹配，不承诺音素级强制对齐。没有可靠匹配时不制造时间。无自动下载、云端或 LLM。恢复旧行为只需省略新选项。
- 首轮真实双运行时验收发现，词元起点与时长分别由 float32 给出，直接相加会与下一词起点产生微小重叠。输出前按输入采样率对齐到最近采样点，原始段界限仍然有效。时间区间须有正长度且互不重叠，客户端和原文对齐均不放松校验。

### 2026-12-27 · 可关闭智能改写内容保护

用户可在原有严格和平衡策略之外显式选择“关闭”。桌面偏好 `textProcessing.rewriteProtection` 与服务配置 `text.cleanup.protection` 使用字符串 `off`。缺省仍为 `strict`，不迁移既有选择。受管服务沿用空闲时重启、失败回滚机制，外部服务由其管理者设置。

关闭时仍按选定的智能纠错或润色模式调用模型。停止比较改写前后的否定、数字、端口、网址、路径、代码标记与自动词典术语，模型可能改变事实或原意。个人词典正常应用，文本处理页单独输入的保护词继续生效。保留空输出、格式、长度和思考标签校验，以及超时和失败回退。评估用途仍强制原文，原文与快速模式不调用模型。恢复检查时选回严格或平衡。

### 2026-12-27 · 可单独关闭的中英文听写指令

桌面语音输入新增独立的指令开关。默认关闭。仅在当前切换录音中复用已提交的识别段，不改变待机麦克风、模型加载、普通热键和历史开关。用户可以保留原有按键操作。首版没有后台监听或自动唤醒。

Wails 的 DictationService.GetConfig 追加 voiceCommands（off、zh、en、zh-en）和 voiceCommandLanguage（上次语言，缺省 zh-en）。SetVoiceCommands 单点保存有效模式和语言。保存失败时两者维持原值。旧偏好、缺字段、未知模式一律禁用。关闭成功后当前尚未命中的会话停用指令，已经进入收尾的会话正常完成。重新开启或切换语言在新会话生效。

结束指令剔除后仅处理正文。取消指令使正文可在本次结果中找回，不执行自动投递和历史写入。普通 ASR 原始记录与外部协议保持不变。详见[中英文语音控制方案与验收](../desktop-v2/voice-control.md)。

连续合成语音复验中，英文 Stop dictation 有时丢失首词。设置页首推 Finish dictation，仍接受完整的 Stop dictation。继续使用现有切段参数，只识别到 Dictation 时不结束录音，避免把正文当成指令。

### 2026-12-27 · 可选待机唤醒、短语自定义与首页精简

维护者要求免按键启动，允许中英文分别修改唤醒、结束、取消口令。语音指令总开关之外增加 `dictation.wakeEnabled`，默认关闭，关闭总开关联动关闭，普通设置和旧草稿无权开启。按语言保存在 `dictation.voicePhrases`。本地 KWS 和听写由单一采集源分阶段消费；只有待机显式开启时运行额外的原生检测进程。私有管道不修改 HTTP、WebSocket 或现有公开语音 API。唤醒模型由语音控制页单独安装，详见[技术方案](../desktop-v2/voice-control.md)。

按维护者要求移除首页资源监控和专属文案。共享的资源快照仍供服务管理、模型管理与开发者中心使用。保留首页服务状态、管理入口及原有快捷操作。

### 2026-12-27 桌面模型管理接入本地唤醒

维护者要求统一管理唤醒模型。桌面 ModelService 复用语音控制持有的本地检测器和安装流程，合并目录与运行状态。此前的语音控制独立入口仍可用。下载、删除和校验统一，唤醒授权仍独立。避免将麦克风控制暴露给通用模型加载、后台自启、空闲释放和远程 API。回退时移除本地目录接线即可，目录布局及口令偏好沿用原版本。见[桌面契约](../desktop-v2/baseline-and-contract.md)。

### 2026-12-27 D07 同名制品兼容与下载取消

- 上游同一 URL 下的三份发布包发生变化。为避免已有离线安装被迫重装，保留逻辑版本和目录，清单增加可选 previous_manifest_sha256。只接受完整旧安装标记按 Go 的 json.Marshal([]FileEntry) 原序编码后得到的固定摘要，并按相应清单核验每个文件、大小、摘要和额外文件。拒绝新旧混装。运行时按实际核验的文件集计算身份。新下载和归档导入只用当前固定值。
- 模型详情区分下载制品、附属文件和项目主页。桌面受管服务按现有策略限制实验模型下载。外部服务不展示本机推断的制品信息。新增仅供管理员调用的下载取消接口，返回实际终态，旧服务不确认时保留轮询。默认下载操作超时与下载器一致，显式配置优先。见 [D07](../../evidence/D07.md)。
