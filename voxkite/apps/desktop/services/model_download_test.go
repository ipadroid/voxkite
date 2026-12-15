package services

import "testing"

func TestVerifiedCatalogAloneIsNotReady(t *testing.T) {
	m := ModelResidencyInfo{ID: "sensevoice-int8", Task: "asr", State: "ABSENT", Verification: "verified"}
	if got := deriveCapabilities([]ModelResidencyInfo{m}).ASR.Status; got == CapabilityAvailable {
		t.Fatal("catalog verification mistaken for installation")
	}
	m.State = "INSTALLED"
	if got := deriveCapabilities([]ModelResidencyInfo{m}).ASR.Status; got != CapabilityAvailable {
		t.Fatal(got)
	}
}
