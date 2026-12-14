//go:build darwin && cgo

package services

import "github.com/ipadroid/voxkite/apps/desktop/platform"

// defaultSelectionTextReader 返回 macOS 可信 AX 选区读取器（不发键、不碰剪贴板）。
func defaultSelectionTextReader() SelectionTextReader {
	return platform.NewSelectionReader()
}
