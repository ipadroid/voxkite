package services

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// 真实 Core /v1/system/resources 响应（对齐 server/httpapi/resources_test.go 的 snake_case 契约）。
const realSnakeCaseResourcesBody = `{"audio_budget":{"total_bytes":100,"used_bytes":30,"free_bytes":70,"by_category":{"ring":30},"uncapped_bytes":4,"global_bytes":5,"active_leases":2,"rejected":3},"metrics":[]}`

func TestSystemResourcesMapsRealSnakeCaseBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/system/resources" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer adm" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(realSnakeCaseResourcesBody))
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}
	res, err := client.SystemResources(context.Background())
	if err != nil {
		t.Fatalf("SystemResources: %v", err)
	}
	b := res.AudioBudget
	if b.TotalBytes != 100 || b.UsedBytes != 30 || b.FreeBytes != 70 || b.UncappedBytes != 4 || b.GlobalBytes != 5 || b.ActiveLeases != 2 || b.Rejected != 3 {
		t.Fatalf("AudioBudget DTO mapping wrong: %+v", b)
	}
	if b.ByCategory["ring"] != 30 {
		t.Fatalf("ByCategory mapping wrong: %+v", b.ByCategory)
	}
	if res.ActiveTasks != 2 {
		t.Fatalf("ActiveTasks = %d, want 2 (active_leases)", res.ActiveTasks)
	}
	// 前端 DTO 的 Wails JSON 名必须保持 camelCase。
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("marshal AudioBudgetInfo: %v", err)
	}
	for _, want := range []string{`"totalBytes":100`, `"usedBytes":30`, `"activeLeases":2`, `"rejected":3`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("frontend DTO JSON %s missing %s", raw, want)
		}
	}
	if strings.Contains(string(raw), "used_bytes") {
		t.Fatalf("frontend DTO JSON leaked snake_case: %s", raw)
	}
}

func TestSystemResourcesRejectsMissingBudgetBadAndTimeout(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
		ctx     func() (context.Context, context.CancelFunc)
	}{
		{
			name: "missing budget",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"metrics":[]}`))
			},
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 2*time.Second)
			},
		},
		{
			name: "bad json",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`not-json`))
			},
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 2*time.Second)
			},
		},
		{
			name: "negative leases",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"audio_budget":{"total_bytes":100,"used_bytes":30,"free_bytes":70,"by_category":{},"uncapped_bytes":0,"global_bytes":0,"active_leases":-1,"rejected":0},"metrics":[]}`))
			},
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 2*time.Second)
			},
		},
		{
			name: "budget unavailable status",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"code":"UNAVAILABLE","message":"missing budget"}}`))
			},
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 2*time.Second)
			},
		},
		{
			name: "timeout",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				time.Sleep(400 * time.Millisecond)
				_, _ = w.Write([]byte(realSnakeCaseResourcesBody))
			},
			ctx: func() (context.Context, context.CancelFunc) {
				return context.WithTimeout(context.Background(), 50*time.Millisecond)
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf", Admin: "adm"})
			if err != nil {
				t.Fatalf("NewRuntimeClient: %v", err)
			}
			ctx, cancel := tc.ctx()
			defer cancel()
			if _, err := client.SystemResources(ctx); err == nil {
				t.Fatalf("SystemResources(%s) expected error, got nil", tc.name)
			}
		})
	}
}

func TestD03_RuntimeClientPunctuate(t *testing.T) {
	var gotPath, gotAuth, gotMethod string
	var gotReq speech.PunctuationRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotMethod = r.Method
		if err := json.NewDecoder(r.Body).Decode(&gotReq); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if gotReq.Text == "unavailable" {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"code":"MODEL_NOT_READY","message":"punctuation model not installed"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"text":"你好，世界。"}`))
	}))
	defer srv.Close()

	client, err := NewRuntimeClient(srv.URL, TokenPair{Inference: "inf-tok", Admin: "adm-tok"})
	if err != nil {
		t.Fatalf("NewRuntimeClient: %v", err)
	}

	resp, err := client.Punctuate(context.Background(), speech.PunctuationRequest{
		Text: "你好世界",
	})
	if err != nil {
		t.Fatalf("Punctuate failed: %v", err)
	}
	if gotMethod != http.MethodPost || gotPath != "/v1/text/punctuate" || gotAuth != "Bearer inf-tok" {
		t.Fatalf("unexpected request: method=%s path=%s auth=%s", gotMethod, gotPath, gotAuth)
	}
	if gotReq.Purpose != speech.PurposeGeneral || gotReq.Text != "你好世界" {
		t.Fatalf("unexpected payload: %+v", gotReq)
	}
	if resp.Text != "你好，世界。" {
		t.Fatalf("unexpected resp: %+v", resp)
	}

	// assessment 必须被客户端拒绝
	if _, err := client.Punctuate(context.Background(), speech.PunctuationRequest{
		Text:    "hello",
		Purpose: speech.PurposeAssessment,
	}); err == nil {
		t.Fatalf("expected error for assessment purpose")
	}

	// 服务端错误正确映射
	if _, err := client.Punctuate(context.Background(), speech.PunctuationRequest{
		Text: "unavailable",
	}); err == nil || mapSpeechError(err).Code != "MODEL_NOT_READY" {
		t.Fatalf("expected MODEL_NOT_READY error, got: %v", err)
	}
}
