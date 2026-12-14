//go:build darwin && cgo

package platform

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Cocoa -framework QuartzCore
#include <stdlib.h>
#include <stdint.h>
void vkCaptionsOpen(uintptr_t,int,int,int,int);
void vkCaptionsText(uintptr_t,const char*,int);
void vkCaptionsClose(uintptr_t);
int vkCaptionsVisible(void);
int vkCaptionsStyle(void);
int vkCaptionsFontSize(void);
int vkCaptionsOpacity(void);
int vkCaptionsLines(void);
double vkCaptionsHeight(void);
double vkCaptionsWidth(void);
int vkCaptionsFieldMaxLines(void);
double vkCaptionsFieldHeight(void);
void vkCaptionsFieldText(char*,int);
void vkCaptionsClickStop(void);
int vkHUDFront(void);
*/
import "C"

import (
	"runtime/cgo"
	"sync/atomic"
	"unsafe"
)

type captionPanel struct {
	token   cgo.Handle
	options CaptionOptions
	closed  atomic.Bool
}

// OpenCaptions opens the native non-activating caption panel. Calling it
// without options preserves the legacy appearance (capsule, 22pt, 95%,
// 2 lines); passing options applies the normalized style/size/opacity/lines.
func OpenCaptions(stop func(), options ...CaptionOptions) CaptionWindow {
	opt := normalizedCaptionOptions(options)
	if stop == nil {
		stop = func() {}
	}
	w := &captionPanel{token: cgo.NewHandle(stop), options: opt}
	C.vkCaptionsOpen(C.uintptr_t(w.token), C.int(captionStyleIndex(opt.Style)),
		C.int(opt.FontSize), C.int(opt.Opacity), C.int(opt.Lines))
	return w
}

// The session event pump owns updates and the single terminal close.
func (w *captionPanel) Update(text string, final bool) {
	if w == nil || text == "" || w.closed.Load() {
		return
	}
	v := C.CString(text)
	defer C.free(unsafe.Pointer(v))
	var commit C.int
	if final {
		commit = 1
	}
	C.vkCaptionsText(C.uintptr_t(w.token), v, commit)
}

func (w *captionPanel) Close() {
	if w == nil || !w.closed.CompareAndSwap(false, true) {
		return
	}
	C.vkCaptionsClose(C.uintptr_t(w.token))
}

// --- Native introspection used by captions_*_test.go (same pattern as the
// HUD probes in hud_darwin.go). These only read panel state; they never
// touch the user's clipboard, configuration or other applications. ---

type captionMetricsSnapshot struct {
	Style         int
	FontSize      int
	Opacity       int
	Lines         int
	FieldMaxLines int
	Height        float64
	Width         float64
	FieldHeight   float64
}

func captionPanelVisible() bool { return C.vkCaptionsVisible() != 0 }
func captionClickStop()         { C.vkCaptionsClickStop() }
func captionFrontmostPID() int  { return int(C.vkHUDFront()) }
func captionPanelMetrics() captionMetricsSnapshot {
	return captionMetricsSnapshot{
		Style:         int(C.vkCaptionsStyle()),
		FontSize:      int(C.vkCaptionsFontSize()),
		Opacity:       int(C.vkCaptionsOpacity()),
		Lines:         int(C.vkCaptionsLines()),
		FieldMaxLines: int(C.vkCaptionsFieldMaxLines()),
		Height:        float64(C.vkCaptionsHeight()),
		Width:         float64(C.vkCaptionsWidth()),
		FieldHeight:   float64(C.vkCaptionsFieldHeight()),
	}
}
func captionFieldText() string {
	buf := make([]byte, 8192)
	C.vkCaptionsFieldText((*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
	end := 0
	for end < len(buf) && buf[end] != 0 {
		end++
	}
	return string(buf[:end])
}
