//go:build !darwin || !cgo

package platform

// NewPlatformAdapter 在非 darwin 或未启用 CGO 的环境下返回受控 stub 适配器。
func NewPlatformAdapter() Adapter {
	return Adapter{
		Hotkey:    &unsupportedHotkeyProvider{},
		Focus:     &unsupportedFocusInspector{},
		Deliverer: &unsupportedTextDeliverer{},
		HUD:       &noopHudWindow{},
	}
}

type unsupportedHotkeyProvider struct{}

func (u *unsupportedHotkeyProvider) Register(HotkeyConfig) error { return ErrPlatformUnsupported }
func (u *unsupportedHotkeyProvider) Events() <-chan HotkeyEvent  { return nil }
func (u *unsupportedHotkeyProvider) Unregister() error           { return nil }
func (u *unsupportedHotkeyProvider) Close() error                { return nil }

type unsupportedFocusInspector struct{}

func (u *unsupportedFocusInspector) CaptureTarget() (TargetInfo, error) {
	return TargetInfo{Verified: false, Reason: ErrPlatformUnsupported.Error()}, ErrPlatformUnsupported
}

func (u *unsupportedFocusInspector) VerifyTarget(TargetInfo) (TargetVerifyResult, error) {
	return TargetVerifyResult{Valid: false, Blocked: true, Reason: ErrPlatformUnsupported.Error()}, ErrPlatformUnsupported
}

type unsupportedTextDeliverer struct{}

func (u *unsupportedTextDeliverer) Deliver(_ TargetInfo, _ string, _ DeliveryStrategy) DeliveryResult {
	return DeliveryResult{
		Status:          DeliveryStatusBlocked,
		Method:          "none",
		Reason:          ErrPlatformUnsupported.Error(),
		RetainedForCopy: true,
	}
}

type noopHudWindow struct{}

func (n *noopHudWindow) Show(HudViewState) {}
func (n *noopHudWindow) Hide()             {}
func (n *noopHudWindow) SetNonActivating() {}

// ProbePermissions 在非 darwin/CGO 环境下返回全 false 的兜底探针结果。
func ProbePermissions() PermissionProbe {
	return PermissionProbe{}
}
