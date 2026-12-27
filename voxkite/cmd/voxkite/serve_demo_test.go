package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/llmruntime"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/httpapi"
	"github.com/ipadroid/voxkite/server/middleware"
)

func writeDemoInstalledMarker(t *testing.T, root string, entry model.Entry) {
	t.Helper()
	dir := filepath.Join(root, entry.ID, entry.Version)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"id": entry.ID, "version": entry.Version, "files": entry.Files})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".installed"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

type discoveryRuntime struct {
	speech.Runtime // Discovery can only make the capability call.
	caps           speech.Capabilities
	err            error
}

func (r discoveryRuntime) Capabilities(context.Context) (speech.Capabilities, error) {
	return r.caps, r.err
}

func TestASRDiscovery(t *testing.T) {
	const sense = "sensevoice-int8"
	const parakeet = "parakeet-tdt-0.6b-v3-int8"
	const zipformer = "zipformer-streaming-zh-en"
	const xasr = "x-asr-zipformer-zh-en-punct-int8"
	const xasr160 = "x-asr-160ms-streaming-zipformer-zh-en-punct-int8"
	const xasr480 = "x-asr-480ms-streaming-zipformer-zh-en-punct-int8"
	const unknown = "unknown-asr"
	both := []string{sense, parakeet}
	bothWithXASR := []string{sense, parakeet, xasr}
	senseOnly := []string{sense}
	senseWithXASR := []string{sense, xasr}
	for _, mode := range []string{"embedded", "worker"} {
		for _, tc := range []struct {
			name, missing, offlineID, vadID, language             string
			itn, localDisabled, asrStub, vadUnavailable, capsDown bool
			allowUnverified, blocked, foreignProvider, duplicate  bool
			noOffline, online, onlineStub, badOnlineLayout        bool
			wantOnline                                            bool
			compat, demo                                          []string
		}{
			{name: "local Parakeet", compat: both, demo: both},
			{name: "ITN", itn: true, allowUnverified: true, compat: senseWithXASR, demo: senseWithXASR},
			{name: "configured language", language: "zh", compat: senseOnly, demo: senseOnly},
			{name: "disabled local policy", localDisabled: true, compat: senseOnly, demo: senseOnly},
			{name: "blocked", blocked: true, allowUnverified: true, compat: senseWithXASR, demo: senseWithXASR},
			{name: "foreign provider", foreignProvider: true, allowUnverified: true, compat: senseWithXASR, demo: senseWithXASR},
			{name: "missing Parakeet", missing: parakeet, compat: senseOnly, demo: senseOnly},
			{name: "missing VAD", missing: defaultVADModelID},
			{name: "unavailable VAD", vadUnavailable: true},
			{name: "unknown ASR family", offlineID: unknown},
			{name: "stub", asrStub: true},
			{name: "capabilities down", capsDown: true},
			{name: "mock", offlineID: mockASRModelID, vadID: mockVADModelID, missing: defaultVADModelID, demo: []string{mockASRModelID}},
			{name: "mock VAD", vadID: mockVADModelID, missing: defaultVADModelID, compat: both, demo: both},
			{name: "online with offline", online: true, allowUnverified: true, wantOnline: true, compat: bothWithXASR, demo: bothWithXASR},
			{name: "online without VAD", online: true, allowUnverified: true, wantOnline: true, missing: defaultVADModelID},
			{name: "online without offline", noOffline: true, online: true, allowUnverified: true, wantOnline: true, missing: defaultVADModelID},
			{name: "online policy", online: true, missing: defaultVADModelID},
			{name: "online stub", online: true, onlineStub: true, allowUnverified: true, missing: defaultVADModelID},
			{name: "unknown online layout", online: true, badOnlineLayout: true, allowUnverified: true, missing: defaultVADModelID},
			{name: "online language", online: true, language: "zh", allowUnverified: true, missing: defaultVADModelID},
			{name: "duplicate version", duplicate: true, compat: senseOnly, demo: senseOnly},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				c, err := model.Load(filepath.Join("..", "..", "models", "catalog.json"))
				if err != nil {
					t.Fatal(err)
				}
				store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
				if err != nil {
					t.Fatal(err)
				}
				cfg := config.Default()
				cfg.Runtime.Mode = mode
				cfg.ASR.Model = parakeet
				cfg.ASR.ITN = tc.itn
				cfg.ASR.Language = tc.language
				cfg.Models.LocalParakeet = !tc.localDisabled
				cfg.Models.AllowUnverified = tc.allowUnverified
				rt := discoveryRuntime{caps: speech.Capabilities{
					Mode: mode,
					VAD:  speech.VADCapabilities{NativeSegmentation: true, SpeechDetection: true, SampleRate: 16000},
				}}
				if !tc.noOffline {
					rt.caps.Models = append(rt.caps.Models,
						speech.ModelCapabilities{ID: firstNonEmpty(tc.offlineID, sense), Task: "asr", Streaming: speech.StreamingOffline, ITN: true, Unavailable: tc.asrStub},
						speech.ModelCapabilities{ID: firstNonEmpty(tc.vadID, defaultVADModelID), Task: "vad", Unavailable: tc.vadUnavailable},
					)
				}
				if tc.online {
					rt.caps.Models = append(rt.caps.Models, speech.ModelCapabilities{Task: "asr", Streaming: speech.StreamingTrue, Unavailable: tc.onlineStub})
				}
				if tc.capsDown {
					rt.err = speech.ErrUnavailable
				}
				for i := range c.Entries {
					entry := &c.Entries[i]
					switch entry.ID {
					case parakeet:
						if tc.blocked {
							entry.Verification = model.VerificationBlocked
						}
						if tc.foreignProvider {
							entry.Provider = "other"
						}
					case zipformer, xasr160, xasr480:
						if tc.badOnlineLayout {
							entry.Files = entry.Files[1:]
						}
					}
				}
				if tc.duplicate {
					entry, _ := c.Find(parakeet, "")
					entry.Version = "other"
					c.Entries = append(c.Entries, entry)
				}
				extra, _ := c.Find(sense, "")
				extra.ID = unknown
				c.Entries = append(c.Entries, extra)
				for _, entry := range c.Entries {
					if (entry.Task == "asr" || entry.Task == "vad") && entry.ID != tc.missing {
						// Marker-only fixtures enforce the cheap discovery boundary.
						writeDemoInstalledMarker(t, store.Root(), entry)
					}
				}
				downloader, err := model.NewDownloader(model.DownloadOptions{Store: store})
				if err != nil {
					t.Fatal(err)
				}
				r := &serveRuntime{Runtime: rt, config: cfg, catalog: c, store: store, downloader: downloader, webDemo: true}
				h := r.handler(context.Background(), func(context.Context, string) (middleware.Scopes, error) {
					return middleware.NewScopes(middleware.ScopeInference), nil
				}, nil)
				get := func(path string, want int, payload any) {
					t.Helper()
					request := httptest.NewRequest(http.MethodGet, "http://localhost:18080"+path, nil)
					request.Header.Set("Authorization", "Bearer test")
					w := httptest.NewRecorder()
					h.ServeHTTP(w, request)
					if w.Code != want {
						t.Fatalf("%s: got %d, want %d: %s", path, w.Code, want, w.Body.String())
					}
					if payload != nil {
						if err := json.Unmarshal(w.Body.Bytes(), payload); err != nil {
							t.Fatal(err)
						}
					}
				}
				const models = "/openai/v1/models"
				type item struct{ ID, Version string }
				wantCompat := slices.Clone(tc.compat)
				if mode == "embedded" && tc.wantOnline {
					if idx := slices.Index(wantCompat, xasr); idx >= 0 {
						wantCompat = slices.Insert(wantCompat, idx, zipformer)
					} else {
						wantCompat = append(wantCompat, zipformer)
					}
					wantCompat = append(wantCompat, xasr160, xasr480)
				}
				if tc.capsDown {
					get(models, http.StatusServiceUnavailable, nil)
					get(models+"/"+sense, http.StatusServiceUnavailable, nil)
				} else {
					var list struct{ Data []item }
					get(models, http.StatusOK, &list)
					var ids []string
					for _, item := range list.Data {
						ids = append(ids, item.ID)
					}
					if !slices.Equal(ids, wantCompat) {
						t.Errorf("compat list = %v, want %v", ids, wantCompat)
					}
					for _, id := range []string{sense, parakeet, zipformer, xasr, xasr160, xasr480, mockASRModelID, unknown} {
						if !slices.Contains(wantCompat, id) {
							get(models+"/"+id, http.StatusNotFound, nil)
							continue
						}
						var detail item
						get(models+"/"+id, http.StatusOK, &detail)
						if detail.ID != id {
							t.Errorf("detail ID = %q, want %q", detail.ID, id)
						}
					}
				}
				var demo httpapi.DemoModels
				get("/v1/demo/models", http.StatusOK, &demo)
				wantDemo := slices.Clone(tc.demo)
				if mode == "embedded" && tc.wantOnline {
					if idx := slices.Index(wantDemo, xasr); idx >= 0 {
						wantDemo = slices.Insert(wantDemo, idx, zipformer)
					} else {
						wantDemo = append(wantDemo, zipformer)
					}
					wantDemo = append(wantDemo, xasr160, xasr480)
				}
				var ids []string
				for _, item := range demo.ASR {
					ids = append(ids, item.ID)
					if item.ID == zipformer && item.Streaming != speech.StreamingTrue {
						t.Errorf("online demo model: %+v", item)
					}
					if item.ID != mockASRModelID {
						entry, ok := c.Find(item.ID, "")
						if !ok || item.Version != entry.Version {
							t.Errorf("incorrect catalog version in demo: %+v", item)
						}
					}
				}
				if !slices.Equal(ids, wantDemo) {
					t.Errorf("demo list = %v, want %v", ids, wantDemo)
				}
				var catalog struct{ Models []item }
				get("/v1/models", http.StatusOK, &catalog)
				if len(catalog.Models) != len(c.Entries) {
					t.Errorf("full catalog length = %d, want %d", len(catalog.Models), len(c.Entries))
				}
			})
		}
	}
}

func TestResolveDemoLLMModelVerifiesInstallation(t *testing.T) {
	root := t.TempDir()
	content := []byte("fake gguf")
	sum := sha256.Sum256(content)
	entry := model.Entry{
		ID: "demo-llm", Version: "v1", Task: "llm", Provider: "llama.cpp",
		Verification: model.VerificationVerified,
		Files:        []model.FileEntry{{RelativePath: "model.gguf", Size: int64(len(content)), SHA256: hex.EncodeToString(sum[:])}},
		Archive:      &model.Archive{URL: "https://example.org/model.tar.gz", SHA256: fmt.Sprintf("%064x", 1), Size: int64(len(content))},
	}
	dir := filepath.Join(root, entry.ID, entry.Version)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model.gguf"), content, 0600); err != nil {
		t.Fatal(err)
	}
	writeDemoInstalledMarker(t, root, entry)
	store, err := model.NewStore(model.StoreOptions{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	r := &serveRuntime{config: config.Default(), catalog: &model.Catalog{Entries: []model.Entry{entry}}, store: store}
	path, err := r.resolveDemoLLMModel(context.Background(), "demo-llm")
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, "model.gguf") {
		t.Fatalf("path: %s", path)
	}
	if _, err := r.resolveDemoLLMModel(context.Background(), "missing"); speech.CodeOf(err) != speech.CodeModelNotFound {
		t.Fatalf("missing: %v", err)
	}
	// Tampered content must not resolve.
	if err := os.WriteFile(filepath.Join(dir, "model.gguf"), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.resolveDemoLLMModel(context.Background(), "demo-llm"); err == nil {
		t.Fatal("tampered model resolved")
	}
}

func TestDemoLLMAvailability(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	entry := model.Entry{ID: qwen35DemoModelID, Version: "v1", Task: "llm", Verification: model.VerificationUnverified}
	writeDemoInstalledMarker(t, store.Root(), entry)
	embeddedRuntime, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: environmentOptions{
		CatalogPath: filepath.Join("..", "..", "models", "catalog.json"), CacheDir: t.TempDir(), ASRProvider: "mock", VADProvider: "mock",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := embeddedRuntime.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := embeddedRuntime.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, tc := range []struct {
		name       string
		rt         speech.Runtime
		installed  bool
		wantNote   string
		wantStatus int
	}{
		{"embedded runtime missing", embeddedRuntime.Runtime, false, "llama.cpp", http.StatusServiceUnavailable},
		{"worker with runtime installed", discoveryRuntime{}, true, "--runtime embedded", http.StatusServiceUnavailable},
		{"embedded with runtime installed", embeddedRuntime.Runtime, true, "", http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			r := &serveRuntime{Runtime: tc.rt, config: config.Default(), catalog: &model.Catalog{Entries: []model.Entry{entry}}, store: store, webDemo: true}
			r.buildDemoLLM()
			if r.demoLLM != nil {
				t.Cleanup(func() {
					if err := r.demoLLM.Close(); err != nil {
						t.Error(err)
					}
				})
			}
			h := r.handler(context.Background(), func(context.Context, string) (middleware.Scopes, error) {
				return middleware.NewScopes(middleware.ScopeInference), nil
			}, nil)
			request := func(method, path, body string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, "http://localhost:18080"+path, strings.NewReader(body))
				req.Header.Set("Authorization", "Bearer test")
				req.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				h.ServeHTTP(&uploadDeadlineRecorder{ResponseRecorder: w}, req)
				return w
			}
			w := request(http.MethodGet, "/v1/demo/models", "")
			var models httpapi.DemoModels
			if err := json.Unmarshal(w.Body.Bytes(), &models); w.Code != http.StatusOK || err != nil {
				t.Fatalf("list: %d %s (%v)", w.Code, w.Body, err)
			}
			if tc.wantNote == "" {
				if len(models.LLM) != 1 || models.LLM[0].ID != entry.ID || models.LLMUnavailableReason != "" {
					t.Errorf("list: %+v", models)
				}
			} else if len(models.LLM) != 0 || !strings.Contains(models.LLMUnavailableReason, tc.wantNote) {
				t.Errorf("disabled list: %+v", models)
			}
			modelID := entry.ID
			if tc.wantNote == "" {
				modelID = "missing"
			}
			w = request(http.MethodPost, "/v1/demo/llm/generate", fmt.Sprintf(`{"model":%q,"prompt":"原文"}`, modelID))
			if w.Code != tc.wantStatus {
				t.Errorf("direct: %d %s", w.Code, w.Body)
			}
		})
	}
}

func TestCatalogASRDiscoveryAliases(t *testing.T) {
	cat, err := model.Load(filepath.Join("..", "..", "models", "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var offline, online []string
	for i := range cat.Entries {
		entry := &cat.Entries[i]
		if entry.ID == defaultVADModelID {
			writeDemoInstalledMarker(t, store.Root(), *entry)
			continue
		}
		if entry.ASRFamily != model.ASRFamilyZipformer2 {
			continue
		}
		entry.ID = fmt.Sprintf("future-transducer-%d", i)
		entry.Version = "2027-01-21"
		if entry.IsOnlineASR() {
			online = append(online, entry.ID)
		} else {
			offline = append(offline, entry.ID)
		}
		writeDemoInstalledMarker(t, store.Root(), *entry)
	}
	if len(offline) != 1 || len(online) != 2 {
		t.Fatalf("missing catalog fixtures: %v %v", offline, online)
	}
	cfg := config.Default()
	cfg.ASR.ITN = true
	cfg.ASR.Language = "auto"
	r := &serveRuntime{config: cfg, catalog: cat, store: store}
	caps := speech.Capabilities{
		Mode: "embedded",
		Models: []speech.ModelCapabilities{
			{ID: "sensevoice-int8", Task: "asr", Streaming: speech.StreamingOffline, ITN: true},
			{Task: "asr", Streaming: speech.StreamingTrue},
			{ID: defaultVADModelID, Task: "vad"},
		},
		VAD: speech.VADCapabilities{NativeSegmentation: true, SpeechDetection: true, SampleRate: 16000},
	}
	if models := r.callableASRModels(caps, true); len(models) != 0 {
		t.Fatal("unverified aliases unexpectedly available by default")
	}
	r.config.Models.AllowUnverified = true
	// Both discovery surfaces expose true streaming for embedded runtimes.
	// Worker mode currently supports offline aliases only.
	for _, mode := range []string{"embedded", "worker"} {
		caps.Mode = mode
		want := slices.Clone(offline)
		if mode == "embedded" {
			want = append(want, online...)
		}
		for _, demo := range []bool{false, true} {
			var got []string
			for _, entry := range r.callableASRModels(caps, demo) {
				got = append(got, entry.ID)
			}
			if !slices.Equal(got, want) {
				t.Errorf("%s demo %v: got %v, want %v", mode, demo, got, want)
			}
		}
	}
}
