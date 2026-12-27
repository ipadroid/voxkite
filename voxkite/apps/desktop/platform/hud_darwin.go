//go:build darwin && cgo

package platform

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework QuartzCore
#include <stdlib.h>
#include <stdint.h>
void vkHUDShow(const char*,const char*,const char*,const char*,const char*,double,uintptr_t,int);
void vkHUDHide(void);
void vkHUDRelease(void);
int vkHUDVisible(void);
int vkHUDFront(void);
void vkHUDPump(void);
*/
import "C"

import (
	"fmt"
	"math"
	"runtime/cgo"
	"strings"
	"sync/atomic"
	"unsafe"
)

type darwinHudWindow struct {
	style        atomic.Int32
	cancel       func(string)
	closePreview func()
}

type hudPresentation struct{ kind, title, clock, preview, copyText string }

// Compress microphone RMS for display only. Silence remains at the baseline.
func hudSignal(rms float64) float64 {
	if !(rms > 0) {
		return 0
	}
	return math.Sqrt(rms / (rms + .04))
}

func presentHUD(s HudViewState) hudPresentation {
	// The style preview is not an active microphone session.
	if s.SessionID == "hud-preview" && s.State == "recording" {
		return hudPresentation{kind: "preview", title: "样式预览 · 未使用麦克风"}
	}
	v := hudPresentation{kind: s.State, preview: s.PreviewText}
	switch s.State {
	case "preparing":
		v.title = "准备麦克风…"
	case "recording":
		v.title = "正在听…"
		sec := max(int64(0), s.DurationMs/1000)
		v.clock = fmt.Sprintf("%02d:%02d", sec/60, sec%60)
	case "finalizing":
		v.title = "正在转成文字…"
	case "rewriting":
		v.title = "正在润色…"
	case "delivering":
		v.title = "正在输入…"
	case "draft":
		v.title = "已取消输入，可复制正文"
		if s.ErrorMessage != "" && !strings.HasPrefix(s.ErrorMessage, "已取消输入") {
			v.title = "已保留原文，请核对后复制"
		}
		v.copyText = s.PreviewText
	case "cancelled":
		v.kind = "dismissed"
		v.preview = ""
		v.title = "已取消"
	default:
		v.kind = "error"
		v.title = "语音输入失败"
		v.preview = "请检查麦克风和语音识别服务后重试"
		switch s.DeliveryStatus {
		case DeliveryStatusDelivered:
			v.kind = "success"
			v.title = "已输入"
			v.preview = ""
		case DeliveryStatusBlocked, DeliveryStatusUnknown, DeliveryStatusFailed:
			v.title = "没有输入到目标应用"
			if strings.TrimSpace(s.PreviewText) != "" {
				v.title = "没有输入到目标应用。文字已保留。"
			}
			switch {
			case s.DeliveryStatus == DeliveryStatusUnknown:
				v.title = "请确认是否已输入"
			case strings.Contains(s.ErrorMessage, "未识别到有效语音"):
				v.title = "没有听清"
				v.preview = "请靠近麦克风，再说一次"
				return v
			case strings.Contains(s.ErrorMessage, "权限"):
				v.title = "请开启辅助功能权限"
			case strings.Contains(s.ErrorMessage, "剪贴板"):
				v.title = "剪贴板受保护，请手动复制"
			case strings.Contains(s.ErrorMessage, "密码"):
				v.title = "密码框不支持听写"
			case strings.Contains(s.ErrorMessage, "切换"):
				v.title = "输入位置已改变"
			case strings.Contains(s.ErrorMessage, "捕获目标失败") || strings.Contains(s.ErrorMessage, "不可编辑"):
				v.title = "未找到输入框"
			}
			v.preview = s.PreviewText
			if strings.TrimSpace(s.PreviewText) != "" {
				v.copyText = s.PreviewText
			}
		default:
			if strings.Contains(s.ErrorMessage, "权限") {
				v.preview = "请在系统设置中检查语音输入权限"
			}
		}
	}
	return v
}

// The coordinator installs this once before publishing itself.
func (h *darwinHudWindow) SetPreviewCloseHandler(f func()) { h.closePreview = f }
func (h *darwinHudWindow) SetCancelHandler(f func(string)) { h.cancel = f }
func (h *darwinHudWindow) ShowSuccess(id string) {
	h.Show(HudViewState{Visible: true, SessionID: id, State: "completed", DeliveryStatus: DeliveryStatusDelivered})
}

//export vkHUDAction
func vkHUDAction(raw C.uintptr_t, clicked C.int) {
	handle := cgo.Handle(raw)
	if clicked != 0 {
		go handle.Value().(func())()
	} else {
		handle.Delete()
	}
}

func (h *darwinHudWindow) SetStyle(style string) {
	h.style.Store(map[string]int32{"capsule": 0, "ink": 1, "frost": 2, "blue": 3}[style])
}

func (h *darwinHudWindow) Show(s HudViewState) {
	if !s.Visible {
		h.Hide()
		return
	}
	v := presentHUD(s)
	var action cgo.Handle
	if s.SessionID == "hud-preview" && h.closePreview != nil {
		action = cgo.NewHandle(h.closePreview)
	}
	if h.cancel != nil && s.SessionID != "" && s.SessionID != "hud-preview" && (s.State == "preparing" || s.State == "recording" || s.State == "finalizing" || s.State == "rewriting" || s.State == "draft") {
		cancel, id := h.cancel, s.SessionID
		action = cgo.NewHandle(func() { cancel(id) })
	}
	var args [5]*C.char
	for i, value := range []string{v.kind, v.title, v.clock, v.preview, v.copyText} {
		args[i] = C.CString(value)
		defer C.free(unsafe.Pointer(args[i]))
	}
	C.vkHUDShow(args[0], args[1], args[2], args[3], args[4], C.double(hudSignal(s.Level)), C.uintptr_t(action), C.int(h.style.Load()))
}
func (h *darwinHudWindow) Hide()                { C.vkHUDHide() }
func (h *darwinHudWindow) SetNonActivating()    {}
func (h *darwinHudWindow) isPanelVisible() bool { return C.vkHUDVisible() != 0 }
func (h *darwinHudWindow) frontmostPID() int    { return int(C.vkHUDFront()) }
func pumpMainRunLoopOnce()                      { C.vkHUDPump() }
func (h *darwinHudWindow) CloseForTest()        { C.vkHUDRelease() }
