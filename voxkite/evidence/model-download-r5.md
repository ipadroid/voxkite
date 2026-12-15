# R5 模型下载首版 · 契约与验证

基线 cde8fc58089d33c2bca6bef6e8ec8dcbc264d9db，macOS Intel。沿用 CLI、daemon、Wails 安装器与 Store，不引入新的通用下载引擎。

## 兼容契约

* 原 /v1/models/{id}/download 仍返回 202 + operation_id。下载改用独立有界 FIFO（最多 16 个含运行项；进程内，同目标加入，重叠任务拒绝），不阻塞 load / unload。授权、来源及完整性规则不变。
* Admin GET /v1/model-inventory 批量返回 items（version / installed / downloadable / transfer_bytes / installed_bytes）及 active（目标 → 操作 ID）；只核对确切版本目录、标记、路径和文件尺寸。加载时仍须全量哈希复验。仅目录 verified 不能声明已安装。旧服务无库存时不从任意文件推测就绪。
* Admin POST /v1/model-downloads/dictation-basic 请求 Silero VAD 与 SenseVoice，逐个处理。只对缺失项产生网络流量，已存在的版本走原有 Verify。已成功项不因另一项失败而移除。前端要求用户确认许可；未核验组件不加入推荐。
* Admin GET /v1/operations/{id} 对下载附加 model_id、stage、bytes_done、bytes_total。字节按当前缺失制品写入量计，包含伴随文件。POST /v1/operations/{id}/cancel 只接受有效下载任务；202 代表停止请求已接收，后台完成清理后终态才显示 canceled。发布临界区后返回 409，不伪造取消。
* 同一 Wails 安装与进度桥用于模型页、向导。恢复页面可重新订阅后台活动任务；未实现进程崩溃后的分块续传。旧服务无法回报字节时仍用不定进度，不以本地状态宣告取消成功。

## 测试与边界

起始红测：真实流式下载未报告字节、空目录误判可用、新增套件按钮缺失。实现后下列命令均退出 0：

- 核心：go test -race -count=1 ./internal/model ./server/httpapi
- 桌面：cd apps/desktop；go test -race -count=1 -timeout=120s ./services -run 'Test(VerifiedCatalogAlone|Model|Onboarding|RuntimeService)'
- 前端：cd apps/desktop/frontend；pnpm exec vitest run tests/models.spec.ts tests/onboarding.spec.ts --maxWorkers=2（16 项）；pnpm run build。

TestAdminActualDownloadCancelAndRetry 和 TestAdminSpeechKitMissingComponentsAndInventory 用真实 ServiceHandler、下载器、临时模型库和本地 TLS 测试服务器：部分写入后取消且连接关闭、重试成功、晚到取消不改终态；套件第二项失败后只重新下载缺失项；已安装文件被截断后库存拒绝。桌面测试含独立临时服务状态与准入，Vue 使用桥夹具。

未运行外网真实制品下载或操作用户目录，未声称已验证生产网络与原生首次试音。下一步建议用全新临时缓存验证真实下载/断网再启动/试说、占用冲突和应用签名。进程持久队列、Range、暂停续传、镜像、整套升级回滚不在此切片；按 Kite Downloader v0.2 后续验收。回退时可独立撤销本提交，已有安装目录和标记格式保持兼容。
