# DOC-DEMO — macOS 用户文档与 /demo/ 功能测试页

状态：DONE（文档 + Web 示例；native 能力沿用既有 evidence，本轮又在
本机真实复跑了一遍服务级 smoke，见下）。分支见提交信息；只提交不推送。

## 改动范围（任务限定路径）

- `README.md`：面向首次使用者的简体中文首页（先决条件、真实识别的
  照抄主线、mock 快速验证、功能与限制摘要、仓库命令）。
- `voxkite/docs/USER-GUIDE.md`（新增）：安装 → 模型 → 启动 → 验证 →
  排障；含 Embedded 与 Worker 双二进制示例、模型缓存/catalog/凭据
  路径、health、WAV 转写、实时麦克风、TTS、独立 Rewrite、Embedding
  的前提与调用示例、OpenAI-compatible 的批量/流式边界、错误码排障表。
- `voxkite/examples/web/`：在现有 `serve --web-demo` 的 `/demo/` 上扩展
  六区测试页（连接与令牌、麦克风、WAV、TTS、Rewrite、Embedding），
  新增 `panels.mjs`（同源 API 封装与错误提示映射）、CSP 头
  （`assets.go`）、响应式样式；保留原麦克风录音工作流（`recording.mjs`、
  `microphone.mjs`、实时会话模块未改行为，仅状态文案中文化）。
- `voxkite/examples/web/README.md`：同步新页面操作与 mock 冒烟。

令牌只驻留在页面 JS 闭包内存：从密码框读入后立即清空输入框，不写
local/session storage、cookie 或 URL（Node 测试断言源码无
`localStorage|sessionStorage|document.cookie`）。结果一律用
`textContent` 渲染，无 innerHTML 注入面；无外部框架/CDN/内联脚本。

## 实际执行（本机 Darwin x86_64，go1.27.4，Chrome 158）

### 回归（实现前）

```sh
node --test voxkite/examples/web/*.test.*
# 基线：tests 60, pass 60, fail 0
```

### TDD 红灯

先新增 `panels.test.mjs` 并运行，红灯为 `ERR_MODULE_NOT_FOUND`
（`panels.mjs` 尚不存在），再实现。

### 自动化测试（实现后）

```sh
node --test voxkite/examples/web/*.test.*
# tests 74, pass 74, fail 0（原 60 项保留并更新中文状态断言；新增 14 项：
# 表单字段顺序、Bearer、401/422/503/404 提示映射、TTS 对象 URL 只释放一次、
# Embedding 分行/维度省略/摘要、health 无鉴权探测、无参 fetchHealth、
# 面板经 createDemo 复用内存令牌并在替换/pagehide 时释放 TTS 音频）

GOPROXY=off go -C voxkite test -race ./examples/web
# ok github.com/ipadroid/voxkite/examples/web（断言 panels.mjs 已嵌入可达、
# CSP 无 unsafe-inline/eval、/demo/ 含六区且不含内联 handler/存储）

GOPROXY=off make check
# 退出 0（两轮：首轮在与 native smoke 并行时出现一次 cgo0-check 阶段的
# FAIL 尾行；无并发负载的完整复跑退出 0，86 个包 ok、无 FAIL 行、无
# gofmt/vet 报错。此处以复跑结果为准，首轮尾行未单独留存日志）

git diff --check
# 退出 0，无输出

python3 voxkite/examples/web/browser_smoke.py --run   # 仓库自带 Chrome 合成音频冒烟
# PASS synthetic audio 44100/48000、模拟授权、授权超时（15002ms）、48k 回退与释放
```

### 本地服务 smoke（复现命令在各小节，输入/输出为实测摘录）

构建（两次，第二次在 CSP/页面修复后）：

```sh
GOPROXY=off go -C voxkite build -p 2 -tags native -o /tmp/docdemo-bin/ ./cmd/voxkite ./cmd/voxkite-worker
```

1. mock Embedded（仓库外临时目录，`--asr-provider mock --vad-provider mock`，
   demo.yaml 只放行该端口 origin，`--web-demo`）：

   - `GET /healthz`、`GET /readyz` 均 HTTP 200（空响应体）。
   - `GET /demo/` 200，响应头含
     `Content-Security-Policy: default-src 'none'; script-src 'self'; … connect-src 'self' ws://127.0.0.1:<port> wss://…`
     与 `X-Content-Type-Options: nosniff`、`Cache-Control: no-store`；
     `GET /demo` 为 308 → `demo/`；`GET /demo/panels.mjs` 200
     `text/javascript`。
   - 无令牌转写 → 401 `UNAUTHENTICATED`。
   - mock WAV（字段全在 file 之前，`response_format=voxkite_verbose`）
     → 200，`raw_text=seg-1-7ea7271e`（合成文本，非识别）。
   - TTS 未启用 → 422 `UNSUPPORTED`；Rewrite 未启用 → 503 `UNAVAILABLE`；
     Embedding 未挂载 → 404 `MODEL_NOT_FOUND`。三者正是页面提示文案的来源。
   - `GET /v1/models`（inference）→ 200，catalog 共 11 个条目。

2. native Embedded（临时 store 内 `models pull`，均退出 0；
   `models verify sensevoice-int8` → `verified: true`；
   `doctor` 显示 sensevoice/silero `installed=true available=true`，
   `problems=[]`）：

   - zh 样本 REST verbose → 200，
     `raw_text=selected_text=「开饭时间早上9点至下午5点。」`，
     `warnings=[]`（约 2.9s，含冷加载）。
   - en 样本缺省字段 → 200 `{"text":"The tribal chieftain called for the boy and presented him with 50 pieces of code."}`。
   - Kokoro 未拉取时 TTS → 404 `MODEL_NOT_FOUND`；拉取
     `kokoro-int8-multi-lang-v1_1`（退出 0）后同一配置
     `tts.enabled: true` 再测 → 200 `audio/wav`，129604 字节，
     24 kHz/单声道 WAV（python wave 解析 channels=1, rate=24000）。
   - CLI 等价路径同步复跑：`transcribe --format json` 退出 0 且文本与
     REST 一致；`speak` 不带配置（默认 `tts.enabled=false`）→ 退出 3
     `UNSUPPORTED`，带 `--config demo.yaml` → 退出 0 生成 129090 字节
     24 kHz WAV（手册已按此实测修正示例）。

3. native Rewrite + Embedding（Embedded；ASR/ASR 用 mock 仅为省时，
   两能力走本机已安装的真实模型：managed `qwen3.5-0.8b-q4-k-m`、
   `qwen3-embedding-0.6b-q8_0`，配置 `text.cleanup.enabled: true`、
   `embedding.enabled: true`）：

   - Rewrite → 200，`「今天 天气 很 好」→「今天天气很好」`，warnings 空。
   - Embedding（2 条输入）→ 200，1024 维，
     `vector_space_id=vxs1:32340327ccb4cb1922455fb0256ad66a595276ad279346e0d9c8401005ec404e`，
     usage prompt/total=11；首向量前三值
     `[-0.042898685, -0.026130686, -0.008552552]`。
   - 远程 CLI：`VOXKITE_TOKEN=… voxkite embed --endpoint … --json`
     退出 0，维度/空间与 REST 一致（手册示例已补该环境变量）。
   - OpenAI 兼容：`/openai/v1/embeddings`（base64）→ 200，响应头含
     `X-Voxkite-Vector-Space-Id`/`X-Voxkite-Model-Version`；
     `/openai/v1/audio/transcriptions` 传 `stream=true` → 400
     `unsupported_parameter` 并提示 `use stream=false`；
     `stream=false` + mock → 200 合成文本；`/openai/v1/models` 在该
     mock 配置下返回空列表（与手册“只列可调用模型”一致）。

4. Worker 路径（双二进制，临时 store）：

   - WAV zh → 200，文本与 Embedded 一致（`warnings=[]`）。
   - TTS → 404 `MODEL_NOT_FOUND`（该路径未挂载 TTS 模型）。手册已据此
     标注：TTS 与浏览器流程以 Embedded 为准。关停时日志出现过一次
     `worker: cannot kill/close` 的 WARN，但进程退出码 0 且事后
     `pgrep voxkite-worker` 无残留；仅观测，未定位，不影响上述结论。

5. 浏览器页面级 smoke（Playwright + 本机 Chrome，指向 mock 服务；
   临时脚本在仓库外，运行后删除）：

   - 页面标题与六区渲染正常；自动连接检查显示「连接正常」。
   - 填令牌后 WAV 上传 `zh.wav`（178988 字节，mock-asr）→ 页面显示
     `seg-1-7ea7271e`（与 curl 冒烟逐字一致）、warnings「无」；
     令牌输入框已清空，页面可见文本与 local/session storage 均无令牌
     （脚本断言 token ∉ body text，storage keys=0/0）。
   - TTS/Rewrite/Embedding 三区在未启用配置下分别显示
     422/503/404 的后端码与手册级启用提示（`tts.enabled`、
     `text.cleanup.enabled`、`embedding.enabled`）。
   - 本轮发现并修复一个真 bug：页面自动健康检查调用无参
     `fetchHealth()` 时解构抛错被吞成「无法连接」。已给
     `fetchHealth({…} = {})` 默认值并补无参回归测试。

## 尚未验证 / 局限

- 真实麦克风浏览器端到端本轮未复跑（无新的真人录音）；沿用
  G18-3（Chrome 真麦克风 + native）与 S11-03（Safari 权限与采集）
  证据，页面麦克风逻辑未改行为，仅文案与外围面板扩展。
- 本轮浏览器 smoke 用 mock 服务验证页面接线；native 各能力的
  HTTP/CLI 响应由上面的 curl/CLI 实测覆盖。页面在 native 服务下
  的六区逐项点击留待主控真实模型验收。
- Worker 路径浏览器流程、Worker TTS 未挂载原因未定位（见上）。
- CSP 为严格口径（`script-src 'self'`，无 unsafe-inline/eval）：
  实测页面自身脚本/样式/worklet/fetch/WS 均正常，Playwright 的
  locator 断言与函数形式 `evaluate` 正常；但 `waitForFunction` 的
  字符串表达式轮询会在页面上下文走 `eval` 而被 CSP 拒绝。
  自动化请用 locator 断言或函数形式 evaluate。
- 文档中的模型拉取命令、手册中的典型结果为单机单次实测，不构成
  识别/TTS 质量指标；未做跨平台与正式语料评估（任务边界外）。

## 收尾

- `GOPROXY=off make check` 完整复跑退出 0：`grep -c "^ok"` 为 86，
  无 `FAIL` 行（细节见“自动化测试”小节的首轮并行尾行说明）。
- 未提交任何模型文件、音频、令牌或缓存；smoke 临时目录均在仓库外，
  结束时删除（含凭据文件）。提交前需复核
  `git status --short` 只含任务允许的路径。
- 分支：本工作区当前分支（以提交时 `git branch --show-current` 为准，
  派发分支为隔离 worktree 分支）；commit SHA 不在本文自引用，由
  交付报告与主控验收记录引用。

## 主仓 macOS 验收

主仓接入 OpenCode Muse Ember 1.1 Free xhigh 的提交后，用现有缓存重新
构建 native CLI，启动带 `--web-demo` 的 Embedded 服务。模型使用
SenseVoice、Silero、Kokoro、Qwen3.5 Q4 和 Qwen3 Embedding Q8。
按用户手册启动并用测试页逐个操作，在 390 px 宽的 Chrome 页面中
确认没有横向溢出。页面测试使用 Playwright，麦克风由 Chrome 的 WAV
测试设备提供，录音经过真实 AudioWorklet 和 WebSocket，再由本地模型识别。

- 连接检查显示就绪。错误令牌触发 HTTP 401，页面显示 `UNAUTHENTICATED`。
- 上传模型随附的中文 WAV，输出「开饭时间早上9点至下午5点。」，
  操作至结果显示为 3.93 秒。相同音频走录音链路也得到该文本。
- TTS 预填「你好，这是本地合成测试。」。得到 129294 字节 WAV，
  浏览器播放时长 2.69 秒，操作至可播放为 11.99 秒。
- 改写「今天 天气 很 好」为「今天天气很好」，无警告，3.90 秒。
- 两行示例各得到 1024 维向量，页面和完整 JSON 的维度一致，3.90 秒。
  向量空间为
  `vxs1:32340327ccb4cb1922455fb0256ad66a595276ad279346e0d9c8401005ec404e`。

首次验收时，Kokoro 拒绝了预填的中英混合句，换成已实测的纯中文文本。
改写默认 3 秒的冷启动请求未产出目标改写，预热后重试成功。手册示例
将这项配置设为 `text.cleanup.timeout: 15s`，使用该配置重启后上述各区通过。
当前冷启动耗时为单次本机观测。物理麦克风与 Safari 的实录覆盖沿用
S11-03；本轮整页真实模型验收使用 Chrome 和 Embedded。

`node --test voxkite/examples/web/*.test.*` 退出 0，74 项通过。
`GOPROXY=off GOFLAGS=-p=1 make check` 退出 0，两个测试阶段合计 86 条
`ok`。测试页与本机测试输入保留供交互试用，凭据文件权限为 0600。
