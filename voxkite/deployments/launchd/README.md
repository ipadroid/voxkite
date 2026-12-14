# macOS 用户 LaunchAgent

创建 `~/Library/LaunchAgents/` 后，将 `io.voxkite.serve.plist` 复制进去。把 `/ABSOLUTE/PATH/TO/` 替换为本机安装目录的绝对路径。若路径含 XML 保留字符，按 XML 规则转义。准备缓存、凭据父目录和日志目录，将权限设为 `700`。安装对应的 `voxkite`、`voxkite-worker`、模型目录和 provider。Worker 通过 stdio 通信。

样例的 `--catalog` 指向 `<安装目录>/models/catalog.json`，该文件必须存在：`serve` 读取不到目录时以 `INVALID_ARGUMENT: catalog file does not exist` 退出。仓库内的副本是 `voxkite/models/catalog.json`，复制到该位置即可：

```sh
mkdir -p /ABSOLUTE/PATH/TO/models /ABSOLUTE/PATH/TO/state /ABSOLUTE/PATH/TO/logs
chmod 700 /ABSOLUTE/PATH/TO/state /ABSOLUTE/PATH/TO/logs
cp voxkite/models/catalog.json /ABSOLUTE/PATH/TO/models/catalog.json
```

模型按模型管理规则放入缓存目录（`<安装目录>/state/cache`），用 `voxkite models import` 导入，样例不自动下载模型。

服务仅监听 `127.0.0.1:18080`。服务创建仅 owner 可访问的凭据文件；不要将凭据内容放入 plist、日志、环境变量或命令行。日志目录应保持私有。

```sh
plutil -lint ~/Library/LaunchAgents/io.voxkite.serve.plist
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/io.voxkite.serve.plist
# 如需手动启动已加载的服务：
launchctl kickstart gui/$(id -u)/io.voxkite.serve
/ABSOLUTE/PATH/TO/bin/voxkite status --endpoint http://127.0.0.1:18080 --format json
launchctl bootout gui/$(id -u)/io.voxkite.serve
# 可选：移除用户安装文件
rm ~/Library/LaunchAgents/io.voxkite.serve.plist
```

本样例不自动重启服务。卸载 plist 不会删除缓存、凭据或日志；按需安全清理这些文件。
