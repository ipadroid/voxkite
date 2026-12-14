# AGENTS.md — Coding Agent 工作协议

## 目标与优先级

- 保证 ASR 语义正确、音频不丢失、资源有界、原始文本不可静默修改；其次优化延迟和吞吐。
- 默认离线、CPU、单推理任务、无 LLM、无遥测、无云端调用。
- Core 与 transport、CGO、UI 独立；仅 provider/worker 二进制可直接依赖 native library。Remote Client 必须 CGO_ENABLED=0 可编译。
- 不引入 Redis/Kafka/Kubernetes/数据库、插件市场或 Agent 编排框架到基础版本。
- 不假设 SenseVoice 支持真正的 streaming、热词注入、词级时间戳或强制对齐。能力通过 capabilities 显式暴露。
- PRD.md 的六项核心竞争力是设计北极星；任何修订若削弱其中一项，需 ADR 说明取舍。

## 命名与路径

- 品牌写作 Voxkite；标识符一律小写：`voxkite`、`voxkite-worker`、`voxkite_verbose`、指标前缀 `voxkite_`。
- Go module path：`github.com/ipadroid/voxkite`。
- 对外枚举值、指标名、二进制名、module path 一旦发布即为接口；改名需 ADR 与迁移说明。

## 依赖与状态

- **硬依赖**：前序任务未 DONE 时不得开始本任务。
- **验证门槛**：门槛未通过时可以开发并以 mock/contract 方式验证，但只能标 `DONE (mock-only)`；不得声称 native 或真实平台验收通过，不得计入阶段 gate。
- 状态集合：TODO / IN_PROGRESS / DONE / DONE (mock-only) / BLOCKED。

## 单任务工作流

1. 读取 TASKS 中任务、硬依赖、验证门槛与对应文档；确认硬依赖 DONE，记录门槛状态。领取前记录 IN_PROGRESS。
2. 先建立契约测试、可复现失败用例或验证脚本。实现最小闭环，再清理代码。
3. 不未经批准改变公开接口、协议、错误码、默认隐私策略；需要修改则新增 ADR 并同步所有契约和测试。
4. 对照任务验收执行命令，记录真实输出、平台、版本、命令、失败原因。不可用的硬件/模型/权限标为 BLOCKED，禁止伪造日志或通过假模型冒充真实测试。
5. 更新 `TASKS.md`、`evidence/<task-id>.md` 与 `docs/COMPATIBILITY.md`，列明改动文件、测试、局限、回滚办法。完成后只标记本任务。

## 规范先行与测试先行

- 规范先行（SDD）：实现前先在 `docs/` 与 `contracts/` 中确定契约；契约变更先改文档与 fixtures，再改代码。
- 测试先行（TDD）：先写失败测试或可重复验证脚本，再写实现。

## Go 规范

- Go 版本由 G01 暂定、G00A 正式锁定；依赖固定版本，不使用漂移的 main/latest；go.sum 入库。明确系统动态库、许可证、模型 SHA256。
- context 从调用方贯穿排队、IPC、网络 I/O；native 同步解码不能承诺即时取消；原生对象由单一 owner 释放，不允许 finalizer 作为主要资源回收手段。
- goroutine 必须有退出路径；有界 channel、队列、字节数、会话数、模型数；不得以无限 goroutine 规避背压。音频内存必须经 `AudioBudget` 原子预留并以 `BufferLease` 释放。
- v1 固定单 Worker、单 heavy slot；`heavy_slots > 1` 或多 Worker 需单独验证与 ADR。
- 所有公共类型与函数写 GoDoc；错误支持 errors.Is/As；结构化日志使用 slog，不输出原始音频、文本、令牌、ticket 或本机敏感路径。
- 纯 Go 测试 `CGO_ENABLED=0 go test ./...` 应能通过（native 文件 build tag 隔离）；`go test -race ./...` 在支持 race 的平台开启 CGO 运行；`go vet ./...`、gofmt、集成测试、编译检查必须执行。
- 测试分 mock/unit、contract、native integration、benchmark；native 测试显式 build tag `native`，无模型时清晰 SKIP/BLOCKED，不计入 native 验收。
- 不依赖隐式网络下载进行默认测试；语音 fixture 使用有授权、无隐私的素材并记录来源与许可。

## assessment 用途

`purpose=assessment` 强制 `raw`：不调用 normalizer 与 rewriter，不发出 corrected 事件，请求非 raw mode 返回 `ASSESSMENT_POLICY`，服务端不自动提升 mode。该策略不可配置，细节见 TEXT-CLEANUP.md。

## Definition of Done（所有任务统一）

代码、测试、接口文档、配置样例同步；所有该任务验收项真实通过；无新增数据竞态、泄漏或无界缓存；错误路径有测试；无未记录的兼容性变更；evidence 有命令与结果；`docs/COMPATIBILITY.md` 已按 evidence 更新。验证门槛未通过时只能标 `DONE (mock-only)`；缺少真实 native/硬件/跨平台证据时不能标 DONE。

## 并行约束

只并行无依赖任务，公共契约由单一 owner 修改。按阶段 gate 合并；先 mock 契约，后 provider 对接。禁止两个 Agent 同时修改同一公开 schema；禁止将任务状态当作实现证据。
