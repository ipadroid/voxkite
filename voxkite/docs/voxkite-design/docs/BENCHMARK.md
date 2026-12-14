# Benchmark：Intel Mac 低资源门槛

目标机：MacBook Pro 2020 Intel i5 / 16GB / Iris Plus。核心指标不是模型大小，而是日常开发状态下的 CPU、延迟、RSS、温度/降频与 UI 主观响应。实际 CPU 型号、核心数、macOS 版本、环境负载以 G00B 采集为准。以下全部是拟定验收目标，非实测。

## 指标定义

| 指标 | 定义 | 适用场景 |
|---|---|---|
| `rtf_decode` | 单段 native 解码 wall 时间 / 该段音频时长。不含排队、加载、传输 | 两者 |
| `rtf_session` | 会话内全部解码 wall 时间 / 会话音频总时长（含 flush 尾段，不含空闲等待） | 分段实时 |
| `cold_first_result` | 进程启动 + 模型 load + warmup + 首个结果 | 两者 |
| `warm_first_result` | 模型已加载、warmup 已完成时的首个结果 | 两者 |
| `first_final_latency` | VAD 判定语音结束到对应 `transcript.final` 发出 | 分段实时 |
| `finish_to_completed` | 客户端发送 Finish 到收到 `session.completed`，含 flush、queue wait、尾段解码、drain | 分段实时 |

两种场景必须分开报告，不得混用：

- **A. 单段离线解码**（文件 transcribe，整段 ≤ max_segment 一次 Decode）：看 `rtf_decode`、冷/热延迟、RSS。
- **B. 分段实时识别**（麦克风 / WS 会话）：看 `rtf_decode`（容量）、`first_final_latency` 与 `finish_to_completed`（体验）、pending/queue 行为。

## 门槛：容量与体验分开评估

两个门槛相互独立，任何一个都不由另一个推导，也不得互相替代。

**容量门槛（阻塞发布）**

| 指标 | Eco 目标 |
|---|---|
| 5s 段 warm `rtf_decode` | P95 < 0.8 |
| 连续 30/60s 会话 | 0 silent drop；RSS 无持续增长；满载时明确背压 |
| ASR+VAD peak RSS | ≤ 1.2GiB 作为初始预算，测不达标则评审 |
| 空闲 CPU | ASR+VAD 进程合计平均 < 3%（单逻辑核口径，无录音） |

**体验目标（独立记录，不作为容量门槛）**

| 指标 | Eco 目标 |
|---|---|
| 5s 单句 `finish_to_completed` | P95 ≤ 2s（含 queue/flush，不含 LLM） |
| `first_final_latency`（≤5s 段） | 记录实测值，暂不设门槛 |
| 冷启动 `cold_first_result` | 记录实测值，暂不设门槛（参考初值 ≤ 5s，由 G00B 决定是否设门槛） |
| LLM 可选 | 额外延迟 P95 ≤ 3s 初值；超时回退且不影响 ASR |
| 交互体验 | IDE/浏览器无明显持续卡顿；记录实测，非自动保证 |

**两者的关系（用于解释，不是门槛）**：`finish_to_completed ≈ overhead + 尾段音频秒数 × rtf_decode + queue_wait`，overhead 初值 0.5s。因此 2s 目标隐含尾段 `rtf_decode` ≲ 0.3，而容量门槛允许 0.8。RTF 0.8 回答"机器是否跟得上"，2s 回答"手感是否够快"。未达到体验目标时，在发布说明写明实测值与可选改进（2 threads、更短的 max_segment、preview），不得静默通过，也不得为了让数字好看而减少语音、假报数据或省略真实冷启动。

若 Eco 1 thread 的容量门槛不达标：测试 2 threads、调整切片或换更轻模型；如果资源压力增加则默认关闭 preview/LLM；若仍失败，发布说明标明不满足 Intel Mac 目标并回退到 file/手动录音。基准阈值变更写 ADR，经维护者确认。

## 试验矩阵

SenseVoice INT8 1/2/4 native threads、VAD 1、CPU-only；冷启动/预热、Raw/Fast、短句 2/5/10s、连续 30/60s、中英混合及静音。可选 Whisper Tiny 作为低资源对照（若有兼容模型）；LLM 0.5–0.8B Q4 1/2 threads 独立测试；TTS normal/slow 长句单独测试。每配置至少 20 次短句、5 次长句、3 次冷启动；顺序交错减少热影响；固定 fixture 和版本。测试两种负载：系统空闲、日常 IDE+浏览器（记录 baseline）；测试期间不跑其他 benchmark。

v0.2 新增测量项：

- `provider_copy_factor`：native 内部对输入的复制倍数（用于校准音频预算）。
- 传输开销：UDS 与 stdio（仅开发/测试）在相同会话下的 IPC 延迟与 CPU 差异。
- 动态超时触发率：queue/decode/finish_drain 各类超时的触发次数与当时负载。
- 自适应状态切换：NORMAL/DEGRADED/OVERLOADED 的进入次数、停留时长、触发条件。
- 模型生命周期：load/warmup 耗时、singleflight 并发 load、idle unload 后的 RSS 回落。

## 记录

指标：load/warmup ms、peak/steady RSS MB（包括子进程）、CPU %（macOS 100% = 一个逻辑核心，不是全机 100%）、`rtf_decode`、`rtf_session`、首个 final latency、Finish-to-completed P50/P95、queue wait、error/drop count、idle CPU、10min 重复会话后的 RSS、内存压力/Swap 变化、主观卡顿记录。CER 中文按字、WER 英文按词，固定标点/大小写正规化，仅作为模型对比；中英混合单独报告。LLM 单独记录生成时延、关键事实改坏率。

输出 `evidence/G00B.md` 与 `benchmarks/results/<platform>-<commit>.json` / CSV。字段：run_id, platform, cpu, ram, os, go_version, model_id, model_sha256, threads, audio_ms, warm, load_ms, queue_ms, decode_ms, rtf_decode, rtf_session, first_final_ms, finish_ms, peak_rss_bytes, cpu_pct, copy_factor, adaptive_state_changes, timeouts_triggered, errors, notes。可用 `/usr/bin/time -l`、Activity Monitor、ps 或 OS sampler；精确采样实现由 G07 验证，不假设所有平台 RSS/CPU 口径相同。

## 实测基线（G00B-2，2026-12-08）

本节记录 Intel Mac 上的首次实测基线与逐条阈值评审结果。数据来源：`evidence/G00B-2.md`；原始结果在 `benchmarks/results/darwin-amd64-g00b-2*.{json,csv}`（该目录被 Git 忽略）。

环境：macOS 26.7.1 (25G241)，darwin/amd64，Intel Core i5-1038NG7 @ 2.00GHz，8 逻辑核，16 GiB RAM，Go 1.27.4；SenseVoice INT8（model_sha256 `c71f0ce00bec95b07744e116345e33d8cbbe08cef896382cf907bf4b51a2cd51`）+ Silero VAD v4，CPU 后端，1 native thread。固定英文素材 7152 ms，5 s 矩阵另取素材前 5 秒。分位数为最近秩。

| 指标 | 场景 | n | min | P50 | P95 | max | 门槛 | 判定 |
|---|---|---:|---:|---:|---:|---:|---|---|
| `rtf_decode`（5 s 段，1 thread） | A/B | 21 | 0.0910434156 | 0.0926223764 | 0.0996753634 | 0.113391861 | P95 < 0.8 | 达标 |
| `rtf_decode`（5 s 段，2 threads） | A/B | 21 | 0.0497665358 | 0.0504373336 | 0.0543832206 | 0.0556400316 | — | 参考 |
| `rtf_decode`（5 s 段，4 threads） | A/B | 21 | 0.0296287552 | 0.0324452792 | 0.0389314988 | 0.0394251636 | — | 参考 |
| `rtf_decode`（7152 ms 段，1 thread） | A/B | 20 | 0.0910826 | 0.0940911 | 0.0998070 | 0.100068 | — | 参考 |
| `cold_first_result` (ms) | 两者 | 20 | 2355.86 | 2450.62 | 2606.62 | 2669.18 | 参考 ≤ 5 s | 达标 |
| `warm_first_result` (ms) | 两者 | 20 | 663.84 | 677.72 | 748.31 | 776.11 | 无门槛 | 记录 |
| `finish_to_completed` (ms，Embedded 本地) | B | 20 | 501.81 | 512.69 | 526.19 | 533.92 | P95 ≤ 2 s | 达标 |
| `rtf_session`（30 s paced 会话） | B | 5 | 0.0516623083 | 0.0530302644 | 0.0554566412 | 0.0554566412 | 无门槛 | 记录 |
| `rtf_session`（60 s paced 会话） | B | 5 | 0.0509621799 | 0.0523949390 | 0.0546529938 | 0.0546529938 | 无门槛 | 记录 |
| ASR+VAD peak RSS | 两者 | 1 | 355,995,968 B（339.4 MiB） | 同 | 同 | 同 | ≤ 1.2 GiB | 达标 |
| ASR+VAD 空闲 RSS | 两者 | 7 | 345,468,928 B | 348,368,896 B | 349,810,688 B | 349,810,688 B | — | 记录 |
| 空闲 CPU（100% = 一个逻辑核） | 两者 | 7 | 3.73972% | 5.53896% | 6.38333% | 6.38333% | < 3% | **未达标**（口径见下） |
| 负载中 CPU | 两者 | 1 | 94.456% | 同 | 同 | 同 | 无门槛 | 记录 |
| `provider_copy_factor`（native 输入副本） | 两者 | 5 | — | 1.0 | — | — | 用于校准音频预算 | 已测得 |
| 30/60 s 会话 silent drop | B | 5+5 | 0 | 0 | 0 | 0 | 0 | 达标 |
| 60 s 会话 RSS 增长 | B | 1 | 末 89 s 内 +664 KB | — | — | 峰值 356,008 KB | 无持续增长 | 达标 |

传输开销（本机同负载交错对照，10 轮 × 10000 次往返，1280 B 往返有效载荷）：UDS P50 19608 ns/op、P95 37390 ns/op、进程树 CPU P50 0.38 s；stdio P50 17874 ns/op、P95 27946 ns/op、CPU P50 0.28 s。stdio 快约 8.8%、CPU 少约 26%。样本有限且系统负载未隔离，仅作参考。

### 空闲 CPU 门槛的口径修正（待裁决）

7 次空闲窗口全部 ≥ 3.74%（P50 5.53896%），按数字判定未达标。但采集器用 `ps -o rss=,time= -p <pid>` 采样进程自身，每个窗口 6 次、间隔 200 ms：`exec` 出的 `ps` 的 CPU 记在被测进程自己头上。实测这部分开销为 **1.147%–1.359%**（5 次标定，同款 6 次调用、200 ms 间隔，自身 CPU 12.2–14.1 ms / wall 约 1.05 s）。扣除后真实空闲 CPU 约 **4.3%（P50）/ 5.1%（P95）**，仍超标，但差距小于原始数字。此外 `ps` 的 CPU 时间列精度为 0.01 s，而空闲窗口仅约 1.0 s，单窗口读数分辨率约 1 个百分点。

据此建议（变更门槛须写 ADR、经维护者确认，本节不单方面改门槛）：

1. 空闲 CPU 采集窗口改为 ≥ 30 s 的长窗口，并改用不把子进程开销计入被测进程的采集方式（`/usr/bin/time -l`、`getrusage`）。
2. 门槛口径显式区分 "ASR+VAD 进程" 与 "承载采集器的测试进程"；当前模型与采集器同进程，测到的 CPU 含 Go 运行时与采集器本身，产品形态下 Worker 是独立进程。
3. 保留 3% 目标，但把判定与口径绑定：在拿到口径修正后的长窗口数据前，该指标记为 "未达标（口径待修正）"。
4. 若修正口径后仍在 3%–5% 区间，按本节既有条款处理；本任务的 5 s 矩阵已给出 2/4 线程收益（0.0997 → 0.0544 → 0.0389）作为选项依据。

### 本次仍为数据不足的测量项

`first_final_latency`（仓库内无采集器）、满载背压路径、动态超时触发率、自适应状态切换次数与停留时长、模型生命周期（load/warmup 拆分、singleflight、idle unload 后 RSS 回落）、10 分钟重复会话后的 RSS、中英混合与 CER/WER、LLM 与 TTS 延迟、温度与降频、主观交互卡顿。以上均未在本次基线中采集，门槛判定维持 "数据不足"，不得按本节数值外推。

`provider_copy_factor` 的 2 秒素材未得到可归因的独立计数（131072 B 分配档与无关 ONNX 分配共用），native 副本的分配点与释放点未定位；G00B-2I 本身仍为 BLOCKED。
