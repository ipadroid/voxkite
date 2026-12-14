# 路线图与阶段 Gate

```mermaid
flowchart LR
 P0[P0 G00-G01 技术与工程基线] --> P1[P1 G02-G11 SDK/CLI]
 P1 --> P2[P2 G12-G16 Worker与资源]
 P2 --> P3[P3 G17-G19 Service]
 P3 --> P4[P4 G20-G22 Cleanup]
 P3 --> P5[P5 G23-G26 TTS/新引擎]
```

P0 实验验证与工具链。P1 只做首个真实端到端 ASR，不急于全量 provider。P2 实现生产级进程隔离与模型生命周期。P3 完成本地共享与服务端可接入。P4、P5 可并行（共享 scheduler 契约不变），不阻塞基础版本。G27 为发布集成 gate。每阶段先演示真实闭环，再增加下一层复杂度；未通过真实硬件 gate，不以 mock 结果替代。

建议版本：v0.1-alpha SDK/CLI；v0.2-alpha Worker；v0.3-beta HTTP/WS/daemon；v0.4 可选文本增强；v0.5 TTS；版本号仅规划，发布由维护者决定。

明确延后：全局桌面热键/输入注入（业务端）、gRPC/MCP、GPU 自动后端、多 worker、声纹/说话人分离、语音唤醒/AEC、GOP/强制对齐、MP3/Opus、K8s、多租户计费。若真实需求触发再写 ADR 与任务。
