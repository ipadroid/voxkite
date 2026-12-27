package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

type stubPunctuator struct {
	calls int
	last  speech.PunctuationRequest
	resp  speech.PunctuationResponse
	err   error
}

func (s *stubPunctuator) Punctuate(_ context.Context, req speech.PunctuationRequest) (speech.PunctuationResponse, error) {
	s.calls++
	s.last = req
	return s.resp, s.err
}

func punctuateAuth(ctx context.Context, token string) (middleware.Scopes, error) {
	switch token {
	case "infer":
		return middleware.Scopes{middleware.ScopeInference: {}}, nil
	case "admin":
		return middleware.Scopes{middleware.ScopeAdmin: {}}, nil
	default:
		return nil, speech.ErrUnauthenticated
	}
}

func TestPunctuateHandlerViaService(t *testing.T) {
	stub := &stubPunctuator{
		resp: speech.PunctuationResponse{Text: "你好，世界。"},
	}
	h := ServiceHandler(ServiceOptions{
		AllowedHosts: []string{"example.com"},
		Auth:         punctuateAuth,
		Punctuate:    PunctuateOptions{Punctuator: stub},
	})

	t.Run("requires inference scope", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/text/punctuate", strings.NewReader(`{"text":"你好世界"}`))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("no auth status = %d, want 401", rec.Code)
		}

		req2 := httptest.NewRequest(http.MethodPost, "/v1/text/punctuate", strings.NewReader(`{"text":"你好世界"}`))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("Authorization", "Bearer admin")
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusForbidden {
			t.Fatalf("admin auth status = %d, want 403", rec2.Code)
		}
	})

	t.Run("rejects assessment policy before calling punctuator", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/text/punctuate", strings.NewReader(`{"text":"你好世界","purpose":"assessment"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer infer")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("assessment status = %d, want 422", rec.Code)
		}
		if stub.calls != 0 {
			t.Fatalf("punctuator called %d times on assessment", stub.calls)
		}
	})

	t.Run("enforces 64KiB body limit and 2048 rune limit", func(t *testing.T) {
		bigBody := `{"text":"` + strings.Repeat("a", 64*1024) + `"}`
		req := httptest.NewRequest(http.MethodPost, "/v1/text/punctuate", strings.NewReader(bigBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer infer")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("64KiB+ status = %d, want 413", rec.Code)
		}

		tooManyRunes := `{"text":"` + strings.Repeat("字", speech.MaxPunctuationRunes+1) + `"}`
		req2 := httptest.NewRequest(http.MethodPost, "/v1/text/punctuate", strings.NewReader(tooManyRunes))
		req2.Header.Set("Content-Type", "application/json")
		req2.Header.Set("Authorization", "Bearer infer")
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusBadRequest {
			t.Fatalf("2049 runes status = %d, want 400", rec2.Code)
		}
	})

	t.Run("succeeds with default general purpose", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/v1/text/punctuate", strings.NewReader(`{"text":"你好世界"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer infer")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var out speech.PunctuationResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.Text != "你好，世界。" {
			t.Fatalf("out.Text = %q", out.Text)
		}
		if stub.last.Purpose != speech.PurposeGeneral {
			t.Fatalf("default purpose = %q, want %q", stub.last.Purpose, speech.PurposeGeneral)
		}
	})

	t.Run("rejects untrusted word drift from punctuator", func(t *testing.T) {
		drift := &stubPunctuator{resp: speech.PunctuationResponse{Text: "再见，世界。"}}
		hDrift := ServiceHandler(ServiceOptions{
			AllowedHosts: []string{"example.com"},
			Auth:         punctuateAuth,
			Punctuate:    PunctuateOptions{Punctuator: drift},
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/text/punctuate", bytes.NewBufferString(`{"text":"你好世界"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer infer")
		rec := httptest.NewRecorder()
		hDrift.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("drift status = %d, want 500", rec.Code)
		}
	})

	t.Run("returns 503 when punctuator is nil", func(t *testing.T) {
		hNil := ServiceHandler(ServiceOptions{
			AllowedHosts: []string{"example.com"},
			Auth:         punctuateAuth,
		})
		req := httptest.NewRequest(http.MethodPost, "/v1/text/punctuate", strings.NewReader(`{"text":"你好世界"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer infer")
		rec := httptest.NewRecorder()
		hNil.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil punctuator status = %d, want 503", rec.Code)
		}
	})
}
