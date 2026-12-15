# 模型管理：手动刷新签名清单

2026-12-15 · Intel macOS · 交付基线 `bb64eaf`，独立工作树 `dot/voxkite-catalog-refresh`。

## 触发与生效

- 「模型管理 → 清单地址」可查看、保存完整的公网 HTTPS 清单文件地址或恢复内置地址。保存/重启/打开页面均不向清单站发请求。「刷新状态」只查本机运行状态；只有「刷新清单」读取清单及同地址追加 `.sig` 的十六进制签名，不发送语音、文本、凭证或本机库存。
- 验证 HTTPS 证书及实际连接目的地，拒绝重定向、私网和带账号/查询/片段的 URL。两次请求共享 20 秒预算；清单上限 4 MiB，签名上限 512 字节。发布公钥固定于应用，不从服务器获取。沿用原始 JSON 字节签名、schema_version 1、最多 128 个新增 ID、现有许可/验证/大小/摘要规则。
- 远端是**累计增量**：允许新 ID，不替换内置 ID 或已接受的条目。签名有效且初次 entries 为 [] 不改快照；相同清单重复刷新不重复新增。拒绝后退时，保留上次可用版本。
- 在桌面数据目录的 catalog-updates 下独立保存地址；current.json 原子提交签名和原始内容。启动时用应用内置公钥重新校验，生成一份快照供 UI、安装器、受管服务共享。若缓存损坏则提示并继续使用内置清单，可重新拉取修复。显式指定的离线环境变量优先，停用联网刷新。
- 刷新不重启任何服务，不下载安装，不改变默认模型。新增时完成任务后退出并重开 Voxkite，进入高级模式查看；若旧受管服务仍在运行，界面提示手动重启本地服务。外部独立服务不跟随桌面清单。

## 实测

- 先写测试，旧版本拒绝签名空清单，新页面用例缺少入口。修改后：
- `voxkite/`：`GOPROXY=off GOMAXPROCS=2 go test -p 1 -count=1 ./internal/model`、`go vet ./internal/model` 退出 0。
- `voxkite/apps/desktop/`：`GOPROXY=off GOMAXPROCS=2 go test -p 1 -count=1 ./services -run 'Test(CatalogSource|DesktopCatalogOverlay|CatalogASR|ModelImport|StartManagedRealVoxkiteServeAndLifecycle|ModelServiceCatalogBasicAndAdvanced)'`、`go test -race -p 1 -count=1 ./services -run 'TestCatalogSource(ManualOnly|CumulativeAndLastGood|ReverifyCacheAndOfflinePolicy)'`、`go vet ./services` 退出 0。离线 TLS 夹具涵盖空增量、重复刷新、累计新增、签名不匹配、变更/删除旧条目、许可不全、超限、取消、跳转、缓存损坏/恢复与离线覆盖。真实临时 voxkite serve 验证：新增 1 条不打断 PID，保留旧后台时能识别，完整重启后高级列表出现该 ID，未安装且不是默认模型。
- 同目录可选线上冒烟：`VOXKITE_TEST_CATALOG_PUBLISHER=1 GOPROXY=off GOMAXPROCS=2 go test -p 1 -count=1 ./services -run '^TestCatalogSourcePublisherSmoke$' -v` 退出 0。仅正式 ModelService 通过 HTTPS 获取默认地址 JSON 与签名，临时目录记录 added=0、pending=0、重开 active=0。没有下载任何模型。默认测试不访问公网。
- `apps/desktop/frontend/`：`pnpm test tests/modelCatalog.spec.ts tests/modelImport.spec.ts tests/models.spec.ts --maxWorkers=1` 19/19 通过；`pnpm build` 退出 0（有打包体积提醒）。挂载真实 ModelsPage 模拟用户操作，验证调用目标和参数、保存/恢复不联网、失败提示、重启提示、导入和状态刷新不回归。测试使用模拟 Wails 桥，未启动用户正在使用的桌面应用。
- 未执行安装覆盖、用户真实业务中的重启或生产模型下载；新增条目路径使用隔离测试签名。完整桌面安装包和服务器发布由整合方验证。
