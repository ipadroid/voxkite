# 浏览器测试页（/demo/）

测试页由 `serve --web-demo` 在 loopback 上与 API 同源提供，静态资产嵌入
二进制（`assets.go` 的名单与测试覆盖）。页面有七个区域：连接检查与令牌、
麦克风转写、WAV 转写、TTS、Rewrite、Embedding、独立的 LLM 生成；每块都
直接显示后端的 HTTP 状态、错误码与如何启用缺失能力的提示。模型框都是
下拉：点“刷新模型列表”经仅 `--web-demo` 的同源 inference 接口
（`GET /v1/demo/models`）按 ASR/TTS/Embedding/生成 LLM 列出本机已安装且
可用的模型（不下载、不显示本机路径），默认选配置模型。无外部框架、无 CDN、无
内联脚本；安全头含 CSP（`default-src 'none'`，脚本/样式仅同源，音频
允许页面自己生成的 blob 地址）与 `nosniff`/`no-store`。

启动（以仓库根目录为当前目录，模型与凭据准备见
[用户手册](../../docs/USER-GUIDE.md)）：

```sh
WORK=/tmp/voxkite-demo
mkdir -p "$WORK/bin" "$WORK/models"
GOPROXY=off go -C voxkite build -p 2 -tags native -o "$WORK/bin/" ./cmd/voxkite ./cmd/voxkite-worker
cat > "$WORK/demo.yaml" <<'EOF'
server:
  allowed_origins:
    - "http://127.0.0.1:18080"
tts:
  enabled: true
EOF
"$WORK/bin/voxkite" models pull sensevoice-int8 --catalog "$PWD/voxkite/models/catalog.json" --model-cache "$WORK/models"
"$WORK/bin/voxkite" models pull silero-vad --catalog "$PWD/voxkite/models/catalog.json" --model-cache "$WORK/models"
"$WORK/bin/voxkite" serve --config "$WORK/demo.yaml" \
  --host 127.0.0.1 --port 18080 --runtime embedded \
  --asr-provider sherpa --vad-provider silero \
  --catalog "$PWD/voxkite/models/catalog.json" --model-cache "$WORK/models" \
  --token-file "$WORK/credentials.json" --web-demo
```

打开 `http://127.0.0.1:18080/demo/`，把
`$WORK/credentials.json` 里 `inference` 的值粘到令牌框（只留在页面
内存，填入后输入框清空；刷新需重填）。Origin 必须与浏览器地址逐字一致；
页面的连接检查先看 `/healthz` 与 `/readyz`。TTS 还需
`models pull kokoro-int8-multi-lang-v1_1`；Rewrite 还需
`text.cleanup.enabled: true` 与已安装的 LLM 模型；Embedding 还需
`embedding.enabled: true` 与已安装的 embedding 模型。

TLS 与服务本身一致（`--tls-cert/--tls-key`）：启用时把
`allowed_origins` 改成对应的 `https://` 地址并打开该地址。

## mock 快速冒烟（合成输出，不是识别）

```sh
cat > "$WORK/demo.yaml" <<'EOF'
server:
  allowed_origins:
    - "http://127.0.0.1:18080"
EOF
"$WORK/bin/voxkite" serve --config "$WORK/demo.yaml" \
  --host 127.0.0.1 --port 18080 --runtime embedded \
  --asr-provider mock --vad-provider mock \
  --catalog "$PWD/voxkite/models/catalog.json" --model-cache "$WORK/models" \
  --token-file "$WORK/credentials.json" --web-demo
```

刷新模型列表后 ASR 下拉里只有 `mock-asr`。此冒烟在仓库外临时目录完成，之后删除该
目录；它验证鉴权、同源、WebSocket 与页面流程，不验证识别或麦克风权限。
无物理麦克风的浏览器测试可用测试 harness 覆盖
`navigator.mediaDevices.getUserMedia`，返回由 `AudioContext` 振荡器
生成的真实 `MediaStream`；页面仍使用自己的真实 AudioContext 与
AudioWorklet。

## 本地测试

```sh
node --test voxkite/examples/web/*.test.*
GOPROXY=off go -C voxkite test -race ./examples/web
python3 voxkite/examples/web/browser_smoke.py --run   # 可选：Chrome 合成音频冒烟
```
