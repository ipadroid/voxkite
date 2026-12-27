package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// desktopOwnerPath 在 macOS 应用包内解析同级 voxkite-worker 作为独立属主。
// 非 .app 环境返回空字符串，保持既有 CLI/开发测试行为不变。
func desktopOwnerPath() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return bundledOwnerPath(exe)
}

func bundledOwnerPath(exe string) string {
	dir := filepath.Dir(exe)
	contents := filepath.Dir(dir)
	if !filepath.IsAbs(exe) || filepath.Base(dir) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(filepath.Dir(contents), ".app") {
		return ""
	}
	return filepath.Join(dir, "voxkite-worker")
}
