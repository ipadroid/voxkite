package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/transcript"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestNormalizeHandler(t *testing.T) {
	n, err := transcript.NewNormalizer(transcript.NormalizeOptions{CollapseWhitespace: true})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	auth := func(_ context.Context, token string) (middleware.Scopes, error) {
		if token == "allowed" {
			return middleware.NewScopes(middleware.ScopeInference), nil
		}
		return middleware.NewScopes(), nil
	}
	h := NormalizeHandler(NormalizeOptions{Auth: auth, Default: n, LookupNormalizer: func(_ context.Context, id string) (*transcript.Normalizer, bool) { calls++; return n, id == "known" }})
	cases := []struct {
		name, method, path, body, content, token string
		status                                   int
		code                                     string
		unknown                                  bool
	}{
		{"path", "POST", "/other", "{}", "application/json", "allowed", 404, "MODEL_NOT_FOUND", false},
		{"method", "GET", "/v1/text/normalize", "{}", "application/json", "allowed", 405, "INVALID_ARGUMENT", false},
		{"auth", "POST", "/v1/text/normalize", "{}", "application/json", "", 401, "UNAUTHENTICATED", false},
		{"scope", "POST", "/v1/text/normalize", "{}", "application/json", "other", 403, "FORBIDDEN", false},
		{"type", "POST", "/v1/text/normalize", "{}", "text/plain", "allowed", 415, "UNSUPPORTED", false},
		{"missing", "POST", "/v1/text/normalize", "{}", "application/json", "allowed", 400, "INVALID_ARGUMENT", false},
		{"null", "POST", "/v1/text/normalize", "{\"text\":null}", "application/json", "allowed", 400, "INVALID_ARGUMENT", false},
		{"bad utf8", "POST", "/v1/text/normalize", "{\"text\":\"\xff\"}", "application/json", "allowed", 400, "INVALID_ARGUMENT", false},
		{"trailing", "POST", "/v1/text/normalize", "{\"text\":\"x\"} {}", "application/json", "allowed", 400, "INVALID_ARGUMENT", false},
		{"array", "POST", "/v1/text/normalize", "[]", "application/json", "allowed", 400, "INVALID_ARGUMENT", false},
		{"invalid purpose", "POST", "/v1/text/normalize", "{\"text\":\"x\",\"purpose\":\"secret\"}", "application/json", "allowed", 400, "INVALID_ARGUMENT", false},
		{"assessment", "POST", "/v1/text/normalize", "{\"text\":\"secret\",\"vocabulary_id\":\"secret\",\"purpose\":\"assessment\"}", "application/json", "allowed", 422, "ASSESSMENT_POLICY", false},
		{"unknown vocabulary", "POST", "/v1/text/normalize", "{\"text\":\"secret\",\"vocabulary_id\":\"secret\"}", "application/json", "allowed", 404, "MODEL_NOT_FOUND", false},
		{"large declared", "POST", "/v1/text/normalize", strings.Repeat("x", 65537), "application/json", "allowed", 413, "RESOURCE_EXHAUSTED", false},
		{"large chunked", "POST", "/v1/text/normalize", strings.Repeat("x", 65537), "application/json", "allowed", 413, "RESOURCE_EXHAUSTED", true},
		{"boundary", "POST", "/v1/text/normalize", "{\"text\":\"" + strings.Repeat("x", 65525) + "\"}", "application/json", "allowed", 200, "", true},
		{"empty", "POST", "/v1/text/normalize", "{\"text\":\"\"}", "application/json; charset=utf-8", "allowed", 200, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := calls
			r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			if tc.unknown {
				r.ContentLength = -1
			}
			r.Header.Set("Content-Type", tc.content)
			if tc.token != "" {
				r.Header.Set("Authorization", "Bearer "+tc.token)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != tc.status {
				t.Fatalf("status %d body %s", w.Code, w.Body.String())
			}
			if tc.code != "" && !strings.Contains(w.Body.String(), tc.code) {
				t.Fatalf("missing code: %s", w.Body.String())
			}
			if tc.status >= 400 && strings.Contains(w.Body.String(), "secret") {
				t.Fatalf("sensitive data in error: %s", w.Body.String())
			}
			if tc.name == "assessment" && calls != before {
				t.Fatal("assessment invoked lookup")
			}
			if tc.name == "method" && w.Header().Get("Allow") != "POST" {
				t.Fatal("missing Allow")
			}
		})
	}
	r := httptest.NewRequest("POST", "/v1/text/normalize", strings.NewReader(`{"text":"你  好","vocabulary_id":"known"}`))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer allowed")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var got struct {
		Raw        string `json:"raw_text"`
		Normalized string `json:"normalized_text"`
		Changes    []struct {
			Rule  string `json:"rule_id"`
			Start int    `json:"start_byte"`
			End   int    `json:"end_byte"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if w.Code != 200 || got.Raw != "你  好" || got.Normalized != "你 好" || len(got.Changes) != 1 || got.Changes[0].Rule != "space:collapse" || got.Changes[0].Start != 3 || got.Changes[0].End != 5 {
		t.Fatalf("unexpected result: %+v %s", got, w.Body.String())
	}
}

type unreadBody struct{ t *testing.T }

func (b unreadBody) Read([]byte) (int, error) { b.t.Error("unauthorized body read"); return 0, io.EOF }
func (unreadBody) Close() error               { return nil }
func TestNormalizeUnauthorizedDoesNotRead(t *testing.T) {
	r := httptest.NewRequest("POST", "/v1/text/normalize", nil)
	r.Body = unreadBody{t}
	w := httptest.NewRecorder()
	NormalizeHandler(NormalizeOptions{}).ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal(w.Code)
	}
}

func TestNormalizeUnavailableAndMissingLookup(t *testing.T) {
	auth := func(context.Context, string) (middleware.Scopes, error) {
		return middleware.NewScopes(middleware.ScopeInference), nil
	}
	for _, tc := range []struct {
		body   string
		status int
		code   string
	}{{`{"text":"x"}`, 503, "UNAVAILABLE"}, {`{"text":"x","vocabulary_id":"id"}`, 404, "MODEL_NOT_FOUND"}} {
		r := httptest.NewRequest("POST", "/v1/text/normalize", strings.NewReader(tc.body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer token")
		w := httptest.NewRecorder()
		NormalizeHandler(NormalizeOptions{Auth: auth}).ServeHTTP(w, r)
		if w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Fatalf("got %d %s", w.Code, w.Body.String())
		}
	}
}
