package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/runtime/embedded"
	"github.com/ipadroid/voxkite/server/httpapi"
	"github.com/ipadroid/voxkite/server/middleware"
)

func TestEnvironmentPassesParakeetDisableITN(t *testing.T) {
	for _, tc := range []struct {
		name           string
		local, disable bool
	}{
		{name: "default"},
		{name: "both enabled", local: true, disable: true},
		{name: "disable alone", disable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.Default()
			cfg.Models.LocalParakeet = tc.local
			cfg.Models.ParakeetDisableITN = tc.disable
			env := &environment{config: cfg, asrProviderName: providerSherpa, vadProviderName: providerSilero, ttsProviderName: providerSherpa}
			got, ok := env.resolver().(embedded.CatalogResolver)
			if !ok {
				t.Fatalf("resolver = %T, want embedded.CatalogResolver", env.resolver())
			}
			if got.LocalParakeet != tc.local || got.ParakeetDisableITN != tc.disable {
				t.Fatalf("resolver LocalParakeet=%v ParakeetDisableITN=%v, want %v/%v", got.LocalParakeet, got.ParakeetDisableITN, tc.local, tc.disable)
			}
			// Mixed (mock ASR) resolver must carry the same catalog settings.
			env.asrProviderName = providerMock
			mixed, ok := env.resolver().(embedded.CatalogStaticResolver)
			if !ok {
				t.Fatalf("mixed resolver = %T", env.resolver())
			}
			if mixed.Catalog.LocalParakeet != tc.local || mixed.Catalog.ParakeetDisableITN != tc.disable {
				t.Fatalf("mixed catalog LocalParakeet=%v ParakeetDisableITN=%v, want %v/%v", mixed.Catalog.LocalParakeet, mixed.Catalog.ParakeetDisableITN, tc.local, tc.disable)
			}
		})
	}
}

func TestParakeetDisableITNDiscoveryMatrix(t *testing.T) {
	const sense = "sensevoice-int8"
	const parakeet = "parakeet-tdt-0.6b-v3-int8"
	both := []string{sense, parakeet}
	senseOnly := []string{sense}
	for _, mode := range []string{"embedded", "worker"} {
		for _, tc := range []struct {
			name                    string
			local, disable, blocked bool
			itn                     bool
			language                string
			want                    []string
		}{
			{name: "both enabled with global ITN lists Parakeet", local: true, disable: true, itn: true, want: both},
			{name: "both enabled with global ITN and en lists Parakeet", local: true, disable: true, itn: true, language: "en", want: both},
			{name: "both enabled with global ITN and zh keeps Parakeet hidden", local: true, disable: true, itn: true, language: "zh", want: senseOnly},
			{name: "local alone with global ITN keeps Parakeet hidden", local: true, itn: true, want: senseOnly},
			{name: "disable alone with global ITN does not authorize", disable: true, itn: true, want: senseOnly},
			{name: "disable alone without global ITN does not authorize", disable: true, want: senseOnly},
			{name: "default rejects Parakeet", want: senseOnly},
			{name: "both enabled blocked keeps Parakeet hidden", local: true, disable: true, blocked: true, itn: true, want: senseOnly},
			{name: "both enabled without global ITN lists Parakeet", local: true, disable: true, want: both},
		} {
			t.Run(mode+"/"+tc.name, func(t *testing.T) {
				c, err := model.Load(filepath.Join("..", "..", "models", "catalog.json"))
				if err != nil {
					t.Fatal(err)
				}
				for i := range c.Entries {
					if c.Entries[i].ID == parakeet && tc.blocked {
						c.Entries[i].Verification = model.VerificationBlocked
					}
				}
				store, err := model.NewStore(model.StoreOptions{Root: t.TempDir()})
				if err != nil {
					t.Fatal(err)
				}
				for _, entry := range c.Entries {
					if entry.Task == "asr" || entry.Task == "vad" {
						writeDemoInstalledMarker(t, store.Root(), entry)
					}
				}
				cfg := config.Default()
				cfg.Runtime.Mode = mode
				cfg.ASR.Model = parakeet
				cfg.ASR.ITN = tc.itn
				cfg.ASR.Language = tc.language
				cfg.Models.LocalParakeet = tc.local
				cfg.Models.ParakeetDisableITN = tc.disable
				rt := discoveryRuntime{caps: speech.Capabilities{
					Mode: mode,
					Models: []speech.ModelCapabilities{
						{ID: sense, Task: "asr", Streaming: speech.StreamingOffline, ITN: true},
						{ID: defaultVADModelID, Task: "vad"},
					},
					VAD: speech.VADCapabilities{NativeSegmentation: true, SpeechDetection: true, SampleRate: 16000},
				}}
				downloader, err := model.NewDownloader(model.DownloadOptions{Store: store})
				if err != nil {
					t.Fatal(err)
				}
				r := &serveRuntime{Runtime: rt, config: cfg, catalog: c, store: store, downloader: downloader, webDemo: true}
				h := r.handler(context.Background(), func(context.Context, string) (middleware.Scopes, error) {
					return middleware.NewScopes(middleware.ScopeInference), nil
				}, nil)
				getIDs := func(path string) []string {
					t.Helper()
					req := httptest.NewRequest(http.MethodGet, "http://localhost:18080"+path, nil)
					req.Header.Set("Authorization", "Bearer test")
					w := httptest.NewRecorder()
					h.ServeHTTP(w, req)
					if w.Code != http.StatusOK {
						t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
					}
					if path == "/v1/demo/models" {
						var demo httpapi.DemoModels
						if err := json.Unmarshal(w.Body.Bytes(), &demo); err != nil {
							t.Fatal(err)
						}
						var ids []string
						for _, item := range demo.ASR {
							ids = append(ids, item.ID)
						}
						return ids
					}
					var list struct{ Data []struct{ ID string } }
					if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
						t.Fatal(err)
					}
					var ids []string
					for _, item := range list.Data {
						ids = append(ids, item.ID)
					}
					return ids
				}
				if ids := getIDs("/openai/v1/models"); !slices.Equal(ids, tc.want) {
					t.Errorf("compat list = %v, want %v", ids, tc.want)
				}
				if ids := getIDs("/v1/demo/models"); !slices.Equal(ids, tc.want) {
					t.Errorf("demo list = %v, want %v", ids, tc.want)
				}
			})
		}
	}
}
