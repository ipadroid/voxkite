# LLM Runtime 管理（llama.cpp）

本文规定 Voxkite 如何获取、校验、安装与管理本地 LLM Runtime（llama.cpp）。目标是**终端用户不需要 Homebrew、不需要编译工具链、不需要 sudo**，也不修改系统 Command Line Tools。

## 约束

- 不依赖 Homebrew，不要求用户安装任何包管理器。
- 不要求 sudo，不修改系统 CLT / Xcode 环境。
- 不要求终端用户具备 C/C++ 编译能力；源码编译只作为**官方预编译不兼容时的兜底**，且不得成为发布前置条件。
- Runtime 与模型分离：模型走 `docs/MODEL-MANAGER.md` 的 catalog 与 `models/<id>/<version>/` 布局；Runtime 走本文的独立目录，不进模型 catalog。

## 获取方式：官方 GitHub Release 预编译资产

- 来源固定为 `https://github.com/ggml-org/llama.cpp/releases`，按 `GOOS/GOARCH` 选择资产，禁止 `latest` 浮动引用，必须 pin build 号（例如 `b13051`）。
- 资产名映射（b13051 实际资产名；**仅 darwin/amd64 已实测**，其余标未验证）：

| GOOS/GOARCH | 资产 | 状态 |
|---|---|---|
| darwin/amd64 | `llama-<build>-bin-macos-x64.tar.gz` | 已验证（见 `voxkite/evidence/G20-0.md`） |
| darwin/arm64 | `llama-<build>-bin-macos-arm64.tar.gz` | 未验证 |
| linux/amd64 | `llama-<build>-bin-ubuntu-x64.tar.gz` | 未验证 |
| linux/arm64 | `llama-<build>-bin-ubuntu-arm64.tar.gz` | 未验证 |
| windows/amd64 | `llama-<build>-bin-win-cpu-x64.zip` | 未验证 |

- GPU 变体（cuda / rocm / vulkan / sycl / openvino / zdnn）默认不取；`gpu_layers` 默认为 0（纯 CPU）。
- 版本升级：新 build 装到新目录，校验通过后原子切换默认指向，旧目录保留以便回退；不得覆盖正在使用的 Runtime。

## 校验

- 必须校验**大小 + SHA-256**。摘要来源为 GitHub Release 资产自身的 digest（REST API `assets[].digest` 或 `gh release view <tag> --json assets`），不得使用第三方镜像或页面抓取的摘要。
- 摘要缺失、格式非法或不一致 → 拒绝安装并清理临时文件；不得降级为「尽力而为」。
- 下载走 HTTPS，限制重定向与大小；`.partial` staging 与目标同一文件系统；失败清理临时目录。

## 安装布局

- 目录：`<os.UserCacheDir>/voxkite/runtime/llama.cpp/<build>/`（可用配置覆盖根目录）。
- **必须保留归档内的目录结构与全部动态库**：`llama-server` 依赖 `@rpath/lib*.dylib` 且 rpath 为 `@loader_path`，只拷贝单个可执行文件会导致无法启动。
- 入口：`llama-server`（HTTP）与 `llama-cli`（本地调试）。
- 写入 `RUNTIME.json`：`version` / `build` / `commit` / `os` / `arch` / `asset` / `url` / `size` / `sha256` / `install_dir` / `entrypoints` / `rpath` / `codesign` / `verified`。

## 进程管理

- Managed 模式由专用 supervisor 启动并持有进程；只管理自己启动的进程，**不杀不归本服务所有的进程**。External 模式只发请求。
- 只监听 loopback（`--host 127.0.0.1`）。llama-server 默认**无 API key 且 CORS 允许所有来源**，因此 managed 模式必须显式设置 API key 或限制 CORS，禁止暴露到非 loopback 接口。
- `lazy_load: true`：首次请求时启动；`idle_unload_seconds`（初始 300）到期且无在途请求时卸载，卸载与新请求在同一把锁内仲裁。
- 启动参数（初始）：`--reasoning off`、`-c 2048`、`-t 4`、`-np 1`、`-ngl 0`（`-t 4` 来自 G20-3 实测：相对 `-t 2` 生成速度提升且输出逐字节不变；目标机器仍需复测，见 ADR 0001-BB）。

## 签名与 Gatekeeper

- 官方资产实测**未签名**（`codesign -dv` 报 `code object is not signed at all`）。本机以 `curl` 下载不带 quarantine，可直接运行。
- 终端用户分发（浏览器下载 / 安装包）会带 quarantine，未签名二进制可能被 Gatekeeper 拦截。分发方案（去 quarantine、签名或公证）在验证前一律标 **未验证**，不得在发布材料中声称已支持。

## 验收与测试

每一项都需要真实执行并留 evidence：

1. 架构校验：`file` 报 `Mach-O 64-bit ... x86_64`（或对应架构）。
2. 动态库依赖：`otool -L` / `ldd` 全部可解析，rpath 为 `@loader_path`（或等价）。
3. 版本：`llama-server --version` 输出 build 与 commit。
4. 模型加载：真实 GGUF 加载成功，日志出现 `model loaded`。
5. HTTP API：`/health` 返回 200、`/props` 可读、`/v1/chat/completions` 返回可用结果。
6. Thinking 实际禁用：响应 `reasoning_content` 为空且正文不含 `<think>`。
7. 性能与资源：冷启动耗时、TTFT、tokens/s、完整响应耗时、峰值 RSS。

## 包边界与配置

- `internal/llmruntime` 只提供 Go API：Runtime 根目录、pin 的 build 号与资产清单（build → 各 `GOOS/GOARCH` 的资产名、大小、SHA-256）都通过 Options 传入或作为包内常量固定。
- `G20-1` **不新增配置键、不改 `internal/config`、不接 CLI**；配置键（暂定 `llm.runtime.*`）与 CLI 接线由 `G21-1` 在接入 `providers/llamacpp` 时落地，键名需主控先冻结。
- 资产清单必须 pin 到具体 build，禁止 `latest`；升级 = 新目录 + 原子切换 + 可回退。

## 失败与兜底

- 官方预编译在本机不兼容（架构不符、依赖缺失、模型加载失败）时，才允许走源码编译兜底，并把原因写进 evidence；源码编译不是终端用户路径。
- 本机 CLT 损坏等环境问题**不是** G20 的前置依赖：Runtime 方案不得依赖修复 Homebrew 或系统工具链。
