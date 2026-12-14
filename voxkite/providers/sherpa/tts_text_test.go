package sherpa

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func textLexicon(t *testing.T) *kokoroLexicon {
	t.Helper()
	d := lexFiles(t, "a 1\nb 2\nc 3\nd 4\n, 5\n. 6\n; 7\n! 8\n? 9\n10\n", "hello a\nworld b\ncan't c\nwell a\nknown b\nwell-known d\nbad missing\n", "你好 a\n你 b\n好 c\n世界 d\n甲乙 a\n甲 b\n乙丙 c\n丁 missing\n")
	l, err := loadKokoroLexicon(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestPhonemeTokens(t *testing.T) {
	l := textLexicon(t)
	for _, tc := range []struct {
		text string
		want []string
	}{
		{" Hello   world. ", []string{"a", " ", "b", "."}},
		{"你好世界，Hello!", []string{"a", "d", ",", "a", "!"}},
		{"甲乙丙", []string{"b", "c"}},
		{"can't well-known", []string{"c", " ", "d"}},
		{"hello-world", []string{"a", "b"}},
		{"你、好；你：好。你？好！…", []string{"b", ",", "c", ";", "b", ",", "c", ".", "b", "?", "c", "!", ".", ".", "."}},
	} {
		t.Run(tc.text, func(t *testing.T) {
			got, err := l.phonemeTokens(context.Background(), tc.text)
			if err != nil || !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("got %v, %v; want %v", got, err, tc.want)
			}
		})
	}
	for _, input := range []string{"hello unknown", "你好丁", "hello🙂", "한", "hello\x00world", string([]byte{0xff}), "  ", "...", "hello--world", "hello-unknown", "bad", "hello/ world"} {
		got, err := l.phonemeTokens(context.Background(), input)
		if got != nil || speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Errorf("invalid input: got %v, %v", got, err)
		}
		if err != nil && strings.Contains(err.Error(), input) && input != "" {
			t.Error("input disclosed")
		}
	}
	delete(l.tokens, ",")
	if got, err := l.phonemeTokens(context.Background(), "你好，世界"); got != nil || speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("missing punctuation: %v %v", got, err)
	}
	delete(l.tokens, " ")
	if got, err := l.phonemeTokens(context.Background(), "hello world"); got != nil || speech.CodeOf(err) != speech.CodeInvalidArgument {
		t.Fatalf("missing space: %v %v", got, err)
	}
}
func TestPhonemeTokensCancellation(t *testing.T) {
	l := textLexicon(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := l.phonemeTokens(ctx, "hello"); got != nil || speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("%v %v", got, err)
	}
	c := &cancelAfterChecks{Context: context.Background()}
	if got, err := l.phonemeTokens(c, strings.Repeat("甲", 100)); got != nil || speech.CodeOf(err) != speech.CodeCanceled {
		t.Fatalf("%v %v", got, err)
	}
}
func TestPhonemeTokensRealCache(t *testing.T) {
	base := os.Getenv("VOXKITE_MODEL_CACHE")
	if base == "" {
		t.Skip("VOXKITE_MODEL_CACHE not set")
	}
	dir := filepath.Join(base, "kokoro-int8-multi-lang-v1_1")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		t.Skip("model cache unavailable")
	}
	l, err := loadKokoroLexicon(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Hello world.", "你好世界。", "Hello，你好！"} {
		got, err := l.phonemeTokens(context.Background(), text)
		if err != nil || len(got) == 0 {
			t.Fatalf("%q: %v %v", text, got, err)
		}
	}
	for _, text := range []string{"voxkite-unrecognised-xyz", "𠀀"} {
		got, err := l.phonemeTokens(context.Background(), text)
		if got != nil || speech.CodeOf(err) != speech.CodeInvalidArgument {
			t.Fatalf("unknown: %v %v", got, err)
		}
	}
}

func TestKokoroTypographyAndVersion(t *testing.T) {
	d := lexFiles(t, "a 1\nb 2\nc 3\nd 4\n5\n", "v a\nthree b\nit's c\nv2 d\n", "你 a\n")
	l, err := loadKokoroLexicon(context.Background(), d)
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{"V3": "a b", "V33": "a b b", "It’s": "c", "V2": "d"} {
		got, err := l.phonemeTokens(context.Background(), text)
		if err != nil || strings.Join(got, "") != want {
			t.Errorf("%s: %v %v", text, got, err)
		}
	}
	for _, bad := range []string{"’", "V’", "V4", "invalid3", "V-3"} {
		if _, err := l.phonemeTokens(context.Background(), bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}
