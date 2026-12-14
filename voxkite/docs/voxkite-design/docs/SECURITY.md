# 安全与隐私

版本：0.2-design | 状态：待实现、待验证

威胁：恶意音频/归档导致崩溃或资源耗尽、任意路径/SSRF、浏览器跨站访问本地 daemon、DNS rebinding、模型供应链、未授权云端传输、语音提示注入、日志泄露、子进程劫持。

## 网络暴露与来源校验（G17）

- 默认 loopback bind；远程 bind 必须显式配置 TLS 或可信反代与 auth token；admin 与 inference scope 分离。
- `server.allowed_origins` 为空列表表示拒绝所有浏览器来源：WebSocket 升级与 CORS 响应均拒绝；不提供默认 wildcard。
- 非空时按 scheme+host+port 精确匹配；v1 不支持通配符（`*`、子域通配、后缀匹配一律不接受）；端口必须与配置一致。
- `Origin: null`（sandboxed iframe、`file://` 等）永不接受，即使 allowlist 非空。
- 浏览器接入必须显式配置来源；未配置即拒绝，不做"本机回环自动放行"。

## Host 校验与 DNS rebinding（G17）

- `server.allowed_hosts` 默认仅含 loopback：`127.0.0.1:18080`、`localhost:18080`、`[::1]:18080`，端口随 `server.port` 变化。
- 请求 `Host` 不在允许列表时返回 421 Misdirected Request；不重定向、不回显允许列表内容。
- 默认不信任任意 `X-Forwarded-*`；仅在显式配置可信反代时按配置解析，不自动继承客户端提供的值。
- Host 校验先于 Origin 校验与认证，避免以反代身份绕过来源限制。

## 认证与授权（G17）

- bearer token；本地默认生成随机 token，存放于 owner-only 文件。
- admin scope 与 inference scope 分离；admin 端点拒绝 inference token（403 FORBIDDEN）。
- 密钥通过环境变量/系统密钥存储；配置样例无真实 secret；不在 URL 中使用 token。

## WebSocket Ticket（G18）

- 有效期 30s；一次性；在 WS 升级时原子消费；重放必须失败，并发重放只允许一次成功。
- 服务端只保存 ticket 的 SHA-256 摘要，不保存明文。
- 通过子协议传递：客户端发送 `voxkite.v1, ticket.<ticket>`；服务端只回显 `voxkite.v1`，绝不把 ticket 回显在响应子协议中。
- ticket 不放 URL（查询串与路径均禁止）、不写日志；错误响应体不包含 ticket。
- 签发端点 `/v1/realtime/tickets` 需要 inference scope 的 bearer token；浏览器无法设置 Authorization header，必须先经该端点换取 ticket。

## 资源限制与输入校验（G07、G17）

- 限制 upload body、音频长度、header/chunk 长度、并发、队列、文本与模型包解压总大小；输入校验在分配内存之前。
- HTTP body 上限（32MiB）与解码后音频时长上限（10min）相互独立；音频内存受全局音频预算（Eco 32MiB）约束，原子预留失败即拒绝且不消费音频。
- 请求级 deadline；慢客户端可断开（SLOW_CONSUMER）。
- WS message size 有上限；body/frame flood 一律拒绝。
- 禁止用户字典或识别文本触发任意路径与网络访问。

## 模型供应链（G12）

- 模型管理仅信任受信 catalog；禁止通过公网 API 传入任意下载 URL、文件路径或 native flags。
- catalog 条目必须包含 license、license_url、redistribution、commercial_use、source_url、source_commit、version、files[].sha256 / archive.sha256、verification（字段定义见 `docs/MODEL-MANAGER.md`）。
- `verification != verified` 的条目默认拒绝自动下载与分发。
- 许可未确认（license 缺失或 redistribution/commercial_use 未判定）的模型不得默认分发。
- 固定版本与 SHA256 校验；模型包解包防路径逃逸（拒绝 `..`、绝对路径、symlink/hardlink、设备文件、zip bomb、超出 manifest 的文件与大小）。
- 仅 HTTPS 与受信来源，限制重定向跳数与目标主机，防 SSRF 与重定向到内网。

## 子进程与运行时隔离（G16、G00C）

- worker executable 使用绝对路径，禁止 shell 拼接；禁止任意 native flags 与任意动态库搜索路径。
- 服务端以非 root 运行；容器 read-only rootfs，仅 model cache 可写，不挂载 Docker socket。
- 模型缓存 owner-only 权限；按 id/version 跨进程文件锁；原子 rename 安装，失败清理 staging。

## 隐私与落盘

- 默认 audio/text 不落盘；如 multipart 必须临时落盘，owner-only 目录、退出/错误清理，明确开关与 retention。
- 用户可删除缓存；模型缓存不含语音内容。
- 用户词典按不可信数据保存与使用。

## 云端与提示注入

- 云端 ASR/LLM 默认关闭；显式授权每个 provider/scope，网络目的地清晰；不要因本地失败自动切云。
- 语音与词典作为不可信 data，重写器没有工具执行权限。
- Fleetkite 指令必须由业务层预览确认，不直接执行识别输出。

## 日志脱敏（G17）

- 禁止记录：Authorization 头、ticket、子协议原文、音频内容、识别文本、用户词典、含用户名的本机路径。
- 允许记录：request ID、音频长度/时长、耗时、错误码、模型 ID、operation ID。
- 错误日志只记固定错误码集合（INVALID_ARGUMENT、UNSUPPORTED、MODEL_NOT_FOUND、MODEL_NOT_READY、RESOURCE_EXHAUSTED、BACKPRESSURE、DEADLINE_EXCEEDED、CANCELED、WORKER_LOST、INTERNAL、UNAUTHENTICATED、FORBIDDEN、SLOW_CONSUMER、UNAVAILABLE、ASSESSMENT_POLICY），不记含路径或凭据的原始错误串。
- 崩溃 dump 可能包含数据，按部署策略禁用或保护。

## 密钥与依赖

- 密钥通过环境变量/系统密钥存储，配置样例无真实 secret；不在 URL 中使用 token。
- 定期依赖扫描及 SBOM（发布阶段 G27）。

## 测试

保留基线：未经授权、scope 越权、跨 Origin、ticket 重放、body/frame flood、malicious tar/zip、SSRF redirect、log redaction、无网络 Raw/Fast、worker crash、路径权限。

新增负向用例：

- Host 校验：Host 不在 `allowed_hosts` 返回 421；合法 Host 通过；大小写与端口变体按精确匹配处理。
- DNS rebinding：把攻击者域名解析到 127.0.0.1 后以该 Host 访问，必须 421 拒绝。
- Origin null：`Origin: null` 的 CORS 预检与 WS 升级均拒绝。
- ticket 过期与重放：签发后超过 30s 使用失败；同一 ticket 二次使用失败；并发重放只成功一次；ticket 不出现在响应子协议、URL 与日志中。
- 日志脱敏断言：对日志输出做正则断言，确认无 token、无 ticket、无子协议原文、无识别文本、无音频内容、无含用户名路径。
- 恶意归档：path traversal、symlink/hardlink、设备文件、zip bomb、超出 manifest 大小与文件数。
- SSRF 重定向：受信下载源返回 30x 跳转到非受信主机或内网地址时拒绝。
- scope 越权：inference token 访问 admin 端点返回 403；无 token 访问受保护端点返回 401。

安全设计不等同于已完成安全审计，发布前需独立验证。

待验证：本文只定义策略，不含实测结论。阈值与时长需按 G00B 资源基线校准，native 库与模型来源、许可、checksum 需按 G00A 锁定记录，macOS 原生库打包与进程卫生按 G00C 复核；具体数值待 G00A/G00B 验证。
