package transcript

import (
	"errors"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func mustNormalizer(t *testing.T, opts NormalizeOptions) *Normalizer {
	t.Helper()
	n, err := NewNormalizer(opts)
	if err != nil {
		t.Fatalf("NewNormalizer: %v", err)
	}
	return n
}

func TestNewNormalizerRejectsInvalidFillers(t *testing.T) {
	cases := []struct {
		name string
		opts NormalizeOptions
	}{
		{"empty filler", NormalizeOptions{RemoveFillers: true, Fillers: []string{""}}},
		{"filler too long", NormalizeOptions{RemoveFillers: true, Fillers: []string{strings.Repeat("a", MaxTermLength+1)}}},
		{"filler too long in runes", NormalizeOptions{RemoveFillers: true, Fillers: []string{strings.Repeat("中", MaxTermLength+1)}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n, err := NewNormalizer(c.opts)
			if err == nil {
				t.Fatalf("expected an error, got %v", n)
			}
			var se *speech.Error
			if !errors.As(err, &se) || se.Code != speech.CodeInvalidArgument {
				t.Fatalf("expected *speech.Error with code %q, got %v", speech.CodeInvalidArgument, err)
			}
		})
	}
}

func TestNormalizeWhitespace(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{CollapseWhitespace: true})
	cases := []struct {
		in   string
		want string
	}{
		{"  hello \t\n world  ", "hello world"},
		{"hello", "hello"},
		{"\t\n  ", ""},
		{"a    b", "a b"},
		{"你好　世界", "你好 世界"},
		{"a\r\nb", "a b"},
		{"  多个   空格  ", "多个 空格"},
	}
	for _, c := range cases {
		got, changes := n.Normalize(c.in)
		if got != c.want {
			t.Errorf("Normalize(%q) = %q, want %q", c.in, got, c.want)
		}
		for _, ch := range changes {
			if !strings.HasPrefix(ch.Rule, "space:") {
				t.Errorf("unexpected rule %q", ch.Rule)
			}
		}
	}
}

func TestNormalizeWhitespaceDisabled(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{})
	got, changes := n.Normalize("  a   b  ")
	if got != "  a   b  " {
		t.Errorf("Normalize = %q, want the input unchanged", got)
	}
	if len(changes) != 0 {
		t.Errorf("changes = %+v, want none", changes)
	}
}

func TestNormalizeKeepsNumbersNegationsCodeAndURLs(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{CollapseWhitespace: true})
	in := "not 123 don't /usr/local/bin main.go https://example.com/a?b=1#c 8080"
	got, _ := n.Normalize(in)
	if got != in {
		t.Errorf("Normalize = %q, want %q", got, in)
	}
}

func TestNormalizeFillersDisabledByDefault(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{})
	in := "嗯，这个 um 很好"
	got, changes := n.Normalize(in)
	if got != in {
		t.Errorf("Normalize = %q, want %q", got, in)
	}
	if len(changes) != 0 {
		t.Errorf("changes = %+v, want none", changes)
	}
}

func TestNormalizeFillerRemoval(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{RemoveFillers: true})
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"chinese filler glued to a word is kept", "嗯你好", "嗯你好"},
		{"chinese filler inside a word is kept", "好啊", "好啊"},
		{"chinese filler inside a word is kept 2", "嗯嗯", "嗯嗯"},
		{"chinese filler before punctuation", "嗯，你好", "，你好"},
		{"chinese filler after punctuation", "你好，呃", "你好，"},
		{"english filler is not part of a word", "umbrella", "umbrella"},
		{"english filler is not part of a word 2", "summer", "summer"},
		{"english filler inside a word", "umhello", "umhello"},
		{"english filler at the end of a word", "heumm", "heumm"},
		{"english filler alone", "um", ""},
		{"english filler before punctuation", "um, hello", ", hello"},
		{"english filler after punctuation", "hello, um", "hello, "},
		{"english filler is case insensitive", "UM hello", " hello"},
		{"filler only", "呃", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, _ := n.Normalize(c.in)
			if got != c.want {
				t.Fatalf("Normalize(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestNormalizeCustomFillers(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{RemoveFillers: true, Fillers: []string{"那个"}})
	got, changes := n.Normalize("那个，东西")
	if got != "，东西" {
		t.Errorf("Normalize = %q, want %q", got, "，东西")
	}
	if len(changes) != 1 || changes[0].Rule != "filler:那个" {
		t.Fatalf("changes = %+v", changes)
	}
	if changes[0].Before != "那个" || changes[0].After != "" {
		t.Errorf("change = %+v", changes[0])
	}
	// The built-in list is replaced, not extended.
	if got, _ := n.Normalize("嗯你好"); got != "嗯你好" {
		t.Errorf("Normalize = %q, want %q (built-in list replaced)", got, "嗯你好")
	}
}

func TestNormalizeVocabularyStep(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{{Source: "瑞迪斯", Target: "Redis"}})
	if err != nil {
		t.Fatalf("NewVocabularyChecked: %v", err)
	}
	n := mustNormalizer(t, NormalizeOptions{Vocabulary: v, Scope: GlobalScope})
	got, changes := n.Normalize("帮我用瑞迪斯")
	if got != "帮我用Redis" {
		t.Fatalf("Normalize = %q, want %q", got, "帮我用Redis")
	}
	if len(changes) != 1 {
		t.Fatalf("changes = %+v, want one", changes)
	}
	ch := changes[0]
	if ch.Rule != "vocab:瑞迪斯" {
		t.Errorf("rule = %q", ch.Rule)
	}
	if ch.Start != len("帮我用") || ch.End != len("帮我用瑞迪斯") {
		t.Errorf("offsets = [%d,%d)", ch.Start, ch.End)
	}
	if ch.Before != "瑞迪斯" || ch.After != "Redis" {
		t.Errorf("change = %+v", ch)
	}
}

func TestNormalizeRulesDoNotCascade(t *testing.T) {
	v, _, err := NewVocabularyChecked([]Term{{Source: "a", Target: "b c"}})
	if err != nil {
		t.Fatalf("NewVocabularyChecked: %v", err)
	}
	n := mustNormalizer(t, NormalizeOptions{Vocabulary: v, CollapseWhitespace: true})
	got, _ := n.Normalize("a")
	if got != "b c" {
		t.Errorf("Normalize = %q, want %q (the new space must not be collapsed)", got, "b c")
	}
}

func TestNormalizeFillerStepDoesNotCollapseWhitespace(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{RemoveFillers: true, CollapseWhitespace: true})
	got, _ := n.Normalize("hello um world")
	if got != "hello  world" {
		t.Errorf("Normalize = %q, want %q", got, "hello  world")
	}
}

func TestNormalizeInvalidUTF8(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{CollapseWhitespace: true})
	bad := string([]byte{0xff, 0xfe, 'a'})
	out, changes, err := n.NormalizeChecked(bad)
	if err == nil {
		t.Fatalf("expected an error, got %q", out)
	}
	var se *speech.Error
	if !errors.As(err, &se) || se.Code != speech.CodeInvalidArgument {
		t.Fatalf("expected *speech.Error with code %q, got %v", speech.CodeInvalidArgument, err)
	}
	if out != "" || len(changes) != 0 {
		t.Errorf("out = %q changes = %+v, want empty results", out, changes)
	}
	// The mandated signature must not panic.
	if got, gotChanges := n.Normalize(bad); got != "" || len(gotChanges) != 0 {
		t.Errorf("Normalize = (%q, %+v)", got, gotChanges)
	}
}

func TestNormalizeEmptyInput(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{CollapseWhitespace: true, RemoveFillers: true})
	out, changes, err := n.NormalizeChecked("")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if out != "" {
		t.Errorf("out = %q, want empty", out)
	}
	if len(changes) != 0 {
		t.Errorf("changes = %+v, want none", changes)
	}
}

func TestNormalizeChangeAudit(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{CollapseWhitespace: true})
	_, changes := n.Normalize("  a  b  ")
	if len(changes) != 3 {
		t.Fatalf("changes = %+v, want 3 (trim, collapse, trim)", changes)
	}
	if changes[0].Rule != "space:trim" || changes[0].Before != "  " || changes[0].After != "" {
		t.Errorf("changes[0] = %+v", changes[0])
	}
	if changes[1].Rule != "space:collapse" || changes[1].Before != "  " || changes[1].After != " " {
		t.Errorf("changes[1] = %+v", changes[1])
	}
	if changes[2].Rule != "space:trim" || changes[2].Before != "  " || changes[2].After != "" {
		t.Errorf("changes[2] = %+v", changes[2])
	}
	if changes[1].Start != 3 || changes[1].End != 5 {
		t.Errorf("collapse offsets = [%d,%d), want [3,5)", changes[1].Start, changes[1].End)
	}
}

func TestNormalizeIsDeterministic(t *testing.T) {
	n := mustNormalizer(t, NormalizeOptions{CollapseWhitespace: true, RemoveFillers: true})
	in := "  嗯 hello   world  "
	first, firstChanges := n.Normalize(in)
	for i := 0; i < 5; i++ {
		got, changes := n.Normalize(in)
		if got != first {
			t.Fatalf("Normalize is not deterministic: %q vs %q", got, first)
		}
		if len(changes) != len(firstChanges) {
			t.Fatalf("change count is not deterministic")
		}
	}
}
