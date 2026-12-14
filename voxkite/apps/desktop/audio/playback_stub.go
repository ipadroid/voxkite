//go:build !cgo || (!darwin && !linux && !windows)

package audio

// MalgoPlaybackProvider 为非 CGO 或未支持平台的播放兜底实现。
type MalgoPlaybackProvider struct{}

// NewMalgoPlaybackProvider 构造兜底播放提供者。
func NewMalgoPlaybackProvider() *MalgoPlaybackProvider {
	return &MalgoPlaybackProvider{}
}

// ListOutputDevices 返回设备不可用错误。
func (p *MalgoPlaybackProvider) ListOutputDevices() ([]Device, error) {
	return nil, ErrDeviceUnavailable
}

// OpenPlayback 返回设备不可用错误。
func (p *MalgoPlaybackProvider) OpenPlayback(_ string, _ PlaybackFormat) (PlaybackStream, error) {
	return nil, ErrDeviceUnavailable
}
