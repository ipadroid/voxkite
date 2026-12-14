# Linux 用户级 systemd 样例

此样例使用当前用户的 systemd manager，不需要 sudo。准备与本机平台匹配的 `voxkite` 和 `voxkite-worker` 二进制及其 native provider 依赖，安装到 `~/.local/bin/`；将仓库的 `voxkite/models/catalog.json` 复制到 `~/.local/share/voxkite/catalog.json`。自行准备兼容的模型并按模型管理规则放入缓存；样例不启用 mock，也不自动下载模型。Worker 通过 stdio 通信。

单元使用 systemd 展开的 `%S/voxkite` 作为私有状态目录，其中 `cache` 存放模型，`credentials.json` 存放服务生成的凭据。可用 `systemctl --user show -p ExecStart voxkite.service` 确认实际路径。Debian 12 的 systemd 252 在验收环境中解析为 `~/.config/voxkite`。

`%S` 的含义随 service manager 而变：系统级 manager 展开为 `/var/lib`，**用户级 manager 展开为 `$XDG_CONFIG_HOME`**（未设置时即 `~/.config`）。本样例是用户级单元，`StateDirectory=voxkite` 也建在同一个 `$XDG_CONFIG_HOME/voxkite` 下，两者一致。若在系统级 manager 中使用本单元，路径会整体移到 `/var/lib/voxkite`。`StateDirectoryMode=0700` 和 `UMask=0077` 限制访问；已有目录和文件也须由用户检查并保持私有。不要将凭据内容放入单元、环境变量、命令行或日志。服务只监听本机 `127.0.0.1:18080`。

```sh
mkdir -p ~/.config/systemd/user ~/.local/share/voxkite
cp voxkite/models/catalog.json ~/.local/share/voxkite/catalog.json
cp voxkite/deployments/systemd/voxkite.service ~/.config/systemd/user/voxkite.service
systemd-analyze --user verify ~/.config/systemd/user/voxkite.service
systemctl --user daemon-reload
systemctl --user start voxkite.service
~/.local/bin/voxkite status --endpoint http://127.0.0.1:18080 --format json
journalctl --user -u voxkite.service
systemctl --user stop voxkite.service
rm ~/.config/systemd/user/voxkite.service
systemctl --user daemon-reload
```

如需登录时自动启动，可在启动后执行 `systemctl --user enable voxkite.service`；删除单元前先执行 `systemctl --user disable voxkite.service`。不启用时仅手动启动。停止和删除单元不会删除模型缓存和凭据，须由用户自行管理。`KillMode=mixed` 先向主进程发送终止信号，使其有机会关闭 HTTP 服务并回收 Worker；15 秒停止期限覆盖当前各 5 秒的 HTTP 和 Worker 关停限时，并留有余量。
