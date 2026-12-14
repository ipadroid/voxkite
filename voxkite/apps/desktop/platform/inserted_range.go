package platform

// InsertedRangeSnapshot 描述对“刚插入范围”的受限读取结果。
// 所有位置/长度均为 UTF-16 代码单元（与 AXSelectedTextRange /
// AXNumberOfCharacters / AXStringForRange 的计数一致）。
// Text 仅包含所请求范围的文本，绝不包含字段其余内容。
type InsertedRangeSnapshot struct {
	Current            TargetInfo
	Verified           bool
	Reason             string // 稳定原因码（secure_field / target_changed / range_invalid / range_unsupported / released 等），不含文本
	SelectionLocation  int
	SelectionLength    int
	NumberOfCharacters int
	Text               string
}

// InsertedRangeReader 是持有一份独立保留引用的受限范围读取器（私有实现由平台层提供）。
// 每次读取前后均须复核同一元素、同一窗口与非敏感属性；Release 恰一次生效。
type InsertedRangeReader interface {
	InsertedRangeState() InsertedRangeSnapshot
	// ReadRange 读取 [location, location+length)（UTF-16 单位）；期望选区与总数
	// 必须与读取瞬间一致，否则不读取正文。期望值由调用方在同一次状态读取中取得。
	ReadRange(location, length, expectSelLoc, expectSelLen, expectNumChars int) InsertedRangeSnapshot
	Release()
}
