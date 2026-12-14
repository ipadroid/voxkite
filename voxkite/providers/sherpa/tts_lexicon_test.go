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

func lexFiles(t *testing.T, tokens, en, zh string) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range map[string]string{"tokens.txt": tokens, "lexicon-us-en.txt": en, "lexicon-zh.txt": zh} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}
func TestKokoroLexicon(t *testing.T) {
	dir := lexFiles(t, "a 1\nb 2\nd 3\nˈ 4\nao3 5\n42\n, 6\nneg -1\noverflow 2147483648\n", "# comment\r\nHELLO a b\r\nphrase key || dˈ ao3\r\nbad a missing\nnegative a neg\noverflowing a overflow\nshared a\n", "你好 b\nshared b\n")
	l, err := loadKokoroLexicon(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string][]string{"hello": {"a", "b"}, "HELLO": {"a", "b"}, "phrase key": {"d", "ˈ", "ao3"}, "你好": {"b"}, "SHARED": {"b"}} {
		got, ok := l.lookup(key)
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v %v", key, got, ok)
		}
	}
	for _, key := range []string{"bad", "missing", "negative", "overflowing"} {
		if v, ok := l.lookup(key); ok || v != nil {
			t.Errorf("unexpected %q: %v", key, v)
		}
	}
	if !l.hasToken(" ") || !l.hasToken(",") || l.hasToken("missing") {
		t.Fatal("token lookup")
	}
	v, _ := l.lookup("hello")
	v[0] = "changed"
	v, _ = l.lookup("hello")
	if v[0] != "a" {
		t.Fatal("slice aliases table")
	}
}
func TestKokoroLexiconErrors(t *testing.T) {
	valid := func() string { return lexFiles(t, "a 1\n", "a a\n", "你 a\n") }
	cases := []struct {
		name string
		dir  func() string
		ctx  func() context.Context
	}{
		{"missing", func() string { return t.TempDir() }, context.Background},
		{"directory", func() string {
			d := valid()
			if err := os.Remove(filepath.Join(d, "tokens.txt")); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(d, "tokens.txt"), 0700); err != nil {
				t.Fatal(err)
			}
			return d
		}, context.Background},
		{"empty lexicon", func() string {
			d := valid()
			if err := os.WriteFile(filepath.Join(d, "lexicon-zh.txt"), []byte("# none\n"), 0600); err != nil {
				t.Fatal(err)
			}
			return d
		}, context.Background},
		{"line limit", func() string {
			d := valid()
			if err := os.WriteFile(filepath.Join(d, "lexicon-zh.txt"), []byte(strings.Repeat("x", lexiconLineLimit+1)), 0600); err != nil {
				t.Fatal(err)
			}
			return d
		}, context.Background},
		{"file limit", func() string {
			d := valid()
			if err := os.Truncate(filepath.Join(d, "tokens.txt"), lexiconFileLimit+1); err != nil {
				t.Fatal(err)
			}
			return d
		}, context.Background},
		{"canceled", valid, func() context.Context { ctx, cancel := context.WithCancel(context.Background()); cancel(); return ctx }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := tc.dir()
			_, err := loadKokoroLexicon(tc.ctx(), d)
			if err == nil {
				t.Fatal("expected error")
			}
			if strings.Contains(err.Error(), d) {
				t.Fatal("path disclosed")
			}
			if _, ok := err.(*speech.Error); !ok {
				t.Fatalf("untyped: %T", err)
			}
		})
	}
}
func TestKokoroLexiconRealCache(t *testing.T) {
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
	for _, key := range []string{"hello", "world", "你", "好", "你好"} {
		if _, ok := l.lookup(key); !ok {
			t.Errorf("missing %q", key)
		}
	}
	for _, token := range []string{",", ".", "!", "?", " "} {
		if !l.hasToken(token) {
			t.Errorf("missing punctuation/token %q", token)
		}
	}
	if v, ok := l.lookup("voxkite-unrecognised-xyz"); ok || v != nil {
		t.Fatal("unexpected unknown entry")
	}
}

type cancelAfterChecks struct {
	context.Context
	checks int
}

func (c *cancelAfterChecks) Err() error {
	c.checks++
	if c.checks > 10 {
		return context.Canceled
	}
	return nil
}
func TestKokoroLexiconCancelDuringScan(t *testing.T) {
	dir := lexFiles(t, "a 1\n", strings.Repeat("a a\n", 1000), "你 a\n")
	ctx := &cancelAfterChecks{Context: context.Background()}
	_, err := loadKokoroLexicon(ctx, dir)
	if err == nil || ctx.checks <= 10 {
		t.Fatal("scan did not observe cancellation")
	}
	e, ok := err.(*speech.Error)
	if !ok || e.Code != speech.CodeCanceled {
		t.Fatalf("unexpected error: %v", err)
	}
}
