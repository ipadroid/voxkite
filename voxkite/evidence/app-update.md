# macOS 应用更新：第一阶段（检查与官方发布页）

基线 `dot/voxkite-catalog-import` 的 `db2292cd3f4e2ee08108d13098c6ce6abce149be`。不包含下载、覆盖安装、强制退出、服务重启或变更模型清单。

## 产品与发布约束

- 「设置 → 通用 → 关于 VoxKite」显示 UI 二进制自己的版本 / 构建号 / 渠道 / 架构，不从运行中的 AI 服务猜测。版本由打包方为桌面服务包注入 `appVersion`（X.Y.Z）、`appBuild`（规范十进制 1–9999）、`appChannel`（preview / stable）和可选 `appCommit`。架构取当前应用架构，Intel 为 amd64，Apple Silicon 原生为 arm64，Rosetta 不跨架构。
- 首次默认不联网。只有明确启用后才空闲检查：启动 45–90 秒后再判断，之后每分钟检查是否到期；发出请求前持久化时间，错过不积压，失败也不在 24 小时内自动重试。手动按钮无冷却，检查合并；手动检查也推迟下次后台请求。发现更新只点亮设置提示；「稍后提醒」对当前版本静默 24 小时。点击「查看官方发布页」时再核对有效期，只打开打包预置的 HTTPS 页面，不接受远端或前端提供的打开目标。
- 三个独立构建参数 `appAnnouncementURL`、`appAnnouncementKey`（64 hex Ed25519 公钥，禁止复用模型公钥）和 `appReleasePage` 尚未配置。预览包须明确显示「此版本未配置更新源」，禁用联网控件，不能显示已是最新。只有独立可信域名、密钥及发布页全部就绪后才启用。每渠道、架构各一份 HTTPS 公告，域名直连 443，不支持 IP 字面量、重定向、查询参数、身份凭据。页面仅用于人工确认，不直接指向安装包。
- JSON 字段严格为 `schema_version: 1`、`product: voxkite`、`bundle_id: com.voxkite.desktop`、`os: darwin`、`arch`、`channel`、`sequence`（正整数）、`version`、`build`、`min_os`（X.Y 或 X.Y.Z）、`issued_at` / `expires_at`（RFC3339，最长 30 天）、`download_bytes`（正整数）、`notes`（纯文本）。签名放在公告完整地址后附加 `.sig`，内容是原始 JSON 字节签名的 128 位十六进制。总超时 12 秒，公告上限 64 KiB、签名上限 512 字节。
- 将接受的原始公告和签名、选择及时间一起按渠道架构原子保存到桌面数据目录的 app-updates 子目录。拒绝旧序号、同序号不同内容和版本/构建号回退，过期不能清空下限。缓存损坏不静默重置。离线或签名异常不是「已是最新」。这是一份提示公告，不提供 TUF、安装包验证或执行授权。

## 验收（Intel macOS，隔离测试）

- 先观察旧版缺少实现和页面入口，再完成实现。于 `voxkite/apps/desktop` 使用 `GOPROXY=off GOMAXPROCS=2`，`go test -count=1 -p 1 ./services -run '^TestAppUpdate' -v`（5 个顶层测试，含 15 个版本/身份子用例）、`go test -count=1 -p 1 ./app` 通过。后者有已有 macOS 链接版本及重复库提示。HTTPS 夹具使用临时密钥与仅测试进程内的 TLS 传输；验证默认关闭、手动检查、空闲和跨重启冷却、签名、过期、防回退、错误架构及授权前不打开页面。
- 于 `frontend` 执行 `pnpm test tests/appUpdate.spec.ts tests/preferences.spec.ts --maxWorkers=1`：28/28 通过（3 项新增测试挂载实际设置页及侧栏，模拟 Wails 与页面打开；未改旧用例）。`pnpm build` 通过，有既有大包提醒。
- 未访问真实发布服务器、未安装或启动用户应用、未在 arm64 实机运行；当前没有正式公告源，生产在线检查及浏览器跳转仍待单独验收。
