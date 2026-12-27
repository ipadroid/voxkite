# 兼容性矩阵（Provider / Model / Platform / Runtime）

## 最新 macOS 验收

- 2026-12-27，macOS amd64 已安装 351f0b6。桌面「模型管理 → 语音唤醒」识别已有的 kws-zipformer-zh-en-int8（2025-12-20），重新校验通过，可直达语音控制。三项权限均已允许，待机监听保持关闭。该条目仅由桌面管理，不加入服务端 HTTP 模型列表。缓存归档安装及合成语音已验证，本轮未测公网下载和真人上屏。见 [D06](../evidence/D06.md) 和 [D07](../evidence/D07.md)。

- 2026-12-27，macOS amd64 已安装 ecdec44。首页移除资源监控。受管 Embedded 支持独立关闭的中英离线唤醒和自定义唤醒、结束、取消，旧配置升级后待机关闭。三项授权已核对，实机麦克风待机启停通过。Zipformer KWS 3M、Silero VAD、SenseVoice INT8 的合成音频默认及自定义四轮通过，真人外部输入和长时误触仍待验证。见[使用说明](desktop-v2/voice-control.md)、[D01](../evidence/D01.md)、[D06](../evidence/D06.md)、[D09](../evidence/D09.md)。

- 2026-12-27，macOS amd64 独立测试包 b8740c2，未覆盖安装。系统切换听写支持可关闭的中文、英文和双语结束与取消，默认关闭。仅实测本地 Embedded、Silero VAD 与 SenseVoice INT8，15 项合成音频场景通过。英文优先 Finish dictation，短停顿时 Stop 可能被截断。按住模式及外部 API 不消费口令，无后台唤醒。真人录音和真实外部输入待验证。见[使用说明](desktop-v2/voice-control.md)、[D06](../evidence/D06.md) 和 [D09](../evidence/D09.md)。

- 2026-12-27，macOS amd64 已安装 536325b。受管 Embedded 的智能纠错和润色支持严格、平衡和关闭。关闭跳过内容一致性检查，保留手动保护词和异常回退。已用 SenseVoice INT8、Qwen3 0.6B Q8、合成中文及临时偏好验证三档与恢复。外部服务只读。重新授权后，麦克风、辅助功能和输入监控均已允许。见 [G21-1](../evidence/G21-1.md)、[D09](../evidence/D09.md)、[D03](../evidence/D03.md) 和[统一验收](../../done.md#2026-12-27-智能处理保护策略关闭档)。

- 2026-12-27，macOS amd64 已安装 117ef88。在 Embedded 上实测 Qwen3 0.6B Q8 润色后状态为 READY，桌面已加载列表显示文本处理模型。使用中拒绝卸载，空闲手动释放和超时释放后为 ABSENT。外部服务与 Worker 独立子进程的状态未扩展。开发者中心已提供英文文章对齐，四种代码示例在本机 Parakeet 上均通过。见 [G21-1](../evidence/G21-1.md)、[D07](../evidence/D07.md)、[D08](../evidence/D08.md) 和[统一验收](../../done.md#2026-12-27-润色模型和文章对齐示例)。服务退出时的残留进程另列 E03。

- 2026-12-27，macOS amd64 本机安装 cc70f9e，受管服务重启后英文原文对齐实测通过。左右 Option + 空格事件回放验证第一次松手保留录音、第二次触发收尾。维护者已在 536325b 上确认右 Option + 空格实体切换录音正常。见 [D06](../evidence/D06.md) 和[统一验收](../../done.md#2026-12-27-macos-听写切换键)。

- 2026-12-27，macOS amd64 桌面 `0e96d5c` 已安装。CT-Transformer 中英 INT8 已导入，受管 Embedded 可用。悬浮字幕默认自动补标点，另可保留原文或用 SenseVoice 复识别已确认流式段。实测真实模型和虚拟采集，旧版三款流式模型截断的问句已完整，时间轴未延长，缺模型回退原文。该版安装后维护者曾重新授权。见 [D03](../evidence/D03.md)、[D07](../evidence/D07.md)、[G25-NATIVE](../evidence/G25-NATIVE.md) 和 [统一验收](../../done.md#2026-12-27-字幕标点流式收尾与英文时间戳)。
- 旧版桌面 0e96d5c 仍只有原生 `voxkite_verbose` 和 WS `transcript.final` 提供 16 kHz 采样位置分段。下表记录后续源码构建的离线 API。VAD 段可能包含多句，原文句子范围来自文章对齐。原文和词序匹配的限制见[使用手册](USER-GUIDE.md#英文文章对齐post-v1audioalignments)。

| 能力 | 平台 | 状态 | evidence 路径 | 日期 | 范围 |
|---|---|---|---|---|---|
| 英文 Parakeet 逐词绝对时间（S13-10） | macOS amd64 | 已验证 | [S13-10](../evidence/S13-10.md) | 2026-12-27 | 本地 Embedded 和 Worker，原始离线文件，按采样点校正词边界。SenseVoice 仅返回分段 |
| 英文原文对齐及文件时间轴（S13-11） | macOS amd64 | 已验证 | [S13-11](../evidence/S13-11.md) | 2026-12-27 | 原生与 OpenAI 兼容转写、原生对齐、Go SDK 以及 OpenAI Python SDK 的文件转写。未匹配词时间为空 |

- 2026-12-27，macOS amd64 桌面 `f4aabcf`。语音输入页显示麦克风、辅助功能、输入监控均已允许。实体麦克风试说得到完整句，维护者确认右 Option 听写一次完整上屏。冷启动首帧、切焦、热拔插及词汇学习的外部纠错与撤销仍待实测。见 [D06](../evidence/D06.md)、[D14](../evidence/D14.md) 和 [本轮实测](../../done.md#2026-12-27-听写权限与流式字幕诊断)。
- 同一版本的流式 Zipformer、X-ASR 160 ms 与 480 ms 在合成中文紧贴语音结束时均观察到末词截断。两款 X-ASR 能产生标点，但段间和句尾可能缺失。该版本已复现，本轮回归结果见上。参见 [D03](../evidence/D03.md) 和本轮实测。

- 2026-12-27，macOS amd64，源码构建的独立服务。Embedded 使用 Zipformer，文件流式转写和手动提交实时转写均按已确认分段返回原文。使用自动语言识别，未启用文字整理。本轮未替换已安装的桌面应用。
- [R31-07](../evidence/R31-07.md) 在本机已安装模型、临时允许未验证模型、自动识别语言的配置下，`/openai/v1/models` 在 Embedded 返回 5 个模型，含 Zipformer 和两种流式 X-ASR，Worker 返回 2 个离线模型。所有列出的模型详情均为 200。Zipformer 详情在 Worker 返回 404。真实流式推理只验证了 Zipformer，列表不保证每个模型都支持每种请求。
- [S13-08](../evidence/S13-08.md) 与 [S13-09](../evidence/S13-09.md) 共用合成中文。三个 SDK 各读到两条增量和一次完成事件。实时转写主动断开后能在单会话上限下重新完成转写。Worker 继续拒绝真流式请求，可显式改用 SenseVoice 非流式模式。
- [S04-N1R](../evidence/S04-N1R.md) 实测过载拒绝与恢复。短时限下能报告具体阶段并清退，历史间歇未观测到过载的原因仍未确定。

- 2026-12-27，macOS amd64 桌面 948a9ba 已安装。保护策略默认严格。平衡支持“能不能／能否”“是不是／是否”“挺好的／不错”三组成对表达，仍检查其它否定、数字及保护词。SenseVoice 和 Qwen3 0.6B Q8 实跑，合成语音的文件和实时润色均通过，模型缺失保留原文。只改文字模式无需重启，改变策略或文本模型时受管服务空闲才重启。外部策略只读。见 [G21-1](../evidence/G21-1.md)、[D09](../evidence/D09.md)、[D03](../evidence/D03.md)。
- 本机权重存在且可按需使用时，进程驻留状态仍可能是 ABSENT。可用性提示结合模型目录与受管服务实际绑定的模型文件，不能据此推断已加载或预测首次等待时长。仅验证本机版本，未在旧版 macOS 或实体输入设备上复测。

- 2026-12-27，macOS amd64 086f87f。设置默认模式同步至新听写和新转写，命中应用规则或转写局部手选优先。合成中文、模拟按键与麦克风、本地 SenseVoice 和 Qwen3 0.6B Q8 实跑，智能纠错可原样返回，智能润色可删除口头语，模型缺失保留原文。悬浮字幕仍用原文。见 [D06](../evidence/D06.md)、[D03](../evidence/D03.md)、[D09](../evidence/D09.md)、[G21-1](../evidence/G21-1.md)。

- 2026-12-27，macOS amd64 桌面 `a35020f`。语音输入、实时录音完成稿、单文件与批量转写共用启用的全局个人词典。转写在成功生成快速纠错、智能纠错或智能润色结果后本地匹配一次，TXT 沿用所选稿。原文、识别预览、评测、原文回退及按原始分段生成的字幕不替换。SenseVoice 与 Qwen3 0.6B Q8 用合成语音实跑，缺纠错模型时原文及警告保留。见 [D03](../evidence/D03.md)。
- 词汇学习只观察已投递的语音输入。原词只有一个 Unicode 码点时仅建议，不自动加入词典。手动添加和已有词条不受影响。多字晋升、单字保护、撤销和页面跳转已用模拟控件和临时数据验证，外部应用手动修改待真机联调。见 [D14](../evidence/D14.md) 与 [D06](../evidence/D06.md)。

- 2026-12-26，macOS amd64 `4aa83c5`。仅 Zipformer 真流式字幕模型已加载、SenseVoice 已安装但尚未加载时，自动 WAV 转写、批量转写和普通实时识别均使用 SenseVoice。虚拟麦克风听写先松开也完成一次提交。显式把仅流式模型用于离线识别会提示模型不兼容。见 [D03](../evidence/D03.md)。
- Smart 在检测到“能不能”等常见中文正反问法时额外提醒本地纠错模型保留原问法。包内服务使用 Qwen3 0.6B Q8 实测，两个此前触发否定词保护的问句均保留原问法并通过检查。存在模型忽略提示的情况，校验未通过时仍保留原文并提示原因。未变更默认 Fast、Raw、Rewrite 或确定性输出检查。见 [G21-1](../evidence/G21-1.md)。

- 2026-12-26，macOS amd64 [批量字幕](../evidence/D12.md)通过真实 Kokoro → M4A → SenseVoice → SRT/WebVTT、Markdown 回归。任何非空分段缺少时间、起点为负、时长不为正或起点倒退，都会使整项字幕不可导出。允许起点相同或段落重叠。混合时间轴的 Markdown 标注缺失段并保留原始分段，TXT 沿用所选文本。导出完整性不代表识别准确率。

- 2026-12-26，macOS amd64 桌面 `613fbe8` 已安装启动，签名完整性检查通过，本机服务健康和就绪探针均返回 HTTP 200。使用包内受管服务、SenseVoice 和合成语音，虚拟麦克风冷启动期间松手、热启动和异常恢复均完整提交 117238 字节（含 118 字节短尾帧）。取消、溢出和空输入无投递。探测旧实例的迟到响应不再使已停止的服务显示为已连接。见 [D06](../evidence/D06.md)、[D03](../evidence/D03.md)、[D11](../evidence/D11.md)、[D07](../evidence/D07.md)。
- 听写缓冲最多 75 秒，驻留内存。设备返回首帧前的声音无法补录，缓存溢出时报告失败。真实麦克风首帧、实体按键到上屏、设备拔插与系统权限未复测。根目录 `make dictation-check` 可在无麦克风、无模型条件下复跑按键、排空、传输和交付回归。

- 2026-12-13，macOS amd64 受管 Embedded 悬浮字幕可选 Zipformer 实时或 SenseVoice / Parakeet 分段。四款外观独立于听写设置。新增音频默认模型可选字段，旧设置按自动解析。文本润色模型在受管服务启动时绑定，切换会重启服务。听写在按键后开始收音，设备空闲时仅复用句柄。真实麦克风首帧三次为 232–249 ms，按键到出字未测。

- 2026-12-13，macOS amd64 桌面受管 Embedded 可用 Zipformer 麦克风悬浮字幕，实测合成语音经虚拟采集取得停止前增量与最终稿。系统音频和 Worker 真流式不在支持范围。
- 桌面「服务与性能」默认关闭模型启动限制，受管配置写入 `models.allow_local_unverified`。仅适用于已经安装的兼容模型，保留文件完整性、明确禁用和独立下载规则。开启限制恢复原准入规则。独立 CLI 默认不变。听写悬浮窗支持四种样式，默认极简胶囊。

- Zipformer `zipformer-streaming-zh-en` 已在 macOS amd64 的 Embedded
  Chrome/WebSocket 路径上验收。完成前收到非空增量和端点 final。制品
  以本机显式 opt-in 使用，分发结论仍待确认。见 [G25-NATIVE](../evidence/G25-NATIVE.md)。
- Worker stdio 已实测显式加载、状态、卸载及聚合音频预算，重启后查询
  使用新一代 Worker 的快照。见 [WORKER-SERVE](../evidence/WORKER-SERVE.md)。

## 用途

本文档是 Voxkite 的 **兼容性矩阵**：集中登记 Provider、Model、Platform、Runtime 四类对象的当前结论，用「已验证 / 未验证 / 不支持」把**已实测的能力**和**尚未验证的候选**区分开。

核心约束：**本文档不是产品能力承诺**。任何条目的状态在没有真实证据前都必须是「未验证」；正文、README、发布说明不得把未验证条目描述为「支持」「可用」「已优化」。

配套规则：

- 本表不写性能数字。延迟、RTF、RSS、体积等一律指向 `Voxkite-design/docs/BENCHMARK.md` 与本地 `benchmarks/results/`（该目录被 `.gitignore` 忽略、不入库，原始结果与 SHA-256 记录在对应 evidence 中），由对应任务填写真实测量值，本文不预填。
- 本表不写许可证结论。许可由各条目「验证任务」列的任务依据上游原文锁定：SenseVoice / Silero / Kokoro 归 G00A，LLM 候选归 G20，流式候选归 G25，GGUF 候选归 G26。上游原文未给出或未经法务确认的许可结论一律写 `unknown`。
- 本表不代替 `docs/upstream-lock.md`（版本与来源锁定）、`models/catalog.json`（manifest 与 checksum）、`evidence/<task>.md`（原始证据）。
- 本表任何「已验证」都**不等于**「对外可用」。对外承诺只以 Model / Provider / Platform / Runtime 四张主表为准；「已实测能力明细」是证据索引，不是能力清单。

## 更新流程（可执行）

### 触发条件

每一条 evidence 落地（新增或修改 `voxkite/evidence/<task>.md`）时，必须在**主控验收合并的那一次提交内**更新本表对应行。evidence 与矩阵行不得分两次提交。

### 责任人

由**主控（orchestrator）在验收并合并该任务时**更新本表对应行（主控裁决，2026-12-09）。

原因：开发 Agent 的任务范围**不包含** `docs/COMPATIBILITY.md`（同一波可能有多个任务，为避免文件 owner 冲突，任务书一律禁止 Agent 修改本文件）。因此开发 Agent 只需在 evidence 中写明「本条 evidence 应对应矩阵的哪一行 / 建议新增什么行」，**不得自行修改本文件**。

主控在每次验收合并后运行「矩阵自检命令」；自检不通过（例如 R5 报出新的孤儿 evidence）时由主控当场补行或降级，不得把失败状态留在 `main` 上。

### 行的必填字段

每条记录至少包含五个字段：**能力 / 平台 / 状态 / evidence 路径 / 日期**。

| 字段 | 要求 |
|---|---|
| 能力 | 一句可判定的能力描述；不得使用「支持」「可用」「已优化」等对外措辞，不得写性能数字 |
| 平台 | OS + 架构（如 `macOS amd64`）。跨平台结论必须逐平台分行写，不得合并 |
| 状态 | 只能是「已验证」「未验证」「不支持」三选一，见下节 |
| evidence 路径 | 仓库内相对路径 `evidence/<task>.md`；必须真实存在，且该文件必须已入库 |
| 日期 | evidence 的实测日期，格式 `YYYY-MM-DD`；确实没有 evidence 的行写 `—`，不得留空 |
| 备注 | 写明**实测层级**（真实模型 / 真实进程 / 纯 Go 测试 / mock-fake 驱动 / 仅交叉编译 / 仅文档）与未验证边界 |

### 降级规则

1. **没有 evidence 就不许写「已验证」**：evidence 路径缺失、文件不存在或未入库时，该行必须改为「未验证」或「不支持」，并在备注写明原因。**已验证 → 未验证** 是降级，**不得**反向无据升级。
2. **降级必须留痕**：降级时不得删除或改写原 evidence 文件；在本表备注中写明降级原因与日期。
3. **复测推翻立即回退**：后续复测与原结论冲突时，立即把该行改回「未验证」或「不支持」，并在 evidence 中保留原记录。
4. **不得跨平台外推**：一个平台的结论不得用于另一个平台。交叉编译成功、容器内结果、Node / Chrome 模拟环境结果，都不能替代目标机原生验收。
5. **mock 不等于真实**：证据以 mock / fake provider 驱动时，该行只能是「未验证」，并在备注写明实测层级。
6. **许可类结论保持 `unknown`**：上游原文未给出、或未经法务确认的许可结论，一律写 `unknown`，不得据推测填写。

### 与其它文档的关系

- 状态变更须同步 `Voxkite-design/TASKS.md`（设计侧任务台账，冻结，只读）中对应任务的状态。本仓库根目录**没有** `TASKS.md`，旧版本本文档中的 `TASKS.md` 指向不成立，已更正。
- `docs/RELEASE.md` §7 的平台矩阵与 §9 的限制项必须与本表一致；两者冲突时以本表为准，并同步修订 RELEASE.md。
- 设计侧 `Voxkite-design/docs/COMPATIBILITY.md` 是 v0.2-design 的冻结版本，只读。本表是实现侧矩阵，与设计侧不一致时必须在备注写明实现侧实测依据。

### 矩阵自检命令

在仓库根执行下列命令（脚本会先 `cd voxkite` 进入 Go module 目录）。自检做五件事：校验每个矩阵行的状态取值、已验证行的 evidence 路径与日期、全部被引用的 evidence 文件是否存在、以及是否有 evidence 文件未被矩阵引用。自检失败时退出码为 1 并逐条打印问题。

```sh
cd voxkite && python3 - <<'PYCHECK'
# 兼容矩阵自检（G28-2 引入）
import os
import sys

DOC = "docs/COMPATIBILITY.md"
B = chr(96)
doc = open(DOC, encoding="utf-8").read()
errors = []

# ---- R1 / R2 / R4：逐行检查矩阵表
header = None
for lineno, line in enumerate(doc.splitlines(), 1):
    s = line.strip()
    if not s.startswith("|"):
        header = None
        continue
    cells = [c.strip() for c in s.strip("|").split("|")]
    if cells and all(c and set(c) <= set("-: ") for c in cells):
        continue                      # 表格分隔行
    if header is None:
        header = cells
        continue                      # 表头
    if "状态" not in header or "含义" in header:
        continue                      # 不是状态矩阵表（例如状态取值定义表）
    idx = {}
    for i, h in enumerate(header):
        idx[h.strip()] = i

    def cell_of(name, default=""):
        i = idx.get(name, -1)
        return cells[i] if 0 <= i < len(cells) else default

    status = cell_of("状态").replace(B, "").strip()
    evidence_cell = ""
    for h, i in idx.items():
        if "evidence" in h or "证据" in h:
            evidence_cell = cells[i] if i < len(cells) else ""
    date_cell = ""
    for h, i in idx.items():
        if "日期" in h:
            date_cell = cells[i] if i < len(cells) else ""

    if status not in ("已验证", "未验证", "不支持"):
        errors.append("R1 line %d: 非法状态 %r（只允许 已验证 / 未验证 / 不支持）" % (lineno, status))
        continue
    if status == "已验证":
        if "evidence/" not in evidence_cell:
            errors.append("R2 line %d: 已验证行缺少 evidence 路径" % lineno)
        d = date_cell.replace(B, "").strip()
        if not (len(d) == 10 and d[4] == "-" and d[7] == "-" and d[:4].isdigit()):
            errors.append("R4 line %d: 已验证行的日期无效 %r" % (lineno, date_cell))
    if not date_cell.strip():
        errors.append("R4 line %d: 缺少日期" % lineno)

# ---- R3：被引用的 evidence 路径必须存在
def evidence_paths(text):
    out = []
    i = 0
    while True:
        j = text.find("evidence/", i)
        if j < 0:
            break
        k = j + len("evidence/")
        while k < len(text) and text[k] not in (" ", chr(10), chr(9), B, ",", ")", "、", ";"):
            k += 1
        out.append(text[j:k])
        i = k
    return out

paths = evidence_paths(doc)
valid = [p for p in paths if p.endswith(".md") and "<" not in p and ">" not in p]
for p in sorted(set(valid)):
    if not os.path.isfile(p):
        errors.append("R3: evidence 路径不存在 %s" % p)

# ---- R5：evidence 目录中的每个文件都必须被矩阵引用
referenced = set(valid)
for f in sorted(os.listdir("evidence")):
    if f.endswith(".md") and f != "README.md":
        if ("evidence/" + f) not in referenced:
            errors.append("R5: evidence 未被矩阵引用 evidence/%s" % f)

print("已引用 evidence 路径数：%d（去重 %d）" % (len(valid), len(set(valid))))
print("矩阵行状态取值：已验证 / 未验证 / 不支持")
if errors:
    for e in errors:
        print("FAIL " + e)
    print("自检失败：%d 项" % len(errors))
    sys.exit(1)
print("自检通过：状态取值合法、已验证行均带 evidence 路径与日期、被引用 evidence 均存在、evidence 无孤儿文件")
PYCHECK
```

## 状态取值定义

| 状态 | 含义 | 判定条件 | 是否可写入对外承诺 |
|---|---|---|---|
| `已验证` | 该行「能力」列所述范围，已在「平台」列由「evidence」列文件实测通过 | evidence 路径存在且已入库 + 日期齐全 + 备注未声明该范围被 mock / 交叉编译替代 | 仅当 Model / Provider / Platform / Runtime 主表同项也为「已验证」时才可 |
| `未验证` | 尚无证据，或证据未覆盖该行所述范围 | 缺 evidence / 缺日期 / 证据自述 mock-only、BLOCKED、仅交叉编译、仅文档 | 否 |
| `不支持` | 已确认该能力在所述平台或构建下不可用 | evidence 明确记录 `UNSUPPORTED` 或等价结论，且写明适用范围 | 否（须写明范围，例如仅限无 native 构建） |

旧版本文档使用过的取值按下表折算。折算只统一表述，**不改变结论方向**；折算后所有 `阻塞`、`评估中`、`部分验证（mock-only）` 行的结论仍是「未验证」。

| 旧取值 | 折算为 | 说明 |
|---|---|---|
| `阻塞` | 未验证 | 依赖 / 硬件 / 许可缺失导致无法推进；备注写明阻塞原因与负责任务 |
| `评估中` | 未验证 | 存在进行中的评估任务，结论未定 |
| `部分验证（mock-only）` | 未验证 | mock 链路不等于真实能力；备注保留 mock 范围 |
| 无 evidence 却写「已验证」 | 未验证 | 违反降级规则第 1 条，必须降级 |

---

## Model 矩阵

| 模型 ID | 任务 | 来源 | 版本 | 量化/格式 | 许可证 | 状态 | 验证任务 | 证据 | 日期 | 备注 |
|---|---|---|---|---|---|---|---|---|---|---|
| `sensevoice-int8` | ASR | sherpa-onnx 官方 SenseVoice ONNX | 上游发布标识 `2024-07-17`（G00A 已锁定） | ONNX INT8；`model.int8.onnx` + `tokens.txt`（归档内只含 INT8，无 fp32） | FunASR Model Open Source License Agreement v1.1（Alibaba）；再分发须署名；**商用条款仍待法务确认（unknown）** | 已验证 | G00A → G02N → G05 | `evidence/G00A-2.md`、`evidence/G00A-1.md` | 2026-12-05 | 首个 ASR 模型；离线解码，**不假设真流式**；G00A 已实测中英日韩粤 5 个上游样例的识别文本（`evidence/G00A-1.md` §5、`evidence/G00A-3.md` §4）；manifest 落 `models/catalog.json` 由 G12 完成 |
| `silero-vad` | VAD | sherpa-onnx 发布页官方 ONNX | silero-vad **v4**（模型内嵌 `metadata_props.comment`：「This is silero-vad v4 exported to onnx by k2-fsa. Only the 16kHz branch is kept」） | ONNX（`silero_vad.onnx`，fp32 权重）；采样率 16000 Hz | MIT License（Silero Team）；允许再分发与商用，须保留许可声明 | 已验证 | G00A → G02N → G06 | `evidence/G00A-2.md`、`evidence/G00A-3.md` | 2026-12-05 | G00A 实测：window **512 样本**、**单一 threshold**（无 enter/exit）、**有** native 分段（`IsEmpty`/`Front`/`Pop`）、**无**逐帧概率（绑定只暴露 `IsSpeech` bool）；结束输入用 `Flush()`，最后一段只能 Flush 后取回；据此 `auto` → `segmentation = native`（待 G02N 冻结契约）。**G06-3 / G06-4 已完成**：适配器与 stub 已实现（`evidence/G06-3.md`），并接入 `cmd/voxkite`、`cmd/voxkite-worker`、`examples/transcribe` 三个组合根（`evidence/G06-4.md`）；native 侧真实模型加载已实测，端到端真实模型证据目前只有 `cmd/voxkite` |
| `kokoro` | TTS | Kokoro ONNX（经 sherpa-onnx 侧分发） | **G00A 已锁定：`kokoro-int8-multi-lang-v1_1`**（Kokoro-82M-v1.1-zh，ONNX metadata `version = 1`、`model_type = kokoro`） | ONNX INT8（`model.int8.onnx` + `voices.bin` + `tokens.txt` + `lexicon-us-en.txt` / `lexicon-zh.txt`）；**103 个 voice**（ID 0–102，en-us 2 / en-gb 1 / zh 100）；**输出采样率 24000 Hz** | **Apache License 2.0**（归档内 `LICENSE` + HuggingFace `hexgrad/Kokoro-82M`、`hexgrad/Kokoro-82M-v1.1-zh` 均为 `apache-2.0`）；**允许再分发与商用**；**各 voice 无单独许可** | 已验证 | G00A → G02N → G23 | `evidence/G00A-6.md` | 2026-12-06 | G00A 实测：中英文各合成一句，24 kHz mono PCM16 WAV 经 `afinfo` + Python `wave` 校验；SenseVoice 回环转写中文与输入完全一致。G23 已用真实 Kokoro 模型完成 native 验收与合成（`evidence/G23-1.md`、`evidence/G23-1E.md`）。**已知限制**：① 词典外的词被**静默丢弃**（`OOV word skipped`），`data_dir` 在 sherpa-onnx ≥ v2.0.0 已被忽略 → G23 必须自备 lexicon / 外部 phonemizer / `GenerationConfig.Tokens`；② 取消**只在句子边界生效**，单句不可中断；③ 生成非逐位确定（样本数抖动 < 0.01%）；④ int8 与 fp32 音质差异未评测；⑤ 归档内 `espeak-ng-data/`、`dict/` 许可 = **unknown**（v2.0.3 实测不需要，分发清单需主控 / 法务确认） |
| `qwen-0.5b-q4` | LLM（文本纠错） | Qwen GGUF（llama.cpp 运行时） | 待 G20 锁定 | GGUF Q4 | 待 G20 确认 | 未验证 | G20 → G21 | — | — | 候选，非承诺；Intel CPU 目标；关闭 reasoning、context 1024 为 G20 待测前提。G20 实际预取与实测的是 `qwen2.5-0.5b-instruct-q4-k-m` 等三个制品（见下三行），**本行所指型号未锁定** |
| `qwen-0.8b-q4` | LLM（文本纠错） | Qwen GGUF（llama.cpp 运行时） | 待 G20 锁定 | GGUF Q4 | 待 G20 确认 | 未验证 | G20 → G21 | — | — | 同上；与 0.5B 的取舍由 G20 实测数据决定；G20 实测中不含 0.8B 制品 |
| `qwen3-0.6b-q4-k-m` | LLM（文本纠错候选） | `unsloth/Qwen3-0.6B-GGUF`（上游不可变提交 `50968a4468ef4233ed78cd7c3de230dd1d61a56b`） | G20-0 锁定：`Qwen3-0.6B-Q4_K_M.gguf`，SHA-256 已记于 `evidence/G20-0.md` | GGUF Q4_K_M | `apache-2.0`（上游 `cardData.license` + 本地 LICENSE 副本首行） | 未验证 | G20 → G21 | `evidence/G20-0.md`、`evidence/G20-3.md` | 2026-12-09 | **制品与本地基准已实测**：llama.cpp b13051（darwin/amd64）上三候选 × 2/4 线程全部跑完，本模型纠错质量分 0.438 为三者最优（Qwen2.5-0.5B 0.375、Qwen3-0.6B-Q8_0 0.312）。**Voxkite 侧 managed provider 契约已在 macOS amd64 实测**（G21-1 / G21-3）；heavy slot 接线未完成（G21-2），**生产默认模型已裁决为本条目**（`evidence/G20.md`） |
| `qwen2.5-0.5b-instruct-q4-k-m` | LLM（文本纠错候选） | `Qwen/Qwen2.5-0.5B-Instruct-GGUF`（上游不可变提交 `9217f5db79a29953eb74d5343926648285ec7e67`） | G20-0 锁定，SHA-256 已记于 `evidence/G20-0.md` | GGUF Q4_K_M | `apache-2.0`（上游 `cardData.license` + 本地 LICENSE 副本首行） | 未验证 | G20 → G21 | `evidence/G20-0.md`、`evidence/G20-3.md` | 2026-12-09 | 制品与本地基准已实测，纠错质量分 0.375（次优）；managed provider 契约已实测（G21-1 / G21-3）；heavy slot 接线未完成（G21-2）；生产默认模型已裁决（`evidence/G20.md`） |
| `qwen3-0.6b-q8_0` | LLM（文本纠错候选） | `Qwen/Qwen3-0.6B-GGUF`（上游不可变提交见 `evidence/G20-0.md`） | G20-0 锁定，SHA-256 已记于 `evidence/G20-0.md` | GGUF Q8_0 | `apache-2.0`（上游 `cardData.license`） | 未验证 | G20 → G21 | `evidence/G20-0.md`、`evidence/G20-3.md` | 2026-12-09 | 制品与本地基准已实测，纠错质量分 0.312（最低）；**G20-3 已将其排除在推荐集之外**；managed provider 契约已实测（G21-1 / G21-3） |
| `whisper-tiny` | ASR（对照） | 候选，上游待 G00B 选定 | 待 G00B 锁定 | 待定 | 待 G00B 确认 | 未验证 | G00B（可选对照） | — | — | 低资源 ASR 对照，**可选**，不构成发布依赖；不在 G26（transcribe.cpp）范围内 |
| `zipformer-streaming` | ASR（真流式） | sherpa-onnx 官方 online/transducer 模型（候选） | 待 G25 锁定 | ONNX（online transducer） | 待 G25 确认 | 未验证 | G25 | `evidence/G25-1.md`、`evidence/G25-1A.md`、`evidence/G25-1B.md`、`evidence/G25-2.md` | 2026-12-08 | 适配层与 native handle 已实现，但**本机无 Zipformer 在线模型**，全部 provider 交互由纯 Go fake 驱动（证据自述 mock-only）→ **真实在线模型、端点行为、许可、性能均未验证**，不得用离线分片冒充真流式 |
| `sensevoice-gguf` | ASR（对照） | transcribe.cpp / GGUF 生态 | 待 G26 锁定 | GGUF | 待 G26 确认 | 未验证 | G26 | — | — | 与 ONNX **不可混用**；先 CLI / 独立子进程路线评估，不提前承诺 native binding |

## Provider 矩阵

| Provider | 类型 | 适用模型 | native 依赖 | 状态 | 验证任务 | 证据 | 日期 | 备注 |
|---|---|---|---|---|---|---|---|---|
| `sherpa-onnx-go` | Go binding（native） | `sensevoice-int8`、`silero-vad`、`kokoro`、`zipformer-streaming` | 是（CGO + 动态库） | 已验证 | G00A → G02N → G05 / G06 / G23 / G25 | `evidence/G00A-1.md` | 2026-12-05 | 锁定 `github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.3`（import path `.../v2/sherpa_onnx`）；**native 动态库随平台模块 `sherpa-onnx-go-macos/v2 v2.0.3` 分发，无需额外下载脚本**，仅在 macOS amd64 实测（`lipo -archs` = x86_64）；**G00C-1 已实测打包可移植性**：三个 dylib 架构正确、彼此通过 `@rpath` 解析、无绝对依赖，复制到别处并改写 rpath 后可正常运行（`scripts/check-native-bundle.sh`，`evidence/G00C-1.md`）；但**链接后的二进制带指向 module cache 的绝对 `LC_RPATH`，打包时必须删除并改为 `@executable_path/../lib`**；签名与公证未做（G27）；仅 provider / worker 可直接依赖 native；外部类型不外泄公共接口 |
| `sherpa-onnx-go`（无 native 构建） | Go stub（`//go:build !native`） | 同上 | 否 | 不支持 | G05-2 | `evidence/G05-2.md` | 2026-12-06 | 在没有 native 支持的构建下，`providers/sherpa` 的全部 ASR 能力一律返回 `UNSUPPORTED`；**只覆盖无 native 构建这一种情形**，不代表 native 构建不可用 |
| 麦克风采集库（`malgo`） | Go binding（native） | 麦克风采集（非模型） | 是（CGO，内含 miniaudio；macOS/Linux 无需预装系统音频库） | 已验证 | G00A（选定）→ G11 | `evidence/G00A-5.md` | 2026-12-06 | **G00A 已锁定 `github.com/gen2brain/malgo v0.11.28`**（Unlicense，2026-11-14）；候选 `gordonklaus/portaudio`（需系统 PortAudio、无 semver tag）、`xlab/portaudio-go`（GitHub 未识别 license）、`bnema/purego-pipewire`（仅 Linux）、`ebitengine/oto`（只播放）、`go-audio/audio`（只解码）均已排除。macOS amd64 实测：**回调式采集**、设备枚举可用、**可强制 16 kHz 单声道**（后端 48 kHz 由 miniaudio 软件重采样）；**本机默认采集设备是虚拟设备且输出静音 → 必须提供设备选择**。未验证：TCC 权限拒绝路径、设备拔出、Linux/Windows 后端（属 G27） |
| `llama.cpp` HTTP | 外部进程 + HTTP | `qwen3-0.6b-q4-k-m`、`qwen2.5-0.5b-instruct-q4-k-m` | 否（进程外） | 未验证 | G20 → G21 | `evidence/G20-0.md`、`evidence/G20-3.md` | 2026-12-09 | **runtime 与候选制品已实测**：llama.cpp b13051（darwin/amd64）在本地跑完三候选 × 2/4 线程基准并入库原始结果（`experiments/llm/results/`）。**Voxkite 侧 managed / external provider 已实现**（`providers/llamacpp`，G21-1 契约实测、G21-3 鉴权与环境变量传递实测）；但 external 未对真实外部服务器端到端联调、heavy slot 与 idle unload 已接入（G21-2）、ownership 语义（自启进程 vs 用户进程、不得 kill 非自有进程）未验证，故本行状态仍为「未验证」 |
| `mock` | 纯 Go 确定性假实现 | 全部（契约测试用） | 否 | 已验证 | G04 | `evidence/G04-1.md` ~ `evidence/G04-3.md` | 2026-12-05 | **仅测试**，禁止生产默认启用；必须显式标识来源；`go test -race ./providers/mock/` 通过 |
| `transcribe.cpp` | C/C++ 库 + CLI | `sensevoice-gguf` | 是（CGO 可选，尚未决定） | 未验证 | G26 | — | — | 先 CLI / 独立子进程；CGO binding 需另行 ADR；崩溃隔离优于进程内；**仓库内暂无任何 G26 evidence** |
| 云端 / 用户 Agent adapter | HTTP 客户端 | 文本纠错（非本地模型） | 否 | 未验证 | G22 | — | — | 默认关闭；仅显式 opt-in + 授权；无 tool execution；无自动 fallback 到云端 |

## Platform 矩阵

| 平台 | 架构 | 状态 | 验证任务 | 证据 | 日期 | 备注 |
|---|---|---|---|---|---|---|
| macOS amd64 | x86_64 | 未验证 | G00A → G00B → G00C → G11 → G13 → G14 → G16 → G27 | `evidence/G00A-1.md`、`evidence/G00A-3.md`、`evidence/G00C-1.md` | 2026-12-06 | **目标验证机**：Intel Mac 2020 i5/16GB；原生验收的唯一基准平台。G00A 已在该平台实测 native 构建与真实识别 / VAD 探测（macOS 26.7.1，Intel i5-1038NG7，go1.27.4 darwin/amd64，sherpa-onnx-go/v2 v2.0.3）；G00C 打包与进程卫生、G11 采集、G13/G14 Worker 链路、G16 集成、G27 发布文档链已推进，真实模型链路在 G05/G06/G15/G23/G28 上有实测；单线程 Embedded 的 10 分钟长会话已完成三轮真实模型实测（`evidence/G00B-2L.md`）。签名与公证未做、Gatekeeper 未通过，worker 模式回归未验证，发布验收仍未完成 |
| macOS arm64 | arm64 | 未验证 | G27 | — | — | 上游称支持，但本项目未实测；不得以 amd64 结果或 Rosetta 转译替代 |
| Linux amd64 | x86_64 | 未验证 | G27 | `evidence/G19-3D.md`、`evidence/G19-3D2.md` | 2026-12-06 | 容器 / CI 目标；Debian 12 amd64 用户级 systemd 与 scratch 容器冒烟已跑通（`evidence/G19-3D.md`、`evidence/G19-3D2.md`），**Linux native provider 与真实模型推理未验证** |
| Linux arm64 | aarch64 | 未验证 | G27 | — | — | 未验证；设备形态相关结论不外推 |
| Windows amd64 | x86_64 | 未验证 | G27 | — | — | 未验证；Named Pipe 传输（G13）只做过交叉编译，**从未在 Windows 上运行**；打包 / 签名策略（G27）待验证；G00C 只覆盖 macOS |

平台判定硬规则：

- **不能用 Rosetta 转译结果、不能用 ARM 平台结果、不能用 Linux 结果代替 Intel Mac 原生验收。** 目标验证机上的原生运行结果是发布 gate 的必要条件。
- **CGO 交叉编译成功不等于平台验证。** 交叉编译只能证明「可构建」，不能证明「可运行、可打包、可分发」。
- 平台的 `已验证` 需同时记录：OS 版本、架构、CPU 型号、Go 版本、native 库版本、运行命令。

## Runtime 矩阵

Kokoro provider 的纯 Go stub 已验证 `UNSUPPORTED`，并直接从本地 ONNX 核对 103 个 voice 的顺序（`evidence/G23-1A.md`）。macOS amd64 上的私有 native 加载器已用真实模型验证 24 kHz、103 个 voice 和并发关闭（`evidence/G23-1B.md`）。纯 Go 发音表已用锁定模型缓存验证中英词条和拒绝未知 token；分词接线、真实语音输出及其他平台待验收（`evidence/G23-1C.md`）。

`serve` 的 Embedded 后端已用 mock provider 验证自适应初始指标、关闭配置与管理员访问控制。自适应日志接入 stderr；CLI 状态转换与真实负载待验收（`evidence/G15-3Q.md`、`evidence/G15-3R.md`）。

Embedded 回环 HTTP/WS 使用同一运行时验证了过载时的可重试 `BACKPRESSURE`、排空后的恢复，以及连续取消后会话注销和音频预算回收。使用 mock providers，实际模型负载待验收（`evidence/G15-3S.md`）。

本地 `models list` 和 `models verify` 已在 macOS amd64 用实际 Store 和临时文件验证。列表读取安装标记，校验重新计算文件摘要。其他平台及真实模型待验证（`evidence/G12-5A.md`）。

`models pull` 在 macOS amd64 用本地 TLS 服务与合成文件验证了信任门禁、摘要校验、幂等、取消和暂存清理。外部模型源、真实模型及其他平台待验证（`evidence/G12-5B.md`）。

`models import` 在 macOS amd64 用本地目录和 tar.gz 测试了清单校验、幂等、取消及损坏版本保护。未验证条目的来源和操作者由目录证据记录。真实模型与其他平台待验证（`evidence/G12-5C.md`）。

`models load/unload` 在 macOS amd64 通过回环服务验证，使用项目的 HTTP 管理 handler 和测试后端。CLI 使用已有管理员凭据，支持直接回环 HTTP 和受信 HTTPS。HTTP 202 输出已受理的 operation ID，实际模型加载结果由操作状态提供（`evidence/G12-5D.md`）。

| Runtime | 进程模型 | IPC / 传输 | 状态 | 验证任务 | 证据 | 日期 | 备注 |
|---|---|---|---|---|---|---|---|
| Embedded | 应用内，同进程 | 无 IPC（进程内调用） | 未验证 | G10 | `evidence/G10-1.md`、`evidence/G15-3.md` | 2026-12-08 | CLI、小工具、开发测试；native provider 由组合根注入；非 native binary 必须显式说明。**真实模型的自适应过载链路已在 macOS amd64 实测**（`evidence/G15-3.md`）；**G18-3 已用真实浏览器 + 真实麦克风 + native provider 跑通 Embedded 的采集 / 传输 / 推理 / 事件 / Finish / 取消 / 资源回收**（`evidence/G18-3.md`），单线程下同一进程串行三轮 10 分钟会话已核对准入、分段覆盖和 RSS（`evidence/G00B-2L.md`）。发布级验收仍有 Worker 模式与签名、公证等缺口，状态保持「未验证」 |
| Worker | app + 子进程 | UDS（macOS / Linux）/ Named Pipe（Windows），长度前缀帧（4B BE 长度 + kind + payload）；stdio 仅开发/测试 | 未验证 | G13 → G14 → G16 | `evidence/G00C-3.md`、`evidence/G14-4.md`、`evidence/G15-4.md`、`evidence/G16-1.md` | 2026-12-08 | 桌面生产默认形态。Worker 独占模型与 lease 状态，v1 单 Worker 单 heavy slot，连接建立后校验对端凭证。macOS amd64 已实测 uid 拒绝路径，以及真实 stdio 进程的交接失败、回收、重启和 stderr 上报（**识别链路为 mock**）。Linux `SO_PEERCRED` 与 Windows 进程令牌 SID 待实测；**worker 模式回归整体仍未验证**。2026-12-10 主控实测（`evidence/G28-4.md`）：真实模型下 worker 模式过载拒绝与恢复在**单独复跑**中通过，但同一用例在**全量并行 native 跑**中超时失败，故状态仍保持「未验证」 |
| Daemon | 本地 `serve` + worker | 当前后端为 stdio + HTTP + WS | 未验证 | G17 → G19 | `evidence/G19-3B.md`、`evidence/G19-3C1A.md`、`evidence/G19-3C1B.md`、`evidence/G19-3C1C.md`、`evidence/G19-3C2A.md` | 2026-12-06 | macOS amd64 已用真实 CLI 与 Worker 进程验证回环就绪、鉴权、合成音频转写和 SIGTERM 关停；Embedded mock 已验证本地 TLS。**其中 `evidence/G19-3C1B.md` 自述 BLOCKED（验收覆盖不完整）**，Worker 完整模型状态、预算和加载仍不可用。后台部署、UDS / Named Pipe 及 native 推理待验证 |
| Server | `serve` + worker | 当前后端为 stdio + HTTP + WS | 未验证 | G17 → G19 → G27 | `evidence/G19-3D.md`、`evidence/G19-3D2.md` | 2026-12-06 | Debian 12 amd64 用户级 systemd 已通过单元校验、非 root 真 Worker、两个 HTTP 200 和停止回收冒烟；Linux amd64 scratch 容器已通过可信 TLS、非 root、只读根文件系统和启停冒烟。模型与 native provider、UDS / Named Pipe、其他 systemd 版本和基底及公网部署待验证 |
| Remote | 纯 Go client | HTTP / WS + token | 未验证 | G19 | `evidence/G19-1B.md`、`evidence/G19-1C2.md`、`evidence/G19-2A.md`、`evidence/G19-2B.md` | 2026-12-06 | HTTP 文件流、实时 WS 会话、归属生命周期取消及 `speech.Runtime` 适配通过回环测试（**证据自述 mock-only**）。已检查纯 Go 依赖树。真实模型与部署环境下的 TLS 待验证 |

Runtime 判定硬规则：

- Runtime 的 `已验证` 指「该形态的完整链路（采集 / 传输 / 推理 / 事件 / 取消 / 资源回收）在目标平台上跑通」，不是「单元测试通过」。
- Embedded 通过不代表 Worker 通过；两者各自有独立证据路径与验证任务。
- 旧版本文档中的 `部分验证（mock-only）` 一律折算为「未验证」，mock 范围保留在「已实测能力明细」的实测层级列与本表备注中。

### Runtime 判定明细（逐条证据引用）

- Web AudioWorklet 在 macOS amd64 的 Node v26.13.1 模拟环境通过 PCM16LE 逐样本校验、短尾 flush、取消和背压测试（`evidence/G18-3A.md`）。真实浏览器录音、缓冲区实际转移和 WebSocket 端到端链路由 G18-3 验证。
- 浏览器实时握手模块在 macOS amd64 的 Node v26.13.1 模拟环境通过同源票据、子协议、会话 UUID、超时及取消测试（`evidence/G18-3B.md`）。真实浏览器与服务端联调由 G18-3 验证。
- 浏览器实时会话控制在 macOS amd64 的 Node v26.13.1 模拟环境通过短尾帧顺序、Finish 与取消、背压、终态原文和连接清理测试（`evidence/G18-3C.md`）。真实麦克风和浏览器 WebSocket 链路由 G18-3 验证。
- 浏览器麦克风采集模块在 macOS amd64 的 Node v26.13.1 模拟环境通过 16 kHz 单声道音频图、静音、取消和资源回收测试（`evidence/G18-3D.md`）。浏览器权限、真实音频设备和页面联调由 G18-3 验证。
- 单次录音控制模块在 Node 模拟环境通过音频与连接交接、短尾排空、原文保留和失败回收测试（`evidence/G18-3E.md`）。真实浏览器采集与服务端联调由 G18-3 验证。
- 浏览器录音示例页通过 Node DOM 模拟测试，覆盖录音控制、离开页面时清理、迟到会话及原文安全渲染（`evidence/G18-3F.md`）。实际浏览器使用与麦克风权限已由 G18-3 在真实麦克风上实测（`evidence/G18-3.md`）。
- `serve --web-demo` 的回环限制、默认关闭、Host 校验与同源 HTTP/HTTPS 资源路由已通过本地 Go 测试（`evidence/G18-3G.md`）。浏览器端到端录音与权限行为已由 G18-3 实测（`evidence/G18-3.md`）。
- Chrome 152 使用合成音频和 mock provider 通过同源票据、实时录音、Finish、取消及重录冒烟。服务端终态原文、独立计算的校验摘要和页面显示逐字一致（`evidence/G18-3H.md`）。真实麦克风与 native 识别已由 G18-3 实测（`evidence/G18-3.md`）。
- Native VAD 闭合段的 `max_segment` 切分、绝对样本区间、短尾保留和非法区间报错已通过 pipeline 模拟测试。真实模型下的切分行为待验证（`evidence/G06-2.md`）。
- 自定义 Segmenter 已用纯 Go 复验跨越多个 `max_segment` 的语音帧。强制段与 Flush 尾段的范围和 PCM 连续，处理后的逻辑余量低于段长上限（`evidence/G15-3H.md`）。
- 单路预览版本状态已通过纯 Go 单元测试，覆盖片段替换、结束、取消和溢出。预览事件与最终转写的联动由 G15-2 验证（`evidence/G15-2A.md`）。
- 本地 Session 对 provisional partial 的默认关闭、修订顺序、取消和拥塞丢弃已通过纯 Go 与 race 验证，覆盖 final 原文与终态的交付（`evidence/G15-2B.md`）。
- 自定义分段器已验证有界预览前缀读取，包含 pre-roll、排除末尾静音；在自适应计划关闭预览时无数据。读取保持 final 样本边界与统计（`evidence/G15-2C.md`）。
- 调度器已通过纯 Go 与 race 测试验证 heavy 空闲准入。存在运行中或排队任务时，可选的空闲任务会收到可重试的 BACKPRESSURE，常规任务仍可排队执行（`evidence/G15-2D.md`）。
- Embedded 已用 mock provider 验证显式开启自定义分段的单次 raw partial，包括一秒上限、与 final 对应的片段 ID，以及预览忙或失败后仍能 Finish。默认关闭预览；实际分段为 native 时拒绝开启并清理该会话的资源（`evidence/G15-2E.md`、`evidence/G15-2F.md`、`evidence/G15-2G.md`）。
- macOS Intel 已用真实 SenseVoice INT8 与 Silero v4 在固定英文素材上验证自定义分段的 raw partial。一秒预览是同 ID final 的音频前缀，开关预览所得最终原文和片段一致。其他平台及实时性能门槛待验收（`evidence/G15-2.md`）。
- 麦克风的固定容量 PCM16 缓冲已在纯 Go 测试中验证零分配、并发环绕保序和溢出整块拒绝。设备回调和 `listen` 接线待 G11-1（`evidence/G11-1A.md`）。
- 麦克风 PCM 流已用纯 Go 测试验证等待中的读取可由音频、停止、设备丢失、溢出和调用方取消唤醒。正常停止排空已接收样本后返回 EOF，取消单次读取保留已接收样本。设备和权限等待 native 适配后实测（`evidence/G11-1B.md`）。
- 采集生命周期已用 fake 驱动验证设备回调、并发停止只释放一次、排空最后一帧和设备丢失。停止失败会向等待的读方报告不可用。实际设备回调与权限待验证（`evidence/G11-1C.md`）。
- malgo 设备适配在 macOS amd64 通过 Null 后端复验默认设备和指定设备 ID 的 PCM16 采集、停止及排空。无 CGO 的 stub 已在 macOS 和 OrbStack Ubuntu amd64 执行，Windows amd64 通过交叉编译。物理麦克风、权限和生产后端待验收（`evidence/G11-1D.md`）。
- `listen` 的音频泵已用测试替身验证 PCM16 连续偏移、停止后排空再 Finish、取消清理与终止错误传播。Intel macOS 内置麦克风和真实 SenseVoice/Silero 模型已验证说话停顿分段、Enter 后尾段保留、Ctrl-C 退出及重新打开设备。禁网进程中验证中英文、空 WAV 和缺失文件。未实测 TCC 拒绝、拔出设备和声卡样本守恒（`evidence/G11-1E.md`、`evidence/G11-1F.md`、`evidence/P1.md`）。
- 调度器的自适应负载快照已通过纯 Go 与 race 测试，覆盖重任务排队年龄、取消、超时、运行中音频量及上界。同一次加锁可确认重任务是否排空，覆盖零时长任务及取消后尚未退出的任务。产品准入恢复与真实模型策略仍待验收（`evidence/G15-3A.md`、`evidence/G15-3L.md`）。
- 自适应状态机已验证重任务排空后的单级恢复。满足最短停留及缓冲水位时，从 OVERLOADED 降到 DEGRADED，并记录 `idle_recovery`。恢复到 NORMAL 仍由完成段驱动。Pipeline 已用 mock provider 验证 SDK 会话的整帧重试与样本偏移；运行中的零时长重任务即使已取消，也要实际返回后才能触发恢复。产品入口待接线验收（`evidence/G15-3M.md`、`evidence/G15-3N.md`）。
- 根预算可在创建会话前读取全局音频利用率。纯 Go 测试验证根预算与会话读数一致，覆盖在途音频及 provider 副本预留、并发读写和零分配（`evidence/G15-3O.md`）。
- Embedded 的实时会话与文件转写共享自适应准入。测试替身验证高压下在模型加载前返回可重试的 `BACKPRESSURE`，排空且达到最短停留后恢复，禁用配置时跳过检查。默认配置下的中英文 native WAV 回归通过，真实过载和服务传输待验证（`evidence/G15-3P.md`）。
- Embedded 的可选注册表与日志已由准入和 Feed 共用。纯 Go 测试覆盖按真实状态切换计数、重复 Start 保留数据、失败 Start 与禁用配置不注册自适应指标；CLI 和管理员路由接线待验收（`evidence/G15-3Q.md`）。
- 调度器实例内的 Decode RTF 平滑值已接入 pipeline，以成功且未取消的同步 ASR 调用时间为分子，覆盖跨会话共享和失败无采样的纯 Go 测试。原生模型实测及阈值校准仍待验证（`evidence/G15-3B.md`、`evidence/G15-3D.md`）。
- 自适应状态机的资源压力观察已通过纯 Go 与 race 测试。积压时长、排队年龄或缓冲利用率超出水位时可立即升档，恢复仍由完成段驱动。产品路径联动待 G15-3 验证（`evidence/G15-3C.md`）。
- 会话侧读取全局音频预算利用率已通过纯 Go 与 race 测试，覆盖跨会话、全局预留、in-flight 与 provider copy，读取无额外内存分配。自适应状态机接线待验证（`evidence/G15-3E.md`）。
- Pipeline 已以显式注入方式验证自适应观测和自定义切片，在 VAD 前按整块确定状态，在成功解码后采集 RTF 及压力。过载时两种 VAD 路径都在消费前整块拒绝，状态恢复后可原样重试。已准入音频可以在过载期间 Finish。DEGRADED 的短停顿合并使用自定义切片，native 路径仍由 VAD 决定边界。生产运行时启用和真实模型验收待后续（`evidence/G15-3F.md`、`evidence/G15-3G.md`、`evidence/G15-3I.md`）。
- 可选的自适应状态指标已通过调度器纯 Go、race 和 Prometheus 文本验证，覆盖真实切换、恢复和并发计数。生产运行时尚未接入该注册表（`evidence/G15-3J.md`）。
- Pipeline 的可选结构化日志已通过 mock 与 race 测试，覆盖过载升档、重复拒绝和已准入音频解码后的恢复。日志字段限于起止状态和切换原因，生产运行时尚未接入（`evidence/G15-3K.md`）。
- 模型 Store 的导入、删除和共享读取在 macOS amd64 使用同一个版本文件锁。已验证多个共享持有者可并存，最后一个释放前删除受阻，以及超时和取消的错误码。Windows 仅通过交叉编译（`evidence/G12-5E.md`、`evidence/G12-5F.md`）。
- Embedded 的缓存模型加载在共享版本锁内校验文件，并持锁直至模型 `Close` 返回。macOS amd64 和 OrbStack Ubuntu amd64 已用真实临时 Store 和 mock provider 验证加载、驻留及关闭期间的删除互斥，以及关闭后允许删除。macOS 已用独立进程持锁验证 `models remove` 拒绝活动版本，并在锁释放后成功删除。原生模型链路待验证（`evidence/G12-5G.md`、`evidence/G12-5H.md`、`evidence/G12-5.md`）。
- `voxkite status` 已验证回环 HTTP/HTTPS 的 liveness/readiness、证书校验、超时、重定向拒绝和退出码（`evidence/G19-3C2B.md`）。
- macOS amd64 的用户级 LaunchAgent 已用真实前台 CLI、Worker 及 mock providers 验证启动、就绪、bootout 和进程回收（`evidence/G19-3D1.md`）。
- Remote 的纯 Go 约束是硬约束：不满足即 `阻塞`，不降级为「尽力而为」。

---

## 已实测能力明细（证据索引）

本节把 `voxkite/evidence/` 下**全部** evidence 文件登记为矩阵行，逐条给出：能力 / 平台 / 状态 / 实测层级 / evidence 路径 / 日期 / 是否经主控独立复跑。

读法：

- 本节是**测量索引**，不是能力承诺；对外承诺仍以 Model / Provider / Platform / Runtime 四张主表为准。
- 「状态」列判定的是**该行「能力」列所述范围**是否被真实执行：证据自述 mock-only、BLOCKED、仅交叉编译、仅文档的，一律「未验证」；evidence 明确记录 `UNSUPPORTED` 的记「不支持」。
- 「实测层级」列说明这一行的结论由什么驱动：真实模型 / 真实进程 / 纯 Go 测试 / mock-fake 驱动 / Node 模拟环境 / Chrome + mock provider / 纯 Go 测试（仅交叉编译）/ 无 native 构建。
- 「主控独立复跑」为「是」表示该 evidence 记录了主控独立复跑或复算，而不是只有开发 Agent 自述。

| 能力 | 平台 | 状态 | 实测层级 | evidence 路径 | 日期 | 主控独立复跑 | 备注 |
|---|---|---|---|---|---|---|---|
| 机器、工具链、sherpa-onnx-go 版本与最小构建 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00A-1.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 官方 SenseVoice INT8 与 Silero VAD 模型的下载、校验与许可 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00A-2.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| VAD API 能力实测 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00A-3.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| Orca 参考与 Go toolchain | macOS amd64 | 已验证 | 真实模型 | `evidence/G00A-4.md` | 2026-12-05 | 否 | 实测层级：真实模型 |
| 麦克风采集库选型与最小验证 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00A-5.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| Kokoro TTS 最小 API、voice、采样率与许可 | macOS amd64 | 已验证 | 真实模型 | `evidence/G00A-6.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| 基准采集脚本的单测（模拟进程、环境、参数，失败时不输出部分报告） | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-1.md` | 2026-12-07 | 是 | 实测层级：真实模型 |
| Single synchronous Decode timing and RTF calculation, with validation before timing and provider result/error | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1A.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| 实现客户端 Finish 至收到 session.completed 的单次计时。测试使用脚本化 Runtime/Session 和确定性时钟；没有保存音频或转写文本。 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G00B-1B.md` | 2026-12-06 | 否 | benchmark 采集入口为 mock-only；实测层级：mock/fake 驱动 |
| SenseVoice 单段 Decode native benchmark | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-1C.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| native Embedded Finish benchmark | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-1D.md` | 2026-12-06 | 是 | 实测层级：真实模型 |
| Native embedded session decode timing | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1E.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| process resource sampling | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G00B-1F.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Scenario A first result | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1G.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| Embedded idle resources | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1H.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| Benchmark sample aggregation (count / min / P50 / P95 / max) | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G00B-1I.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 基准样本按指标名与 cold/warm 分组的私有聚合 helper | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1J.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| warm session collection | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-1K.md` | 2026-12-07 | 是 | 实测层级：真实模型 |
| 单次基准运行 JSON 报告（运行配置、原始样本顺序、分组摘要、写入错误） | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G00B-1L.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| warm session JSON report | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1M.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| warm offline decode collection | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1N.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| first-result collection | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1O.md` | 2026-12-07 | 否 | 实测层级：纯 Go 测试 |
| active process resources | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-1P.md` | 2026-12-07 | 否 | 实测层级：纯 Go 测试 |
| 预热 Embedded 空闲资源采集 | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-1Q.md` | 2026-12-07 | 是 | 实测层级：真实模型 |
| Intel Mac 基线实测与阈值评审 | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-2.md` | 2026-12-08 | 否 | 实测层级：真实模型。**空闲 CPU「未达标（P50 5.54 %）」的结论已被 `evidence/G00B-2J.md` 推翻**：旧 `ps` 口径把采集器 fork `ps` 的开销记在被测进程上，新口径 p95 约 0.18 %；该行其余基线项不受影响 |
| 采集前建立独立临时 Python 校验器：要求五个具名入口及顺序、不同 run ID、平台和模型元数据、12 个明确的 (metric, warm) 组与样本数、有限非负原始值、最近秩摘要、资源峰值和末次 RSS， | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-2A.md` | 2026-12-07 | 是 | 首轮 BLOCKED，后续恢复执行并产出 JSON/CSV；ADR 记录主控独立复跑；实测层级：真实模型 |
| IPC 往返基准证据 | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-2B.md` | 2026-12-07 | 是 | 实测层级：真实模型 |
| 子进程 IPC 往返基准 | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-2C.md` | 2026-12-07 | 是 | 实测层级：真实模型 |
| 五秒 warm Decode 采集 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-2D.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| Intel Mac 五秒 warm Decode | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-2E.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| Intel macOS 子进程 transport 重复对照 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-2F.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| Validation after implementation: | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G00B-2G.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| paced long-session collection | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00B-2H.md` | 2026-12-07 | 否 | 实测层级：纯 Go 测试 |
| SenseVoice 2 秒和 5 秒波形缓冲的峰值与释放路径（`provider_copy_factor` 校准） | macOS amd64 | 已验证 | 真实模型（native 分配日志与 LLDB） | `evidence/G00B-2I.md` | 2026-12-10 | 是 | 锁定 SenseVoice INT8 和单线程。按地址配对两份完整波形、Fbank 尾部和加窗缓冲的申请与释放。含尾部的波形峰值为 257,280 B（2.0100 倍）和 641,280 B（2.0040 倍）；另含加窗工作区时为 259,328 B 和 643,328 B。结论仅覆盖这两段输入和当前 native 库。 |
| 空闲 CPU 长窗口采集口径修正（无 fork `getrusage`）与本机真实模型复测 | macOS amd64 | 已验证 | 真实模型 | `evidence/G00B-2J.md` | 2026-12-10 | 是 | 新增无 fork 的 `getrusage(RUSAGE_SELF)` 采集路径与 7×30 s 长窗口测量（逐窗口断言模型驻留；模型空闲超时只在 benchmark 侧固定为 1 h，产品默认 180 s 未改）；真实 sensevoice-int8 + silero-vad 驻留下原始值 p50 0.167 %、p95 0.183 %（Agent 轮），主控独立复跑 p50 0.163 %、p95 0.180 %；同进程旧 `ps` 口径 p50 5.93–6.18 %，差 5.77–6.01 个百分点 → **G00B-2 的「空闲 CPU 5.54 % 未达标」基本是采集器 fork 开销，该结论回退**；3 % 门槛数值未改，新口径下 p95 远低于门槛。主控独立复跑 gofmt / vet / test / -race、合并后根 make check（76 ok）、原始 JSON 逐值复算、注入 4 处（其中 2 处由主控补测试钉住，提交 02a9a9c）并独立复跑长窗口采集（PASS 535.57 s）。未验证：重复实验、TTS / LLM 驻留组合、跨进程采集（`proc_info` EPERM / `sysctl` 缺 API）；实测层级：真实模型 |
| 打包检查脚本（scripts/check-native-bundle.sh） | macOS amd64 | 已验证 | 真实模型 | `evidence/G00C-1.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| 进程卫生：native 日志重定向与日志有界 | macOS amd64 | 已验证 | 真实模型 | `evidence/G00C-2.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| UDS 对端凭证最小验证（LOCAL_PEERCRED / getpeereid） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G00C-3.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| wire Envelope、命令/事件常量、Event↔Envelope 映射与契约一致性测试 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G02-3.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| PCM16↔float32 转换、立体声 downmix 与 AudioFrame 解码 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G03-1.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| WAV 流式解析（RIFF/fmt/data、未知 chunk、仅 PCM16、时长上限、不整体物化） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G03-2.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| WAV 写入（可 seek 回填头 / 不可 seek 流式头） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G03-3.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 流式重采样（windowed-sinc；8/16/44.1/48 kHz；分块输出逐位一致） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G03-4.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 有界 ring（不覆盖、ErrRingFull、FIFO、Peek/Discard） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G03-5.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| mock ASR provider/model（确定性文本、延迟、错误脚本、调用计数） | macOS amd64 | 已验证 | 真实模型 | `evidence/G04-1.md` | 2026-12-05 | 否 | 实测层级：真实模型 |
| mock VAD 三种能力形态 + 脚本化帧/段 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G04-2.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| mock TTS、mock Rewriter、FakeClock | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G04-3.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 通用 contract suite（可对任意 speech.Runtime 复用） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G04-4.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| SenseVoice native adapter（build tag native）：加载、offline decode、warmup、copy factor 钩子 | macOS amd64 | 已验证 | 真实模型 | `evidence/G05-1.md` | 2026-12-06 | 否 | native build tag + 真实 SenseVoice 模型；实测层级：真实模型 |
| 非 native stub：providers/sherpa 在没有 native 支持的构建下全部 ASR 能力返回 UNSUPPORTED | macOS amd64 | 不支持 | 无 native 构建 | `evidence/G05-2.md` | 2026-12-06 | 否 | 无 native 支持的构建下 providers/sherpa 的全部 ASR 能力返回 UNSUPPORTED；实测层级：无 native 构建 |
| custom segmenter 状态机（pre-roll、min_speech、silence_end、max_segment、flush、样本守恒） | macOS amd64 | 已验证 | 真实模型 | `evidence/G06-1.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| Feed and Flush now share the native segment drain. Speech ranges are checked for invalid offsets, overflow, ov | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G06-2.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| sherpa Silero VAD native adapter 与 stub | macOS amd64 | 已验证 | 真实模型 | `evidence/G06-3.md` | 2026-12-06 | 否 | native 侧用真实 Silero 模型跑通；实测层级：真实模型 |
| 把 Silero VAD 接进组合根 | macOS amd64 | 已验证 | 真实模型 | `evidence/G06-4.md` | 2026-12-06 | 否 | native 侧用真实 Silero 模型跑通组合根；实测层级：真实模型 |
| 配置 schema、默认值、校验、加载与点号键覆盖 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G07-1.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 模型空闲超时出厂默认值 30 min（`resources.model_idle_timeout`） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G07-1A.md` | 2026-12-10 | 是 | 维护者裁决把默认值从 180 s 改为 30 min，`Default()` 与随附 `configs/eco.yaml` 同步修改（`TestDefaultMatchesEcoYAML` 要求两者逐字段相等）；新测试 `TestDefaultModelIdleTimeout` 用 `time.Duration` 精确钉住两处均为 30 min；配置键、yaml tag、校验规则（> 0）与其它默认值未改，基准里显式的 1 h 固定值未改。主控独立复跑 gofmt / vet / test / -race，注入两处（代码默认回退 180 s、eco.yaml 回退 180 s）均抓到 FAIL；合并后根 make check（76 ok、0 FAIL）。**与冻结设计稿的偏差**：`Voxkite-design/configs/eco.yaml` 与 `Voxkite-design/docs/SCHEDULER.md` 仍写 180 s（见 ADR 0001-CA）；未跑 native 与端到端驻留复测；实测层级：纯 Go 测试 |
| 音频预算与 BufferLease：原子预留、分类记账、每会话上限、provider_copy_factor | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G07-2.md` | 2026-12-05 | 是 | 实测层级：纯 Go 测试 |
| 三通道调度器：heavy 单 slot、light、control、优先级 + 公平轮转 + 老化、排队取消 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G07-3.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 动态超时计算（queue_wait / decode / finish_drain / model_load / warmup） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G07-4.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 自适应三态状态机（NORMAL / DEGRADED / OVERLOADED、min_dwell、recover_consecutive） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G07-5.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 指标注册表、Prometheus 导出与进程采样器 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G07-6.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| session actor（状态机、事件序号、Feed 原子准入、终态 exactly once、slow consumer） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G08-1.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| pipeline 编排（VAD 分段 → 调度解码 → 顺序提交 → raw 组装 → Finish drain；assessment 策略） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G08-2.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| raw 拼接（按语言与标点的确定性拼接；raw 不可变） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G09-1.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 确定性 normalize（空白、口头禅；数字与否定不动） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G09-2.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| 词典（作用域、最长匹配、冲突检测） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G09-3.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| UTF-8 diff（raw 与 normalized 的差异，用于审计） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G09-4.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| assessment 策略（强制 raw；normalizer/rewriter 零调用断言） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G09-5.md` | 2026-12-05 | 否 | 实测层级：纯 Go 测试 |
| embedded runtime（组合 provider / model lifecycle / scheduler / session，实现 speech.Runtime） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G10-1.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| CLI（transcribe / doctor、JSON 与 plain 输出、错误 exit code、--purpose assessment） | macOS amd64 | 已验证 | 真实模型 | `evidence/G10-2.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| examples/transcribe（最小可运行示例） | macOS amd64 | 已验证 | 真实模型 | `evidence/G10-3.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| PCM16 FIFO | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G11-1A.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| capture stream lifecycle | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G11-1B.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 采集生命周期证据 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G11-1C.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| microphone device layer | macOS amd64 + Linux amd64（OrbStack Ubuntu 容器） | 未验证 | mock/fake 驱动 | `evidence/G11-1D.md` | 2026-12-07 | 是 | Null 后端复验；真实物理麦克风未验收；实测层级：mock/fake 驱动 |
| 环境：Darwin x86_64，go1.27.4 darwin/amd64；基线 7fa234f。设备与会话均为 fake，未运行真实录音、native 模型或 P1 真机验收。回滚：revert 本任务提交。 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G11-1E.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| listen command | macOS amd64 + Windows/Linux 仅交叉编译 | 未验证 | mock/fake 驱动 | `evidence/G11-1F.md` | 2026-12-07 | 是 | 证据自述 mock-only；Windows/Linux 仅交叉编译；实测层级：mock/fake 驱动 |
| Intel macOS 真机验收指南 | macOS amd64 | 未验证 | 验收指南 + CLI 冒烟 | `evidence/G11-1G.md` | 2026-12-07 | 是 | 任务本身是验收指南；真实麦克风真机验收未执行；实测层级：验收指南 + CLI 冒烟 |
| 模型 catalog 与 manifest：字段 schema、许可与 verification 门禁、JSON 校验 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G12-1.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| 模型 store：import / verify / remove、原子 staging、路径穿越与 symlink 防护、跨进程锁 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G12-2.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| 模型生命周期：状态机、singleflight 加载、引用计数 lease、空闲卸载、加载失败回退 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G12-3.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| 受信下载：HTTP(S)、checksum 校验、staging 安装、取消清理、并发去重 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G12-4.md` | 2026-12-06 | 否 | 下载客户端对本地测试服务器；外部模型源未验证；实测层级：mock/fake 驱动 |
| local models remove | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G12-5.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| local models list and verify | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G12-5A.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| local models pull | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G12-5B.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| local model import | macOS amd64 | 已验证 | 真实模型 | `evidence/G12-5C.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| 通过 HTTP 管理接口的模型 load/unload 与操作状态 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G12-5D.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Store.Remove now holds the version lock through the activity callback and deletion, and checks cancellation af | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G12-5E.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| shared model version lock | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G12-5F.md` | 2026-12-07 | 否 | 实测层级：纯 Go 测试 |
| Manager load guard | macOS amd64 + Linux amd64（OrbStack Ubuntu 容器） | 已验证 | 真实模型 | `evidence/G12-5G.md` | 2026-12-07 | 是 | 实测层级：真实模型 |
| Embedded cache load guard | macOS amd64 + Linux amd64（OrbStack Ubuntu 容器） | 未验证 | mock/fake 驱动 | `evidence/G12-5H.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| IPC framing：长度前缀帧格式与有界发送队列 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G13-1.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| Transport：uds / namedpipe / stdio、对端凭证校验、socket 权限与路径长度回退 | macOS amd64（uds/stdio 实测）+ Windows/Linux 仅交叉编译 | 已验证 | 真实传输 + 交叉编译 | `evidence/G13-2.md` | 2026-12-06 | 否 | uds/stdio 在 macOS amd64 实测；Windows named pipe 仅交叉编译；实测层级：真实传输 + 交叉编译 |
| workerhost：IPC router → embedded runtime、control 通道、heartbeat、request map | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G13-3.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| cmd/voxkite-worker：worker 进程入口（stdio 传输、native 日志重定向、组合根） | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G13-4.md` | 2026-12-06 | 否 | worker 进程入口为 mock-only；实测层级：mock/fake 驱动 |
| Worker 在排空音频后完成会话 | macOS amd64 | 未验证 | 真实进程 + mock ASR | `evidence/G13-5.md` | 2026-12-06 | 否 | 真实 worker 进程，但识别链路为 mock；worker 模式回归整体未验证；实测层级：真实进程 + mock ASR |
| UDS frame test synchronization | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G13-6.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| Supervisor：进程生命周期、watchdog、退避重启与熔断、pending 终结、generation fence、优雅关闭 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G14-1.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| worker runtime adapter：worker 侧的 speech.Runtime 适配器（IPC 客户端层） | macOS amd64 | 已验证 | 真实模型 | `evidence/G14-2.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| 把 Runtime 接到 Supervisor 已握手好的连接（单一读者接缝） | macOS amd64 | 已验证 | 真实模型 | `evidence/G14-3.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| Worker 交接失败恢复与 stderr 上报 | macOS amd64 | 已验证 | 真实模型 | `evidence/G14-4.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| 缺模型时 NewSession 返回带类型的 nil | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G14-5.md` | 2026-12-08 | 否 | 实测层级：纯 Go 测试 |
| 自适应切片接入：调度器三态 → segmenter 参数；积压有界 | macOS amd64 | 已验证 | 真实模型 | `evidence/G15-1.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| native custom preview smoke | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G15-2.md` | 2026-12-07 | 否 | 实测层级：纯 Go 测试 |
| 单路 preview revision 状态 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G15-2A.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| local partial event delivery | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-2B.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| preview prefix | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-2C.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| IdleOnly is restricted to heavy tasks. Admission checks the running slot and heavy queue under the scheduler l | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-2D.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 实现 pipeline 私有单次预览：先预留 pending 再复制，调度 heavy idle-only，运行期间预留 in-flight 与 provider copy，取消及超时后丢弃结果， | macOS amd64 | 已验证 | 真实模型 | `evidence/G15-2E.md` | 2026-12-07 | 是 | 实测层级：真实模型 |
| custom segmentation preview | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-2F.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| embedded preview opt-in | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-2G.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 自适应过载在产品面（cmd/voxkite、server/httpapi、server/ws）的接线与真实模型验收 | macOS amd64 | 已验证 | 真实模型 | `evidence/G15-3.md` | 2026-12-08 | 否 | 实测层级：真实模型 |
| adaptive load snapshot | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3A.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Decode RTF EWMA | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3B.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 资源压力观察（积压时长、排队年龄、缓冲利用率）触发自适应升档 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3C.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 环境：Darwin x86_64，go1.27.4；基线 fa6f1323cb045b029d1fdb11a5c65fac5789ea3e。依赖 G15-3B、G08-2 按派发任务已验收。 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3D.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 全局音频预算占用率 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3E.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 变更范围：internal/pipeline/pipeline.go 和 internal/pipeline/adaptive_observation_test.go，以及本证据文件。 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3F.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 显式注入 Adaptive 时，Audio 在现有输入解码和本地在途上限检查后复用一次压力观察的结果；OVERLOADED 在设置基准、调用 VAD 或改变音频状态之前返回可重试 BACKPRESSURE。 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3G.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 长帧强制切分 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3H.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 环境 Darwin x86_64，Go 1.27.4；基线 8a6d94a23b5b866037eff4ca31fa8c05f22a2e62。硬依赖由主控确认已验收。 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3I.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 自适应状态指标 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3J.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Base: 93d9cff; G15-3F (be9eca2) and G15-3J (629d085) are ancestors. Environment: Darwin x86_64, go1.27.4. | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3K.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 调度器负载快照（待处理音频、排队年龄、heavy 占用） | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3L.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| idle overload recovery | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G15-3M.md` | 2026-12-07 | 否 | 实测层级：纯 Go 测试 |
| 环境：darwin/amd64，Go 1.27.4；基线 7fa234f8bba45659ace54281abd4529d0abcbfca。 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3N.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 全局音频预算占用率读取 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G15-3O.md` | 2026-12-07 | 是 | 实测层级：纯 Go 测试 |
| Embedded adaptive admission | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3P.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Embedded adaptive telemetry | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3Q.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Serve Embedded adaptive telemetry | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3R.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| adaptive service loopback | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G15-3S.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| worker 模式自适应过载验收与子进程侧状态日志 | macOS amd64 | 未验证 | 真实进程 + mock ASR | `evidence/G15-4.md` | 2026-12-08 | 否 | 主控复跑部分用例；worker 模式回归整体未验证；实测层级：真实进程 + mock ASR |
| Worker P2 gate：真实 worker 二进制的集成测试 | macOS amd64 | 未验证 | 真实进程 + mock ASR | `evidence/G16-1.md` | 2026-12-06 | 否 | 真实进程 + 真实 stdio 管道，识别链路 mock-only；worker 模式回归整体未验证；实测层级：真实进程 + mock ASR |
| HTTP 中间件层：Host 校验（421）、Origin 语义、bearer scope、body 限制（413）、request ID、日志脱敏 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G17-1.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| REST transcriptions 端点：multipart 流式上传、json/text/voxkite_verbose、assessment 策略、错误映射 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G17-2.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| OpenAI SDK WAV 转写 `/openai/v1/audio/transcriptions` | macOS amd64 | 已验证 | Python 1.109.1、SenseVoice、Silero，Embedded 与 Worker | `evidence/S13-01.md`、`evidence/S13-08.md` | 2026-12-27 | 是 | 16 kHz 单声道 PCM16 WAV，JSON/text。SenseVoice 接受 stream=false，拒绝 stream=true |
| OpenAI WAV 增量 SSE | macOS amd64 | 已验证 | Embedded、Zipformer、Python 1.109.1、Node 5.23.2、Go v3.16.0 | `evidence/S13-08.md` | 2026-12-27 | 是 | stream=true，默认或 json 格式。先接收完整 WAV，再增量返回已确认分段 |
| OpenAI 实时转写 `/openai/v1/realtime` | macOS amd64 | 已验证 | Embedded、Zipformer、Python 1.109.1、websockets 15.0.1 | `evidence/S13-09.md` | 2026-12-27 | 是 | 24 kHz 单声道 PCM16，单连接手动提交一次，提交后返回确认分段和最终稿。未实现自动轮次检测与对话 |
| OpenAI SDK 模型发现和标准错误 `/openai/v1/models` | macOS amd64 | 已验证 | 官方 Python SDK，实际模型查询后完成 Embedded 和 Worker 转写 | `evidence/S13-02.md` | 2026-12-11 | 否 | 安装模型可见性、错误及原生格式 |
| OpenAI SDK 语音合成 `/openai/v1/audio/speech` | macOS amd64 | 已验证 | 官方 Python SDK、本机 Embedded Kokoro | `evidence/S13-04.md` | 2026-12-11 | 否 | 显式 WAV 或 24 kHz 单声道 PCM16。Worker 和 MP3 返回 422。 |
| OpenAI SDK Embedding `/openai/v1/embeddings` | macOS amd64 | 已验证 | 官方 Python 1.109.1、Node 5.23.2，Embedded Qwen Q8 | `evidence/S13-05.md`、`evidence/S13-07E.md` | 2026-12-11 | 否 | float/base64、真实 usage、仅 1024 维 |
| OpenAI Audio 与 Models 多语言 SDK 验收 | macOS amd64 | 已验证 | 固定 Python、Node.js、Go SDK 和本机 native Serve | `evidence/S13-07.md` | 2026-12-11 | 否 | Embedded 和 Worker 查模型并转写；Embedded 真 Kokoro 合成 |
| Before implementation: cd voxkite && go test -count=1 -race ./server/httpapi/... exited 1, FAIL github.com/ipa | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G17-3A.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| 只读模型清单与驻留状态管理端点（注入 catalog 与状态回调） | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G17-3B1.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| model administration | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G17-3B2.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Changes: server/httpapi/resources.go projects budget and metric snapshots into the OpenAPI response, protects | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G17-3C.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| liveness / readiness / 管理员 Prometheus 指标端点 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G17-4A.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| 文本规范化 HTTP handler 与契约测试 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G17-4B.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| WebSocket 一次性 ticket：签发、SHA-256 摘要、30s 有效期、原子消费、子协议只回显 voxkite.v1 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G18-1.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| WebSocket 一次性票据签发 handler 与 HTTP 测试 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G18-2A.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| gofmt -w voxkite/server/ws/wire.go voxkite/server/ws/wire_test.go exited 0. | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G18-2B.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| realtime WebSocket handler | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G18-2C.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| WebSocket 会话循环（create / finish / 取消 / 清理）与回环测试 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G18-2D.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| AudioWorklet processor emits 16 kHz mono PCM16LE frames of 320 samples, transfers buffers, retains partial fra | macOS amd64（Node v26.13.1 模拟环境） | 未验证 | Node 模拟环境 | `evidence/G18-3A.md` | 2026-12-06 | 否 | 浏览器 AudioWorklet 仅在 Node 模拟环境验证；实测层级：Node 模拟环境 |
| Commands run from repository root: | macOS amd64（Node v26.13.1 模拟环境） | 未验证 | Node 模拟环境 | `evidence/G18-3B.md` | 2026-12-06 | 否 | 浏览器实时握手仅在 Node 模拟环境验证；实测层级：Node 模拟环境 |
| Validation from repository root: | macOS amd64（Node v26.13.1 模拟环境） | 未验证 | Node 模拟环境 | `evidence/G18-3C.md` | 2026-12-07 | 否 | 浏览器实时会话控制仅在 Node 模拟环境验证；实测层级：Node 模拟环境 |
| prepareMicrophone({ signal } = {}) is an async export that returns { port, start, close }. | macOS amd64（Node v26.13.1 模拟环境） | 未验证 | Node 模拟环境 | `evidence/G18-3D.md` | 2026-12-07 | 是 | 浏览器麦克风采集仅在 Node 模拟环境验证；实测层级：Node 模拟环境 |
| 2026-12-07; Darwin x86_64; Node v26.13.1; go1.27.4 darwin/amd64. | macOS amd64（Node v26.13.1 模拟环境） | 未验证 | Node 模拟环境 | `evidence/G18-3E.md` | 2026-12-07 | 是 | 单次录音控制仅在 Node 模拟环境验证；实测层级：Node 模拟环境 |
| Static recording demo with injectable controller dependencies and Node DOM mocks. The token is cleared from th | macOS amd64（Node v26.13.1 模拟环境） | 未验证 | Node 模拟环境 | `evidence/G18-3F.md` | 2026-12-07 | 是 | 录音示例页仅在 Node DOM 模拟环境验证；实测层级：Node 模拟环境 |
| Changed: cmd/voxkite/serve.go, cmd/voxkite/serve_test.go, examples/web/assets.go, examples/web/assets_test.go, | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G18-3G.md` | 2026-12-07 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| browser smoke with synthetic audio and mock providers | macOS amd64（Chrome 152 + mock provider） | 未验证 | Chrome + mock provider | `evidence/G18-3H.md` | 2026-12-07 | 是 | Chrome 152 + 合成音频 + mock provider；真实麦克风权限未验收；实测层级：Chrome + mock provider |
| Web 录音示例的真实麦克风与 native 识别端到端（握手 / Finish / 取消 / 离开页面清理） | macOS amd64（Chrome 158 + 内置麦克风 + sherpa / silero，Embedded） | 已验证 | 真实麦克风 + native provider | `evidence/G18-3.md` | 2026-12-10 | 是 | 主控直接执行并复跑（含两次冷启动）；站点权限在自动化 Chrome 中自行由 prompt 变为 granted，未观察到人工点击；空气耦合使转写与源文本不逐字一致；worker 模式、WS 增量路径、TCC 拒绝路径未验证；另有一次维护者真人说话会话（36.4 s、5 段中英混说，转写经维护者确认与实际所说一致） |
| 纯 Go HTTP 模型目录客户端（catalog 查询，含 TLS 测试服务器） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G19-1A.md` | 2026-12-06 | 是 | 实测层级：纯 Go 测试 |
| 流式 multipart 转写客户端与有界 verbose 响应校验 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G19-1B.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Verification after implementation: | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G19-1C1.md` | 2026-12-06 | 是 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 客户端已准入帧与发送偏移的记账 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G19-1C2.md` | 2026-12-06 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| After implementation: cd voxkite && CGO_ENABLED=0 go test -count=1 ./pkg/client/... exited 0: ok github.com/ip | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G19-2A.md` | 2026-12-06 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| remote Runtime | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G19-2B.md` | 2026-12-06 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 凭据 owner 权限、并发创建与 scope 分离 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G19-3A.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| HTTP/WS 的 Host、scope、Origin、上传限制与票据重放拒绝 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G19-3B.md` | 2026-12-06 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Embedded Runtime 的 readiness、真实预算快照与模型状态/加载/卸载 | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G19-3C1A.md` | 2026-12-06 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Changes: runtime/worker/service.go, runtime/worker/service_test.go, this evidence file. The service owns the s | macOS amd64 | 未验证 | BLOCKED | `evidence/G19-3C1B.md` | 2026-12-06 | 否 | 证据自述 BLOCKED（验收覆盖不完整）；实测层级：BLOCKED |
| implementation evidence | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G19-3C1C.md` | 2026-12-06 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 前台 serve 接入既有运行时、handler 与凭据机制；默认 Worker 使用 stdio。可信反向代理可连接 loopback，服务不信任 X-Forwarded-*。 | macOS amd64 | 已验证 | 真实模型 | `evidence/G19-3C2A.md` | 2026-12-06 | 是 | 实测层级：真实模型 |
| 只读 CLI 健康与就绪探针（回环 HTTP / HTTPS） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G19-3C2B.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| 2026-12-06，Darwin 25.6.0 x86_64；本任务仅新增用户级 systemd 样例和本文。G19-3C2A/B、G19-3D1/2 的已验收状态由任务书提供。 | Linux amd64（Debian 12 容器） | 已验证 | 真实模型 | `evidence/G19-3D.md` | 2026-12-06 | 是 | 实测层级：真实模型 |
| plutil -lint voxkite/deployments/launchd/io.voxkite.serve.plist: exit 0, OK. | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G19-3D1.md` | 2026-12-06 | 否 | 实测层级：纯 Go 测试 |
| 2026-12-06；宿主 Darwin x86_64，Go 1.27.4，Docker context orbstack，daemon linux/amd64。G19-3C2A/B 的验收状态由派发任务给出。 | Linux amd64（Debian 12 容器） | 已验证 | 真实模型 | `evidence/G19-3D2.md` | 2026-12-06 | 否 | 实测层级：真实模型 |
| LLM 候选模型预取与 llama.cpp Runtime 获取（主控直做） | macOS amd64 | 已验证 | 真实制品 | `evidence/G20-0.md` | 2026-12-08 | 否 | 模型制品下载、SHA-256、来源与许可副本已核；生产默认模型未裁决；实测层级：真实制品 |
| 三模型 Benchmark（本地 LLM 纠错质量与性能实测） | macOS amd64 | 已验证 | 真实制品 | `evidence/G20-3.md` | 2026-12-09 | 否 | 三候选 × 两线程配置真实跑完，原始结果入库；生产默认模型未裁决；实测层级：真实制品 |
| Embedded Runtime Kokoro native acceptance | macOS amd64 | 已验证 | 真实模型 | `evidence/G23-1.md` | 2026-12-07 | 否 | native Kokoro 真实模型验收；实测层级：真实模型 |
| Kokoro 能力与纯 Go stub | macOS amd64 | 不支持 | 无 native 构建 | `evidence/G23-1A.md` | 2026-12-07 | 否 | 纯 Go stub 下 Kokoro provider 返回 UNSUPPORTED（该构建下不支持）；实测层级：无 native 构建 |
| Kokoro native loader | macOS amd64 | 已验证 | 真实模型 | `evidence/G23-1B.md` | 2026-12-07 | 否 | native Kokoro 真实模型加载与句柄生命周期；实测层级：真实模型 |
| Kokoro private lexicon | macOS amd64 | 已验证 | 真实模型 | `evidence/G23-1C.md` | 2026-12-07 | 是 | 实测层级：真实模型 |
| Kokoro text to phoneme tokens | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G23-1D.md` | 2026-12-07 | 否 | 实测层级：纯 Go 测试 |
| native Kokoro TTS | macOS amd64 | 已验证 | 真实模型 | `evidence/G23-1E.md` | 2026-12-07 | 否 | native Kokoro 真实生成；实测层级：真实模型 |
| Embedded TTS lifecycle | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G23-1F.md` | 2026-12-07 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| 长文本分段顺序合成编排器（internal/pipeline） | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G24-1.md` | 2026-12-07 | 否 | 仅 fake provider，未接触真实模型；实测层级：mock/fake 驱动 |
| 长文本分段（纯 Go internal/pipeline） | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G24-1A.md` | 2026-12-07 | 否 | 实测层级：纯 Go 测试 |
| REST POST /v1/audio/speech（server/httpapi + pipeline 适配器） | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G24-2.md` | 2026-12-08 | 否 | 证据自述 mock-only；实测层级：mock/fake 驱动 |
| Kokoro TTS model catalog entry | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G24-3A.md` | 2026-12-08 | 否 | 实测层级：纯 Go 测试 |
| TTS provider in the CLI, voxkite speak, and tts.enabled at the speech endpoint | macOS amd64 | 已验证 | 真实模型 | `evidence/G24-3B.md` | 2026-12-08 | 否 | 单元测试为 mock，真实 Kokoro 验收通过；实测层级：真实模型 |
| voxkite speak 走分块合成管线 | macOS amd64 | 已验证 | 真实模型 | `evidence/G24-3C.md` | 2026-12-08 | 否 | 实测层级：真实模型 |
| 新增 voxkite/internal/pipeline/online.go：online pipeline（raw 模式）， | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G25-1.md` | 2026-12-08 | 否 | 本机无 Zipformer 在线模型，provider 交互全由 fake 驱动；实测层级：mock/fake 驱动 |
| online native handle | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G25-1A.md` | 2026-12-07 | 否 | 本机无 Zipformer 在线模型，native 冒烟 SKIP；实测层级：mock/fake 驱动 |
| 真流式 ASR provider 适配层（online transducer → pkg/asr SPI） | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G25-1B.md` | 2026-12-07 | 否 | 本机无 Zipformer 在线模型，provider 交互全由 fake 驱动；实测层级：mock/fake 驱动 |
| 修改： | macOS amd64 | 未验证 | mock/fake 驱动 | `evidence/G25-2.md` | 2026-12-08 | 否 | 本机无 Zipformer 在线模型，provider 交互全由 fake 驱动；实测层级：mock/fake 驱动 |
| 发布文档、SBOM、checksum、平台矩阵 | macOS amd64 | 已验证 | 文档 + 本机实测 | `evidence/G27-1.md` | 2026-12-08 | 是 | 发布文档 / SBOM / checksum / 平台矩阵产出；Gatekeeper 本机为 rejected，签名与公证未做；实测层级：文档 + 本机实测 |
| 真实语音回归套件；fixture 来源与许可记录 | macOS amd64 | 已验证 | 真实模型 + 真实语音 | `evidence/G28-1.md` | 2026-12-08 | 是 | 真实语音回归套件在 macOS amd64 用真实模型运行；fixture 许可为 unknown；实测层级：真实模型 + 真实语音。**2026-12-10 主控独立复跑整套套件：exit 0、16 PASS / 0 FAIL / 0 SKIP、75.437 s**（`evidence/G28-4.md`） |
| 2026-12-07，Intel macOS（darwin/amd64），Go 1.27.4，以 a105013 的 native CLI 开始验收。 | macOS amd64 | 已验证 | 真实模型 | `evidence/P1.md` | 2026-12-07 | 否 | 实测层级：真实模型 |
| llama.cpp Runtime 管理器：官方资产下载、大小 + SHA-256 校验、原子安装（保留目录结构与动态库）、`RUNTIME.json` 与 managed supervisor（loopback、强制 API key、懒加载、空闲卸载；API key 自 G21-3 起经环境变量 `LLAMA_API_KEY` 传递，命令行不含 key） | macOS amd64 | 已验证 | 真实进程 | `evidence/G20-1.md` | 2026-12-09 | 是 | 实测层级：真实进程；主控独立复跑 native 用例通过，并注入两处缺陷验证测试有效；其余四个平台的官方摘要已由 G20-4 补齐，但仍因 `Observed` 门（未在真实机器上安装并跑通 `/health`）而拒绝安装（未验证） |
| catalog 三个 LLM 条目（Qwen3-0.6B Q4_K_M / Qwen2.5-0.5B Q4_K_M / Qwen3-0.6B Q8_0）的真实 size、SHA-256 与不可变下载地址 | macOS amd64 | 已验证 | 纯 Go 测试 | `evidence/G20-2.md` | 2026-12-09 | 是 | 主控独立复核三个 GGUF 的真实大小与摘要逐条一致，并注入错误摘要验证测试有效；真实 `models pull` 端到端未验证 |
| 本地小模型选型裁决（默认 `qwen3-0.6b-q4-k-m`、排除 Q8_0、`threads=4`、smart 不得默认开启且必须做确定性校验并回退 raw） | macOS amd64 | 未验证 | 仅文档（裁决记录） | `evidence/G20.md` | 2026-12-09 | 是 | 本行是裁决记录而非能力实测，故状态为未验证；所依据的实测见 `evidence/G20-3.md`（主控独立复跑 96 个样本输出与判定逐字一致） |
| llama.cpp rewriter（managed / external）+ 确定性输出校验 + smart/rewrite 失败时回退 raw | macOS amd64 | 已验证 | 真实模型 | `evidence/G21-1.md` | 2026-12-09 | 是 | 主控独立复跑 native 用例通过，并注入两处缺陷验证测试有效；external 模式未对真实外部服务器端到端联调；本行只验证契约，未评估纠错质量 |
| managed llama-server 的 API key 经环境变量 `LLAMA_API_KEY` 传递（命令行不含 key）+ 默认 `text.cleanup.endpoint` 为空（默认 managed）+ `configs/eco.yaml` 补齐四个 cleanup 键 | macOS amd64 | 已验证 | 真实模型 | `evidence/G21-3.md` | 2026-12-09 | 是 | 主控独立复核：手工起 llama-server 无 key→401、带 `Authorization: Bearer`→200；注入两处缺陷（把 `--api-key` 放回 `Args()`、默认 endpoint 改回 `http://127.0.0.1:8088`）均抓到 FAIL；主控修正 `Default()` 的 `threads=4` / `ctx_size=2048` 以对齐 G20 裁决与设计初始值；环境变量仍非零可见性（`ps -E` / `/proc/<pid>/environ` 可读），`--api-key-file` 未做；仅 darwin/amd64 + b13051 验证 |
| rewrite 模式的 style（闭合集 concise / formal / casual，经 provider 私有映射表进入 prompt，原始 style 字符串从不拼入 system prompt）与 MaxOutput（runes，取与 provider 硬上限较小者，超限拒绝且不截断）在 provider 与 transcript 两层生效 | macOS amd64 | 已验证 | 真实模型 | `evidence/G21-4.md` | 2026-12-09 | 是 | 主控独立复跑 native 用例通过：三种风格各一条（concise / formal 输出相同、casual 更短）、未知 style `INVALID_ARGUMENT` 且零 HTTP 请求、`MaxOutput=4` 超限回退 raw + warning、Thinking 断言、无残留进程；注入三处缺陷（`checkStyle` 恒 nil、`checkOutputLength` 恒 nil、transcript `checkRequestedLength` 恒 nil）均抓到 FAIL；风格语域效果未量化（0.6B 下 concise 与 formal 输出相同）属模型质量；`/v1/text/rewrite` 服务端端点未实现，style 暂无法经 HTTP 触达（G21-5） |
| 服务端 `POST /v1/text/rewrite` 端点（`text` / `mode` ∈ {smart, rewrite} / `style` / `purpose`；传输层严格性照抄 `/v1/text/normalize`；校验顺序 mode → purpose → style 且全部在 processor 之前；`purpose=assessment` → 422 且零调用；未知 style → 400 且零 LLM 请求；rewriter 失败 → 200 + `selected_text == raw_text` + warnings；未启用或 rewriter 缺失 → 503 `UNAVAILABLE`） | macOS amd64 | 已验证 | 真实模型 | `evidence/G21-5.md` | 2026-12-09 | 是 | 主控独立复跑 native 用例通过：smart → 200 且 `selected_text` 为改写结果、rewrite+`casual` → 200、未知 style → 400、assessment → 422、Thinking 关闭、无残留进程；注入两处缺陷（style 校验恒通过、assessment 不再拒绝）各抓到 2 个 FAIL；错误码到 HTTP 状态复用既有 `statusForCode`/`messageForCode`，未发明新 code；`MaxOutput` 按契约未暴露到 HTTP；managed runtime 目录由 entrypoint 定位并校验（含 `llama-server`），不读清单——清单读取兼容已由 G20-6 落地，主控裁决保留现状（见 ADR 0001-BM） |
| smart / rewrite 的整次 `Processor.Process` 作为 `LaneHeavy` 任务提交（优先级 = decode − 1、`IdleOnly=false`、排队等待上限 2 s 只约束排队；**同步提交 + lane 外异步等待**以避免单 heavy slot 自死锁）+ 提交被拒 / 排队超时 / ctx 取消一律回退 raw + warning 且 ASR 不失败 + raw / fast / assessment 零提交 + 任务完成后 `HeavyRunning == 0` + 空闲期后 Runtime 已卸载 | macOS amd64 | 已验证 | 真实模型 | `evidence/G21-2.md` | 2026-12-09 | 是 | 首轮交付因 `-race` 抖动（10 次中 4 次失败）与缺终态互斥回归被主控退回原子线程修正；修正版主控复验：`-race` 10/10、预算用例 `-count=100 -race` 通过、独立复跑 native（真实纠错 + 1 个 corrected、heavy 被占用 2.00 s 超时回退 raw 且模型未被调用、真实空闲卸载、无残留）；注入缺陷（`rewriteNeeded` 恒真、跳过分支丢弃 warning、提前同步发 `Complete`）均抓到 FAIL；终态互斥用例为场景回归而非守卫单测（见 ADR 0001-BL）；未做多会话并发压测，2 s 排队值未调优 |
| `llmruntime.ReadManifest` 兼容旧 / 手工清单：数字 `build`（`13051` → `"13051"`）与相对 `install_dir`（按清单所在目录解析为绝对路径）；`Build` 对外类型、清单字段集合与 `WriteManifest` 写出格式均不变；其余字段仍严格解码、未知字段忽略 | macOS amd64 | 已验证 | 真实进程 | `evidence/G20-6.md` | 2026-12-09 | 是 | 主控独立复跑 native 通过（真实下载安装 → 读回清单 → managed supervisor → 真实 chat，68 个用例 PASS / 0 FAIL），并注入三处缺陷（数字 build 解成空、相对 `install_dir` 不解析、未知 build 类型被接受）均抓到 FAIL；本机缓存 `RUNTIME.json` 未被修改（1152 B / Dec 8 20:17）；读取端**不做** build 归一化（`"13051"` ≠ pin `"b13051"`，当前包内无代码做该比较）、**不做**目录准入判断（`..` 逃逸按 `Clean` 返回） |
| `providers/openai` 与 `providers/agent` 两个 `rewrite.Rewriter`（OpenAI 兼容 `/chat/completions`）：默认不联网（未 opt-in → `FORBIDDEN` 且零请求）、SSRF 防护（https-only、不跟随重定向、解析后逐个 IP 拒绝 loopback/私网/link-local/multicast/unspecified、可选 host 与端口白名单、dialer 内二次校验防 rebinding）、密钥只来自注入或环境变量且不入错误/警告/日志/URL、请求体无 tools/functions、回答含 `tool_calls`/`function_call` 或 `finish_reason != stop` 一律拒绝、无重试无第二 endpoint、style 与 MaxOutput 语义对齐 G21-4；接线由 G22-2 完成 | macOS amd64 | 已验证 | 真实进程 | `evidence/G22-1.md` | 2026-12-09 | 是 | 主控独立复跑 native（本机 llama-server 的 OpenAI 兼容端点，**未联网**）exit 0、80 PASS / 0 FAIL、无残留进程，数据与 evidence §6 逐字一致；注入四处缺陷（私网地址放行、opt-in 恒真、未知 style 接受、输出上限不执行）均抓到 FAIL；**第五处注入（去掉 `tool_calls`/`function_call` 内容守卫）暴露覆盖缺口**——原负向用例把内容与 `finish_reason` 配对，内容守卫被遮蔽，主控已补 4 个子用例（内容 + `finish_reason: stop`）并复验可证伪；**云端真实服务与真实用户 Agent 端点未验证（unknown）**，不得声称已对云端验收；`AllowedHosts` 的 IPv6 条目口径已由 G22-2 统一（两端去括号）并补测试，见 `evidence/G22-2.md` |

| 远程 cleanup 通路接线与 P4 显式授权门：`text.cleanup.provider ∈ {llamacpp,openai,agent}`（默认 `llamacpp`）、`endpoint`/`model` 对 openai/agent 必填、`allow_cloud`（默认 false）、`allow_local_endpoint`（新增，默认 false）、`allowed_hosts`（openai 可空、agent 必须非空）、`allowed_ports`（空 = 仅 443）、`api_key_env` 只读环境变量；**解析出的公网地址必须显式 `allow_cloud`，否则 `FORBIDDEN` 且零请求**；只开本地授权时端点必须可证明为本地目的，否则不构造 provider → 503 `UNAVAILABLE`、零外发；无自动 fallback；端点 / 密钥 / provider 不可由客户端注入；`Close()` 关闭所选 rewriter；allowlist IPv6 口径统一（`[::1]` / `[::1]:port` 两端去括号） | macOS amd64 | 已验证 | 真实进程（本机 llama.cpp OpenAI 兼容端点，未联网） | `evidence/G22-2.md` | 2026-12-09 | 是 | 首轮验收**未通过、未合并**，退回同一子线程修正（未重派）：①`allow_local_endpoint=true` + `allow_cloud=false` + 公网 endpoint 时文本仍外发（主控探针实测 `calls=1`）；②接线层 `AllowPrivateNetworks` / `AllowInsecureHTTP` 无测试钉住（注入恒 true 后全绿）。修正轮主控复验：重跑探针 → `FORBIDDEN` 且 `calls=0`；独立复跑 native exit 0、无残留进程；注入五处（公网分支恒真、接线层两个开关恒 true、关掉接线层构造期作用域检查、去掉 dialer 二次校验、去掉方括号归一化）均抓到 FAIL；既有用例仅 4 处补 `AllowCloud: true`（注入的 resolver 返回真实公网地址），断言未削弱；合并后根 `make check` exit 0。**云端真实服务与真实用户 Agent 端点仍 `unknown`**；`provider=agent` 的真实进程链路未跑（仅单元测试）；并发与限流未压测 |
| 同一素材两条路径转写不一致的根因调查：回归路径整段 `[0,89472)` 一次解码得「开饭时间早上9点至下午5点。」，产品路径经 VAD（`segmentation: custom`、`silence_end: 5s`、`pre_roll: 400ms`）切出 `[9984,89088)` 得「开放时间早上9点至下午5点。」；根因为**送入模型的音频窗口不同**，两者都是各自配置下的正确输出，不是缺陷 | macOS amd64 | 已验证 | 真实模型 + 真实语音 | `evidence/G28-3.md` | 2026-12-09 | 是 | 主控独立复跑 `go test -tags native -count=1 -run TestRootCause -v ./tests/regression/`：exit 0、9 PASS / 0 FAIL / 0 SKIP、无残留进程；关键数据与 evidence 逐字一致，含决定性实验「把 `[9984,89088)` 单独解码可逐字复现产品路径的转写」；模型字节（三个目录 SHA-256 逐字节相同）、ITN、语言、导入路径、文本后处理均已排除；新增用例**不断言逐字转写**（只记录数据）；未改任何产品代码；上游 ITN 开时整段解码与上游公布结果差一个同音字记为 `unknown`（本机无法验证，不联网、不下载上游二进制）；仅 zh.wav 一个素材做窗口实验，仅 darwin/amd64 + sherpa-onnx v1.12.15 + threads=1 |

| `llmruntime` 其余四个平台（`darwin/arm64`、`linux/amd64`、`linux/arm64`、`windows/amd64`）的官方 size + SHA-256 回填 `DefaultAssetManifest()`（唯一来源 `gh release view b13051 --repo ggml-org/llama.cpp --json assets` 的 `size` / `digest`）；新增 `Asset.Observed` 门：未在真实机器上安装并跑通 `/health` 的平台继续拒绝安装，拒绝理由与「摘要缺失」可区分；新增 `extractZip` 与按后缀分派的 `extractAsset`（`.tar.gz` / `.zip`，未知后缀报错，不回落默认解压）；tar 分支零改动 | macOS amd64 | 已验证 | 纯 Go 测试（归档均在测试内构造） | `evidence/G20-4.md` | 2026-12-09 | 是 | 主控独立复核：五个资产的 name / size / digest 与 `gh` 取回的官方值**逐条一致**；worktree `gofmt` / `go vet` / `go test` / `-race` 全 exit 0；注入五处：`Observed` 门失效 → 2 个用例 FAIL、未知后缀回落 tar → FAIL、zip 条目数上限失效 → FAIL、篡改一个官方摘要 → `TestEveryAssetCarriesTheOfficialSizeAndDigest` FAIL；zip 越界守卫**单独**去掉任一处不 FAIL（与前置 `..` 检查互为冗余，tar 侧同构），两处同时去掉则 `TestTheZipExtractionRefusesAnEscapingEntry` FAIL —— 判定为纵深防御冗余而非覆盖缺口；zip 符号链接越界守卫有测试钉住；合并后根 `make check` exit 0。**四个平台均未在本机真实安装、未跑通 `/health`，状态仍为「未验证 / 拒绝安装」**；zip 解压只在测试构造的归档上验证，官方 windows 归档内 `ArchiveDir` 是否成立未验证；未下载任何资产或模型 |

| catalog 许可取值口径统一（`redistribution` / `commercial_use`）：冻结规则 `allowed` = 许可正文对该用途不附带任何必须随分发提供的条件、`restricted` = 允许但附带必须随分发提供的条件、`unknown` = 正文不足以判断或读不到正文；逐条目逐字段读正文复核 6 个条目的 12 个字段，改 3 个取值（`sensevoice-int8`、`silero-vad`、`kokoro-int8-multi-lang-v1_1` 的 `redistribution` 由 `allowed` 改为 `restricted`），其余 9 个字段未动 | macOS amd64 | 已验证 | 纯 Go 测试 + 许可正文逐条核对 | `evidence/G20-5.md` | 2026-12-09 | 是 | 主控独立核对许可正文：MIT「The above copyright notice and this permission notice shall be included in all copies」与 Apache-2.0 §4 (a)–(d) 均在本机许可副本中逐字确认；FunASR `MODEL_LICENSE` 由主控独立取回原文，§2.2 与 Agent 引用逐字一致，§2.1 与 §3 确实自相矛盾，故 `commercial_use` 保持 `unknown`；worktree `gofmt` / `go vet` / `go test` / `-race` 全 exit 0；注入三处（silero 改回 `allowed`、sensevoice 商用升级为 `allowed`、最后一个 Qwen 条目改回 `allowed`）均抓到 FAIL；既有断言未删未弱化。**这是技术面解读，不是法务意见**；FunASR 另有 4.2 失权条款与 6 修订自动生效条款，且 `license_url` 指向可变分支 `main`；`kokoro` 归档内 `espeak-ng-data/`、`dict/` 许可仍 `unknown` |
| transcribe.cpp / GGUF 路线可行性评估（**结论：暂缓，不纳入发布路径**）：canonical 上游 `handy-computer/transcribe.cpp@fcdf11ce…`（0.6.0，MIT）的 0.x C ABI 明确声明可能在次版本间破坏（实测同一结构体 `transcribe_model_load_params` 由 16 字节变为 32 字节）；同语料、同线程、8-bit 对 8-bit 下解码耗时约为 sherpa INT8 的 1.65–2.04×，1 线程 RTF ≈ 0.157 高于已冻结基线 P95 0.0998；SenseVoice GGUF 为第三方转换产物（HF `NOTICE` 原文），非官方发布；`--stream-chunk-ms` 直接 exit 1（SenseVoice 非流式），无能力增量 | macOS amd64 | 不支持 | 真实模型 + 独立子进程实测（资产在仓库之外） | `evidence/G26-1.md` | 2026-12-09 | 是 | 主控独立核对：上游头文件 ABI 说明、MIT `LICENSE`、HF `NOTICE` 与 FunASR 1.1 `LICENSE`、sherpa 官方参考文本（HTTP 200，逐字一致）；本机 GGUF 大小 252,684,608 字节与 SHA-256 `6c759ee4…adf29` 一致；独立复跑 `tcbench`（1 线程 1199–1235 ms、4 线程 427–455 ms，结论不变）与 `evidence/G00B-2.md` 基线交叉核对；验收中主控修正 harness 三处缺陷（计时行子匹配未判空致 panic、`scanner.Err()` 被丢弃、出错后未排空管道致死锁）并补 5 个用例，注入三处均抓到 FAIL。**未验证 / unknown**：准确率无可比 WER/CER（仅 5 条短音频）；sherpa 侧跨进程冷启动未测；RSS 非同口径（transcribe.cpp 侧不含 VAD）；仅 Q8_0、仅 darwin/amd64；第三方 GGUF 可信度未独立验证；不新增 adapter 任务（若将来采用需 A1–A5 与 C1–C6，见 evidence §8） |
| worker 模式下父进程默认级别（Info）可见子进程的自适应迁移记录：supervisor 在 worker 退出时把 `adaptive state changed` 一条提升为 Info（只带 `from` / `to` / `reason` 三个属性），其余 worker 日志仍以一条 Debug 记录中继；解析基于子进程实际写出的 slog 文本格式，缺键 / 重复键 / 空值 / 截断行 / 非记录行一律不提升、不猜测、不用整行原文兜底；父进程把同一个默认 Info logger 交给 supervisor；IPC 协议 / 帧格式 / 握手 / 心跳零改动；中继仍是 worker 退出时一次性 | macOS amd64 | 未验证 | 纯 Go 测试（假 worker / 假 sink） | `evidence/G15-5.md` | 2026-12-09 | 是 | 主控独立复验：worktree `gofmt` / `go vet` / `go test` / `-race` 全 exit 0，worktree 根 `make check` exit 0（76 ok）；核对脱敏链路（log sink 写入时即 `redactLog`，提升属性取自已脱敏文本）；注入四处（不提升任何行、提升记录多带 `line` 属性、接受缺失 `reason`、不把父 logger 交给 supervisor）均抓到 FAIL；探测发现「重复键不提升」无测试钉住，主控补 3 个子用例（重复 `from` / 重复 `msg` / 空 `reason`）并复验可证伪。**状态为未验证的原因：真实 worker 子进程的端到端可见性未跑**（按任务书未启动真实 worker、未跑 `make native-test`）；运行期不流式（须另立任务）；解析器只覆盖 slog 文本格式的受控子集，子进程若改 JSON handler 则安全退回 Debug |
| worker 模式父进程 `/metrics` 暴露 `voxkite_adaptive_state`：父进程用冻结的 `runtime.metrics` 控制命令拉取（worker 不推送）；应答必须带当前连接 generation，不匹配即丢弃；无 worker / 超时 / 错误应答 / 解码失败一律省略该序列且 `/metrics` 仍 200；拉取与端点各 1 s 上界；不新增 label；镜像写入独立 registry，不写入父进程 registry，`/v1/system/resources` 不变 | macOS amd64 | 已验证 | 纯 Go 测试 + 真实模型（native） | `evidence/G15-6.md` | 2026-12-10 | 是 | 主控独立复跑：worktree gofmt / go vet / go test / -race 全 exit 0；合并后根 make check exit 0（76 ok）、make native-test exit 0（真实模型，6 个包 ok）、go test -tags native ./cmd/voxkite-worker/ ok 40.000 s（翻转后的断言「父进程必须含该样本」通过）；主控另注入两处（worker 无状态机时伪造 0、父进程对无状态机 worker 伪造序列）均抓到 FAIL。范围偏差：任务书对 internal/workerhost、cmd/voxkite、server/httpapi 只列已有文件，实现新增同包文件 internal/workerhost/metrics.go（+metrics_test.go）、cmd/voxkite/adaptive_metrics_test.go、server/httpapi/health_mirror_test.go，主控接受并记入 ADR 0001-BX。worker 无状态机场景仅单元测试、无 native 覆盖；worker 模式回归整体仍未验证 |
| 真实语音回归套件整套复跑（真实 SenseVoice INT8 + Silero v4 + 6 个真实 fixture，fixture 目录在仓库之外） | macOS amd64 | 已验证 | 真实模型 + 真实语音 | `evidence/G28-4.md` | 2026-12-10 | 是（主控直接执行） | `go test -tags native -count=1 -timeout 20m -v ./tests/regression/` exit 0、`ok 75.437s`、**16 PASS / 0 FAIL / 0 SKIP**；zh fixture CER 0.0769（开饭 / 开放同音字，与 `evidence/G28-3.md` 一致，仍 `unknown`）、en fixture CER 0 / WER 0、ja / ko / yue 无上游参考不计算；长会话 960000 样本准入 945600、7 段；取消后 0 lease / 0 byte。fixture 许可仍 `unknown`，不得据此对外分发 |
| 全量 native 面回归（`go test -tags native ./...`，默认并行度） | macOS amd64 | 未验证 | 真实模型（多包并行） | `evidence/G28-4.md` | 2026-12-10 | 是（主控直接执行） | 40 个包中 **38 个 `ok`**；`cmd/voxkite-worker` 的 `TestTheWorkerModeRefusesTheOverloadAndRecovers`（134.22 s，`adaptive_native_test.go:993: the realtime endpoint created no session 0`）与 `internal/pipeline` 的 `TestNativeRewriteRunsOnTheHeavyLane`（5.49 s，`rewrite_native_test.go:156: timeout while waiting for the transcript`）在并行负载下 FAIL；**两者单独复跑均 PASS**（2.21 s / 20.91 s，worker 侧实测 429 + `Retry-After: 5` + `BACKPRESSURE`、父进程 `/metrics` 含 `voxkite_adaptive_state 2`、恢复后识别出「开放时间早上9点至下午5点。」）。**未做串行（`-p 1`）全量复跑，全量并行 native 跑不得作为验收门**；失败只观察到一次、未做重复实验，「并行抢 CPU 导致超时」是基于失败信息与单独复跑结果的判断，不是已证实的根因。**副作用**：该次运行中 `experiments/llm` 覆写了仓库内已跟踪的 `experiments/llm/results/`（13 个文件），主控未提交、已备份到 `/tmp` 并还原到 HEAD——**全量 native 跑不是只读验收手段**（该写行为已由 `evidence/G20-7.md` 修复） |
| `experiments/llm` 的 live benchmark 改为双开关 opt-in：`VOXKITE_LLM_BENCH` 精确等于 `1` 才运行，否则 `t.Skip` 并写明「跳过的测试不算 native 验收」；未设 `VOXKITE_LLM_RESULTS_DIR` 时输出写入仓库之外的新建临时目录（落在仓库内则报错拒绝，清理只删带 `voxkite-llm-bench-` 前缀的目录）；门与目录解析为不带 native 标签的纯函数并有纯 Go 单测钉住；`cmd/llmbench --out`、`BenchmarkConfig` / `RunBenchmark` 签名与语义、`results/**` 入库基线均不变 | macOS amd64 | 已验证 | 纯 Go 测试 + 真实模型（主控 opt-in 真实跑批） | `evidence/G20-7.md` | 2026-12-10 | 是 | 范围恰好 5 个文件、`results/**` 与 main 逐字节一致（`summary.json` SHA-256 `52b87d59…`）；主控独立复跑 gofmt / vet / vet-native / test / `-race` 全 exit 0，不设 opt-in 的 native 跑 `--- SKIP` 且工作树干净；主控独立注入两处（门改为「任意非空即启用」、默认目录改回包内 `results`）均抓到 FAIL；**主控补做显式 opt-in 真实跑批**：`--- PASS: TestBenchmarkMatrix (300.61s)`、exit 0、跑前跑后工作树均干净、`summary.json` SHA-256 不变、临时目录创建并清理、无残留 `llama-server`；合并后根 `make check` exit 0（76 ok）。**覆盖缺口**：无测试钉住 native 文件里 `OutDir` 的接线，改动该文件后需重跑 opt-in 跑批；显式指向仓库内 `results/` 的重新入库流程未跑 |
| 长会话采集 harness 参数化到 30–600 s：`VOXKITE_BENCH_LONG_SESSION_SECONDS` 只接受纯十进制且落在闭区间 30–600；`longSessionFrames` 时长校验区间化、帧数仍为秒数×10、30 s / 60 s 输出逐字节不变；非首个样本的 finish 超时改为「秒数 + 2 min」；不设环境变量仍 SKIP；产品代码零改动 | macOS amd64 | 已验证 | 纯 Go 测试 + 真实模型（主控 600 s 真实采集） | `evidence/G00B-2K.md` | 2026-12-10 | 是 | 范围恰好 2 个文件；主控独立复跑 gofmt / `go vet -tags native` / 三个单测 / 不设环境变量必 SKIP 全 exit 0；**主控用 Python 按改动前算法独立重算 30 s / 60 s 的四个 SHA-256，与钉入常量逐字一致**；主控独立注入三处（帧上界放宽到 601、前导零放行、超时单位写成毫秒）均抓到 FAIL，**第四处注入（调用点改回固定 2 分钟）暴露覆盖缺口**——无测试钉住 `TestCollectEmbeddedPacedLongSessions` 的接线，由主控 600 s 实测端到端覆盖；合并 `9203aa2` 后根 `make check` exit 0（76 ok）。**600 s 实测**：`--- PASS: TestCollectEmbeddedPacedLongSessions (603.76s)`、`ok 604.641s`、exit 0、`audio_ms` 600000、`finish_ms` 0.107225、`rtf_session` 0.0621（1 样本）、threads 1、跑前跑后工作树均干净、无残留进程；首次尝试因后台 30 分钟时限被杀（无 FAIL 输出，原因未证实）。**限制**：仅 1 样本，按 `benchmarks/README.md` 单样本仅为采集冒烟，不建立长期 RSS 与丢样本容量阈值；harness 不校验帧准入与分段数，**不得断言「10 分钟不丢样本」**；该轮未测 RSS 与 Worker。时长说明已于 ADR 0001-CF、0001-CG 同步，三轮 10 分钟准入、分段覆盖及 RSS 实测见下一行 |
| 单线程 Embedded 10 分钟长会话，固定英文素材按 100 ms 帧实时节奏输入 | macOS amd64 | 已验证 | SenseVoice INT8 与 Silero v4 原生实测，三轮串行 | `evidence/G00B-2L.md` | 2026-12-10 | 是 | 每轮成功准入 6,000 帧、9,600,000 样本，60 条 final 覆盖全部 60 个素材块，与 Finish 和完成事件一致。进程 RSS 采样峰值 345.0 MiB。原生用例 1803.24 s，退出 0，make check 通过。未测 Worker、并发容量、空闲卸载及其他素材 |

### 历史补充证据索引

以下记录按主题归档，包含契约、模拟测试、真实模型和特定平台的分项验证。各项的实测范围与限制见原记录。索引沿用原有验收结论。

| 主题 | 分项证据 |
|---|---|
| 桌面启动与 Demo 模型选择 | [D00](../evidence/D00.md)、[DOC-DEMO](../evidence/DOC-DEMO.md)、[DOC-DEMO-MODELS](../evidence/DOC-DEMO-MODELS.md) |
| 向量接口、Qwen 模型目录与运行时 | [E01](../evidence/E01.md)、[E02B](../evidence/E02B.md)、[E07A](../evidence/E07A.md)、[E07B](../evidence/E07B.md)、[E07C](../evidence/E07C.md) |
| 改写校验与 URL、日期和占位符保护 | [E04A](../evidence/E04A.md)、[E04B](../evidence/E04B.md)、[E05A](../evidence/E05A.md)、[E05B](../evidence/E05B.md)、[E05C](../evidence/E05C.md) |
| 向量调度、工作区准入及模型租约 | [E08-01A](../evidence/E08-01A.md)、[E08-01B](../evidence/E08-01B.md)、[E08-01C](../evidence/E08-01C.md)、[E08-01D](../evidence/E08-01D.md) |
| 向量加载、排空及回收 | [E08-01E](../evidence/E08-01E.md)、[E08-01F](../evidence/E08-01F.md)、[E08-01G](../evidence/E08-01G.md) |
| 向量 HTTP 入口、客户端及 CLI | [E09-01A](../evidence/E09-01A.md)、[E09-01B](../evidence/E09-01B.md)、[E09-02A](../evidence/E09-02A.md)、[E09-02B](../evidence/E09-02B.md)、[E09-03A](../evidence/E09-03A.md) |
| 向量接口集成及示例 | [E10A](../evidence/E10A.md)、[E10B](../evidence/E10B.md)、[E10C](../evidence/E10C.md) |
| WAV 完整性、长音频与分段策略 | [R31-01](../evidence/R31-01.md)、[R31-02](../evidence/R31-02.md)、[R31-05](../evidence/R31-05.md) |
| 语言提示、模型发现与真流式 SDK | [R31-06](../evidence/R31-06.md)、[R31-07](../evidence/R31-07.md)、[R31-08](../evidence/R31-08.md) |
| 调度、请求超时与模型校验 | [R31-03](../evidence/R31-03.md)、[R31-04](../evidence/R31-04.md)、[R31-09](../evidence/R31-09.md)、[R31-10](../evidence/R31-10.md) |
| Darwin Worker 握手与退出 | [R31-D1](../evidence/R31-D1.md)、[R31-D2](../evidence/R31-D2.md) |
| 审查基线、模型锁与日志 | [S00](../evidence/S00.md)、[S12-01A](../evidence/S12-01A.md)、[S12-02A](../evidence/S12-02A.md)、[S12-02A8](../evidence/S12-02A8.md) |
| 常驻内存统计、争用与限额 | [S10-02](../evidence/S10-02.md)、[S10-02I](../evidence/S10-02I.md)、[S10-02J](../evidence/S10-02J.md)、[S10-02K](../evidence/S10-02K.md)、[S10-02P](../evidence/S10-02P.md) |
| 测试同步、基准隔离及进程通信 | [S12-02B](../evidence/S12-02B.md)、[S12-02B1](../evidence/S12-02B1.md)、[S12-02B2](../evidence/S12-02B2.md)、[S12-02B3](../evidence/S12-02B3.md)、[S12-02B4](../evidence/S12-02B4.md)、[S12-02B5](../evidence/S12-02B5.md) |
| 离线识别模型与切换 | [S14-03B](../evidence/S14-03B.md)、[S14-04](../evidence/S14-04.md)、[X-ASR-ZIPFORMER](../evidence/X-ASR-ZIPFORMER.md) |

## 本轮审计结论（G28-2，2026-12-09）

审计对象：本文件（修改前版本）与 `voxkite/evidence/`。核对命令与真实输出记录在 `evidence/G28-2.md`。

1. **引用完整性**：修改前矩阵引用了 102 个 evidence 路径，逐条 `test -f` 核对，**102 / 102 全部存在**，**没有悬空路径**。因此本轮**没有**因「路径不存在」而降级的行。
2. **覆盖率**：`voxkite/evidence/` 下共有 190 个 `.md`（其中 `evidence/README.md` 是目录说明，不是证据记录）。修改前矩阵**只引用了 102 个**，其余 **87 个 evidence 此前完全没有进入矩阵**。本轮已把这 87 条全部补录到「已实测能力明细」，现在 189 个 evidence 文件全部在矩阵中有行（自检规则 R5 保证不再出现孤儿 evidence）。 **主控后续补行（2026-12-09）**：`G20-1`、`G20-2`、`G20` 三条 evidence 在 G28-2 派发之后才落地，主控在其验收合并时补入索引表，R5 重新通过。 同日 `G21-1`、`G21-3` 两条 evidence 也在各自验收合并的提交内补行，并把已过时的「尚未实现 / 未裁决」措辞改为实测现状（状态列未升级）。
3. **状态口径归一**：旧文档使用的 `阻塞` / `评估中` / `部分验证（mock-only）` 按「状态取值定义」的映射表折算为 `未验证`。折算方向全部是「收紧」，不改变任何结论方向。受影响的行是 Runtime 矩阵的 Daemon / Server / Remote 三行（旧值「部分验证（mock-only）」→ 现值「未验证」），mock 范围保留在备注与明细的实测层级列中。
4. **行字段补齐**：Model / Provider / Platform / Runtime 四张主表新增 **日期** 列，并把状态取值收敛为「已验证 / 未验证 / 不支持」。所有标为「已验证」的行都带真实存在的 evidence 路径与日期（自检规则 R1 / R2 / R4）。
5. **表述更正**：旧版本「更新流程」第 5 条指向的 `TASKS.md` 在本仓库根目录并不存在，已更正为设计侧的 `Voxkite-design/TASKS.md`；第 1 节中 `benchmarks/results/` 的说明已改为「本地且被 `.gitignore` 忽略、不入库，摘要记录在 evidence 中」。

### 必须保持「未验证」的项（本轮未升级）

以下项在本轮审计中**没有**任何新证据支撑，因此**一律保持「未验证」**，不得因相邻文档表述乐观而升级：

| 项 | 现状 | 依据 |
|---|---|---|
| macOS arm64 | 未验证 | 无任何 arm64 真机运行证据；上游声称支持不构成本项目实测 |
| Linux arm64 | 未验证 | 无证据 |
| Windows amd64 | 未验证 | 仅交叉编译；Named Pipe 从未在 Windows 上运行（`evidence/G13-2.md`） |
| Linux native provider | 未验证 | Linux 侧只有容器冒烟（`evidence/G19-3D.md`、`evidence/G19-3D2.md`），无 native 推理 |
| 签名与公证 | 未验证 | 本机无 codesigning 身份；G27-1 只产出文档与矩阵（`evidence/G27-1.md`） |
| Gatekeeper 行为 | 未验证 | 本机实测结果为 `rejected`（`evidence/G27-1.md`），属于**未通过**，不构成「已验证」 |
| 官方 llama.cpp 资产在其它平台 | 未验证 | 只有 darwin/amd64 的 b13051 制品与基准（`evidence/G20-0.md`、`evidence/G20-3.md`） |
| 真实 Zipformer 在线模型 | 未验证 | 本机无在线模型，全部 provider 交互由 fake 驱动（`evidence/G25-1.md`、`evidence/G25-1A.md`、`evidence/G25-1B.md`、`evidence/G25-2.md`） |
| WS 增量路径的真实客户端端到端 | 未验证 | WS 侧证据均为 mock-only 或 Node 模拟环境（`evidence/G18-2C.md`、`evidence/G18-2D.md`、`evidence/G18-3H.md`）；G18-3 的真实客户端会话走的是 `simulated_streaming`，不覆盖增量路径（`evidence/G18-3.md`） |
| Worker、并发与其他平台的 10 分钟长会话 | 未验证 | 三轮长会话证据覆盖 macOS amd64 上的单线程 Embedded 和固定素材（`evidence/G00B-2L.md`） |
| worker 模式回归 | 未验证 | worker 侧证据的识别链路为 mock（`evidence/G15-4.md`、`evidence/G16-1.md`、`evidence/G13-5.md`） |

### 保持 `unknown` 的许可类结论

- **SenseVoice 商用条款**：G00A 已从上游原文锁定为 FunASR Model Open Source License Agreement v1.1，允许使用/复制/修改/分享但须署名；协议未禁止商用，但「仅供参考与学习」与免责条款使商用是否被接受仍需法务确认（`evidence/G00A-2.md`）。本表 `commercial_use` 保持 `unknown`，不得写「允许」。
- **`espeak-ng-data/` 与 `dict/` 再分发**：归档内许可未知，且 sherpa-onnx v2.0.3 实测不需要这两个目录；分发清单需主控 / 法务确认（`evidence/G00A-6.md`）。保持 `unknown`。
- **真实语音回归 fixture 许可**：G28-1 记录的 6 个 fixture 许可均为 `unknown`（`evidence/G28-1.md`），不得据此对外分发。

---

## 已知缺口

单段 `rtf_decode` 和客户端 `finish_to_completed` 的计时与失败路径已通过确定性测试。macOS amd64 已用冻结的 SenseVoice INT8 及 Silero VAD 验证单段 native Decode、Embedded 会话 Finish 和 `rtf_session` 的采集入口。Intel Mac 性能基线与容量门槛仍待 G00B 实测（`evidence/G00B-1A.md` 至 `evidence/G00B-1E.md`）。

基准进程采样已在 macOS amd64 验证单进程 `ps` 读取，多进程 RSS 和 CPU 汇总由确定性测试覆盖。预热后驻留的真实 SenseVoice 与 Silero VAD 已通过 Embedded 空闲和三次连续推理采样冒烟。推理窗口在 JSON 中报告观测到的 RSS 峰值、结束 RSS 和单逻辑核口径的平均 CPU。长期负载、Worker 资源基线和容量门槛待实测（`evidence/G00B-1F.md`、`evidence/G00B-1H.md`、`evidence/G00B-1P.md`）。

macOS amd64 的 Embedded 空闲采集已复验原 benchmark、独立文本和 JSON 入口。采样前后两模型均 READY 且引用为零，报告包含六轮观测的 RSS 峰值、结束 RSS 和单逻辑核口径的 CPU；`audio_ms` 记录预热素材时长（`evidence/G00B-1Q.md`）。

macOS amd64 已用真实 SenseVoice 验证单段冷／热首结果采集。冷启动为每次启动独立进程，保留 OS 页缓存。真实基线和分位数待评估（`evidence/G00B-1G.md`）。

基准样本的计数、最小值、P50、P95 和最大值，以及按指标名和 cold/warm 分组，已通过纯 Go 合成样本测试。macOS amd64 已使用真实 SenseVoice 和 Silero VAD 验证 warm Embedded 会话的 Finish 延时及 `rtf_session` 分位数采集。三次会话仅验证采集路径，真实性能基线待实测（`evidence/G00B-1I.md`、`evidence/G00B-1J.md`、`evidence/G00B-1K.md`）。

单次基准运行 JSON 已通过合成样本测试，覆盖运行配置、原始样本顺序、分组摘要及写入错误。macOS amd64 的真实 warm Embedded 会话已验证可生成 JSON，并从原始样本重新计算并核对分位数（`evidence/G00B-1L.md`、`evidence/G00B-1M.md`）。

macOS amd64 已用真实 SenseVoice 复验单段 `decode_ms` 和 `rtf_decode` 的逐次采集与 JSON 输出，包含预热排除和空缓存跳过。三次样本用于采集冒烟，性能门槛仍待实测（`evidence/G00B-1N.md`）。

macOS amd64 已用真实 SenseVoice 复验冷、热首结果的逐次采集、JSON 及按状态重算分位数。冷样本逐次启动新进程，保留 OS 页缓存，热模型在冷样本采集后加载。两组三次样本只覆盖采集流程（`evidence/G00B-1O.md`）。

macOS amd64 已用真实模型复验五个独立 native 采集入口的串行运行与 JSON 汇集，包含单段 Decode、冷／热首结果、Embedded 会话、推理负载及空闲资源。空缓存明确报错且 stdout 为空；完整硬件矩阵、Worker 和容量门槛仍待实测（`evidence/G00B-1.md`）。

Intel Mac 的 CPU 单线程基线已覆盖一个 7152 ms 英文 fixture，包含各 20 次冷／热首结果、单段 Decode 和 Embedded 会话采集，以及各一个活跃和空闲资源窗口。主控独立复算摘要并核对 JSON 与 CSV，结果保留在本地。5 秒素材门槛、Worker、负载对比与长时行为待 G00B-2 实测（`evidence/G00B-2A.md`）。

独立的五秒 warm Decode 入口已在 Intel Mac 用真实 SenseVoice 分别验证 1、2、4 线程。低负载窗口下对固定英文素材各采集 21 次，已独立复算分位数并逐值核对 JSON 和 CSV；该子集的单线程 RTF 达到设计目标。日常负载、其他素材、Worker 和完整容量门槛继续由 G00B-2 验证（`evidence/G00B-2D.md`、`evidence/G00B-2E.md`）。

macOS amd64 已复验同进程和独立 OS 子进程的真实 UDS 与 stdio OS pipe 帧往返基准。两个进程边界复用同一固定 PCM 和帧校验，计时包含编解码及往返。子进程正常与异常退出均已通过核对。Worker 会话和正式取样仍待实测（`evidence/G00B-2B.md`、`evidence/G00B-2C.md`）。

以下事项当前**无法给出结论**，不得在文档、发布说明或对外沟通中写成承诺。每项标注负责确认的任务。

| # | 缺口 | 影响 | 负责确认任务 | 阻塞对象 |
|---|---|---|---|---|
| 1 | SenseVoice 商用条款的法务确认 | G00A 已从上游原文锁定：许可为 **FunASR Model Open Source License Agreement v1.1**（Alibaba Group），**允许**使用/复制/修改/分享但**须署名来源与作者、保留模型名**，协议文本**未禁止商用**；但同一条款声明「仅供参考与学习」并由 Alibaba 免责，商用是否被接受**仍需法务确认**，故 `commercial_use` 暂不写「允许」 | G00A（已取证，`evidence/G00A-2.md`）→ 法务确认 | G12 分发门禁、G27 发布 |
| 2 | `sherpa-onnx-go` 在 macOS amd64 的动态库打包与签名 | **G00C-1 已实测**（`scripts/check-native-bundle.sh` 可重复执行，`evidence/G00C-1.md`）：① 三个 dylib 均为 x86_64、`install_name` 为 `@rpath/...`、无绝对依赖、库间通过 `@loader_path` 互解；② 干净环境（`env -i`）首次运行成功；③ 复制到临时目录并改写 rpath 后可运行且确实从副本加载库（可重定位）；④ **未解决：链接后的二进制带指向 Go module cache 的绝对 `LC_RPATH`**（上游 cgo 链接方式所致），直接分发会在目标机找不到库 → **打包配方必须 `install_name_tool -delete_rpath` 该绝对路径并加 `@executable_path/../lib`**。**G00C-2 已实测进程卫生**（`evidence/G00C-2.md`，主控独立复跑 5 s 负载结果一致）：native 日志只写 fd 2，**stdout 保持 0 字节**，IPC 帧流完整（38/38 帧）；stderr 有界（5 s / 10 s / 30 s 分别 999 B / 1221 B / 1446 B，次线性增长）；转写文本未出现在日志中。**新发现：native 日志含模型文件的本机绝对路径（含用户名）** → 违反 `docs/SECURITY.md` 的日志脱敏契约，worker 侧与 supervisor 侧必须脱敏（已写入 G14-1 / G13-3 任务书）。**G00C-3 已实测对端凭证**（`evidence/G00C-3.md`，主控独立复跑 12/12 通过）：macOS 上 `LOCAL_PEERCRED` 与 `getpeereid` 均可读对端 uid，产品 transport 的凭证校验路径实测可用；`LOCAL_PEERPID` 在 socket pair 上返回建 pair 的进程而非对端 → `PeerInfo.PID` 仅在真实连接 socket 上可信，访问判定必须以 UID 为准（已写入 `pkg/protocol/ipc` 文档注释）。**剩余**：签名与公证未做（本机无 codesigning 身份，不能声称 Gatekeeper / 公证通过；G27-1 在本机实测的 Gatekeeper 结果为 `rejected`）；arm64 未在真机运行；Linux/Windows 未测；跨用户（非模拟）凭证场景未实测；日志有界性仅覆盖 VAD + SenseVoice 一组调用 | G00C-1 / G00C-2 / G00C-3（均已完成）→ G27（签名与公证） | G27 发布 |
| 3 | 各平台 native 库可用性（macOS arm64 / Linux amd64 / Linux arm64 / Windows amd64） | G00A 只实测了 **macOS amd64**（`sherpa-onnx-go-macos/v2 v2.0.3` 自带 x86_64 与 aarch64 两套 dylib，但 aarch64 **未运行验证**）；其余平台未实测，支持平台清单仍无法确定 | G00A（amd64 已完成）→ G00C / G27 | G27 发布、支持矩阵声明 |
| 4 | 麦克风采集库选型 | **G00A 已完成选定**：`github.com/gen2brain/malgo v0.11.28`（Unlicense，CGO + miniaudio，回调式采集，macOS amd64 实测可强制 16 kHz 单声道、设备枚举可用）。**剩余**：① macOS **TCC 权限拒绝路径未复现**（本机终端已有麦克风授权，无确切错误文本可记录；解除条件：用户为运行 App/终端授权后重跑 `VOXKITE_MIC_SMOKE=1 go test -v -run TestCapture ./...`）；② 设备拔出行为未实测（miniaudio 文档警告某些后端拔出时 stop 回调可能不触发 → G11 需同时监测帧数增长）；③ malgo **未暴露** `ma_device_notification_proc`，macOS 设备切换/音频中断事件拿不到；④ Linux / Windows 后端未实测（属 G27） | G00A（已完成，`evidence/G00A-5.md`）→ G11（实现与验收） | G11 麦克风 gate |
| 5 | Silero VAD 的 window size、阈值与 native API（`VADCapabilities` 各字段） | G00A 已**实测**：window **512 样本**、采样率 **16000 Hz**、**单一 threshold**（无独立 enter/exit）、**有** native 分段（`IsEmpty`/`Front`/`Pop`，结束输入用 `Flush()`）、**无**逐帧概率（绑定只给 `IsSpeech` bool）；据此 `auto` → `segmentation = native`。**剩余**：把这些取值冻结成契约字段并定 pre-roll / silence_end 的映射 | G00A（实测完成，`evidence/G00A-3.md`）→ G02N（契约冻结） | G06 切片参数 |
| 6 | Kokoro 的 voice 清单、真实采样率与许可 | **G00A 已实测锁定**：模型 `kokoro-int8-multi-lang-v1_1`（归档 SHA-256 `259c9c8bc906d6078e4e0570421885dabb68b539c2f970fcbb890a58eeaf3e9c`）；**103 个 voice**（清单来自 ONNX `id2speaker` metadata：en-us 2 / en-gb 1 / zh 100）；**输出采样率 24000 Hz**（mono）；许可 **Apache-2.0，允许再分发与商用**，voice 无单独许可。**剩余**：① **词典外的词被静默丢弃**（`data_dir` 在 sherpa-onnx ≥ v2.0.0 已废弃并忽略）→ G23 必须自备 lexicon / 外部 phonemizer / `GenerationConfig.Tokens`；② **取消只在句子边界生效**，单句不可中断 → G23 需在业务层做句子切分并写进契约；③ 生成非逐位确定（样本数抖动 < 0.01%）；④ int8 与 fp32 音质差异未评测（fp32 归档 SHA-256 未计算）；⑤ 归档内 `espeak-ng-data/`、`dict/` 许可 = **unknown**，分发清单需主控/法务确认；⑥ 中文分词路径与 `*-zh.fst` 规范化作用未从源码确认 | G00A（已完成，`evidence/G00A-6.md`）→ G23 | G23、G24 |
| 7 | 真流式 ASR 模型选型（`zipformer-streaming` 等）与端点行为 | G25 已实现 online handle 与 provider 适配层，但**本机无 Zipformer 在线模型**，全部 provider 交互由纯 Go fake 驱动（`evidence/G25-1A.md`、`evidence/G25-1B.md`、`evidence/G25-2.md`）；是否存在真流式路径仍未定，不得用离线分片冒充 | G25 | G25、P5 |
| 8 | `transcribe.cpp` / GGUF 与 ONNX 的对照结论 | 是否新增 adapter 路线未定；仓库内暂无 G26 evidence | G26 | G26、P5 可选特性 |
| 9 | LLM 候选的接入与生产默认裁决 | G20-0 已锁定三个候选制品的来源、不可变提交与 SHA-256（许可 `apache-2.0`），G20-3 已用 llama.cpp b13051 在 darwin/amd64 跑完三候选 × 2/4 线程基准（质量分 0.438 / 0.375 / 0.312，Q8_0 已排除）。**剩余**：① Voxkite 侧 managed / external HTTP provider 尚未实现（G21）；② 生产默认模型未裁决（裁决权在主控）；③ 采集期间本机有其它负载，性能数字带此不确定来源 | G20（已完成）→ G21 → 主控裁决 | G20、G21、G22 |
| 10 | Daemon / Server 的鉴权边界与 TLS 策略 | 策略已在 `docs/API.md` 与 `docs/SECURITY.md` 定义。macOS amd64 / APFS 已验证凭据 owner 权限、并发创建和 scope 分离（`evidence/G19-3A.md`）。HTTP/WS 组合通过回环验证 Host、scope、Origin、上传限制和票据重放拒绝（`evidence/G19-3B.md`）。远程监听和 TLS 仍待验证。 | G19 | G19 |
| 11 | Remote client 在实际部署中的端到端行为 | 客户端及 Runtime 适配已通过 CGO 禁用测试及依赖检查（`evidence/G19-2B.md`）。真实模型、TLS 和独立发布仍待验证。 | G19、G27 | 端到端与发布验收 |
| 12 | 真实语音回归 fixture 的来源与许可 | G28-1 已建立 6 个 fixture 的来源、摘要与回归套件（`evidence/G28-1.md`），但 **6 个 fixture 的许可均为 `unknown`**，未取得可再分发的授权结论 | G28-1（已完成）→ 主控 / 法务 | fixture 分发、回归套件对外发布 |
| 13 | `provider_copy_factor`（native 对输入音频的复制倍数） | G00B-2I 已校准 Intel macOS 上两段 SenseVoice INT8 输入。原始波形峰值为 2.0100 倍（2 秒）和 2.0040 倍（5 秒），含加窗工作区最高 2.0260 倍。历史 5 秒 1.0 来自快照。扩大预算校准仍需覆盖更短分段和其他 provider（`evidence/G00B-2I.md`、ADR `0001-CH`）。 | G00B-2I（已完成） | G07 预算校准、G08 |
| 14 | Fleetkite 桌面是否在 macOS App Sandbox 内，以及 Worker SDK 的 UDS 可达性 | 沙箱应用只能连接自身容器或 App Group 内的 socket；不可达时该接入方只能改用 Embedded 或 HTTP/WS | G13（机制验证）+ 接入方确认 | PRD 场景表中 Fleetkite 的接入形态 |
| 15 | 兼容矩阵自身的维护成本 | 本表已建立流程与自检命令（G28-2）；但矩阵行随 evidence 增长会持续变长，后续需要主控决定是否把「已实测能力明细」拆成独立文件或加索引分片 | 主控 | 本表可维护性 |

缺口 1–3 未关闭前，`docs/RELEASE.md` 与对外支持矩阵必须列出未支持 / 未验证平台与模型，不得给出「全平台支持」表述。

## v3.1 整改证据

| 能力 | 实测范围 | 证据 |
|---|---|---|
| Embedded Feed 取消与输入缓冲区复用 | macOS amd64 纯 Go、race。Actor 接手后的等待取决于当前同步引擎调用 | [S01-01](../evidence/S01-01.md) |
| Worker 交接后心跳与重启 | macOS amd64 真实 stdio 子进程和 mock 推理。Native 推理作业超时另行验证 | [S04-01](../evidence/S04-01.md) |
| 显式模型归档布局 | macOS amd64 合成归档安装、下载管线、目录导入 | [S07-01](../evidence/S07-01.md) |
| IPC 出站队列和独立心跳容量 | macOS amd64 纯 Go、race 与真实 stdio 子进程。交接前后的写阻塞回收见 S04-03A | [S04-02A](../evidence/S04-02A.md) |
| Worker 心跳帧写入超时与进程回收 | macOS amd64 mock 与 race。交接前后按写入截止回收当前代际；原生重任务截止仍由 S04-03 验证 | [S04-03A](../evidence/S04-03A.md) |
| Worker 请求关联与迟到终态 | macOS amd64 纯 Go 与 race，另以真实 SenseVoice 和 Silero 验证 Worker 背压恢复 | [S04-02B](../evidence/S04-02B.md) |
| 会话同步效果与提交后失败 | macOS amd64 纯 Go、race 与脚本化 VAD | [S02-01](../evidence/S02-01.md) |
| 会话异步结果槽与取消 | macOS amd64 纯 Go 与 race。批次数和逻辑文本字节上限均已验证，见 S10-03 | [S02-02](../evidence/S02-02.md) |
| Embedded 会话名额与清退 | macOS amd64 mock 与 race。统一计算 opening 和活动会话，音频及模型租约结算后归还名额。原生硬回收留待 S09-02 | [S03-01](../evidence/S03-01.md) |
| Embedded 会话墙钟与空闲期限 | macOS amd64 mock、假时钟和重复 race。测试覆盖阻塞投递、drain 与同步引擎调用 | [S03-02](../evidence/S03-02.md) |
| Worker 入站 PCM 占用 | macOS amd64 mock 与真实 stdio 子进程。Host route 4 MiB、单会话 1 MiB，包含在途 Feed，另有单 reader 帧及传输缓冲 | [S04-02C](../evidence/S04-02C.md) |
| Serve 模式与 Worker 传输配置 | macOS amd64 mock 与 race。显式命令行覆盖 YAML，默认 Worker stdio，未接入的 Worker 传输在初始化前拒绝 | [S05-01](../evidence/S05-01.md) |
| Worker 能力声明和显式 mock | macOS amd64 mock 与 race。Worker 返回 worker 模式，synthetic 标记可见，混合 provider 保留 catalog 安装共享锁；TTS 尚未接入 Worker | [S05-02](../evidence/S05-02.md) |
| Worker 逐帧音频准入确认 | macOS amd64 真实 stdio 子进程及 mock 推理。旧握手兼容，确认丢失时释放会话，原生背压复验见 S04-N1 | [S01-02A](../evidence/S01-02A.md) |
| 模型存储校验与取消 | macOS amd64 模拟制品与 race。Linux / Windows 只交叉编译 | [S07-02](../evidence/S07-02.md) |
| 默认 catalog 真实归档安装 | macOS amd64 上 SenseVoice 与 Kokoro 均完成导入、校验、加载和原生推理，也从官方 HTTPS 下载到空缓存并通过独立校验 | [S07-03](../evidence/S07-03.md)、[S07-03-R](../evidence/S07-03-R.md) |
| Silero 单文件安装 | macOS amd64，从官方 HTTPS 安装 ONNX 和固定来源的许可文件，再独立校验，并与 SenseVoice 一起完成原生转写 | [S07-04](../evidence/S07-04.md) |
| Embedded Serve/CLI Smart 改写 | macOS amd64 fake provider 与 race。覆盖实际改写调用、Raw/assessment 隔离、失败回退和释放 | [S06-01](../evidence/S06-01.md) |
| Worker 重任务的硬截止与重启 | macOS amd64 真实 stdio 子进程及模拟解码器。卡住期间收到 pong，随后旧请求和会话失败、新代际可用；真实模型复验见 S04-N1 | [S04-03](../evidence/S04-03.md) |
| 离线 ASR 软截止 | 阻塞替身验证会话到期报错、迟到结果丢弃，模型和音频租约在 Decode 返回后释放。真实 native 断点尚待复验 | [S09-02A](../evidence/S09-02A.md) |
| 在线 ASR 软截止与清退 | 阻塞替身覆盖 Feed、DecodeAvailable、Partial、Finish 和零音频 Finish。超时先报终态、丢弃迟到结果，stream 和模型在任务退出后清退。真实 native 模型待验证 | [S09-02B](../evidence/S09-02B.md)、[S09-02C](../evidence/S09-02C.md) |
| Embedded TTS 合成软取消 | 非协作替身验证调用方取消可返回，迟到 stream 在任务清退时关闭并释放模型。已交付 stream 的读取和关闭另行验收 | [S09-02D](../evidence/S09-02D.md) |
| Worker 原生产品背压复验 | macOS amd64 使用真实 SenseVoice/Silero 验证 REST 429 和 Retry-After、WebSocket 背压与正常关闭、卸载负载后恢复识别。Windows 仅编译测试清退辅助文件，完整 native 构建缺少 Windows C 工具链 | [S04-N1](../evidence/S04-N1.md) |
| Serve 连接与 HTTP 期限 | Serve 默认设为 64 个连接名额。本地 TCP/TLS 测试覆盖限额、升级连接计数和关闭唤醒；HTTP header 和空闲超时已验证，请求级期限由 S08-01B 验收 | [S08-01A](../evidence/S08-01A.md) |
| 音频重采样生命周期 | 16 kHz 等速率及 44.1/48 kHz 转 16 kHz 验证分块一致；Flush 结束流，Reset 后可继续使用 | [S11-01](../evidence/S11-01.md) |
| HTTP 与 Worker 指标镜像 | 回环验证每个 handler 最多一个在途拉取。Worker mock 验证当前代际的 1 秒快照、并发调用、断线和重启；镜像不可用时继续提供本地指标 | [S08-02A](../evidence/S08-02A.md)、[S08-02](../evidence/S08-02.md) |
| WebSocket 逐帧音频准入 | SDK 显式协商。回环验证旧模式、准入偏移、超时未知、断链以及准入先于终态；真实远程 Worker 待验证 | [S01-02B](../evidence/S01-02B.md) |
| 改写 provider 构造 | CLI 复用共享工厂；离线测试覆盖本地/云端授权和托管路径。Worker 接线仍由 S06-02 验收 | [S06-02A](../evidence/S06-02A.md) |
| Embedded 独立改写调度 | 模拟 rewriter 验证结果与回退、排队取消及运行中取消。独立改写进入 ASR 和 TTS 使用的同一 heavy scheduler，HTTP 与 Worker 接线留待 S06-02 | [S06-02B](../evidence/S06-02B.md) |
| Worker 独立改写 IPC | Host 和客户端回环测试覆盖显式协商、旧握手、定向取消、代际淘汰、原文保护和载荷限额。生产组合根与真实模型留待 S06-02 | [S06-02C](../evidence/S06-02C.md)、[S06-02D](../evidence/S06-02D.md) |
| 托管 llama-server 启动验证 | macOS amd64 的固定 b13051 通过 generation 和 embedding 的认证、模型身份及正常退出检查。未验证其他 build 或平台 | [E03-01](../evidence/E03-01.md) |
| 本地 Qwen Q8 Embedding | macOS amd64 的 Embedded 实际 CLI、HTTP、受管 b13051 及已校验本地制品。批次 1024 维、真实 token、卸载重载及正常清退已验证。 | [E08-01](../evidence/E08-01.md) |
| Worker Qwen Q8 Embedding | macOS amd64 使用真实 stdio、独立 owner 与本地 Q8。原生及 OpenAI HTTP 编码、Worker 强杀后清退及重启通过。 | [E08-02](../evidence/E08-02.md)、[E08-03](../evidence/E08-03.md)、[E09-01](../evidence/E09-01.md) |
| 本地 Qwen3.5 改写 | macOS amd64 通过已校验本地模型和 Embedded 验证 Smart 转写、独立改写、回退和 assessment raw。 | [E04](../evidence/E04.md)、[E05](../evidence/E05.md) |
| macOS Worker 托管 Qwen3.5 | 真 SenseVoice、Silero 和 Qwen3.5 验证 Smart、Rewrite、超时回退和清退。旧 Worker 被强杀且 owner 暂停时，Supervisor 等待清退回执后才启动替代 Worker。回执缺失或超时会停止重启并返回错误。 | [S06-02P](../evidence/S06-02P.md) |
| Go SDK、CLI 与检索示例 | macOS amd64 Embedded，Go Remote Runtime、CLI 一次性本地与远端两种方式，以及纯 Go 工具检索示例通过真实 Qwen Q8 验收 | [E09-02](../evidence/E09-02.md)、[E09-03](../evidence/E09-03.md)、[E10](../evidence/E10.md) |
| 托管 llama-server 自动端口 | 模拟启动和本机子进程测试验证冲突检测、有界重试和显式端口兼容。重试仍需旧进程确认退出 | [E03-02](../evidence/E03-02.md) |
| llama-server 启动与清退 | macOS amd64 测试子进程与 race；Windows amd64 CGO0 交叉编译。原生模型和 Windows 运行待验证 | [S09-01](../evidence/S09-01.md) |
| llama-server 生成与向量实例选项 | macOS amd64 fake starter 与 race。生成保留原启动参数，向量使用 E00 的 Qwen 参数；产品实例原生复验见 E03 | [E03A](../evidence/E03A.md) |
| Qwen 生成与 Embedding 运行时验证 | macOS amd64 真实模型、llama.cpp b13051。Embedding 原生 1024 维和真实 token 计数，产品集成及质量待验收 | [E00](../evidence/E00.md) |
| Embedding Core 数值、批次及向量空间身份 | macOS amd64 纯 Go、fake provider 与 race；真实批次、tokenizer 和检索质量继续由 E07/E12 验证 | [E06](../evidence/E06.md) |
| Qwen3-Embedding-0.6B Q8_0 的 Core 降维与 token 准入 | macOS amd64，固定 b13051。本机真实 tokenizer 和向量通过；256 维仅由测试声明，生产 provider 宣告 1024 维 | [E07D](../evidence/E07D.md) |
| 本地 Embedding 选型 | macOS Embedded 与 Worker 实测 Qwen Q8、Qwen Q4（1024 维）和 EmbeddingGemma Q8（768 维）的三个 profile、独立向量空间与真实 token 对照。 | [E07](../evidence/E07.md) |
| Embedded TTS 流清退 | 模拟 provider 验证读取串行、关闭取消、活动读取完成后释放模型，以及迟到音频流关闭前保留重任务槽。真实 provider 并发行为待验证 | [S09-02E](../evidence/S09-02E.md) |
| 托管 llama-server 进程组清退 | Darwin amd64 验证组长先退出、忽略 TERM 的后代清退、无关进程存活及 b13051 两种模式正常停止。Darwin arm64、Linux 和 Windows 仅交叉编译；Worker 崩溃时的嵌套清退待验证 | [E03-03](../evidence/E03-03.md) |
| Linux 托管 llama-server 进程组清退 | Linux amd64 OrbStack 真实合成子进程的包级 race 及定向十次复跑通过。降权辅助进程的真实 EPERM race 夹具通过十次。真实模型和离组后代未验证 | [E03-04](../evidence/E03-04.md)、[E03-04R](../evidence/E03-04R.md)、[E03-04P](../evidence/E03-04P.md) |
| Windows Job Object 基础封装 | Windows amd64 和 arm64 交叉编译通过；启动接线与真实进程清退待验证 | [E03-05A](../evidence/E03-05A.md) |
| VAD 清退与 Finish 软取消 | 测试 VAD 验证活动调用期间不关闭底层，调用方停止等待后仍可完成排空。Darwin amd64 验证真实 Silero、SenseVoice/Silero Worker 过载恢复及 Kokoro 合成；真实 native 阻塞竞态未验证 | [S09-02](../evidence/S09-02.md) |
| Embedding 离线质量指标 | 合成样本验证空间检查、余弦排序、检索评分、CER/WER 和 P95。真实数据及模型 A/B 待验收 | [E11A](../evidence/E11A.md) |
| 模型驻留规格保护 | mock 验证 READY 与 LOADING 期间拒绝同 ID 的不同规格，以及配置和租约快照隔离。复合身份共存待验收 | [S10-01A](../evidence/S10-01A.md) |
| 离线质量数据锁 | 合成开发集和保留集验证 SHA-256、来源和许可字段、分区内相关性标注及严格缺件失败。人工审核数据和模型质量待验收 | [E11B](../evidence/E11B.md) |
| Embedding 关键词基线 | 合成数据验证多语言 BM25 分词、固定排序和检索指标。真实语料的基线分数待验收 | [E11C](../evidence/E11C.md) |
| 模型复合身份驻留 | mock 验证同身份合并加载、异身份独立租约、按 ID 汇总和清退，以及原加载入口兼容。Embedded 接线与真实模型待验收 | [S10-01B](../evidence/S10-01B.md) |
| Embedding 离线检索基线报告 | 合成数据验证开发和保留集独立报告，按语言与领域宏平均，严格模式缺件失败。真实数据与模型质量待验收 | [E11D](../evidence/E11D.md) |
| 评测数据预检 | `make quality-preflight` 对指定数据集检查文件哈希、保留集规模、域分布及内容重复。合成数据的正常、缺件、重复、域分布不足和损坏路径已验证。人工标注、许可及真实模型质量待验收 | [E11](../evidence/E11.md) |
| Embedded 统一模型驻留 | mock 验证同 ID 的在线与离线模型独立驻留、状态汇总及清退；macOS amd64 的真实 Kokoro 合成和 SenseVoice/Silero Worker 过载恢复通过 | [S10-01](../evidence/S10-01.md) |
| Qwen 实验制品锁 | 两份缓存制品的大小与 SHA-256 匹配固定发布；正式许可准入与分发待补证 | [E02A](../evidence/E02A.md) |
| 模型驻留估算配额 | race 测试覆盖并发准入、溢出、关闭与幂等释放。产品接线和实际 RSS 待验收 | [S10-02A](../evidence/S10-02A.md) |
| Qwen 受限候选 | Catalog 识别 Embedding task。四份固定制品均已通过显式下载、校验及本机推理 | [E02](../evidence/E02.md) |
| Embedded 驻留估算准入 | 模拟测试验证共享身份计费、超限拒绝、锁和租约归还，以及 Runtime 关闭时停止准入。provider 估算与真实 RSS 待验收 | [S10-02B](../evidence/S10-02B.md) |
| 空闲驻留清退 | race 验证按驻留身份选择和清退最久未使用的空闲模型，以及并发获取、关闭和租约保护 | [S10-02C](../evidence/S10-02C.md) |
| Parakeet V3 候选归档 | 官方归档的大小及 SHA-256 与发布资产一致，已核对路径、文件和许可来源。转换溯源、适用许可和 native 运行待验收 | [S14-03A](../evidence/S14-03A.md) |
| Embedded 驻留额度重试 | 模拟测试验证配额不足时清退空闲身份后重试，活动身份受保护，过大估算不清退其他模型 | [S10-02D](../evidence/S10-02D.md) |
| Parakeet V3 受限目录项 | macOS amd64 显式下载及校验通过。安装排除 WAV，Embedded/Worker 真实转写通过 | [S14-03](../evidence/S14-03.md) |
| Embedded TTS 工作区估算 | 模拟验证合成前预算准入、取消后等待流清退和租约归还。实际 workspace 与 RSS 待验收 | [S10-02E](../evidence/S10-02E.md) |
| Sherpa 离线 ASR 家族选择 | 纯 Go 与 native 定向测试验证显式 ID，macOS amd64 真实 SenseVoice 英文转写通过；后续 Parakeet 实验见 S14-02 | [S14-01](../evidence/S14-01.md) |
| Embedded 离线 ASR 工作区估算 | 模拟验证实际解码前的工作区准入与软取消后的安全归还。实际 workspace 与 RSS 待验收 | [S10-02F](../evidence/S10-02F.md) |
| Embedded 在线 ASR 工作区估算 | 模拟验证流准入、保留 partial 能力以及底层关闭后归还工作区。真实流未验收 | [S10-02G](../evidence/S10-02G.md) |
| Embedded 离线 VAD 工作区估算 | 模拟验证创建前准入、失败退款，以及底层会话关闭后归还额度。真实 VAD 工作区大小待实测 | [S10-02L](../evidence/S10-02L.md) |
| Embedded Silero 工作区争用 | macOS amd64 真实 Silero 与 SenseVoice 验证第二会话超额拒绝、转写后清退与重试；RSS 仅作观测 | [S10-02M](../evidence/S10-02M.md) |
| Embedded 双 ASR 模型预算切换 | 模拟 SenseVoice 与 Parakeet 验证显式选型、活动保护、空闲驱逐、重用与切回；真实双模型验收另计 | [S14-04A](../evidence/S14-04A.md) |
| Embedded 真实双 ASR 模型预算切换 | macOS amd64 使用已锁定 Parakeet、SenseVoice 和 Silero 验证活动保护、空闲驱逐、切换和非空 assessment/raw 输出。规模与质量未测 | [S14-04B](../evidence/S14-04B.md) |
| Embedded 离线取消结算 | macOS amd64 真实 Silero 与受控 SenseVoice 解码验证 VAD 关闭后先归还其工作区，解码返回后归还音频、解码工作区和会话名额 | [S10-02N](../evidence/S10-02N.md) |
| Parakeet 离线质量评分 | 合成文本验证分组 macro WER/CER、短词错误计数和原文保护；尚无真实语料评分 | [S14-05A](../evidence/S14-05A.md) |
| Parakeet 离线语料加载 | 合成清单验证字段、样本和字节限额、SHA-256 与路径校验；Windows 仅交叉编译 | [S14-05B](../evidence/S14-05B.md) |
| Parakeet 原生离线评分入口 | macOS amd64 用真实 Parakeet、SenseVoice 与合成 WAV 验证 assessment/raw 收集、聚合和显式不支持语言计数；真实语料评分待验收 | [S14-05C](../evidence/S14-05C.md) |
| 双 ASR 本机验证 | macOS 使用 20 条合成语音验证分组 WER/CER、单词和语言拒绝，并采集真实模型的线程、冷暖调用、RSS、切换和混合负载结果。 | [S14-05](../evidence/S14-05.md)、[S14-06](../evidence/S14-06.md) |
| Parakeet 本地产品链路 | macOS 默认保持 SenseVoice。导入并显式启用 Parakeet 后，CLI、Embedded、Worker、Go SDK 的 REST 与离线 WS、OpenAI HTTP 子集均实测通过。 | [S14-07](../evidence/S14-07.md) |
| 驻留预算版本估算映射 | 模拟验证精准版本匹配、私有快照、缺估算拒绝，命令接线另验收 | [S10-02P1](../evidence/S10-02P1.md) |
| CLI 与 Serve 驻留预算 | 显式 YAML 预算接入本地命令、Embedded Serve 和 Worker；配置、mock 准入与传递测试通过 | [S10-02P2](../evidence/S10-02P2.md) |
| HTTP 上传读期限 | 真实 loopback 验证慢上传、未读请求体清理和连接复用；路由启用另验收 | [S08-01B1](../evidence/S08-01B1.md) |
| TTS 请求体积限制 | 单独 SpeechHandler 与 Service 共用 JSON 体积上限；声明和读入超限均在合成前拒绝 | [S08-01B2](../evidence/S08-01B2.md) |
| 转写请求体积限制 | 单独转写 handler 与 Service 对已声明或实际读取的超限返回结构化 413，保留文件最后的流式路径和音频时长错误 | [S08-01B3](../evidence/S08-01B3.md) |
| 真实 Serve 驻留预算 | macOS amd64 两种运行模式均验证低预算返回 HTTP 429 和资源耗尽码，足额返回非空 assessment/raw | [S10-02P3](../evidence/S10-02P3.md) |
| Parakeet V3 实验适配器 | macOS amd64 的固定本地制品通过真实英文合成语音转写、warmup 和关闭；跨语言、质量、性能和正式分发待验收 | [S14-02](../evidence/S14-02.md) |
| Embedded 真实驻留预算测量 | macOS amd64 验证真实 SenseVoice 与 Kokoro 同时驻留、解码和流清退。单进程历史 RSS 峰值为 804,175,872 字节；生产估算和真实在线模型仍待验证 | [S10-02H](../evidence/S10-02H.md) |
| Worker 原生日志行边界 | 超长逻辑行全部丢弃，合法完整行沿用脱敏。race 验证分块和 EOF 边界 | [S12-02A1](../evidence/S12-02A1.md) |
| Session 累计最终段限额 | 模拟验证按 UTF-8 字节累计、整段拒绝和唯一终态。预览、完整 payload 与上游结果缓存另验收 | [S10-03A](../evidence/S10-03A.md) |
| Worker 父进程 stderr 行边界 | race 验证完整行脱敏、超长行丢弃、总容量与并发写入 | [S12-02A2](../evidence/S12-02A2.md) |
| Worker 父进程日志字段 | 每代最多 128 条允许值的 adaptive transition，其余日志仅统计省略量；真实 Worker 子进程验证 | [S12-02A3](../evidence/S12-02A3.md) |
| Worker 日志负载下 IPC | Unix 真实子进程与有限合成 stderr 负载验证握手、在途 ping/pong、关闭与回收 | [S12-02A4](../evidence/S12-02A4.md) |
| Worker 原生库日志内容 | 生产日志仅记录固定汇总和计数；Darwin 真实模型 Worker 的自适应转换与关闭回归通过 | [S12-02A5](../evidence/S12-02A5.md) |
| Worker 清退日志隔离 | 每个 Supervisor 最多一个输出 goroutine 和一个待处理批次；阻塞清退诊断的测试覆盖 Worker 重启与关停 | [S12-02A6](../evidence/S12-02A6.md) |
| Worker 父子进程路径脱敏 | 共用路径元素规则，保留合法 adaptive 字段值；race 与全仓检查通过 | [S12-02A7](../evidence/S12-02A7.md) |
| ASR 结果批次限额 | 模拟验证离线和在线结果在缓存前按结果数和 UTF-8 字节限额拒绝；自定义离线预览亦受限 | [S10-03B](../evidence/S10-03B.md) |
| 会话后处理结果限额 | 模拟验证在线和离线共用 4 MiB 文本及 256 条警告上限；超限回退原文 | [S10-03C](../evidence/S10-03C.md) |
| Session 完成转写逻辑载荷 | 模拟验证逻辑文本 8 MiB、段数 8192 与警告 512 上限和单一失败终态；IPC 帧限制独立 | [S10-03D](../evidence/S10-03D.md) |
| ASR 和改写的异步结果预算 | 每会话 16 MiB，ASR 工作单元预留 64 KiB，改写任务预留 8 MiB；真实 Session 与模拟 provider 的低限额回归通过 | [S10-03E](../evidence/S10-03E.md)、[S10-03F](../evidence/S10-03F.md) |
| Session 直接入队与总结果预算 | 直接入队按载荷 UTF-8 字节计费；模拟验证超额拒绝和终态回收，Darwin 真实 Worker 识别回归通过 | [S10-03G](../evidence/S10-03G.md)、[S10-03](../evidence/S10-03.md) |
| 上传读超时错误 | HTTP/1.1 真实慢上传返回结构化 408，优先保留 413 和已提交响应；HTTP/2 见 S08-01B7 | [S08-01B4](../evidence/S08-01B4.md) |
| 改写术语拒绝告警 | 用模拟 provider 验证漏词与替换的固定原因及原文回退，告警不含术语值 | [E05D](../evidence/E05D.md) |
| Web 麦克风权限等待 | 15 秒上限和晚到流清退已由 Node 模拟验证；真实浏览器权限交互待验收 | [S11-03A](../evidence/S11-03A.md) |
| Audio REST 上传读时限 | 注入 ServiceOptions 后仅启用两个 Audio REST POST；HTTP/1.1 真实连接覆盖 408、拒绝优先和连接复用 | [S08-01B5](../evidence/S08-01B5.md) |
| Web 流式重采样 | 44.1/48 kHz 到 16 kHz，Node 合成信号验证带内增益、阻带抑制、分块和 Flush；实际浏览器待验证 | [S11-03B](../evidence/S11-03B.md) |
| Web AudioWorklet 重采样接线 | 16 kHz 直通，44.1/48 kHz 转为 16 kHz PCM，Node 模拟验证尾帧、取消、背压；浏览器待测 | [S11-03C](../evidence/S11-03C.md) |
| Serve 音频上传读取限时配置 | 默认 5 分钟，`0s` 显式关闭；共享 Serve 路由接线通过测试 | [S08-01B6](../evidence/S08-01B6.md) |
| HTTP/2 上传读取期限 | 真实本地 TLS 同连接慢流获结构化 408，前后健康流正常；发送结果受 Go 版本与流状态限制 | [S08-01B7](../evidence/S08-01B7.md) |
| Chrome AudioWorklet 合成音源 | 真实本机 Chrome 158 实测 44.1/48 kHz 降采样与尾帧；模拟授权取消后晚到音轨停止。设备和真实提示未测 | [S11-03D](../evidence/S11-03D.md) |
| REST 响应写出时限原语 | HTTP/1.1 真连接验证不读响应时写入有界、健康连接复用；待接生产 REST 路由 | [S08-01B8](../evidence/S08-01B8.md) |
| Chrome 麦克风授权与 48 kHz 回退 | Chrome 158 使用合成流验证 15 秒超时、晚到音轨停止、生产入口回退和关闭；真实权限与设备未验证 | [S11-03E](../evidence/S11-03E.md) |
| Web 录音与设备丢失 | Chromium 内置麦克风已通过实录、刷尾和重录。Safari 26.6.2 WebDriver 使用模拟设备通过采集、重采样、刷尾及注入断开后的释放和重录。普通 Safari 实录和原生权限弹窗已验证，48 kHz 音轨输出 16 kHz PCM，停止后尾帧和资源释放通过。实体拔插及 Firefox 实录待验收 | [S11-03](../evidence/S11-03.md) |
| HTTP 响应 flush 错误 | 限额、上传时限和请求日志包装器均保留底层 flush 错误；现有 HTTP 与 WS race 测试通过 | [S08-01B9](../evidence/S08-01B9.md) |
| HTTP TTS WAV 输出时长 | 默认 10 分钟，计入块间静音，超限返回 413。模拟运行时覆盖单声道、立体声、边界和流关闭 | [S11-02A](../evidence/S11-02A.md) |
| 转写成功响应写出时限 | 模拟验证 text、json、verbose_json 的可选写入及 flush 时限。Serve 配置和真实网络验收待接入 | [S08-01B10](../evidence/S08-01B10.md) |
| TTS WAV 响应写出时限 | 模拟验证 WAV 完成和流关闭后才设期限，覆盖写入及 flush。Serve 配置和真实网络验收待完善 | [S08-01B11](../evidence/S08-01B11.md) |
| Serve 音频 REST 响应写出时限 | 默认 5m，0s 禁用。Embedded 和 Worker 的共享 handler 使用模拟 Runtime 验证两条路由，真实连接另验 | [S08-01B12](../evidence/S08-01B12.md) |
| 音频 REST HTTP/1.1 写出隔离 | 本机真 TCP、模拟 Runtime。转写及 TTS 均验证慢读超时、禁用对照和健康连接复用 | [S08-01B13](../evidence/S08-01B13.md) |
| 音频 REST HTTP/2 写出隔离 | 本机 TLS HTTP/2 测试服务与模拟 Runtime 验证慢读写超时及同连接健康流。CLI Serve 的 HTTP/2 配置未验收 | [S08-01B14](../evidence/S08-01B14.md) |
| HTTP TTS 原生时长限额 | Darwin amd64 真实 Kokoro 验证 413、完整非静音 24 kHz WAV、模型引用归零及卸载 | [S11-02B](../evidence/S11-02B.md) |
| HTTP TTS 客户端断开 | 本机 HTTP/1.1 TCP 与模拟 Runtime 验证阻塞读帧收到取消、流只关闭一次，后续新连接可合成 | [S11-02C](../evidence/S11-02C.md) |
| Worker 真实模型过载诊断 | Darwin amd64 受控 CPU 压力一轮通过、一轮在 REST 探测等待响应头时达到测试总时限。压力因果和会话终止原因待定位 | [S04-N1R2](../evidence/S04-N1R2.md)、[S04-N1R3](../evidence/S04-N1R3.md) |
| Darwin Worker 崩溃后的托管进程 | 使用生产 starter 的合成夹具确认 Stop 会清退；模拟 Worker 硬杀后托管进程仍存活。真实 Worker IPC 清退待验收 | [S06-02PA](../evidence/S06-02PA.md) |
| Darwin Worker IPC 崩溃清退基线 | 生产 Supervisor、stdio IPC 和合成托管进程验证正常关闭，强杀时受管进程继续运行。产品清退仍待验收 | [S06-02PB](../evidence/S06-02PB.md) |
| HTTP/2 TTS 单流取消 | 本机 TLS HTTP/2、模拟 Runtime，验证单流取消后恰好关闭一次，同一连接健康流在取消前后通过 | [S11-02D](../evidence/S11-02D.md) |
| Darwin 独立托管进程清退 | 合成 Worker 通过真实 stdio 验证正常关闭、启动中和握手后强杀；继承阻塞读端的取消与回调失败均可回收。产品 Worker 接线、外层清退回执和逐平台验收仍待完成 | [S06-02PC](../evidence/S06-02PC.md) |
| Darwin owner 启动和就绪帧 | 私有管道编解码已通过限额、字段校验和脱敏错误测试。入口及实际描述符生命周期另验 | [S06-02PD](../evidence/S06-02PD.md) |
| 双 ASR 性能样本聚合 | 合成样本验证按模型、线程数和冷热状态分组，汇总延迟、RTF、RSS 和失败数。真实模型性能与采样待验 | [S14-06A](../evidence/S14-06A.md) |
| Worker 真实负载会话诊断 | 单次原生复跑确认三会话 BACKPRESSURE 后正常关闭、REST 429 及后续恢复。间歇超时根因仍待定位 | [S04-N1R4](../evidence/S04-N1R4.md) |
| Darwin Worker 私有 owner 入口 | 真实继承管道与合成托管进程验证就绪、限时及关闭清退。产品 Worker 调用、外层清退回执和真实模型验收待完成 | [S06-02PE](../evidence/S06-02PE.md) |
| 双 ASR 原生资源采集 | Darwin amd64 上两模型、1/2 线程的 16 次解码及当前 RSS 采集通过。单一合成 WAV；完整性能与混合负载未验 | [S14-06B](../evidence/S14-06B.md) |
| Worker 原生负载会话创建诊断 | 测试夹具区分创建拒绝、连接关闭和无结果等待超时；本机真实过载回归通过。既往间歇超时仍待定位 | [S04-N1R5](../evidence/S04-N1R5.md) |
| Darwin 私有 owner 调用端 | 继承管道通过就绪、延迟、取消、EOF、退出和有界等待验证。待真实私有入口跨进程合成验证及产品接线 | [S06-02PF](../evidence/S06-02PF.md) |
| Darwin 私有入口跨进程清退 | 真实 Worker 私有入口与合成服务验证正常关闭及调用进程强杀后的退出，三次定向 race 通过。生产调用、外层回执与真实模型待验 | [S06-02PG](../evidence/S06-02PG.md) |
| 双 ASR 原生切换耗时与 RSS | Darwin amd64 使用已锁定模型和单条合成 WAV 完成四次转写，记录调用耗时和进程当前 RSS；切换、预算和资源归还断言通过 | [S14-06C](../evidence/S14-06C.md) |
| Darwin owner 清退回执编解码 | 固定单字节后必须收到 EOF；空管道、额外字节、读写失败均拒绝确认。描述符传递另验 | [S06-02PH](../evidence/S06-02PH.md) |
| Darwin owner 私有入口发送清退回执 | 真实继承管道与合成服务验证清退成功后发回执、失败无确认、旧入口兼容。外部观察者与产品接线另验 | [S06-02PI](../evidence/S06-02PI.md) |
| Darwin owner 清退回执跨进程验证 | 真实 Worker 私有入口配合合成服务，外部观察者在正常关闭和调用进程强杀后收到回执与 EOF，并确认服务已退出。生产接线和外层等待策略待验 | [S06-02PJ](../evidence/S06-02PJ.md) |
| Embedded / Worker Smart 转写与独立 HTTP 改写 | Mac 同机真实 SenseVoice、Silero 和 Qwen 验证两模式的 HTTP 链路。80 次真实请求均返回 200，76 次采用模型输出，4 次触发保真回退。上游 503、超时和 assessment/raw 回归通过。Worker 自行托管另验 | [S06-02](../evidence/S06-02.md) |
| 音频 REST 请求限额 | Mac 本机 HTTP/1.1 和 HTTP/2 慢读写回归通过，故障注入使用模拟 runtime。真实 SenseVoice 和 Silero 验证 Embedded、Worker 足额转写及低驻留额度 429 | [S08-01B](../evidence/S08-01B.md) |
| TTS 分块与 WAV 响应预算 | Mac Embedded 真 Kokoro 返回非静音 WAV，低时长限额返回 413，模型引用归还。分块及客户端断开路径通过受控测试 | [S11-02](../evidence/S11-02.md) |

---

## Desktop V2 分平台与发布兼容矩阵（D10）

> 严格区分：`已验证`（对应 `PASS`）与 `未验证`（对应 `BLOCKED` / `DEFERRED`），缺真实硬件/平台/签名证书的项如实标注 `BLOCKED` 及解除条件。

| 能力 / 平台对象 | 平台 | 状态 | 结论标签 | 证据 | 日期 | 备注 |
|---|---|---|---|---|---|---|
| Desktop V2 全服务 Wails 接线与前后端构建 | `macOS amd64` | 已验证 | `PASS` | `evidence/D10.md` | 2026-12-13 | Wails v3.1.0 10 项服务与事件总线全量注册，UI 主二进制 `VoxkiteDesktop` 零推理 CGO 依赖；前端 9 文件 27 用例通过并完成 Vite 构建 |
| Desktop V2 `.app` 打包、RPATH 重定位与 `env -i` 离线推理 | `macOS amd64` | 已验证 | `PASS` | `evidence/D10.md` | 2026-12-13 | `package-macos.sh` 生成 `x86_64` 包，`check-native-bundle.sh` 退出码 0；重定位至 `/tmp/voxkite-d10-reloc/Voxkite.app` 后在 `env -i` 下完成 `/healthz`、`/readyz`、`/v1/models`、SenseVoice WAV 转写与 SIGTERM 0 孤儿退出 |
| Desktop V2 ≥30 次连续听写与混合能力并发集成 | `macOS amd64` | 已验证 | `PASS` | `evidence/D10.md` | 2026-12-13 | `TestE2E_ContinuousDictation30Samples`（32 次样本、0 重复/误投递、Fast 零 LLM）与 `TestE2E_SharedDaemonMixedCapabilities`（SenseVoice + Fast + Kokoro WAV 导出 + 空闲释放 + 干净退出）`-race` 全通过 |
| Desktop V2 Apple 代码签名与公证 (Gatekeeper) | `macOS amd64` | 未验证 | `BLOCKED` | `evidence/D10.md` | 2026-12-13 | 本机无 Apple Developer ID 签名证书，`codesign` / `notarytool` 未执行；解除条件：导入 Developer ID Application 证书与公证凭据后执行签名与 `spctl --assess` |
| Desktop V2 原生构建与运行验收 | `macOS arm64` | 未验证 | `BLOCKED` | `evidence/D10.md` | 2026-12-13 | 缺 Apple Silicon 实机，严禁以 amd64 或 Rosetta 转译替代；解除条件：在真实 `darwin/arm64` 设备执行 `package-macos.sh` 与 `go test -race ./tests/...` |
| Desktop V2 原生构建、Named Pipe 与运行验收 | `Windows amd64` | 未验证 | `BLOCKED` | `evidence/D10.md` | 2026-12-13 | 缺 Windows 实机；解除条件：在真实 Windows x64 环境构建并验证 WebView2、Windows 热键/Focus/Deliverer 与安装包 |
| Desktop V2 桌面端发布 | `Linux` | 未验证 | `DEFERRED` | `evidence/D10.md` | 2026-12-13 | Core 保留 Linux 支持，Desktop V2 P0 范围不包含 Linux 桌面端分发 |
| Desktop V2 麦克风预热复用、热键防抖与休眠/权限自愈（D11） | `macOS amd64` | 已验证 | `PASS` | `evidence/D11.md` | 2026-12-13 | 真实 CoreAudio 冷热 A/B 加速 1.62x、60s 空闲自动回收、停止后零后台录音、20 轮连续启停、CGEventTap 重建与剪贴板 55ms 条件恢复全部通过 |
| Desktop V2 批量转写、真实时间戳字幕、划词朗读与应用 Profile（D12） | `macOS amd64` | 已验证 | `PASS` | `evidence/D12.md` | 2026-12-13 | 真实 `voxkite serve`（SenseVoice + Silero + Kokoro）验证受控解码 0 残留、段级时间戳 SRT/VTT 导出、密码框拦截与异常回退 `fast`、13 项 Wails 服务接线与 Vitest 30/30 通过 |
| Desktop V2 自动词汇学习与受控上下文感知（D14） | `macOS amd64` | 已验证 | `PASS` | `evidence/D14.md` | 2026-12-13 | 默认关闭、正例 11/11（100% 召回）、负例 0/12（密码框/未知目标/一般编辑/敏感串 0% 误学）、数据/指令边界隔离、14 项 Wails 服务接线与 Vitest 31/31 通过 |


### macOS Desktop · 2026-12-13 删除保护复验

D02 回修 06（e6fd2eb）在 macOS amd64 经桌面 ModelService 和本机原生 Embedded 服务验证。隔离的 silero-vad v4 加载至 READY，删除返回 removed=true，再次删除返回 NOT_FOUND。原库 SHA-256 未变。未知状态、超时和占用拒绝由服务测试覆盖，未点击用户模型库删除按钮。详见 [D02](../evidence/D02.md)。

### macOS Desktop · 2026-12-13 服务停机保护

[D07](../evidence/D07.md) 以桌面服务配合已安装的 Embedded 和 Worker 验证 SenseVoice 静音会话。即使音频预算瞬时为零，ASR 引用仍占用时，普通停止返回 BUSY。取消并释放后可停机。模型引用与音频租约为不同维度，界面活动数是估算值，非所有任务的精确计数。

### macOS Desktop · 2026-12-13 文本处理

[D05](../evidence/D05.md) 桌面服务与 Embedded Qwen3-0.6B Q4_K_M 验证 Smart 和 Rewrite，Raw/Fast 无 LLM，未启用模型时 Smart 回退 Fast。前端已验证过期响应、参数切换、取消重试及剪贴板不可用；真机视觉回归随整体验收。

### macOS Desktop · 2026-12-13 语音合成

[D04](../evidence/D04.md) 受管 Embedded 已用真实 Kokoro 验证合成与 WAV 导出，播放设备使用替身。导出按已完成正文的参数重新生成，试听独立。Worker 当前未实现 Synthesize，返回 422 UNSUPPORTED。窗口与真实播放设备留待综合验收。

### macOS Desktop · 2026-12-13 系统听写

[D06](../evidence/D06.md) 每个会话独立保留焦点，拒绝不可验证的目标、复杂和多条剪贴板备份。已实测命名 NSPasteboard 及原生 NSPanel，真实外部编辑器投递待综合验收。

### macOS Desktop · 2026-12-13 设置与历史

[D09](../evidence/D09.md) 词典、历史由设置直达语音输入子页。可选字段 RuntimeSnapshot.managedIdleTimeout 返回本次 UI 启动的当前受管服务配置时长，外部或无法确认时省略。常驻与关闭自动卸载映射到 8760h。性能档位仅保存。关窗策略与设备枚举已覆盖自动化测试，真实关窗与硬件热拔插待综合验收。

### macOS Desktop · 2026-12-13 首页和语音输入

[D01](../evidence/D01.md) 本机桌面增加 SetShortcutCapture(bool) 用于临时隔离热键，桥接不可用时拒绝录入。页内试用不向外投递。实机已验证 Esc 退出、设置提醒及快捷键入口。当前本地重签包显示三项系统权限未齐，真实麦克风及外部投递待验证。

### macOS Desktop · 2026-12-13 开发者接入

[D08](../evidence/D08.md) 将地址和请求示例集中到开发者中心。管理操作独立分区，外部服务仍只读。普通页脚不常驻端点。共享标题与开发者界面跟随字号。未改变 HTTP 协议及凭据作用域。

### macOS Desktop · 2026-12-13 文件识别

[D03](../evidence/D03.md) 文件队列独立选择语言、模型和模式。沿用导出服务及字幕时间轴。Wails WindowFilesDropped 窗口监听只转发文件区的本机路径。编辑稿只保存在当前会话内。

### Parakeet · 2026-12-13 局部 ITN 设置

[D02](../evidence/D02.md) 新增可选配置 `models.parakeet_disable_itn`，默认关闭。仅与 `models.local_parakeet` 同时开启且匹配受支持的本地离线 Parakeet 时，加载该模型会关闭逆文本规范化。其他模型保留全局 `asr.itn`。单独开启新选项不授予加载权限。模型下载、完整性检查及语言限制不变。

[D02 桌面](../evidence/D02.md) 已安装的本地 Parakeet 在模型详情中通过 `ModelService.SetLocalParakeetEnabled(bool)` 显式授权或撤销。可选 `localParakeetEnabled` 仅表示已核实受管进程的生效状态。变更会重启受管服务，忙时拒绝。外部服务不接受此设置。授权不会自动下载或加载模型。

[D09](../evidence/D09.md) 设置四页签共用一份草稿和顶部保存、取消。权限深链定位到隐私与权限，词典和历史仍由语音输入管理。偏好存储格式不变。八页共享标题和顶部留白已设置 Wails 拖拽属性，控件排除。

[D14](../evidence/D14.md) 纠错观察仅限桌面内部调用。未被前端使用的 ObserveCorrection 不再作为 Wails 方法公开，前端不能自行声明已验证目标和投递成功。学习开关、候选管理和撤销入口保持不变。

[D12](../evidence/D12.md) 同名字幕导出保留原件并返回自动编号路径，重试和解码前重新验证文件。文件终态回调可立即开始识别。macOS 划词朗读通过菜单栏触发，仅读取可信选区，不操作剪贴板。语音输入按会话冻结可信应用策略，未匹配或不可信时采用 Fast。

[D14](../evidence/D14.md) macOS 自动词汇学习沿用已保存的开关，新用户默认关闭。仅在可信控件投递成功后观察最多 15 秒。无法验证窗口或插入范围时跳过。已有内容的控件仅接受长度不变的局部纠错。撤销保留用户手动修改过的词条。

桌面端（2026-12-13）沿用原字号偏好，以根字号缩放导航和页面控件，macOS 菜单栏使用单色品牌模板。无配置迁移。

2026-12-13 桌面端沿用原听写快捷键和 HUD 开关，改用非激活胶囊与显式复制。Kokoro 新增英文排版撇号和字母前缀版本数字读法，保留原词典优先级。导航名称及路由不变。

### 2026-12-13 · Kokoro 1.1 的 INT8 和 FP32 选择

macOS amd64、sherpa-onnx-go/v2 v2.0.3 已验证默认 INT8 与可选非量化 FP32 均支持 103 个音色、24 kHz。两版独立安装，使用不同模型 ID。详见 [D04](../evidence/D04.md)。

### 2026-12-13 桌面快捷键显示

首页、引导和录键直接显示「右 Option」「Option + 空格」。已保存的键值和按住、切换行为保持兼容。

macOS 语音输入在网页编辑器优先粘贴。遇到无法无损备份的剪贴板时，自动模式可向已验证的文本框直接输入最多 512 个无控制字符的 Unicode 字符。无法确认写入时保留文本，不自动重发。

macOS 11 及以上的 Voxkite 语音合成和文本处理正文框支持应用内听写。录音期间失焦、修改输入或改变选区时停止自动写入。

2026-12-15 桌面界面第三版分支加入本地外观（默认跟随系统，可固定浅色或深色）。外观即时应用，不参与服务配置保存，旧配置无需迁移。保留原 Logo、AppIcon 与八个路由。Intel macOS 构建、桌面 app/preferences 测试和 Chromium 前端回归已通过；真机录音、热键及播放待验收。见 [D01 验收](../evidence/D01.md#2026-12-15-桌面界面第三版分支验收)。

2026-12-15 桌面 R4 真机反馈回修：维持原有八个一级路由、品牌和本机主题配置；ASR 增加设置视图，录音与批量协议、数据与配置保持不变。跨 ASR 工作页签仍显示实时录音控制，切出试音设置前停止采集。参见 [D01 R4 验收](../evidence/D01.md#2026-12-15-真机反馈回修r4)。

2026-12-27 D07，macOS Intel 安装版 c320bfa 已核对 Silero 实际下载地址、附属文件和来源。Kokoro INT8、FP32 和 Parakeet 支持原安装完整校验，新归档在隔离库导入并完成语音实测。受管桌面仍只自动下载通过验证的通用模型，本地 KWS 独立管理。旧服务不支持 DELETE 时继续跟踪任务。升级后辅助功能与输入监控可能需重新授权。见 [D07](../evidence/D07.md)。

### 2026-12-27 · macOS 模型管理、推理进程与主窗口

- 旧清单继续可用。可通过签名增量新增模型 ID。兼容 Zipformer2 可声明 `asr_family: zipformer2-transducer`，文件角色须唯一，离线与真流式分离。内置模型与已发布增量不可被改写。UI 与受管服务重开后使用同一快照。自动下载、离线导入、唤醒模型的授权范围保持独立。
- 本地导入需明确许可，名录匹配和文件完整性复核通过后才发布。模型目录切换与导入互斥。下载或导入互斥仅限同一模型。Darwin 应用包内的受管推理由同包 worker 管理，同一 LLM 在推理期间不能被卸载，旧版无操作编号的单项卸载会向原服务复核。
- 主窗口禁用整窗滚动与边界回弹，保留内容区、侧栏内部滚动。实测范围见 D01、D07、E03。更新检查因缺少独立发布信息未接入。旧分支的安装包裁剪、重复下载实现及旧录音状态机未合并。
