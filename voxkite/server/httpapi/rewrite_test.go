package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/pkg/rewrite"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// fakeProcessor records the calls of the endpoint and answers with a
// fixed result.
type fakeProcessor struct {
	mu     sync.Mutex
	calls  []transcript.Input
	result transcript.Result
	err    error
}

func (p *fakeProcessor) Process(_ context.Context, in transcript.Input) (transcript.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, in)
	if p.err != nil {
		return transcript.Result{}, p.err
	}
	return p.result, nil
}

func (p *fakeProcessor) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *fakeProcessor) last() (transcript.Input, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.calls) == 0 {
		return transcript.Input{}, false
	}
	return p.calls[len(p.calls)-1], true
}

// failingRewriter always fails, so the processor falls back to the raw
// text.
type failingRewriter struct{ calls int }

func (r *failingRewriter) Rewrite(_ context.Context, req rewrite.RewriteRequest) (rewrite.RewriteResult, error) {
	r.calls++
	return rewrite.RewriteResult{Text: req.Text}, speech.NewError(speech.CodeUnavailable, "the model is not available")
}

// rewriteAuth is the authenticator of the tests: the token "allowed"
// grants the inference scope, every other token grants nothing.
func rewriteAuth(_ context.Context, token string) (middleware.Scopes, error) {
	if token == "allowed" {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	return middleware.NewScopes(), nil
}

func TestRewriteHandlerTransport(t *testing.T) {
	processor := &fakeProcessor{result: transcript.Result{Raw: "hello", Selected: "hello"}}
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	cases := []struct {
		name, method, path, body, content, token string
		status                                   int
		code                                     string
	}{
		{"path", "POST", "/other", `{"text":"x","mode":"smart"}`, "application/json", "allowed", 404, "MODEL_NOT_FOUND"},
		{"method", "GET", "/v1/text/rewrite", "", "application/json", "allowed", 405, "INVALID_ARGUMENT"},
		{"auth", "POST", "/v1/text/rewrite", `{"text":"x","mode":"smart"}`, "application/json", "", 401, "UNAUTHENTICATED"},
		{"scope", "POST", "/v1/text/rewrite", `{"text":"x","mode":"smart"}`, "application/json", "other", 403, "FORBIDDEN"},
		{"type", "POST", "/v1/text/rewrite", `{"text":"x","mode":"smart"}`, "text/plain", "allowed", 415, "UNSUPPORTED"},
		{"missing text", "POST", "/v1/text/rewrite", `{"mode":"smart"}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"missing mode", "POST", "/v1/text/rewrite", `{"text":"x"}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"null text", "POST", "/v1/text/rewrite", `{"text":null,"mode":"smart"}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"null mode", "POST", "/v1/text/rewrite", `{"text":"x","mode":null}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"null style", "POST", "/v1/text/rewrite", `{"text":"x","mode":"smart","style":null}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"null purpose", "POST", "/v1/text/rewrite", `{"text":"x","mode":"smart","purpose":null}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"number text", "POST", "/v1/text/rewrite", `{"text":7,"mode":"smart"}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"number mode", "POST", "/v1/text/rewrite", `{"text":"x","mode":7}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"bad utf8", "POST", "/v1/text/rewrite", "{\"text\":\"\xff\"}", "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"trailing", "POST", "/v1/text/rewrite", `{"text":"x","mode":"smart"} {}`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"array", "POST", "/v1/text/rewrite", `[]`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"null body", "POST", "/v1/text/rewrite", `null`, "application/json", "allowed", 400, "INVALID_ARGUMENT"},
		{"large", "POST", "/v1/text/rewrite", strings.Repeat("x", 65537), "application/json", "allowed", 413, "RESOURCE_EXHAUSTED"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := processor.count()
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			r.Header.Set("Content-Type", tc.content)
			if tc.token != "" {
				r.Header.Set("Authorization", "Bearer "+tc.token)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d want %d: %s", w.Code, tc.status, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("missing code %s: %s", tc.code, w.Body.String())
			}
			if tc.status >= 400 && processor.count() != before {
				t.Fatal("the processor ran for a refused request")
			}
			if tc.name == "method" && w.Header().Get("Allow") != "POST" {
				t.Fatal("missing Allow header")
			}
		})
	}
}

func TestRewriteHandlerRefusesTheUnknownModes(t *testing.T) {
	processor := &fakeProcessor{}
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	for _, mode := range []string{"raw", "fast", "", "unknown", "SMART"} {
		t.Run(mode, func(t *testing.T) {
			before := processor.count()
			body := `{"text":"x","mode":"` + mode + `"}`
			r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer allowed")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 400 || !strings.Contains(w.Body.String(), "INVALID_ARGUMENT") {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			if processor.count() != before {
				t.Fatal("the processor ran for a refused mode")
			}
		})
	}
}

func TestRewriteHandlerRefusesTheAssessmentPurpose(t *testing.T) {
	processor := &fakeProcessor{}
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	body := `{"text":"secret","mode":"smart","purpose":"assessment"}`
	r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 422 || !strings.Contains(w.Body.String(), "ASSESSMENT_POLICY") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if processor.count() != 0 {
		t.Fatal("the processor ran for an assessment request")
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatalf("the transcript leaked: %s", w.Body.String())
	}
}

func TestRewriteHandlerRefusesAnUnknownPurpose(t *testing.T) {
	processor := &fakeProcessor{}
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	body := `{"text":"x","mode":"smart","purpose":"secret"}`
	r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "INVALID_ARGUMENT") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if processor.count() != 0 {
		t.Fatal("the processor ran for a refused purpose")
	}
}

func TestRewriteHandlerRefusesAnUnknownStyle(t *testing.T) {
	processor := &fakeProcessor{}
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	for _, mode := range []string{"smart", "rewrite"} {
		t.Run(mode, func(t *testing.T) {
			before := processor.count()
			body := `{"text":"x","mode":"` + mode + `","style":"verbose"}`
			r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer allowed")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 400 || !strings.Contains(w.Body.String(), "INVALID_ARGUMENT") {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			if processor.count() != before {
				t.Fatal("the processor ran for an unknown style")
			}
		})
	}
}

func TestRewriteHandlerPassesTheStyleToTheProcessor(t *testing.T) {
	for _, style := range []rewrite.Style{rewrite.StyleConcise, rewrite.StyleFormal, rewrite.StyleCasual} {
		t.Run(string(style), func(t *testing.T) {
			processor := &fakeProcessor{result: transcript.Result{Raw: "hello", Selected: "hello"}}
			h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
			body := `{"text":"hello","mode":"rewrite","style":"` + string(style) + `"}`
			r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer allowed")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}
			in, ok := processor.last()
			if !ok {
				t.Fatal("the processor did not run")
			}
			if in.Style != style {
				t.Fatalf("style %q want %q", in.Style, style)
			}
			if in.Mode != speech.ModeRewrite {
				t.Fatalf("mode %q want %q", in.Mode, speech.ModeRewrite)
			}
			if in.Text != "hello" {
				t.Fatalf("text %q", in.Text)
			}
			if in.MaxOutput != 0 {
				t.Fatalf("the output limit %d must stay zero", in.MaxOutput)
			}
		})
	}
}

func TestRewriteHandlerIgnoresAnUnknownField(t *testing.T) {
	processor := &fakeProcessor{result: transcript.Result{Raw: "hello", Selected: "hello"}}
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	body := `{"text":"hello","mode":"smart","unknown":{"a":1},"max_output":10}`
	r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

func TestRewriteHandlerAnswersTheFieldsOfTheContract(t *testing.T) {
	processor := &fakeProcessor{result: transcript.Result{Raw: "hello", Selected: "hello"}}
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(`{"text":"hello","mode":"smart"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("content type %q", got)
	}
	if !strings.Contains(w.Body.String(), `"warnings":[]`) {
		t.Fatalf("the warnings are not an empty array: %s", w.Body.String())
	}
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"raw_text", "normalized_text", "rewritten_text", "selected_text", "warnings"} {
		if _, ok := got[key]; !ok {
			t.Fatalf("the answer holds no %q: %s", key, w.Body.String())
		}
	}
	if len(got) != 5 {
		t.Fatalf("the answer holds %d fields: %s", len(got), w.Body.String())
	}
}

func TestRewriteHandlerFallsBackToTheRawText(t *testing.T) {
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	rewriter := &failingRewriter{}
	processor := transcript.NewProcessor(normalizer, rewriter)
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(`{"text":"hello","mode":"smart"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var got struct {
		Raw       string   `json:"raw_text"`
		Rewritten string   `json:"rewritten_text"`
		Selected  string   `json:"selected_text"`
		Warnings  []string `json:"warnings"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Selected != got.Raw {
		t.Fatalf("selected %q want the raw text %q", got.Selected, got.Raw)
	}
	if got.Rewritten != "" {
		t.Fatalf("the rewritten text is %q, want an empty string", got.Rewritten)
	}
	if len(got.Warnings) == 0 {
		t.Fatalf("the answer holds no warning: %s", w.Body.String())
	}
}

func TestRewriteHandlerMapsTheErrorOfTheProcessor(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"assessment", speech.ErrAssessmentPolicy, 422, "ASSESSMENT_POLICY"},
		{"argument", speech.ErrInvalidArgument, 400, "INVALID_ARGUMENT"},
		{"unavailable", speech.ErrUnavailable, 503, "UNAVAILABLE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			processor := &fakeProcessor{err: tc.err}
			h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
			r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(`{"text":"x","mode":"smart"}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer allowed")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("status %d want %d: %s", w.Code, tc.status, w.Body.String())
			}
		})
	}
}

func TestRewriteHandlerIsUnavailableWithoutAProcessor(t *testing.T) {
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth})
	r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(`{"text":"x","mode":"smart"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "UNAVAILABLE") {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
}

// TestRewriteHandlerCallsNoRewriterForARefusedRequest checks that a
// refused request never reaches the rewriter.
//
// The processor of the pipeline is the real one, so the test proves that
// the endpoint refuses the request before the pipeline runs.
func TestRewriteHandlerCallsNoRewriterForARefusedRequest(t *testing.T) {
	normalizer, err := transcript.NewNormalizer(transcript.NormalizeOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"assessment", `{"text":"x","mode":"smart","purpose":"assessment"}`, 422},
		{"unknown style", `{"text":"x","mode":"rewrite","style":"verbose"}`, 400},
		{"unknown mode", `{"text":"x","mode":"raw"}`, 400},
		{"unknown purpose", `{"text":"x","mode":"smart","purpose":"secret"}`, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rewriter := &failingRewriter{}
			processor := transcript.NewProcessor(normalizer, rewriter)
			h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
			r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(tc.body))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Authorization", "Bearer allowed")
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d want %d: %s", w.Code, tc.status, w.Body.String())
			}
			if rewriter.calls != 0 {
				t.Fatalf("the rewriter was called %d times", rewriter.calls)
			}
		})
	}
}

// TestRewriteUnauthorizedDoesNotRead asserts that the body of a request
// without a usable credential is never read.
func TestRewriteUnauthorizedDoesNotRead(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/text/rewrite", nil)
	r.Body = unreadBody{t}
	w := httptest.NewRecorder()
	RewriteHandler(RewriteOptions{}).ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
}

func TestRewriteHandlerDoesNotLeakSecrets(t *testing.T) {
	processor := &fakeProcessor{err: speech.NewError(speech.CodeInternal, "the key sk-secret failed")}
	h := RewriteHandler(RewriteOptions{Auth: rewriteAuth, Processor: processor})
	r := httptest.NewRequest("POST", "/v1/text/rewrite", strings.NewReader(`{"text":"hello","mode":"smart"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 500 {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sk-secret") {
		t.Fatalf("the answer leaks the secret: %s", w.Body.String())
	}
}
