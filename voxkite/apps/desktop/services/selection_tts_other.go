//go:build !darwin || !cgo

package services

// 非 macOS/CGO 构建无可信 AX 选区读取实现：返回 nil，服务以 UNSUPPORTED 明确拒绝。
func defaultSelectionTextReader() SelectionTextReader {
	return nil
}
