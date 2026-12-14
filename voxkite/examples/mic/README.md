# Intel macOS：G11-1 真机验收指南

此指南用于分别收集 U1 文件转写和 U2 麦克风证据；指南本身不证明 G11-1 或 P1 已验收。以下在仓库根目录运行，使用 Intel macOS、Go、CGO 和仓库锁定的 native 依赖。先准备好模型，再断网验收；不执行下载。缺少设备、模型或授权时标记未测及解除条件。

## 构建与设备

```sh
umask 077
VOXKITE_ACCEPTANCE_DIR=$(mktemp -d "${TMPDIR:-/tmp}/voxkite-mic.XXXXXXXX") || exit 1
VOXKITE_CLI="$VOXKITE_ACCEPTANCE_DIR/voxkite-native"
(cd voxkite && CGO_ENABLED=1 go build -tags native -o "$VOXKITE_CLI" ./cmd/voxkite)
"$VOXKITE_CLI" listen --help
"$VOXKITE_CLI" listen --list-devices --format=json
```

枚举返回 JSON 数组，设备对象字段为 `ID`、`Name`、`IsDefault`。在本机确认实际物理输入设备，将其 **完整 ID** 设置为 `DEVICE_ID`；不要提交枚举结果、设备名或 ID。设备 ID 可能随环境变化，重新枚举确认。列设备不等于成功打开或获授权。

```sh
export DEVICE_ID='在本机填入枚举出的物理设备 ID'
export CATALOG="$PWD/voxkite/models/catalog.json"
export CACHE="$HOME/Library/Caches/voxkite/acceptance-model-store"
```

## 离线模型准备

使用已有且来源和校验结果可追溯的本地 `sensevoice-int8` 2024-07-17 和 `silero-vad` v4，参照 `voxkite/evidence/G00A-2.md`、`voxkite/models/catalog.json`。早期缓存目录 `~/Library/Caches/voxkite/models/sensevoice-int8-2024-07-17` 和 `silero-vad` 是来源目录，并非当前模型 store 的安装目录。导入要求目录文件**恰好**符合 catalog 的清单、大小和 SHA-256：旧 SenseVoice 目录可能多出未列入 catalog 的 WAV，应在仓库外准备仅含清单文件的源目录，不修改原件；缺少或校验不符则停止。以下路径替换为已准备好的本地目录；导入会复制到 store 并校验，不联网。

```sh
"$VOXKITE_CLI" models import "$ASR_SOURCE" --model sensevoice-int8 --version 2024-07-17 --catalog "$CATALOG" --model-cache "$CACHE"
"$VOXKITE_CLI" models import "$VAD_SOURCE" --model silero-vad --version v4 --catalog "$CATALOG" --model-cache "$CACHE"
"$VOXKITE_CLI" models verify sensevoice-int8 --version 2024-07-17 --catalog "$CATALOG" --model-cache "$CACHE"
"$VOXKITE_CLI" models verify silero-vad --version v4 --catalog "$CATALOG" --model-cache "$CACHE"
```

每条均须退出 0；损坏的已安装版本不会被导入覆盖。记录校验结果与模型版本，不记录本机路径。断网后执行下面的识别，显式指定 `sherpa` / `silero`、模型、catalog 和 store；不要以 mock 结果充当真机识别。

```sh
COMMON=(--catalog "$CATALOG" --model-cache "$CACHE" --asr-provider sherpa --vad-provider silero --model sensevoice-int8 --mode raw)
```

## U1：文件转写，单独取证

使用有许可的既有中英文 PCM16 WAV，分别执行（可用本地模型目录中清单内的 `test_wavs/zh.wav` 和 `en.wav`）。另用已具备的空音频及损坏或不存在的文件验证空结果与真实错误的区别；不要生成或提交音频。

```sh
"$VOXKITE_CLI" transcribe "$WAV" "${COMMON[@]}" --format=json
```

记录语言、退出码、是否有可识别 raw 内容、空音频结果和错误码；识别成功或空结果可退出 0，错误码由实际输出确定。JSON 中 `transcript.mode` 为 `raw`，`selected_text` 应与 `raw_text` 相同；`synthetic` 为 true 表示 mock，不能作 native 证据。文件路径和完整文本不要提交。

## U2：麦克风，单独取证

在可交互终端执行，先说短句，再按 Enter 正常结束。观察分段和最终结果，记录退出码及短句是否可辨；文本模式可能先显示分段、结束后再显示完整结果，不能把两者重复显示误判为重复识别。

```sh
"$VOXKITE_CLI" listen "${COMMON[@]}" --device "$DEVICE_ID"
```

再执行约 60 秒的交互录音，中间多次停顿，结束前说一个预先约定、可辨识的尾词，然后按 Enter。观察停顿后的分段是否出现、最终尾词是否保留，以及最终结果是否存在遗漏或重复。以人的观察记录结果；CLI 输出不足以独立证明采样无重复或遗漏，应将此项标记待进一步测量。不要宣称逐帧增量识别或保证时延。

另运行定时 JSON 路径，在结束前说出尾词（计时从打开设备后开始；模型加载和排空耗时不包含在 duration 中）。输出含私人文本，保存在仓库外受保护的临时位置，检查后删除。

```sh
VOXKITE_RECORDING_JSON="$VOXKITE_ACCEPTANCE_DIR/listen-private.json"
"$VOXKITE_CLI" listen "${COMMON[@]}" --device "$DEVICE_ID" --duration=60s --format=json > "$VOXKITE_RECORDING_JSON"
listen_exit=$?
printf 'exit=%s\n' "$listen_exit"
if [ "$listen_exit" -eq 0 ]; then
  python3 - "$VOXKITE_RECORDING_JSON" <<'PY'
import json
import sys

with open(sys.argv[1], encoding="utf-8") as recording:
    report = json.load(recording)
transcript = report["transcript"]
assert report["schema_version"] == 1 and report["model"] == "sensevoice-int8"
assert not report.get("synthetic", False) and transcript["mode"] == "raw"
assert transcript["selected_text"] == transcript["raw_text"]
print("JSON fields valid")
PY
fi
```

仅退出 0 时检查 JSON，手动检查尾词后删除；JSON 在结束时输出，不用于观察实时分段。正常结束预期退出 0，失败时记录实际错误与退出码，不把空输出当成功。

再次启动交互命令，说话后按 Ctrl-C，记录取消退出码 130；随后再次运行并用 Enter 结束，确认设备能重新打开。取消不要求输出完整转写。无控制终端时使用 `--duration`。

## 异常与记录

- 静音：在授权设备上运行限时录音并保持安静，记录实际退出码和结果；空识别不等同于权限拒绝或设备错误，也不能假定一定无误识别。
- TCC：只在明确授权进行权限测试的环境中验证拒绝；记录操作、实际错误和退出码。系统版本、宿主终端及权限状态可能改变提示或行为，不预设固定错误码，也不要擅自更改权限。
- 设备丢失：仅在适合断开的外接设备且已获授权时，录音期间断开并记录实际错误、退出码及重新连接后的情况；否则未测。不要对内置设备强行模拟。

每项记录平台、构建版本、模型版本与校验、操作、退出码、脱敏后的结果和未测原因。不要提交个人音频、完整转写、设备标识或本机路径。真实识别、TCC 和设备丢失均需各自的现场证据。

现场检查结束后删除本次验收的 JSON 和临时 CLI。

```sh
rm -f -- "$VOXKITE_ACCEPTANCE_DIR/listen-private.json" "$VOXKITE_CLI"
rmdir -- "$VOXKITE_ACCEPTANCE_DIR"
```
