# X-ASR Zipformer 中英带标点离线模型（`x-asr-zipformer-zh-en-punct-int8`）

- **Catalog ID**：`x-asr-zipformer-zh-en-punct-int8`
- **Version**：`2026-06-03`
- **来源 URL**：`https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-x-asr-zipformer-transducer-zh-en-punct-int8-2026-06-03.tar.bz2`
- **上游说明**：归档内 `README.md` 指向 `https://github.com/Gilgamesh-J/X-ASR/tree/main`
- **许可与验证状态**：`verification: unverified`、`license: unknown`、`redistribution: unknown`、`commercial_use: unknown`（仅用于本机 `allow_local_unverified: true` 测试，未作分发许可审批）

## 归档与文件实测清单

- 归档大小：`136396739` bytes
- 归档 SHA-256：`5d02c36d7b44e886b7c8f0d8e051f8713acab96c264bb6ef9e718be39a6a2224`
- `strip_prefix`：`sherpa-onnx-x-asr-zipformer-transducer-zh-en-punct-int8-2026-06-03`
- 安装文件：
  - `encoder-epoch-99-avg-1.int8.onnx`（`161015713` bytes，`7f6aa62056efd8af9da13e0faa81cd3f284d2fb2e3b63de56fd2dfd3450910dc`）
  - `decoder-epoch-99-avg-1.onnx`（`11309084` bytes，`72f47405d3c1033bebccbef82f90071e7b4ba3e71b9c986f2b74244b25723aed`）
  - `joiner-epoch-99-avg-1.int8.onnx`（`2581422` bytes，`aedb7fa697b2ab43f20499826fff7c997eea7d67db77be97769aeeeb726e63b3`）
  - `tokens.txt`（`58806` bytes，`b818a60878b9aae978cbb8ad594acbd403d76d1af2e31ef4197c84e2dbdba27c`）

## 模型架构与原生验证结论

- 归档内 `test_onnx.py` 与 ONNX metadata 显示 `model_type = "zipformer2"`，encoder 输入仅包含 `(x, x_len)`，属于 **离线（offline）Zipformer2 Transducer** 模型（非 `OnlineRecognizer` 真流式模型）。
- 在 Voxkite 中可作为离线 ASR 模型用于：**分段实时字幕（segmented）**、**普通语音识别**、**文件转写**与**系统听写**。
- 使用 `sherpa-onnx-go/v2` 原生 `OfflineRecognizer` 实测归档内 4 条样例音频，均正常输出带中英文标点的转写文本：
  - `0.wav`：`"昨天是 Monday, today is 礼拜二， the day after tomorrow 是星期三。"`
  - `1.wav`：`"这是第一种， 第二种叫嗯与 always， always 什么意思啊？"`
  - `2.wav`：`"这个是频繁的啊， 不认识记下来， frequently 频繁的。"`
  - `3.wav`：`"第一句是个什么时态？ 加了 yes 是一般现代时态， 我们把它食材写上。"`

---

# X-ASR Streaming Zipformer 中英带标点真流式模型（160ms / 480ms）

- **Catalog IDs**：
  - `x-asr-160ms-streaming-zipformer-zh-en-punct-int8`（`2026-06-05`）
  - `x-asr-480ms-streaming-zipformer-zh-en-punct-int8`（`2026-06-05`）
- **来源 URLs**：
  - `https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-x-asr-160ms-streaming-zipformer-transducer-zh-en-punct-int8-2026-06-05.tar.bz2`
  - `https://github.com/k2-fsa/sherpa-onnx/releases/download/asr-models/sherpa-onnx-x-asr-480ms-streaming-zipformer-transducer-zh-en-punct-int8-2026-06-05.tar.bz2`
- **许可与验证状态**：`verification: unverified`、`license: unknown`、`redistribution: unknown`、`commercial_use: unknown`

## 原生 `OnlineRecognizer` 真流式验证

使用 `sherpa-onnx-go/v2` 原生 `OnlineRecognizer` 以 200ms 音频分片实测 `test_wavs/0.wav`：
- `160ms`：`partials=23`，输出 `"昨天是 monday， today is 礼八二， the day after tomorrow 是星期三"`
- `480ms`：`partials=14`，输出 `"昨天是 Monday， today is 礼拜二， the day after tomorrow 是星期"`
