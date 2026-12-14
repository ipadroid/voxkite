package main

import (
	"testing"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/runtime/embedded"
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
