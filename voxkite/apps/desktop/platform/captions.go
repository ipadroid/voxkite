package platform

import "strings"

// Caption style names accepted by OpenCaptions.
const (
	CaptionStyleCapsule = "capsule"
	CaptionStyleInk     = "ink"
	CaptionStyleFrost   = "frost"
	CaptionStyleBlue    = "blue"
)

// Caption option bounds and defaults. Zero values mean "use default".
const (
	MinCaptionFontSize     = 16
	MaxCaptionFontSize     = 36
	DefaultCaptionFontSize = 22

	MinCaptionOpacity     = 40
	MaxCaptionOpacity     = 100
	DefaultCaptionOpacity = 95

	MinCaptionLines     = 1
	MaxCaptionLines     = 3
	DefaultCaptionLines = 2
)

// CaptionOptions describes the native caption panel appearance.
// FontSize is in points (16-36, default 22), Opacity is a percentage
// (40-100, default 95) and Lines is the maximum number of visible
// caption lines (1-3, default 2). Style is one of
// capsule|ink|frost|blue; empty or unknown values fall back to capsule.
type CaptionOptions struct {
	Style    string
	FontSize int
	Opacity  int
	Lines    int
}

// Normalize returns a copy with defaults applied and values clamped
// to the supported ranges. A zero field selects its default.
func (o CaptionOptions) Normalize() CaptionOptions {
	out := o
	switch strings.ToLower(strings.TrimSpace(out.Style)) {
	case CaptionStyleInk:
		out.Style = CaptionStyleInk
	case CaptionStyleFrost:
		out.Style = CaptionStyleFrost
	case CaptionStyleBlue:
		out.Style = CaptionStyleBlue
	default:
		out.Style = CaptionStyleCapsule
	}
	if out.FontSize == 0 {
		out.FontSize = DefaultCaptionFontSize
	}
	out.FontSize = clampCaptionInt(out.FontSize, MinCaptionFontSize, MaxCaptionFontSize)
	if out.Opacity == 0 {
		out.Opacity = DefaultCaptionOpacity
	}
	out.Opacity = clampCaptionInt(out.Opacity, MinCaptionOpacity, MaxCaptionOpacity)
	if out.Lines == 0 {
		out.Lines = DefaultCaptionLines
	}
	out.Lines = clampCaptionInt(out.Lines, MinCaptionLines, MaxCaptionLines)
	return out
}

func clampCaptionInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// normalizedCaptionOptions resolves the variadic OpenCaptions argument:
// no argument (the legacy call shape) and a zero struct both yield the
// defaults; when several values are passed only the first is used.
func normalizedCaptionOptions(options []CaptionOptions) CaptionOptions {
	if len(options) == 0 {
		return CaptionOptions{}.Normalize()
	}
	return options[0].Normalize()
}

func captionStyleIndex(style string) int {
	switch style {
	case CaptionStyleInk:
		return 1
	case CaptionStyleFrost:
		return 2
	case CaptionStyleBlue:
		return 3
	default:
		return 0
	}
}
