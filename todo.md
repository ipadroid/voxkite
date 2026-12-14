# todo.md — Voxkite 开发任务清单

规则见根目录 `AGENTS.md`。任务验收通过后从本文件移除，并追加到 `done.md`。

- 状态：`TODO` / `IN_PROGRESS` / `DONE (mock-only)` / `BLOCKED`。
- 设计任务 ID（G00A…G28）见 `voxkite/docs/voxkite-design/TASKS.md`；下表是拆分后的可派发任务。
- **范围**是该任务唯一可修改的路径；**验收**是必须真实执行并通过的检查。
- 路径省略前缀 `voxkite/`。所有 `go test` 在 `voxkite/` 目录下执行。


部署样例沿用前台 `serve` 和只读 `status`。Worker 使用 stdio，已接入模型加载、状态、卸载和聚合音频预算查询。

## v3.1 审查整改与增量开发

当前开发优先级：先在 macOS 跑通本地语音转写、语音合成、改写和 SDK 接入，按可用业务流程逐项验收。Windows、正式模型分发及来源与许可材料暂缓。难以稳定复现的问题保留现有证据，后续联调遇到时再定位。

按审查第 10–12 章执行。原 F/G/VX 编号用于追踪。主控以 f9ef170 为基线复核源码和已有证据；文档与设计目录迁移快照为 7f7e9f6，整改在 review/v3.1-remediation 集成。后续开发使用 Codex GPT-6.1 Terra，medium，serviceTier=priority（Fast）。最多两个开发 Agent 同时运行，各用独立 worktree。只并行无硬依赖、无共享写入范围的任务。同一任务或有依赖关系的任务优先续用原 Agent 和隔离 worktree。独立任务使用新 Agent，复用时先清空上下文。每项独立提交与验收。失败先续跑同一 Agent，累计三次后主控接手。每项附同 ID evidence，主控验收后合并、运行 make check、记账、清理。真实模型、平台或 SDK 各自独立验收。后续设计用表中任务作为分解锚点，派发前固化具体文件、契约和最小可验收范围。

E03-03 首轮只交付 Darwin `waitid(WNOWAIT)` 探针及基线证据（`93ec4dc`）。已续派原工作树实现回收前的进程组清退。Darwin 先做真实验收，其他 Unix 平台单独记证。 第二轮交付真实进程红测（`972b78d`），复现组长退出后后代未清退；第三轮续派，处理 Darwin 的空组与权限错误判定。

| ID | 任务 | 范围 | 依赖 | 验收 | 状态 |
|---|---|---|---|---|---|
| S11-03 | Web 录音生命周期与采样率（G12） | examples/web/{microphone,recording,pcm-worklet}* | S11-01、S11-03A、S11-03B、S11-03C、S11-03D、S11-03E、S08-01B | node --test examples/web/*.test.*；真浏览器验证权限等待、晚到 stream 停止、设备采样率和重采样 | macOS 主流程已通过（Chromium 和普通 Safari 实录、Safari 原生授权弹窗、16 kHz 输出、刷尾和释放。实体拔插及 Firefox 实录待兼容性联调，见 evidence/S11-03.md） |
| S04-N1R | 对照排查真实 Worker REST 过载回归超时 | cmd/voxkite-worker/adaptive_native*_test.go | S04-N1、S12-02A8 | 对比 A8 前后真实过载测试，记录是否到达 WS/REST 背压及恢复，保留清退；只改有证据的夹具问题 | BLOCKED（S04-N1R3 在受控负载下 1 次通过、1 次全局超时。超时时第 168 次 REST 探测等待响应头，负载会话均已报错并关闭。S04-N1R4 单次主仓复跑通过，三会话 BACKPRESSURE 正常关闭后 REST 429；S04-N1R5 已区分拒绝、断开和等待超时，主仓原生复跑通过；先前的间歇超时原因未明） |
| S12-01 | Windows 模型锁及真实支持声明（F09/G05） | internal/model/lock*.go、docs/RELEASE.md | S07-02、S12-01A | Windows CGO0 构建与真实双进程锁测试 | BLOCKED（缺 Windows 实机或受支持的 VM；需执行双进程锁测试） |
| S12-03 | v1 平台与供应链发布门禁（F18/G05） | .github/**、Makefile、docs/{RELEASE,COMPATIBILITY,native-contract,upstream-lock}.md | S05-02、S07-03-R、S07-04、S08-02、S01-02B、S04-N1、S10-03、S12-01/02A/02B、S13-07 | make check、make native-test、真实平台 smoke、许可与可复现打包 | TODO |
| S13-08 | 可选标准 SSE/WS（含 S13-09） | server/httpapi、tests/compat | S13-07 | 真实增量、协议和跨客户端首帧 | TODO（OpenAI WAV 已实测 stream=false 继续转写、stream=true 返回 400。标准 SSE/WS 待提供稳定增量的调用链和客户端验收，见 evidence/S13-08.md） |
| E03-05B | Windows Job Object 原子启动接线与真实清退 | internal/llmruntime/{supervisor,job_windows,terminate_managed}*.go | E03-05A | 进程执行前加入 Job，正常停止、异常退出与父进程退出可回收受管后代，Windows 真机验证 | BLOCKED（缺可执行 Windows 测试的环境，当前只验证编译） |
| E03 | llama-server 进程隔离与发布验收 | internal/llmruntime/{supervisor,terminate}*.go、evidence/E03.md | E03-03、E03-04、E03-04R、E03-04P、E03-05A、E03-05B | 单实例驻留、进程清退与重启；Darwin 已通过 E03-03，Linux amd64 进程组 race 与 EPERM 已通过 E03-04R、E03-04P；Windows Job Object 和逐平台真实模型运行待验证；共享 heavy slot 由 E08 接入 | TODO |
| E11 | 人工审核质量数据集与发布门禁 | benchmarks/embedding_quality*.go、experiments/llm 文本 fixtures | E11D | 离线、许可证、保留集与 hash 锁定、评分可重复、严格缺失失败、默认不写跟踪文件 | BLOCKED（缺待评测的人工审核 gold 语料与许可记录） |
| E12 | 真实模型 A/B 与资源裁决 | benchmarks/embedding_quality*.go、experiments/llm 对应 benchmark | E05、E07、E11 | 同机质量、延迟、RSS、失败率；实测决定推荐 | TODO |
| E13 | 混合负载、故障与跨平台回归 | tests/compat/extension/**（新增） | E10、E12、S13-07E、S12-03 | Native/混合负载/跨平台单独计证 | TODO |
| E14 | 扩展发布门禁 | docs/{RELEASE,COMPATIBILITY,native-contract,upstream-lock}.md | E13 | make check、真实模型/SDK、许可及能力矩阵 | TODO |

## Desktop V2 开发任务（D00–D14，唯一桌面任务账本）

规则见根目录 `AGENTS.md` 与冻结基准 `prd/Voxkite-Desktop-V2-完整开发设计.md`。本轮正式交付 P0（`D00`–`D10` 共 11 项）；`D11`–`D13` 为 P1、`D14` 为 P2，不得提前或作为 P0 前置依赖。固定 15 项编号，不拆分不合并。默认派发 provider/model 遵守 `AGENTS.md` 规定（`antigravity` / `gemini-4-hydrogen` / `thought_level=medium`）。

| ID | 优先级 | 任务 | 范围 | 依赖 | 验收 | 状态 |
|---|---|---|---|---|---|---|
| D13 | P1 | Kite-Updater 正式集成 | apps/desktop/updater/**、evidence/D13.md | D10 | 复用已完成公共 Updater SDK 验签、下载、idle gate、重启健康与回滚（T27） | BLOCKED（本机工作区及仓库中未找到已完成的 Kite-Updater 公共 SDK 及《Kite-Updater-完整开发设计.md》；按冻结设计禁止自制更新框架，待提供公共 SDK 后解除） |

### Desktop V2 · 7f1426b 功能审查回归

沿用已交付 ID 回修，序号仅对应审查报告。按维护者本轮指定，所有行统一 opencode / opencode/muse-ember-1.1-free / variant=xhigh，最多三人，独立 worktree。基线已交付的依赖沿用，表中仅列本轮新增依赖。路径相对 voxkite/apps/desktop，含对应同名测试、同目录同前缀测试及仅追加 voxkite/evidence/对应ID.md。公共契约不变。先写失败测试，落实最小修复，再跑验证。G 后接包名表示在桌面模块运行 go test -race -count=1 对应包，F 后接用例表示 frontend 中 npm test -- tests/对应名.spec.ts 并 npm run build。主控逐批检查 git diff --check、make check、桌面模块测试和真实调用，按 §13.2 留证。涉及系统权限的未实测路径单列。仅清理本轮已验收分支与 worktree。

| ID | 批次 | 目标与接口约束 | 唯一修改范围 | 新增依赖 | 验收 | 状态 |
|---|---|---|---|---|---|---|
| D14 | 5 | 10 仅明确开启、可信同控件投递后限时学习，撤销可验证 | services/{learning_service,dictation_service}.go、platform/darwin_cgo.go、app/lifecycle.go、frontend/src/components/LearningContextPanel.vue、frontend/tests/d14.spec.ts | D12 | G ./services ./platform，F d14；开关、目标变化、敏感拦截、撤销 | BLOCKED（代码与隔离测试已通过，麦克风、辅助功能和输入监控未授权。待授权后用临时文稿执行两次真实听写纠错、切焦和撤销，见 evidence/D14.md） |

2026-12-13 维护者批准体验评审 A/B/C，唯一例外为 A2 两个名称“语音识别”“语音输入”保留，仅用操作说明区别。评审见本机下载目录 Voxkite-Desktop-review-7f1426b.7IIZjL/ux.md。保留现有八入口、统一文件队列和品牌；先高频再设置和模型，C 贯穿各页。所有新增页面变更验收中英、1024×720 和 1200×820、大字号、Tab/Esc、空态/失败/恢复；本地依赖优先 pnpm install --offline --frozen-lockfile。D01 输出共享弹窗焦点工具后接入其他页面。D09 与 D01 同期如需焦点工具由主控在两者合入后统一复核。前后批文件交接以验收为界。

D01 主控契约补充：仅新增桌面内部 DictationService.SetShortcutCapture(active bool) error 与对应可选桥接 setShortcutCapture(active: boolean): Promise<void>。Coordinator 内用互斥状态隔离录入，不落盘、有超时恢复。D09 的 /dictation?tab=history 和 ?tab=dictionary 需保留。主控已补 D09 RuntimeSnapshot.managedIdleTimeout 可选字段（只有当前桌面确认启动的受管进程才回显）。

D01/D06/D09 已交付代码的整体验收仍有 BLOCKED 项，详见相应 evidence。macOS 本次换包后显示麦克风未请求、辅助功能和输入监听未授权，真实录音、隐藏窗口热键与外部同控件投递待权限可用后复测。真实硬件热拔插待设备条件，禁止自行改系统授权。D08 接管普通页面页脚及侧栏服务入口精简，保留 D01 订阅与复制。D03 若 Wails 内置文件拖放事件足够则无需新协议。

D12 受理 D03/D04/D06 已验收代码，硬件待整体验收。允许同包测试、平台私有 AX 可信选区读取实现 platform/selection_darwin.go，不改对外 DTO。托盘增加不激活入口。D03 真实 Finder 拖放待整包复核。

D01 主控修正八页共享 PageHeader、AppShell、main.css 及模型详情等标题拖拽区，交互控件排除，F desktop 与真机拖拽。D12 主控复核真实音频与并发端口，原 Agent 回修朗读重入与迟到状态。

D14 派发条件为 D12 回修验收。观察契约限成功投递后 15 秒内，投递前从同一会话绑定独立持有控件引用，只允许验证成功的本次插入范围。禁止整篇 AXValue 轮询、读剪贴板或捕获其他输入；不支持局部范围即跳过。关闭、退出、切焦、新会话、超时均取消并释放。单次投递最多计一次，新投递重复纠错方可晋升；撤销保留原个人词条。授权范围补充 dictation/coordinator.go 及同包测试，沿用原协议。OpenCode Muse Ember 1.1 Free XHigh。

2026-12-13 主控验收记录：D12 当前 3940a39 桌面 race 下 services 118.713s、tests 38.633s 均通过，跳过真实通用剪贴板测试。audio/TestMalgoProviderColdVsWarmBenchmarkAB 第 6 个样本 WarmReused=false，前轮同包通过。该基准直接打开默认采集设备，无文件持久化；保留失败，不继续自动打开麦克风。后续常规回归排除真实设备测试，热复用留待真机联调。

D12 真机外部 AX 选区、托盘朗读和真实扬声器仍 BLOCKED，待系统授权与设备实测。D14 已具备代码依赖。主控已将 observeCorrection 收为内部方法，新增代码必须从真实投递触发。允许内部辅助文件及 preferences/learning.go 同包最小修正与测试，不得新增 Wails 对外方法。

D14 2026-12-13 主控首轮验收退回 e3d39b1，当时退回原分支。投递前仅取选区和长度元数据，投递后首读必须匹配原锚点。禁止用整篇长度差扩读上下文。关停、清空和新会话必须阻止迟到交接与写入。第二轮 f9f538e 经主控补短追加保护后合入 b7c2f51，05c2312 修正当前状态文案。

### 2026-12-13 模型选择与字幕真机复核
- D03/D04/D05/D06/D09 BLOCKED（安装后主窗口目视与手动操作）。主控，应用已安装且受管服务正常，CUA 全系统可见窗口为 0，访问正式路径返回 cgWindowNotFound。恢复窗口访问后核对音频页与各选择器、字幕样式/拖动。真实按键听写上屏需另行授权，本轮麦克风只授权三次计时且已用完。实现、自动测试与原生模型证据见各 D 编号。

### 2026-12-15 第三版桌面界面（沿用 D01/D09）

- D01/D09 回修第三版：实现与前端回归、Intel macOS 打包通过，待独立分支评审；总体真机验收 BLOCKED（未覆盖安装，待独立启动并验证麦克风、全局听写与真实播放；仓库基线 Worker 的 Darwin owner 测试失败）。见 [D01 第三版证据](voxkite/evidence/D01.md#2026-12-15-桌面界面第三版分支验收)。

### 2026-12-15 真机反馈回修（沿用 D01/D02/D06/D09）

- 分支实现与自动回归通过：共享容器按窗口扩展，首页深色品牌操作卡、语音输入四子页签和语音识别设置页签已实现。真实麦克风、系统级快捷键与播放待试包真机复核。见 [D01 R4 验收](voxkite/evidence/D01.md#2026-12-15-真机反馈回修r4)。
