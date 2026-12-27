package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/httpapi"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestServeRuntimeBuildChatLLMWorkerAndEmbedded(t *testing.T) {
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	entry := model.Entry{
		ID:           "qwen3-0.6b-q4-k-m",
		Task:         "llm",
		Version:      "1.0.0",
		Verification: model.VerificationVerified,
		Files:        []model.FileEntry{{RelativePath: "model.gguf", Size: 4}},
	}

	for _, tc := range []struct {
		name       string
		mode       string
		installed  bool
		wantStatus int
	}{
		{name: "worker missing runtime", mode: "worker", installed: false, wantStatus: http.StatusServiceUnavailable},
		{name: "embedded missing runtime", mode: "embedded", installed: false, wantStatus: http.StatusServiceUnavailable},
		{name: "worker installed runtime", mode: "worker", installed: true, wantStatus: http.StatusNotFound},
		{name: "embedded installed runtime", mode: "embedded", installed: true, wantStatus: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
			t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))

			if tc.installed {
				installer, err := llmruntime.NewInstaller(llmruntime.InstallerOptions{})
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(installer.Root(), llmruntime.Build, "fixture", llmruntime.ServerEntrypoint)
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}

			cfg := config.Default()
			cfg.Runtime.Mode = tc.mode
			cfg.Text.Cleanup.IdleUnload = config.Duration(45 * time.Second)
			r := &serveRuntime{
				config:  cfg,
				catalog: &model.Catalog{Entries: []model.Entry{entry}},
				store:   store,
			}
			r.buildChatLLM()
			t.Cleanup(func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			})

			if tc.installed && r.chatLLM == nil {
				t.Fatalf("expected chatLLM to be initialized in %s mode", tc.mode)
			}
			if !tc.installed && r.chatLLM != nil {
				t.Fatalf("expected chatLLM to be nil when runtime missing")
			}

			h := r.handler(context.Background(), func(context.Context, string) (middleware.Scopes, error) {
				return middleware.NewScopes(middleware.ScopeInference), nil
			}, nil)

			for _, endpoint := range []struct {
				path string
				body string
			}{
				{httpapi.ChatCompletionsPath, `{"model":"missing-model","messages":[{"role":"user","content":"hi"}]}`},
				{"/openai/v1/chat/completions", `{"model":"missing-model","messages":[{"role":"user","content":"hi"}]}`},
				{httpapi.ResponsesPath, `{"model":"missing-model","input":"hi"}`},
				{"/openai/v1/responses", `{"model":"missing-model","input":"hi"}`},
			} {
				req := httptest.NewRequest(http.MethodPost, "http://localhost:18080"+endpoint.path, strings.NewReader(endpoint.body))
				req.Header.Set("Authorization", "Bearer test")
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				h.ServeHTTP(&uploadDeadlineRecorder{ResponseRecorder: w}, req)
				if w.Code != tc.wantStatus {
					t.Fatalf("%s: got %d, want %d (%s)", endpoint.path, w.Code, tc.wantStatus, w.Body.String())
				}
			}

			// 校验未安装模型在本地 store 中不存在时返回 CodeModelNotFound
			if _, err := r.resolveDemoLLMModel(context.Background(), entry.ID); speech.CodeOf(err) != speech.CodeModelNotFound {
				t.Fatalf("expected CodeModelNotFound for uninstalled model, got %v", err)
			}
		})
	}
}

// TestHelperLlamaServer 作为子进程桩，模拟 llama-server 监听 --port 并响应 /health 与 /v1/models。
func TestHelperLlamaServer(t *testing.T) {
	if os.Getenv("VOXKITE_TEST_LLAMA_SERVER") != "1" {
		return
	}
	port := "18081"
	modelArg := "model.gguf"
	for i := 0; i+1 < len(os.Args); i++ {
		switch os.Args[i] {
		case "--port":
			port = os.Args[i+1]
		case "-m", "--model":
			modelArg = os.Args[i+1]
		}
	}
	apiKey := os.Getenv(llmruntime.APIKeyEnv)
	ln, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		os.Exit(2)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if apiKey != "" && r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"data":[{"id":%q}]}`, modelArg)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		if apiKey != "" && r.Header.Get("Authorization") != "Bearer "+apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":"chatcmpl-test","model":%q,"created":1,"choices":[{"index":0,"message":{"role":"assistant","content":"整理后的文本"},"finish_reason":"stop"}]}`, modelArg)
	})
	_ = http.Serve(ln, mux)
	os.Exit(0)
}

func writeFakeLlamaServer(t *testing.T) {
	t.Helper()
	installer, err := llmruntime.NewInstaller(llmruntime.InstallerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	binPath, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(installer.Root(), llmruntime.Build, "fixture", llmruntime.ServerEntrypoint)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf("#!/bin/sh\nexport VOXKITE_TEST_LLAMA_SERVER=1\nexec %q -test.run=^TestHelperLlamaServer$ -- \"$@\"\n", binPath)
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestServeLLMModelAdminLifecycle(t *testing.T) {
	content := []byte("fake gguf payload")
	sum := sha256.Sum256(content)
	shaHex := hex.EncodeToString(sum[:])

	entries := []model.Entry{
		{
			ID:           "qwen3.5-0.8b-q4-k-m",
			Task:         "llm",
			Version:      "1.0.0",
			Verification: model.VerificationUnverified,
			Files:        []model.FileEntry{{RelativePath: "model.gguf", Size: int64(len(content)), SHA256: shaHex}},
		},
		{
			ID:           "qwen3-0.6b-q4-k-m",
			Task:         "llm",
			Version:      "1.0.0",
			Verification: model.VerificationVerified,
			Files:        []model.FileEntry{{RelativePath: "model.gguf", Size: int64(len(content)), SHA256: shaHex}},
		},
	}

	root := t.TempDir()
	store, err := model.NewStore(model.StoreOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		dir := filepath.Join(root, entry.ID, entry.Version)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "model.gguf"), content, 0600); err != nil {
			t.Fatal(err)
		}
		writeDemoInstalledMarker(t, root, entry)
	}

	for _, mode := range []string{"worker", "embedded"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
			t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))

			writeFakeLlamaServer(t)

			cfg := config.Default()
			cfg.Runtime.Mode = mode
			cfg.Models.AllowUnverified = false
			r := &serveRuntime{
				config:  cfg,
				catalog: &model.Catalog{Entries: entries},
				store:   store,
				ready:   func() bool { return true },
				load:    func(context.Context, model.Entry) error { return speech.ErrUnsupported },
				unload:  func(context.Context, string) error { return speech.ErrUnsupported },
				status:  func(context.Context, string) (model.Status, error) { return model.Status{}, speech.ErrUnsupported },
			}
			r.buildChatLLM()
			r.wireLLMModelControl()
			t.Cleanup(func() {
				if err := r.Close(); err != nil {
					t.Error(err)
				}
			})

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			h := r.handler(ctx, func(context.Context, string) (middleware.Scopes, error) {
				return middleware.NewScopes(middleware.ScopeAdmin, middleware.ScopeInference), nil
			}, nil)

			doReq := func(method, path string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, "http://localhost:18080"+path, nil)
				req.Header.Set("Authorization", "Bearer test")
				w := httptest.NewRecorder()
				h.ServeHTTP(&uploadDeadlineRecorder{ResponseRecorder: w}, req)
				return w
			}

			llmID := "qwen3.5-0.8b-q4-k-m"
			// 1. 初始状态应为 ABSENT
			if w := doReq(http.MethodGet, "/v1/models/"+llmID+"/status"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ABSENT"`) {
				t.Fatalf("initial status: code=%d body=%s", w.Code, w.Body.String())
			}

			// 2. POST /v1/models/{llmID}/load 并等待 operation SUCCEEDED
			loadResp := doReq(http.MethodPost, "/v1/models/"+llmID+"/load")
			if loadResp.Code != http.StatusAccepted {
				t.Fatalf("load: code=%d body=%s", loadResp.Code, loadResp.Body.String())
			}
			var op struct {
				ID string `json:"operation_id"`
			}
			if err := json.Unmarshal(loadResp.Body.Bytes(), &op); err != nil || op.ID == "" {
				t.Fatalf("decode operation_id: %v body=%s", err, loadResp.Body.String())
			}
			deadline := time.Now().Add(10 * time.Second)
			for {
				opResp := doReq(http.MethodGet, "/v1/operations/"+op.ID)
				if opResp.Code != http.StatusOK {
					t.Fatalf("poll operation: code=%d body=%s", opResp.Code, opResp.Body.String())
				}
				var st struct {
					State     string `json:"state"`
					ErrorCode string `json:"error_code"`
				}
				_ = json.Unmarshal(opResp.Body.Bytes(), &st)
				if st.State == "completed" {
					break
				}
				if st.State == "failed" {
					t.Fatalf("load operation failed: %s", opResp.Body.String())
				}
				if time.Now().After(deadline) {
					t.Fatalf("load operation timed out: %s", opResp.Body.String())
				}
				time.Sleep(20 * time.Millisecond)
			}

			// 3. GET /v1/models/{llmID}/status 应为 READY
			if w := doReq(http.MethodGet, "/v1/models/"+llmID+"/status"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"READY"`) {
				t.Fatalf("loaded status: code=%d body=%s", w.Code, w.Body.String())
			}

			// 4. POST /v1/models/{llmID}/unload 后应为 ABSENT
			unloadResp := doReq(http.MethodPost, "/v1/models/"+llmID+"/unload")
			if unloadResp.Code != http.StatusAccepted {
				t.Fatalf("unload: code=%d body=%s", unloadResp.Code, unloadResp.Body.String())
			}
			var unloadOp struct {
				ID string `json:"operation_id"`
			}
			if err := json.Unmarshal(unloadResp.Body.Bytes(), &unloadOp); err != nil || unloadOp.ID == "" {
				t.Fatalf("decode unload operation_id: %v body=%s", err, unloadResp.Body.String())
			}
			for {
				opResp := doReq(http.MethodGet, "/v1/operations/"+unloadOp.ID)
				if opResp.Code != http.StatusOK {
					t.Fatalf("poll unload operation: code=%d body=%s", opResp.Code, opResp.Body.String())
				}
				var st struct {
					State string `json:"state"`
				}
				_ = json.Unmarshal(opResp.Body.Bytes(), &st)
				if st.State == "completed" {
					break
				}
				if st.State == "failed" {
					t.Fatalf("unload operation failed: %s", opResp.Body.String())
				}
				if time.Now().After(deadline) {
					t.Fatalf("unload operation timed out: %s", opResp.Body.String())
				}
				time.Sleep(10 * time.Millisecond)
			}
			if w := doReq(http.MethodGet, "/v1/models/"+llmID+"/status"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"ABSENT"`) {
				t.Fatalf("unloaded status: code=%d body=%s", w.Code, w.Body.String())
			}

			// 5. 当 r.chatLLM == nil（未安装 llama.cpp）时，status/unload 应返回 503 UNAVAILABLE（而非 UNSUPPORTED）。
			_ = r.chatLLM.Close()
			r.chatLLM = nil
			if w := doReq(http.MethodGet, "/v1/models/"+llmID+"/status"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"UNAVAILABLE"`) {
				t.Fatalf("missing chatLLM status: code=%d body=%s", w.Code, w.Body.String())
			}
			if w := doReq(http.MethodPost, "/v1/models/"+llmID+"/unload"); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"UNAVAILABLE"`) {
				t.Fatalf("missing chatLLM unload: code=%d body=%s", w.Code, w.Body.String())
			}
		})
	}
}
