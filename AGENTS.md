# AGENTS.md — Voxkite 项目协作规则

与[设计编码规则](voxkite/docs/voxkite-design/AGENTS.md)同时生效。`voxkite/docs/voxkite-design/` 与 `prd/` 均为冻结只读目录，任何 Agent 不得修改其中的原始设计、原型或 Logo 来降低验收标准。

## 交付顺序

- 一项任务交付一个可运行、可独立验收的完整功能，内部步骤合并记账。先完成 macOS 功能闭环，再做稳定性、优化、模型评测和发布。正式人工语料、其他平台、分发材料后置。
- 本机依赖自行解决。优先复用缓存，按功能下载缺件或生成夹具；需要语料时，用 JSONL 保存初始样本、候选参考答案和验收子集。模型功能须实跑正常、异常、回退三类路径。
- 只有无法解除且阻塞当前功能才暂停，报告现象、影响和解除条件。难复现且主流程可用的问题留证后转联调。

## 角色与派发

- 主控负责设计、初始化、派发、验收、修正、合并和记账。主控写入范围：根目录 `AGENTS.md`、`todo.md`、`done.md`、`Makefile`、`.github/`，以及 `voxkite/` 下的 `go.mod`、`go.sum`、`docs/voxkite-design/**`、`pkg/{speech,asr,vad,tts,rewrite}`、`internal/clock`。
- 开发 Agent 仅改任务指定文件和 `voxkite/evidence/<ID>.md`。公共接口、DTO、错误码、协议、配置键和默认隐私策略由主控单点维护并同步契约和测试，Agent 发现问题只报告。
- 主控在 `todo.md` 登记 ID、目标、文件范围、依赖、接口契约、验收命令、状态和指定 provider／模型。先 `TODO`，派发后 `IN_PROGRESS`。依赖验收后再派发；只并行独立任务，最多 3 个 Agent（Desktop V2 阶段按维护者指示可并行 2–3 个无文件冲突的子任务），各用独立分支和 worktree；每个文件一个 owner，每项只有一个分段权威。
- 默认 `target.providerInstanceId=antigravity`、`target.model=gemini-4-hydrogen`、`target.options.thought_level=medium`（按维护者 2026-12-13 指示）。无用户指示不得换 provider。
- 平台额度、会话失败等外因中断时，用 `t3_thread_send` 唤醒原子线程，复用 worktree、分支和提交。仅原线程不存在、已归档或维护者明确要求时可重派，先在 `todo.md` 记依据。子线程超过 200 条消息时，用 `t3_thread_send` 携带 `freshContext` 重启同一 provider 会话，附任务书、已完成项、剩余项和下一步。

## 开发、验收与记账

1. Agent 先写测试，再实现并实际执行验证，提交本分支。只 commit，不 push、不建 PR、不切换或合并分支。默认测试离线且不下载模型。禁止提交模型、密钥、临时音频、TODO、FIXME、注释掉的代码或调试输出。可恢复错误不用 panic，不忽略错误，不用空实现冒充完成。
2. 交付报告含 ID、状态、改动文件、复跑命令及实际退出码和 ok/FAIL 摘要、实际输入输出和必要性能数据、证据路径、局限及影响、范围偏差、分支和提交。不得编造测试、性能、许可或 API 结论；无证据写 `unknown` 或 `BLOCKED`。
3. 主控合并至 `main`，在根目录跑通 `make check`，逐条核验验收标准、测试断言和修改范围，检查违规标记和错误处理。按需跑 `make native-test`，缺模型明确 SKIP，未实跑不计 native 验收。不合格由主控修正或退回后重验。
4. 通过后以 `DONE` 或 `DONE (mock-only)` 记账。移出 `todo.md`，在 `done.md` 追加 ID、日期、一句话、证据路径和提交，更新 `voxkite/docs/COMPATIBILITY.md`。仅为核对或修正具体条目查 `done.md`，按已记账项去重。阻塞项留在 `todo.md`，标 `BLOCKED` 并写清原因和解除条件。实施偏差追加到 `voxkite/docs/adr/0001-implementation-deviations.md`。

## 定期清理开发环境

- 主控每周一 10:00（本机时间）盘点清理，遇占用顺延到当天空闲时段。每轮验收记账后回收闲置制品；测试和脚本在成功、失败或正常取消后回收自建临时目录，保留证据。
- 按 [README](README.md#macos-开发环境清理) 核对任务、进程和打开文件。只清理 Voxkite 生成、确认闲置且可重建的文件。临时模型核对持久副本及 SHA-256 后整组删除。
- 确认 worktree 无未提交、未跟踪或需保留的忽略文件，使用不带强制参数的 `git worktree remove`。已合入 `main`、无活动任务和 checkout 的临时分支用 `git branch -d`；cherry-pick 分支另查补丁等价、独有 merge 和验收记录，先记录原引用和 SHA、验证 `cleanup-recovery/` 中的 Git bundle 再删。
- 保留长期分支、独有工作、模型库及默认模型／运行时缓存、Demo 配置和凭据、原始基准和唯一证据、发布制品、共享 Go 缓存与其他项目文件。复查 Git 状态和磁盘空间，记录日期、数量、空间变化、保留项和恢复位置。

## Desktop V2 开发纪律（D00–D14）

- **冻结基准**：`prd/` 为本轮冻结的需求与设计资料目录（只读），包含 `prd/Voxkite-Desktop-V2-完整开发设计.md`、`prd/Voxkite-Desktop-V2-原型与开发交接包.zip`、`prd/voxkite_logo.svg`，任何 Agent 不得修改其中内容来降低验收标准。
- **唯一任务账本**：继续沿用根目录 `todo.md` 和 `done.md`，禁止任何 Agent 新建独立的任务管理文件。Desktop V2 任务编号固定为 `D00`—`D14` 共 15 项（P0：`D00`–`D10`；P1：`D11`–`D13`；P2：`D14`），不得自行增加、拆分、合并编号，不得擅自提前 P1/P2 或将其变为 P0 前置依赖。
- **技术栈与架构边界**：严格采用 Wails v3 + Go + Vue 3 + TypeScript + Vite + Tailwind CSS + shadcn-vue + Pinia + vue-i18n + lucide-vue-next，复用现有 malgo 音频采集与 Voxkite Core / Daemon / Worker / Model Manager / Scheduler。严禁在桌面 UI 主进程直接加载重量级推理模型或 link 推理 CGO，严禁重复实现已有 Core 能力。仅修复经复现确认、确实阻塞本轮交付的 Core BUG，禁止借机无关重构。
- **UI 与状态约束**：严格遵循 V2 原型与视觉规范，保持八个一级页面、正式 `prd/voxkite_logo.svg`、品牌色（主交互蓝 `#2458D6`，绿色仅用于健康/成功）、统一图标与共享组件，禁止各 Agent 自行设计不同风格。原型数据仅为示例，正式实现必须连接真实后端，完整覆盖加载、空数据、模型缺失、运行中、异常、取消、重试与权限不足状态，禁止将静态页面或 Mock 数据作为最终交付。
- **默认行为与安全隐私**：默认 Fast 文本处理模式（Raw/Fast 绝不调用 LLM，Smart/Rewrite 仅用户显式选择且只在最终阶段运行）；输入历史默认关闭，不保存原始音频；默认本地优先，无隐藏云端 fallback；Token 不进前端持久化、日志或诊断包；系统语音输入须满足单会话互斥、非抢焦点 HUD、目标安全复核、最多一次安全投递和条件剪贴板恢复。
- **验收与证据**：以真实端到端功能闭环为交付标准，不得以编译通过、Mock 测试、截图或代码量代替真实功能验收。需真实硬件、系统权限或其他平台环境才能完成的验收须如实标 `BLOCKED` 并记录原因与验证方法。每项任务按设计文档 §13.2 模板在 `voxkite/evidence/<ID>.md` 留证，严禁提交敏感日志、真实 Token、私人文件或原始录音。
- **macOS 本地打包与安装**：桌面端变更合入 `main` 且需打包交付或真机验证时，统一按以下标准流程构建 `.app`、覆盖安装至 `/Applications/Voxkite.app` 并重启验证：
  ```bash
  bash voxkite/apps/desktop/build/package-macos.sh
  pkill -x VoxkiteDesktop 2>/dev/null || true
  rm -rf /Applications/Voxkite.app && cp -R /tmp/voxkite-desktop-dist/Voxkite.app /Applications/Voxkite.app
  open /Applications/Voxkite.app
  ```
