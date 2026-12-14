# RELEASE.md — Voxkite 发布说明（G27-1）

本文件是 Voxkite 的发布说明、SBOM、checksum 清单、平台支持矩阵与部署步骤的**唯一权威来源**。

**写作规则（不可违反）**

- 平台支持矩阵**只写已验证项**；没有实测证据的条目一律写「未验证」，并给出验证方法。
- 只发布**实际完成**的特性；未完成的能力写在「已知限制与未验证项」，不得出现在特性清单里。
- 许可结论必须能追溯到本机可读的许可证文件或上游归档；**拿不到的一律写 `unknown`**，不推测。
- 签名、公证、上传发布由**维护者**执行。Agent 不上传、不签名、不推送产物。

**本文件对应的任务**：`G27-1`（证据：`evidence/G27-1.md`）。
**基线**：仓库 `main`，Go module `github.com/ipadroid/voxkite`，Go 1.27.4。

---

## 1. 版本与固定依赖

### 1.1 版本号

`voxkite version` 默认打印 `voxkite dev`。发布构建必须用链接期变量注入版本号：

```sh
cd voxkite
go build -ldflags "-X main.version=<版本号>" -o ./bin/voxkite ./cmd/voxkite
```

已实测：`go build -ldflags "-X main.version=0.0.0-test" -o ... ./cmd/voxkite` 后 `voxkite version` 输出 `voxkite 0.0.0-test`（退出码 0）。

> 仓库当前**没有** release tag 机制，也没有版本文件；版本号完全由构建方传入。本次任务未创建 tag、未发布任何产物。

### 1.2 固定依赖（来自 `voxkite/go.mod` / `go.sum`，全部为不可变版本）

| 依赖 | 版本 | 用途 | 许可（本地可确认） |
|---|---|---|---|
| `github.com/coder/websocket` | v1.8.15 | WebSocket（HTTP 实时通道） | ISC（module cache 内 `LICENSE.txt` 全文） |
| `github.com/gen2brain/malgo` | v0.11.28 | 麦克风采集（内含 miniaudio，需 CGO） | Unlicense / 公有领域（module cache 内 `LICENSE`） |
| `github.com/k2-fsa/sherpa-onnx-go/v2` | v2.0.3 | native 推理 Go 绑定（ASR / VAD / TTS） | Apache-2.0（module cache 内 `LICENSE`） |
| `github.com/k2-fsa/sherpa-onnx-go-macos/v2` | v2.0.3 | macOS 动态库（含 dylib） | Apache-2.0（module cache 内 `LICENSE`） |
| `github.com/k2-fsa/sherpa-onnx-go-linux/v2` | v2.0.3 | Linux 动态库（含 so） | Apache-2.0（module cache 内 `LICENSE`） |
| `github.com/k2-fsa/sherpa-onnx-go-windows/v2` | v2.0.3 | Windows 动态库（含 dll） | Apache-2.0（module cache 内 `LICENSE`） |
| `gopkg.in/yaml.v3` | v3.0.1 | 配置解析 | MIT + Apache-2.0 双许可（module cache 内 `LICENSE`；`NOTICE` 属 Canonical Ltd.） |
| `gopkg.in/check.v1` | v0.0.0-20161208181325-20d25e280405 | 仅测试依赖（yaml.v3 的间接依赖） | BSD-3-Clause 文本（module cache 内 `LICENSE`） |

**Go 工具链锁定**：Go 1.27.4（`go.mod` 指令 `go 1.27.4`，实测 `go1.27.4 darwin/amd64`）。
**native 依赖锁定**：`github.com/k2-fsa/sherpa-onnx-go/v2 v2.0.3`；上游 C++ 项目对应
`k2-fsa/sherpa-onnx` v2.0.3（Apache-2.0）。详见 `docs/upstream-lock.md`。

**未确认项**：`sherpa-onnx-go-*` 平台模块内**预编译二进制**（`.dylib` / `.so` / `.dll`）本身的
再分发义务，除模块 `LICENSE`（Apache-2.0）外**未做逐库的第三方声明核查** → `unknown`。

---

## 2. 构建

Voxkite 有两种构建形态，**不可混用**：

| 形态 | 标签 / 环境变量 | 能力 | 产物 |
|---|---|---|---|
| 纯 Go（默认） | `CGO_ENABLED=0` | CLI、HTTP/WS 服务、mock provider、模型管理与下载 | `voxkite`、`voxkite-worker` |
| native | `-tags native`（需 CGO） | 额外具备真实 ASR / VAD / TTS 推理 | `voxkite`、`voxkite-worker` |

### 2.1 纯 Go 构建（无 CGO，可移植）

```sh
cd voxkite
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=<版本号>" -o ./bin/ ./cmd/voxkite ./cmd/voxkite-worker
```

`-trimpath` **必须加**：去掉它会把构建机的绝对路径写进二进制，使 checksum 随构建目录变化。
实测（`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath`，同一台机器连续两次）：

```
f58e09501014f5c46ffe6b37c7929c33fd552d1d523b64933a9830601ab5858d  voxkite
b5485bfd6ef85422a4d1d4e0e4305cf465ae140b986e4ead953afed20e73fde4  voxkite-worker
```

两次构建 `cmp` 结果 `IDENTICAL`（字节一致）。

> **可重现构建的前提：工作树必须是干净的**（重要）。
> Go 会把 VCS 状态写进二进制（`go version -m` 可见 `vcs.revision` / `vcs.time` /
> `vcs.modified`）。**工作树有未提交改动时 `vcs.modified=true`，产物摘要随之改变**：
> 本任务实测同一 commit `cce669c` 下
> - 干净树（`git clone` 到临时目录后 checkout 该 commit）→ `vcs.modified=false`，
>   摘要 **`f58e0950…` / `b5485bfd…`**（与上表一致）；
> - 有未提交改动的树 → `vcs.modified=true`，摘要变为 `4468c0d0…` / `a33caaf2…`。
>
> 两种摘要**各自内部可重现**（同一状态下重复构建字节一致），但**跨状态不可重现**。
> 因此发布构建必须满足：① 在**干净**的工作树或干净的 checkout 上构建；
> ② 若不要求嵌入 VCS 信息，加 `-buildvcs=false`（实测该选项下产物不再含 `vcs.*`，
> 同一源码无论工作树是否干净摘要都稳定）。
>
> **可重现性的边界**：以上只证明**同一台机器、同一 Go 工具链（go1.27.4）**下的一致性。
> 跨机器、跨 Go 工具链版本、跨构建环境（`CGO_ENABLED`、链接器、时区）的可重现性
> **未验证**。发布方若要求跨机可重现，必须在 CI 固定工具链镜像后自行复算。

### 2.2 native 构建（macOS amd64 已实测）

```sh
cd voxkite
go build -tags native -trimpath -ldflags "-X main.version=<版本号>" -o ./bin/ ./cmd/voxkite ./cmd/voxkite-worker
```

native 构建通过 cgo 链接 `sherpa-onnx-go-macos/v2` 内的动态库。上游 cgo 指令把
`LC_RPATH` 写成了 **module cache 的绝对路径**（实测本机为
`$(go env GOMODCACHE)/github.com/k2-fsa/sherpa-onnx-go-macos/v2@v2.0.3/lib/x86_64-apple-darwin`），
**直接分发会导致目标机找不到动态库**。`scripts/check-native-bundle.sh` 的 `binary.rpath`
一项在本机实测为 `FAIL`（其余 12 项 `PASS`、`codesign` 为 `INFO`）。

**分发前的打包配方**（来自 `evidence/G00C-1.md`，本任务未改动该脚本）：

1. 把 `libsherpa-onnx-c-api.dylib`、`libsherpa-onnx-cxx-api.dylib`、`libonnxruntime.dylib`
   复制到 `<包>/lib/`；
2. 对**二进制**执行
   `install_name_tool -delete_rpath "<module cache 绝对路径>" -add_rpath "@executable_path/../lib" <二进制>`；
3. **签名必须放在 `install_name_tool` 之后**（改写 rpath 会使已有签名失效）；
4. 重新运行 `scripts/check-native-bundle.sh --binary <打包后的二进制>`，`binary.rpath` 必须变为 `PASS`。

> 本任务**没有**执行签名与公证：本机没有 codesigning 身份，无法声称通过 Gatekeeper 或公证。
> 详见第 9 节「发布阻塞项」。

### 2.3 质量门禁

```sh
# 仓库根目录
make check        # gofmt + go vet + CGO_ENABLED=0 build/test + go test -race
make native-test  # native 测试，需要真实模型；缺模型时清晰 SKIP，不计入 native 验收
```

本任务在 macOS amd64 实测 `make check` **退出码 0**（62 个包 `ok`，无 `FAIL`）。
`make native-test` **未执行**（需要 native 模型环境，且 native 验收不是本任务的判定门槛）。

### 2.4 release CI

发布 CI 属于**主控**范围（`.github/`），本任务未修改。当前 `.github/workflows/ci.yml`
只有 `ubuntu-latest` 上的纯 Go 门禁（gofmt / vet / build / CGO 关闭测试 / race 测试）。
建议主控在后续任务中补充（**本任务只提建议，不实施**）：

- 产物构建 job：固定 Go 1.27.4、`-trimpath`、产出 SBOM 与 SHA-256 清单；
- 多平台交叉编译 job（`linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`）
  —— 交叉编译**只证明可构建**，不等于平台已验证；
- SBOM 生成（`syft` / `cyclonedx-gomod`）与签名（`cosign` keyless）—— 本机无这两个工具，
  其结论在 CI 跑通前一律 `unknown`。

---

## 3. 安装、卸载、升级与回退

### 3.1 安装（macOS / Linux 通用）

```sh
# 1) 放置二进制（示例为 /usr/local/bin，需要管理员权限）
install -m 0755 ./bin/voxkite        /usr/local/bin/voxkite
install -m 0755 ./bin/voxkite-worker /usr/local/bin/voxkite-worker

# 2) 放置模型目录（必须用绝对路径）
install -m 0644 voxkite/models/catalog.json /usr/local/share/voxkite/catalog.json

# 3) 准备私有状态目录（凭据与模型缓存）
install -d -m 0700 /var/lib/voxkite

# 4) 导入模型（见第 4 节）
voxkite models import <模型目录> --model sensevoice-int8 --version 2024-07-17 \
  --catalog /usr/local/share/voxkite/catalog.json --model-cache /var/lib/voxkite

# 5) 启动
voxkite serve --runtime worker \
  --worker-path /usr/local/bin/voxkite-worker \
  --catalog /usr/local/share/voxkite/catalog.json \
  --model-cache /var/lib/voxkite \
  --token-file /var/lib/voxkite/credentials.json
```

**必须注意**

- `--catalog` 的默认值是**相对路径** `models/catalog.json`（相对当前工作目录）。生产部署
  **必须显式传绝对路径**。
- `--token-file` 不传时默认落在 `os.UserConfigDir()/voxkite/credentials.json`。凭据由服务在
  **首次启动时自动生成**：父目录 `0700`、文件 `0600`。服务启动时会拒绝权限更宽的凭据文件
  （`serve_auth.go` 检查 `Perm()&0077 != 0` 即判定为不可用）。
- **非回环监听地址必须同时提供 TLS**：`serve` 对 `0.0.0.0` 等非回环 host 且没有
  `--tls-cert`/`--tls-key` 时返回 `INVALID_ARGUMENT: non-loopback listener requires TLS`；
  两者必须成对提供。
- **主机名校验**：未显式给配置时，服务按**实际监听端口**生成 `allowed_hosts`
  （`127.0.0.1:<port>`、`localhost:<port>`、`[::1]:<port>`）。容器场景下宿主映射端口与
  服务端口不一致会得到 **HTTP 421**（实测，见 `evidence/G27-1.md`）。

### 3.2 卸载

```sh
# 1) 停服务（见 3.4 / deployments/ 下的 launchd、systemd 样例）
# 2) 删除单元 / 代理
launchctl bootout gui/$(id -u)/io.voxkite.serve        # macOS
rm -f ~/Library/LaunchAgents/io.voxkite.serve.plist
systemctl --user disable --now voxkite.service          # Linux 用户级
rm -f ~/.config/systemd/user/voxkite.service

# 3) 删除二进制与模型目录
rm -f /usr/local/bin/voxkite /usr/local/bin/voxkite-worker
rm -rf /var/lib/voxkite            # 含凭据与模型缓存
rm -f /usr/local/share/voxkite/catalog.json
```

**卸载不删除**：`~/Library/Caches/voxkite/models`（默认模型缓存目录，
`VOXKITE_MODEL_CACHE` 未设置时）里由 `scripts/fetch-models.sh` / `scripts/fetch-tts-models.sh`
下载的模型缓存，需要时由用户自行清理。凭据文件由服务生成，删除状态目录即完成清理。

### 3.3 升级

```sh
# 1) 记录当前版本与二进制 checksum（用于回退）
voxkite version
shasum -a 256 /usr/local/bin/voxkite /usr/local/bin/voxkite-worker > /tmp/voxkite-previous.sha256

# 2) 停服务
# 3) 替换二进制（模型目录与凭据保持不动）
install -m 0755 ./bin/voxkite /usr/local/bin/voxkite
install -m 0755 ./bin/voxkite-worker /usr/local/bin/voxkite-worker

# 4) 启动并自检
voxkite doctor --catalog /usr/local/share/voxkite/catalog.json --model-cache /var/lib/voxkite
voxkite serve ... &   # 或交给 launchd / systemd
voxkite status --endpoint http://127.0.0.1:18080 --format json
```

**模型不随二进制升级**：模型由 store 以 `catalog` 中的 `id` + `version` 为键独立管理，
`models list` / `models verify` 可在任意时刻确认安装与校验状态。

### 3.4 回退

```sh
# 1) 停服务
# 2) 换回旧二进制
install -m 0755 /usr/local/bin/voxkite.prev /usr/local/bin/voxkite
install -m 0755 /usr/local/bin/voxkite-worker.prev /usr/local/bin/voxkite-worker

# 3) 若需回退模型版本：重新导入旧版本并删除新版本
voxkite models import <旧版本模型目录> --model sensevoice-int8 --version 2024-07-17 \
  --catalog /usr/local/share/voxkite/catalog.json --model-cache /var/lib/voxkite
voxkite models remove sensevoice-int8 --version <新版本> \
  --catalog /usr/local/share/voxkite/catalog.json --model-cache /var/lib/voxkite
```

**实测**（`evidence/G27-1.md`）：`models import` → `models list` 显示 `installed=yes` →
`models remove` → `models list` 显示 `installed=no`，三次退出码均为 0。
store 按版本分目录存放并加版本级文件锁，因此**旧版本可与新版本并存**，回退不需要卸载。

**回退不覆盖的东西**：凭据文件（`credentials.json`）在升级/回退中保持原样，服务会继续使用
同一份凭据；如需轮换凭据，删除该文件并重启服务即可重新生成。

---

## 4. 模型获取

### 4.1 模型清单（`voxkite/models/catalog.json`）

| id | version | 任务 | 许可 | 再分发 | 商用 | 归档 SHA-256 |
|---|---|---|---|---|---|---|
| `sensevoice-int8` | `2024-07-17` | asr | FunASR Model Open Source License Agreement v1.1 | 允许（须署名） | `unknown`（需法务确认） | `7d1efa2138a65b0b488df37f8b89e3d91a60676e416f515b952358d83dfd347e` |
| `silero-vad` | `v4` | vad | MIT | 允许 | 允许 | `9e2449e1087496d8d4caba907f23e0bd3f78d91fa552479bb9c23ac09cbb1fd6` |
| `kokoro-int8-multi-lang-v1_1` | `v1_1` | tts | Apache-2.0（权重） | 允许 | 允许 | `259c9c8bc906d6078e4e0570421885dabb68b539c2f970fcbb890a58eeaf3e9c` |

清单中每个条目的每个文件都带 `relative_path` + `size` + `sha256`，由
`internal/model` 的 store 在加载时逐文件校验。

**许可的未确认部分**（见第 9 节）：`kokoro-int8-multi-lang-v1_1` 归档内的 `espeak-ng-data/`
与 `dict/` 子树**没有**许可文件 → 许可、再分发与商用结论一律 `unknown`；
v2.0.3 实测不需要这两个目录，**分发时应默认不含**（需维护者与法务确认）。

### 4.2 获取方式

**方式 A：`models import`（本地目录导入 —— 本任务实测可用，推荐）**

```sh
voxkite models import <模型目录> --model <catalog-id> --version <version> \
  --catalog <catalog.json> --model-cache <store 根>
```

本任务在 macOS amd64 用**真实模型缓存**实测三个条目全部导入成功：
`sensevoice-int8 2024-07-17 installed=yes`、`silero-vad v4 installed=yes`、
`kokoro-int8-multi-lang-v1_1 v1_1 installed=yes`（退出码 0）。
导入后 `models verify <id> --version <v>` 返回 `verified=yes`（退出码 0）。

**方式 B：`models pull`（网络下载）—— 对当前三个条目均失败**

> **已知缺口（ADR 0001-AP）**：`models pull` 对**归档内含一层顶层目录**的条目失败
> （`sensevoice-int8` 与 `kokoro-int8-multi-lang-v1_1` 的归档都含顶层目录；清单里的
> `relative_path` 相对模型目录，解包后路径对不上）。导入**目录**（方式 A）对三者均正常。
> 该缺口**尚未立项修复**，因此当前**只能用方式 A**。
> 解除条件：立项修复归档解包时的顶层目录剥离，或为条目增加归档内前缀字段。
> 本任务未联网，未复验该失败（默认不联网、不下载模型）。

**模型缓存目录**：默认 `${VOXKITE_MODEL_CACHE:-$HOME/Library/Caches/voxkite/models}`。
仓库内的 `scripts/fetch-models.sh`（ASR + VAD）与 `scripts/fetch-tts-models.sh`（TTS）
按 SHA-256 校验下载到**仓库外**缓存并生成 `CHECKSUMS*.txt` 清单；本任务未运行它们
（禁止联网下载）。

---

## 5. SBOM（软件物料清单）

### 5.1 生成命令

```sh
cd voxkite
go list -m -json all          # 模块清单（含版本、Go 版本、Main/indirect 标记）
```

**实测**：退出码 0，输出 9 个模块（主模块 1 + 依赖 8），完整原始输出见
`evidence/G27-1.md`。`go.sum` 已入库，可据此离线复核依赖图。

**本机没有 `syft` 与 `cosign`**（`command -v` 均无输出），因此本 SBOM 由**仓库内信息**
（`go.mod` / `go.sum` / `go list -m -json all` / module cache 内的许可证文件）生成，
**不是** OCI/SPDX 格式的自动生成物。

### 5.2 Go 依赖清单（`go list -m -json all` 输出，逐条对应）

| 模块 | 版本 | 许可（本地可确认） | 许可证来源文件 | 该文件 SHA-256 |
|---|---|---|---|---|
| `github.com/ipadroid/voxkite` | （主模块） | 项目自有 | — | — |
| `github.com/coder/websocket` | v1.8.15 | ISC | `LICENSE.txt` | `cc0975a5f6305145bdd7b41ce9479632fdac3870e6ac4281f28017f18c767c4e` |
| `github.com/gen2brain/malgo` | v0.11.28 | Unlicense | `LICENSE` | `386cc42a45b1a239d3abbe6f1223626f8359780affc0cc43494e8acc65fd15a4` |
| `github.com/k2-fsa/sherpa-onnx-go/v2` | v2.0.3 | Apache-2.0 | `LICENSE` | `cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30` |
| `github.com/k2-fsa/sherpa-onnx-go-linux/v2` | v2.0.3 | Apache-2.0 | `LICENSE` | `cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30` |
| `github.com/k2-fsa/sherpa-onnx-go-macos/v2` | v2.0.3 | Apache-2.0 | `LICENSE` | `cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30` |
| `github.com/k2-fsa/sherpa-onnx-go-windows/v2` | v2.0.3 | Apache-2.0 | `LICENSE` | `cfc7749b96f63bd31c3c42b5c471bf756814053e847c10f3eb003417bc523d30` |
| `gopkg.in/yaml.v3` | v3.0.1 | MIT + Apache-2.0 | `LICENSE` | `d18f6323b71b0b768bb5e9616e36da390fbd39369a81807cca352de4e4e6aa0b` |
| `gopkg.in/check.v1` | v0.0.0-20161208181325-20d25e280405 | BSD-3-Clause | `LICENSE` | `69ce77f2b1c9c608d27f2d749b0e7d0c13960ed3b0dc07b973ac940e362e5d9c` |

（许可证 SHA-256 由 `shasum -a 256` 在本机 module cache 内实测。）

### 5.3 Native 二进制依赖（macOS amd64）

| 组件 | 版本 | 许可 | 说明 |
|---|---|---|---|
| `libsherpa-onnx-c-api.dylib` | 随 `sherpa-onnx-go-macos/v2 v2.0.3` | Apache-2.0 | 架构 `x86_64`（`lipo -archs` 实测） |
| `libsherpa-onnx-cxx-api.dylib` | 同上 | Apache-2.0 | 架构 `x86_64` |
| `libonnxruntime.dylib` | 同上 | Apache-2.0 | 架构 `x86_64` |
| `miniaudio`（malgo 内含 C 源码） | `malgo v0.11.28` | Unlicense | macOS/Linux 无需预装系统音频库 |

### 5.4 模型与数据（不在二进制内，随模型分发时适用）

| 组件 | 许可 | 再分发 | 商用 |
|---|---|---|---|
| SenseVoice INT8 权重 | FunASR Model Open Source License Agreement v1.1 | 允许（须保留来源/作者署名与模型名） | `unknown`（协议无禁止商用条款，但含「仅供参考与学习」免责表述，**需法务确认**） |
| Silero VAD v4 | MIT | 允许（须保留许可声明） | 允许 |
| Kokoro v1.1 权重（`model.int8.onnx` / `voices.bin` / `tokens.txt` / lexicon / FST） | Apache-2.0 | 允许 | 允许 |
| Kokoro 归档内 `espeak-ng-data/` | `unknown` | `unknown` | `unknown` |
| Kokoro 归档内 `dict/`（CppJieba 词典） | `unknown` | `unknown` | `unknown` |

---

## 6. checksum

### 6.1 模型文件 checksum

模型缓存目录内由下载脚本生成清单文件，可用 `shasum` 复核：

```sh
CACHE="${VOXKITE_MODEL_CACHE:-$HOME/Library/Caches/voxkite/models}"
( cd "$CACHE" && shasum -a 256 -c --quiet CHECKSUMS.txt )        # 退出码 0 = 全部一致
( cd "$CACHE/kokoro-int8-multi-lang-v1_1" && \
  shasum -a 256 -c --quiet "$CACHE/CHECKSUMS-tts.txt" )          # 退出码 0 = 全部一致
```

**本任务实测**：两条命令**退出码均为 0**（ASR/VAD 清单 13 条、TTS 清单 377 条逐条一致）。
两个归档的 SHA-256 本机重算结果与 `docs/upstream-lock.md` 登记值一致：

```
259c9c8bc906d6078e4e0570421885dabb68b539c2f970fcbb890a58eeaf3e9c  kokoro-int8-multi-lang-v1_1.tar.bz2
7d1efa2138a65b0b488df37f8b89e3d91a60676e416f515b952358d83dfd347e  sherpa-onnx-sense-voice-zh-en-ja-ko-yue-int8-2024-07-17.tar.bz2
```

### 6.2 构建产物 checksum

```sh
cd voxkite
CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=<版本号>" -o ./bin/ ./cmd/voxkite ./cmd/voxkite-worker
cd bin && shasum -a 256 voxkite voxkite-worker > SHA256SUMS
shasum -a 256 -c SHA256SUMS
```

> **必须先确认工作树干净**（`git status --porcelain` 无输出），否则 Go 嵌入的
> `vcs.modified=true` 会改变产物摘要（见 §2.1）。发布方应在**干净 checkout** 上构建，
> 或加 `-buildvcs=false` 以消除该变量。

`SHA256SUMS` 与二进制**一起**分发，供下游复核。示例值见 §2.1（该值对应本机
`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 -trimpath` 在**干净树**上的构建）。

> **注意**：`SHA256SUMS` **不要**提交进仓库（属构建产物）；每次发布重新生成。
> native 构建产物的 checksum 必须与**打包后**（rpath 已改写、已签名）的二进制对应。

---

## 7. 平台支持矩阵

> **判定规则**（与 `docs/COMPATIBILITY.md` 一致）：「已验证」必须有 evidence 路径 +
> 版本 + 平台 + 命令，且结果通过。交叉编译成功**不等于**平台验证；
> 不用 Rosetta 转译结果、ARM 结果或容器结果代替目标机原生验收。

### 7.1 矩阵（只写已验证项）

| 平台 | 架构 | 验证形态 | 状态 | 证据 |
|---|---|---|---|---|
| macOS 26.7.1（Intel i5-1038NG7 / 16 GiB） | x86_64 | 纯 Go 构建 + `make check` | **已验证** | `evidence/G27-1.md`（`make check` 退出码 0，62 包 ok） |
| macOS 26.7.1 | x86_64 | native 构建 + 真实 SenseVoice INT8 识别 + Silero VAD + Kokoro TTS | **已验证** | `evidence/G27-1.md`（真实模型实测，见下） |
| macOS 26.7.1 | x86_64 | LaunchAgent 部署（真实 `serve` + Worker 子进程，纯 Go 构建、无模型） | **已验证** | `evidence/G27-1.md`（`status` live/ready 均 200，bootout 后进程回收） |
| Linux amd64（容器，docker 29.8.2 / engine linux-amd64） | x86_64 | 纯 Go 构建 + scratch 镜像构建 + 容器运行 + TLS + 非 root + 只读根文件系统 | **已验证（mock-only）** | `evidence/G27-1.md` |
| Linux amd64（Debian 12 / systemd 252） | x86_64 | 用户级 systemd 单元（真实 CLI + Worker，mock provider） | **已验证（mock-only）** | `evidence/G19-3D.md` |
| macOS arm64 | arm64 | — | **未验证** | 见 §9 |
| Linux arm64 | aarch64 | — | **未验证** | 见 §9 |
| Windows amd64 | x86_64 | — | **未验证** | 见 §9 |
| Linux amd64 **native** provider（真实 sherpa 推理） | x86_64 | — | **未验证** | 见 §9 |
| macOS amd64 **分发态**（rpath 改写 + 签名 + 公证后的二进制） | x86_64 | — | **未验证** | 见 §9 |

**本任务实测的 native 能力（macOS amd64，真实模型）**

- 真实 SenseVoice INT8 识别：中文样例 → `开饭时间早上9点至下午5点。`；英文样例 →
  `The tribal chieftain called for the boy and presented him with 50 pieces of code.`
  （`mode=raw`，`language=zh`）。
- 真实 Silero v4 VAD：`doctor` 报告 `silero-vad installed=yes available=true`。
- 真实 Kokoro TTS：输出 24 kHz 单声道 PCM16 WAV（中文 `zf_001`、英文 `af_maple`）。
  **词典外的词（如 `Voxkite`）会报 `INVALID_ARGUMENT: text cannot be converted to model tokens`**
  —— 这是已知限制（见 §9），不是构建问题。

### 7.2 各平台的验证方法（未验证项如何变成已验证）

| 平台 | 验证方法 | 通过判据 |
|---|---|---|
| macOS arm64 | 在 Apple Silicon 真机执行 `make check`、`go build -tags native`、`scripts/check-native-bundle.sh`，并跑真实模型识别 | `binary.rpath` 在打包后为 `PASS`；真实识别文本正确 |
| Linux amd64 native | 在 Linux 真机用 `-tags native` 构建（含 `sherpa-onnx-go-linux`），跑真实模型识别与 VAD | 转写与 macOS 基准一致；无绝对路径依赖 |
| Linux arm64 | 同上，架构 aarch64 | 同上 |
| Windows amd64 | 在 Windows 真机构建并运行；Named Pipe 传输需单独验证 | `go test -race ./...` 通过；真实会话可建立 |
| 分发态二进制 | 按 §2.2 打包配方改写 rpath 后签名并公证 | `spctl -a -vvv -t install` 通过；目标机可运行 |

---

## 8. 安全与隐私（负向约束）

以下为**发布方必须遵守**的约束。本任务只做文档层面澄清，**未新增任何功能**。

### 8.1 凭据

- 凭据文件由 `serve` 在首次启动时生成：父目录 `0700`、文件 `0600`。
- 服务**拒绝**权限更宽的凭据文件（`Perm()&0077 != 0` 即不可用），启动失败而不是降级放行。
- 凭据**不得**写入：plist / systemd 单元、环境变量、命令行、日志、镜像层、配置仓库。
- 凭据包含两个 scope：`inference`（推理）与 `admin`（管理）。两者**不可互换**。
  **本任务实测**：admin 凭证访问 `/v1/models`（需 inference scope）返回 **403**，
  inference 凭证访问 `/metrics`（需 admin scope）返回 **403**；
  各自访问对应 scope 的端点返回 **200**。
- **轮换凭据**：删除凭据文件并重启服务，服务会生成新的。

### 8.2 网络

- **默认不联网**：默认配置 `privacy.telemetry: false`，无任何遥测出口；
  `text.cleanup.allow_cloud: false`。
- 服务默认只监听 `127.0.0.1:18080`。**非回环监听必须配 TLS**（否则启动被拒）。
- 浏览器来源默认**全部拒绝**（`allowed_origins: []`），`Origin: null` 永不接受。
- 模型下载只在显式 `models pull` 时发生；默认测试与默认启动**不下载**任何模型。

### 8.3 指标与日志

- **指标标签禁止**携带高基数或敏感信息。实现层强制拒绝以下标签键（被拒绝时计入
  `voxkite_metrics_forbidden_label_total`）：
  `session_id`、`request_id`、`user`、`text`、`transcript`、`ticket`、`token`、`ip`、`path`。
  → 指标**不含** session / user / transcript 标签。
- **本任务实测（macOS amd64，真实 SenseVoice + Silero，经 HTTP `POST /v1/audio/transcriptions`）**：
  - `GET /metrics` 的全部标签键只有 `reason`（自适应状态迁移原因，取值为固定枚举）；
    对 `session_id|request_id|user|text|transcript|ticket|token|ip|path` 的扫描命中数为 **0**；
  - `voxkite_metrics_forbidden_label_total`、`voxkite_metrics_invalid_total`、
    `voxkite_metrics_series_overflow_total` 均为 **0**；
  - 转写文本**未出现在** stdout / stderr（日志中检索「开饭时间」命中 **0**）；stdout 保持 **0 字节**；
  - 状态目录里除凭据文件外**没有**任何音频或转写落盘（`persist_audio` / `persist_transcript` 默认为 `false`）。
- 结构化日志使用 `slog`，**不输出**原始音频、文本、令牌、票据或含用户名的本机路径。
- **本任务实测**：服务进程的全部套接字**只有** `127.0.0.1:18097 (LISTEN)` 一个回环监听，
  无任何对外连接（`lsof -a -p <pid> -i`）。
- 已知缺口：native 库自身的日志里含**模型文件的本机绝对路径**（含用户名），
  详见 `docs/COMPATIBILITY.md` 缺口 2；worker 侧与 supervisor 侧需脱敏。

### 8.4 落盘

- 默认 `privacy.persist_audio: false`、`privacy.persist_transcript: false`：
  **不落盘音频，不落盘转写文本**。
- `purpose=assessment` 强制 raw：不调用 normalizer / rewriter，不发 corrected 事件，
  非 raw 请求返回 `ASSESSMENT_POLICY`。该策略**不可配置**。

### 8.5 部署样例的安全基线

- Docker 样例：非 root（UID/GID `10001:10001`）、只读根文件系统、私有状态目录、
  TLS 目录只读挂载、只向宿主 loopback 发布、不挂载 Docker socket。
- systemd 样例：`StateDirectoryMode=0700`、`UMask=0077`；不写 `Environment=`。
- launchd 样例：只监听 `127.0.0.1:18080`；日志与凭据目录权限 `700`。

---

## 9. 已知限制与未验证项

**本节内容不得被任何对外材料描述为「已支持」或「已验证」。**

### 9.1 未验证项

| # | 项 | 状态 | 说明 / 解除条件 |
|---|---|---|---|
| 1 | 真实 Zipformer 在线模型 | **未验证** | 本机无在线模型；`make native-test` 的在线冒烟未跑。解除条件：准备真实在线模型后跑 `native` 冒烟 |
| 2 | rewrite / LLM 通路 | **未验证** | Runtime 与模型已就位并实测可用（llama.cpp b13051 预编译 + Qwen3-0.6B Q4_K_M，见 `evidence/G20-0.md`），但 `providers/llamacpp` 与 `internal/pipeline/rewrite.go` 链路尚未实现，也未做真实验收（`G20-1`/`G20-2`/`G20-3` → `G21`） |
| 3 | worker 模式自适应遥测 | **未验证** | worker 模式下子进程侧状态日志与父进程指标通路缺失（属 G15-4 / IPC 契约范围） |
| 4 | Windows / Linux 上的 native 行为 | **未验证** | 只在 macOS amd64 实测过 native；Linux amd64 容器只验证了纯 Go + mock |
| 5 | 10 分钟长会话 RSS | **未验证** | 只实测过 30 s / 60 s 会话（`evidence/G00B-2.md`） |
| 6 | CER / WER | **未验证** | 无标注基准集，未计算错误率 |
| 7 | `espeak-ng-data` 与 `dict` 子树的再分发许可 | **unknown** | 归档内无许可文件；v2.0.3 实测不需要这两个目录。**分发时应默认不含**，需维护者与法务确认 |
| 8 | SenseVoice 商用条款 | **unknown** | 协议文本无禁止商用条款，但含「仅供参考与学习」免责表述；需法务确认（`docs/COMPATIBILITY.md` 缺口 1） |
| 9 | 平台模块内预编译二进制的第三方声明 | **unknown** | 除模块 `LICENSE`（Apache-2.0）外未做逐库核查 |
| 10 | 跨机器可重现构建 | **未验证** | 只验证了同一台机器、同一工具链下的字节一致（含 `vcs.modified` 干净树 vs 脏树的差异，见 §2.1） |
| 11 | `models pull` 对带顶层目录归档 | **失败（已知缺口）** | ADR 0001-AP，未立项；当前只能用 `models import` |
| 12 | Windows Named Pipe 传输 | **未验证** | 只在 macOS 验证过 UDS 与 stdio |

### 9.2 已知限制（已实测确认，影响使用方式）

| # | 限制 | 实测表现 |
|---|---|---|
| 1 | native 二进制带指向 module cache 的**绝对** `LC_RPATH` | `check-native-bundle.sh` 的 `binary.rpath` = `FAIL`；必须按 §2.2 打包配方改写 |
| 2 | Kokoro 词典外的词**报错** | `Voxkite` → `INVALID_ARGUMENT: text cannot be converted to model tokens`；需扩充 lexicon / 外部 phonemizer / `GenerationConfig.Tokens` |
| 3 | Kokoro 合成**非逐字节确定** | 相同文本多次合成帧数有波动（ADR 0001-AU） |
| 4 | Kokoro 取消**只在句子边界生效** | 单句文本不可中断（ADR 0001-K） |
| 5 | SenseVoice **不产出**词级时间戳 | `Timestamps` / `Tokens` 未观察到非空值 |
| 6 | Silero VAD **只有一个阈值** | 无 enter/exit 迟滞；`custom` 模式也是单阈值 |
| 7 | Silero VAD window 必须为 **512** | 其它值被 ONNX Runtime 拒绝（C++ 未捕获异常 → 进程 SIGABRT） |
| 8 | 容器端口映射与服务端口不一致 → **HTTP 421** | 宿主校验按服务端口生成 `allowed_hosts`；实测映射到 18099 时 `/healthz` 返回 421，用 `--config` 显式给出 `server.allowed_hosts` 后返回 200 |
| 9 | 非回环监听**必须**配 TLS | 否则 `INVALID_ARGUMENT: non-loopback listener requires TLS`；两个参数必须成对提供 |
| 10 | 纯 Go 构建无 native 能力 | `doctor` 报 `UNSUPPORTED: sherpa: this build has no native support, rebuild with the native build tag` |
| 11 | `--catalog` 指向的文件必须存在 | 否则 `serve` 以 `INVALID_ARGUMENT: catalog file does not exist` 退出（`deployments/launchd/README.md` 已补上复制 `catalog.json` 的步骤） |
| 12 | 凭据文件权限过宽时服务拒绝启动 | `0644` 的 `credentials.json` → `INTERNAL: credentials unavailable`（正常生成的是 `0600`） |

### 9.3 发布阻塞项（需维护者裁决，Agent 不得自行处理）

1. **macOS 签名与公证**：本机无 codesigning 身份，Gatekeeper 实测为 `rejected`。
   需维护者提供 Developer ID 证书后，按 §2.2 步骤 3（签名必须在 rpath 改写之后）执行并公证。
2. **许可终审**：`sensevoice-int8` 的商用结论、`espeak-ng-data` / `dict` 的再分发结论。
3. **发布 CI**：`.github/` 属主控范围，本任务只提出建议（§2.4），未改动。
4. **对外发布**：本任务**未**上传、未签名、未推送任何产物，未创建 PR。

---

## 10. 相关文档

| 文档 | 内容 |
|---|---|
| `docs/COMPATIBILITY.md` | 兼容矩阵（逐条 evidence）；平台判定的硬规则 |
| `docs/upstream-lock.md` | native 依赖、模型来源与实测校验值 |
| `docs/native-contract.md` | native 能力冻结取值 |
| `docs/adr/0001-implementation-deviations.md` | 实现阶段契约偏差（含 0001-AP 的 `models pull` 缺口） |
| `deployments/docker/`、`deployments/launchd/`、`deployments/systemd/` | 部署样例与操作步骤 |
| `evidence/G27-1.md` | 本文件的全部实测命令与输出 |
