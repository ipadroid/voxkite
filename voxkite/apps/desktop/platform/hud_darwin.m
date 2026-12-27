//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <QuartzCore/QuartzCore.h>
#import <math.h>

extern void vkHUDAction(uintptr_t, int);

static void onHUDMain(dispatch_block_t work) {
    if (NSThread.isMainThread) work();
    else dispatch_sync(dispatch_get_main_queue(), work);
}
static BOOL reduced(void) {
    return NSWorkspace.sharedWorkspace.accessibilityDisplayShouldReduceMotion;
}
static NSColor *tint(CGFloat r,CGFloat g,CGFloat b) {
    return [NSColor colorWithSRGBRed:r green:g blue:b alpha:1];
}

// A small, continuously sampled envelope. Silence settles into dots.
@interface VKPulse : NSView {
    CGFloat bars[13];
    CGFloat envelope;
}
@property CGFloat level;
@property(strong) NSColor *accent;
@property(copy) NSString *phase;
@property(strong) NSTimer *timer;
@end

@implementation VKPulse
- (void)stop {
    [_timer invalidate];
    _timer = nil;
    envelope = _level = 0;
    memset(bars, 0, sizeof(bars));
}
- (void)tick {
    CGFloat target = MAX(0,MIN(1,_level));
    envelope += (target-envelope)*(target>envelope ? .65 : .24);
    memmove(bars,bars+1,sizeof(bars)-sizeof(CGFloat));
    bars[12] = envelope;
    self.needsDisplay = YES;
}
- (void)run {
    if (reduced()) {
        [self tick];
        return;
    }
    if (_timer) return;
    __weak VKPulse *weakSelf = self;
    _timer = [NSTimer timerWithTimeInterval:1.0/30 repeats:YES block:^(NSTimer *t){
        [weakSelf tick];
    }];
    [NSRunLoop.mainRunLoop addTimer:_timer forMode:NSRunLoopCommonModes];
}
- (void)drawRect:(NSRect)rect {
    double now = reduced()?0:CACurrentMediaTime();
    if ([_phase isEqual:@"recording"]) {
        for(int i=0;i<13;i++) {
            CGFloat x=i/12.0;
            CGFloat amp=reduced()?envelope:bars[i];
            CGFloat height=3+amp*28*(.50+.50*sin(M_PI*x))*(.76+.24*cos(now*9-i*1.4));
            [_accent setFill];
            [[NSBezierPath bezierPathWithRoundedRect:NSMakeRect(1+i*4.5,16-height/2,3,height)
                                              xRadius:1.5 yRadius:1.5] fill];
        }
    } else {
        for(int i=0;i<12;i++){
            CGFloat theta=i*M_PI/6-now*4.8;
            [[_accent colorWithAlphaComponent:.18+.82*i/11.] setFill];
            [[NSBezierPath bezierPathWithOvalInRect:NSMakeRect(14.4+10*cos(theta),14.4+10*sin(theta),3.2,3.2)] fill];
        }
    }
}
@end

@interface VKCapsule : NSPanel
@property(strong) NSView *glass;
@property(strong) NSVisualEffectView *frost;
@property(strong) CAGradientLayer *fill;
@property int theme;
@property(strong) NSTextField *heading,*clock,*caption;
@property(strong) NSButton *closeButton,*clipboardButton;
@property(strong) NSImageView *symbol;
@property(strong) VKPulse *pulse;
@property(copy) NSString *phase,*fullText;
@property uintptr_t actionToken;
@property NSUInteger revision;
@end

static NSTextField *label(NSView *parent, NSFont *font, CGFloat opacity) {
    NSTextField *text=[NSTextField labelWithString:@""];
    text.font=font;
    text.textColor=[NSColor colorWithWhite:1 alpha:opacity];
    text.lineBreakMode=NSLineBreakByTruncatingTail;
    text.maximumNumberOfLines=1;
    [parent addSubview:text];
    return text;
}

@implementation VKCapsule
- (BOOL)canBecomeKeyWindow {return NO;}
- (BOOL)canBecomeMainWindow {return NO;}
- (instancetype)init {
    self=[super initWithContentRect:NSMakeRect(0,0,280,56)
         styleMask:NSWindowStyleMaskBorderless|NSWindowStyleMaskNonactivatingPanel
         backing:NSBackingStoreBuffered defer:NO];
    if(!self) return nil;
    self.releasedWhenClosed=NO;
    self.floatingPanel=YES;
    self.level=NSFloatingWindowLevel;
    self.hidesOnDeactivate=NO;
    self.collectionBehavior=NSWindowCollectionBehaviorCanJoinAllSpaces|NSWindowCollectionBehaviorFullScreenAuxiliary|NSWindowCollectionBehaviorStationary;
    self.opaque=NO;
    self.backgroundColor=NSColor.clearColor;
    self.hasShadow=YES;
    self.appearance=[NSAppearance appearanceNamed:NSAppearanceNameDarkAqua];
    // Keep the window clear. Behind-window blur needs its own alpha mask.
    _glass=[[NSView alloc] initWithFrame:self.contentView.bounds];
    _glass.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;
    _glass.wantsLayer=YES;
    _glass.layer.masksToBounds=YES;
    [self.contentView addSubview:_glass];
    _frost=[[NSVisualEffectView alloc] initWithFrame:_glass.bounds];
    _frost.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;
    _frost.material=NSVisualEffectMaterialPopover;
    _frost.blendingMode=NSVisualEffectBlendingModeBehindWindow;
    _frost.state=NSVisualEffectStateActive;
    _frost.hidden=YES;
    [_glass addSubview:_frost];
    NSView *paint=[[NSView alloc] initWithFrame:_glass.bounds];
    paint.autoresizingMask=NSViewWidthSizable|NSViewHeightSizable;
    paint.wantsLayer=YES;
    _fill=[CAGradientLayer layer];
    _fill.startPoint=CGPointMake(0,1);
    _fill.endPoint=CGPointMake(1,0);
    [paint.layer addSublayer:_fill];
    [_glass addSubview:paint];
    _pulse=[[VKPulse alloc] initWithFrame:NSZeroRect];
    [_glass addSubview:_pulse];
    _symbol=[[NSImageView alloc] initWithFrame:NSZeroRect];
    _symbol.imageScaling=NSImageScaleProportionallyUpOrDown;
    [_glass addSubview:_symbol];
    _heading=label(_glass,[NSFont systemFontOfSize:15 weight:NSFontWeightSemibold],1);
    _clock=label(_glass,[NSFont monospacedDigitSystemFontOfSize:14 weight:NSFontWeightMedium],.76);
    _caption=label(_glass,[NSFont systemFontOfSize:14 weight:NSFontWeightRegular],.85);
    _closeButton=[NSButton buttonWithImage:[NSImage imageWithSystemSymbolName:@"xmark" accessibilityDescription:@"关闭"]
                                   target:self action:@selector(dismiss:)];
    _closeButton.bordered=NO;
    _closeButton.wantsLayer=YES;
    _closeButton.layer.cornerRadius=15;
    _closeButton.layer.backgroundColor=[NSColor colorWithWhite:1 alpha:.11].CGColor;
    _closeButton.contentTintColor=NSColor.whiteColor;
    [_glass addSubview:_closeButton];
    _clipboardButton=[NSButton buttonWithTitle:@"复制" target:self action:@selector(copyResult:)];
    _clipboardButton.bordered=NO;
    _clipboardButton.wantsLayer=YES;
    _clipboardButton.layer.cornerRadius=10;
    _clipboardButton.layer.backgroundColor=tint(.14,.345,.84).CGColor;
    _clipboardButton.font=[NSFont systemFontOfSize:14 weight:NSFontWeightSemibold];
    [_glass addSubview:_clipboardButton];
    return self;
}
- (void)dropAction {
    if(_actionToken) vkHUDAction(_actionToken,0);
    _actionToken=0;
}
- (void)clearPanel {
    ++_revision;
    [_pulse stop];
    [self dropAction];
    [self orderOut:nil];
    _phase=nil;
    _caption.stringValue=@"";
    _fullText=nil;
}
- (void)dismiss:(id)sender {
    if(_actionToken) vkHUDAction(_actionToken,1);
    [self clearPanel];
}
- (void)fadeAfter:(double)delay {
    NSUInteger revision=_revision;
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW,delay*NSEC_PER_SEC),dispatch_get_main_queue(),^{
        if(revision!=self.revision) return;
        if(reduced()){[self clearPanel];return;}
        CABasicAnimation *fade=[CABasicAnimation animationWithKeyPath:@"opacity"];
        fade.fromValue=@1;
        fade.toValue=@0;
        fade.duration=.16;
        fade.fillMode=kCAFillModeForwards;
        fade.removedOnCompletion=NO;
        [self.glass.layer addAnimation:fade forKey:@"fade"];
        dispatch_after(dispatch_time(DISPATCH_TIME_NOW,160*NSEC_PER_MSEC),dispatch_get_main_queue(),^{
            if(revision==self.revision) [self clearPanel];
        });
    });
}
- (void)setClipboardTitle:(NSString *)title {
    _clipboardButton.attributedTitle=[[NSAttributedString alloc] initWithString:title attributes:@{
        NSForegroundColorAttributeName:NSColor.whiteColor,NSFontAttributeName:_clipboardButton.font
    }];
}
- (void)copyResult:(id)sender {
    if(!_fullText.length) return;
    [self writeResultTo:NSPasteboard.generalPasteboard];
}
- (void)writeResultTo:(NSPasteboard *)board {
    [board clearContents];
    if(![board setString:_fullText forType:NSPasteboardTypeString]){
        _heading.stringValue=@"复制失败，请重试";
        return;
    }
    [self setClipboardTitle:@"已复制"];
    _clipboardButton.enabled=NO;
    [self fadeAfter:.85];
}
- (void)showPhase:(NSString *)phase title:(NSString *)title clock:(NSString *)clock
          preview:(NSString *)preview result:(NSString *)result level:(double)level action:(uintptr_t)action theme:(int)theme {
    BOOL changed=![_phase isEqual:phase];
    BOOL fresh=!self.visible;
    BOOL recording=[phase isEqual:@"recording"];
    BOOL previewing=[phase isEqual:@"preview"];
    BOOL dismissed=[phase isEqual:@"dismissed"];
    BOOL success=[phase isEqual:@"success"];
    BOOL draft=[phase isEqual:@"draft"];
    BOOL hasResult=draft||[phase isEqual:@"error"];
    BOOL compact=theme==0 && !hasResult;
    BOOL light=theme==2;
    BOOL blue=theme==3;
    BOOL hasCaption=preview.length && !success && !compact;
    BOOL layout=theme!=_theme || changed || hasCaption==_caption.hidden || fresh;
    [self dropAction];
    _actionToken=action;
    ++_revision;
    _theme=theme;
    _phase=phase;
    _fullText=result;
    if(changed) [_pulse stop];
    _pulse.phase=phase;
    _pulse.level=level;
    if(!success && !hasResult && !previewing && !dismissed) [_pulse run];
    _heading.stringValue=title;
    _clock.stringValue=clock;
    _caption.stringValue=preview;
    _caption.lineBreakMode=hasResult?NSLineBreakByTruncatingTail:NSLineBreakByTruncatingHead;
    [_glass.layer removeAnimationForKey:@"fade"];
    if(!layout && !hasResult && !success) return;
    _pulse.hidden=success||hasResult||previewing||dismissed;
    _symbol.hidden=!_pulse.hidden||previewing||dismissed;
    _clock.hidden=!recording;
    _caption.hidden=!hasCaption;
    _closeButton.hidden=success||dismissed||[phase isEqual:@"delivering"];
    _closeButton.toolTip=action && !previewing && !draft?@"取消语音输入 (Esc)":@"关闭";
    [_closeButton setAccessibilityLabel:_closeButton.toolTip];
    _clipboardButton.hidden=!result.length;
    _clipboardButton.enabled=YES;
    [self setClipboardTitle:@"复制文字"];
    CGFloat w=previewing?268:(success||dismissed)?134:hasResult?462:hasCaption?332:recording?280:226;
    CGFloat h=hasCaption?88:compact?48:56;
    NSRect screen=(NSScreen.mainScreen ?: NSScreen.screens.firstObject).visibleFrame;
    NSRect frame=NSMakeRect(round(NSMidX(screen)-w/2),NSMinY(screen)+32,w,h);
    [self setFrame:frame display:NO];
    CGFloat radius=compact?h/2:light?14:blue?13:18;
    NSColor *ink=light?tint(.11,.15,.22):NSColor.whiteColor;
    NSColor *base=light?[NSColor colorWithWhite:1 alpha:.78]:blue?tint(.094,.216,.55):
                  compact?tint(.063,.071,.09):tint(.118,.133,.169);
    NSColor *end=blue?tint(.14,.345,.84):base;
    self.appearance=[NSAppearance appearanceNamed:light?NSAppearanceNameAqua:NSAppearanceNameDarkAqua];
    [CATransaction begin];
    [CATransaction setDisableActions:YES];
    _glass.layer.cornerRadius=radius;
    _fill.frame=NSMakeRect(0,0,w,h);
    _fill.colors=@[(__bridge id)base.CGColor,(__bridge id)end.CGColor];
    if(light) {
        _frost.maskImage=[NSImage imageWithSize:frame.size flipped:NO drawingHandler:^BOOL(NSRect rect){
            [NSColor.blackColor setFill];
            [[NSBezierPath bezierPathWithRoundedRect:rect xRadius:radius yRadius:radius] fill];
            return YES;
        }];
    }
    _frost.hidden=!light;
    _heading.textColor=ink;
    _caption.textColor=[ink colorWithAlphaComponent:.84];
    _clock.textColor=[ink colorWithAlphaComponent:.78];
    _pulse.accent=light?tint(.14,.345,.84):blue?ink:tint(.51,.70,1);
    _closeButton.contentTintColor=ink;
    _closeButton.layer.backgroundColor=[ink colorWithAlphaComponent:.10].CGColor;
    _clipboardButton.layer.backgroundColor=blue?tint(.05,.13,.38).CGColor:tint(.14,.345,.84).CGColor;
    [CATransaction commit];
    CGFloat mid=hasCaption?h-28:h/2;
    CGFloat left=previewing?18:dismissed?44:recording?92:success?55:54;
    _heading.frame=NSMakeRect(left,mid-11,previewing?w-left-48:hasResult?w-left-152:120,22);
    _clock.frame=NSMakeRect(w-110,mid-10,58,20);
    _pulse.frame=NSMakeRect(recording?19:13,mid-16,recording?60:32,32);
    _symbol.frame=NSMakeRect(19,mid-12,24,24);
    if(draft) {
        _symbol.image=[NSImage imageWithSystemSymbolName:@"doc.text" accessibilityDescription:title];
        _symbol.contentTintColor=ink;
    } else if(hasResult||success) {
        _symbol.image=[NSImage imageWithSystemSymbolName:success?@"checkmark.circle.fill":@"exclamationmark.circle.fill" accessibilityDescription:title];
        _symbol.contentTintColor=success?(light?tint(.05,.48,.34):tint(.37,.91,.71)):(light?tint(.72,.34,.01):tint(1,.77,.36));
    }
    _closeButton.frame=NSMakeRect(w-43,mid-15,30,30);
    _clipboardButton.frame=NSMakeRect(w-138,mid-16,84,32);
    _caption.frame=NSMakeRect(20,14,w-40,22);
    [self invalidateShadow];
    self.alphaValue=1;
    if(fresh) [self orderFrontRegardless];
    if(!reduced()){
        CABasicAnimation *enter=[CABasicAnimation animationWithKeyPath:@"opacity"];
        enter.fromValue=fresh?@0:@.55;
        enter.toValue=@1;
        enter.duration=fresh?.20:.14;
        [_glass.layer addAnimation:enter forKey:@"reveal"];
        CABasicAnimation *lift=[CABasicAnimation animationWithKeyPath:@"transform.translation.y"];
        lift.fromValue=fresh?@(-7):@(-3);
        lift.toValue=@0;
        lift.timingFunction=[CAMediaTimingFunction functionWithName:kCAMediaTimingFunctionEaseOut];
        lift.duration=.22;
        [_glass.layer addAnimation:lift forKey:@"lift"];
    }
    if(success||dismissed) [self fadeAfter:.85];
}
@end

static VKCapsule *panel;
void vkHUDShow(const char *kind,const char *title,const char *clock,const char *preview,
               const char *result,double level,uintptr_t action,int theme) {
    // Copy Go-owned strings before returning. Never stall microphone capture on AppKit.
    @autoreleasepool {
        NSString *k=@(kind), *t=@(title), *c=@(clock), *p=@(preview), *r=@(result);
        dispatch_async(dispatch_get_main_queue(), ^{
            if(!panel) panel=[[VKCapsule alloc] init];
            [panel showPhase:k title:t clock:c preview:p result:r level:level action:action theme:theme];
        });
    }
}
void vkHUDHide(void){dispatch_async(dispatch_get_main_queue(), ^{[panel clearPanel];});}
void vkHUDRelease(void){onHUDMain(^{[panel clearPanel];[panel close];panel=nil;});}
int vkHUDVisible(void){__block int v;onHUDMain(^{v=panel.visible;});return v;}
int vkHUDFront(void){@autoreleasepool{return NSWorkspace.sharedWorkspace.frontmostApplication.processIdentifier;}}
void vkHUDPump(void){@autoreleasepool{CFRunLoopRunInMode(kCFRunLoopDefaultMode,.005,YES);}}
