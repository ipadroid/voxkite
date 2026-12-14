# 测试、CI 与验收

层次：纯 Go unit（audio/segmenter/state/scheduler/normalizer）、contract suite（mock Runtime、Embedded、Worker fake child、Remote httptest）、native integration（显式 build tag、固定模型 checksum）、平台 smoke、benchmark、故障注入/长时间运行。mock provider 返回确定性 transcript 与时间戳，不作为真实准确率数据。使用 fake clock 测 idle/timeout/backoff，不用大量 sleep。

上游锁定分工：G00A 锁定 native API/模型/工具链，G00B 建立性能与资源基线，G00C 负责 macOS 原生库打包与进程卫生。本文中所有未确定的架构、许可、checksum、阈值、签名与公证结论一律写"待 G00A/G00B/G00C 验证"，不填占位数字。

## 命令

建议命令（待 G01 建立 Makefile）：

```bash
make fmt-check
make test             # CGO_ENABLED=0 go test ./...
make race             # CGO_ENABLED=1 go test -race ./...（非 native）
make vet
make test-contract
make test-native      # -tags native; 需要固定模型/平台
make build-native
make bench            # 生成 JSON + CSV，不伪造硬件数据
```

## CI 平台规则

CI：Linux amd64 纯 Go + race；macOS amd64 真实 runner 或用户本机手工 gate；macOS arm64、Linux arm64、Windows amd64 在拥有 runner 和 native lib 后启用。不能用 Rosetta/ARM 或 Linux benchmark 代替 Intel Mac 原生验收。CGO 交叉编译不当作真实平台验证。

## 测试集合

- 音频 fuzz：WAV/parser/IPC framing/WS controls，限制内存，offset monotonic，随机拆包不改变输出。
- Session: Finish 重入、并发 Cancel、feed after terminal、slow consumer、队列满、partial replacement、terminal exactly once；1000 轮 fake session 无 goroutine/FD 持续增长。
- Model：校验、并发 load、active lease unload、原子安装、恶意归档、disk full。
- Worker：异常退出、hang、read/write 短帧、stderr flood、重启退避、graceful close、pending 全部完成。
- API：multipart limits、模型不支持、HTTP text/json、WS ticket、event order、断连、TLS/auth；client CGO=0。
- Cleanup：raw 不变、数字/否定/路径保护、词典冲突、失败回退、未经授权不联网；TTS 人工发音回归。

## 真实语音输入体验回归

目的：验证"真实语音 → 分段 → raw 文本"链路的不变量（不丢音、不改原文、终态唯一），不承诺识别准确率。归属 G28；人工试听与主观卡顿结论由 G11、G16、G28 的 evidence 承载。

Fixture（`tests/fixtures/real/`）：每个 fixture 目录必须含 README，记录来源、许可、录制设备/采样率、授权状态与隐私确认；无授权或含隐私的素材不得入库。

- 短句：`short-2s` / `short-5s` / `short-10s`，单句短语音。
- 连续：`continuous-30s` / `continuous-60s`，连续说话不间断。
- 混合：`mixed-zh-en`，中英混合同句。
- 静音：`silence`，纯静音无语音。
- 口头禅：`filler`，含"呃/嗯/那个"类填充。
- 技术术语：`tech-term`，含 Redis、goroutine 等专有词。
- 句尾尾音：`tail-final`，句末带尾音/语气收尾。

端到端断言（native build tag `native`，固定模型 checksum）：

1. raw 文本不被修改：raw 模式下 `raw_text` 与 provider 原始输出逐字一致；后处理（Fast/Smart/Rewrite）结果不得写回 raw。
2. 分段不重叠、不丢尾音：相邻 segment 满足 `prev.end_sample <= next.start_sample`；末段尾部有效语音（含尾音）必须被某段 `end_sample` 覆盖，不得在 Finish/Cancel 边界被截断丢弃。
3. Finish flush 最后一段：`session.finish` 后末段必定产出 `transcript.final`，不因静音阈值未满足而丢段。
4. 事件序号与终态 exactly once：`seq` 单调递增（partial 合并允许 gap，按 `contracts/wire.md`）；`transcript.final` 每 segment 恰好一次；`session.completed` / `session.canceled` / terminal error 三者互斥且恰好一次。
5. finish-to-completed 延迟：只记录不设门槛，写入 evidence；mock 结果不得作为该延迟的门槛依据，真实阈值待 G00B 验证。

限制：不用 ASR 自身输出做"准确发音"断言；fixture 的识别准确率不写入任何 gate；人工试听与主观卡顿结论不得由自动化断言代替。

## CGO_ENABLED=0 Remote Client 验收

归属 G19。Module path 为 `github.com/ipadroid/voxkite`。

```bash
CGO_ENABLED=0 go test ./pkg/client/... ./runtime/remote/...
CGO_ENABLED=0 go list -deps ./pkg/client/... ./runtime/remote/...
```

- `CGO_ENABLED=0 go test ./pkg/client/... ./runtime/remote/...` 必须通过；不允许用 platform-specific skip 掩盖失败。
- `go list -deps` 输出不得包含任何 native package：不得含 `github.com/ipadroid/voxkite/providers/sherpa` 及其 native 变体（实际包路径以 G01/G05 落地结果为准），也不得含通过 cgo 链接到 onnxruntime/sherpa 动态库的包。Remote Client 的公共接口不得出现 native 类型。
- 同一套 contract suite 在 Embedded / Worker / Remote 上复用：测试文件与断言共享，仅 transport 注入不同；WS 不要求逐事件时序与 IPC 相同，但终态与文本一致（`contracts/wire.md`）。
- Remote 专属负向用例同批覆盖：TLS 校验失败、token 缺失/过期、deadline 到期、断连、错误码映射、响应格式（`text` / `json` / `voxkite_verbose`）与本地一致。

## macOS 原生库打包验证

归属 G00C（打包与进程卫生），发布前由 G27 复核。测试只做可重复的本地检查。

- 可重复检查脚本（建议 `scripts/check-native-bundle.sh`，由 G00C 落地）：脚本必须可重复执行、退出码明确、断言失败即失败，不允许以 warning 放行。
- 动态库架构：对每个 `.dylib` 断言 `lipo -archs` / `file` 输出包含目标架构（amd64、arm64 分别检查，不要求 universal binary）；实际提供哪些架构待 G00C 验证。
- rpath / 加载路径：用 `otool -L` 断言依赖使用 `@rpath` / `@loader_path` 等可重定位形式；禁止出现开发机绝对路径（`/Users/...`、`/opt/homebrew`、`/usr/local` 等）。
- 安装后首次运行不依赖开发机路径：把安装产物复制到临时目录，清空 `DYLD_*` 环境变量，在不依赖 GOPATH/源码树的干净环境下启动 `voxkite --version` 与 `voxkite doctor`，断言可运行且不加载开发机上的库或模型。
- codesign / notarization / Gatekeeper 不在测试套件内断言：由 G00C 与 G27 验证。测试与文档不得声称"已通过公证""已通过 Gatekeeper"，除非 G27 附有真实 `codesign -dv`、`spctl` 输出与公证票据证据。

## 模型生命周期竞态测试

归属 G12（与 G16 的 worker idle unload 联动）。

- singleflight load：同一模型 N 个并发 load 只触发一次实际加载（加载计数断言）；成功后每个等待方获得独立 lease（refcount 各计一次，不共享 lease 句柄），失败方全部收到同一错误。
- lease 与 unload 竞争：存在活动 lease 时 unload 必须返回 conflict/busy 或标记 deferred；不得释放仍在使用的原生对象；unload 请求在最后一个 lease 释放后生效。
- 加载失败回滚：失败后进入 FAILED（保留错误与可重试属性），随后按文件校验结果恢复到 VERIFIED 或 ABSENT；不残留半初始化 native 句柄、不残留 staging 临时文件、不泄漏 heavy slot；随后重试 load 可成功。
- idle unload 竞态：fake clock 推进到 idle 阈值与并发 lease 获取同时发生；不允许在 lease 获取过程中开始卸载；两者的判定必须互斥或定序，边界时刻必须被覆盖。
- 跨进程锁：按 id/version 的文件锁在两个独立进程（或独立打开的句柄）之间互斥；锁释放后可再次获取；异常退出后锁文件不残留影响下次启动。
- 通用断言：`-race` 下通过；无 goroutine/FD 持续增长；不依赖真实网络与真实大模型（用受控 fake loader），真实模型路径下的对应行为待 G00A 验证。

## Mock 验收与真实 Native 验收的隔离规则

- mock / contract suite 通过**不得**作为 native 验收证据，也不得写入任何 native 相关结论。
- native 测试必须同时满足：显式 build tag `native`（默认 `go test ./...` 不编译不运行）、固定模型 checksum（`model_sha256` 写入测试输出与 evidence）、记录 evidence（命令、真实退出码、go version、GOOS/GOARCH、native lib 与 model SHA、平台、known issues）。
- 无模型、无平台或无权限时，native 测试必须清晰 SKIP/BLOCKED 并说明原因，不计入 native 验收。
- 任务状态 `DONE (mock-only)` 表示仅 mock/contract 通过：不得宣称 native 可用、不得写入兼容性矩阵的"已验证"、不得计入阶段 gate（G11、G16、G19、G27 等门槛均按此判定）。
- 冲突处理：本节与本文任何"测试通过即视为该特性可用"的表述冲突时，以本节为准；本文其他章节的命令、CI 平台规则与测试集合继续有效。

## 兼容性矩阵维护规则

- 矩阵文件：`docs/COMPATIBILITY.md`，维度：Provider / Model / Platform / Runtime。
- 每条 evidence 产出后，在同一变更内更新矩阵对应条目：结论、evidence 路径（如 `evidence/G16.md`）、验证日期、平台与版本。矩阵是 evidence 的索引，不是新结论来源。
- 只有附了 evidence 路径的条目才能标"已验证"。
- 未验证项一律标"未验证 / 待验证"，禁止标"支持""兼容""可用"。
- "已验证"只对具体维度组合成立（如"macOS amd64 + sensevoice-int8 + Embedded"），不得外推到其他平台、模型或 runtime。
- 只有交叉编译通过而无原生 runner 的平台，只能写"交叉编译通过"，不得写"平台已支持"。
- 矩阵维护由 G28 承担；G27 发布前复核矩阵与 evidence 一致，不一致即阻塞发布。

## 证据要求

每阶段 evidence 要记录：git commit、go version、GOOS/GOARCH、native lib/model SHA、命令、真实退出码与结果、fixture 来源、known issues。Gate 失败不能标 DONE；允许下游 mock 研发但不发布 native 功能。

补充：evidence 必须标明本轮属于 mock/contract 还是 native（含 build tag 与模型 checksum）；真实语音 fixture 记录来源与许可；涉及平台/模型/runtime 结论时同步更新 `docs/COMPATIBILITY.md` 并在 evidence 中链接对应条目。
