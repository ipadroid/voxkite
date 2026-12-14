# G25-NATIVE — Zipformer 真流式验收

macOS Intel，Go 1.27.4。使用 Sherpa 发布资产 157661357
`sherpa-onnx-streaming-zipformer-small-bilingual-zh-en-2023-02-16.tar.bz2`，
官方 API 报告 458187351 字节，未提供 digest。本机 SHA-256 为
`2b7c63322b32e5e0f2526043a1103366119ca58dd615cd7105a37c01db9553d7`。
从发布归档选用顶层 FP32 三个 ONNX 和 tokens，各文件的大小与 SHA-256
已锁入 catalog。此条目继续使用显式 opt-in，商用及再分发没有结论。

## 验收

- `VOXKITE_ZIPFORMER_MODEL_DIR=<四文件目录> GOPROXY=off go -C voxkite test -p 1 -tags native -run '^TestOnlineNativeModelSmoke$' -count=1 -v ./providers/sherpa` 退出 0，`PASS`，`ok …/providers/sherpa 3.808s`。
- 使用现有 SenseVoice 的 zh.wav、en.wav，各拼接 4 秒静音，构成 16 kHz 单声道 PCM16 浏览器测试输入。Embedded 开启 `--web-demo`、对应同源白名单及 `models.allow_unverified: true` 后执行：
  `python3 voxkite/examples/web/zipformer_smoke.py --url http://127.0.0.1:18086 --credentials <服务凭据> --wav <双语 WAV> --segments 2`，退出 0。Chrome 测试麦克风将这份 WAV 送入真实 AudioWorklet 与 WebSocket。
- 服务回报 `true_streaming`。第一条非空 partial 在 session.created 后 **0.776 秒**出现，文本为「早上」。在浏览器点击结束前已收到两个端点 final：「早上九点至下午五点」及「高 FOR THE BOY AND PRESENTED HIM THE FIFTY PIECES OF COOL」。完成文本保留两个片段。这是链路验收，样本中存在明显识别错误，没有评估识别质量。
- WebSocket 负测中，Zipformer 请求 offline 返回 `UNSUPPORTED`，未知模式返回 `INVALID_ARGUMENT`，真流式会话的取消收到 `session.canceled`。
- `node --test voxkite/examples/web/*.test.*` 退出 0，79 项通过。页面选择 Zipformer 时显式请求真流式和 preview，并检查服务的协商结果；WAV 下拉排除此在线模型。
- 真实测试覆盖 Chrome 的测试麦克风输入。物理麦克风与其他平台未复验。Worker stdio 的会话创建仍未传递真流式选择，故 Worker 不宣告该能力。
- 同一发布归档直接走 `models import <归档路径> --model zipformer-streaming-zh-en` 安装到空目录，
  退出 0。之后 `models verify` 退出 0，报告 `verified=yes`。
- 最终根目录 `GOPROXY=off GOFLAGS=-p=1 make check` 退出 0。
