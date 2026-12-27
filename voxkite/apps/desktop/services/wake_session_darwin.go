//go:build darwin && cgo

package services

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework CoreGraphics -framework Foundation
#include <stdlib.h>
#import <CoreGraphics/CoreGraphics.h>
#import <Foundation/Foundation.h>

static int wake_session_open(void) {
 @autoreleasepool {
 NSDictionary *session = CFBridgingRelease(CGSessionCopyCurrentDictionary());
 return session && [session[@"kCGSSessionOnConsoleKey"] boolValue] && ![session[@"CGSSessionScreenIsLocked"] boolValue];
 }
}

static char *wake_pinyin(const char *text){
 @autoreleasepool {
 NSString *s = [NSString stringWithUTF8String:text];
 NSString *out = [[s stringByApplyingTransform:NSStringTransformMandarinToLatin reverse:NO] precomposedStringWithCanonicalMapping];
 return out ? strdup(out.UTF8String) : NULL;
 }
}
*/
import "C"

import "unsafe"

func wakeSessionOpen() bool { return C.wake_session_open() != 0 }
func wakePinyin(text string) string {
	in := C.CString(text)
	defer C.free(unsafe.Pointer(in))
	out := C.wake_pinyin(in)
	if out == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(out))
	return C.GoString(out)
}
