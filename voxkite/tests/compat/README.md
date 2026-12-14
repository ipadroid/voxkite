# OpenAI SDK 本机验收

Python、Node.js 和 Go 客户端都使用 `http://127.0.0.1:18080/openai/v1` 和 Serve 的
inference token。测试覆盖查找已安装的 SenseVoice、真实 WAV 转写、Embedded Kokoro
WAV 合成及标准错误。Python 还覆盖 PCM 输出和转写的纯文本响应，并检查转写明确接受 `stream=false`、拒绝 `stream=true`。

在 macOS 上构建 native `voxkite` 和 `voxkite-worker`，将 SenseVoice、Silero VAD 和
Kokoro 导入同一模型目录，配置 `tts.enabled: true`。参照 [Kokoro 导入及启动](../../evidence/S13-04.md)
和 [SenseVoice 转写](../../evidence/S13-01.md)。使用实际 Serve 的 token 文件路径。

在仓库根目录准备合成 WAV 和测试依赖，`TOKEN_FILE` 指向权限为 0600 的 token JSON。
安装测试客户端可能访问包仓库，运行脚本只访问本机 Serve。

```sh
work=$(mktemp -d)
say -v Tingting -o "$work/fixture.aiff" '今天天气很好'
ffmpeg -v error -i "$work/fixture.aiff" -af apad=pad_dur=0.35 \
  -ar 16000 -ac 1 -c:a pcm_s16le "$work/fixture.wav"

python3 -m venv "$work/python"
"$work/python/bin/pip" install -r voxkite/tests/compat/requirements.txt
mkdir "$work/node"
cp voxkite/tests/compat/node/{package.json,package-lock.json,audio.mjs} "$work/node/"
(cd "$work/node" && npm ci --ignore-scripts --no-audit --no-fund)
go -C voxkite/tests/compat/go build -o "$work/go-smoke" .
```

对正在运行的 Embedded Serve 执行以下命令。

```sh
base=http://127.0.0.1:18080
"$work/python/bin/python" -B voxkite/tests/compat/openai_transcription.py \
  --url "$base" --token-file "$TOKEN_FILE" --wav "$work/fixture.wav"
"$work/python/bin/python" -B voxkite/tests/compat/openai_speech.py \
  --url "$base" --token-file "$TOKEN_FILE"
node "$work/node/audio.mjs" "$base" "$TOKEN_FILE" "$work/fixture.wav" embedded
"$work/go-smoke" "$base" "$TOKEN_FILE" "$work/fixture.wav" embedded
```

切换 Serve 到 Worker 模式后，原样复跑 Python 转写；Python 合成增加 `--worker`，
Node.js 和 Go 最后一个参数改为 `worker`。三个客户端均断言 Worker 合成请求收到 422，
同时完成模型查询和真实转写。Embedded 合成需显式指定 `response_format=wav` 或 `pcm`。

## Embedding

按 [E08-01](../../evidence/E08-01.md) 启动已导入 Qwen Q8 的 Embedded Serve，并在本机 shell 中设置
`VOXKITE_URL` 为服务根地址（例如 `http://127.0.0.1:18080`），`VOXKITE_TOKEN` 为 inference token。
沿用以上固定版 Python 和 Node 依赖，运行以下脚本。

```sh
"$work/python/bin/python" -B voxkite/tests/compat/openai_embeddings.py
cp voxkite/tests/compat/node/embeddings.mjs "$work/node/"
node "$work/node/embeddings.mjs"
```

两端校验真实 token usage、三条 1024 维向量、float 与 base64 等价及 256 维请求的 422 错误。
Python SDK 默认请求 base64 并自动解码，Node 脚本显式读取 little-endian float32。
