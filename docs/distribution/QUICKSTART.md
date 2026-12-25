# VoxKite：macOS 首版

1. 确认系统为 macOS 15 或更新，并按硬件选择 Intel (amd64) 或 Apple 芯片 (arm64)。在 [VoxKite 官方发布页](https://github.com/ipadroid/voxkite/releases) 下载对应 ZIP 和 `SHA256SUMS`；终端运行 `shasum -a 256 -c SHA256SUMS` 校验。
2. 解压，打开包内 VoxKite 应用。此包采用临时签名，未公证；系统阻止启动时，请遵循 Apple 安全提示，不关闭系统防护。
3. 按需授权麦克风。只有使用跨应用语音输入时才需要对应辅助功能权限。首次使用需在「模型管理」安装所需模型；压缩包未内置模型、外部推理工具或用户录音。
4. 使用文档：[中文官网](https://voxkite.pages.dev/zh/docs) · [English documentation](https://voxkite.pages.dev/en/docs)。第三方许可位于 `VoxKite.app/Contents/Resources/licenses/`。

此版本没有承诺 macOS Monterey、Windows 或 Linux 桌面兼容性。
