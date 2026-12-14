package transcript

import (
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func seg(text string) speech.Segment {
	return speech.Segment{SegmentID: 1, Text: text}
}

func TestIsCJK(t *testing.T) {
	cases := []struct {
		r    rune
		want bool
	}{
		{'中', true},
		{'あ', true},
		{'ア', true},
		{'한', true},
		{'。', true}, // U+3002 CJK punctuation
		{'、', true}, // U+3001
		{'　', true}, // U+3000 ideographic space
		{'，', true}, // U+FF0C fullwidth comma
		{'Ａ', true}, // U+FF21 fullwidth A
		{'a', false},
		{'Z', false},
		{'0', false},
		{' ', false},
		{'.', false},
		{'/', false},
		{'é', false},
		{'\U0001F600', false},
		{'ぁ', true}, // small hiragana
		{'ァ', true}, // small katakana
		{'가', true}, // hangul syllable
		{'･', true}, // halfwidth katakana
		{'一', true}, // han start
		{'鿿', true}, // han end
	}
	for _, c := range cases {
		if got := IsCJK(c.r); got != c.want {
			t.Errorf("IsCJK(%q) = %v, want %v", c.r, got, c.want)
		}
	}
}

func TestAssemble(t *testing.T) {
	cases := []struct {
		name string
		in   []speech.Segment
		want string
	}{
		{"nil", nil, ""},
		{"empty slice", []speech.Segment{}, ""},
		{"single", []speech.Segment{seg("你好")}, "你好"},
		{"pure chinese", []speech.Segment{seg("今天"), seg("天气"), seg("很好")}, "今天天气很好"},
		{"pure english", []speech.Segment{seg("Hello"), seg("world")}, "Hello world"},
		{"english words", []speech.Segment{seg("the"), seg("quick"), seg("brown"), seg("fox")}, "the quick brown fox"},
		{"chinese then english", []speech.Segment{seg("打开"), seg("Redis")}, "打开Redis"},
		{"english then chinese", []speech.Segment{seg("Hello"), seg("你好")}, "Hello你好"},
		{"english sentence end then chinese", []speech.Segment{seg("Hello."), seg("你好")}, "Hello.你好"},
		{"ascii sentence end then ascii word", []speech.Segment{seg("Done."), seg("Next")}, "Done. Next"},
		{"port with ascii", []speech.Segment{seg("port"), seg("8080")}, "port 8080"},
		{"port with chinese", []speech.Segment{seg("端口"), seg("8080")}, "端口8080"},
		{"number only", []speech.Segment{seg("42")}, "42"},
		{"code path slash", []speech.Segment{seg("/usr/local"), seg("/bin")}, "/usr/local /bin"},
		{"prev ends with slash", []speech.Segment{seg("path/"), seg("file")}, "path/file"},
		{"code path dot", []speech.Segment{seg("main.go"), seg("build")}, "main.go build"},
		{"next starts with dot", []speech.Segment{seg("hello"), seg(".net")}, "hello.net"},
		{"next starts with comma", []speech.Segment{seg("hello"), seg(", world")}, "hello, world"},
		{"prev ends with dash", []speech.Segment{seg("well-"), seg("known")}, "well-known"},
		{"empty segments skipped", []speech.Segment{seg(""), seg("hello")}, "hello"},
		{"whitespace segments skipped", []speech.Segment{seg("   "), seg("\t\n"), seg("hello")}, "hello"},
		{"all empty", []speech.Segment{seg(""), seg("  ")}, ""},
		{"empty between keeps adjacency", []speech.Segment{seg("a"), seg(""), seg("b")}, "a b"},
		{"prev trailing space", []speech.Segment{seg("hello "), seg("world")}, "hello world"},
		{"next leading space", []speech.Segment{seg("hello"), seg(" world")}, "hello world"},
		{"mixed sentence", []speech.Segment{seg("好的"), seg("Redis"), seg("已经"), seg("启动")}, "好的Redis已经启动"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Assemble(c.in)
			if got != c.want {
				t.Fatalf("Assemble = %q, want %q", got, c.want)
			}
			// Reproducible.
			if again := Assemble(c.in); again != got {
				t.Fatalf("Assemble not reproducible: %q vs %q", again, got)
			}
		})
	}
}

func TestAssembleDoesNotMutateInput(t *testing.T) {
	in := []speech.Segment{
		{SegmentID: 1, Text: "打开"},
		{SegmentID: 2, Text: "Redis"},
	}
	before := make([]speech.Segment, len(in))
	copy(before, in)
	_ = Assemble(in)
	if len(in) != len(before) {
		t.Fatalf("segment count changed: %d -> %d", len(before), len(in))
	}
	for i := range in {
		if in[i] != before[i] {
			t.Fatalf("segment %d mutated: %+v -> %+v", i, before[i], in[i])
		}
	}
}
