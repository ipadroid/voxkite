# D08 · 本地模型导入（macOS，离线夹具）

基线：9254c836549d735b8bae41f17c265f9aab17cf17。桌面模型管理 → 导入本地模型。未改模型清单、用户配置、许可、默认模型、加载策略或远端服务。

## 使用与边界

- 点击入口才扫描。受管的 model-library/store 和默认 voxkite/models 分别用同级 imports；自选模型库用 **所选库内** 的 imports。打开目录才创建它，不自动扫描系统下载目录。可以改选单个文件或文件夹，重新扫描沿用当前会话内的选择。
- 只查当前目录、直接子目录和清单声明的相对路径；上限 1,024 个直接子项，超过时可直接选包。支持清单固定的 tar、tar.gz、tar.bz2、单文件及同目录配套文件、已解压目录。目录只将声明的文件复制到暂存区，不执行或拷贝额外脚本。未命中、缺件、哈希不符的文件不注册成模型。
- 无须按原文件名识别包：归档按 SHA-256 与字节数识别；目录按全部必需文件的路径、大小与 SHA-256 识别，同 ID + 版本去重。扫描和许可确认分离，前端不能指定任意安装路径。切换模型库、重新扫描、清单或文件内容改变均须重新验证。
- 仅 verified 或当前已授权的受管本地实验模式允许安装；实验条目必须有来源证据，Parakeet 另需受管进程已启用专门许可。blocked 与外部服务均不能用此入口安装。用户确认后先检查空间，按下载锁 → 版本锁顺序串行化；私有副本经原有限额解包，复用 Store 的完整清单校验、标记与同盘原子发布。已有有效版本不覆盖。导入不会下载、切换模型或启动推理。

## 验证（从 voxkite/ 开始，退出码均为 0）

- GOPROXY=off go test -race -count=1 ./internal/model ./server/httpapi：两包通过。涵盖改名包与目录去重、重扫、替换为同尺寸不同内容、清单改变、错误内部文件、配套文件缺失、安装前取消、失败后无半安装、导入后 Downloader.Pull 命中本地存储，TLS 测试服务器请求数 0。
- GOPROXY=off go vet ./internal/model：通过。
- cd apps/desktop；GOPROXY=off go test -race -count=1 -timeout 180s ./services -run 'Test(Model|Onboarding|RuntimeService)'；GOPROXY=off go vet ./services：通过。TestModelImportManagedInventory 在隔离目录启动真实受管二进制及临时目录服务，使用合成 tar 包和测试清单。预览时未安装，确认后 ListCatalog 通过真实库存接口返回 INSTALLED，不是 LOADED。测试同时覆盖未同意许可、策略禁用、外部服务、旧凭据、换库、失败后重扫。
- cd apps/desktop；GOPROXY=off go test -count=1 ./services ./app -run TestModelImport：通过，app 仅编译链接，未选择 app 测试；macOS 链接器有已有版本及重复库警告。
- cd apps/desktop/frontend；pnpm install --offline --frozen-lockfile --ignore-scripts；pnpm exec vitest run tests/modelImport.spec.ts tests/models.spec.ts tests/onboarding.spec.ts --maxWorkers=2：19/19 通过，使用真实 ModelsPage 与模拟 Wails 调用。pnpm run build：通过，有既有 JS chunk 大小提示。

未做：没有下载真实模型、触碰用户模型目录、切换用户偏好或加载推理权重；没有在用户正在使用的桌面上弹出原生选择器或打开 Finder，需在集成安装包中手动验证这些系统界面。测试夹具不是上游模型验证或许可证明。
