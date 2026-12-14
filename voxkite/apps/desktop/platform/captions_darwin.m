//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <QuartzCore/QuartzCore.h>
#import <string.h>
extern void vkHUDAction(uintptr_t, int);

// Mirrors hud_darwin.m: small work is marshalled as a synchronous block on
// the main queue (inline when already on the main thread).
static void onCaptionsMain(dispatch_block_t work) {
    if (NSThread.isMainThread) work();
    else dispatch_sync(dispatch_get_main_queue(), work);
}

static NSColor *vkCaptionColor(CGFloat r, CGFloat g, CGFloat b, CGFloat a) {
    return [NSColor colorWithSRGBRed:r green:g blue:b alpha:a];
}
static CGFloat vkClamp(CGFloat v, CGFloat lo, CGFloat hi) {
    return v < lo ? lo : (v > hi ? hi : v);
}

// VKCaptionPanel is a non-activating, draggable-by-background caption panel.
// Four themes (capsule/ink/frost/blue) follow hud_darwin.m colours and
// radii; the frost theme reuses the HUD behind-window blur + rounded mask.
// The caption field really wraps up to maxLines lines: its height is
// maxLines * lineHeight, and over-long text is sliced (via a real layout
// pass) to its last maxLines lines so the latest words always stay visible.
@interface VKCaptionPanel : NSPanel
@property uintptr_t token;
@property int style;
@property CGFloat captionFontSize;
@property int opacityPercent;
@property int maxLines;
@property(strong) NSView *glass;
@property(strong) NSVisualEffectView *frost;
@property(strong) CAGradientLayer *fill;
@property(strong) NSTextField *captionField,*sourceLabel;
@property(strong) NSButton *stopButton;
@property(nonatomic,copy) NSString *previousText,*currentText;
@property(strong) NSColor *inkColor;
@end

@implementation VKCaptionPanel
- (BOOL)canBecomeKeyWindow {return NO;}
- (BOOL)canBecomeMainWindow {return NO;}

- (instancetype)initWithStyle:(int)style fontSize:(CGFloat)fontSize opacity:(int)opacity lines:(int)lines {
    _style = style < 0 || style > 3 ? 0 : style;
    _captionFontSize = fontSize <= 0 ? 22 : vkClamp(fontSize,16,36);
    _opacityPercent = opacity == 0 ? 95 : (int)vkClamp(opacity,40,100);
    _maxLines = lines == 0 ? 2 : (int)vkClamp(lines,1,3);
    _previousText = @"";
    _currentText = @"";

    CGFloat lineHeight = ceil(_captionFontSize * 1.4);
    CGFloat captionHeight = lineHeight * _maxLines;
    CGFloat headerHeight = 32;
    CGFloat bottomPad = 12;
    CGFloat totalHeight = bottomPad + captionHeight + headerHeight;
    NSRect screen=(NSScreen.mainScreen ?: NSScreen.screens.firstObject).visibleFrame;
    CGFloat w=MIN(760,MAX(300,NSWidth(screen)-40));
    self=[super initWithContentRect:NSMakeRect(round(NSMidX(screen)-w/2),NSMinY(screen)+42,w,totalHeight)
          styleMask:NSWindowStyleMaskBorderless|NSWindowStyleMaskNonactivatingPanel
          backing:NSBackingStoreBuffered defer:NO];
    if(!self) return nil;
    self.releasedWhenClosed=NO;
    self.floatingPanel=YES;
    self.opaque=NO;
    self.backgroundColor=NSColor.clearColor;
    self.hasShadow=YES;
    self.level=NSFloatingWindowLevel;
    self.hidesOnDeactivate=NO;
    self.movableByWindowBackground=YES;
    self.collectionBehavior=NSWindowCollectionBehaviorCanJoinAllSpaces|NSWindowCollectionBehaviorFullScreenAuxiliary;
    BOOL light=_style==2;
    self.appearance=[NSAppearance appearanceNamed:light?NSAppearanceNameAqua:NSAppearanceNameDarkAqua];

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

    _sourceLabel=[NSTextField labelWithString:@""];
    _sourceLabel.frame=NSMakeRect(18,totalHeight-26,180,19);
    _sourceLabel.font=[NSFont systemFontOfSize:12 weight:NSFontWeightSemibold];
    _sourceLabel.stringValue=@"●  麦克风字幕";
    [_glass addSubview:_sourceLabel];

    _captionField=[[NSTextField alloc] initWithFrame:NSMakeRect(20,bottomPad,w-40,captionHeight)];
    _captionField.editable=NO;
    _captionField.selectable=NO;
    _captionField.drawsBackground=NO;
    _captionField.bordered=NO;
    _captionField.usesSingleLineMode=NO;
    _captionField.cell.wraps=YES;
    _captionField.maximumNumberOfLines=_maxLines;
    _captionField.lineBreakMode=NSLineBreakByWordWrapping;
    _captionField.alignment=NSTextAlignmentCenter;
    _captionField.font=[NSFont systemFontOfSize:_captionFontSize weight:NSFontWeightSemibold];
    [_glass addSubview:_captionField];

    _stopButton=[NSButton buttonWithTitle:@"■  停止" target:self action:@selector(finish:)];
    _stopButton.bordered=NO;
    _stopButton.wantsLayer=YES;
    _stopButton.layer.cornerRadius=14;
    _stopButton.font=[NSFont systemFontOfSize:13 weight:NSFontWeightSemibold];
    _stopButton.frame=NSMakeRect(w-90,totalHeight-32,76,28);
    _stopButton.toolTip=@"停止录音，保留完整字幕";
    [_stopButton setAccessibilityLabel:_stopButton.toolTip];
    [_glass addSubview:_stopButton];

    [self applyTheme];
    [self refreshCaption];
    return self;
}

- (void)applyTheme {
    CGFloat a=_opacityPercent/100.0;
    BOOL light=_style==2;
    BOOL blue=_style==3;
    NSColor *base,*end,*accent;
    CGFloat radius;
    switch(_style){
        case 1: // ink
            base=vkCaptionColor(.118,.133,.169,a);
            end=vkCaptionColor(.055,.07,.105,a);
            accent=vkCaptionColor(.51,.70,1,1);
            radius=18;
            break;
        case 2: // frost (light, behind-window blur under a translucent fill)
            base=vkCaptionColor(1,1,1,.82*a);
            end=vkCaptionColor(.93,.96,.99,.68*a);
            accent=vkCaptionColor(.14,.345,.84,1);
            radius=14;
            break;
        case 3: // blue
            base=vkCaptionColor(.094,.216,.55,a);
            end=vkCaptionColor(.14,.345,.84,a);
            accent=vkCaptionColor(1,1,1,.92);
            radius=18;
            break;
        default: // capsule
            base=vkCaptionColor(.063,.071,.09,a);
            end=vkCaptionColor(.10,.115,.15,a);
            accent=vkCaptionColor(.56,.76,1,1);
            radius=MIN(26,self.frame.size.height/2);
            break;
    }
    _inkColor=light?vkCaptionColor(.11,.15,.22,1):NSColor.whiteColor;
    [CATransaction begin];
    [CATransaction setDisableActions:YES];
    _glass.layer.cornerRadius=radius;
    _glass.layer.borderWidth=.5;
    _glass.layer.borderColor=[_inkColor colorWithAlphaComponent:light?.14:.16].CGColor;
    _fill.frame=_glass.bounds;
    _fill.colors=@[(__bridge id)base.CGColor,(__bridge id)end.CGColor];
    if(light){
        CGFloat w=self.frame.size.width,h=self.frame.size.height;
        _frost.maskImage=[NSImage imageWithSize:NSMakeSize(w,h) flipped:NO drawingHandler:^BOOL(NSRect rect){
            [NSColor.blackColor setFill];
            [[NSBezierPath bezierPathWithRoundedRect:rect xRadius:radius yRadius:radius] fill];
            return YES;
        }];
    }
    _frost.hidden=!light;
    _sourceLabel.textColor=accent;
    _captionField.textColor=_inkColor;
    _stopButton.appearance=[NSAppearance appearanceNamed:light?NSAppearanceNameAqua:NSAppearanceNameDarkAqua];
    _stopButton.layer.backgroundColor=[_inkColor colorWithAlphaComponent:light?.10:.14].CGColor;
    [CATransaction commit];
    (void)blue;
}

// Slice attributed text to its last maxLines laid-out lines at the given
// width, so a long caption follows its newest end instead of truncating
// the tail. Falls back to the original text on any layout failure.
- (NSAttributedString *)tailAttributed:(NSAttributedString *)text width:(CGFloat)width maxLines:(NSInteger)maxLines {
    if(maxLines<=0 || text.length==0 || width<=0) return text;
    @try {
        NSTextStorage *storage=[[NSTextStorage alloc] initWithAttributedString:text];
        NSLayoutManager *lm=[[NSLayoutManager alloc] init];
        NSTextContainer *tc=[[NSTextContainer alloc] initWithContainerSize:NSMakeSize(width,CGFLOAT_MAX)];
        tc.lineFragmentPadding=0;
        [storage addLayoutManager:lm];
        [lm addTextContainer:tc];
        [lm ensureLayoutForTextContainer:tc];
        NSMutableArray<NSNumber *> *starts=[NSMutableArray array];
        [lm enumerateLineFragmentsForGlyphRange:NSMakeRange(0,[lm numberOfGlyphs]) usingBlock:^(CGRect rect,CGRect usedRect,NSTextContainer *container,NSRange glyphRange,BOOL *stop){
            if(glyphRange.length) [starts addObject:@(glyphRange.location)];
        }];
        if((NSInteger)starts.count<=maxLines) return text;
        NSUInteger firstGlyph=[starts[(NSUInteger)(starts.count-maxLines)] unsignedIntegerValue];
        NSUInteger ch=[lm characterIndexForGlyphAtIndex:firstGlyph];
        if(ch==0 || ch>=(NSUInteger)text.length) return text;
        return [text attributedSubstringFromRange:NSMakeRange(ch,text.length-ch)];
    } @catch (NSException *e) {
        return text;
    }
}

- (void)refreshCaption {
    NSMutableParagraphStyle *para=[[NSMutableParagraphStyle alloc] init];
    para.alignment=NSTextAlignmentCenter;
    para.lineBreakMode=NSLineBreakByWordWrapping;
    para.lineSpacing=_captionFontSize*0.06;
    NSColor *ink=_inkColor?:NSColor.whiteColor;
    NSDictionary *currentAttrs=@{
        NSFontAttributeName:[NSFont systemFontOfSize:_captionFontSize weight:NSFontWeightSemibold],
        NSForegroundColorAttributeName:ink,
        NSParagraphStyleAttributeName:para
    };
    NSDictionary *previousAttrs=@{
        NSFontAttributeName:[NSFont systemFontOfSize:MAX(12,_captionFontSize-5) weight:NSFontWeightMedium],
        NSForegroundColorAttributeName:[ink colorWithAlphaComponent:.72],
        NSParagraphStyleAttributeName:para
    };
    NSMutableAttributedString *combined=[[NSMutableAttributedString alloc] init];
    if(_previousText.length){
        [combined appendAttributedString:[[NSAttributedString alloc] initWithString:_previousText attributes:previousAttrs]];
    }
    if(_currentText.length){
        if(_previousText.length==0 || [[NSCharacterSet whitespaceAndNewlineCharacterSet] characterIsMember:[_previousText characterAtIndex:_previousText.length-1]]==NO){
            if(_previousText.length) [combined appendAttributedString:[[NSAttributedString alloc] initWithString:@" " attributes:currentAttrs]];
        }
        [combined appendAttributedString:[[NSAttributedString alloc] initWithString:_currentText attributes:currentAttrs]];
    }
    if(combined.length==0){
        [combined appendAttributedString:[[NSAttributedString alloc] initWithString:@"正在听…" attributes:currentAttrs]];
    }
    _captionField.attributedStringValue=[self tailAttributed:[combined copy] width:_captionField.frame.size.width maxLines:_maxLines];
}

- (void)applyFinalText:(NSString *)value {
    _previousText=value?:@"";
    _currentText=@"";
    [self refreshCaption];
}
- (void)applyCurrentText:(NSString *)value {
    _currentText=value?:@"";
    [self refreshCaption];
}

- (void)finish:(NSButton *)button {
    if(!button.enabled) return;
    button.enabled=NO;
    button.title=@"收尾中…";
    vkHUDAction(_token,1);
}
@end

static VKCaptionPanel *captions;
void vkCaptionsOpen(uintptr_t token,int style,int fontSize,int opacity,int lines){
    dispatch_async(dispatch_get_main_queue(), ^{
        [captions orderOut:nil];
        captions=[[VKCaptionPanel alloc] initWithStyle:style fontSize:fontSize opacity:opacity lines:lines];
        captions.token=token;
        [captions orderFrontRegardless];
    });
}
void vkCaptionsText(uintptr_t token,const char *text,int final){
    @autoreleasepool {
        NSString *value=@(text);
        dispatch_async(dispatch_get_main_queue(), ^{
            if(captions.token!=token) return;
            if(final) [captions applyFinalText:value];
            else [captions applyCurrentText:value];
        });
    }
}
void vkCaptionsClose(uintptr_t token){
    dispatch_async(dispatch_get_main_queue(), ^{
        if(captions.token==token){
            [captions close];
            captions=nil;
        }
        vkHUDAction(token,0);
    });
}

// --- Test-only introspection (mirrors the vkHUDVisible/vkHUDFront probes). ---
int vkCaptionsVisible(void){__block int v;onCaptionsMain(^{v=captions.visible;});return v;}
int vkCaptionsStyle(void){__block int v;onCaptionsMain(^{v=captions.style;});return v;}
int vkCaptionsFontSize(void){__block int v;onCaptionsMain(^{v=(int)lround(captions.captionFontSize);});return v;}
int vkCaptionsOpacity(void){__block int v;onCaptionsMain(^{v=captions.opacityPercent;});return v;}
int vkCaptionsLines(void){__block int v;onCaptionsMain(^{v=captions.maxLines;});return v;}
double vkCaptionsHeight(void){__block double v;onCaptionsMain(^{v=captions.frame.size.height;});return v;}
double vkCaptionsWidth(void){__block double v;onCaptionsMain(^{v=captions.frame.size.width;});return v;}
int vkCaptionsFieldMaxLines(void){__block int v;onCaptionsMain(^{v=(int)captions.captionField.maximumNumberOfLines;});return v;}
double vkCaptionsFieldHeight(void){__block double v;onCaptionsMain(^{v=captions.captionField.frame.size.height;});return v;}
void vkCaptionsFieldText(char *buf,int len){
    if(!buf||len<=0) return;
    buf[0]=0;
    onCaptionsMain(^{
        NSString *s=captions?captions.captionField.attributedStringValue.string:@"";
        snprintf(buf,(size_t)len,"%s",s.UTF8String?:"");
    });
}
void vkCaptionsClickStop(void){
    onCaptionsMain(^{
        if(captions.stopButton.enabled) [captions.stopButton performClick:nil];
    });
}
