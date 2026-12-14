# ADR 0001–0008（拟定，进入 G02 冻结）

| ADR | 决策 | 取舍/原因 | 重新评估条件 |
|---|---|---|---|
| 0001 | SDK-first + adapters | Embedded/Worker/Remote 共用 Core；不分四套代码 | 真实 API 语义无法统一 |
| 0002 | sherpa-onnx + SenseVoice INT8 + Silero | Go API、CPU、离线、多语；先验证 Intel Mac | native 性能/许可/打包不达标 |
| 0003 | Worker pipes IPC | 简洁、跨平台、无需端口；stdout framing 需保护 | 长时传输瓶颈或 native 日志不可隔离 |
| 0004 | HTTP/WS；daemon=serve | 浏览器/设备容易接入；非全量 OpenAI 兼容 | 多服务 RPC 明确需求 |
| 0005 | 原文保留，LLM opt-in | 教学与隐私、低资源、避免幻觉 | 不改变 raw 不变量 |
| 0006 | 单重推理 slot，有界 admission | 优先桌面体验，不追求吞吐 | 多用户 benchmark 证明必要 |
| 0007 | 统一模型 cache + lease | 防重复加载、卸载竞态、供应链检查 | 模型需分布式管理时 |
| 0008 | 单仓库，native build tag | 便于初期迭代、Remote 无 CGO | 独立发版或依赖冲突 |

这些是设计选择，不是已经实现或性能已验证的事实。任何变更需追加 ADR（背景、方案、决策、影响、迁移、验收），不覆盖历史记录。
