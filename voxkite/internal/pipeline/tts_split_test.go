package pipeline

import (
	"reflect"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestSplitSynthesisText(t *testing.T) {
	tests := []struct {
		text  string
		limit int
		want  []string
	}{
		{"hello", 5, []string{"hello"}},
		{"one two three", 7, []string{"one two", "three"}},
		{"你好世界", 6, []string{"你好", "世界"}},
		{"a. b\n\nc d", 7, []string{"a. b", "c d"}},
		{"First. Next\r\n\r\nFinal", 11, []string{"First. Next", "Final"}},
		{"Hello.世界", 6, []string{"Hello.", "世界"}},
		{"你好！世界", 9, []string{"你好！", "世界"}},
		{"Really?! Yes", 8, []string{"Really?!", "Yes"}},
		{"Dr. Smith left. Next", 15, []string{"Dr. Smith left.", "Next"}},
		{"U.S. team next", 9, []string{"U.S. team", "next"}},
		{"e.g. one next", 8, []string{"e.g. one", "next"}},
		{"3.14 value next", 10, []string{"3.14 value", "next"}},
		{"https://a.b/c next", 13, []string{"https://a.b/c", "next"}},
	}
	for _, tt := range tests {
		got, err := SplitSynthesisText(tt.text, 100, tt.limit)
		if err != nil || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%q: %q %v", tt.text, got, err)
		}
	}
}

func TestSplitInvalid(t *testing.T) {
	for _, tt := range []struct {
		s            string
		total, chunk int
	}{
		{"", 10, 2},
		{" \n", 10, 2},
		{"\xff", 10, 2},
		{"a\x00b", 10, 3},
		{"abc", 2, 2},
		{"  abc  ", 5, 3},
		{"abc", 0, 2},
		{"abc", 10, 0},
		{"abc", 2, 3},
		{"ok abcdef", 20, 3},
		{"https://例子.测试/path", 100, 11},
		{"Really?! Yes", 100, 7},
	} {
		got, err := SplitSynthesisText(tt.s, tt.total, tt.chunk)
		if got != nil || speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Errorf("input %q: got %q, error %v", tt.s, got, err)
		}
	}
}
