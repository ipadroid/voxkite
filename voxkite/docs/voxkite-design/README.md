# Voxkite — 开发规范与 Agent 执行手册

版本：0.2-design | 2026-12-05 | 状态：设计已修订，待复审、待实现、待基准验证

Voxkite 是面向 Go 应用、桌面工具和服务端的离线优先语音基础设施。核心路线：**SDK-first / Service-ready / Worker-isolated**。以 SenseVoice INT8 + Silero VAD + sherpa-onnx 为首个真实闭环，统一音频、会话、模型、调度、文本增强接口。服务是 SDK 的接入层，而非另一套实现。

它不是简单封装 sherpa-onnx，也不是另一个普通的 ASR Server，而是一个能够管理多种语音模型、协调计算资源、隔离原生推理风险，并向各种应用提供统一语音能力的运行时。核心竞争力六支柱（详见 `docs/PRD.md`）：低资源推理、原生故障隔离、统一任务调度、多模型与引擎、本地隐私优先、统一接入方式。

## 阅读与执行顺序

1. `AGENTS.md`：必须遵循的开发规则。
2. `CHANGELOG.md`、`REVIEW-RESOLUTION.md`：v0.1 → v0.2 改了什么、第一次审查的 18 项问题如何处理。
3. `docs/PRD.md`、`docs/ARCHITECTURE.md`：范围、模块与架构决策。
4. `TASKS.md`：任务依赖（硬依赖与验证门槛）、逐项实现和验收；先执行 G00A/G00B/G00C 与 G01，不跳过验证。
5. 按任务阅读 `docs/` 的详细规范、`contracts/` 的协议及 API 草案、`configs/eco.yaml`。
6. `docs/BENCHMARK.md`：实际性能验证，尤其是 Intel Mac。
7. `docs/COMPATIBILITY.md`：Provider / Model / Platform / Runtime 的已验证与未验证状态。
8. `docs/adr/`：决策和变更约束（0001–0008 为初始决策，0009 起为 v0.2 追加）。

`archive/v0.1-design/` 是冻结的历史版本，只读、不再修改、不参与实现；它保留品牌重命名后的 v0.1 内容，供对照。

## 交付阶段

| 阶段 | 交付 | 退出门槛 |
|---|---|---|
| P0 | 技术验证 | Intel amd64 原生识别、VAD，记录真实资源消耗与版本锁 |
| P1 | Core SDK + CLI | WAV、麦克风分段识别、原始文本、确定性纠错；纯 Go mock 测试 |
| P2 | Worker | IPC、进程隔离、模型管理、单机调度、恢复与内存回收 |
| P3 | Service | REST、WS、Remote Client、单机 daemon、认证及部署 |
| P4 | 智能后处理 | 可选 llama.cpp / 用户 Agent / 云端适配，超时回退 |
| P5 | 语音扩展 | Kokoro TTS、真正流式模型、可选其他运行时 |

P0–P3 为基础产品目标；P4–P5 独立交付，不阻塞 ASR，且不依赖整个 Service 阶段完成。TTS 的验证可提前，但完整接入在 P5。

## 建议启动指令（给 Coding Agent）

```text
阅读 AGENTS.md、README.md、CHANGELOG.md、REVIEW-RESOLUTION.md、TASKS.md、docs/PRD.md、docs/ARCHITECTURE.md。
按 G00A/G00B/G00C 与 G01 开始执行，不要一次性生成所有模块，不要虚构验证结果。
每次只领取硬依赖已完成的任务；先写失败测试或可重复验证脚本，再实现。
完成后运行验收命令，更新 TASKS.md 状态、evidence/ 下的证据与 docs/COMPATIBILITY.md，列出阻塞和后续任务。
未通过验证门槛的条目只能标 DONE (mock-only) 或 BLOCKED；允许 mock 路径继续但禁止宣称 native 已可用。
```

本包是规范、任务和契约草案，不包含已运行的 Go 实现、模型二进制或实测报告。代码签名为 Voxkite 自己的拟定接口，不是第三方库 API 保证。Go module path 为 `github.com/ipadroid/voxkite`；许可证和发布签名由维护者确定，未授权前不要擅自发布。所有性能目标及默认数值需经过 G00B 复核。
