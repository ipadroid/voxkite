//go:build !darwin || !cgo

package services

func wakeSessionOpen() bool    { return false }
func wakePinyin(string) string { return "" }
