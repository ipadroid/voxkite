//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <WebKit/WebKit.h>

// Called from the coordinator's background goroutine. Bind only to the main
// app's local page. Pass text as structured data, never as executable source.
int vkLocalEditor(const char *action, const char *session, const char *text) {
    if (NSThread.isMainThread) return 0;
    @autoreleasepool {
        if (@available(macOS 11.0, *)) {
            NSString *op = [NSString stringWithUTF8String:action];
            NSString *key = [NSString stringWithUTF8String:session];
            NSString *value = [NSString stringWithUTF8String:text];
            if (!op || !key || !value) return 0;
            dispatch_semaphore_t done = dispatch_semaphore_create(0);
            __block int result = -1;
            NSDate *until = [NSDate dateWithTimeIntervalSinceNow:0.8];
            dispatch_async(dispatch_get_main_queue(), ^{
                NSResponder *r = NSApp.keyWindow.firstResponder;
                while (r && ![r isKindOfClass:WKWebView.class]) r = r.nextResponder;
                WKWebView *web = (WKWebView *)r;
                if (!NSApp.isActive || !web || ![web.URL.scheme isEqual:@"wails"] ||
                    ![web.URL.host isEqual:@"localhost"] || until.timeIntervalSinceNow <= 0) {
                    result = 0;
                    dispatch_semaphore_signal(done);
                    return;
                }
                [web callAsyncJavaScript:@"if (!document.hasFocus() || Date.now()>deadline) return 0; return await window.voxkiteLocalDictation(op,key,value)"
                    arguments:@{@"op":op, @"key":key, @"value":value, @"deadline":@(until.timeIntervalSince1970 * 1000)}
                    inFrame:nil inContentWorld:WKContentWorld.pageWorld
                    completionHandler:^(id answer, NSError *error) {
                        if (!error && [answer isKindOfClass:NSNumber.class]) result = [answer intValue];
                        dispatch_semaphore_signal(done);
                    }];
            });
            if (dispatch_semaphore_wait(done, dispatch_time(DISPATCH_TIME_NOW, NSEC_PER_SEC))) return -1;
            return result;
        }
        return 0;
    }
}
