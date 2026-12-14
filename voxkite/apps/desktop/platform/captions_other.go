//go:build !darwin || !cgo

package platform

// OpenCaptions reports an unsupported window backend to StartRealtime.
// Options are accepted (and normalized by callers via CaptionOptions)
// so the call shape is identical on every platform.
func OpenCaptions(_ func(), _ ...CaptionOptions) CaptionWindow { return nil }
