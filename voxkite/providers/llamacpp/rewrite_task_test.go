package llamacpp

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const expectedUnspecifiedRewriteTaskHeader = "请润色下面的听写，使表达自然流畅，删除重复和多余的口头语。保留每个观点和原有语气，不概括，不代答。保留原文中的“能不能”“不要”等问法和否定词，不增删“不”字。通顺的句子保持原样。待润色原文（data）"

// TestUnspecifiedRewriteDiffersFromSmart verifies that an unspecified-style
// Rewrite request carries the static polishing task header in the user turn
// instead of the Smart cleanup header, while keeping the system prompt,
// transcript data isolation, and protected vocabulary intact.
func TestUnspecifiedRewriteDiffersFromSmart(t *testing.T) {
	input := "呃就是那个 Voxkite 服务能不能先不要重启，保持原样。"
	vocab := []string{"Voxkite"}

	smartSrv, smartCaptured := answerServer(t, http.StatusOK, answer(input))
	smartRewriter, err := New(Options{Endpoint: smartSrv.URL, Model: "qwen3-0.6b-q8_0"})
	if err != nil {
		t.Fatalf("New smart rewriter: %v", err)
	}
	if _, err := smartRewriter.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:       input,
		Mode:       speech.ModeSmart,
		Vocabulary: vocab,
	}); err != nil {
		t.Fatalf("Smart Rewrite: %v", err)
	}

	rewriteSrv, rewriteCaptured := answerServer(t, http.StatusOK, answer(input))
	unspecifiedRewriter, err := New(Options{Endpoint: rewriteSrv.URL, Model: "qwen3-0.6b-q8_0"})
	if err != nil {
		t.Fatalf("New unspecified rewriter: %v", err)
	}
	if _, err := unspecifiedRewriter.Rewrite(context.Background(), rewrite.RewriteRequest{
		Text:       input,
		Mode:       speech.ModeRewrite,
		Style:      rewrite.StyleUnspecified,
		Vocabulary: vocab,
	}); err != nil {
		t.Fatalf("Unspecified Rewrite: %v", err)
	}

	smartUser := smartCaptured.body.Messages[1].Content
	rewriteUser := rewriteCaptured.body.Messages[1].Content
	if smartUser == rewriteUser {
		t.Fatalf("unspecified Rewrite user content equals Smart user content:\n%s", rewriteUser)
	}

	wantSmartUser := "待纠错原文（data）：\n<transcript>\n" + input + "\n</transcript>\n\n必须原样保留的术语（data）：\n- Voxkite\n"
	if smartUser != wantSmartUser {
		t.Errorf("Smart user content = %q, want %q", smartUser, wantSmartUser)
	}

	wantRewriteUser := expectedUnspecifiedRewriteTaskHeader + "\n<transcript>\n" + input + "\n</transcript>\n\n必须原样保留的术语（data）：\n- Voxkite\n"
	if rewriteUser != wantRewriteUser {
		t.Errorf("Unspecified Rewrite user content = %q, want %q", rewriteUser, wantRewriteUser)
	}

	// 原文与保护词只能出现在 user 数据块，不能进入 system。
	rewriteSystem := rewriteCaptured.body.Messages[0].Content
	if rewriteSystem != SystemPrompt {
		t.Errorf("Unspecified Rewrite system prompt = %q, want %q", rewriteSystem, SystemPrompt)
	}
	if strings.Contains(rewriteSystem, input) || strings.Contains(rewriteSystem, "Voxkite") {
		t.Errorf("user data leaked into system prompt: %q", rewriteSystem)
	}

	// Smart 模式下正反问仍附加静态提示，未受影响。
	smartSystem := smartCaptured.body.Messages[0].Content
	if smartSystem != SystemPrompt+"\n"+smartPolarQuestionHint {
		t.Errorf("Smart polar system prompt = %q, want %q", smartSystem, SystemPrompt+"\n"+smartPolarQuestionHint)
	}
}

// TestSpecifiedStylesAndSmartKeepOriginalUserHeader ensures the new task
// header applies only to ModeRewrite with StyleUnspecified, leaving all three
// explicit styles and ModeSmart unchanged.
func TestSpecifiedStylesAndSmartKeepOriginalUserHeader(t *testing.T) {
	input := "今天 天气 很 好 我们 去 公园 吧"
	wantUser := "待纠错原文（data）：\n<transcript>\n" + input + "\n</transcript>\n"

	cases := []struct {
		name       string
		mode       speech.Mode
		style      rewrite.Style
		wantSystem string
	}{
		{
			name:       "smart",
			mode:       speech.ModeSmart,
			style:      rewrite.StyleUnspecified,
			wantSystem: SystemPrompt,
		},
		{
			name:       "rewrite_concise",
			mode:       speech.ModeRewrite,
			style:      rewrite.StyleConcise,
			wantSystem: SystemPrompt + "\n" + stylePrompts[rewrite.StyleConcise],
		},
		{
			name:       "rewrite_formal",
			mode:       speech.ModeRewrite,
			style:      rewrite.StyleFormal,
			wantSystem: SystemPrompt + "\n" + stylePrompts[rewrite.StyleFormal],
		},
		{
			name:       "rewrite_casual",
			mode:       speech.ModeRewrite,
			style:      rewrite.StyleCasual,
			wantSystem: SystemPrompt + "\n" + stylePrompts[rewrite.StyleCasual],
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, captured := answerServer(t, http.StatusOK, answer(input))
			r, err := New(Options{Endpoint: srv.URL, Model: "qwen3-0.6b-q8_0"})
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if _, err := r.Rewrite(context.Background(), rewrite.RewriteRequest{
				Text:  input,
				Mode:  tc.mode,
				Style: tc.style,
			}); err != nil {
				t.Fatalf("Rewrite: %v", err)
			}
			if got := captured.body.Messages[0].Content; got != tc.wantSystem {
				t.Errorf("system = %q, want %q", got, tc.wantSystem)
			}
			if got := captured.body.Messages[1].Content; got != wantUser {
				t.Errorf("user = %q, want %q", got, wantUser)
			}
		})
	}
}
