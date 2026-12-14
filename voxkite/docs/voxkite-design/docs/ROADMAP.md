# 路线图与阶段 Gate

```mermaid
flowchart LR
  P0[P0 G00A/G00B/G00C + G01 技术与工程基线] --> P1[P1 G02-G11 SDK/CLI]
  P1 --> P2[P2 G12-G16 Worker与资源]
  P2 --> P3[P3 G17-G19 Service]
  P1 --> P4[P4 G20-G22 Cleanup]
  P1 --> P5[P5 G23-G26 TTS/新引擎]
  P3 --> P4
  P3 --> P5
  P2 --> G28[G28 体验回归与兼容矩阵]
  P3 --> G27[G27 发布]
```

## 依赖规则

- **硬依赖**决定能否开始；**验证门槛**决定能否标 DONE（见 TASKS.md）。
- P0 拆为三项：G00A（API/模型/工具链锁定）、G00B（性能与资源基线）、G00C（打包与进程卫生），与 G01 并行。
- G02 只硬依赖 G01；涉及 native 能力的契约由 G02N 在 G00A 通过后冻结。
- P3（G17–G19）可在 mock/embedded runtime 上开发，真实 Worker（G16）是验证门槛而不是硬依赖。
- P4、P5 的选型与基准（G20、G23、G25、G26）不再依赖 P3 完成；接入 REST 的部分（G22、G24）才依赖 G17。
- G28 在 P1 与 P2 gate 之后持续运行，维护真实语音体验回归与 `docs/COMPATIBILITY.md`。

P0 实验验证与工具链。P1 只做首个真实端到端 ASR，不急于全量 provider。P2 实现生产级进程隔离与模型生命周期。P3 完成本地共享与服务端可接入。P4、P5 可并行（共享 scheduler 契约不变），不阻塞基础版本。G27 为发布集成 gate。每阶段先演示真实闭环，再增加下一层复杂度；未通过真实硬件 gate，不以 mock 结果替代。

建议版本：v0.1-alpha SDK/CLI；v0.2-alpha Worker；v0.3-beta HTTP/WS/daemon；v0.4 可选文本增强；v0.5 TTS；版本号仅规划，发布由维护者决定。

明确延后：全局桌面热键/输入注入（业务端）、gRPC/MCP、GPU 自动后端、多 worker/多 heavy slot、声纹/说话人分离、语音唤醒/AEC、GOP/强制对齐、MP3/Opus、K8s、多租户计费。若真实需求触发再写 ADR 与任务。
