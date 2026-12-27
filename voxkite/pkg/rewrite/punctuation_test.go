package rewrite

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
)

func TestCaptionPunctuationContract(t *testing.T) {
	for _, v := range []any{speech.PunctuationRequest{Text: "试说"}, speech.PunctuationResponse{Text: "试说"}} {
		b, err := json.Marshal(v)
		if err != nil || string(b) != `{"text":"试说"}` {
			t.Fatalf("punctuation JSON = %s, %v", b, err)
		}
	}
}

func TestProjectPunctuation(t *testing.T) {
	for _, tc := range []struct{ src, proposal, want string }{
		{"明天开会你能参加吗", "明天开会，你能参加吗？", "明天开会，你能参加吗？"},
		{"带好文件， 你能参加吗？", "带好文件。你能参加吗？？", "带好文件， 你能参加吗？"},
		{"明天开会\n请参加", "明天开会。请参加。", "明天开会。\n请参加。"},
		{"版本2.1.3价格3.14元", "版本2 . 1 . 3，价格3 . 14元。", "版本2.1.3，价格3.14元。"},
		{"检查Voxkite的API然后打开README.md", "检查Vox，kite的API，然后打开README . md。", "检查Voxkite的API，然后打开README.md。"},
		{"去 https://example.org/abc?q=12 试试", "去 https://exam，ple.org/abc?q=1，2 试试。", "去 https://example.org/abc?q=12 试试。"},
		{"链接 https://例子.测试/重要文件 请看", "链接 https://例，子.测试/重要，文件，请看。", "链接 https://例子.测试/重要文件， 请看。"},
		{"运行 `echo hello world` 然后退出", "运行 `echo, hello, world` 然后退出。", "运行 `echo hello world` 然后退出。"},
		{"价格１２３元", "价格１，２３元。", "价格１２３元。"},
		{"好 12345 OK", "好，12，345 OK！", "好， 12345 OK！"},
		{"Hello world", "Hello, world!", "Hello, world!"},
		{"听写完成。", "听写完成", "听写完成。"},
		{"请看「示例」", "请看「示例。」", "请看「示例」"},
		{"我不会去", "我会去。", ""},
		{"明天", "明天再说。", ""},
		{"OK", "ok.", ""},
		{"原文", "", ""},
		{"", "！", ""},
	} {
		got, ok := ProjectPunctuation(tc.src, tc.proposal)
		if tc.want == "" {
			if ok || got != tc.src {
				t.Errorf("bad candidate accepted %q -> %q, %v", tc.src, got, ok)
			}
			continue
		}
		if !ok || got != tc.want {
			t.Errorf("%q + %q got %q,%v want %q", tc.src, tc.proposal, got, ok, tc.want)
		}
	}
}

func TestProjectPunctuationLimits(t *testing.T) {
	limit := strings.Repeat("语", speech.MaxPunctuationRunes)
	for _, s := range []string{limit + "音", string([]byte{0xff}), "  ", "……？"} {
		if v, ok := ProjectPunctuation(s, s+"。"); ok || v != s {
			t.Errorf("accepted invalid input of size %d", len(s))
		}
	}
	if out, ok := ProjectPunctuation(limit, limit+"。"); !ok || out != limit+"。" {
		t.Fatal("did not accept limit")
	}
	if _, ok := ProjectPunctuation("语", string([]byte{0xff})); ok {
		t.Fatal("accepted invalid suggestion")
	}
}
