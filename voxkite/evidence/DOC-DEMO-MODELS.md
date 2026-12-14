# DOC-DEMO-MODELS — /demo/ 模型下拉与独立 LLM 区

状态：DONE（macOS Embedded 本地完整交付；Worker 路径回归通过，TTS 为既有限制）。
基线：分支 `t3/macos-docs-web-demo` 在 `5b10c01`（DOC-DEMO）之上 cherry-pick
主控 `bd45aed`，得到 `d1e2d5b`，在此之上开发；不重复提交 DOC-DEMO 工作。
只本地 commit，不 push、不建 PR。

## 改动

- 窄接口（仅 `serve --web-demo`，同源 + inference 鉴权，只读/受限）：
  - `GET /v1/demo/models`：按 ASR/TTS/Embedding/生成 LLM 分组返回实际安装
    且当前服务可用的模型（catalog + store 安装标记 + 与运行时解析器相同的
    准入条件；mock 提供方时返回 `mock-asr`/`mock-tts`）。默认项取有效配置
    （`asr.model`、`tts.model`、`embedding.model`、`text.cleanup.model`，
    LLM 无配置默认时优先 `qwen3-0.6b-q4-k-m`）。不返回本机路径、不下载。
    未加 `--web-demo` 时两条路由都不存在（404）。
  - `POST /v1/demo/llm/generate`：`{model, prompt}`，未知字段拒绝；输出
    `{model, text}`。错误只回固定码/文案（脱敏），不回底层错误文本。
- 独立 LLM 生成（`providers/llamacpp/demo.go`）：直接向托管 llama-server
  发单个 user 轮次，不走 Rewrite 提示/管线。按 id 从 catalog+store 解析并
  校验（digest）后加载；请求串行化（一次只跑一个重推理）；切换时先解析
  成功再关闭旧服务（失败切换不关当前服务），同模型复用进程，服务关闭时
  清退。输入限 4096 runes/16KiB、输出限 512 tokens、单次 120s（含启动）、
  响应 1MiB 上限。公共 Chat API 不变，原 Rewrite 行为不变。
- Embedding 真切换：`providers/embedding` 的 managed provider 与 binder
  改为按 `spec.ID` 分发到三个 pinned 描述（Qwen3 Q8/Q4、EmbeddingGemma，
  各自文件/模式/维度/向量身份），catalog 条目必须逐项匹配 pinned 值；
  `runtime/embedded` 解析器新增 `LocalEmbeddingIDs`，Embedded 与 Worker 服务
  在 `embedding.enabled` 时放行这三个 id（配置模型仍是默认）。未知/不匹配
  的 id 被拒绝，不再静默映射到默认 Q8。
- ASR/TTS：本就按请求模型 id 经 catalog 解析加载；下拉准入与之对齐
  （Parakeet 需 `local_parakeet`/allow_unverified 且当前配置 `itn:false`，
  因为其 provider 不支持 ITN）。TTS 只列提供方实际支持的模型并带声线
  （Kokoro 103 个，默认 `af_maple`）；Worker 无 TTS 提供方时不列。
- 页面（`examples/web/`）：全部自由文本模型框（麦克风、WAV、TTS、Embedding）
  与声线改为下拉，新增第 7 区 LLM（下拉+prompt+回答）。填令牌后点
  “刷新模型列表”加载（令牌仅内存）；每次请求显示实际模型与耗时；
  文本一律 `textContent`；CSP 不变。
- 文档：`README.md`、`voxkite/docs/USER-GUIDE.md`、`voxkite/examples/web/README.md`
  同步下拉与 LLM 区的用法和限制。

## 本机真实验证（Darwin x86_64，go1.27.4，Chrome 158）

独立临时 store（仓库外）与独立端口 18092（Embedded）/18093（Worker），
未使用或停掉主控在 18080 的服务（验证前后其 `/healthz` 均 200）。

legacy 缓存纳入：本机缓存有旧布局（SenseVoice/Silero/Kokoro 目录、
`llm/` 下三个 GGUF 等）。把每个模型整理成只含 catalog 清单文件的来源
目录（单文件 GGUF 用硬链接暂存），再用已有 `models import` 逐个导入并
校验，11 个条目全部 `installed: true`（含未验证的 Parakeet、三个
embedding、Qwen3.5；import 按 catalog 的 size/SHA-256 校验，不是任意文件）。
配置为 `allow_unverified: true, local_parakeet: true, asr.itn: false`，
高效能能力全开（TTS/Rewrite/Embedding）。

### API 冒烟（实测摘录）

- `GET /v1/demo/models`：无令牌/错令牌 401；inference 200：
  ASR=[sensevoice-int8(默认), parakeet-tdt-0.6b-v3-int8]，
  TTS=[kokoro-int8-multi-lang-v1_1(默认, 103 声线)]，
  Embedding=[qwen3-embedding-0.6b-q8_0(默认), qwen3-embedding-0.6b-q4_k_m,
  embeddinggemma-300m-q8_0]，
  LLM=[qwen3-0.6b-q4-k-m, qwen2.5-0.5b-instruct-q4-k-m, qwen3-0.6b-q8_0,
  qwen3.5-0.8b-q4-k-m(默认, 即配置的 cleanup 模型)]。
- 同一英文 WAV（SenseVoice 自带 `en.wav`）：
  sensevoice → `the tribal chieftain called for the boy and presented him
  with fifty pieces of code` (4.12s，首载)；
  parakeet → `The tribal chieftain called for the boy and presented him
  with fifty pieces of gold.` (8.06s，首载)。两个模型真实输出不同。
- Embedding 三模型各一条输入均 200 且返回 id 与请求一致：
  Q8 1024 维 `vxs1:32340327…`、Q4 1024 维 `vxs1:5d5a528b…`、
  Gemma 768 维 `vxs1:ba6f7076…`（空间互不相同）。
- TTS（Kokoro/`af_maple`）：200，129116 字节，24kHz 单声道 WAV。
- Rewrite：`今天 天气 很 好 → 今天天气很好`，warnings 空（原行为复验通过）。
- LLM 同一问题「请用一句话介绍自己是哪个模型。」：
  qwen3-0.6b-q4-k-m → `我是Llama-3，一个基于Transformer架构的大型语言模型。`
  (8.46s 首载；小模型身份自述不可靠，如实记录)；
  qwen3.5-0.8b-q4-k-m → `我是 Qwen3.5，由阿里巴巴集团旗下的通义实验室
  自主研发的超大规模语言模型。` (5.07s)；
  qwen3-0.6b-q8_0 → `我是Llama-3，是一个基于Transformer架构的大型语言模型。` (7.08s)。
- 错误路径：LLM 未知模型 404 `MODEL_NOT_FOUND`；5000 字 prompt 400；
  Embedding 未知模型 404。错误体不含本机路径。
- 切换清退（重启新二进制后复验）：生成 Q4 后进程 1 个；请求未知模型
  404 后该进程仍在（失败切换不关闭当前服务）；再生成 Q4 复用 0.55s；
  切 Qwen3.5 后仅 Qwen3.5 的生成进程在跑，不积累。
- 关闭：向 Embedded 与 Worker 服务发 SIGTERM 后进程退出、端口关闭，
  本临时 store 的 llama-server/worker 进程计数为 0。

### 浏览器（Playwright + 本机 Chrome，390px 视口）

- 下拉真实填充：ASR 2、TTS 1（声线 103，默认 `af_maple`）、
  Embedding 3（默认 Q8）、LLM 4（默认 Qwen3.5）；状态行含四组计数；
  无横向溢出，页面无 JS 错误，令牌不在页面文本中。
- WAV：Parakeet → `…with fifty people.`；切 SenseVoice 重跑同一文件 →
  `…with fifty pieces of code`，状态行标注实际模型与耗时。
- 麦克风（Chrome 假音频设备回放 `en.wav`）：选中 Parakeet 点开始/结束 →
  `Chieftain called for the boy and presented him with fifty pieces.`
  状态 `完成（模型 parakeet-tdt-0.6b-v3-int8，耗时 7.39 秒）`。
- LLM：Qwen3.5 与 Qwen3 Q4 用同一问题先后生成，回答与状态行模型一致。
- Embedding：Gemma 显示 768 维，随后 Q8 显示 1024 维。
- TTS 合成完成（129092 字节）音频可播；Rewrite 显示 `今天天气很好`。

### Worker 模式回归（独立端口 18093，双二进制）

- `/v1/demo/models`：ASR 2、Embedding 3、LLM 4；TTS 为空（Worker 既有
  无 TTS 提供方，与 DOC-DEMO 记录一致，如实不列）。
- WAV sensevoice 200，结果与 Embedded 一致；Embedding Gemma 200，
  768 维且向量空间与 Embedded 逐字一致；LLM（qwen2.5）经页面同款路由
  直答 200；Rewrite 200。关闭后清退干净。

### 自动化测试

```sh
node --test voxkite/examples/web/*.test.*
# tests 77, pass 77, fail 0（新增 demo 模型/LLM 封装、下拉填充与耗时、
# LLM 面板用例；原用例保留，状态断言同步新文案）

python3 voxkite/examples/web/browser_smoke.py --run
# PASS synthetic audio x2、模拟授权、授权超时、48k 回退

GOPROXY=off go -C voxkite test -race -count=1 \
  ./providers/embedding ./providers/llamacpp ./server/httpapi \
  ./runtime/embedded ./examples/web ./cmd/voxkite ./cmd/voxkite-worker
# 7 包 ok（新增 pinned 分发、DemoGenerator 切换/复用/校验、
# demo 路由鉴权/脱敏、demoModels 准入与 LLM 解析用例）

GOPROXY=off make check
# 退出 0，86 条 ok 无 FAIL。首轮全量并行跑时 TestManagedOwnerEntry/success
# 在负载下报一次 owner frame 超时（该测试未改动，单独复跑 1.39s PASS；
# 与 DOC-DEMO 记录的同类首轮并行尾行一致），无负载完整复跑退出 0。

git diff --check
# 退出 0
```

## 未测与边界

- 平台：仅本机 Darwin x86_64 实测；其它平台未测（代码路径共用 supervisor，
  但无本机证据）。
- Worker：TTS 既有未挂载（下拉为空）；其余能力本轮实测通过。Worker 的
  LLM 直答走父进程的 demo 生成器（监督进程随服务关闭清退），未走 worker IPC。
- Embedding 模型驻留：三种模型各自的 llama-server 会按既有模型管理
  生命周期驻留至闲置卸载（与 ASR 模型相同），不是本次引入的泄漏；
  LLM 生成区的单活切换不积累进程（已实测）。
- 物理麦克风本轮用 Chrome 假音频设备回放 WAV 文件验证实时链路与模型
  选择；真人麦克风沿用 G18-3/S11-03 证据（页面录音逻辑未改行为）。
- LLM 输出为原模型回答，含小模型身份自述错误，不做质量主张。
- 临时 store、凭据与脚本均在仓库外；未提交模型、音频或令牌。

## 主仓集成复验

在 macOS Intel 上复用原演示服务的模型库和凭据，重新构建 native CLI，
开启 `--web-demo`，配置 `asr.itn: false` 以便对比两款 ASR。
同源模型接口实际列出 ASR 2、TTS 1、Embedding 3、生成 LLM 4，
未带凭据返回 401。现有 `127.0.0.1:18080/demo/` 已更新。

- 用同一份 SenseVoice 自带的英文 WAV 请求两个模型。SenseVoice 返回
  “the tribal chieftain called for the boy and presented him with fifty pieces of code”
  （5.97 秒）；Parakeet 返回
  “The tribal chieftain called for the boy and presented him with fifty pieces of gold.”
  （9.81 秒）。这是同机冷启动的单次观测。
- 三种 Embedding 共用输入 “The kitchen lights are on.”，分别返回 768、
  1024、1024 维，三个向量空间均不同。首请求耗时 2.85、4.08、4.44 秒。
- 直答区用同一提示询问 2 + 3。Qwen3.5 Q4 返回 “5”（8.94 秒），
  Qwen3 Q4 返回 “2 + 3 = 5”（4.19 秒）。未知模型返回 404。
- 集成复核修正了两项下拉准入：启用 ITN 时隐藏 Parakeet，禁用 TTS 时
  清空 TTS 模型。生成入口限制完整请求体；忙时拒绝并发生成，旧进程
  清退失败时拒绝启动新模型。回归覆盖 ITN 准入、并发拒绝与切换失败。
- `node --test voxkite/examples/web/*.test.*` 退出 0，77 项通过。
- 主仓 `GOPROXY=off GOFLAGS=-p=1 make check` 首轮退出 2，
  `TestManagedOwnerGenerationReceiptAfterReadyFailure` 缺少 PID 标记。
  停止并行冒烟后的完整复跑退出 0，常规及 race 阶段的
  `cmd/voxkite-worker` 分别为 `ok 34.585s` 和 `ok 61.587s`。
  首轮失败原因未确认。
