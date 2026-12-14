package platform

import "testing"

func TestCaptionOptionsDefaultsWhenNoOptionPassed(t *testing.T) {
	got := normalizedCaptionOptions(nil)
	want := CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 2}
	if got != want {
		t.Fatalf("no options: got %+v want %+v", got, want)
	}
}

func TestCaptionOptionsZeroStructDefaults(t *testing.T) {
	got := normalizedCaptionOptions([]CaptionOptions{{}})
	want := CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 2}
	if got != want {
		t.Fatalf("zero struct: got %+v want %+v", got, want)
	}
}

func TestCaptionOptionsPartialOnlyFontSize(t *testing.T) {
	got := CaptionOptions{FontSize: 30}.Normalize()
	want := CaptionOptions{Style: "capsule", FontSize: 30, Opacity: 95, Lines: 2}
	if got != want {
		t.Fatalf("partial: got %+v want %+v", got, want)
	}
}

func TestCaptionOptionsClampsAndStyles(t *testing.T) {
	cases := []struct {
		name string
		in   CaptionOptions
		want CaptionOptions
	}{
		{"font below", CaptionOptions{FontSize: 15}, CaptionOptions{Style: "capsule", FontSize: 16, Opacity: 95, Lines: 2}},
		{"font above", CaptionOptions{FontSize: 37}, CaptionOptions{Style: "capsule", FontSize: 36, Opacity: 95, Lines: 2}},
		{"font min", CaptionOptions{FontSize: 16}, CaptionOptions{Style: "capsule", FontSize: 16, Opacity: 95, Lines: 2}},
		{"font max", CaptionOptions{FontSize: 36}, CaptionOptions{Style: "capsule", FontSize: 36, Opacity: 95, Lines: 2}},
		{"font negative", CaptionOptions{FontSize: -5}, CaptionOptions{Style: "capsule", FontSize: 16, Opacity: 95, Lines: 2}},
		{"opacity below", CaptionOptions{Opacity: 39}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 40, Lines: 2}},
		{"opacity above", CaptionOptions{Opacity: 101}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 100, Lines: 2}},
		{"opacity min", CaptionOptions{Opacity: 40}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 40, Lines: 2}},
		{"opacity max", CaptionOptions{Opacity: 100}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 100, Lines: 2}},
		{"lines below", CaptionOptions{Lines: -1}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 1}},
		{"lines above", CaptionOptions{Lines: 4}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 3}},
		{"lines one", CaptionOptions{Lines: 1}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 1}},
		{"lines three", CaptionOptions{Lines: 3}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 3}},
		{"style ink", CaptionOptions{Style: "ink"}, CaptionOptions{Style: "ink", FontSize: 22, Opacity: 95, Lines: 2}},
		{"style frost caps", CaptionOptions{Style: "FROST"}, CaptionOptions{Style: "frost", FontSize: 22, Opacity: 95, Lines: 2}},
		{"style blue spaces", CaptionOptions{Style: " blue "}, CaptionOptions{Style: "blue", FontSize: 22, Opacity: 95, Lines: 2}},
		{"style unknown fallback", CaptionOptions{Style: "neon"}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 2}},
		{"style empty fallback", CaptionOptions{Style: ""}, CaptionOptions{Style: "capsule", FontSize: 22, Opacity: 95, Lines: 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.in.Normalize(); got != tc.want {
				t.Fatalf("got %+v want %+v", got, tc.want)
			}
		})
	}
}

func TestCaptionOptionsUsesFirstWhenSeveralPassed(t *testing.T) {
	got := normalizedCaptionOptions([]CaptionOptions{
		{Style: "blue", FontSize: 28, Opacity: 80, Lines: 3},
		{Style: "ink", FontSize: 16, Opacity: 40, Lines: 1},
	})
	want := CaptionOptions{Style: "blue", FontSize: 28, Opacity: 80, Lines: 3}
	if got != want {
		t.Fatalf("got %+v want %+v", got, want)
	}
}
