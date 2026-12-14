//go:build !native || !cgo || (!darwin && !linux && !windows)

package microphone

import "github.com/ipadroid/voxkite/pkg/speech"

// ListDevices lists available capture devices.
func ListDevices() ([]Device, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "microphone capture unavailable")
}

// Open starts capture from the specified device, or the default when empty.
func Open(deviceID string) (*Capture, error) {
	return nil, speech.NewError(speech.CodeUnsupported, "microphone capture unavailable")
}
