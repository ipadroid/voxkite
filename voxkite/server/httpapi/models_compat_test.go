package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestOpenAIModelsAndErrors(t *testing.T) {
	h := ServiceHandler(ServiceOptions{
		AllowedHosts: []string{"example.test"},
		Auth: func(_ context.Context, token string) (middleware.Scopes, error) {
			switch token {
			case "infer":
				return middleware.NewScopes(middleware.ScopeInference), nil
			case "admin":
				return middleware.NewScopes(middleware.ScopeAdmin), nil
			default:
				return nil, speech.ErrUnauthenticated
			}
		},
		Transcriptions: TranscriptionsOptions{MaxRequestBytes: 64},
		ModelRead: ModelReadOptions{
			Catalog: &model.Catalog{Entries: []model.Entry{
				{ID: "sensevoice-int8"}, {ID: "hidden"},
			}},
			CallableModels: func(context.Context) ([]string, error) {
				return []string{"sensevoice-int8"}, nil
			},
		},
	})
	for _, tc := range []struct {
		method, path, host, token string
		status                    int
		code, kind                string
	}{
		{"GET", "/openai/v1/models", "example.test", "bad", 401, "invalid_api_key", "authentication_error"},
		{"GET", "/openai/v1/models", "other.test", "infer", 421, "invalid_parameter", "invalid_request_error"},
		{"GET", "/openai/v1/models", "example.test", "admin", 403, "permission_denied", "permission_error"},
		{"GET", "/openai/v1/models/hidden", "example.test", "infer", 404, "model_not_found", "invalid_request_error"},
		{"POST", "/openai/v1/audio/transcriptions", "example.test", "infer", 413, "request_too_large", "invalid_request_error"},
		{"GET", "/openai/v1/unknown", "example.test", "infer", 404, "model_not_found", "invalid_request_error"},
		{"GET", "/v1/models", "example.test", "bad", 401, "UNAUTHENTICATED", ""},
	} {
		r := httptest.NewRequest(tc.method, "http://"+tc.host+tc.path, strings.NewReader(strings.Repeat("x", 65)))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		r.Header.Set(middleware.RequestIDHeader, "compat-test")
		w := do(t, h, r)
		var body struct {
			Error struct {
				Code  string          `json:"code"`
				Type  string          `json:"type"`
				Param json.RawMessage `json:"param"`
			} `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode error: %v, response=%v", err, w)
		}
		if w.Code != tc.status || body.Error.Code != tc.code || body.Error.Type != tc.kind ||
			(tc.kind != "" && string(body.Error.Param) != "null") || w.Result().Header.Get(middleware.RequestIDHeader) != "compat-test" {
			t.Errorf("%s %s status=%d body=%s", tc.method, tc.path, w.Code, w.Body)
		}
	}
}

func TestOpenAIModelListShapes(t *testing.T) {
	for _, tc := range []struct {
		path string
		ids  []string
		want string
	}{
		{openAIModelsPath, nil, `{"object":"list","data":[]}`},
		{openAIModelsPath, []string{"sensevoice-int8"}, `{"object":"list","data":[{"id":"sensevoice-int8","object":"model","created":0,"owned_by":"voxkite"}]}`},
		{openAIModelsPath + "/sensevoice-int8", []string{"sensevoice-int8"}, `{"id":"sensevoice-int8","object":"model","created":0,"owned_by":"voxkite"}`},
	} {
		h := openAIModelsHandler(ModelReadOptions{CallableModels: func(context.Context) ([]string, error) {
			return tc.ids, nil
		}})
		r := httptest.NewRequest(http.MethodGet, tc.path, nil)
		w := do(t, h, r)
		if w.Code != http.StatusOK || w.Body.String() != tc.want {
			t.Errorf("path=%s status=%d body=%s", tc.path, w.Code, w.Body)
		}
	}
}
