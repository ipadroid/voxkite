# 安全与隐私

威胁：恶意音频/归档导致崩溃或资源耗尽、任意路径/SSRF、浏览器跨站访问本地 daemon、模型供应链、未授权云端传输、语音提示注入、日志泄露、子进程劫持。

- 默认 loopback + token；禁止默认 wildcard CORS；WS 校验 Origin、一次性短期 ticket、message size；远程 bind 需 TLS/可信反代和 auth，默认不信任任意 X-Forwarded-*；admin 与 inference scope 分离。ticket 不放 URL，日志不得记录 subprotocol secret；重放失败。
- 限制 upload body、音频长度、header/chunk 长度、并发、队列、文本与模型包解压总大小，输入校验在分配内存之前。请求级 deadline，慢客户端可断开。模型管理仅受信 catalog，禁止用户 URL/path/任意 native flags。
- 模型 SHA256、许可、固定版本及 runtime 动态库来源；解包防路径逃逸；缓存 owner-only 权限；worker executable 绝对路径，禁止 shell 拼接；服务端以非 root 运行；容器 read-only rootfs、仅 model cache 可写，不挂载 Docker socket。
- 默认 audio/text 不落盘；如 multipart 必须临时落盘，owner-only 目录、退出/错误清理，明确开关与 retention；用户可删除缓存，模型缓存不含语音内容。日志只记录长度、耗时、错误码、request ID；崩溃 dump 可能包含数据，应按部署策略禁用/保护。
- 云端 ASR/LLM 默认关闭；显式授权每个 provider/scope，网络目的地清晰；不要因本地失败自动切云。语音与词典作为不可信 data，重写器没有工具执行权限。Fleetkite 指令必须由业务层预览确认，不直接执行识别输出。
- 密钥通过环境变量/系统密钥存储，配置样例无真实 secret；不在 URL 中使用 token；定期依赖扫描及 SBOM（发布阶段）。

测试：未经授权、scope 越权、跨 Origin、ticket 重放、body/frame flood、malicious tar/zip、SSRF redirect、log redaction、无网络 Raw/Fast、worker crash、路径权限。安全设计不等同于已完成安全审计，发布前需独立验证。
