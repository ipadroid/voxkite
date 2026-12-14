# 模型管理

## Catalog 与缓存

Manifest 字段以「Manifest 字段」小节的表为规范来源（v0.1 的字段清单是它的子集）。不可将未知 checksum 写为虚构值；缺失的 catalog entry 标 unverified，默认拒绝自动下载，G12 审查后填入真实值。对于手工模型 import 也需显式 manifest、校验文件和来源。

默认缓存遵循 os.UserCacheDir（模型可通过 config 覆盖）；布局 `models/<id>/<version>/`；`.partial` staging 同一文件系统；按 id/version 跨进程文件锁；下载到临时文件，限制大小与超时，校验 SHA256，再解包到 staging，检查所有文件后原子 rename。拒绝 `..`、绝对路径、symlink/hardlink、设备文件、zip bomb、超出 manifest 的文件/大小；失败清理临时目录。仅 HTTPS 和受信来源，限制重定向；禁止通过公网 API 传任意下载 URL 或文件路径。

状态：ABSENT → DOWNLOADING → VERIFIED → LOADING → READY → UNLOADING → VERIFIED。错误进入 FAILED（保留错误及可重试属性）；可恢复到 ABSENT/VERIFIED 视文件校验结果。cache 文件 VERIFIED 不代表 model 已加载。并发 load singleflight；加载 lease 期间 refcount>0，unload 返回 conflict/busy 或标 deferred。空闲计时从最后 lease release 起算；只在 refcount=0 卸载。磁盘删除与内存卸载分离，禁止删除活动版本。升级新版本并行存储，切换默认 alias 原子化，不覆盖被使用文件。

## Manifest 字段

字段级契约如下。取值一列写死允许的枚举或格式；缺失时的处理是硬规则，不得由实现临时放宽。

| 字段 | 含义 | 取值 | 缺失时的处理 |
|---|---|---|---|
| id | 模型唯一标识 | 字符串，全局唯一，等于缓存目录名 | entry 无效，拒绝注册与下载 |
| version | 固定版本 | 不可变标识（语义化版本或上游 tag/commit 摘要）；禁止 `latest`、禁止浮动分支 | 拒绝自动下载；仅手工 import 且显式填写后可用 |
| provider | 上游提供方 | 字符串 | 标 `unverified`，不可用于分发 |
| task | 目标任务 | `asr` / `tts` / `llm` / `vad` / 其他显式值 | entry 无效，拒绝注册 |
| format | 权重/归档格式 | 具体格式字符串 | 拒绝自动下载 |
| quantization | 量化类型 | 具体量化标识 | 标 `unverified`，不可用于分发 |
| files[] | 模型文件清单 | `[{relative_path, size, sha256}]` | `sha256` 缺失或非 64 位十六进制 → 拒绝自动下载 |
| archive | 归档包描述 | `{url, size, sha256}` | `sha256` 缺失 → 拒绝自动下载；`url` 缺失 → entry 不可拉取 |
| license | 许可标识 | 许可名称或 SPDX 标识 | 视为未确认许可，不得默认分发 |
| license_url | 许可原文地址 | HTTPS URL | 标 `unverified`，不可用于分发 |
| redistribution | 是否允许再分发 | `allowed` / `restricted` / `unknown` | 记为 `unknown` |
| commercial_use | 是否允许商用 | `allowed` / `restricted` / `unknown` | 记为 `unknown` |
| source_url | 上游来源地址 | HTTPS URL | 标 `unverified`，不可用于分发 |
| source_commit | 上游不可变提交 | commit SHA（非 `latest`、非分支名） | 标 `unverified`，不可用于分发 |
| capabilities | 能力显式声明 | 能力名列表 | 视为不支持任何能力（不按缺省乐观推断） |
| native_compat | 与 native runtime 的兼容声明 | 兼容矩阵条目 | 不得载入 native runtime |
| verification | 校验状态 | `unverified` / `verified` / `blocked` | 记为 `unverified` |
| verified_at | 校验完成时间 | RFC3339 时间戳 | 强制 `unverified` |
| verified_by | 校验责任方 | 人或流程标识 | 强制 `unverified` |
| evidence | 校验证据路径 | 仓库内相对路径 | 强制 `unverified` |

Manifest 规则：

- 未知值不得猜测。缺信息时写 `unknown` 并把 `verification` 标为 `unverified`；禁止把未知 checksum 写成虚构值或占位值（`0000…`、`deadbeef` 之类）。
- `verification != verified` 的条目默认拒绝自动下载；只有显式本地导入路径可绕过，且必须记录来源与证据。
- 许可未确认（`license` 缺失，或 `commercial_use` / `redistribution` 为 `unknown`）的模型不得默认分发；`redistribution` / `commercial_use` 为 `restricted` 时，必须在分发物中附带条件说明。
- `verification: blocked` 表示已知不可用或已被撤回，行为与 `unverified` 一致地拒绝下载，并单独保留拒绝原因。
- 配置 `models.allow_unverified: false` 为默认值；仅本地手工 import 可显式绕过该门禁，并必须在 catalog 中记录来源与操作者。
- 字段级取值由 G12 实现并由 G00A 锁定上游格式与许可结论；体积、内存与加载耗时基线待 G00B 验证，本文不写入具体数字。

## 生命周期并发安全

- Singleflight Load：同一 `id/version` 的并发 load 只触发一次实际加载，其余调用等待同一次加载的结果。加载成功后，所有等待者各自获得独立的 lease（引用计数各计一次），不得共享同一个 lease 句柄。加载失败时所有等待者收到同一错误，且该失败结果不得被下一次 load 复用。
- Lease 并发安全：refcount 原子增减，lease 释放与 unload 互斥（同一把状态锁下判定）。refcount>0 时 unload 立即返回 conflict（或标记 deferred，由最后一个 lease 释放时执行）；unload 不得等待推理队列排空，也不得阻塞在 slot 上。
- 加载失败回退：进入 FAILED（保留错误及可重试属性），随后按失败发生时的文件校验结果恢复到 VERIFIED 或 ABSENT。必须释放临时下载文件与 staging 目录、释放半初始化的 native 对象（单一 owner 释放，不依赖 finalizer）、归还已获取的调度预算与 slot。失败路径不得泄漏 lease（refcount 必须回到调用前取值）；错误需标记是否可重试（网络/超时可重试，checksum 不匹配、许可门禁拒绝不可重试）。下一次 load 必须是全新尝试，不得复用失败的单飞结果或半成品文件。
- 空闲卸载竞态：idle timer 到期与新 lease 请求竞争时，必须在同一把锁/同一状态机内仲裁，不得"检查后卸载"的先读后写。卸载前在锁内再次检查 refcount，若期间产生了新 lease 则放弃本次卸载并重新计时。空闲时长从最后一个 lease release 起算。测试用 fake clock + 并发 lease 覆盖该竞态。

## 与调度的关系

- 模型 load/warmup 属于重推理 slot，与 ASR / TTS / LLM 推理互斥；同一时刻只允许一个模型处于加载或换入过程。
- unload、cancel、status、verify 等控制操作走独立的 control lane，不经过推理队列，因此不被饱和的推理队列阻塞，也不占用重推理 slot。
- active lease 时的 unload 立即返回 conflict，不排队、不等待推理槽空闲。
- 控制 lane 本身必须有界：并发控制请求数量上限固定，超限明确返回错误，不得靠无限 goroutine 规避背压。

## 管理接口

`models list / status / pull / verify / import`（CLI 本地）/ `load / unload / remove`。下载任务独立于推理队列；可取消，进度事件无原始音频。Offline 模式禁用 Pull；用户必须显式授权下载。发布版记录模型 license/NOTICE，模型和 runtime 许可分别审核。默认不随 binary 打包大模型。

## 验收与测试

- 重复 pull 幂等；checksum mismatch 拒绝并清理。
- 并发 load singleflight：N 个并发 load 只触发一次实际加载，N 个 lease 计数正确，失败时全部收到同一错误。
- lease / unload 竞争：active lease 时 unload 返回 conflict；refcount 归零后 unload 成功；deferred unload 在最后一个 lease 释放时执行。
- 加载失败回滚：状态回到 VERIFIED/ABSENT，临时文件、native 对象、调度预算全部释放，无 lease 泄漏，错误可重试标记正确，下一次 load 不复用失败结果。
- idle timer fake clock + 并发 lease：覆盖 timer 到期与新 lease 同时发生的竞态。
- 许可与 verification 门禁：`unverified` 条目拒绝自动下载；许可缺失或 `commercial_use` / `redistribution` 为 `unknown` 的条目拒绝默认分发；`models.allow_unverified: false` 为默认，手工 import 绕过路径记录来源。
- 跨进程锁：并发进程对同 id/version 互斥。
- 恶意归档：path traversal、symlink、zip bomb、超限文件与大小均被拒绝。
- 磁盘不足：下载或解包阶段失败后状态回退且临时文件清理。
- 升级回退：新旧版本并行存储，alias 原子切换，可回退到旧版本。
- 断点/失败清理（续传可后续实现）；worker 重启后 state reset。
