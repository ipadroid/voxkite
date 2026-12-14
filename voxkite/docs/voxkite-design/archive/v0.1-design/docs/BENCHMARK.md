# Benchmark：Intel Mac 低资源门槛

目标机：MacBook Pro 2020 Intel i5 / 16GB / Iris Plus。核心指标不是模型大小，而是日常开发状态下的 CPU、延迟、RSS、温度/降频与 UI 主观响应。实际 CPU 型号、核心数、macOS 版本、环境负载以 G00 采集为准。以下全部是拟定验收目标，非实测。

## 试验矩阵

SenseVoice INT8 1/2/4 native threads、VAD 1、CPU-only；冷启动/预热、Raw/Fast、短句 2/5/10s、连续 30/60s、中英混合及静音。可选 Whisper Tiny 作为低资源对照（若有兼容模型）；LLM 0.5–0.8B Q4 1/2 threads 独立测试；TTS normal/slow 长句单独测试。每配置至少 20 次短句、5 次长句、3 次冷启动；顺序交错减少热影响；固定 fixture 和版本。测试两种负载：系统空闲、日常 IDE+浏览器（记录 baseline）；测试期间不跑其他 benchmark。

指标：load/warmup ms、peak/steady RSS MB（包括子进程）、CPU %（macOS 100%=一个逻辑核心，不是全机 100%）、RTF、首个 final latency、Finish-to-completed P50/P95、queue wait、error/drop count、idle CPU、10min 重复会话后的 RSS、内存压力/Swap 变化、主观卡顿记录。CER 中文按字、WER 英文按词，固定标点/大小写正规化，仅作为模型对比；中英混合单独报告。LLM 单独记录生成时延、关键事实改坏率。

## 初始门槛（需要基线确认）

| 指标 | Eco 目标 |
|---|---|
| 5 秒语音 warm RTF | P95 < 0.8 |
| 5 秒语音松手后完成 | P95 ≤ 2s（含 queue/flush，不含 LLM） |
| 空闲 CPU | ASR+VAD 进程合计平均 < 3% 单逻辑核口径（无录音） |
| ASR+VAD peak RSS | ≤ 1.2 GiB 作为初始预算，测不达标则评审 |
| 连续会话 | 0 silent drop；无持续增长、无崩溃；满载明确背压 |
| 交互体验 | IDE/浏览器无明显持续卡顿；记录实测，非自动保证 |
| LLM 可选 | 额外延迟 P95 ≤ 3s 初值；超时回退且不影响 ASR |

不可为了通过指标静默减少语音、假报数据或省略真实冷启动。若 Eco 1 thread RTF 不达标，测试 2 threads、调整切片或换更轻模型；如果资源压力增加则默认关闭 preview/LLM；若仍失败，发布说明标明不满足 Intel Mac 目标并回退到 file/手动录音。基准阈值变更写 ADR，经维护者确认。

输出 `evidence/G00.md` 与 `benchmarks/results/<platform>-<commit>.json` / CSV。字段：run_id, platform, cpu, ram, os, go_version, model_id, model_sha256, threads, audio_ms, warm, load_ms, queue_ms, decode_ms, rtf, finish_ms, peak_rss_bytes, cpu_pct, errors, notes。可用 `/usr/bin/time -l`、Activity Monitor、ps 或 OS sampler；精确采样实现由 G07 验证，不假设所有平台 RSS/CPU 口径相同。
