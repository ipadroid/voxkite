# VoxKite 网站

与 FleetKite 一样使用 Next.js + Fumadocs + MDX，构建为 Cloudflare Pages 静态站点，不运行推理服务。中文入口 `/zh`，英文入口 `/en`，`/api/search` 是客户端使用的预生成索引。

```sh
npm ci
npm run build
npm run check:export
```

内容在 `content/docs/`，中文无后缀，英文 `*.en.mdx`；保持两种语言的页面 slug 和 sidebar 顺序一致。更新截图时，只用真实、已清除个人数据的界面，并把拍摄版本和语言记录到截图说明。

Cloudflare Pages 项目 `voxkite` 使用 **Direct Upload**；生产分支 `main`，产物 `out/`。参考 FleetKite：GitHub Actions PR 只构建，合入 `main` 后部署。仓库需要 `CLOUDFLARE_ACCOUNT_ID` 与 `CLOUDFLARE_API_TOKEN`，令牌只授予相关账户的 Pages: Edit，不写入代码、日志或构建资源。

发布前本地验证两种语言首页、侧栏、读者搜索、安装链接、截图和手机布局。确认公开页面不泄露仓库私有路径、账号、安装材料或个人数据。下载页动态读取 GitHub 最新正式版，只展示对应正式版的文件，不显示草稿或预览版。未发布或无法读取时，页面保留 GitHub 发布记录入口。

操作图来自当前桌面 Vue 源码的隔离预览，注入演示文件、模型状态与偏好，不读本机账户、路径、录音或历史。截图不代表已完成原生录音、推理或模型下载的测试。
